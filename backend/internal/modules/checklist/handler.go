package checklist

import (
	"context"
	"errors"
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
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const (
	maxTitleLen       = 500
	maxPositionLen    = 64
	maxReorderItems   = 500
)

// Handler serves issue checklist CRUD and reorder endpoints.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

// NewHandler creates a new checklist Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts issue checklist routes on the provided authenticated router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/checklist", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/checklist", h.Create)
	r.Patch("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/checklist/{itemId}", h.Update)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/checklist/{itemId}", h.Delete)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/checklist/reorder", h.Reorder)
}

type ChecklistItem struct {
	ID          uuid.UUID  `json:"id"`
	IssueID     uuid.UUID  `json:"issue_id"`
	Title       string     `json:"title"`
	IsDone      bool       `json:"is_done"`
	Position    string     `json:"position"`
	CreatedBy   *uuid.UUID `json:"created_by"`
	CompletedBy *uuid.UUID `json:"completed_by"`
	CompletedAt *time.Time `json:"completed_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type ChecklistResponse struct {
	Items []ChecklistItem `json:"items"`
	Total int             `json:"total"`
	Done  int             `json:"done"`
}

type createRequest struct {
	Title  string `json:"title"`
	IsDone bool   `json:"is_done"`
}

type updateRequest struct {
	Title    *string `json:"title"`
	IsDone   *bool   `json:"is_done"`
	Position *string `json:"position"`
}

type reorderRequest struct {
	ItemIDs []uuid.UUID `json:"item_ids"`
}

func isValidBase62(s string) bool {
	if s == "" || len(s) > maxPositionLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

func (h *Handler) requireIssueAccess(r *http.Request, write bool) (wsID, projID, issueID uuid.UUID, principal auth.Principal, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	projID, err = httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	issueID, err = httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	principal = auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	if !access.CanRead {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.NotFound("project not found")
	}
	if write && !access.CanWrite {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.Forbidden("FORBIDDEN", "insufficient project permissions")
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	if !exists {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.NotFound("issue not found")
	}
	return wsID, projID, issueID, principal, nil
}

func (h *Handler) fetchList(ctx context.Context, issueID uuid.UUID) (ChecklistResponse, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, issue_id, title, is_done, position,
		       created_by, completed_by, completed_at, created_at, updated_at
		FROM issue_checklists
		WHERE issue_id = $1
		ORDER BY position COLLATE "C" ASC, created_at ASC, id ASC
	`, issueID)
	if err != nil {
		return ChecklistResponse{}, err
	}
	defer rows.Close()

	resp := ChecklistResponse{
		Items: make([]ChecklistItem, 0),
	}
	for rows.Next() {
		var item ChecklistItem
		if scanErr := rows.Scan(
			&item.ID, &item.IssueID, &item.Title, &item.IsDone, &item.Position,
			&item.CreatedBy, &item.CompletedBy, &item.CompletedAt, &item.CreatedAt, &item.UpdatedAt,
		); scanErr != nil {
			return ChecklistResponse{}, scanErr
		}
		resp.Total++
		if item.IsDone {
			resp.Done++
		}
		resp.Items = append(resp.Items, item)
	}
	if err := rows.Err(); err != nil {
		return ChecklistResponse{}, err
	}
	return resp, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	_, _, issueID, _, err := h.requireIssueAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	resp, err := h.fetchList(r.Context(), issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 500 characters"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent appends/reorders for the same issue.
	var lockedID uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3 FOR UPDATE
	`, issueID, projID, wsID).Scan(&lockedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var maxPos string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(position COLLATE "C"), '') FROM issue_checklists WHERE issue_id = $1
	`, issueID).Scan(&maxPos); err != nil {
		httpx.WriteError(w, err)
		return
	}
	pos := issue.PositionBetween(maxPos, "")

	if issue.NeedsRebalance(pos) {
		existingRows, qErr := tx.Query(ctx, `
			SELECT id FROM issue_checklists
			WHERE issue_id = $1
			ORDER BY position COLLATE "C" ASC, created_at ASC, id ASC
		`, issueID)
		if qErr != nil {
			httpx.WriteError(w, qErr)
			return
		}
		var existingIDs []uuid.UUID
		for existingRows.Next() {
			var eid uuid.UUID
			if scanErr := existingRows.Scan(&eid); scanErr != nil {
				existingRows.Close()
				httpx.WriteError(w, scanErr)
				return
			}
			existingIDs = append(existingIDs, eid)
		}
		existingRows.Close()
		if err := existingRows.Err(); err != nil {
			httpx.WriteError(w, err)
			return
		}
		positions := issue.InitialPositions(len(existingIDs) + 1)
		for i, eid := range existingIDs {
			if _, uErr := tx.Exec(ctx, `UPDATE issue_checklists SET position = $1 WHERE id = $2`, positions[i], eid); uErr != nil {
				httpx.WriteError(w, uErr)
				return
			}
		}
		pos = positions[len(existingIDs)]
	}

	var (
		completedBy *uuid.UUID
		completedAt *time.Time
	)
	if req.IsDone {
		uid := principal.UserID
		now := time.Now().UTC()
		completedBy = &uid
		completedAt = &now
	}

	itemID := id.New()
	var item ChecklistItem
	err = tx.QueryRow(ctx, `
		INSERT INTO issue_checklists (id, issue_id, title, is_done, position, created_by, completed_by, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, issue_id, title, is_done, position,
		          created_by, completed_by, completed_at, created_at, updated_at
	`, itemID, issueID, title, req.IsDone, pos, principal.UserID, completedBy, completedAt).Scan(
		&item.ID, &item.IssueID, &item.Title, &item.IsDone, &item.Position,
		&item.CreatedBy, &item.CompletedBy, &item.CompletedAt, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.checklist_updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusCreated, item)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	itemID, err := httpx.ParseUUIDParam(r, "itemId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		curTitle       string
		curIsDone      bool
		curPosition    string
		curCompletedBy *uuid.UUID
		curCompletedAt *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT title, is_done, position, completed_by, completed_at
		FROM issue_checklists
		WHERE id = $1 AND issue_id = $2
		FOR UPDATE
	`, itemID, issueID).Scan(&curTitle, &curIsDone, &curPosition, &curCompletedBy, &curCompletedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("checklist item not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || utf8.RuneCountInString(title) > maxTitleLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 500 characters"))
			return
		}
		curTitle = title
	}
	if req.Position != nil {
		pos := strings.TrimSpace(*req.Position)
		if !isValidBase62(pos) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position must be a non-empty base-62 string up to 64 characters"))
			return
		}
		curPosition = pos
	}
	if req.IsDone != nil && *req.IsDone != curIsDone {
		curIsDone = *req.IsDone
		if curIsDone {
			uid := principal.UserID
			now := time.Now().UTC()
			curCompletedBy = &uid
			curCompletedAt = &now
		} else {
			curCompletedBy = nil
			curCompletedAt = nil
		}
	}

	var updated ChecklistItem
	err = tx.QueryRow(ctx, `
		UPDATE issue_checklists
		SET title = $1, is_done = $2, position = $3,
		    completed_by = $4, completed_at = $5, updated_at = NOW()
		WHERE id = $6 AND issue_id = $7
		RETURNING id, issue_id, title, is_done, position,
		          created_by, completed_by, completed_at, created_at, updated_at
	`, curTitle, curIsDone, curPosition, curCompletedBy, curCompletedAt, itemID, issueID).Scan(
		&updated.ID, &updated.IssueID, &updated.Title, &updated.IsDone, &updated.Position,
		&updated.CreatedBy, &updated.CompletedBy, &updated.CompletedAt, &updated.CreatedAt, &updated.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.checklist_updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, _, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	itemID, err := httpx.ParseUUIDParam(r, "itemId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_checklists WHERE id = $1 AND issue_id = $2
	`, itemID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("checklist item not found"))
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.checklist_updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": itemID})
}

