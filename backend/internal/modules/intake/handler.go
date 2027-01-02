package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/automation"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/jackc/pgx/v5"
)

const (
	publicIntakeIPRateLimitPerMin    = 10
	publicIntakeTokenRateLimitPerMin = 30
)

type Handler struct {
	db              *db.Manager
	broker          *realtime.Broker
	redis           *redisx.Client
	fallbackOnce    sync.Once
	fallbackLimiter httpx.RateLimiter
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// WithRedis attaches an optional Redis client (with bounded in-memory fallback) for rate limiting.
func (h *Handler) WithRedis(rdb *redisx.Client) *Handler {
	h.redis = rdb
	return h
}

func (h *Handler) publicRateLimiter() httpx.RateLimiter {
	if h.redis != nil {
		return h.redis
	}
	h.fallbackOnce.Do(func() {
		if c, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{}); err == nil {
			h.fallbackLimiter = c
		}
	})
	return h.fallbackLimiter
}

func (h *Handler) checkPublicSubmitRateLimit(w http.ResponseWriter, r *http.Request, keySuffix string, limit int64) error {
	lim := h.publicRateLimiter()
	if lim == nil {
		return nil
	}
	allowed, err := lim.AllowFixedWindow(r.Context(), "if:rl:intake_public:"+keySuffix, limit, time.Minute)
	if err != nil {
		// AllowFixedWindow falls back to bounded in-memory on Redis outages.
		return nil
	}
	if !allowed {
		w.Header().Set("Retry-After", "60")
		return httpx.TooManyRequests("too many submissions, please try again later")
	}
	return nil
}

const activeWorkspaceMemberSQL = `
	SELECT EXISTS(
		SELECT 1
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
	)
`

func validateActiveProjectAssignee(
	ctx context.Context,
	q interface {
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	},
	checkProjectAccess func(ctx context.Context, wsID, projID, userID uuid.UUID) error,
	wsID, projID, assigneeID uuid.UUID,
) error {
	var isActiveMember bool
	if err := q.QueryRow(ctx, activeWorkspaceMemberSQL, wsID, assigneeID).Scan(&isActiveMember); err != nil {
		return err
	}
	if !isActiveMember {
		return httpx.BadRequest("INVALID_ASSIGNEE", "assignee must be an active workspace member")
	}
	if checkProjectAccess != nil {
		if err := checkProjectAccess(ctx, wsID, projID, assigneeID); err != nil {
			return httpx.BadRequest("INVALID_ASSIGNEE", "assignee must have access to this project")
		}
	}
	return nil
}

// RegisterRoutes mounts authenticated intake queue, summary, and form management endpoints.
// Note: intake-forms write routes (POST, PATCH, DELETE) should be wrapped with auth.RequireSessionOnly
// in router.go (and handlers also enforce project admin permissions via access.CanAdmin).
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/intake/summary", h.Summary)

	r.Get("/workspaces/{wsId}/projects/{projId}/intake", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake", h.Create)
	r.Get("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}", h.Get)
	r.Delete("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}", h.Delete)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/accept", h.Accept)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/decline", h.Decline)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/duplicate", h.Duplicate)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/snooze", h.Snooze)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/reopen", h.Reopen)

	r.Get("/workspaces/{wsId}/projects/{projId}/intake-forms", h.ListForms)
	r.Post("/workspaces/{wsId}/projects/{projId}/intake-forms", h.CreateForm)
	r.Patch("/workspaces/{wsId}/projects/{projId}/intake-forms/{formId}", h.UpdateForm)
	r.Delete("/workspaces/{wsId}/projects/{projId}/intake-forms/{formId}", h.DeleteForm)
}

// RegisterPublicRoutes mounts unauthenticated intake form preview and submission endpoints.
func (h *Handler) RegisterPublicRoutes(r chi.Router) {
	r.Get("/intake/forms/{token}", h.GetPublicForm)
	r.Post("/intake/forms/{token}/submit", h.SubmitPublicForm)
}

const intakeSelectSQL = `
	SELECT
		it.id, it.workspace_id, it.project_id, it.form_id, it.source, it.status,
		it.title, it.description, it.priority,
		it.reporter_id, it.reporter_name, it.reporter_email,
		it.issue_id, iss.identifier, it.duplicate_of_issue_id,
		it.snoozed_until, it.reviewed_by, it.reviewed_at,
		it.metadata, it.created_at, it.updated_at,
		ru.id, ru.name, ru.email, ru.avatar_color,
		rv.id, rv.name, rv.email, rv.avatar_color
	FROM issue_intake it
	LEFT JOIN issues iss ON iss.id = it.issue_id
	LEFT JOIN users ru ON ru.id = it.reporter_id
	LEFT JOIN users rv ON rv.id = it.reviewed_by
`

