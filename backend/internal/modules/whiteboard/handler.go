package whiteboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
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

const (
	maxSceneBytes     = 5 << 20              // 5 MiB scene JSON cap
	maxBodyBytes      = maxSceneBytes + 64*1024
	maxTitleRunes     = 300
	maxThumbnailBytes = 256 << 10 // 256 KiB (allows small data URLs)
)

// Handler serves collaborative JSON whiteboard CRUD endpoints.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

// NewHandler creates a new whiteboard Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts authenticated whiteboard routes on the provided chi router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/whiteboards", h.List)
	r.Post("/workspaces/{wsId}/whiteboards", h.Create)
	r.Get("/workspaces/{wsId}/whiteboards/{boardId}", h.Get)
	r.Patch("/workspaces/{wsId}/whiteboards/{boardId}", h.Update)
	r.Delete("/workspaces/{wsId}/whiteboards/{boardId}", h.Delete)
}

// WhiteboardSummary represents whiteboard metadata without the full scene blob.
type WhiteboardSummary struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	ProjectID    *uuid.UUID `json:"project_id"`
	PageID       *uuid.UUID `json:"page_id"`
	Title        string     `json:"title"`
	ThumbnailURL string     `json:"thumbnail_url"`
	CreatedBy    *uuid.UUID `json:"created_by"`
	UpdatedBy    *uuid.UUID `json:"updated_by"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Whiteboard represents a full whiteboard including its Excalidraw-compatible JSON scene.
type Whiteboard struct {
	ID           uuid.UUID       `json:"id"`
	WorkspaceID  uuid.UUID       `json:"workspace_id"`
	ProjectID    *uuid.UUID      `json:"project_id"`
	PageID       *uuid.UUID      `json:"page_id"`
	Title        string          `json:"title"`
	Scene        json.RawMessage `json:"scene"`
	ThumbnailURL string          `json:"thumbnail_url"`
	CreatedBy    *uuid.UUID      `json:"created_by"`
	UpdatedBy    *uuid.UUID      `json:"updated_by"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		o.value = nil
		return nil
	}
	u, err := id.Parse(s)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

type createRequest struct {
	ProjectID    *uuid.UUID      `json:"project_id"`
	PageID       *uuid.UUID      `json:"page_id"`
	Title        string          `json:"title"`
	Scene        json.RawMessage `json:"scene"`
	ThumbnailURL string          `json:"thumbnail_url"`
}

type updateRequest struct {
	PageID       optionalUUID    `json:"page_id"`
	Title        *string         `json:"title"`
	Scene        json.RawMessage `json:"scene"`
	ThumbnailURL *string         `json:"thumbnail_url"`
}

type scopeAccess struct {
	canRead    bool
	canWrite   bool
	canAdmin   bool
	isArchived bool
}

func decodeLargeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, maxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return httpx.BadRequest("INVALID_JSON", "failed to read request body")
	}
	if len(raw) > maxBodyBytes {
		return httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body exceeds maximum allowed size")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if dec.More() {
		return httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

func validateScene(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxSceneBytes {
		return nil, httpx.NewError(http.StatusRequestEntityTooLarge, "SCENE_TOO_LARGE", "scene JSON exceeds 5 MiB limit")
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, httpx.BadRequest("INVALID_SCENE", "scene must be a valid JSON object")
	}
	return json.RawMessage(trimmed), nil
}

func validateThumbnailURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > maxThumbnailBytes {
		return "", httpx.BadRequest("INVALID_THUMBNAIL", "thumbnail_url exceeds maximum allowed size")
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"),
		strings.HasPrefix(lower, "http://"):
		if len(s) > 2048 {
			return "", httpx.BadRequest("INVALID_THUMBNAIL", "thumbnail_url URL exceeds 2048 bytes")
		}
		return s, nil
	case strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//"):
		if len(s) > 2048 {
			return "", httpx.BadRequest("INVALID_THUMBNAIL", "thumbnail_url path exceeds 2048 bytes")
		}
		return s, nil
	case strings.HasPrefix(lower, "data:image/png;base64,"),
		strings.HasPrefix(lower, "data:image/jpeg;base64,"),
		strings.HasPrefix(lower, "data:image/webp;base64,"):
		return s, nil
	default:
		return "", httpx.BadRequest("INVALID_THUMBNAIL", "unsupported thumbnail_url scheme")
	}
}

