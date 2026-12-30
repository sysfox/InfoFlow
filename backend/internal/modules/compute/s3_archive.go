package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

const (
	archiveBatchSize            = 64
	defaultOutputMaxArchiveMB   = 1024
	defaultOutputMaxArchiveFile = 1000
	archiveStaleTimeout         = 2 * time.Hour
	archiveFullVerifyThreshold  = 200
	archiveSampleVerifyCount    = 40
	archiveRetryMaxDepth        = 16
)

type archiveJobState struct {
	jobID        uuid.UUID
	nodeID       uuid.UUID
	workspaceID  uuid.UUID
	submittedBy  *uuid.UUID
	bucket       string
	prefix       string
	manifest     []ArtifactManifestEntry
	totalBatches int
	doneBatches  map[int]bool
	updatedAt    time.Time
}

type archiveFileSpec struct {
	RelPath            string `json:"rel_path"`
	UploadURL          string `json:"upload_url"`
	SizeBytes          int64  `json:"size_bytes"`
	ContentType        string `json:"content_type"`
	ContentDisposition string `json:"content_disposition"`
}

type archiveBatchCommand struct {
	JobID        string            `json:"job_id"`
	WorkspaceID  string            `json:"workspace_id,omitempty"`
	OutputSubdir string            `json:"output_subdir,omitempty"`
	TaskDir      string            `json:"task_dir,omitempty"`
	BatchIndex   int               `json:"batch_index"`
	TotalBatches int               `json:"total_batches"`
	Files        []archiveFileSpec `json:"files"`
}

