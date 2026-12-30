package compute

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	s3MultipartThreshold = int64(64 << 20) // 64 MiB
	s3MultipartPartSize  = int64(16 << 20) // 16 MiB
	defaultUploadURLTTL  = 900 * time.Second
	pendingBundleGrace   = 30 * time.Minute
)

type pendingMultipartUpload struct {
	storageKey string
	bucket     string
	uploadID   string
	createdAt  time.Time
}

func (h *Handler) trackMultipartUpload(bundleID uuid.UUID, key, bucket, uploadID string) {
	h.multipartMu.Lock()
	defer h.multipartMu.Unlock()
	if len(h.multipartUploads) >= maxMultipartStateSize {
		var oldestID uuid.UUID
		var oldestAt time.Time
		first := true
		for k, v := range h.multipartUploads {
			if first || v.createdAt.Before(oldestAt) {
				oldestID = k
				oldestAt = v.createdAt
				first = false
			}
		}
		if !first {
			delete(h.multipartUploads, oldestID)
		}
	}
	h.multipartUploads[bundleID] = pendingMultipartUpload{
		storageKey: key,
		bucket:     bucket,
		uploadID:   uploadID,
		createdAt:  time.Now().UTC(),
	}
}

func (h *Handler) getMultipartUpload(bundleID uuid.UUID) (pendingMultipartUpload, bool) {
	h.multipartMu.Lock()
	defer h.multipartMu.Unlock()
	entry, ok := h.multipartUploads[bundleID]
	return entry, ok
}

func (h *Handler) deleteMultipartUpload(bundleID uuid.UUID) (pendingMultipartUpload, bool) {
	h.multipartMu.Lock()
	defer h.multipartMu.Unlock()
	entry, ok := h.multipartUploads[bundleID]
	if ok {
		delete(h.multipartUploads, bundleID)
	}
	return entry, ok
}

func validateSHA256Hex(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != 64 {
		return "", httpx.BadRequest("INVALID_SHA256", "sha256 must be a 64-character hex string")
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", httpx.BadRequest("INVALID_SHA256", "sha256 must be a valid hex string")
	}
	return s, nil
}

func safeBundleContentType(ext, requested string) string {
	switch ext {
	case ".tar.gz", ".tgz":
		return "application/gzip"
	case ".tar":
		return "application/x-tar"
	case ".zip":
		return "application/zip"
	}
	ct := strings.ToLower(strings.TrimSpace(requested))
	if ct == "application/zip" || ct == "application/gzip" || ct == "application/x-tar" || ct == "application/x-gzip" {
		return ct
	}
	return "application/octet-stream"
}

func (h *Handler) effectiveUploadURLTTL() time.Duration {
	if h.storage != nil {
		if sec := h.storage.CurrentSettings().UploadURLTTLSec; sec > 0 {
			return time.Duration(sec) * time.Second
		}
	}
	return defaultUploadURLTTL
}

func (h *Handler) s3BundleExpiresAt(now time.Time) *time.Time {
	if h.storage == nil {
		return nil
	}
	days := h.storage.CurrentSettings().RetentionDays
	if days <= 0 {
		return nil
	}
	if days > maxRetentionDays {
		days = maxRetentionDays
	}
	exp := now.UTC().Add(time.Duration(days) * 24 * time.Hour)
	return &exp
}

func (h *Handler) authorizeBundleSubmitter(ctx context.Context, wsID, userID uuid.UUID) (string, error) {
	wsRole, err := h.AuthorizeWorkspaceMember(ctx, wsID, userID)
	if err != nil {
		return "", err
	}
	if auth.IsWorkspaceManager(wsRole) {
		return wsRole, nil
	}
	var canSubmit bool
	err = h.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM compute_node_members m
			JOIN node_workspace_bindings b
			  ON b.workspace_id = m.workspace_id AND b.node_id = m.node_id
			WHERE m.workspace_id = $1 AND m.user_id = $2 AND b.enabled = TRUE
		)
	`, wsID, userID).Scan(&canSubmit)
	if err != nil {
		return "", err
	}
	if !canSubmit {
		return "", httpx.Forbidden("FORBIDDEN", "compute submit permission on at least one enabled node is required")
	}
	return wsRole, nil
}

const bundleSelectCols = `
	id, workspace_id, node_id, uploaded_by, filename, size_bytes, sha256,
	storage_mode, storage_backend, storage_key, storage_bucket, upload_status,
	expires_at, created_at
