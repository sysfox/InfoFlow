package pageext

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	ShareTokenPrefix = "if_ps_"
	maxShareTokenLen = 256
	maxShareHours    = 24 * 365 * 5 // 5 years
)

// PageShareItem is the management view of a share link (never exposes token_hash).
type PageShareItem struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	PageID      uuid.UUID  `json:"page_id"`
	Permission  string     `json:"permission"`
	IsEnabled   bool       `json:"is_enabled"`
	ExpiresAt   *time.Time `json:"expires_at"`
	CreatedBy   *uuid.UUID `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type createShareRequest struct {
	Permission     string     `json:"permission"`
	IsEnabled      *bool      `json:"is_enabled"`
	ExpiresInHours *int       `json:"expires_in_hours"`
	ExpiresAt      *time.Time `json:"expires_at"`
}

type createShareResponse struct {
	Token string        `json:"token"`
	Share PageShareItem `json:"share"`
}

// PublicPageView is the strictly sanitized payload returned for public read-only shares.
// Never expose internal IDs, workspace/project IDs, author info, emails, or share metadata.
type PublicPageView struct {
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListShares lists share links for a page (restricted to users with write access).
func (h *Handler) ListShares(w http.ResponseWriter, r *http.Request) {
	pm, access, _, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if access.wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot manage page share links"))
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, page_id, permission, is_enabled, expires_at, created_by, created_at, updated_at
		FROM page_shares
		WHERE workspace_id = $1 AND page_id = $2
		ORDER BY created_at DESC
	`, pm.workspaceID, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PageShareItem, 0)
	for rows.Next() {
		var s PageShareItem
		if scanErr := rows.Scan(
			&s.ID, &s.WorkspaceID, &s.PageID, &s.Permission, &s.IsEnabled,
			&s.ExpiresAt, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt,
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

func validateCanCreateShare(pm pageMeta, access scopeAccess) error {
	if access.wsRole == auth.RoleGuest {
		return httpx.Forbidden("FORBIDDEN", "guests cannot create public share links")
	}
	if !access.canWrite {
		return httpx.Forbidden("FORBIDDEN", "insufficient permissions to create share links")
	}
	if pm.isLocked {
		return httpx.Forbidden("PAGE_LOCKED", "locked pages cannot be shared publicly")
	}
	return nil
}

// CreateShare creates a public read-only share link, stores only the SHA-256 token_hash,
// and returns the plaintext token ONCE.
func (h *Handler) CreateShare(w http.ResponseWriter, r *http.Request) {
	pm, access, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateCanCreateShare(pm, access); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createShareRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	permission := strings.TrimSpace(req.Permission)
	if permission == "" {
		permission = "view"
	}
	if permission != "view" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PERMISSION", "only 'view' share permission is supported"))
		return
	}

	isEnabled := true
	if req.IsEnabled != nil {
		isEnabled = *req.IsEnabled
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := req.ExpiresAt.UTC()
		if !t.After(time.Now().UTC()) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_EXPIRY", "expires_at must be in the future"))
			return
		}
		expiresAt = &t
	} else if req.ExpiresInHours != nil {
		hours := *req.ExpiresInHours
		if hours < 1 || hours > maxShareHours {
			httpx.WriteError(w, httpx.BadRequest("INVALID_EXPIRY", "expires_in_hours must be between 1 and 43800"))
			return
		}
		t := time.Now().UTC().Add(time.Duration(hours) * time.Hour)
		expiresAt = &t
	}

	rawToken, tokenHash, err := auth.GenerateOpaqueToken(ShareTokenPrefix)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var item PageShareItem
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO page_shares (id, workspace_id, page_id, token_hash, permission, is_enabled, expires_at, created_by)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8
		FROM pages
		WHERE id = $3 AND workspace_id = $2 AND is_locked = FALSE
		RETURNING id, workspace_id, page_id, permission, is_enabled, expires_at, created_by, created_at, updated_at
	`, id.New(), pm.workspaceID, pm.id, tokenHash, permission, isEnabled, expiresAt, principal.UserID).Scan(
		&item.ID, &item.WorkspaceID, &item.PageID, &item.Permission, &item.IsEnabled,
		&item.ExpiresAt, &item.CreatedBy, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "locked pages cannot be shared publicly"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.publishEvent(r.Context(), "page.share_created", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusCreated, createShareResponse{
		Token: rawToken,
		Share: item,
	})
}

// DeleteShare revokes and deletes a page share link.
func (h *Handler) DeleteShare(w http.ResponseWriter, r *http.Request) {
	pm, access, _, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if access.wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot manage page share links"))
		return
	}
	shareID, err := httpx.ParseUUIDParam(r, "shareId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM page_shares
		WHERE id = $1 AND page_id = $2 AND workspace_id = $3
	`, shareID, pm.id, pm.workspaceID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("share link not found"))
		return
	}

	h.publishEvent(r.Context(), "page.share_deleted", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": shareID})
}

// ViewPublicShare serves a strictly sanitized read-only view of a shared page.
func (h *Handler) ViewPublicShare(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if token == "" || len(token) > maxShareTokenLen {
		httpx.WriteError(w, httpx.NotFound("shared page not found"))
		return
	}

	tokenHash := auth.HashToken(token)
	var view PublicPageView
	err := h.db.QueryRow(r.Context(), `
		SELECT p.title, p.content, p.updated_at
		FROM page_shares s
		JOIN pages p ON p.id = s.page_id AND p.workspace_id = s.workspace_id
		WHERE s.token_hash = $1
		  AND s.is_enabled = TRUE
		  AND p.is_locked = FALSE
		  AND (s.expires_at IS NULL OR s.expires_at > NOW())
	`, tokenHash).Scan(&view.Title, &view.Content, &view.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("shared page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	httpx.WriteJSON(w, http.StatusOK, view)
}
