package attachment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/infoflow/infoflow/backend/internal/db"
)

const (
	defaultMaxUploadBytes int64 = 20 << 20 // 20 MiB
	signedURLTTL                = 10 * time.Minute
)

type Handler struct {
	db             *db.Manager
	store          storage.ObjectStore
	signingSecret  string
	maxUploadBytes int64
}

func NewHandler(db *db.Manager, store storage.ObjectStore, signingSecret string, maxUploadBytes int64) *Handler {
	if maxUploadBytes <= 0 {
		maxUploadBytes = defaultMaxUploadBytes
	}
	return &Handler{
		db:             db,
		store:          store,
		signingSecret:  signingSecret,
		maxUploadBytes: maxUploadBytes,
	}
}

type Attachment struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   *uuid.UUID `json:"project_id"`
	IssueID     *uuid.UUID `json:"issue_id"`
	PageID      *uuid.UUID `json:"page_id"`
	Filename    string     `json:"filename"`
	ContentType string     `json:"content_type"`
	SizeBytes   int64      `json:"size_bytes"`
	UploadedBy  uuid.UUID  `json:"uploaded_by"`
	CreatedAt   time.Time  `json:"created_at"`
}

type attachmentRow struct {
	Attachment
	StorageKey string
}

func parseOptionalUUIDForm(r *http.Request, field string) (*uuid.UUID, error) {
	raw := strings.TrimSpace(r.FormValue(field))
	if raw == "" {
		return nil, nil
	}
	u, err := id.Parse(raw)
	if err != nil {
		return nil, httpx.BadRequest("INVALID_ID", fmt.Sprintf("invalid %s identifier", field))
	}
	return &u, nil
}

func sanitizeFilename(name string) string {
	// Normalize Windows and POSIX separators before taking base name.
	name = strings.ReplaceAll(name, "\\", "/")
	base := filepath.Base(name)
	var b strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || r == '"' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}
	runes := []rune(cleaned)
	if len(runes) > 255 {
		cleaned = string(runes[:255])
	}
	return cleaned
}

func sanitizedExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" || !strings.HasPrefix(ext, ".") {
		return ""
	}
	body := ext[1:]
	if len(body) == 0 || len(body) > 16 {
		return ""
	}
	for _, r := range body {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return "." + body
}