`

func scanBundleDTO(row interface{ Scan(dest ...any) error }) (BundleDTO, error) {
	var dto BundleDTO
	err := row.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.NodeID, &dto.UploadedBy,
		&dto.Filename, &dto.SizeBytes, &dto.SHA256,
		&dto.StorageMode, &dto.StorageBackend, &dto.StorageKey, &dto.StorageBucket, &dto.UploadStatus,
		&dto.ExpiresAt, &dto.CreatedAt,
	)
	return dto, err
}

// InitS3BundleRequest describes the payload for POST /workspaces/{wsId}/compute/bundles/init.
type InitS3BundleRequest struct {
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type,omitempty"`
}

// InitS3BundleResponse is returned by InitS3Bundle.
type InitS3BundleResponse struct {
	Bundle      BundleDTO               `json:"bundle"`
	Mode        string                  `json:"mode"` // "single" | "multipart"
	ContentType string                  `json:"content_type,omitempty"`
	UploadURL   string                  `json:"upload_url,omitempty"`
	UploadID    string                  `json:"upload_id,omitempty"`
	PartSize    int64                   `json:"part_size,omitempty"`
	Parts       []storage.PresignedPart `json:"parts,omitempty"`
	ExpiresAt   time.Time               `json:"expires_at"`
}

// CompleteS3BundleRequest describes the payload for POST /workspaces/{wsId}/compute/bundles/{bundleId}/complete.
type CompleteS3BundleRequest struct {
	UploadID string                  `json:"upload_id,omitempty"`
	Parts    []storage.CompletedPart `json:"parts,omitempty"`
}

// ListWorkspaceBundles lists workspace-shared S3 bundles and optionally merges node_cached bundles for ?node_id=.
func (h *Handler) ListWorkspaceBundles(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.AuthorizeWorkspaceMember(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var nodeFilter *uuid.UUID
	if rawNode := strings.TrimSpace(r.URL.Query().Get("node_id")); rawNode != "" {
		parsed, pErr := id.Parse(rawNode)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id identifier"))
			return
		}
		if _, aErr := h.authorizeJobNode(r.Context(), wsID, parsed, p.UserID, false); aErr != nil {
			httpx.WriteError(w, aErr)
			return
		}
		nodeFilter = &parsed
	}

	var rows pgx.Rows
	if nodeFilter != nil {
		rows, err = h.db.Query(r.Context(), `
			SELECT `+bundleSelectCols+`
			FROM compute_bundles
			WHERE workspace_id = $1
			  AND (
			    (storage_mode = 's3_stored' AND upload_status IN ('ready', 'pending'))
			    OR (storage_mode = 'node_cached' AND node_id = $2)
			  )
			ORDER BY created_at DESC
			LIMIT 200
		`, wsID, *nodeFilter)
	} else {
		rows, err = h.db.Query(r.Context(), `
			SELECT `+bundleSelectCols+`
			FROM compute_bundles
			WHERE workspace_id = $1
			  AND storage_mode = 's3_stored'
			  AND upload_status IN ('ready', 'pending')
			ORDER BY created_at DESC
			LIMIT 200
		`, wsID)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	bundles := make([]BundleDTO, 0)
	for rows.Next() {
		dto, sErr := scanBundleDTO(rows)
		if sErr != nil {
			httpx.WriteError(w, sErr)
			return
		}
		bundles = append(bundles, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"bundles":    bundles,
		"s3_enabled": h.storageReadyForWrite(),
	})
}

// InitS3SingleBundle allocates a workspace-shared S3 bundle record (<= 64 MiB single PUT)
// and returns a presigned upload URL for MCP clients. Callers must authorize access first.
func (h *Handler) InitS3SingleBundle(ctx context.Context, wsID, userID uuid.UUID, req InitS3BundleRequest, sourceIP string) (InitS3BundleResponse, error) {
	if req.SizeBytes > s3MultipartThreshold {
		return InitS3BundleResponse{}, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("MCP single-PUT S3 upload supports at most %d bytes", s3MultipartThreshold))
	}
	return h.initS3BundleCore(ctx, wsID, userID, req, sourceIP)
}