func (h *Handler) Reorder(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, _, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req reorderRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(req.ItemIDs) == 0 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ITEM_IDS", "item_ids must not be empty"))
		return
	}
	if len(req.ItemIDs) > maxReorderItems {
		httpx.WriteError(w, httpx.BadRequest("TOO_MANY_ITEMS", "item_ids exceeds maximum allowed count"))
		return
	}

	seenReq := make(map[uuid.UUID]struct{}, len(req.ItemIDs))
	for _, itemID := range req.ItemIDs {
		if itemID == uuid.Nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ITEM_ID", "item_ids cannot contain nil UUID"))
			return
		}
		if _, dup := seenReq[itemID]; dup {
			httpx.WriteError(w, httpx.BadRequest("DUPLICATE_ITEM_ID", "item_ids contains duplicate identifiers"))
			return
		}
		seenReq[itemID] = struct{}{}
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedID uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3 FOR UPDATE
	`, issueID, projID, wsID).Scan(&lockedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	rows, err := tx.Query(ctx, `
		SELECT id FROM issue_checklists
		WHERE issue_id = $1
		ORDER BY position COLLATE "C" ASC, created_at ASC, id ASC
		FOR UPDATE
	`, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	existing := make([]uuid.UUID, 0)
	existingSet := make(map[uuid.UUID]struct{})
	for rows.Next() {
		var eid uuid.UUID
		if scanErr := rows.Scan(&eid); scanErr != nil {
			rows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		existing = append(existing, eid)
		existingSet[eid] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	for _, itemID := range req.ItemIDs {
		if _, ok := existingSet[itemID]; !ok {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ITEM_ID", "one or more item_ids do not belong to this issue"))
			return
		}
	}

	ordered := make([]uuid.UUID, 0, len(existing))
	ordered = append(ordered, req.ItemIDs...)
	for _, eid := range existing {
		if _, inReq := seenReq[eid]; !inReq {
			ordered = append(ordered, eid)
		}
	}

	positions := issue.InitialPositions(len(ordered))
	for i, itemID := range ordered {
		if _, err := tx.Exec(ctx, `
			UPDATE issue_checklists SET position = $1, updated_at = NOW()
			WHERE id = $2 AND issue_id = $3
		`, positions[i], itemID, issueID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	resp, err := h.fetchList(ctx, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.checklist_updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, resp)
}