func scanIntakeItem(row pgx.Row) (IntakeItem, error) {
	var (
		item        IntakeItem
		meta        []byte
		repID       *uuid.UUID
		repName     *string
		repEmail    *string
		repAvatar   *string
		revID       *uuid.UUID
		revName     *string
		revEmail    *string
		revAvatar   *string
	)
	err := row.Scan(
		&item.ID, &item.WorkspaceID, &item.ProjectID, &item.FormID, &item.Source, &item.Status,
		&item.Title, &item.Description, &item.Priority,
		&item.ReporterID, &item.ReporterName, &item.ReporterEmail,
		&item.IssueID, &item.IssueIdentifier, &item.DuplicateOfIssueID,
		&item.SnoozedUntil, &item.ReviewedBy, &item.ReviewedAt,
		&meta, &item.CreatedAt, &item.UpdatedAt,
		&repID, &repName, &repEmail, &repAvatar,
		&revID, &revName, &revEmail, &revAvatar,
	)
	if err != nil {
		return IntakeItem{}, err
	}
	if len(meta) == 0 {
		item.Metadata = json.RawMessage(`{}`)
	} else {
		item.Metadata = json.RawMessage(meta)
	}
	if repID != nil && repName != nil && repEmail != nil && repAvatar != nil {
		item.Reporter = &UserSummary{
			ID:          *repID,
			Name:        *repName,
			Email:       *repEmail,
			AvatarColor: *repAvatar,
		}
	}
	if revID != nil && revName != nil && revEmail != nil && revAvatar != nil {
		item.Reviewer = &UserSummary{
			ID:          *revID,
			Name:        *revName,
			Email:       *revEmail,
			AvatarColor: *revAvatar,
		}
	}
	return item, nil
}

func (h *Handler) fetchIntake(ctx context.Context, wsID, projID, intakeID uuid.UUID) (IntakeItem, error) {
	row := h.db.QueryRow(ctx, intakeSelectSQL+`
		WHERE it.id = $1 AND it.project_id = $2 AND it.workspace_id = $3
	`, intakeID, projID, wsID)
	item, err := scanIntakeItem(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return IntakeItem{}, httpx.NotFound("intake item not found")
		}
		return IntakeItem{}, err
	}
	return item, nil
}

