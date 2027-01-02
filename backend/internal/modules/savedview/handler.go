package savedview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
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
	r.Get("/workspaces/{wsId}/views", h.ListWorkspace)
	r.Post("/workspaces/{wsId}/views", h.CreateWorkspace)
	r.Patch("/workspaces/{wsId}/views/{viewId}", h.Update)
	r.Delete("/workspaces/{wsId}/views/{viewId}", h.Delete)
	r.Post("/workspaces/{wsId}/views/{viewId}/favorite", h.ToggleFavorite)

	r.Get("/workspaces/{wsId}/projects/{projId}/views", h.ListProject)
	r.Post("/workspaces/{wsId}/projects/{projId}/views", h.CreateProject)
}

const viewSelectSQL = `
	SELECT id, workspace_id, project_id, owner_id, name, description,
	       view_type, filters, sort, display, is_shared, is_favorite,
	       created_at, updated_at
	FROM saved_views
`

func scanView(row pgx.Row) (SavedView, error) {
	var (
		v       SavedView
		filters []byte
		sort    []byte
		display []byte
	)
	err := row.Scan(
		&v.ID, &v.WorkspaceID, &v.ProjectID, &v.OwnerID, &v.Name, &v.Description,
		&v.ViewType, &filters, &sort, &display, &v.IsShared, &v.IsFavorite,
		&v.CreatedAt, &v.UpdatedAt,
	)
	if err != nil {
		return SavedView{}, err
	}
	v.Filters = defaultObjectJSON(filters)
	v.Sort = defaultObjectJSON(sort)
	v.Display = defaultObjectJSON(display)
	return v, nil
}

func defaultObjectJSON(raw []byte) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(raw)
}

func normalizeJSONObject(raw json.RawMessage, field string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxViewJSONBytes {
		return nil, httpx.BadRequest("INVALID_JSON", fmt.Sprintf("%s exceeds %d bytes", field, maxViewJSONBytes))
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' {
		return nil, httpx.BadRequest("INVALID_JSON", field+" must be a valid JSON object")
	}
	return json.RawMessage(trimmed), nil
}

func (h *Handler) fetchView(ctx context.Context, wsID, viewID uuid.UUID) (SavedView, error) {
	v, err := scanView(h.db.QueryRow(ctx, viewSelectSQL+`
		WHERE id = $1 AND workspace_id = $2
	`, viewID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SavedView{}, httpx.NotFound("view not found")
		}
		return SavedView{}, err
	}
	return v, nil
}

func (h *Handler) publishViewEvent(ctx context.Context, evType string, v SavedView) {
	ev := realtime.Event{
		Type:        evType,
		WorkspaceID: v.WorkspaceID,
		ProjectID:   v.ProjectID,
		EntityID:    &v.ID,
	}
	if !v.IsShared {
		ownerID := v.OwnerID
		ev.TargetUserID = &ownerID
	}
	h.broker.Publish(ctx, ev)
}

func (h *Handler) checkViewReadAndWrite(ctx context.Context, wsID uuid.UUID, userID uuid.UUID, v SavedView) (wsRole string, canWrite bool, err error) {
	wsRole, err = auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
	if err != nil {
		return "", false, err
	}

	isOwner := v.OwnerID == userID
	if !v.IsShared && !isOwner {
		return wsRole, false, httpx.NotFound("view not found")
	}

	// Project-scoped views (private or shared) require current project read access.
	var access auth.ProjectAccess
	if v.ProjectID != nil {
		var accErr error
		access, accErr = auth.GetProjectAccess(ctx, h.db, wsID, *v.ProjectID, userID)
		if accErr != nil {
			return wsRole, false, httpx.NotFound("view not found")
		}
	} else if v.IsShared && wsRole == auth.RoleGuest && !isOwner {
		return wsRole, false, httpx.NotFound("view not found")
	}

	if !v.IsShared {
		return wsRole, true, nil
	}

	// Shared view definitions: guests and read-only project roles can never edit,
	// even when they originally created the view.
	if wsRole == auth.RoleGuest {
		return wsRole, false, nil
	}
	if v.ProjectID != nil {
		canWrite = access.CanWrite && (isOwner || auth.IsWorkspaceManager(wsRole) || access.CanAdmin)
	} else {
		canWrite = isOwner || auth.IsWorkspaceManager(wsRole)
	}
	return wsRole, canWrite, nil
}

