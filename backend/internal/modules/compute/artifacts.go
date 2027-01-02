package compute

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	maxArtifactPathLen        = 1024
	maxPreviewTextBytes       = int64(2 << 20)  // 2 MiB
	maxPreviewImageBytes      = int64(20 << 20) // 20 MiB
	maxS3ArchiveZipBytes      = int64(2 << 30)  // 2 GiB
	defaultReadArtifactBytes  = int64(256 << 10)
	artifactListRPCTimeout    = 15 * time.Second
	artifactSignedURLTTL      = 10 * time.Minute
	maxSignedArtifactTokenLen = 4096
	previewCSPHeader          = "sandbox; default-src 'none'"
)

var (
	textPreviewMIME = map[string]string{
		".txt":  "text/plain; charset=utf-8",
		".log":  "text/plain; charset=utf-8",
		".csv":  "text/csv; charset=utf-8",
		".json": "application/json; charset=utf-8",
		".md":   "text/markdown; charset=utf-8",
		".yaml": "application/yaml; charset=utf-8",
		".yml":  "application/yaml; charset=utf-8",
		".toml": "application/toml; charset=utf-8",
	}
	imagePreviewMIME = map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
	}

	loadJobForArtifactFn = func(h *Handler, ctx context.Context, wsID, jobID uuid.UUID) (JobDTO, error) {
		return h.queryJobInWorkspace(ctx, wsID, jobID)
	}
	checkUserActiveFn = func(h *Handler, ctx context.Context, userID uuid.UUID) (bool, error) {
		if h.db == nil || h.db.ActivePool() == nil {
			return false, httpx.NewError(http.StatusServiceUnavailable, "DB_UNAVAILABLE", "database unavailable")
		}
		var active bool
		err := h.db.QueryRow(ctx, `SELECT is_active FROM users WHERE id = $1`, userID).Scan(&active)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		return active, nil
	}
)

// ArtifactEntryDTO describes one file or directory inside a compute job's outputs directory.
type ArtifactEntryDTO struct {
	Name      string     `json:"name"`
	Path      string     `json:"path"`
	SizeBytes int64      `json:"size_bytes"`
	IsDir     bool       `json:"is_dir"`
	ModTime   *time.Time `json:"mod_time,omitempty"`
	MimeType  string     `json:"mime_type,omitempty"`
}

// ArtifactListDTO is returned by ListArtifacts.
type ArtifactListDTO struct {
	JobID   uuid.UUID          `json:"job_id"`
	Path    string             `json:"path"`
	Entries []ArtifactEntryDTO `json:"entries"`
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// validateArtifactPath enforces a strict POSIX relative path within a job's outputs directory.
// Rejects NUL bytes, control chars, backslashes, leading slashes, Windows drive prefixes, and "..".
func validateArtifactPath(raw string, allowEmpty bool) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path must not contain NUL bytes")
	}
	if strings.ContainsRune(raw, '\\') {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path must not contain backslashes")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", httpx.BadRequest("INVALID_PATH", "artifact path must not contain control characters")
		}
	}

	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxArtifactPathLen {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path is too long")
	}
	if trimmed == "" || trimmed == "." {
		if allowEmpty {
			return "", nil
		}
		return "", httpx.BadRequest("INVALID_PATH", "artifact path is required")
	}
	if strings.HasPrefix(trimmed, "/") {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path must be relative")
	}
	if len(trimmed) >= 2 && isASCIIAlpha(trimmed[0]) && trimmed[1] == ':' {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path must be relative")
	}

	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", httpx.BadRequest("INVALID_PATH", "artifact path must not contain parent traversal")
		}
		clean = append(clean, seg)
	}
	joined := strings.Join(clean, "/")
	if joined == "" && !allowEmpty {
		return "", httpx.BadRequest("INVALID_PATH", "artifact path is required")
	}
	return joined, nil
}

