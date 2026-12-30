package pageext

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

// PageVersionSummary represents version metadata returned in list responses.
type PageVersionSummary struct {
	ID            uuid.UUID      `json:"id"`
	PageID        uuid.UUID      `json:"page_id"`
	VersionNumber int            `json:"version_number"`
	Title         string         `json:"title"`
	ContentLength int            `json:"content_length"`
	EditedBy      *uuid.UUID     `json:"edited_by"`
	Editor        *AuthorSummary `json:"editor"`
	CreatedAt     time.Time      `json:"created_at"`
}

// PageVersion represents a full page snapshot.
type PageVersion struct {
	ID            uuid.UUID      `json:"id"`
	PageID        uuid.UUID      `json:"page_id"`
	VersionNumber int            `json:"version_number"`
	Title         string         `json:"title"`
	Content       string         `json:"content"`
	EditedBy      *uuid.UUID     `json:"edited_by"`
	Editor        *AuthorSummary `json:"editor"`
	CreatedAt     time.Time      `json:"created_at"`
}

// RestoreVersionResult summarizes a version restore operation.
type RestoreVersionResult struct {
	PageID                     uuid.UUID `json:"page_id"`
	RestoredFromVersionID      uuid.UUID `json:"restored_from_version_id"`
	RestoredFromVersionNumber  int       `json:"restored_from_version_number"`
	BackupVersionID            uuid.UUID `json:"backup_version_id"`
	BackupVersionNumber        int       `json:"backup_version_number"`
	Title                      string    `json:"title"`
	Content                    string    `json:"content"`
}

func (h *Handler) fetchVersion(ctx context.Context, pageID, versionID uuid.UUID) (PageVersion, error) {
	var v PageVersion
	var uName, uColor, avB, avBk, avK, avCT *string
	err := h.db.QueryRow(ctx, `
		SELECT pv.id, pv.page_id, pv.version_number, pv.title, pv.content, pv.edited_by,
		       u.name, u.avatar_color, u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       pv.created_at
		FROM page_versions pv
		LEFT JOIN users u ON u.id = pv.edited_by
		WHERE pv.id = $1 AND pv.page_id = $2
	`, versionID, pageID).Scan(
		&v.ID, &v.PageID, &v.VersionNumber, &v.Title, &v.Content, &v.EditedBy,
		&uName, &uColor, &avB, &avBk, &avK, &avCT,
		&v.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PageVersion{}, httpx.NotFound("version not found")
		}
		return PageVersion{}, err
	}
	v.Editor = h.buildAuthor(ctx, v.EditedBy, uName, uColor, avB, avBk, avK, avCT)
	return v, nil
}

// ListVersions returns paginated version history metadata for a page.
func (h *Handler) ListVersions(w http.ResponseWriter, r *http.Request) {
	pm, _, _, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	limit, offset := httpx.ParsePagination(r, 50, 200)

	ctx := r.Context()
	var total int64
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM page_versions WHERE page_id = $1
	`, pm.id).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT pv.id, pv.page_id, pv.version_number, pv.title, octet_length(pv.content), pv.edited_by,
		       u.name, u.avatar_color, u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       pv.created_at
		FROM page_versions pv
		LEFT JOIN users u ON u.id = pv.edited_by
		WHERE pv.page_id = $1
		ORDER BY pv.version_number DESC
		LIMIT $2 OFFSET $3
	`, pm.id, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PageVersionSummary, 0)
	for rows.Next() {
		var s PageVersionSummary
		var uName, uColor, avB, avBk, avK, avCT *string
		if scanErr := rows.Scan(
			&s.ID, &s.PageID, &s.VersionNumber, &s.Title, &s.ContentLength, &s.EditedBy,
			&uName, &uColor, &avB, &avBk, &avK, &avCT,
			&s.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		s.Editor = h.buildAuthor(ctx, s.EditedBy, uName, uColor, avB, avBk, avK, avCT)
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

// CreateVersion snapshots the current page title and content with an auto-incremented version_number.
func (h *Handler) CreateVersion(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, true)
	if err != nil {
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

	// Lock the page row to serialize concurrent version_number increments.
	var curTitle, curContent string
	if err := tx.QueryRow(ctx, `
		SELECT title, content FROM pages WHERE id = $1 AND workspace_id = $2 FOR UPDATE
	`, pm.id, pm.workspaceID).Scan(&curTitle, &curContent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var nextNum int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(version_number), 0) + 1 FROM page_versions WHERE page_id = $1
	`, pm.id).Scan(&nextNum); err != nil {
		httpx.WriteError(w, err)
		return
	}

	versionID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO page_versions (id, page_id, version_number, title, content, edited_by)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, versionID, pm.id, nextNum, curTitle, curContent, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchVersion(ctx, pm.id, versionID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page.version_created", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

// GetVersion returns a single full page version snapshot.
func (h *Handler) GetVersion(w http.ResponseWriter, r *http.Request) {
	pm, _, _, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	versionID, err := httpx.ParseUUIDParam(r, "versionId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	v, err := h.fetchVersion(r.Context(), pm.id, versionID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

// RestoreVersion snapshots the current page content before restoring the selected version inside a transaction.
func (h *Handler) RestoreVersion(w http.ResponseWriter, r *http.Request) {
	pm, access, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	versionID, err := httpx.ParseUUIDParam(r, "versionId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if pm.isLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be edited by admins"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curTitle, curContent string
	var curLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT title, content, is_locked FROM pages WHERE id = $1 AND workspace_id = $2 FOR UPDATE
	`, pm.id, pm.workspaceID).Scan(&curTitle, &curContent, &curLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if curLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be edited by admins"))
		return
	}

	var targetNum int
	var targetTitle, targetContent string
	if err := tx.QueryRow(ctx, `
		SELECT version_number, title, content
		FROM page_versions
		WHERE id = $1 AND page_id = $2
	`, versionID, pm.id).Scan(&targetNum, &targetTitle, &targetContent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("version not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var backupNum int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(version_number), 0) + 1 FROM page_versions WHERE page_id = $1
	`, pm.id).Scan(&backupNum); err != nil {
		httpx.WriteError(w, err)
		return
	}

	backupID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO page_versions (id, page_id, version_number, title, content, edited_by)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, backupID, pm.id, backupNum, curTitle, curContent, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(ctx, `
		UPDATE pages
		SET title = $1, content = $2, updated_by = $3, updated_at = NOW()
		WHERE id = $4 AND workspace_id = $5
	`, targetTitle, targetContent, principal.UserID, pm.id, pm.workspaceID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if syncErr := SyncLinksFromMarkdownForUser(ctx, h.db, pm.workspaceID, pm.id, principal.UserID, targetContent); syncErr != nil {
		slog.Warn("failed to sync page links after version restore", "page_id", pm.id, "err", syncErr)
	}

	h.publishEvent(ctx, "page.version_created", pm.workspaceID, pm.projectID, &pm.id)
	h.publishEvent(ctx, "page.updated", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, RestoreVersionResult{
		PageID:                    pm.id,
		RestoredFromVersionID:     versionID,
		RestoredFromVersionNumber: targetNum,
		BackupVersionID:           backupID,
		BackupVersionNumber:       backupNum,
		Title:                     targetTitle,
		Content:                   targetContent,
	})
}
