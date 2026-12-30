package pageext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	maxCommentBodyRunes = 10000
	maxAnchorTextRunes  = 500
	maxAnchorMetaBytes  = 8 << 10 // 8 KiB
)

// PageComment represents a threaded inline or page-level comment.
type PageComment struct {
	ID         uuid.UUID       `json:"id"`
	PageID     uuid.UUID       `json:"page_id"`
	ParentID   *uuid.UUID      `json:"parent_id"`
	AuthorID   *uuid.UUID      `json:"author_id"`
	Author     *AuthorSummary  `json:"author"`
	AnchorText string          `json:"anchor_text"`
	AnchorMeta json.RawMessage `json:"anchor_meta"`
	Body       string          `json:"body"`
	IsResolved bool            `json:"is_resolved"`
	ResolvedBy *uuid.UUID      `json:"resolved_by"`
	ResolvedAt *time.Time      `json:"resolved_at"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type createCommentRequest struct {
	ParentID   *uuid.UUID      `json:"parent_id"`
	AnchorText string          `json:"anchor_text"`
	AnchorMeta json.RawMessage `json:"anchor_meta"`
	Body       string          `json:"body"`
}

type updateCommentRequest struct {
	Body       *string         `json:"body"`
	AnchorText *string         `json:"anchor_text"`
	AnchorMeta json.RawMessage `json:"anchor_meta"`
}

type resolveCommentRequest struct {
	IsResolved *bool `json:"is_resolved"`
}

func validateAnchorMeta(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxAnchorMetaBytes {
		return nil, httpx.BadRequest("INVALID_ANCHOR_META", "anchor_meta must be at most 8 KiB")
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, httpx.BadRequest("INVALID_ANCHOR_META", "anchor_meta must be a JSON object")
	}
	return json.RawMessage(trimmed), nil
}

const commentSelectSQL = `
	SELECT c.id, c.page_id, c.parent_id, c.author_id,
	       u.name, u.avatar_color, u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
	       c.anchor_text, c.anchor_meta, c.body, c.is_resolved, c.resolved_by, c.resolved_at, c.created_at, c.updated_at
	FROM page_comments c
	LEFT JOIN users u ON u.id = c.author_id
`

func (h *Handler) scanComment(ctx context.Context, row pgx.Row) (PageComment, error) {
	var c PageComment
	var uName, uColor, avB, avBk, avK, avCT *string
	var meta []byte
	err := row.Scan(
		&c.ID, &c.PageID, &c.ParentID, &c.AuthorID,
		&uName, &uColor, &avB, &avBk, &avK, &avCT,
		&c.AnchorText, &meta, &c.Body, &c.IsResolved, &c.ResolvedBy, &c.ResolvedAt, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return PageComment{}, err
	}
	if len(meta) == 0 {
		c.AnchorMeta = json.RawMessage(`{}`)
	} else {
		c.AnchorMeta = json.RawMessage(meta)
	}
	c.Author = h.buildAuthor(ctx, c.AuthorID, uName, uColor, avB, avBk, avK, avCT)
	return c, nil
}

func (h *Handler) fetchComment(ctx context.Context, pageID, commentID uuid.UUID) (PageComment, error) {
	row := h.db.QueryRow(ctx, commentSelectSQL+`
		WHERE c.id = $1 AND c.page_id = $2
	`, commentID, pageID)
	c, err := h.scanComment(ctx, row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PageComment{}, httpx.NotFound("comment not found")
		}
		return PageComment{}, err
	}
	return c, nil
}

// ListComments lists comments for a page with optional ?resolved=true|false filter.
func (h *Handler) ListComments(w http.ResponseWriter, r *http.Request) {
	pm, _, _, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawResolved := strings.TrimSpace(r.URL.Query().Get("resolved"))
	query := commentSelectSQL + ` WHERE c.page_id = $1`
	args := []any{pm.id}
	switch rawResolved {
	case "":
	case "true":
		query += ` AND c.is_resolved = TRUE`
	case "false":
		query += ` AND c.is_resolved = FALSE`
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_FILTER", "resolved must be true or false"))
		return
	}
	query += ` ORDER BY c.created_at ASC, c.id ASC`

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PageComment, 0)
	for rows.Next() {
		c, scanErr := h.scanComment(r.Context(), rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

// CreateComment creates a root or reply comment on a page.
func (h *Handler) CreateComment(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createCommentRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	body := strings.TrimSpace(req.Body)
	if body == "" || utf8.RuneCountInString(body) > maxCommentBodyRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 10000 characters"))
		return
	}
	anchorText := strings.TrimSpace(req.AnchorText)
	if utf8.RuneCountInString(anchorText) > maxAnchorTextRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ANCHOR_TEXT", "anchor_text must be at most 500 characters"))
		return
	}
	anchorMeta, err := validateAnchorMeta(req.AnchorMeta)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	if req.ParentID != nil {
		var exists bool
		if err := h.db.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM page_comments WHERE id = $1 AND page_id = $2)
		`, *req.ParentID, pm.id).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "parent comment not found on this page"))
			return
		}
	}

	commentID := id.New()
	if _, err := h.db.Exec(ctx, `
		INSERT INTO page_comments (id, page_id, parent_id, author_id, anchor_text, anchor_meta, body)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, commentID, pm.id, req.ParentID, principal.UserID, anchorText, []byte(anchorMeta), body); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchComment(ctx, pm.id, commentID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page.comment_created", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

// UpdateComment updates a comment if the caller is its author or a scope admin.
func (h *Handler) UpdateComment(w http.ResponseWriter, r *http.Request) {
	pm, access, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	cur, err := h.fetchComment(ctx, pm.id, commentID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	isAuthor := cur.AuthorID != nil && *cur.AuthorID == principal.UserID
	if !isAuthor && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or admins can edit this comment"))
		return
	}

	var req updateCommentRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	newBody := cur.Body
	if req.Body != nil {
		b := strings.TrimSpace(*req.Body)
		if b == "" || utf8.RuneCountInString(b) > maxCommentBodyRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 10000 characters"))
			return
		}
		newBody = b
	}
	newAnchorText := cur.AnchorText
	if req.AnchorText != nil {
		at := strings.TrimSpace(*req.AnchorText)
		if utf8.RuneCountInString(at) > maxAnchorTextRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ANCHOR_TEXT", "anchor_text must be at most 500 characters"))
			return
		}
		newAnchorText = at
	}
	newAnchorMeta := cur.AnchorMeta
	if req.AnchorMeta != nil {
		validated, mErr := validateAnchorMeta(req.AnchorMeta)
		if mErr != nil {
			httpx.WriteError(w, mErr)
			return
		}
		newAnchorMeta = validated
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE page_comments
		SET body = $1, anchor_text = $2, anchor_meta = $3, updated_at = NOW()
		WHERE id = $4 AND page_id = $5
	`, newBody, newAnchorText, []byte(newAnchorMeta), commentID, pm.id); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchComment(ctx, pm.id, commentID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page.comment_updated", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// DeleteComment removes a comment (and its replies) if the caller is its author or a scope admin.
func (h *Handler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	pm, access, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	cur, err := h.fetchComment(ctx, pm.id, commentID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	isAuthor := cur.AuthorID != nil && *cur.AuthorID == principal.UserID
	if !isAuthor && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or admins can delete this comment"))
		return
	}

	tag, err := h.db.Exec(ctx, `
		DELETE FROM page_comments WHERE id = $1 AND page_id = $2
	`, commentID, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("comment not found"))
		return
	}

	h.publishEvent(ctx, "page.comment_deleted", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": commentID})
}

// ResolveComment resolves or reopens a comment thread.
func (h *Handler) ResolveComment(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req resolveCommentRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	resolved := true
	if req.IsResolved != nil {
		resolved = *req.IsResolved
	}

	ctx := r.Context()
	var resolvedBy *uuid.UUID
	var resolvedAt *time.Time
	if resolved {
		uid := principal.UserID
		now := time.Now().UTC()
		resolvedBy = &uid
		resolvedAt = &now
	}

	tag, err := h.db.Exec(ctx, `
		UPDATE page_comments
		SET is_resolved = $1, resolved_by = $2, resolved_at = $3, updated_at = NOW()
		WHERE id = $4 AND page_id = $5
	`, resolved, resolvedBy, resolvedAt, commentID, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("comment not found"))
		return
	}

	updated, err := h.fetchComment(ctx, pm.id, commentID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page.comment_resolved", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, updated)
}