func (h *Handler) initS3BundleCore(ctx context.Context, wsID, userID uuid.UUID, req InitS3BundleRequest, sourceIP string) (InitS3BundleResponse, error) {
	if !h.storageReadyForWrite() {
		return InitS3BundleResponse{}, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured")
	}

	safeName, ext, err := sanitizeBundleFilename(req.Filename)
	if err != nil {
		return InitS3BundleResponse{}, err
	}
	if req.SizeBytes <= 0 {
		return InitS3BundleResponse{}, httpx.BadRequest("INVALID_SIZE", "size_bytes must be greater than zero")
	}
	maxBundleBytes := h.effectiveMaxBundleBytes(nil)
	if req.SizeBytes > maxBundleBytes {
		return InitS3BundleResponse{}, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("bundle exceeds maximum allowed size of %d bytes", maxBundleBytes))
	}
	shaHex, err := validateSHA256Hex(req.SHA256)
	if err != nil {
		return InitS3BundleResponse{}, err
	}

	now := time.Now().UTC()
	bundleID := id.New()
	key, err := h.storage.BuildKey(storage.KeySpec{
		Domain:    storage.DomainCompute,
		Kind:      "bundles",
		ScopeID:   wsID.String(),
		CreatedAt: now,
		ObjectID:  bundleID.String(),
		Ext:       ext,
	})
	if err != nil {
		return InitS3BundleResponse{}, err
	}
	bucket := h.storage.CurrentBucket()
	expiresAt := h.s3BundleExpiresAt(now)
	uploadTTL := h.effectiveUploadURLTTL()
	urlExpiresAt := now.Add(uploadTTL)
	contentType := safeBundleContentType(ext, req.ContentType)

	dto, err := scanBundleDTO(h.db.QueryRow(ctx, `
		INSERT INTO compute_bundles (
			id, workspace_id, node_id, uploaded_by, filename, size_bytes, sha256,
			storage_mode, storage_backend, storage_key, storage_bucket, upload_status, expires_at
		) VALUES (
			$1, $2, NULL, $3, $4, $5, $6,
			's3_stored', 's3', $7, $8, 'pending', $9
		)
		RETURNING `+bundleSelectCols,
		bundleID, wsID, userID, safeName, req.SizeBytes, shaHex,
		key, bucket, expiresAt,
	))
	if err != nil {
		return InitS3BundleResponse{}, err
	}

	resp := InitS3BundleResponse{
		Bundle:      dto,
		ContentType: contentType,
		ExpiresAt:   urlExpiresAt,
	}

	if req.SizeBytes <= s3MultipartThreshold {
		uploadURL, exp, pErr := h.storage.PresignUpload(ctx, key, storage.PresignOptions{
			TTL:           uploadTTL,
			ContentType:   contentType,
			ContentLength: req.SizeBytes,
		})
		if pErr != nil {
			_, _ = h.db.Exec(ctx, `DELETE FROM compute_bundles WHERE id = $1 AND workspace_id = $2`, bundleID, wsID)
			return InitS3BundleResponse{}, pErr
		}
		resp.Mode = "single"
		resp.UploadURL = uploadURL
		if !exp.IsZero() {
			resp.ExpiresAt = exp.UTC()
		}
	} else {
		uploadID, cErr := h.storage.CreateMultipart(ctx, key, storage.PresignOptions{
			ContentType: contentType,
		})
		if cErr != nil {
			_, _ = h.db.Exec(ctx, `DELETE FROM compute_bundles WHERE id = $1 AND workspace_id = $2`, bundleID, wsID)
			return InitS3BundleResponse{}, cErr
		}
		numParts := int32((req.SizeBytes + s3MultipartPartSize - 1) / s3MultipartPartSize)
		parts := make([]storage.PresignedPart, 0, numParts)
		for i := int32(1); i <= numParts; i++ {
			partURL, pErr := h.storage.PresignUploadPart(ctx, key, uploadID, i, uploadTTL)
			if pErr != nil {
				_ = h.storage.AbortMultipart(ctx, key, uploadID)
				_, _ = h.db.Exec(ctx, `DELETE FROM compute_bundles WHERE id = $1 AND workspace_id = $2`, bundleID, wsID)
				return InitS3BundleResponse{}, pErr
			}
			parts = append(parts, storage.PresignedPart{
				PartNumber: i,
				UploadURL:  partURL,
			})
		}
		h.trackMultipartUpload(bundleID, key, bucket, uploadID)
		resp.Mode = "multipart"
		resp.UploadID = uploadID
		resp.PartSize = s3MultipartPartSize
		resp.Parts = parts
	}

	// Never log or persist presigned upload URLs.
	h.recordAudit(ctx, wsID, nil, &userID, "compute.bundle.init_s3", dto.Filename, map[string]any{
		"bundle_id":  dto.ID.String(),
		"size_bytes": dto.SizeBytes,
		"mode":       resp.Mode,
	}, sourceIP)

	return resp, nil
}

