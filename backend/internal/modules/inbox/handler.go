package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/inbox", h.List)
	r.Post("/workspaces/{wsId}/inbox/read-all", h.ReadAll)
	r.Patch("/workspaces/{wsId}/inbox/{notifId}", h.Update)
	r.Delete("/workspaces/{wsId}/inbox/{notifId}", h.Delete)

	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/watch", h.GetWatch)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/watch", h.Watch)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/watch", h.Unwatch)
}

const notificationSelectSQL = `
	SELECT
		n.id, n.workspace_id, n.project_id, n.user_id, n.actor_id,
		n.kind, n.entity_type, n.entity_id, n.title, n.body, n.url,
		n.payload, n.is_read, n.read_at, n.is_archived, n.snoozed_until, n.created_at,
		a.id, a.name, a.email, a.avatar_color
	FROM notifications n
	LEFT JOIN users a ON a.id = n.actor_id
`

func scanNotification(row pgx.Row) (Notification, error) {
	var (
		n           Notification
		payload     []byte
		actorID     *uuid.UUID
		actorName   *string
		actorEmail  *string
		actorAvatar *string
	)
	err := row.Scan(
		&n.ID, &n.WorkspaceID, &n.ProjectID, &n.UserID, &n.ActorID,
		&n.Kind, &n.EntityType, &n.EntityID, &n.Title, &n.Body, &n.URL,
		&payload, &n.IsRead, &n.ReadAt, &n.IsArchived, &n.SnoozedUntil, &n.CreatedAt,
		&actorID, &actorName, &actorEmail, &actorAvatar,
	)
	if err != nil {
		return Notification{}, err
	}
	if len(payload) == 0 {
		n.Payload = json.RawMessage(`{}`)
	} else {
		n.Payload = json.RawMessage(payload)
	}
	if actorID != nil && actorName != nil && actorEmail != nil && actorAvatar != nil {
		n.Actor = &ActorSummary{
			ID:          *actorID,
			Name:        *actorName,
			Email:       *actorEmail,
			AvatarColor: *actorAvatar,
		}
	}
	return n, nil
}

// visibilityClause ensures users never see notifications belonging to private projects
// (or projects a guest is no longer assigned to).
func visibilityClause(wsRole string, userParam string) string {
	switch wsRole {
	case auth.RoleOwner, auth.RoleAdmin:
		return "TRUE"
	case auth.RoleGuest:
		return fmt.Sprintf(`((n.project_id IS NULL AND n.kind = 'system') OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = n.project_id AND pm.user_id = %s))`, userParam)
	default:
		return fmt.Sprintf(`(n.project_id IS NULL OR EXISTS (SELECT 1 FROM projects p LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = %s WHERE p.id = n.project_id AND (p.is_private = FALSE OR pm.user_id IS NOT NULL)))`, userParam)
	}
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 30, 100)
	q := r.URL.Query()

	args := make([]any, 0, 8)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	pWS := addArg(wsID)
	pUser := addArg(principal.UserID)
	vis := visibilityClause(wsRole, pUser)

	clauses := []string{
		"n.workspace_id = " + pWS,
		"n.user_id = " + pUser,
		vis,
	}

	if raw := strings.TrimSpace(q.Get("unread")); raw != "" {
		switch raw {
		case "true", "1":
			clauses = append(clauses, "n.is_read = FALSE")
		case "false", "0":
			clauses = append(clauses, "n.is_read = TRUE")
		default:
			httpx.WriteError(w, httpx.BadRequest("INVALID_FILTER", "unread must be true or false"))
			return
		}
	}

	archivedMode := strings.TrimSpace(q.Get("archived"))
	switch archivedMode {
	case "", "false", "0":
		clauses = append(clauses, "n.is_archived = FALSE")
	case "true", "1":
		clauses = append(clauses, "n.is_archived = TRUE")
	case "all":
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_FILTER", "archived must be true, false, or all"))
		return
	}

	snoozedMode := strings.TrimSpace(q.Get("snoozed"))
	switch snoozedMode {
	case "":
		if archivedMode != "true" && archivedMode != "1" {
			clauses = append(clauses, "(n.snoozed_until IS NULL OR n.snoozed_until <= NOW())")
		}
	case "false", "0":
		clauses = append(clauses, "(n.snoozed_until IS NULL OR n.snoozed_until <= NOW())")
	case "true", "1":
		clauses = append(clauses, "(n.snoozed_until IS NOT NULL AND n.snoozed_until > NOW())")
	case "all":
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_FILTER", "snoozed must be true, false, or all"))
		return
	}

	if rawKind := strings.TrimSpace(q.Get("kind")); rawKind != "" {
		parts := strings.Split(rawKind, ",")
		kinds := make([]string, 0, len(parts))
		for _, part := range parts {
			k := strings.TrimSpace(part)
			if k == "" {
				continue
			}
			if !validKinds[k] {
				httpx.WriteError(w, httpx.BadRequest("INVALID_KIND", "invalid notification kind: "+k))
				return
			}
			kinds = append(kinds, k)
		}
		if len(kinds) > 0 {
			clauses = append(clauses, "n.kind = ANY("+addArg(kinds)+")")
		}
	}

	whereSQL := strings.Join(clauses, " AND ")
	ctx := r.Context()

	var total int64
	if err := h.db.QueryRow(ctx, "SELECT COUNT(*) FROM notifications n WHERE "+whereSQL, args...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var unreadCount int64
	unreadVis := visibilityClause(wsRole, "$2")
	if err := h.db.QueryRow(ctx, fmt.Sprintf(`
		SELECT COUNT(*)
		FROM notifications n
		WHERE n.workspace_id = $1
		  AND n.user_id = $2
		  AND n.is_read = FALSE
		  AND n.is_archived = FALSE
		  AND (n.snoozed_until IS NULL OR n.snoozed_until <= NOW())
		  AND %s
	`, unreadVis), wsID, principal.UserID).Scan(&unreadCount); err != nil {
		httpx.WriteError(w, err)
		return
	}

	pLimit := addArg(limit)
	pOffset := addArg(offset)
	rows, err := h.db.Query(ctx, notificationSelectSQL+fmt.Sprintf(`
		WHERE %s
		ORDER BY n.created_at DESC
		LIMIT %s OFFSET %s
	`, whereSQL, pLimit, pOffset), args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Notification, 0)
	for rows.Next() {
		item, scanErr := scanNotification(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": items,
		"meta": httpx.ListMeta{
			Total:  total,
			Limit:  limit,
			Offset: offset,
		},
		"unread_count": unreadCount,
	})
}