func (h *Handler) resolveScopeAccess(ctx context.Context, wsID uuid.UUID, projectID *uuid.UUID, userID uuid.UUID) (scopeAccess, error) {
	if projectID == nil {
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil {
			return scopeAccess{}, err
		}
		if wsRole == auth.RoleGuest {
			return scopeAccess{}, nil
		}
		return scopeAccess{
			canRead:  true,
			canWrite: true,
			canAdmin: auth.IsWorkspaceManager(wsRole),
		}, nil
	}
	access, err := auth.GetProjectAccess(ctx, h.db, wsID, *projectID, userID)
	if err != nil {
		return scopeAccess{}, err
	}
	return scopeAccess{
		canRead:    access.CanRead,
		canWrite:   access.CanWrite,
		canAdmin:   access.CanAdmin,
		isArchived: access.IsArchived,
	}, nil
}

func (h *Handler) validatePageLink(ctx context.Context, wsID uuid.UUID, projID *uuid.UUID, pageID *uuid.UUID, userID uuid.UUID) error {
	if pageID == nil {
		return nil
	}
	var pageProjID *uuid.UUID
	err := h.db.QueryRow(ctx, `
		SELECT project_id FROM pages WHERE id = $1 AND workspace_id = $2
	`, *pageID, wsID).Scan(&pageProjID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.BadRequest("INVALID_PAGE", "referenced page not found")
		}
		return err
	}
	pageAccess, err := h.resolveScopeAccess(ctx, wsID, pageProjID, userID)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return httpx.BadRequest("INVALID_PAGE", "referenced page not found")
		}
		return err
	}
	if !pageAccess.canRead {
		return httpx.BadRequest("INVALID_PAGE", "referenced page not found")
	}
	// If whiteboard belongs to a project, require the page to be in the same project or workspace-level.
	if projID != nil && pageProjID != nil && *projID != *pageProjID {
		return httpx.BadRequest("INVALID_PAGE", "referenced page must belong to the same project")
	}
	return nil
}