func isSafeInlineImage(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func isActiveMarkupType(mediaType string) bool {
	switch mediaType {
	case "image/svg+xml", "text/html", "application/xhtml+xml", "text/xml", "application/xml":
		return true
	default:
		return false
	}
}

func detectContentType(headerCT string, sniff []byte) string {
	sniffed := ""
	if len(sniff) > 0 {
		if mt, _, err := mime.ParseMediaType(http.DetectContentType(sniff)); err == nil && mt != "" {
			sniffed = strings.ToLower(mt)
		}
	}
	if headerCT != "" {
		if mt, _, err := mime.ParseMediaType(headerCT); err == nil && mt != "" && mt != "application/octet-stream" {
			mt = strings.ToLower(mt)
			// Only trust a safe inline image claim if the sniffed bytes agree.
			if isSafeInlineImage(mt) && sniffed != "" && sniffed != mt {
				return sniffed
			}
			return mt
		}
	}
	if sniffed != "" {
		return sniffed
	}
	return "application/octet-stream"
}

func (h *Handler) fetchAttachment(ctx context.Context, wsID, attID uuid.UUID) (attachmentRow, error) {
	var row attachmentRow
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, issue_id, page_id,
		       filename, content_type, size_bytes, storage_key, uploaded_by, created_at
		FROM attachments
		WHERE id = $1 AND workspace_id = $2
	`, attID, wsID).Scan(
		&row.ID, &row.WorkspaceID, &row.ProjectID, &row.IssueID, &row.PageID,
		&row.Filename, &row.ContentType, &row.SizeBytes, &row.StorageKey, &row.UploadedBy, &row.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return attachmentRow{}, httpx.NotFound("attachment not found")
		}
		return attachmentRow{}, err
	}
	return row, nil
}

func (h *Handler) checkReadAccess(ctx context.Context, wsID uuid.UUID, projectID *uuid.UUID, userID uuid.UUID) error {
	if projectID != nil {
		_, err := auth.GetProjectAccess(ctx, h.db, wsID, *projectID, userID)
		return err
	}
	wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
	if err != nil {
		return err
	}
	if wsRole == auth.RoleGuest {
		return httpx.NotFound("attachment not found")
	}
	return nil
}

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	// Enforce workspace membership & non-guest authorization BEFORE buffering multipart upload bodies.
	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests do not have permission to upload attachments"))
		return
	}

	// Enforce upload limit with small headroom for multipart headers/fields.
	r.Body = http.MaxBytesReader(w, r.Body, h.maxUploadBytes+(1<<20))
	memLimit := min(h.maxUploadBytes, int64(8<<20))
	if err := r.ParseMultipartForm(memLimit); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
				fmt.Sprintf("file exceeds maximum allowed size of %d bytes", h.maxUploadBytes)))
			return
		}
		httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "invalid multipart upload: "+err.Error()))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	reqProjectID, err := parseOptionalUUIDForm(r, "project_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := parseOptionalUUIDForm(r, "issue_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pageID, err := parseOptionalUUIDForm(r, "page_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	effectiveProjectID := reqProjectID
	hasScopeCheck := false

	if issueID != nil {
		var issueProjID uuid.UUID
		err := h.db.QueryRow(r.Context(), `
			SELECT project_id FROM issues WHERE id = $1 AND workspace_id = $2
		`, *issueID, wsID).Scan(&issueProjID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.NotFound("issue not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		if effectiveProjectID != nil && *effectiveProjectID != issueProjID {
			httpx.WriteError(w, httpx.BadRequest("PROJECT_MISMATCH", "issue does not belong to specified project_id"))
			return
		}
		effectiveProjectID = &issueProjID
		access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, issueProjID, principal.UserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !access.CanWrite {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to upload to this issue"))
			return
		}
		hasScopeCheck = true
	}

	if pageID != nil {
		var pageProjID *uuid.UUID
		err := h.db.QueryRow(r.Context(), `
			SELECT project_id FROM pages WHERE id = $1 AND workspace_id = $2
		`, *pageID, wsID).Scan(&pageProjID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.NotFound("page not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		if hasScopeCheck || effectiveProjectID != nil {
			same := (effectiveProjectID == nil && pageProjID == nil) ||
				(effectiveProjectID != nil && pageProjID != nil && *effectiveProjectID == *pageProjID)
			if !same {
				httpx.WriteError(w, httpx.BadRequest("PROJECT_MISMATCH", "page does not belong to the same project scope"))
				return
			}
		}
		effectiveProjectID = pageProjID
		if pageProjID == nil {
			wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if wsRole == auth.RoleGuest {
				httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot upload to workspace pages"))
				return
			}
		} else {
			access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, *pageProjID, principal.UserID)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if !access.CanWrite {
				httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to upload to this page"))
				return
			}
		}
		hasScopeCheck = true
	}

	if !hasScopeCheck {
		if effectiveProjectID != nil {
			access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, *effectiveProjectID, principal.UserID)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if !access.CanWrite {
				httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to upload to this project"))
				return
			}
		} else {
			wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if wsRole == auth.RoleGuest {
				httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot upload unlinked attachments"))
				return
			}
		}
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "multipart field 'file' is required"))
		return
	}
	defer file.Close()

	filename := sanitizeFilename(header.Filename)
	storageKey := id.New().String() + sanitizedExt(filename)

	sniffBuf := make([]byte, 512)
	sniffLen, readErr := io.ReadFull(file, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		httpx.WriteError(w, readErr)
		return
	}
	sniff := sniffBuf[:sniffLen]
	contentType := detectContentType(header.Header.Get("Content-Type"), sniff)

	sizeBytes, err := h.store.Put(r.Context(), storageKey, io.MultiReader(bytes.NewReader(sniff), file), h.maxUploadBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeds maximum allowed size") {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
				fmt.Sprintf("file exceeds maximum allowed size of %d bytes", h.maxUploadBytes)))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	attID := id.New()
	var created Attachment
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO attachments (id, workspace_id, project_id, issue_id, page_id, filename, content_type, size_bytes, storage_key, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, workspace_id, project_id, issue_id, page_id, filename, content_type, size_bytes, uploaded_by, created_at
	`, attID, wsID, effectiveProjectID, issueID, pageID, filename, contentType, sizeBytes, storageKey, principal.UserID).Scan(
		&created.ID, &created.WorkspaceID, &created.ProjectID, &created.IssueID, &created.PageID,
		&created.Filename, &created.ContentType, &created.SizeBytes, &created.UploadedBy, &created.CreatedAt,
	)
	if err != nil {
		_ = h.store.Delete(r.Context(), storageKey)
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Sign(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	attID, err := httpx.ParseUUIDParam(r, "attachmentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	att, err := h.fetchAttachment(r.Context(), wsID, attID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkReadAccess(r.Context(), wsID, att.ProjectID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	exp := time.Now().Add(signedURLTTL).Unix()
	sig := storage.SignAttachment(h.signingSecret, wsID.String(), attID.String(), exp)
	url := fmt.Sprintf("/api/v1/workspaces/%s/attachments/%s?exp=%d&sig=%s", wsID, attID, exp, sig)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"url": url,
		"exp": exp,
	})
}

func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	attID, err := httpx.ParseUUIDParam(r, "attachmentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	expRaw := r.URL.Query().Get("exp")
	sig := r.URL.Query().Get("sig")
	sigValid := storage.VerifyAttachmentSignature(h.signingSecret, wsID.String(), attID.String(), expRaw, sig)

	var principal auth.Principal
	if !sigValid {
		var ok bool
		principal, ok = auth.PrincipalFromContext(r.Context())
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication or valid signature required"))
			return
		}
	}

	att, err := h.fetchAttachment(r.Context(), wsID, attID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if !sigValid {
		if err := h.checkReadAccess(r.Context(), wsID, att.ProjectID, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	rc, err := h.store.Open(r.Context(), att.StorageKey)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httpx.WriteError(w, httpx.NotFound("attachment file not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	defer rc.Close()

	mediaType := "application/octet-stream"
	if mt, _, parseErr := mime.ParseMediaType(att.ContentType); parseErr == nil && mt != "" {
		mediaType = strings.ToLower(mt)
	}

	disposition := "attachment"
	serveContentType := mediaType
	if isSafeInlineImage(mediaType) {
		disposition = "inline"
	} else if isActiveMarkupType(mediaType) {
		serveContentType = "application/octet-stream"
	}

	safeName := sanitizeFilename(att.Filename)
	cd := mime.FormatMediaType(disposition, map[string]string{"filename": safeName})
	if cd == "" {
		cd = disposition
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", serveContentType)
	w.Header().Set("Content-Disposition", cd)
	w.Header().Set("Cache-Control", "private, max-age=300")
	if att.SizeBytes >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(att.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	attID, err := httpx.ParseUUIDParam(r, "attachmentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	att, err := h.fetchAttachment(r.Context(), wsID, attID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if att.ProjectID != nil {
		access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, *att.ProjectID, principal.UserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !access.CanWrite {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete this attachment"))
			return
		}
	} else {
		wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if wsRole == auth.RoleGuest || (att.UploadedBy != principal.UserID && !auth.IsWorkspaceManager(wsRole)) {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete this attachment"))
			return
		}
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM attachments WHERE id = $1 AND workspace_id = $2
	`, attID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := h.store.Delete(r.Context(), att.StorageKey); err != nil {
		slog.Warn("failed to remove attachment object from storage", "attachment_id", attID, "storage_key", att.StorageKey, "err", err)
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": attID})
}
