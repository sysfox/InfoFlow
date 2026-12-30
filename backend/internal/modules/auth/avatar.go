package authmod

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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	maxAvatarBytes   int64 = 2 << 20 // 2 MiB
	avatarDeleteWait       = 30 * time.Second
)

type avatarUsageProvider struct {
	db *db.Manager
}

func (p avatarUsageProvider) Name() string { return "avatars" }

func (p avatarUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM users
		WHERE avatar_storage_backend = 's3' AND ($1 = '' OR avatar_storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

func avatarExtFromMIME(mediaType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/gif":
		return ".gif", true
	case "image/webp":
		return ".webp", true
	default:
		return "", false
	}
}

func validateAvatarMIME(headerCT string, sniff []byte) (mediaType, ext string, err error) {
	if len(sniff) == 0 {
		return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "avatar file is empty or invalid")
	}
	sniffed, _, parseErr := mime.ParseMediaType(http.DetectContentType(sniff))
	if parseErr != nil || sniffed == "" {
		return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "unable to determine image content type")
	}
	sniffed = strings.ToLower(strings.TrimSpace(sniffed))
	if storage.IsActiveMarkupType(sniffed) || !storage.IsSafeInlineImage(sniffed) {
		return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "avatar must be a PNG, JPEG, GIF, or WebP image")
	}
	ext, ok := avatarExtFromMIME(sniffed)
	if !ok {
		return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "avatar must be a PNG, JPEG, GIF, or WebP image")
	}

	if trimmedHeader := strings.TrimSpace(headerCT); trimmedHeader != "" {
		claimed, _, hErr := mime.ParseMediaType(trimmedHeader)
		if hErr != nil {
			return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "invalid image Content-Type header")
		}
		claimed = strings.ToLower(strings.TrimSpace(claimed))
		if claimed != "" && claimed != "application/octet-stream" && claimed != sniffed {
			return "", "", httpx.BadRequest("INVALID_AVATAR_TYPE", "declared image Content-Type does not match file contents")
		}
	}
	return sniffed, ext, nil
}

func deleteAvatarObjectAsync(svc storage.Service, userID uuid.UUID, ref storage.ObjectRef) {
	if svc == nil || strings.TrimSpace(ref.Backend) == "" || strings.TrimSpace(ref.Key) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), avatarDeleteWait)
		defer cancel()
		if err := svc.DeleteObject(ctx, ref); err != nil {
			if errors.Is(err, storage.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist) {
				return
			}
			slog.Warn("failed to remove previous avatar object", "user_id", userID, "storage_backend", ref.Backend, "err", err)
		}
	}()
}

// UploadAvatar handles POST /api/v1/auth/me/avatar (session-only).
func (h *Handler) UploadAvatar(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}
	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBytes+(1<<16))
	if err := r.ParseMultipartForm(maxAvatarBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
				fmt.Sprintf("avatar exceeds maximum allowed size of %d bytes", maxAvatarBytes)))
			return
		}
		httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "invalid multipart upload: "+err.Error()))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "multipart field 'file' is required"))
		return
	}
	defer file.Close()

	sniffBuf := make([]byte, 512)
	sniffLen, readErr := io.ReadFull(file, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		httpx.WriteError(w, readErr)
		return
	}
	sniff := sniffBuf[:sniffLen]

	mediaType, ext, err := validateAvatarMIME(header.Header.Get("Content-Type"), sniff)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	key, err := h.svc.BuildKey(storage.KeySpec{
		Domain:    storage.DomainAvatars,
		ScopeID:   p.UserID.String(),
		CreatedAt: time.Now().UTC(),
		ObjectID:  id.New().String(),
		Ext:       ext,
	})
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	bodyReader := io.MultiReader(bytes.NewReader(sniff), file)
	ref, _, err := h.svc.PutObject(r.Context(), key, bodyReader, storage.PutOptions{
		ContentType:        mediaType,
		ContentDisposition: "inline",
		MaxBytes:           maxAvatarBytes,
	})
	if err != nil {
		if strings.Contains(err.Error(), "exceeds maximum allowed size") {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
				fmt.Sprintf("avatar exceeds maximum allowed size of %d bytes", maxAvatarBytes)))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if ref.Backend == storage.BackendS3 && h.svc.ModerationEnabled() {
		if _, modErr := h.svc.ModerateImage(r.Context(), ref); modErr != nil {
			_ = h.svc.DeleteObject(r.Context(), ref)
			httpx.WriteError(w, modErr)
			return
		}
	}

	var (
		user       User
		avBackend  string
		avBucket   string
		avKey      string
		avCT       string
		oldBackend string
		oldBucket  string
		oldKey     string
	)
	err = h.db.QueryRow(r.Context(), `
		WITH old AS (
			SELECT avatar_storage_backend, avatar_storage_bucket, avatar_storage_key
			FROM users
			WHERE id = $1 AND is_active = TRUE
			FOR UPDATE
		)
		UPDATE users u
		SET avatar_storage_backend = $2,
		    avatar_storage_bucket  = $3,
		    avatar_storage_key     = $4,
		    avatar_content_type    = $5,
		    avatar_updated_at      = NOW(),
		    updated_at             = NOW()
		FROM old
		WHERE u.id = $1 AND u.is_active = TRUE
		RETURNING u.id, u.email, u.name, u.avatar_color, u.is_active, u.is_system_admin,
		          u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		          u.created_at, u.updated_at,
		          old.avatar_storage_backend, old.avatar_storage_bucket, old.avatar_storage_key
	`, p.UserID, ref.Backend, ref.Bucket, ref.Key, mediaType).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
		&oldBackend, &oldBucket, &oldKey,
	)
	if err != nil {
		delCtx, cancel := context.WithTimeout(context.Background(), avatarDeleteWait)
		_ = h.svc.DeleteObject(delCtx, ref)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account is disabled or not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if oldKey != "" && (oldBackend != ref.Backend || oldBucket != ref.Bucket || oldKey != ref.Key) {
		deleteAvatarObjectAsync(h.svc, user.ID, storage.ObjectRef{
			Backend: oldBackend,
			Bucket:  oldBucket,
			Key:     oldKey,
		})
	}

	user.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)
	httpx.WriteJSON(w, http.StatusOK, user)
}