func (h *Handler) ListWorkspace(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	allowedIDs, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	q := r.URL.Query()
	args := make([]any, 0, 8)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	pWS := addArg(wsID)
	pUser := addArg(principal.UserID)
	clauses := []string{"workspace_id = " + pWS}

	if allProjects {
		clauses = append(clauses, fmt.Sprintf("(owner_id = %s OR is_shared = TRUE)", pUser))
	} else {
		projSlice := make([]uuid.UUID, 0, len(allowedIDs))
		for pid := range allowedIDs {
			projSlice = append(projSlice, pid)
		}
		// Owned views (private or shared) only count while the owner still has project access.
		if wsRole == auth.RoleGuest {
			if len(projSlice) == 0 {
				clauses = append(clauses, fmt.Sprintf("(owner_id = %s AND project_id IS NULL)", pUser))
			} else {
				pProjs := addArg(projSlice)
				clauses = append(clauses, fmt.Sprintf("((owner_id = %s AND (project_id IS NULL OR project_id = ANY(%s))) OR (is_shared = TRUE AND project_id = ANY(%s)))", pUser, pProjs, pProjs))
			}
		} else {
			if len(projSlice) == 0 {
				clauses = append(clauses, fmt.Sprintf("((owner_id = %s OR is_shared = TRUE) AND project_id IS NULL)", pUser))
			} else {
				pProjs := addArg(projSlice)
				clauses = append(clauses, fmt.Sprintf("((owner_id = %s OR is_shared = TRUE) AND (project_id IS NULL OR project_id = ANY(%s)))", pUser, pProjs))
			}
		}
	}

	if rawProj := strings.TrimSpace(q.Get("project_id")); rawProj != "" {
		if rawProj == "none" || rawProj == "null" {
			clauses = append(clauses, "project_id IS NULL")
		} else {
			projID, parseErr := id.Parse(rawProj)
			if parseErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id identifier"))
				return
			}
			if _, accErr := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); accErr != nil {
				httpx.WriteError(w, accErr)
				return
			}
			clauses = append(clauses, "project_id = "+addArg(projID))
		}
	}

	if rawType := strings.TrimSpace(q.Get("view_type")); rawType != "" {
		if !validViewTypes[rawType] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_VIEW_TYPE", "invalid view_type"))
			return
		}
		clauses = append(clauses, "view_type = "+addArg(rawType))
	}

	if rawFav := strings.TrimSpace(q.Get("favorites_only")); rawFav == "true" || rawFav == "1" {
		clauses = append(clauses, "is_favorite = TRUE")
	}

	rows, err := h.db.Query(r.Context(), viewSelectSQL+fmt.Sprintf(`
		WHERE %s
		ORDER BY is_favorite DESC, updated_at DESC
		LIMIT 500
	`, strings.Join(clauses, " AND ")), args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]SavedView, 0)
	for rows.Next() {
		v, scanErr := scanView(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) ListProject(w http.ResponseWriter, r *http.Request) {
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

	rows, err := h.db.Query(r.Context(), viewSelectSQL+`
		WHERE workspace_id = $1 AND project_id = $2
		  AND (owner_id = $3 OR is_shared = TRUE)
		ORDER BY is_favorite DESC, updated_at DESC
		LIMIT 500
	`, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]SavedView, 0)
	for rows.Next() {
		v, scanErr := scanView(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreateWorkspace(w http.ResponseWriter, r *http.Request) {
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

	var req createViewRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.createView(w, r, wsID, wsRole, req.ProjectID, principal.UserID, req)
}

func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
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
	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createViewRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.createView(w, r, wsID, wsRole, &projID, principal.UserID, req)
}

func (h *Handler) createView(w http.ResponseWriter, r *http.Request, wsID uuid.UUID, wsRole string, projID *uuid.UUID, userID uuid.UUID, req createViewRequest) {
	ctx := r.Context()
	if projID != nil {
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, *projID, userID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if req.IsShared && !access.CanWrite {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to share project views"))
			return
		}
	} else if req.IsShared && wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot create shared workspace views"))
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", fmt.Sprintf("name must be between 1 and %d characters", maxNameLen)))
		return
	}
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(desc) > maxDescLen {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", fmt.Sprintf("description must be at most %d characters", maxDescLen)))
		return
	}
	viewType := strings.TrimSpace(req.ViewType)
	if viewType == "" {
		viewType = "list"
	}
	if !validViewTypes[viewType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_VIEW_TYPE", "view_type must be one of board, list, table, timeline, calendar, gallery"))
		return
	}

	filters, err := normalizeJSONObject(req.Filters, "filters")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	sortCfg, err := normalizeJSONObject(req.Sort, "sort")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	display, err := normalizeJSONObject(req.Display, "display")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	viewID := id.New()
	created, err := scanView(h.db.QueryRow(ctx, `
		INSERT INTO saved_views (
			id, workspace_id, project_id, owner_id, name, description,
			view_type, filters, sort, display, is_shared, is_favorite
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8::jsonb, $9::jsonb, $10::jsonb, $11, $12
		)
		RETURNING id, workspace_id, project_id, owner_id, name, description,
		          view_type, filters, sort, display, is_shared, is_favorite,
		          created_at, updated_at
	`, viewID, wsID, projID, userID, name, desc, viewType, []byte(filters), []byte(sortCfg), []byte(display), req.IsShared, req.IsFavorite))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishViewEvent(ctx, "view.created", created)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	viewID, err := httpx.ParseUUIDParam(r, "viewId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()

	cur, err := h.fetchView(ctx, wsID, viewID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	wsRole, canWrite, err := h.checkViewReadAndWrite(ctx, wsID, principal.UserID, cur)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update this view"))
		return
	}

	var req updateViewRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > maxNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", fmt.Sprintf("name must be between 1 and %d characters", maxNameLen)))
			return
		}
		cur.Name = name
	}
	if req.Description != nil {
		desc := strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(desc) > maxDescLen {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", fmt.Sprintf("description must be at most %d characters", maxDescLen)))
			return
		}
		cur.Description = desc
	}
	if req.ViewType != nil {
		vt := strings.TrimSpace(*req.ViewType)
		if !validViewTypes[vt] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_VIEW_TYPE", "view_type must be one of board, list, table, timeline, calendar, gallery"))
			return
		}
		cur.ViewType = vt
	}
	if req.Filters.set {
		f, normErr := normalizeJSONObject(req.Filters.value, "filters")
		if normErr != nil {
			httpx.WriteError(w, normErr)
			return
		}
		cur.Filters = f
	}
	if req.Sort.set {
		s, normErr := normalizeJSONObject(req.Sort.value, "sort")
		if normErr != nil {
			httpx.WriteError(w, normErr)
			return
		}
		cur.Sort = s
	}
	if req.Display.set {
		d, normErr := normalizeJSONObject(req.Display.value, "display")
		if normErr != nil {
			httpx.WriteError(w, normErr)
			return
		}
		cur.Display = d
	}
	if req.IsShared != nil {
		if *req.IsShared && !cur.IsShared {
			if cur.ProjectID != nil {
				access, accErr := auth.GetProjectAccess(ctx, h.db, wsID, *cur.ProjectID, principal.UserID)
				if accErr != nil {
					httpx.WriteError(w, accErr)
					return
				}
				if !access.CanWrite {
					httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to share project views"))
					return
				}
			} else if wsRole == auth.RoleGuest {
				httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot share workspace views"))
				return
			}
		}
		cur.IsShared = *req.IsShared
	}
	if req.IsFavorite != nil {
		cur.IsFavorite = *req.IsFavorite
	}

	updated, err := scanView(h.db.QueryRow(ctx, `
		UPDATE saved_views
		SET name = $1, description = $2, view_type = $3,
		    filters = $4::jsonb, sort = $5::jsonb, display = $6::jsonb,
		    is_shared = $7, is_favorite = $8, updated_at = NOW()
		WHERE id = $9 AND workspace_id = $10
		RETURNING id, workspace_id, project_id, owner_id, name, description,
		          view_type, filters, sort, display, is_shared, is_favorite,
		          created_at, updated_at
	`, cur.Name, cur.Description, cur.ViewType, []byte(cur.Filters), []byte(cur.Sort), []byte(cur.Display), cur.IsShared, cur.IsFavorite, viewID, wsID))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishViewEvent(ctx, "view.updated", updated)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	viewID, err := httpx.ParseUUIDParam(r, "viewId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()

	cur, err := h.fetchView(ctx, wsID, viewID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	_, canWrite, err := h.checkViewReadAndWrite(ctx, wsID, principal.UserID, cur)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete this view"))
		return
	}

	tag, err := h.db.Exec(ctx, `
		DELETE FROM saved_views
		WHERE id = $1 AND workspace_id = $2
	`, viewID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("view not found"))
		return
	}

	h.publishViewEvent(ctx, "view.deleted", cur)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": viewID})
}

func (h *Handler) ToggleFavorite(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	viewID, err := httpx.ParseUUIDParam(r, "viewId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()

	cur, err := h.fetchView(ctx, wsID, viewID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	// is_favorite is a single shared column, so it follows the same write rule as the view definition.
	_, canWrite, err := h.checkViewReadAndWrite(ctx, wsID, principal.UserID, cur)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to favorite this view"))
		return
	}

	var req favoriteRequest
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

	nextFav := !cur.IsFavorite
	if req.IsFavorite != nil {
		nextFav = *req.IsFavorite
	}

	updated, err := scanView(h.db.QueryRow(ctx, `
		UPDATE saved_views
		SET is_favorite = $1, updated_at = NOW()
		WHERE id = $2 AND workspace_id = $3
		RETURNING id, workspace_id, project_id, owner_id, name, description,
		          view_type, filters, sort, display, is_shared, is_favorite,
		          created_at, updated_at
	`, nextFav, viewID, wsID))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishViewEvent(ctx, "view.updated", updated)
	httpx.WriteJSON(w, http.StatusOK, updated)
}