func classifyPreviewExt(relPath string) (mediaType string, isImage bool, maxBytes int64, ok bool) {
	ext := strings.ToLower(path.Ext(relPath))
	if mt, exists := textPreviewMIME[ext]; exists {
		return mt, false, maxPreviewTextBytes, true
	}
	if mt, exists := imagePreviewMIME[ext]; exists {
		return mt, true, maxPreviewImageBytes, true
	}
	return "", false, 0, false
}

func sanitizeArtifactDownloadFilename(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	var b strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || r == '"' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "artifact"
	}
	runes := []rune(cleaned)
	if len(runes) > 200 {
		cleaned = string(runes[:200])
	}
	return cleaned
}

func (h *Handler) authorizeJobArtifactRead(ctx context.Context, wsID, jobID, userID uuid.UUID) (JobDTO, error) {
	wsRole, err := getWorkspaceRoleFn(ctx, h.db, wsID, userID)
	if err != nil {
		return JobDTO{}, err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return JobDTO{}, httpx.Forbidden("FORBIDDEN", "guests cannot access compute job artifacts")
	}

	job, err := loadJobForArtifactFn(h, ctx, wsID, jobID)
	if err != nil {
		return JobDTO{}, err
	}
	access, err := h.authorizeJobNodePtr(ctx, wsID, job, userID, false)
	if err != nil {
		return JobDTO{}, err
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return JobDTO{}, httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can access this job's artifacts")
	}
	return job, nil
}

func (h *Handler) ensureArtifactsAvailable(job JobDTO) error {
	if job.ArtifactsPurged {
		return httpx.NewError(http.StatusGone, "ARTIFACTS_PURGED", "job artifacts have been purged")
	}
	if job.ArtifactsStorageBackend == storage.BackendS3 {
		if !h.storageReadyForRead() {
			return httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured")
		}
		return nil
	}
	if job.NodeID == nil || !nodeIsOnlineFn(h, *job.NodeID) {
		if job.NodeID == nil {
			return httpx.NewError(http.StatusGone, "ARTIFACTS_UNAVAILABLE", "compute node has been deleted and outputs were not archived")
		}
		return httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
	}
	return nil
}

func listArtifactsFromManifest(manifest []ArtifactManifestEntry, relPath string) []ArtifactEntryDTO {
	prefix := ""
	if relPath != "" {
		prefix = relPath + "/"
	}
	dirs := make(map[string]ArtifactEntryDTO)
	files := make([]ArtifactEntryDTO, 0)
	for _, entry := range manifest {
		p := strings.TrimPrefix(entry.Path, "/")
		if prefix != "" {
			if !strings.HasPrefix(p, prefix) {
				continue
			}
			p = strings.TrimPrefix(p, prefix)
		}
		if p == "" {
			continue
		}
		if idx := strings.IndexByte(p, '/'); idx >= 0 {
			dirName := p[:idx]
			dirPath := dirName
			if prefix != "" {
				dirPath = prefix + dirName
			}
			d := dirs[dirName]
			d.Name = dirName
			d.Path = dirPath
			d.IsDir = true
			d.SizeBytes += entry.SizeBytes
			dirs[dirName] = d
		} else {
			fullPath := p
			if prefix != "" {
				fullPath = prefix + p
			}
			files = append(files, ArtifactEntryDTO{
				Name:      p,
				Path:      fullPath,
				SizeBytes: entry.SizeBytes,
				IsDir:     false,
				MimeType:  entry.MimeType,
			})
		}
	}
	entries := make([]ArtifactEntryDTO, 0, len(dirs)+len(files))
	for _, d := range dirs {
		entries = append(entries, d)
	}
	entries = append(entries, files...)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})
	return entries
}

func findManifestEntry(manifest []ArtifactManifestEntry, relPath string) (ArtifactManifestEntry, bool) {
	for _, entry := range manifest {
		if entry.Path == relPath {
			return entry, true
		}
	}
	return ArtifactManifestEntry{}, false
}

