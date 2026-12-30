package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const logoDeleteWait = 30 * time.Second

type projectLogoUsageProvider struct {
	db *db.Manager
}

func (p projectLogoUsageProvider) Name() string { return "project_logos" }

func (p projectLogoUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM projects
		WHERE logo_storage_backend = 's3' AND ($1 = '' OR logo_storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

func deleteLogoObjectAsync(svc storage.Service, projID uuid.UUID, ref storage.ObjectRef) {
	if svc == nil || strings.TrimSpace(ref.Backend) == "" || strings.TrimSpace(ref.Key) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), logoDeleteWait)
		defer cancel()
		if err := svc.DeleteObject(ctx, ref); err != nil {
			if errors.Is(err, storage.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist) {
				return
			}
			slog.Warn("failed to remove previous project logo object", "project_id", projID, "storage_backend", ref.Backend, "err", err)
		}
	}()
}

// UploadLogo handles POST /api/v1/workspaces/{wsId}/projects/{projId}/logo.
func (h *Handler) UploadLogo(w http.ResponseWriter, r *http.Request) {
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

	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}
	projRole := access.ProjectRole

	r.Body = http.MaxBytesReader(w, r.Body, storage.MaxLogoBytes+(1<<16))
	if err := r.ParseMultipartForm(storage.MaxLogoBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE",
				fmt.Sprintf("logo exceeds maximum allowed size of %d bytes", storage.MaxLogoBytes)))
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

	ref, mediaType, err := storage.StoreLogoUpload(r.Context(), h.svc, "projects", projID, id.New(), header.Header.Get("Content-Type"), file)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var (
		proj       Project
		lgBackend  string
		lgBucket   string
		lgKey      string
		lgCT       string
		oldBackend string
		oldBucket  string
		oldKey     string
	)
	err = h.db.QueryRow(r.Context(), `
		WITH old AS (
			SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key
			FROM projects
			WHERE id = $1 AND workspace_id = $2
			FOR UPDATE
		)
		UPDATE projects p
		SET logo_storage_backend = $3,
		    logo_storage_bucket  = $4,
		    logo_storage_key     = $5,
		    logo_content_type    = $6,
		    logo_updated_at      = NOW(),
		    updated_at           = NOW()
		FROM old
		WHERE p.id = $1 AND p.workspace_id = $2
		RETURNING p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
		          p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
		          p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
		          (SELECT COUNT(*) FROM issues i WHERE i.project_id = p.id),
		          (SELECT COUNT(*) FROM issues i JOIN states s ON s.id = i.state_id
		           WHERE i.project_id = p.id AND s.state_group NOT IN ('completed', 'cancelled')),
		          old.logo_storage_backend, old.logo_storage_bucket, old.logo_storage_key
	`, projID, wsID, ref.Backend, ref.Bucket, ref.Key, mediaType).Scan(
		&proj.ID, &proj.WorkspaceID, &proj.Name, &proj.Identifier, &proj.Description, &proj.Icon,
		&lgBackend, &lgBucket, &lgKey, &lgCT,
		&proj.IsPrivate, &proj.IsArchived, &proj.IssueCounter, &proj.CreatedBy, &proj.CreatedAt, &proj.UpdatedAt,
		&proj.IssueCount, &proj.OpenIssueCount,
		&oldBackend, &oldBucket, &oldKey,
	)
	if err != nil {
		delCtx, cancel := context.WithTimeout(context.Background(), logoDeleteWait)
		_ = h.svc.DeleteObject(delCtx, ref)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if oldKey != "" && (oldBackend != ref.Backend || oldBucket != ref.Bucket || oldKey != ref.Key) {
		deleteLogoObjectAsync(h.svc, proj.ID, storage.ObjectRef{
			Backend: oldBackend,
			Bucket:  oldBucket,
			Key:     oldKey,
		})
	}

	proj.ProjectRole = projRole
	proj.LogoURL = storage.ResolveProjectLogoURL(r.Context(), h.svc, h.signingSecret, wsID, proj.ID, lgBackend, lgBucket, lgKey, lgCT)
	h.invalidateMetaCache(r.Context(), projID)
	if h.broker != nil {
		h.broker.Publish(r.Context(), realtime.Event{
			Type:        "project.updated",
			WorkspaceID: wsID,
			ProjectID:   &projID,
			EntityID:    &projID,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, proj)
}

// DeleteLogo handles DELETE /api/v1/workspaces/{wsId}/projects/{projId}/logo.
func (h *Handler) DeleteLogo(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}
	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}

	var (
		proj       Project
		oldBackend string
		oldBucket  string
		oldKey     string
	)
	err = h.db.QueryRow(r.Context(), `
		WITH old AS (
			SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key
			FROM projects
			WHERE id = $1 AND workspace_id = $2
			FOR UPDATE
		)
		UPDATE projects p
		SET logo_storage_backend = '',
		    logo_storage_bucket  = '',
		    logo_storage_key     = '',
		    logo_content_type    = '',
		    logo_updated_at      = NULL,
		    updated_at           = NOW()
		FROM old
		WHERE p.id = $1 AND p.workspace_id = $2
		RETURNING p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
		          p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
		          (SELECT COUNT(*) FROM issues i WHERE i.project_id = p.id),
		          (SELECT COUNT(*) FROM issues i JOIN states s ON s.id = i.state_id
		           WHERE i.project_id = p.id AND s.state_group NOT IN ('completed', 'cancelled')),
		          old.logo_storage_backend, old.logo_storage_bucket, old.logo_storage_key
	`, projID, wsID).Scan(
		&proj.ID, &proj.WorkspaceID, &proj.Name, &proj.Identifier, &proj.Description, &proj.Icon,
		&proj.IsPrivate, &proj.IsArchived, &proj.IssueCounter, &proj.CreatedBy, &proj.CreatedAt, &proj.UpdatedAt,
		&proj.IssueCount, &proj.OpenIssueCount,
		&oldBackend, &oldBucket, &oldKey,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if oldKey != "" {
		deleteLogoObjectAsync(h.svc, proj.ID, storage.ObjectRef{
			Backend: oldBackend,
			Bucket:  oldBucket,
			Key:     oldKey,
		})
	}

	proj.ProjectRole = access.ProjectRole
	proj.LogoURL = ""
	h.invalidateMetaCache(r.Context(), projID)
	if h.broker != nil {
		h.broker.Publish(r.Context(), realtime.Event{
			Type:        "project.updated",
			WorkspaceID: wsID,
			ProjectID:   &projID,
			EntityID:    &projID,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, proj)
}

// ServeLogo handles public signed GET /api/v1/workspaces/{wsId}/projects/{projId}/logo?exp=<unix>&sig=<hmac>.
func (h *Handler) ServeLogo(w http.ResponseWriter, r *http.Request) {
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

	expRaw := strings.TrimSpace(r.URL.Query().Get("exp"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	if expRaw == "" || sig == "" {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "valid logo signature required"))
		return
	}
	var exp int64
	if _, scanErr := fmt.Sscanf(expRaw, "%d", &exp); scanErr != nil || exp <= 0 || fmt.Sprintf("%d", exp) != expRaw {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "invalid logo signature expiration"))
		return
	}

	var lgBackend, lgBucket, lgKey, lgCT string
	err = h.db.QueryRow(r.Context(), `
		SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key, logo_content_type
		FROM projects
		WHERE id = $1 AND workspace_id = $2
	`, projID, wsID).Scan(&lgBackend, &lgBucket, &lgKey, &lgCT)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("logo not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if strings.TrimSpace(lgBackend) == "" || strings.TrimSpace(lgKey) == "" {
		httpx.WriteError(w, httpx.NotFound("logo not found"))
		return
	}

	if !storage.VerifyLogo(h.signingSecret, storage.LogoScopeProject, projID.String(), lgKey, exp, sig) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "invalid or expired logo signature"))
		return
	}
	if h.svc == nil {
		httpx.WriteError(w, storage.ErrNotConfigured)
		return
	}

	if lgBackend == storage.BackendS3 {
		var opts storage.PresignOptions
		if storage.IsSafeInlineImage(lgCT) {
			opts.ContentType = strings.ToLower(strings.TrimSpace(lgCT))
			opts.ContentDisposition = "inline"
		}
		signedURL, _, err := h.svc.SignDownloadURL(r.Context(), storage.ObjectRef{
			Backend: lgBackend,
			Bucket:  lgBucket,
			Key:     lgKey,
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

	if !storage.IsSafeInlineImage(lgCT) {
		httpx.WriteError(w, httpx.NotFound("logo not found"))
		return
	}
	rc, err := h.svc.OpenObject(r.Context(), storage.ObjectRef{
		Backend: storage.BackendLocal,
		Key:     lgKey,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrObjectNotFound) {
			httpx.WriteError(w, httpx.NotFound("logo not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	defer rc.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", strings.ToLower(strings.TrimSpace(lgCT)))
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}