func (h *Handler) fetchStatusCounts(ctx context.Context, wsID, projID uuid.UUID) (StatusCounts, error) {
	var c StatusCounts
	err := h.db.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'pending'),
			COUNT(*) FILTER (WHERE status = 'accepted'),
			COUNT(*) FILTER (WHERE status = 'declined'),
			COUNT(*) FILTER (WHERE status = 'duplicate'),
			COUNT(*) FILTER (WHERE status = 'snoozed')
		FROM issue_intake
		WHERE workspace_id = $1 AND project_id = $2
	`, wsID, projID).Scan(&c.Pending, &c.Accepted, &c.Declined, &c.Duplicate, &c.Snoozed)
	return c, err
}

func dedupeUUIDs(in []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, u := range in {
		if u == uuid.Nil {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, 64<<10)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if dec.More() {
		return httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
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
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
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

	clauses := []string{
		"it.workspace_id = " + addArg(wsID),
		"it.project_id = " + addArg(projID),
	}

	if raw := strings.TrimSpace(q.Get("status")); raw != "" && raw != "all" {
		parts := strings.Split(raw, ",")
		statuses := make([]string, 0, len(parts))
		for _, p := range parts {
			st := strings.TrimSpace(p)
			if st == "" {
				continue
			}
			if !validStatuses[st] {
				httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid intake status: "+st))
				return
			}
			statuses = append(statuses, st)
		}
		if len(statuses) > 0 {
			clauses = append(clauses, "it.status = ANY("+addArg(statuses)+")")
		}
	}

	if raw := strings.TrimSpace(q.Get("source")); raw != "" && raw != "all" {
		if !validSources[raw] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SOURCE", "invalid intake source: "+raw))
			return
		}
		clauses = append(clauses, "it.source = "+addArg(raw))
	}

	if search := strings.TrimSpace(q.Get("q")); search != "" {
		pLike := addArg("%" + escapeLike(search) + "%")
		clauses = append(clauses, fmt.Sprintf(
			`(it.title ILIKE %s ESCAPE '\' OR it.description ILIKE %s ESCAPE '\' OR it.reporter_name ILIKE %s ESCAPE '\' OR it.reporter_email ILIKE %s ESCAPE '\')`,
			pLike, pLike, pLike, pLike,
		))
	}

	whereSQL := strings.Join(clauses, " AND ")
	ctx := r.Context()

	var total int64
	if err := h.db.QueryRow(ctx, "SELECT COUNT(*) FROM issue_intake it WHERE "+whereSQL, args...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	counts, err := h.fetchStatusCounts(ctx, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	pLimit := addArg(limit)
	pOffset := addArg(offset)
	rows, err := h.db.Query(ctx, intakeSelectSQL+fmt.Sprintf(`
		WHERE %s
		ORDER BY it.created_at DESC
		LIMIT %s OFFSET %s
	`, whereSQL, pLimit, pOffset), args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]IntakeItem, 0)
	for rows.Next() {
		item, scanErr := scanIntakeItem(rows)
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
		"counts": counts,
	})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	item, err := h.fetchIntake(r.Context(), wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, item)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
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
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create intake items"))
		return
	}

	var req createIntakeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = SourceManual
	}
	reporterID := principal.UserID
	created, err := Submit(r.Context(), h.db, h.broker, SubmitInput{
		WorkspaceID:   wsID,
		ProjectID:     projID,
		Source:        source,
		Title:         req.Title,
		Description:   req.Description,
		Priority:      req.Priority,
		ReporterID:    &reporterID,
		ReporterName:  principal.Name,
		ReporterEmail: principal.Email,
		Metadata:      req.Metadata,
	})
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	full, err := h.fetchIntake(r.Context(), wsID, projID, created.ID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, full)
}

