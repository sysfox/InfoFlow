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
	svc            storage.Service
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

// WithStorageService attaches the unified storage.Service (S3/COS + EdgeOne + local fallback)
// and registers the "attachments" S3 UsageProvider when svc is non-nil.
func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	if svc != nil {
		svc.RegisterUsageProvider(attachmentUsageProvider{db: h.db})
	}
	return h
}

type attachmentUsageProvider struct {
	db *db.Manager
}

func (p attachmentUsageProvider) Name() string { return "attachments" }

func (p attachmentUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM attachments
		WHERE storage_backend = 's3' AND ($1 = '' OR storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

type Attachment struct {
	ID              uuid.UUID  `json:"id"`
	WorkspaceID     uuid.UUID  `json:"workspace_id"`
	ProjectID       *uuid.UUID `json:"project_id"`
	IssueID         *uuid.UUID `json:"issue_id"`
	PageID          *uuid.UUID `json:"page_id"`
	Filename        string     `json:"filename"`
	ContentType     string     `json:"content_type"`
	SizeBytes       int64      `json:"size_bytes"`
	StorageBackend  string     `json:"storage_backend,omitempty"`
	StorageCategory string     `json:"storage_category,omitempty"`
	StorageBucket   string     `json:"storage_bucket,omitempty"`
	UploadedBy      uuid.UUID  `json:"uploaded_by"`
	CreatedAt       time.Time  `json:"created_at"`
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

var allowedUploadFormFields = map[string]bool{
	"project_id": true,
	"issue_id":   true,
	"page_id":    true,
}

func validateBindingFormFields(r *http.Request) error {
	if r == nil || r.MultipartForm == nil {
		return nil
	}
	for field := range r.MultipartForm.Value {
		if !allowedUploadFormFields[field] {
			return httpx.BadRequest(
				"INVALID_FIELD",
				fmt.Sprintf("unsupported binding field %q; use project_id, issue_id, or page_id", field),
			)
		}
	}
	return nil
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
		       filename, content_type, size_bytes, storage_key,
		       storage_backend, storage_category, storage_bucket,
		       uploaded_by, created_at
		FROM attachments
		WHERE id = $1 AND workspace_id = $2
	`, attID, wsID).Scan(
		&row.ID, &row.WorkspaceID, &row.ProjectID, &row.IssueID, &row.PageID,
		&row.Filename, &row.ContentType, &row.SizeBytes, &row.StorageKey,
		&row.StorageBackend, &row.StorageCategory, &row.StorageBucket,
		&row.UploadedBy, &row.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return attachmentRow{}, httpx.NotFound("attachment not found")
		}
		return attachmentRow{}, err
	}
	if row.StorageBackend == "" {
		row.StorageBackend = storage.BackendLocal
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

	if err := validateBindingFormFields(r); err != nil {
		httpx.WriteError(w, err)
		return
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
		var pageLocked bool
		err := h.db.QueryRow(r.Context(), `
			SELECT project_id, is_locked FROM pages WHERE id = $1 AND workspace_id = $2
		`, *pageID, wsID).Scan(&pageProjID, &pageLocked)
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
			if pageLocked && !auth.IsWorkspaceManager(wsRole) {
				httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and only admins can upload attachments"))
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
			if pageLocked && !access.CanAdmin {
				httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and only admins can upload attachments"))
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
	ext := storage.SanitizedExt(filename)

	sniffBuf := make([]byte, 512)
	sniffLen, readErr := io.ReadFull(file, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		httpx.WriteError(w, readErr)
		return
	}
	sniff := sniffBuf[:sniffLen]
	sniffedMIME := ""
	if len(sniff) > 0 {
		if mt, _, err := mime.ParseMediaType(http.DetectContentType(sniff)); err == nil && mt != "" {
			sniffedMIME = strings.ToLower(strings.TrimSpace(mt))
		}
	}
	contentType := detectContentType(header.Header.Get("Content-Type"), sniff)
	category := storage.ClassifyAttachment(contentType, ext)
	attID := id.New()
	bodyReader := io.MultiReader(bytes.NewReader(sniff), file)

	var (
		storageKey     string
		storageBackend = storage.BackendLocal
		storageBucket  string
		sizeBytes      int64
		storedRef      storage.ObjectRef
	)
	if h.svc != nil && h.svc.IsWriteS3() {
		key, buildErr := h.svc.BuildKey(storage.KeySpec{
			Domain:    storage.DomainAttachments,
			Kind:      category,
			ScopeID:   wsID.String(),
			CreatedAt: time.Now().UTC(),
			ObjectID:  attID.String(),
			Ext:       ext,
		})
		if buildErr != nil {
			httpx.WriteError(w, buildErr)
			return
		}
		safeCT, safeCD := storage.SafeAttachmentHeaders(contentType, ext, filename)
		ref, n, putErr := h.svc.PutObject(r.Context(), key, bodyReader, storage.PutOptions{
			ContentType:        safeCT,
			ContentDisposition: safeCD,
			MaxBytes:           h.maxUploadBytes,
		})
		if putErr != nil {
			if strings.Contains(putErr.Error(), "exceeds maximum allowed size") {
				httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
					fmt.Sprintf("file exceeds maximum allowed size of %d bytes", h.maxUploadBytes)))
				return
			}
			httpx.WriteError(w, putErr)
			return
		}
		if h.svc.ModerationEnabled() && (category == storage.CategoryImages || storage.IsSafeInlineImage(sniffedMIME)) {
			if _, modErr := h.svc.ModerateImage(r.Context(), ref); modErr != nil {
				_ = h.svc.DeleteObject(r.Context(), ref)
				httpx.WriteError(w, modErr)
				return
			}
		}
		storedRef = ref
		storageKey = ref.Key
		storageBackend = ref.Backend
		storageBucket = ref.Bucket
		sizeBytes = n
	} else {
		storageKey = id.New().String() + ext
		var putErr error
		if h.store != nil {
			sizeBytes, putErr = h.store.Put(r.Context(), storageKey, bodyReader, h.maxUploadBytes)
			storedRef = storage.ObjectRef{Backend: storage.BackendLocal, Key: storageKey}
		} else if h.svc != nil {
			var ref storage.ObjectRef
			ref, sizeBytes, putErr = h.svc.PutObject(r.Context(), storageKey, bodyReader, storage.PutOptions{
				MaxBytes: h.maxUploadBytes,
			})
			storedRef = ref
			storageBackend = ref.Backend
			storageBucket = ref.Bucket
			if ref.Key != "" {
				storageKey = ref.Key
			}
		} else {
			httpx.WriteError(w, storage.ErrNotConfigured)
			return
		}
		if putErr != nil {
			if strings.Contains(putErr.Error(), "exceeds maximum allowed size") {
				httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
					fmt.Sprintf("file exceeds maximum allowed size of %d bytes", h.maxUploadBytes)))
				return
			}
			httpx.WriteError(w, putErr)
			return
		}
	}

	var created Attachment
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO attachments (
			id, workspace_id, project_id, issue_id, page_id,
			filename, content_type, size_bytes, storage_key,
			storage_backend, storage_category, storage_bucket, uploaded_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, workspace_id, project_id, issue_id, page_id,
		          filename, content_type, size_bytes,
		          storage_backend, storage_category, storage_bucket,
		          uploaded_by, created_at
	`, attID, wsID, effectiveProjectID, issueID, pageID, filename, contentType, sizeBytes, storageKey, storageBackend, category, storageBucket, principal.UserID).Scan(
		&created.ID, &created.WorkspaceID, &created.ProjectID, &created.IssueID, &created.PageID,
		&created.Filename, &created.ContentType, &created.SizeBytes,
		&created.StorageBackend, &created.StorageCategory, &created.StorageBucket,
		&created.UploadedBy, &created.CreatedAt,
	)
	if err != nil {
		if storedRef.Backend == storage.BackendS3 && h.svc != nil {
			_ = h.svc.DeleteObject(r.Context(), storedRef)
		} else if h.store != nil {
			_ = h.store.Delete(r.Context(), storageKey)
		} else if h.svc != nil {
			_ = h.svc.DeleteObject(r.Context(), storedRef)
		}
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

	if att.StorageBackend == storage.BackendS3 {
		if h.svc == nil {
			httpx.WriteError(w, storage.ErrNotConfigured)
			return
		}
		safeCT, safeCD := storage.SafeAttachmentHeaders(att.ContentType, storage.SanitizedExt(att.Filename), att.Filename)
		signedURL, expiresAt, err := h.svc.SignDownloadURL(r.Context(), storage.ObjectRef{
			Backend: att.StorageBackend,
			Bucket:  att.StorageBucket,
			Key:     att.StorageKey,
		}, storage.PresignOptions{
			ContentType:        safeCT,
			ContentDisposition: safeCD,
		})
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"url":        signedURL,
			"exp":        expiresAt.Unix(),
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
		})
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

	if att.StorageBackend == storage.BackendS3 {
		if h.svc == nil {
			httpx.WriteError(w, storage.ErrNotConfigured)
			return
		}
		safeCT, safeCD := storage.SafeAttachmentHeaders(att.ContentType, storage.SanitizedExt(att.Filename), att.Filename)
		signedURL, _, err := h.svc.SignDownloadURL(r.Context(), storage.ObjectRef{
			Backend: att.StorageBackend,
			Bucket:  att.StorageBucket,
			Key:     att.StorageKey,
		}, storage.PresignOptions{
			ContentType:        safeCT,
			ContentDisposition: safeCD,
		})
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		http.Redirect(w, r, signedURL, http.StatusFound)
		return
	}

	var rc io.ReadCloser
	if h.store != nil {
		rc, err = h.store.Open(r.Context(), att.StorageKey)
	} else if h.svc != nil {
		rc, err = h.svc.OpenObject(r.Context(), storage.ObjectRef{Backend: storage.BackendLocal, Key: att.StorageKey})
	} else {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrObjectNotFound) {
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

	pageLocked := false
	if att.PageID != nil {
		if err := h.db.QueryRow(r.Context(), `
			SELECT is_locked FROM pages WHERE id = $1 AND workspace_id = $2
		`, *att.PageID, wsID).Scan(&pageLocked); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, err)
			return
		}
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
		if pageLocked && !access.CanAdmin {
			httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and only admins can delete its attachments"))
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
		if pageLocked && !auth.IsWorkspaceManager(wsRole) {
			httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and only admins can delete its attachments"))
			return
		}
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM attachments WHERE id = $1 AND workspace_id = $2
	`, attID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if h.svc != nil && (att.StorageBackend == storage.BackendS3 || h.store == nil) {
		if err := h.svc.DeleteObject(r.Context(), storage.ObjectRef{
			Backend: att.StorageBackend,
			Bucket:  att.StorageBucket,
			Key:     att.StorageKey,
		}); err != nil {
			slog.Warn("failed to remove attachment object from storage", "attachment_id", attID, "storage_backend", att.StorageBackend, "storage_key", att.StorageKey, "err", err)
		}
	} else if h.store != nil {
		if err := h.store.Delete(r.Context(), att.StorageKey); err != nil {
			slog.Warn("failed to remove attachment object from storage", "attachment_id", attID, "storage_key", att.StorageKey, "err", err)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": attID})
}