func (h *Handler) s3ArtifactRef(job JobDTO, relPath string) (storage.ObjectRef, error) {
	cleanPath, err := storage.ValidateRelPath(relPath)
	if err != nil {
		return storage.ObjectRef{}, httpx.BadRequest("INVALID_PATH", "invalid artifact path")
	}
	if job.ArtifactsStoragePrefix == "" {
		return storage.ObjectRef{}, httpx.NotFound("artifact storage prefix not found")
	}
	return storage.ObjectRef{
		Backend: storage.BackendS3,
		Bucket:  job.ArtifactsStorageBucket,
		Key:     job.ArtifactsStoragePrefix + cleanPath,
	}, nil
}

func mapArtifactRPCError(msg string) error {
	lower := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case strings.Contains(lower, "purged"):
		return httpx.NewError(http.StatusGone, "ARTIFACTS_PURGED", "job artifacts have been purged")
	case strings.Contains(lower, "not found"), strings.Contains(lower, "no such file"):
		return httpx.NotFound("artifact not found")
	case strings.Contains(lower, "invalid path"), strings.Contains(lower, "traversal"), strings.Contains(lower, "escape"), strings.Contains(lower, "symlink"):
		return httpx.BadRequest("INVALID_PATH", "invalid artifact path")
	default:
		if msg == "" {
			msg = "failed to access job artifacts on compute node"
		}
		return httpx.NewError(http.StatusBadGateway, "ARTIFACT_RPC_FAILED", msg)
	}
}