func (h *Handler) Accept(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to accept intake items"))
		return
	}

	var req acceptRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	if req.AssigneeID != nil {
		if err := validateActiveProjectAssignee(ctx, h.db, func(ctx context.Context, wsID, projID, userID uuid.UUID) error {
			_, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID)
			return err
		}, wsID, projID, *req.AssigneeID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		curStatus      string
		curTitle       string
		curDesc        string
		curPriority    string
		curFormID      *uuid.UUID
		curReporterID  *uuid.UUID
		curIssueID     *uuid.UUID
	)
	err = tx.QueryRow(ctx, `
		SELECT status, title, description, priority, form_id, reporter_id, issue_id
		FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, intakeID, projID, wsID).Scan(&curStatus, &curTitle, &curDesc, &curPriority, &curFormID, &curReporterID, &curIssueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curStatus == StatusAccepted && curIssueID != nil {
		httpx.WriteError(w, httpx.Conflict("ALREADY_ACCEPTED", "intake item has already been accepted"))
		return
	}

	title := curTitle
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "title cannot be empty"))
			return
		}
		title = truncateRunes(t, maxTitleLen)
	}
	desc := curDesc
	if req.Description != nil {
		if len(*req.Description) > maxDescBytes {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "description is too large"))
			return
		}
		desc = *req.Description
	}
	priority := curPriority
	if req.Priority != nil {
		p := strings.TrimSpace(*req.Priority)
		if !validPriorities[p] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid priority value"))
			return
		}
		priority = p
	}

	var (
		formDefaultState  *uuid.UUID
		formDefaultLabels []uuid.UUID
	)
	if curFormID != nil {
		_ = tx.QueryRow(ctx, `
			SELECT default_state_id, default_label_ids
			FROM project_intake_forms
			WHERE id = $1 AND project_id = $2
		`, *curFormID, projID).Scan(&formDefaultState, &formDefaultLabels)
	}

	var stateID uuid.UUID
	if req.StateID != nil {
		if err := tx.QueryRow(ctx, `SELECT id FROM states WHERE id = $1 AND project_id = $2`, *req.StateID, projID).Scan(&stateID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_STATE", "state does not belong to this project"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	} else {
		if formDefaultState != nil {
			_ = tx.QueryRow(ctx, `SELECT id FROM states WHERE id = $1 AND project_id = $2`, *formDefaultState, projID).Scan(&stateID)
		}
		if stateID == uuid.Nil {
			err = tx.QueryRow(ctx, `
				SELECT id FROM states
				WHERE project_id = $1
				ORDER BY is_default DESC, position COLLATE "C" ASC
				LIMIT 1
			`, projID).Scan(&stateID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					httpx.WriteError(w, httpx.BadRequest("NO_STATES", "project has no workflow states"))
					return
				}
				httpx.WriteError(w, err)
				return
			}
		}
	}

	var seq int
	var projKey string
	if err := tx.QueryRow(ctx, `
		UPDATE projects
		SET issue_counter = issue_counter + 1, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING issue_counter, identifier
	`, projID, wsID).Scan(&seq, &projKey); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	identifier := fmt.Sprintf("%s-%d", projKey, seq)

	var maxPos string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(position COLLATE "C"), '')
		FROM issues
		WHERE project_id = $1 AND state_id = $2
	`, projID, stateID).Scan(&maxPos); err != nil {
		httpx.WriteError(w, err)
		return
	}
	position := issue.PositionBetween(maxPos, "")

	reporterID := principal.UserID
	if curReporterID != nil {
		reporterID = *curReporterID
	}

	issueID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO issues (
			id, workspace_id, project_id, sequence_id, identifier,
			title, description, state_id, priority, assignee_id,
			reporter_id, position
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12
		)
	`, issueID, wsID, projID, seq, identifier, title, desc, stateID, priority, req.AssigneeID, reporterID, position); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var labelsToAttach []uuid.UUID
	explicitLabels := req.LabelIDs != nil
	if explicitLabels {
		labelsToAttach = dedupeUUIDs(req.LabelIDs)
	} else {
		labelsToAttach = dedupeUUIDs(formDefaultLabels)
	}
	if len(labelsToAttach) > maxLabelIDs {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "too many label_ids"))
		return
	}
	if len(labelsToAttach) > 0 {
		if explicitLabels {
			var validCount int
			if err := tx.QueryRow(ctx, `
				SELECT COUNT(*) FROM labels WHERE project_id = $1 AND id = ANY($2)
			`, projID, labelsToAttach).Scan(&validCount); err != nil {
				httpx.WriteError(w, err)
				return
			}
			if validCount != len(labelsToAttach) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL", "one or more labels do not belong to this project"))
				return
			}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_labels (issue_id, label_id)
			SELECT $1, l.id FROM labels l
			WHERE l.project_id = $2 AND l.id = ANY($3)
			ON CONFLICT DO NOTHING
		`, issueID, projID, labelsToAttach); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	actNewVal, _ := json.Marshal(map[string]any{"source": "intake", "intake_id": intakeID})
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
		VALUES ($1, $2, $3, 'created', 'intake', $4::jsonb)
	`, id.New(), issueID, principal.UserID, actNewVal); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(ctx, `
		UPDATE issue_intake
		SET status = 'accepted',
		    title = $1,
		    description = $2,
		    priority = $3,
		    issue_id = $4,
		    duplicate_of_issue_id = NULL,
		    snoozed_until = NULL,
		    reviewed_by = $5,
		    reviewed_at = NOW(),
		    updated_at = NOW()
		WHERE id = $6 AND project_id = $7 AND workspace_id = $8
	`, title, desc, priority, issueID, principal.UserID, intakeID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchIntake(ctx, wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if h.redis != nil {
		h.redis.Del(ctx, "if:cache:proj:"+projID.String()+":meta")
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})

	if req.AssigneeID != nil && *req.AssigneeID != principal.UserID {
		if _, nErr := inbox.Notify(ctx, h.db, h.broker, inbox.NotifyInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			UserID:      *req.AssigneeID,
			ActorID:     &principal.UserID,
			Kind:        inbox.KindAssigned,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       fmt.Sprintf("Assigned to %s: %s", identifier, title),
		}); nErr != nil {
			slog.Warn("intake accept assignee notify failed", "issue_id", issueID, "err", nErr)
		}
	}
	if strings.TrimSpace(desc) != "" {
		if _, mErr := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
			WorkspaceID: wsID,
			ProjectID:   &projID,
			ActorID:     &principal.UserID,
			Text:        desc,
			EntityType:  inbox.EntityIssue,
			EntityID:    &issueID,
			Title:       fmt.Sprintf("Mentioned in %s: %s", identifier, title),
		}); mErr != nil {
			slog.Warn("intake accept mention notify failed", "issue_id", issueID, "err", mErr)
		}
	}
	evData := map[string]any{
		"identifier":  identifier,
		"title":       title,
		"description": desc,
		"priority":    priority,
		"state_id":    stateID.String(),
		"source":      "intake",
	}
	if req.AssigneeID != nil {
		evData["assignee_id"] = req.AssigneeID.String()
	}
	if dErr := automation.Dispatch(ctx, h.db, h.broker, automation.Event{
		WorkspaceID: wsID,
		ProjectID:   &projID,
		IssueID:     &issueID,
		Trigger:     "issue.created",
		Data:        evData,
	}); dErr != nil {
		slog.Warn("intake accept automation dispatch failed", "issue_id", issueID, "err", dErr)
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"intake":     updated,
		"issue_id":   issueID,
		"identifier": identifier,
	})
}

func (h *Handler) Decline(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to decline intake items"))
		return
	}

	var req declineRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	reason := truncateRunes(strings.TrimSpace(req.Reason), maxNoteLen)

	ctx := r.Context()
	var curStatus string
	if err := h.db.QueryRow(ctx, `
		SELECT status FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID).Scan(&curStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curStatus == StatusAccepted {
		httpx.WriteError(w, httpx.Conflict("ALREADY_ACCEPTED", "accepted intake items cannot be declined"))
		return
	}

	if reason != "" {
		patch, _ := json.Marshal(map[string]string{"decline_reason": reason})
		_, err = h.db.Exec(ctx, `
			UPDATE issue_intake
			SET status = 'declined',
			    snoozed_until = NULL,
			    duplicate_of_issue_id = NULL,
			    reviewed_by = $1,
			    reviewed_at = NOW(),
			    metadata = metadata || $2::jsonb,
			    updated_at = NOW()
			WHERE id = $3 AND project_id = $4 AND workspace_id = $5
		`, principal.UserID, patch, intakeID, projID, wsID)
	} else {
		_, err = h.db.Exec(ctx, `
			UPDATE issue_intake
			SET status = 'declined',
			    snoozed_until = NULL,
			    duplicate_of_issue_id = NULL,
			    reviewed_by = $1,
			    reviewed_at = NOW(),
			    updated_at = NOW()
			WHERE id = $2 AND project_id = $3 AND workspace_id = $4
		`, principal.UserID, intakeID, projID, wsID)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchIntake(ctx, wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Duplicate(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to mark intake items as duplicate"))
		return
	}

	var req duplicateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.DuplicateOfIssueID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "duplicate_of_issue_id is required"))
		return
	}

	ctx := r.Context()
	var targetProjID uuid.UUID
	if err := h.db.QueryRow(ctx, `
		SELECT project_id FROM issues
		WHERE id = $1 AND workspace_id = $2
	`, req.DuplicateOfIssueID, wsID).Scan(&targetProjID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("target issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	// Prevent linking to an issue inside a private project the caller cannot read.
	if targetProjID != projID {
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, targetProjID, principal.UserID); err != nil {
			httpx.WriteError(w, httpx.NotFound("target issue not found"))
			return
		}
	}

	var curStatus string
	if err := h.db.QueryRow(ctx, `
		SELECT status FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID).Scan(&curStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curStatus == StatusAccepted {
		httpx.WriteError(w, httpx.Conflict("ALREADY_ACCEPTED", "accepted intake items cannot be marked duplicate"))
		return
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE issue_intake
		SET status = 'duplicate',
		    duplicate_of_issue_id = $1,
		    snoozed_until = NULL,
		    reviewed_by = $2,
		    reviewed_at = NOW(),
		    updated_at = NOW()
		WHERE id = $3 AND project_id = $4 AND workspace_id = $5
	`, req.DuplicateOfIssueID, principal.UserID, intakeID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchIntake(ctx, wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Snooze(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to snooze intake items"))
		return
	}

	var req snoozeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw := strings.TrimSpace(req.SnoozedUntil)
	until, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		until, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TIME", "snoozed_until must be RFC3339 timestamp"))
			return
		}
	}
	until = until.UTC()
	if !until.After(time.Now().UTC()) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TIME", "snoozed_until must be in the future"))
		return
	}

	ctx := r.Context()
	var curStatus string
	if err := h.db.QueryRow(ctx, `
		SELECT status FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID).Scan(&curStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curStatus == StatusAccepted {
		httpx.WriteError(w, httpx.Conflict("ALREADY_ACCEPTED", "accepted intake items cannot be snoozed"))
		return
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE issue_intake
		SET status = 'snoozed',
		    snoozed_until = $1,
		    duplicate_of_issue_id = NULL,
		    reviewed_by = $2,
		    reviewed_at = NOW(),
		    updated_at = NOW()
		WHERE id = $3 AND project_id = $4 AND workspace_id = $5
	`, until, principal.UserID, intakeID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchIntake(ctx, wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Reopen(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to reopen intake items"))
		return
	}

	ctx := r.Context()
	var curStatus string
	if err := h.db.QueryRow(ctx, `
		SELECT status FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID).Scan(&curStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curStatus == StatusAccepted {
		httpx.WriteError(w, httpx.Conflict("ALREADY_ACCEPTED", "accepted intake items cannot be reopened"))
		return
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE issue_intake
		SET status = 'pending',
		    snoozed_until = NULL,
		    duplicate_of_issue_id = NULL,
		    reviewed_by = NULL,
		    reviewed_at = NULL,
		    updated_at = NOW()
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchIntake(ctx, wsID, projID, intakeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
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
	intakeID, err := httpx.ParseUUIDParam(r, "intakeId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete intake items"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intakeID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("intake item not found"))
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "intake.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &intakeID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": intakeID})
}

func (h *Handler) Summary(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	allowedIDs, allProjects, _, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var rows pgx.Rows
	if allProjects {
		rows, err = h.db.Query(r.Context(), `
			SELECT p.id, p.name, p.identifier,
			       COUNT(it.id) FILTER (WHERE it.status = 'pending'),
			       COUNT(it.id) FILTER (WHERE it.status = 'accepted'),
			       COUNT(it.id) FILTER (WHERE it.status = 'declined'),
			       COUNT(it.id) FILTER (WHERE it.status = 'duplicate'),
			       COUNT(it.id) FILTER (WHERE it.status = 'snoozed')
			FROM projects p
			LEFT JOIN issue_intake it ON it.project_id = p.id
			WHERE p.workspace_id = $1
			GROUP BY p.id
			ORDER BY p.name ASC
		`, wsID)
	} else {
		if len(allowedIDs) == 0 {
			httpx.WriteJSON(w, http.StatusOK, WorkspaceSummary{Projects: []ProjectSummary{}})
			return
		}
		projSlice := make([]uuid.UUID, 0, len(allowedIDs))
		for pid := range allowedIDs {
			projSlice = append(projSlice, pid)
		}
		rows, err = h.db.Query(r.Context(), `
			SELECT p.id, p.name, p.identifier,
			       COUNT(it.id) FILTER (WHERE it.status = 'pending'),
			       COUNT(it.id) FILTER (WHERE it.status = 'accepted'),
			       COUNT(it.id) FILTER (WHERE it.status = 'declined'),
			       COUNT(it.id) FILTER (WHERE it.status = 'duplicate'),
			       COUNT(it.id) FILTER (WHERE it.status = 'snoozed')
			FROM projects p
			LEFT JOIN issue_intake it ON it.project_id = p.id
			WHERE p.workspace_id = $1 AND p.id = ANY($2)
			GROUP BY p.id
			ORDER BY p.name ASC
		`, wsID, projSlice)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	summary := WorkspaceSummary{Projects: make([]ProjectSummary, 0)}
	for rows.Next() {
		var ps ProjectSummary
		if scanErr := rows.Scan(
			&ps.ProjectID, &ps.ProjectName, &ps.Identifier,
			&ps.Pending, &ps.Accepted, &ps.Declined, &ps.Duplicate, &ps.Snoozed,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		summary.Totals.Pending += ps.Pending
		summary.Totals.Accepted += ps.Accepted
		summary.Totals.Declined += ps.Declined
		summary.Totals.Duplicate += ps.Duplicate
		summary.Totals.Snoozed += ps.Snoozed
		summary.Projects = append(summary.Projects, ps)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, summary)
}

const formSelectSQL = `
	SELECT id, workspace_id, project_id, name, description, is_enabled,
	       default_state_id, default_priority, default_label_ids,
	       created_by, created_at, updated_at
	FROM project_intake_forms
`

func scanForm(row pgx.Row) (IntakeForm, error) {
	var f IntakeForm
	err := row.Scan(
		&f.ID, &f.WorkspaceID, &f.ProjectID, &f.Name, &f.Description, &f.IsEnabled,
		&f.DefaultStateID, &f.DefaultPriority, &f.DefaultLabelIDs,
		&f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
	)
	if f.DefaultLabelIDs == nil {
		f.DefaultLabelIDs = []uuid.UUID{}
	}
	return f, err
}

func (h *Handler) validateFormRefs(ctx context.Context, projID uuid.UUID, stateID *uuid.UUID, labelIDs []uuid.UUID) ([]uuid.UUID, error) {
	if stateID != nil {
		var exists bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)`, *stateID, projID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, httpx.BadRequest("INVALID_STATE", "default_state_id does not belong to this project")
		}
	}
	deduped := dedupeUUIDs(labelIDs)
	if len(deduped) > maxLabelIDs {
		return nil, httpx.BadRequest("VALIDATION_ERROR", "too many default_label_ids")
	}
	if len(deduped) > 0 {
		var count int
		if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM labels WHERE project_id = $1 AND id = ANY($2)`, projID, deduped).Scan(&count); err != nil {
			return nil, err
		}
		if count != len(deduped) {
			return nil, httpx.BadRequest("INVALID_LABEL", "one or more default_label_ids do not belong to this project")
		}
	}
	return deduped, nil
}

func (h *Handler) ListForms(w http.ResponseWriter, r *http.Request) {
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
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), formSelectSQL+`
		WHERE workspace_id = $1 AND project_id = $2
		ORDER BY created_at DESC
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	forms := make([]IntakeForm, 0)
	for rows.Next() {
		f, scanErr := scanForm(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		forms = append(forms, f)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, forms)
}

func (h *Handler) CreateForm(w http.ResponseWriter, r *http.Request) {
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
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin privileges required to create intake forms"))
		return
	}

	var req createFormRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > maxFormNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	desc := truncateRunes(strings.TrimSpace(req.Description), maxFormDescLen)
	priority := strings.TrimSpace(req.DefaultPriority)
	if priority == "" {
		priority = "none"
	}
	if !validPriorities[priority] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid default_priority value"))
		return
	}
	enabled := true
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}

	ctx := r.Context()
	labels, err := h.validateFormRefs(ctx, projID, req.DefaultStateID, req.DefaultLabelIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawToken, tokenHash, err := auth.GenerateOpaqueToken("if_intake_")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	formID := id.New()
	row := h.db.QueryRow(ctx, `
		INSERT INTO project_intake_forms (
			id, workspace_id, project_id, name, description, token_hash,
			is_enabled, default_state_id, default_priority, default_label_ids, created_by
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11
		)
		RETURNING id, workspace_id, project_id, name, description, is_enabled,
		          default_state_id, default_priority, default_label_ids,
		          created_by, created_at, updated_at
	`, formID, wsID, projID, name, desc, tokenHash, enabled, req.DefaultStateID, priority, labels, principal.UserID)
	created, err := scanForm(row)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake_form.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &formID,
	})
	httpx.WriteJSON(w, http.StatusCreated, IntakeFormWithToken{
		IntakeForm: created,
		Token:      rawToken,
	})
}