type archiveProgressPayload struct {
	JobID         string `json:"job_id"`
	UploadedFiles int    `json:"uploaded_files"`
	TotalFiles    int    `json:"total_files"`
	UploadedBytes int64  `json:"uploaded_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
}

type archiveFailedFile struct {
	RelPath string `json:"rel_path"`
	Error   string `json:"error"`
}

type archiveAckPayload struct {
	JobID         string              `json:"job_id"`
	BatchIndex    int                 `json:"batch_index"`
	OK            bool                `json:"ok"`
	UploadedFiles int                 `json:"uploaded_files"`
	Error         string              `json:"error,omitempty"`
	FailedFiles   []archiveFailedFile `json:"failed_files,omitempty"`
}

func (h *Handler) putArchiveState(st *archiveJobState) {
	h.archiveStatesMu.Lock()
	defer h.archiveStatesMu.Unlock()
	if len(h.archiveStates) >= maxArchiveStateSize {
		var oldestID uuid.UUID
		var oldestAt time.Time
		first := true
		for k, v := range h.archiveStates {
			if first || v.updatedAt.Before(oldestAt) {
				oldestID = k
				oldestAt = v.updatedAt
				first = false
			}
		}
		if !first {
			delete(h.archiveStates, oldestID)
		}
	}
	h.archiveStates[st.jobID] = st
}

func (h *Handler) popArchiveState(jobID uuid.UUID) (*archiveJobState, bool) {
	h.archiveStatesMu.Lock()
	defer h.archiveStatesMu.Unlock()
	st, ok := h.archiveStates[jobID]
	if ok {
		delete(h.archiveStates, jobID)
	}
	return st, ok
}

func (h *Handler) pruneStaleArchiveStates(cutoff time.Time) {
	h.archiveStatesMu.Lock()
	defer h.archiveStatesMu.Unlock()
	for k, v := range h.archiveStates {
		if v.updatedAt.Before(cutoff) {
			delete(h.archiveStates, k)
		}
	}
}

func (h *Handler) nodeSupportsS3Transfer(ctx context.Context, nodeID uuid.UUID) bool {
	if h.db == nil || h.db.ActivePool() == nil {
		return false
	}
	var raw []byte
	if err := h.db.QueryRow(ctx, `SELECT compute_capabilities FROM nodes WHERE id = $1`, nodeID).Scan(&raw); err != nil {
		return false
	}
	if len(raw) <= 2 {
		return false
	}
	var caps node.ComputeCapabilities
	if err := json.Unmarshal(raw, &caps); err != nil {
		return false
	}
	return caps.S3Transfer
}

func (h *Handler) outputArchiveLimits() (enabled bool, maxBytes int64, maxFiles int) {
	if h.storage == nil {
		return false, 0, defaultOutputMaxArchiveFile
	}
	settings := h.storage.CurrentSettings()
	if !settings.OutputArchiveEnabled {
		return false, 0, defaultOutputMaxArchiveFile
	}
	maxMB := settings.OutputMaxArchiveMB
	if maxMB <= 0 {
		maxMB = defaultOutputMaxArchiveMB
	}
	maxFiles = settings.OutputMaxArchiveFiles
	if maxFiles <= 0 {
		maxFiles = defaultOutputMaxArchiveFile
	}
	return true, int64(maxMB) << 20, maxFiles
}

func (h *Handler) maxArchiveFilesSetting() int {
	if h.storage != nil {
		if n := h.storage.CurrentSettings().OutputMaxArchiveFiles; n > 0 {
			return n
		}
	}
	return defaultOutputMaxArchiveFile
}

func (h *Handler) artifactsExpiresAt(now time.Time) *time.Time {
	return h.s3BundleExpiresAt(now)
}

func (h *Handler) markArchiveStatus(ctx context.Context, wsID, jobID uuid.UUID, status, errMsg string) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	trimmedErr := truncateUTF8Prefix(strings.TrimSpace(errMsg), maxErrorMessageBytes)
	_, err := h.db.Exec(ctx, `
		UPDATE compute_jobs
		SET artifacts_archive_status = $3,
		    artifacts_archive_error = $4,
		    updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
	`, jobID, wsID, status, trimmedErr)
	if err != nil {
		slog.Warn("failed to update artifact archive status", "job_id", jobID, "status", status, "err", err)
	}
}

func (h *Handler) maybeStartArtifactArchive(
	ctx context.Context,
	nodeID, wsID, jobID uuid.UUID,
	submittedBy *uuid.UUID,
	outputSubdir, taskDir string,
	summaryJSON []byte,
	manifest []ArtifactManifestEntry,
	truncated bool,
	nodeSupportsS3 bool,
) string {
	if !h.storageReadyForWrite() || !nodeSupportsS3 {
		return "none"
	}
	enabled, maxBytes, maxFiles := h.outputArchiveLimits()
	if !enabled {
		return "none"
	}

	var totalBytes int64
	for _, entry := range manifest {
		if entry.SizeBytes < 0 {
			h.markArchiveStatus(ctx, wsID, jobID, "failed", "invalid negative artifact file size")
			return "failed"
		}
		totalBytes += entry.SizeBytes
	}
	if len(summaryJSON) > 2 {
		var sumObj struct {
			TotalBytes int64 `json:"total_bytes"`
		}
		if json.Unmarshal(summaryJSON, &sumObj) == nil && sumObj.TotalBytes > totalBytes {
			totalBytes = sumObj.TotalBytes
		}
	}

	if len(manifest) == 0 && !truncated && totalBytes == 0 {
		return "none"
	}
	if truncated || len(manifest) > maxFiles || totalBytes > maxBytes {
		msg := fmt.Sprintf("output archive exceeds configured limits (files=%d/%d, bytes=%d/%d, truncated=%v)",
			len(manifest), maxFiles, totalBytes, maxBytes, truncated)
		h.markArchiveStatus(ctx, wsID, jobID, "skipped_limit", msg)
		h.publishEvent(ctx, wsID, "compute.job.updated", jobID, submittedBy)
		return "skipped_limit"
	}

	// Validate all relative paths before signing any URLs.
	cleanManifest := make([]ArtifactManifestEntry, len(manifest))
	for i, entry := range manifest {
		cleanPath, err := storage.ValidateRelPath(entry.Path)
		if err != nil {
			h.markArchiveStatus(ctx, wsID, jobID, "failed", "invalid artifact relative path")
			return "failed"
		}
		entry.Path = cleanPath
		if entry.MimeType == "" {
			entry.MimeType = "application/octet-stream"
		}
		cleanManifest[i] = entry
	}

	now := time.Now().UTC()
	settings := h.storage.CurrentSettings()
	prefix, err := storage.BuildPrefix(
		settings.KeyPrefix,
		storage.DomainCompute,
		"outputs",
		wsID.String(),
		fmt.Sprintf("%04d", now.Year()),
		fmt.Sprintf("%02d", int(now.Month())),
		jobID.String(),
	)
	if err != nil {
		h.markArchiveStatus(ctx, wsID, jobID, "failed", "failed to build archive storage prefix")
		return "failed"
	}
	bucket := h.storage.CurrentBucket()
	uploadTTL := h.effectiveUploadURLTTL()

	if outputSubdir == "" {
		outputSubdir = "outputs"
	}

	totalBatches := (len(cleanManifest) + archiveBatchSize - 1) / archiveBatchSize
	commands := make([]archiveBatchCommand, 0, totalBatches)
	for b := 0; b < totalBatches; b++ {
		start := b * archiveBatchSize
		end := start + archiveBatchSize
		if end > len(cleanManifest) {
			end = len(cleanManifest)
		}
		files := make([]archiveFileSpec, 0, end-start)
		for _, entry := range cleanManifest[start:end] {
			key := prefix + entry.Path
			safeCT, safeCD := storage.SafeAttachmentHeaders(entry.MimeType, storage.SanitizedExt(entry.Path), path.Base(entry.Path))
			uploadURL, _, pErr := h.storage.PresignUpload(ctx, key, storage.PresignOptions{
				TTL:                uploadTTL,
				ContentType:        safeCT,
				ContentLength:      entry.SizeBytes,
				ContentDisposition: safeCD,
			})
			if pErr != nil {
				h.markArchiveStatus(ctx, wsID, jobID, "failed", "failed to presign artifact upload URL")
				return "failed"
			}
			files = append(files, archiveFileSpec{
				RelPath:            entry.Path,
				UploadURL:          uploadURL,
				SizeBytes:          entry.SizeBytes,
				ContentType:        safeCT,
				ContentDisposition: safeCD,
			})
		}
		commands = append(commands, archiveBatchCommand{
			JobID:        jobID.String(),
			WorkspaceID:  wsID.String(),
			OutputSubdir: outputSubdir,
			TaskDir:      taskDir,
			BatchIndex:   b,
			TotalBatches: totalBatches,
			Files:        files,
		})
	}

	if h.db != nil && h.db.ActivePool() != nil {
		if _, uErr := h.db.Exec(ctx, `
			UPDATE compute_jobs
			SET artifacts_archive_status = 'pending',
			    artifacts_archive_error = '',
			    artifacts_storage_bucket = $3,
			    artifacts_storage_prefix = $4,
			    updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, jobID, wsID, bucket, prefix); uErr != nil {
			slog.Warn("failed to set artifact archive pending status", "job_id", jobID, "err", uErr)
			return "failed"
		}
	}

	var subCopy *uuid.UUID
	if submittedBy != nil {
		u := *submittedBy
		subCopy = &u
	}
	h.putArchiveState(&archiveJobState{
		jobID:        jobID,
		nodeID:       nodeID,
		workspaceID:  wsID,
		submittedBy:  subCopy,
		bucket:       bucket,
		prefix:       prefix,
		manifest:     cleanManifest,
		totalBatches: totalBatches,
		doneBatches:  make(map[int]bool, totalBatches),
		updatedAt:    now,
	})

	for _, cmd := range commands {
		raw, mErr := json.Marshal(cmd)
		if mErr != nil {
			h.popArchiveState(jobID)
			h.markArchiveStatus(ctx, wsID, jobID, "failed", "failed to encode archive command")
			return "failed"
		}
		if sErr := sendNodeEnvelopeFn(h, nodeID, node.Envelope{
			Type:    "compute.archive_artifacts",
			ID:      jobID.String(),
			Payload: raw,
		}); sErr != nil {
			h.popArchiveState(jobID)
			h.markArchiveStatus(ctx, wsID, jobID, "failed", "failed to dispatch archive command to node")
			return "failed"
		}
	}

	h.publishEvent(ctx, wsID, "compute.job.updated", jobID, submittedBy)
	return "pending"
}