func (h *Handler) fetchBoard(ctx context.Context, wsID, boardID uuid.UUID) (Whiteboard, error) {
	var b Whiteboard
	var sceneBytes []byte
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, page_id, title, scene, thumbnail_url,
		       created_by, updated_by, created_at, updated_at
		FROM whiteboards
		WHERE id = $1 AND workspace_id = $2
	`, boardID, wsID).Scan(
		&b.ID, &b.WorkspaceID, &b.ProjectID, &b.PageID, &b.Title, &sceneBytes,
		&b.ThumbnailURL, &b.CreatedBy, &b.UpdatedBy, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Whiteboard{}, httpx.NotFound("whiteboard not found")
		}
		return Whiteboard{}, err
	}
	if len(sceneBytes) == 0 {
		b.Scene = json.RawMessage(`{}`)
	} else {
		b.Scene = json.RawMessage(sceneBytes)
	}
	return b, nil
}

func (h *Handler) publishEvent(ctx context.Context, evType string, wsID uuid.UUID, projID *uuid.UUID, entityID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        evType,
		WorkspaceID: wsID,
		ProjectID:   projID,
		EntityID:    entityID,
	})
}

func mapKeys(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// List returns whiteboard summaries visible to the caller, with optional ?project_id= and ?page_id= filters.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()

	var filterProjID *uuid.UUID
	if rawProj := strings.TrimSpace(r.URL.Query().Get("project_id")); rawProj != "" {
		pid, parseErr := id.Parse(rawProj)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id"))
			return
		}
		access, accessErr := auth.GetProjectAccess(ctx, h.db, wsID, pid, principal.UserID)
		if accessErr != nil {
			httpx.WriteError(w, accessErr)
			return
		}
		if !access.CanRead {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		filterProjID = &pid
	}

	var filterPageID *uuid.UUID
	if rawPage := strings.TrimSpace(r.URL.Query().Get("page_id")); rawPage != "" {
		pgid, parseErr := id.Parse(rawPage)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid page_id"))
			return
		}
		if err := h.validatePageLink(ctx, wsID, filterProjID, &pgid, principal.UserID); err != nil {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		filterPageID = &pgid
	}

	var (
		clauses []string
		args    []any
	)
	clauses = append(clauses, "workspace_id = $1")
	args = append(args, wsID)

	if filterProjID != nil {
		args = append(args, *filterProjID)
		clauses = append(clauses, "project_id = $"+itoa(len(args)))
	} else {
		allowedMap, allProjects, wsRole, aclErr := auth.AccessibleProjectIDs(ctx, h.db, wsID, principal.UserID)
		if aclErr != nil {
			httpx.WriteError(w, aclErr)
			return
		}
		switch {
		case allProjects:
		case wsRole == auth.RoleGuest:
			projIDs := mapKeys(allowedMap)
			if len(projIDs) == 0 {
				httpx.WriteJSON(w, http.StatusOK, make([]WhiteboardSummary, 0))
				return
			}
			args = append(args, projIDs)
			clauses = append(clauses, "project_id = ANY($"+itoa(len(args))+")")
		default:
			projIDs := mapKeys(allowedMap)
			args = append(args, projIDs)
			clauses = append(clauses, "(project_id IS NULL OR project_id = ANY($"+itoa(len(args))+"))")
		}
	}

	if filterPageID != nil {
		args = append(args, *filterPageID)
		clauses = append(clauses, "page_id = $"+itoa(len(args)))
	}

	query := `
		SELECT id, workspace_id, project_id, page_id, title, thumbnail_url,
		       created_by, updated_by, created_at, updated_at
		FROM whiteboards
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY updated_at DESC, id DESC
	`

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]WhiteboardSummary, 0)
	for rows.Next() {
		var s WhiteboardSummary
		if scanErr := rows.Scan(
			&s.ID, &s.WorkspaceID, &s.ProjectID, &s.PageID, &s.Title,
			&s.ThumbnailURL, &s.CreatedBy, &s.UpdatedBy, &s.CreatedAt, &s.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func itoa(n int) string {
	// Small positive parameter index helper (avoids pulling strconv for 1-2 digits).
	if n < 10 {
		return string(rune('0' + n))
	}
	return string([]rune{rune('0' + n/10), rune('0' + n%10)})
}

// Create creates a new collaborative JSON whiteboard.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	var req createRequest
	if err := decodeLargeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	access, err := h.resolveScopeAccess(ctx, wsID, req.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create whiteboards"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 300 characters"))
		return
	}
	scene, err := validateScene(req.Scene)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	thumb, err := validateThumbnailURL(req.ThumbnailURL)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.validatePageLink(ctx, wsID, req.ProjectID, req.PageID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	boardID := id.New()
	if _, err := h.db.Exec(ctx, `
		INSERT INTO whiteboards (id, workspace_id, project_id, page_id, title, scene, thumbnail_url, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
	`, boardID, wsID, req.ProjectID, req.PageID, title, []byte(scene), thumb, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchBoard(ctx, wsID, boardID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "whiteboard.created", wsID, created.ProjectID, &boardID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

// Get returns a whiteboard including its full JSON scene.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	boardID, err := httpx.ParseUUIDParam(r, "boardId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	b, err := h.fetchBoard(r.Context(), wsID, boardID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(r.Context(), wsID, b.ProjectID, principal.UserID)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

// Update modifies a whiteboard's title, linked page, thumbnail, or JSON scene.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	boardID, err := httpx.ParseUUIDParam(r, "boardId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	ctx := r.Context()
	cur, err := h.fetchBoard(ctx, wsID, boardID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(ctx, wsID, cur.ProjectID, principal.UserID)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update whiteboards"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	var req updateRequest
	if err := decodeLargeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" || utf8.RuneCountInString(t) > maxTitleRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 300 characters"))
			return
		}
		cur.Title = t
	}
	if req.Scene != nil {
		validated, sErr := validateScene(req.Scene)
		if sErr != nil {
			httpx.WriteError(w, sErr)
			return
		}
		cur.Scene = validated
	}
	if req.ThumbnailURL != nil {
		validated, tErr := validateThumbnailURL(*req.ThumbnailURL)
		if tErr != nil {
			httpx.WriteError(w, tErr)
			return
		}
		cur.ThumbnailURL = validated
	}
	if req.PageID.set {
		if err := h.validatePageLink(ctx, wsID, cur.ProjectID, req.PageID.value, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		cur.PageID = req.PageID.value
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE whiteboards
		SET page_id = $1, title = $2, scene = $3, thumbnail_url = $4,
		    updated_by = $5, updated_at = NOW()
		WHERE id = $6 AND workspace_id = $7
	`, cur.PageID, cur.Title, []byte(cur.Scene), cur.ThumbnailURL, principal.UserID, boardID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchBoard(ctx, wsID, boardID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "whiteboard.updated", wsID, updated.ProjectID, &boardID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// Delete removes a whiteboard.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	boardID, err := httpx.ParseUUIDParam(r, "boardId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	ctx := r.Context()
	cur, err := h.fetchBoard(ctx, wsID, boardID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(ctx, wsID, cur.ProjectID, principal.UserID)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete whiteboards"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	tag, err := h.db.Exec(ctx, `
		DELETE FROM whiteboards WHERE id = $1 AND workspace_id = $2
	`, boardID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("whiteboard not found"))
		return
	}

	h.publishEvent(ctx, "whiteboard.deleted", wsID, cur.ProjectID, &boardID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": boardID})
}