func parseArtifactListPayload(raw json.RawMessage) ([]ArtifactEntryDTO, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []ArtifactEntryDTO{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var entries []ArtifactEntryDTO
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		if entries == nil {
			entries = []ArtifactEntryDTO{}
		}
		return entries, nil
	}
	var wrap struct {
		Entries []ArtifactEntryDTO `json:"entries"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, err
	}
	if wrap.Entries == nil {
		wrap.Entries = []ArtifactEntryDTO{}
	}
	return wrap.Entries, nil
}

// ListArtifactsData authorizes access and browses a job's output directory tree via compute.job_files WS RPC.
func (h *Handler) ListArtifactsData(ctx context.Context, wsID, jobID, userID uuid.UUID, rawPath string) (ArtifactListDTO, error) {
	relPath, err := validateArtifactPath(rawPath, true)
	if err != nil {
		return ArtifactListDTO{}, err
	}

	job, err := h.authorizeJobArtifactRead(ctx, wsID, jobID, userID)
	if err != nil {
		return ArtifactListDTO{}, err
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		return ArtifactListDTO{}, err
	}
	if job.ArtifactsStorageBackend == storage.BackendS3 {
		return ArtifactListDTO{
			JobID:   job.ID,
			Path:    relPath,
			Entries: listArtifactsFromManifest(job.ArtifactsManifest, relPath),
		}, nil
	}

	outputSubdir := job.OutputSubdir
	if outputSubdir == "" {
		outputSubdir = "outputs"
	}
	resp, err := callNodeRPCFn(h, ctx, *job.NodeID, "compute.job_files", map[string]any{
		"job_id":        job.ID.String(),
		"workspace_id":  wsID.String(),
		"path":          relPath,
		"output_subdir": outputSubdir,
		"task_dir":      job.TaskDir,
	}, artifactListRPCTimeout)
	if err != nil {
		if errors.Is(err, node.ErrNodeOffline) {
			return ArtifactListDTO{}, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
		}
		if errors.Is(err, node.ErrRPCTimeout) {
			return ArtifactListDTO{}, httpx.NewError(http.StatusGatewayTimeout, "NODE_TIMEOUT", "timed out listing job artifacts")
		}
		return ArtifactListDTO{}, err
	}
	if !resp.OK {
		return ArtifactListDTO{}, mapArtifactRPCError(resp.Error)
	}
	entries, err := parseArtifactListPayload(resp.Payload)
	if err != nil {
		return ArtifactListDTO{}, httpx.NewError(http.StatusBadGateway, "INVALID_AGENT_RESPONSE", "failed to parse artifact listing")
	}
	return ArtifactListDTO{
		JobID:   job.ID,
		Path:    relPath,
		Entries: entries,
	}, nil
}

// ListArtifacts browses a job's output directory tree via compute.job_files WS RPC.
func (h *Handler) ListArtifacts(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	res, err := h.ListArtifactsData(r.Context(), wsID, jobID, p.UserID, r.URL.Query().Get("path"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) openArtifactStream(ctx context.Context, job JobDTO, relPath, mode string, maxBytes int64) (*io.PipeReader, func(), error) {
	filename := ""
	if mode == "archive" {
		short := job.ID.String()
		if len(short) > 8 {
			short = short[:8]
		}
		filename = fmt.Sprintf("job-%s-artifacts.zip", short)
	} else {
		filename = sanitizeArtifactDownloadFilename(relPath)
	}

	pr, pw := io.Pipe()
	ticket, expiresAt, err := h.transfers.CreatePushTicket(TransferMeta{
		NodeID:      *job.NodeID,
		WorkspaceID: job.WorkspaceID,
		JobID:       &job.ID,
		RelPath:     relPath,
		Filename:    filename,
		MaxBytes:    maxBytes,
	}, pw)
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		if errors.Is(err, ErrTransferFull) {
			return nil, nil, httpx.NewError(http.StatusTooManyRequests, "TRANSFER_CAPACITY_EXCEEDED", "too many concurrent transfers")
		}
		return nil, nil, err
	}

	outputSubdir := job.OutputSubdir
	if outputSubdir == "" {
		outputSubdir = "outputs"
	}
	payload, err := json.Marshal(map[string]any{
		"job_id":        job.ID.String(),
		"workspace_id":  job.WorkspaceID.String(),
		"path":          relPath,
		"output_subdir": outputSubdir,
		"task_dir":      job.TaskDir,
		"mode":          mode,
		"max_bytes":     maxBytes,
		"ticket":        ticket,
		"transfer_url":  "/api/v1/agent/compute/transfers/" + ticket,
		"expires_at":    expiresAt.UTC(),
	})
	if err != nil {
		h.transfers.Abort(ticket, err)
		_ = pr.Close()
		_ = pw.Close()
		return nil, nil, err
	}

	if err := sendNodeEnvelopeFn(h, *job.NodeID, node.Envelope{
		Type:    "compute.artifact_stream",
		ID:      job.ID.String(),
		Payload: payload,
	}); err != nil {
		h.transfers.Abort(ticket, err)
		_ = pr.Close()
		_ = pw.Close()
		if errors.Is(err, node.ErrNodeOffline) {
			return nil, nil, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
		}
		return nil, nil, err
	}

	stopWatch := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			h.transfers.Abort(ticket, ctx.Err())
			_ = pr.CloseWithError(ctx.Err())
		case <-stopWatch:
		}
	}()

	cleanup := func() {
		close(stopWatch)
		<-watcherDone
		h.transfers.Abort(ticket, ErrTransferAborted)
		_ = pr.Close()
	}
	return pr, cleanup, nil
}

func readBoundedArtifact(pr *io.PipeReader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(pr, maxBytes+1))
	if err != nil {
		if errors.Is(err, ErrTransferTooLarge) {
			return nil, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
				fmt.Sprintf("artifact exceeds preview limit of %d bytes", maxBytes))
		}
		if errors.Is(err, ErrTransferExpired) {
			return nil, httpx.NewError(http.StatusGatewayTimeout, "TRANSFER_TIMEOUT", "timed out waiting for artifact stream from compute node")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to stream artifact from compute node")
	}
	if int64(len(data)) > maxBytes {
		return nil, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("artifact exceeds preview limit of %d bytes", maxBytes))
	}
	return data, nil
}

// PreviewArtifact serves safe whitelisted text (<= 2 MiB) or raster image (<= 20 MiB) artifacts
// with nosniff and a sandboxed CSP header. Active markup (.svg, .html, etc.) is rejected with 415.
func (h *Handler) PreviewArtifact(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relPath, err := validateArtifactPath(r.URL.Query().Get("path"), false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	p := auth.MustPrincipal(r.Context())
	job, err := h.authorizeJobArtifactRead(r.Context(), wsID, jobID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		httpx.WriteError(w, err)
		return
	}

	mediaType, isImage, maxBytes, allowed := classifyPreviewExt(relPath)
	if !allowed {
		httpx.WriteError(w, httpx.NewError(http.StatusUnsupportedMediaType, "UNSUPPORTED_PREVIEW_TYPE",
			"artifact file type is not allowed for inline preview"))
		return
	}

	if job.ArtifactsStorageBackend == storage.BackendS3 {
		entry, ok := findManifestEntry(job.ArtifactsManifest, relPath)
		if !ok {
			httpx.WriteError(w, httpx.NotFound("artifact not found"))
			return
		}
		ref, rErr := h.s3ArtifactRef(job, relPath)
		if rErr != nil {
			httpx.WriteError(w, rErr)
			return
		}
		if isImage {
			// IMPORTANT: Compute output previews MUST use PresignOriginGet (direct COS presigned GET), NOT EdgeOne.
			signedURL, _, sErr := h.storage.PresignOriginGet(r.Context(), ref, storage.PresignOptions{
				ContentDisposition: storage.BuildContentDisposition("inline", path.Base(relPath)),
			})
			if sErr != nil {
				httpx.WriteError(w, sErr)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, signedURL, http.StatusFound)
			return
		}
		if entry.SizeBytes > maxBytes {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
				fmt.Sprintf("artifact exceeds preview limit of %d bytes", maxBytes)))
			return
		}
		rc, oErr := h.storage.OpenObject(r.Context(), ref)
		if oErr != nil {
			httpx.WriteError(w, oErr)
			return
		}
		defer func() { _ = rc.Close() }()
		data, dErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
		if dErr != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to read artifact from storage"))
			return
		}
		if int64(len(data)) > maxBytes {
			httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
				fmt.Sprintf("artifact exceeds preview limit of %d bytes", maxBytes)))
			return
		}
		data = []byte(strings.ToValidUTF8(string(data), "\uFFFD"))
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", previewCSPHeader)
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	pr, cleanup, err := h.openArtifactStream(r.Context(), job, relPath, "file", maxBytes)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer cleanup()

	data, err := readBoundedArtifact(pr, maxBytes)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if isImage {
		sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(data))
		if strings.ToLower(sniffed) != mediaType {
			httpx.WriteError(w, httpx.NewError(http.StatusUnsupportedMediaType, "UNSUPPORTED_PREVIEW_TYPE",
				"artifact content does not match allowed image type"))
			return
		}
	} else {
		data = []byte(strings.ToValidUTF8(string(data), "\uFFFD"))
	}

	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", previewCSPHeader)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// ReadArtifactText reads a whitelisted text artifact up to maxBytes (defaults to 256 KiB, capped at 2 MiB).
// Reused by the MCP read_compute_artifact_text tool.
func (h *Handler) ReadArtifactText(ctx context.Context, wsID, jobID, userID uuid.UUID, relPath string, maxBytes int64) (string, error) {
	cleanPath, err := validateArtifactPath(relPath, false)
	if err != nil {
		return "", err
	}
	job, err := h.authorizeJobArtifactRead(ctx, wsID, jobID, userID)
	if err != nil {
		return "", err
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		return "", err
	}

	_, isImage, _, allowed := classifyPreviewExt(cleanPath)
	if !allowed || isImage {
		return "", httpx.NewError(http.StatusUnsupportedMediaType, "UNSUPPORTED_PREVIEW_TYPE",
			"artifact file type is not allowed for text reading")
	}

	limit := maxBytes
	if limit <= 0 {
		limit = defaultReadArtifactBytes
	}
	if limit > maxPreviewTextBytes {
		limit = maxPreviewTextBytes
	}

	if job.ArtifactsStorageBackend == storage.BackendS3 {
		if _, ok := findManifestEntry(job.ArtifactsManifest, cleanPath); !ok {
			return "", httpx.NotFound("artifact not found")
		}
		ref, rErr := h.s3ArtifactRef(job, cleanPath)
		if rErr != nil {
			return "", rErr
		}
		rc, oErr := h.storage.OpenObject(ctx, ref)
		if oErr != nil {
			return "", oErr
		}
		defer func() { _ = rc.Close() }()
		data, dErr := io.ReadAll(io.LimitReader(rc, limit+1))
		if dErr != nil {
			return "", httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to read artifact from storage")
		}
		if int64(len(data)) > limit {
			return "", httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
				fmt.Sprintf("artifact exceeds limit of %d bytes", limit))
		}
		sanitized := strings.ToValidUTF8(string(data), "\uFFFD")
		if int64(len(sanitized)) > limit {
			sanitized = truncateUTF8Prefix(sanitized, int(limit))
		}
		return sanitized, nil
	}

	pr, cleanup, err := h.openArtifactStream(ctx, job, cleanPath, "file", limit)
	if err != nil {
		return "", err
	}
	defer cleanup()

	data, err := readBoundedArtifact(pr, limit)
	if err != nil {
		return "", err
	}
	sanitized := strings.ToValidUTF8(string(data), "\uFFFD")
	if int64(len(sanitized)) > limit {
		sanitized = truncateUTF8Prefix(sanitized, int(limit))
	}
	return sanitized, nil
}

func (h *Handler) streamArtifactDownload(w http.ResponseWriter, r *http.Request, job JobDTO, relPath, mode string) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	pr, cleanup, err := h.openArtifactStream(r.Context(), job, relPath, mode, 0)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer cleanup()

	// Peek the first chunk before committing 200 OK headers so immediate agent/ticket errors return JSON.
	buf := make([]byte, streamBufSize)
	n, readErr := pr.Read(buf)
	if n == 0 && readErr != nil && !errors.Is(readErr, io.EOF) {
		if errors.Is(readErr, ErrTransferExpired) {
			httpx.WriteError(w, httpx.NewError(http.StatusGatewayTimeout, "TRANSFER_TIMEOUT", "timed out waiting for artifact stream from compute node"))
			return
		}
		if r.Context().Err() != nil {
			return
		}
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to stream artifact from compute node"))
		return
	}

	contentType := "application/octet-stream"
	filename := sanitizeArtifactDownloadFilename(relPath)
	if mode == "archive" {
		contentType = "application/zip"
		short := job.ID.String()
		if len(short) > 8 {
			short = short[:8]
		}
		if relPath != "" {
			filename = sanitizeArtifactDownloadFilename(path.Base(relPath)) + ".zip"
		} else {
			filename = fmt.Sprintf("job-%s-artifacts.zip", short)
		}
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.WriteHeader(http.StatusOK)

	if n > 0 {
		if _, err := w.Write(buf[:n]); err != nil {
			return
		}
	}
	if !errors.Is(readErr, io.EOF) {
		_, _ = io.CopyBuffer(w, pr, buf)
	}
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func (h *Handler) streamS3ArtifactDownload(w http.ResponseWriter, r *http.Request, job JobDTO, relPath string) {
	if _, ok := findManifestEntry(job.ArtifactsManifest, relPath); !ok {
		httpx.WriteError(w, httpx.NotFound("artifact not found"))
		return
	}
	ref, rErr := h.s3ArtifactRef(job, relPath)
	if rErr != nil {
		httpx.WriteError(w, rErr)
		return
	}
	filename := sanitizeArtifactDownloadFilename(relPath)
	safeCD := storage.BuildContentDisposition("attachment", filename)
	// IMPORTANT: Compute output downloads MUST use PresignOriginGet (direct COS presigned GET), NOT EdgeOne.
	signedURL, _, sErr := h.storage.PresignOriginGet(r.Context(), ref, storage.PresignOptions{
		ContentDisposition: safeCD,
	})
	if sErr != nil {
		httpx.WriteError(w, sErr)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, signedURL, http.StatusFound)
}

func (h *Handler) streamS3ArtifactArchive(w http.ResponseWriter, r *http.Request, job JobDTO, relPath string) {
	var selected []ArtifactManifestEntry
	var totalBytes int64
	prefix := ""
	if relPath != "" {
		prefix = relPath + "/"
	}
	for _, entry := range job.ArtifactsManifest {
		if relPath == "" || entry.Path == relPath || strings.HasPrefix(entry.Path, prefix) {
			if _, vErr := storage.ValidateRelPath(entry.Path); vErr != nil {
				continue
			}
			totalBytes += entry.SizeBytes
			selected = append(selected, entry)
		}
	}
	if len(selected) == 0 {
		httpx.WriteError(w, httpx.NotFound("artifact not found"))
		return
	}
	if totalBytes > maxS3ArchiveZipBytes {
		httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			"archive exceeds maximum streaming zip size"))
		return
	}

	short := job.ID.String()
	if len(short) > 8 {
		short = short[:8]
	}
	filename := fmt.Sprintf("job-%s-artifacts.zip", short)
	if relPath != "" {
		filename = sanitizeArtifactDownloadFilename(path.Base(relPath)) + ".zip"
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.WriteHeader(http.StatusOK)

	zw := zip.NewWriter(w)
	buf := make([]byte, streamBufSize)
	var writtenTotal int64
	for _, entry := range selected {
		if r.Context().Err() != nil {
			break
		}
		ref, rErr := h.s3ArtifactRef(job, entry.Path)
		if rErr != nil {
			continue
		}
		obj, oErr := h.storage.OpenObject(r.Context(), ref)
		if oErr != nil {
			continue
		}
		zipName := entry.Path
		if prefix != "" && strings.HasPrefix(zipName, prefix) {
			zipName = strings.TrimPrefix(zipName, prefix)
		} else if relPath != "" && zipName == relPath {
			zipName = path.Base(zipName)
		}
		fw, zErr := zw.Create(zipName)
		if zErr != nil {
			_ = obj.Close()
			break
		}
		remaining := maxS3ArchiveZipBytes - writtenTotal
		if remaining <= 0 {
			_ = obj.Close()
			break
		}
		n, _ := io.CopyBuffer(fw, io.LimitReader(obj, remaining), buf)
		writtenTotal += n
		_ = obj.Close()
	}
	_ = zw.Close()
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

// DownloadArtifact streams a single output file directly from the compute node as an attachment,
// or redirects to a direct COS presigned GET URL for S3-archived jobs.
func (h *Handler) DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relPath, err := validateArtifactPath(r.URL.Query().Get("path"), false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	p := auth.MustPrincipal(r.Context())
	job, err := h.authorizeJobArtifactRead(r.Context(), wsID, jobID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if job.ArtifactsStorageBackend == storage.BackendS3 {
		h.streamS3ArtifactDownload(w, r, job, relPath)
		return
	}
	h.streamArtifactDownload(w, r, job, relPath, "file")
}

// DownloadArtifactArchive streams the job's outputs (or a subdirectory) as a .zip archive.
func (h *Handler) DownloadArtifactArchive(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relPath, err := validateArtifactPath(r.URL.Query().Get("path"), true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	p := auth.MustPrincipal(r.Context())
	job, err := h.authorizeJobArtifactRead(r.Context(), wsID, jobID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if job.ArtifactsStorageBackend == storage.BackendS3 {
		h.streamS3ArtifactArchive(w, r, job, relPath)
		return
	}
	h.streamArtifactDownload(w, r, job, relPath, "archive")
}

type signedArtifactToken struct {
	WorkspaceID uuid.UUID `json:"w"`
	JobID       uuid.UUID `json:"j"`
	UserID      uuid.UUID `json:"u"`
	RelPath     string    `json:"p"`
	ExpiresNano int64     `json:"e"`
	Nonce       string    `json:"n"`
}

func (h *Handler) signArtifactPayload(payloadB64 string) string {
	mac := hmac.New(sha256.New, h.artifactKey)
	mac.Write([]byte(payloadB64))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignArtifactDownloadURL issues a short-lived HMAC-SHA256 signed download URL for an artifact
// (or the full .zip archive when relPath is empty) without exposing any user PAT in the URL.
func (h *Handler) SignArtifactDownloadURL(wsID, jobID, userID uuid.UUID, relPath string) (string, time.Time, error) {
	cleanPath, err := validateArtifactPath(relPath, true)
	if err != nil {
		return "", time.Time{}, err
	}
	if len(h.artifactKey) == 0 {
		return "", time.Time{}, errors.New("artifact signing key is not configured")
	}

	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", time.Time{}, err
	}
	exp := time.Now().UTC().Add(artifactSignedURLTTL)
	raw, err := json.Marshal(signedArtifactToken{
		WorkspaceID: wsID,
		JobID:       jobID,
		UserID:      userID,
		RelPath:     cleanPath,
		ExpiresNano: exp.UnixNano(),
		Nonce:       hex.EncodeToString(nonce[:]),
	})
	if err != nil {
		return "", time.Time{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	token := payloadB64 + "." + h.signArtifactPayload(payloadB64)

	relURL := fmt.Sprintf("/api/v1/workspaces/%s/compute/jobs/%s/artifacts/signed?token=%s",
		wsID.String(), jobID.String(), url.QueryEscape(token))
	if pub := strings.TrimRight(strings.TrimSpace(h.opts.PublicURL), "/"); pub != "" {
		return pub + relURL, exp, nil
	}
	return relURL, exp, nil
}

func (h *Handler) verifySignedArtifactToken(token string) (signedArtifactToken, error) {
	if len(h.artifactKey) == 0 {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "artifact signing is unavailable")
	}
	if token == "" || len(token) > maxSignedArtifactTokenLen {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token")
	}
	gotSig, err := hex.DecodeString(parts[1])
	if err != nil || len(gotSig) != sha256.Size {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token signature")
	}
	mac := hmac.New(sha256.New, h.artifactKey)
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token signature")
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token payload")
	}
	var tok signedArtifactToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid download token payload")
	}
	if time.Now().UTC().After(time.Unix(0, tok.ExpiresNano).UTC()) {
		return signedArtifactToken{}, httpx.Forbidden("TOKEN_EXPIRED", "download token has expired")
	}
	cleanPath, err := validateArtifactPath(tok.RelPath, true)
	if err != nil {
		return signedArtifactToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid artifact path in token")
	}
	tok.RelPath = cleanPath
	return tok, nil
}

// ServeSignedArtifactDownload verifies a short-lived HMAC-SHA256 signed token, re-validates
// active user status and compute RBAC, and streams the artifact or archive as an attachment.
func (h *Handler) ServeSignedArtifactDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")

	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tok, err := h.verifySignedArtifactToken(strings.TrimSpace(r.URL.Query().Get("token")))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tok.WorkspaceID != wsID || tok.JobID != jobID {
		httpx.WriteError(w, httpx.Forbidden("TOKEN_MISMATCH", "download token does not match requested job"))
		return
	}

	active, err := checkUserActiveFn(h, r.Context(), tok.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !active {
		httpx.WriteError(w, httpx.Forbidden("USER_DISABLED", "user account is disabled"))
		return
	}

	job, err := h.authorizeJobArtifactRead(r.Context(), wsID, jobID, tok.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if access, accErr := h.authorizeJobNodePtr(r.Context(), wsID, job, tok.UserID, false); accErr != nil {
		httpx.WriteError(w, accErr)
		return
	} else if !access.AllowMCP {
		httpx.WriteError(w, httpx.Forbidden("MCP_DISABLED", "MCP access is disabled for this compute node binding"))
		return
	}
	if err := h.ensureArtifactsAvailable(job); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if job.ArtifactsStorageBackend == storage.BackendS3 {
		if tok.RelPath == "" {
			h.streamS3ArtifactArchive(w, r, job, "")
			return
		}
		h.streamS3ArtifactDownload(w, r, job, tok.RelPath)
		return
	}

	mode := "file"
	if tok.RelPath == "" {
		mode = "archive"
	}
	h.streamArtifactDownload(w, r, job, tok.RelPath, mode)
}