// DeleteAvatar handles DELETE /api/v1/auth/me/avatar (session-only).
func (h *Handler) DeleteAvatar(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}
	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}

	var (
		user       User
		oldBackend string
		oldBucket  string
		oldKey     string
	)
	err := h.db.QueryRow(r.Context(), `
		WITH old AS (
			SELECT avatar_storage_backend, avatar_storage_bucket, avatar_storage_key
			FROM users
			WHERE id = $1 AND is_active = TRUE
			FOR UPDATE
		)
		UPDATE users u
		SET avatar_storage_backend = '',
		    avatar_storage_bucket  = '',
		    avatar_storage_key     = '',
		    avatar_content_type    = '',
		    avatar_updated_at      = NULL,
		    updated_at             = NOW()
		FROM old
		WHERE u.id = $1 AND u.is_active = TRUE
		RETURNING u.id, u.email, u.name, u.avatar_color, u.is_active, u.is_system_admin,
		          u.created_at, u.updated_at,
		          old.avatar_storage_backend, old.avatar_storage_bucket, old.avatar_storage_key
	`, p.UserID).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&user.CreatedAt, &user.UpdatedAt,
		&oldBackend, &oldBucket, &oldKey,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account is disabled or not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if oldKey != "" {
		deleteAvatarObjectAsync(h.svc, user.ID, storage.ObjectRef{
			Backend: oldBackend,
			Bucket:  oldBucket,
			Key:     oldKey,
		})
	}

	user.AvatarURL = ""
	httpx.WriteJSON(w, http.StatusOK, user)
}

// ServeAvatar handles public signed GET /api/v1/users/{userId}/avatar?exp=<unix>&sig=<hmac>.
func (h *Handler) ServeAvatar(w http.ResponseWriter, r *http.Request) {
	userID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	expRaw := strings.TrimSpace(r.URL.Query().Get("exp"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	if expRaw == "" || sig == "" {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "valid avatar signature required"))
		return
	}
	var exp int64
	if _, scanErr := fmt.Sscanf(expRaw, "%d", &exp); scanErr != nil || exp <= 0 {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "invalid avatar signature expiration"))
		return
	}
	// Reject trailing garbage in exp (e.g. "12345abc").
	if fmt.Sprintf("%d", exp) != expRaw {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "invalid avatar signature expiration"))
		return
	}

	var avBackend, avBucket, avKey, avCT string
	err = h.db.QueryRow(r.Context(), `
		SELECT avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type
		FROM users
		WHERE id = $1 AND is_active = TRUE
	`, userID).Scan(&avBackend, &avBucket, &avKey, &avCT)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("avatar not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if strings.TrimSpace(avBackend) == "" || strings.TrimSpace(avKey) == "" {
		httpx.WriteError(w, httpx.NotFound("avatar not found"))
		return
	}

	if !storage.VerifyAvatar(h.signingSecret, userID.String(), avKey, exp, sig) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "invalid or expired avatar signature"))
		return
	}
	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}

	if avBackend == storage.BackendS3 {
		var opts storage.PresignOptions
		if storage.IsSafeInlineImage(avCT) {
			opts.ContentType = strings.ToLower(strings.TrimSpace(avCT))
			opts.ContentDisposition = "inline"
		}
		signedURL, _, err := h.svc.SignDownloadURL(r.Context(), storage.ObjectRef{
			Backend: avBackend,
			Bucket:  avBucket,
			Key:     avKey,
		}, opts)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		http.Redirect(w, r, signedURL, http.StatusFound)
		return
	}

	if !storage.IsSafeInlineImage(avCT) {
		httpx.WriteError(w, httpx.NotFound("avatar not found"))
		return
	}
	rc, err := h.svc.OpenObject(r.Context(), storage.ObjectRef{
		Backend: storage.BackendLocal,
		Key:     avKey,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrObjectNotFound) {
			httpx.WriteError(w, httpx.NotFound("avatar not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	defer rc.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", strings.ToLower(strings.TrimSpace(avCT)))
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}