func (h *Handler) fetchOwned(ctx context.Context, wsID, userID, notifID uuid.UUID, wsRole string) (Notification, error) {
	row := h.db.QueryRow(ctx, notificationSelectSQL+`
		WHERE n.id = $1 AND n.workspace_id = $2 AND n.user_id = $3
		  AND `+visibilityClause(wsRole, "$3"), notifID, wsID, userID)
	n, err := scanNotification(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Notification{}, httpx.NotFound("notification not found")
		}
		return Notification{}, err
	}
	return n, nil
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	notifID, err := httpx.ParseUUIDParam(r, "notifId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateNotificationRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.IsRead == nil && req.IsArchived == nil && !req.SnoozedUntil.set {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "at least one field must be provided"))
		return
	}

	sets := make([]string, 0, 4)
	args := make([]any, 0, 7)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if req.IsRead != nil {
		sets = append(sets, "is_read = "+addArg(*req.IsRead))
		if *req.IsRead {
			sets = append(sets, "read_at = COALESCE(read_at, NOW())")
		} else {
			sets = append(sets, "read_at = NULL")
		}
	}
	if req.IsArchived != nil {
		sets = append(sets, "is_archived = "+addArg(*req.IsArchived))
	}
	if req.SnoozedUntil.set {
		sets = append(sets, "snoozed_until = "+addArg(req.SnoozedUntil.value))
	}

	pID := addArg(notifID)
	pWS := addArg(wsID)
	pUser := addArg(principal.UserID)

	ctx := r.Context()
	tag, err := h.db.Exec(ctx, fmt.Sprintf(`
		UPDATE notifications n
		SET %s
		WHERE n.id = %s AND n.workspace_id = %s AND n.user_id = %s AND %s
	`, strings.Join(sets, ", "), pID, pWS, pUser, visibilityClause(wsRole, pUser)), args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("notification not found"))
		return
	}

	updated, err := h.fetchOwned(ctx, wsID, principal.UserID, notifID, wsRole)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	targetID := principal.UserID
	h.broker.Publish(ctx, realtime.Event{
		Type:         "inbox.updated",
		WorkspaceID:  wsID,
		ProjectID:    updated.ProjectID,
		EntityID:     &notifID,
		TargetUserID: &targetID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) ReadAll(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req readAllRequest
	if r.Body != nil && r.ContentLength != 0 {
		defer r.Body.Close()
		limited := io.LimitReader(r.Body, 4<<10)
		dec := json.NewDecoder(limited)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error()))
			return
		}
	}

	ctx := r.Context()
	var (
		updated int64
		execErr error
	)
	if req.ProjectID != nil {
		tag, err := h.db.Exec(ctx, `
			UPDATE notifications
			SET is_read = TRUE, read_at = COALESCE(read_at, NOW())
			WHERE workspace_id = $1 AND user_id = $2 AND project_id = $3
			  AND is_read = FALSE AND is_archived = FALSE
		`, wsID, principal.UserID, *req.ProjectID)
		execErr = err
		updated = tag.RowsAffected()
	} else {
		tag, err := h.db.Exec(ctx, `
			UPDATE notifications
			SET is_read = TRUE, read_at = COALESCE(read_at, NOW())
			WHERE workspace_id = $1 AND user_id = $2
			  AND is_read = FALSE AND is_archived = FALSE
		`, wsID, principal.UserID)
		execErr = err
		updated = tag.RowsAffected()
	}
	if execErr != nil {
		httpx.WriteError(w, execErr)
		return
	}

	targetID := principal.UserID
	h.broker.Publish(ctx, realtime.Event{
		Type:         "inbox.read_all",
		WorkspaceID:  wsID,
		ProjectID:    req.ProjectID,
		TargetUserID: &targetID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	notifID, err := httpx.ParseUUIDParam(r, "notifId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	tag, err := h.db.Exec(ctx, `
		DELETE FROM notifications
		WHERE id = $1 AND workspace_id = $2 AND user_id = $3
	`, notifID, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("notification not found"))
		return
	}

	targetID := principal.UserID
	h.broker.Publish(ctx, realtime.Event{
		Type:         "inbox.deleted",
		WorkspaceID:  wsID,
		EntityID:     &notifID,
		TargetUserID: &targetID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": notifID})
}

func (h *Handler) ensureIssueInProject(ctx context.Context, wsID, projID, issueID uuid.UUID) error {
	var exists bool
	if err := h.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM issues
			WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("issue not found")
	}
	return nil
}

func (h *Handler) fetchWatchStatus(ctx context.Context, wsID, projID, issueID, userID uuid.UUID, viewerRole string) (WatchStatus, error) {
	// Only active workspace members who currently hold read access to the project are listed.
	rows, err := h.db.Query(ctx, `
		SELECT u.id, u.name, u.email, u.avatar_color, iw.created_at
		FROM issue_watchers iw
		JOIN users u ON u.id = iw.user_id
		JOIN workspace_members wm ON wm.user_id = u.id AND wm.workspace_id = $2
		JOIN projects p ON p.id = $3 AND p.workspace_id = $2
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = u.id
		WHERE iw.issue_id = $1 AND u.is_active = TRUE
		  AND (
			wm.role IN ('owner', 'admin')
			OR (wm.role = 'member' AND (p.is_private = FALSE OR pm.user_id IS NOT NULL))
			OR (wm.role = 'guest' AND pm.user_id IS NOT NULL)
		  )
		ORDER BY iw.created_at ASC
	`, issueID, wsID, projID)
	if err != nil {
		return WatchStatus{}, err
	}
	defer rows.Close()

	watchers := make([]WatcherUser, 0)
	isWatching := false
	for rows.Next() {
		var wu WatcherUser
		if scanErr := rows.Scan(&wu.ID, &wu.Name, &wu.Email, &wu.AvatarColor, &wu.CreatedAt); scanErr != nil {
			return WatchStatus{}, scanErr
		}
		if wu.ID == userID {
			isWatching = true
		}
		if viewerRole == auth.RoleGuest {
			wu.Email = ""
		}
		watchers = append(watchers, wu)
	}
	if err := rows.Err(); err != nil {
		return WatchStatus{}, err
	}

	return WatchStatus{
		IssueID:      issueID,
		IsWatching:   isWatching,
		WatcherCount: int64(len(watchers)),
		Watchers:     watchers,
	}, nil
}

func (h *Handler) GetWatch(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureIssueInProject(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	status, err := h.fetchWatchStatus(r.Context(), wsID, projID, issueID, principal.UserID, access.WorkspaceRole)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, status)
}

func (h *Handler) Watch(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ctx := r.Context()
	if err := h.ensureIssueInProject(ctx, wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(ctx, `
		INSERT INTO issue_watchers (issue_id, user_id)
		VALUES ($1, $2)
		ON CONFLICT (issue_id, user_id) DO NOTHING
	`, issueID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	status, err := h.fetchWatchStatus(ctx, wsID, projID, issueID, principal.UserID, access.WorkspaceRole)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, status)
}

func (h *Handler) Unwatch(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ctx := r.Context()
	if err := h.ensureIssueInProject(ctx, wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(ctx, `
		DELETE FROM issue_watchers
		WHERE issue_id = $1 AND user_id = $2
	`, issueID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	status, err := h.fetchWatchStatus(ctx, wsID, projID, issueID, principal.UserID, access.WorkspaceRole)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, status)
}