func (h *Handler) handleArchiveProgress(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var msg archiveProgressPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	jobID, err := id.Parse(strings.TrimSpace(msg.JobID))
	if err != nil {
		return
	}

	h.archiveStatesMu.Lock()
	if st, ok := h.archiveStates[jobID]; ok {
		if st.nodeID != nodeID {
			h.archiveStatesMu.Unlock()
			return
		}
		st.updatedAt = time.Now().UTC()
	}
	h.archiveStatesMu.Unlock()

	_, err = h.db.Exec(ctx, `
		UPDATE compute_jobs
		SET artifacts_archive_status = 'uploading',
		    updated_at = NOW()
		WHERE id = $1 AND node_id = $2 AND artifacts_archive_status IN ('pending', 'uploading')
	`, jobID, nodeID)
	if err != nil {
		slog.Warn("compute.artifacts_archive_progress update failed", "job_id", jobID, "err", err)
	}
}

func selectVerifyIndices(total int) []int {
	if total <= archiveFullVerifyThreshold {
		idx := make([]int, total)
		for i := range idx {
			idx[i] = i
		}
		return idx
	}
	seen := make(map[int]struct{}, archiveSampleVerifyCount)
	indices := make([]int, 0, archiveSampleVerifyCount)
	add := func(i int) {
		if i < 0 || i >= total {
			return
		}
		if _, exists := seen[i]; exists {
			return
		}
		seen[i] = struct{}{}
		indices = append(indices, i)
	}
	for i := 0; i < 10; i++ {
		add(i)
	}
	for i := total - 10; i < total; i++ {
		add(i)
	}
	step := total / 20
	if step < 1 {
		step = 1
	}
	for i := 10; i < total-10; i += step {
		add(i)
		if len(indices) >= archiveSampleVerifyCount {
			break
		}
	}
	return indices
}