func (h *Handler) UpdateForm(w http.ResponseWriter, r *http.Request) {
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
	formID, err := httpx.ParseUUIDParam(r, "formId")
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
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin privileges required to update intake forms"))
		return
	}

	var req updateFormRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	cur, err := scanForm(h.db.QueryRow(ctx, formSelectSQL+`
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, formID, projID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake form not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len([]rune(name)) > maxFormNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
			return
		}
		cur.Name = name
	}
	if req.Description != nil {
		cur.Description = truncateRunes(strings.TrimSpace(*req.Description), maxFormDescLen)
	}
	if req.IsEnabled != nil {
		cur.IsEnabled = *req.IsEnabled
	}
	if req.DefaultStateID.set {
		cur.DefaultStateID = req.DefaultStateID.value
	}
	if req.DefaultPriority != nil {
		p := strings.TrimSpace(*req.DefaultPriority)
		if !validPriorities[p] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid default_priority value"))
			return
		}
		cur.DefaultPriority = p
	}
	if req.DefaultLabelIDs != nil {
		cur.DefaultLabelIDs = *req.DefaultLabelIDs
	}

	labels, err := h.validateFormRefs(ctx, projID, cur.DefaultStateID, cur.DefaultLabelIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var rotatedToken string
	if req.RotateToken {
		rawToken, tokenHash, genErr := auth.GenerateOpaqueToken("if_intake_")
		if genErr != nil {
			httpx.WriteError(w, genErr)
			return
		}
		rotatedToken = rawToken
		row := h.db.QueryRow(ctx, `
			UPDATE project_intake_forms
			SET name = $1, description = $2, is_enabled = $3,
			    default_state_id = $4, default_priority = $5, default_label_ids = $6,
			    token_hash = $7, updated_at = NOW()
			WHERE id = $8 AND project_id = $9 AND workspace_id = $10
			RETURNING id, workspace_id, project_id, name, description, is_enabled,
			          default_state_id, default_priority, default_label_ids,
			          created_by, created_at, updated_at
		`, cur.Name, cur.Description, cur.IsEnabled, cur.DefaultStateID, cur.DefaultPriority, labels, tokenHash, formID, projID, wsID)
		updated, scanErr := scanForm(row)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		h.broker.Publish(ctx, realtime.Event{
			Type:        "intake_form.updated",
			WorkspaceID: wsID,
			ProjectID:   &projID,
			EntityID:    &formID,
		})
		httpx.WriteJSON(w, http.StatusOK, IntakeFormWithToken{
			IntakeForm: updated,
			Token:      rotatedToken,
		})
		return
	}

	row := h.db.QueryRow(ctx, `
		UPDATE project_intake_forms
		SET name = $1, description = $2, is_enabled = $3,
		    default_state_id = $4, default_priority = $5, default_label_ids = $6,
		    updated_at = NOW()
		WHERE id = $7 AND project_id = $8 AND workspace_id = $9
		RETURNING id, workspace_id, project_id, name, description, is_enabled,
		          default_state_id, default_priority, default_label_ids,
		          created_by, created_at, updated_at
	`, cur.Name, cur.Description, cur.IsEnabled, cur.DefaultStateID, cur.DefaultPriority, labels, formID, projID, wsID)
	updated, err := scanForm(row)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "intake_form.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &formID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteForm(w http.ResponseWriter, r *http.Request) {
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
	formID, err := httpx.ParseUUIDParam(r, "formId")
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
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin privileges required to delete intake forms"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM project_intake_forms
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, formID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("intake form not found"))
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "intake_form.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &formID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": formID})
}

func (h *Handler) GetPublicForm(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	if rawToken == "" || len(rawToken) > 256 {
		httpx.WriteError(w, httpx.NotFound("intake form not found"))
		return
	}
	hash := auth.HashToken(rawToken)

	var view PublicFormView
	err := h.db.QueryRow(r.Context(), `
		SELECT f.name, f.description, p.name, f.default_priority
		FROM project_intake_forms f
		JOIN projects p ON p.id = f.project_id
		WHERE f.token_hash = $1 AND f.is_enabled = TRUE
	`, hash).Scan(&view.Name, &view.Description, &view.ProjectName, &view.DefaultPriority)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake form not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}

func (h *Handler) SubmitPublicForm(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	if rawToken == "" || len(rawToken) > 256 {
		httpx.WriteError(w, httpx.NotFound("intake form not found"))
		return
	}
	if err := h.checkPublicSubmitRateLimit(w, r, "ip:"+httpx.ClientIP(r), publicIntakeIPRateLimitPerMin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	hash := auth.HashToken(rawToken)
	if err := h.checkPublicSubmitRateLimit(w, r, "tok:"+hash, publicIntakeTokenRateLimitPerMin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPublicBodySize)
	var req publicSubmitRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(req.Description) > maxPublicDesc {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "description is too large"))
		return
	}
	reporterEmail := strings.TrimSpace(req.ReporterEmail)
	if reporterEmail != "" && (len(reporterEmail) > maxReporterEmail || !strings.Contains(reporterEmail, "@")) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_EMAIL", "invalid reporter_email"))
		return
	}

	ctx := r.Context()
	var (
		formID          uuid.UUID
		wsID            uuid.UUID
		projID          uuid.UUID
		defaultPriority string
	)
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, default_priority
		FROM project_intake_forms
		WHERE token_hash = $1 AND is_enabled = TRUE
	`, hash).Scan(&formID, &wsID, &projID, &defaultPriority)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("intake form not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = defaultPriority
	}

	created, err := Submit(ctx, h.db, h.broker, SubmitInput{
		WorkspaceID:   wsID,
		ProjectID:     projID,
		FormID:        &formID,
		Source:        SourceForm,
		Title:         req.Title,
		Description:   req.Description,
		Priority:      priority,
		ReporterName:  req.ReporterName,
		ReporterEmail: reporterEmail,
	})
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"id":         created.ID,
		"status":     created.Status,
		"title":      created.Title,
		"created_at": created.CreatedAt,
	})
}