// InitS3Bundle allocates a workspace-shared S3 bundle record and returns presigned upload URL(s).
// Requires non-guest workspace member with compute submit permission; does NOT require any node online.
func (h *Handler) InitS3Bundle(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.authorizeBundleSubmitter(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !h.storageReadyForWrite() {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured"))
		return
	}

	var req InitS3BundleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	resp, err := h.initS3BundleCore(r.Context(), wsID, p.UserID, req, httpx.ClientIP(r))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, resp)
}

func (h *Handler) markBundleFailed(ctx context.Context, wsID, bundleID uuid.UUID) {
	_, _ = h.db.Exec(ctx, `
		UPDATE compute_bundles
		SET upload_status = 'failed'
		WHERE id = $1 AND workspace_id = $2 AND upload_status = 'pending'
	`, bundleID, wsID)
}

func (h *Handler) authorizeBundleManage(ctx context.Context, wsID, userID uuid.UUID, bundle BundleDTO) error {
	wsRole, err := h.AuthorizeWorkspaceMember(ctx, wsID, userID)
	if err != nil {
		return err
	}
	if auth.IsWorkspaceManager(wsRole) {
		return nil
	}
	if bundle.UploadedBy != nil && *bundle.UploadedBy == userID {
		return nil
	}
	return httpx.Forbidden("FORBIDDEN", "only the uploader or workspace admin can manage this bundle")
}

// CompleteS3BundleByID finalizes a single-PUT S3 bundle upload for MCP callers.
func (h *Handler) CompleteS3BundleByID(ctx context.Context, wsID, bundleID, userID uuid.UUID, sourceIP string) (BundleDTO, error) {
	return h.completeS3BundleCore(ctx, wsID, bundleID, userID, CompleteS3BundleRequest{}, sourceIP)
}