func (h *Handler) verifyArchivedManifest(ctx context.Context, bucket, prefix string, manifest []ArtifactManifestEntry) error {
	if !h.storageReadyForRead() {
		return storage.ErrNotConfigured
	}
	indices := selectVerifyIndices(len(manifest))
	for _, idx := range indices {
		entry := manifest[idx]
		ref := storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     prefix + entry.Path,
		}
		head, err := h.storage.HeadObject(ctx, ref)
		if err != nil {
			return fmt.Errorf("missing archived object %s: %w", entry.Path, err)
		}
		if head.SizeBytes != entry.SizeBytes {
			return fmt.Errorf("size mismatch for archived object %s (got %d, want %d)", entry.Path, head.SizeBytes, entry.SizeBytes)
		}
	}
	return nil
}

func (h *Handler) handleArchiveAck(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var ack archiveAckPayload
	if err := json.Unmarshal(payload, &ack); err != nil {
		return
	}
	jobID, err := id.Parse(strings.TrimSpace(ack.JobID))
	if err != nil {
		return
	}

	h.archiveStatesMu.Lock()
	st, ok := h.archiveStates[jobID]
	if !ok {
		h.archiveStatesMu.Unlock()
		return
	}
	if st.nodeID != nodeID {
		h.archiveStatesMu.Unlock()
		return
	}
	if !ack.OK {
		delete(h.archiveStates, jobID)
		h.archiveStatesMu.Unlock()
		errMsg := strings.TrimSpace(ack.Error)
		if errMsg == "" && len(ack.FailedFiles) > 0 {
			errMsg = fmt.Sprintf("failed to upload %s: %s", ack.FailedFiles[0].RelPath, ack.FailedFiles[0].Error)
		}
		if errMsg == "" {
			errMsg = "artifact archive failed on compute node"
		}
		h.markArchiveStatus(ctx, st.workspaceID, jobID, "failed", errMsg)
		h.publishEvent(ctx, st.workspaceID, "compute.job.updated", jobID, st.submittedBy)
		return
	}

	st.doneBatches[ack.BatchIndex] = true
	st.updatedAt = time.Now().UTC()
	allDone := len(st.doneBatches) >= st.totalBatches
	if !allDone {
		h.archiveStatesMu.Unlock()
		return
	}
	delete(h.archiveStates, jobID)
	h.archiveStatesMu.Unlock()

	if vErr := h.verifyArchivedManifest(ctx, st.bucket, st.prefix, st.manifest); vErr != nil {
		h.markArchiveStatus(ctx, st.workspaceID, jobID, "failed", vErr.Error())
		h.publishEvent(ctx, st.workspaceID, "compute.job.updated", jobID, st.submittedBy)
		return
	}

	manifestJSON, mErr := json.Marshal(st.manifest)
	if mErr != nil {
		h.markArchiveStatus(ctx, st.workspaceID, jobID, "failed", "failed to serialize artifact manifest")
		return
	}
	expiresAt := h.artifactsExpiresAt(time.Now().UTC())

	_, uErr := h.db.Exec(ctx, `
		UPDATE compute_jobs
		SET artifacts_storage_backend = 's3',
		    artifacts_storage_bucket = $3,
		    artifacts_storage_prefix = $4,
		    artifacts_archive_status = 'archived',
		    artifacts_archive_error = '',
		    artifacts_manifest = $5::jsonb,
		    artifacts_archived_at = NOW(),
		    artifacts_expires_at = $6,
		    updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
	`, jobID, st.workspaceID, st.bucket, st.prefix, manifestJSON, expiresAt)
	if uErr != nil {
		slog.Warn("failed to finalize archived job artifacts", "job_id", jobID, "err", uErr)
		return
	}
	h.publishEvent(ctx, st.workspaceID, "compute.job.updated", jobID, st.submittedBy)
}

func (h *Handler) collectOutputsManifestViaRPC(ctx context.Context, job JobDTO, maxFiles int) ([]ArtifactManifestEntry, bool, error) {
	if job.NodeID == nil {
		return nil, false, httpx.Conflict("JOB_NODE_DELETED", "compute node has been deleted")
	}
	outputSubdir := job.OutputSubdir
	if outputSubdir == "" {
		outputSubdir = "outputs"
	}
	type dirItem struct {
		rel   string
		depth int
	}
	queue := []dirItem{{rel: "", depth: 0}}
	manifest := make([]ArtifactManifestEntry, 0)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		resp, err := callNodeRPCFn(h, ctx, *job.NodeID, "compute.job_files", map[string]any{
			"job_id":        job.ID.String(),
			"workspace_id":  job.WorkspaceID.String(),
			"path":          cur.rel,
			"output_subdir": outputSubdir,
			"task_dir":      job.TaskDir,
		}, artifactListRPCTimeout)
		if err != nil {
			return nil, false, err
		}
		if !resp.OK {
			return nil, false, mapArtifactRPCError(resp.Error)
		}
		entries, err := parseArtifactListPayload(resp.Payload)
		if err != nil {
			return nil, false, httpx.NewError(http.StatusBadGateway, "INVALID_AGENT_RESPONSE", "failed to parse artifact listing")
		}
		for _, entry := range entries {
			relPath := entry.Path
			if relPath == "" {
				if cur.rel == "" {
					relPath = entry.Name
				} else {
					relPath = cur.rel + "/" + entry.Name
				}
			}
			cleanPath, pErr := storage.ValidateRelPath(relPath)
			if pErr != nil {
				continue
			}
			if entry.IsDir {
				if cur.depth+1 <= archiveRetryMaxDepth {
					queue = append(queue, dirItem{rel: cleanPath, depth: cur.depth + 1})
				}
				continue
			}
			if len(manifest) >= maxFiles {
				return manifest, true, nil
			}
			mt := strings.TrimSpace(entry.MimeType)
			if mt == "" {
				mt = "application/octet-stream"
			}
			manifest = append(manifest, ArtifactManifestEntry{
				Path:      cleanPath,
				SizeBytes: entry.SizeBytes,
				MimeType:  mt,
			})
		}
	}
	return manifest, false, nil
}

// RetryArtifactArchive re-lists outputs on an online capable compute node and re-dispatches
// compute.archive_artifacts for a job whose artifacts_archive_status is 'failed'.
func (h *Handler) RetryArtifactArchive(w http.ResponseWriter, r *http.Request) {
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

	job, err := h.queryJobInWorkspace(r.Context(), wsID, jobID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.authorizeJobNodePtr(r.Context(), wsID, job, p.UserID, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	isOwner := job.SubmittedBy != nil && *job.SubmittedBy == p.UserID
	if !access.IsAdmin && !isOwner {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can retry artifact archiving"))
		return
	}
	if job.ArtifactsArchiveStatus != "failed" {
		httpx.WriteError(w, httpx.Conflict("ARCHIVE_NOT_FAILED", "only failed artifact archives can be retried"))
		return
	}
	if job.NodeID == nil {
		httpx.WriteError(w, httpx.Conflict("JOB_NODE_DELETED", "compute node has been deleted; cannot retry archiving"))
		return
	}
	if !h.storageReadyForWrite() {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured"))
		return
	}
	if !nodeIsOnlineFn(h, *job.NodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}
	if !h.nodeSupportsS3Transfer(r.Context(), *job.NodeID) {
		httpx.WriteError(w, httpx.BadRequest("AGENT_UPGRADE_REQUIRED", "compute-agent version does not support S3 artifact archiving; please upgrade"))
		return
	}

	_, _, maxFiles := h.outputArchiveLimits()
	manifest, truncated, err := h.collectOutputsManifestViaRPC(r.Context(), job, maxFiles)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	status := h.maybeStartArtifactArchive(
		r.Context(), *job.NodeID, wsID, jobID, job.SubmittedBy,
		job.OutputSubdir, job.TaskDir, nil, manifest, truncated, true,
	)

	h.recordAudit(r.Context(), wsID, job.NodeID, &p.UserID, "compute.job.archive_retry", job.Name, map[string]any{
		"job_id": job.ID.String(),
		"status": status,
		"files":  len(manifest),
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
		"status": status,
	})
}