func (h *Handler) completeS3BundleCore(ctx context.Context, wsID, bundleID, userID uuid.UUID, req CompleteS3BundleRequest, sourceIP string) (BundleDTO, error) {
	bundle, err := scanBundleDTO(h.db.QueryRow(ctx, `
		SELECT `+bundleSelectCols+`
		FROM compute_bundles
		WHERE id = $1 AND workspace_id = $2 AND storage_mode = 's3_stored'
	`, bundleID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BundleDTO{}, httpx.NotFound("S3 bundle not found")
		}
		return BundleDTO{}, err
	}
	if err := h.authorizeBundleManage(ctx, wsID, userID, bundle); err != nil {
		return BundleDTO{}, err
	}
	if bundle.UploadStatus == "ready" {
		return bundle, nil
	}
	if bundle.UploadStatus == "failed" {
		return BundleDTO{}, httpx.Conflict("BUNDLE_UPLOAD_FAILED", "bundle upload previously failed")
	}
	if !h.storageReadyForWrite() {
		return BundleDTO{}, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured")
	}

	if len(req.Parts) > 0 {
		uploadID := strings.TrimSpace(req.UploadID)
		if uploadID == "" {
			if tracked, ok := h.getMultipartUpload(bundleID); ok {
				uploadID = tracked.uploadID
			}
		}
		if uploadID == "" {
			return BundleDTO{}, httpx.BadRequest("INVALID_MULTIPART", "upload_id is required to complete multipart upload")
		}
		if cErr := h.storage.CompleteMultipart(ctx, bundle.StorageKey, uploadID, req.Parts); cErr != nil {
			_ = h.storage.AbortMultipart(ctx, bundle.StorageKey, uploadID)
			h.deleteMultipartUpload(bundleID)
			h.markBundleFailed(ctx, wsID, bundleID)
			return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "MULTIPART_COMPLETE_FAILED", "failed to complete multipart upload")
		}
		h.deleteMultipartUpload(bundleID)
	}

	ref := storage.ObjectRef{
		Backend: storage.BackendS3,
		Bucket:  bundle.StorageBucket,
		Key:     bundle.StorageKey,
	}
	head, hErr := h.storage.HeadObject(ctx, ref)
	if hErr != nil {
		h.markBundleFailed(ctx, wsID, bundleID)
		if errors.Is(hErr, storage.ErrObjectNotFound) {
			return BundleDTO{}, httpx.BadRequest("BUNDLE_NOT_UPLOADED", "uploaded bundle object was not found in storage")
		}
		return BundleDTO{}, hErr
	}

	maxBundleBytes := h.effectiveMaxBundleBytes(nil)
	if head.SizeBytes > maxBundleBytes {
		_ = h.storage.DeleteObject(ctx, ref)
		h.markBundleFailed(ctx, wsID, bundleID)
		return BundleDTO{}, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("uploaded bundle exceeds maximum allowed size of %d bytes", maxBundleBytes))
	}
	if head.SizeBytes != bundle.SizeBytes {
		_ = h.storage.DeleteObject(ctx, ref)
		h.markBundleFailed(ctx, wsID, bundleID)
		return BundleDTO{}, httpx.BadRequest("BUNDLE_SIZE_MISMATCH",
			fmt.Sprintf("uploaded bundle size (%d) does not match declared size (%d)", head.SizeBytes, bundle.SizeBytes))
	}

	updated, err := scanBundleDTO(h.db.QueryRow(ctx, `
		UPDATE compute_bundles
		SET upload_status = 'ready'
		WHERE id = $1 AND workspace_id = $2
		RETURNING `+bundleSelectCols,
		bundleID, wsID,
	))
	if err != nil {
		return BundleDTO{}, err
	}
	h.deleteMultipartUpload(bundleID)

	h.recordAudit(ctx, wsID, nil, &userID, "compute.bundle.complete_s3", updated.Filename, map[string]any{
		"bundle_id":  updated.ID.String(),
		"size_bytes": updated.SizeBytes,
	}, sourceIP)

	return updated, nil
}

// CompleteS3Bundle finalizes a single or multipart S3 bundle upload, verifies HeadObject size,
// and marks upload_status='ready'.
func (h *Handler) CompleteS3Bundle(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	bundleID, err := httpx.ParseUUIDParam(r, "bundleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	var req CompleteS3BundleRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	updated, err := h.completeS3BundleCore(r.Context(), wsID, bundleID, p.UserID, req, httpx.ClientIP(r))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// DeleteS3Bundle aborts any pending multipart upload, removes the object from S3, and deletes the DB row.
func (h *Handler) DeleteS3Bundle(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	bundleID, err := httpx.ParseUUIDParam(r, "bundleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	bundle, err := scanBundleDTO(h.db.QueryRow(r.Context(), `
		SELECT `+bundleSelectCols+`
		FROM compute_bundles
		WHERE id = $1 AND workspace_id = $2
	`, bundleID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("bundle not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if err := h.authorizeBundleManage(r.Context(), wsID, p.UserID, bundle); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if bundle.StorageBackend != "s3" {
		httpx.WriteError(w, httpx.BadRequest("NOT_S3_BUNDLE", "only S3-stored bundles can be deleted via this endpoint"))
		return
	}

	if tracked, ok := h.deleteMultipartUpload(bundleID); ok && bundle.UploadStatus == "pending" && h.storageReadyForWrite() {
		_ = h.storage.AbortMultipart(r.Context(), tracked.storageKey, tracked.uploadID)
	}

	if bundle.StorageKey != "" {
		if !h.storageReadyForRead() {
			httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured"))
			return
		}
		ref := storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bundle.StorageBucket,
			Key:     bundle.StorageKey,
		}
		if dErr := h.storage.DeleteObject(r.Context(), ref); dErr != nil && !errors.Is(dErr, storage.ErrObjectNotFound) {
			httpx.WriteError(w, dErr)
			return
		}
	}

	if _, err := h.db.Exec(r.Context(), `DELETE FROM compute_bundles WHERE id = $1 AND workspace_id = $2`, bundleID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "compute.bundle.delete_s3", bundle.Filename, map[string]any{
		"bundle_id": bundle.ID.String(),
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"id":      bundle.ID,
	})
}
