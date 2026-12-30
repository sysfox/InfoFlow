package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	schedulerSweepInterval = 5 * time.Second
	s3SweepInterval        = 1 * time.Hour
	maxLogTailBytes        = 64 << 10 // 64 KiB
	maxErrorMessageBytes   = 4096
	maxGCReportIDs         = 500
	maxArtifactTotalBytes  = int64(999_999_999_999_999_999) // 18 digits max; matches SQL bigint guard
	revertDispatchTimeout  = 5 * time.Second
)

// SchedulerNodeState captures live dispatch constraints for a single compute node.
type SchedulerNodeState struct {
	NodeID               uuid.UUID
	Online               bool
	Paused               bool
	GlobalMaxConcurrency int
	ActiveGlobal         int
	ActiveByWorkspace    map[uuid.UUID]int
	BindingMaxByWS       map[uuid.UUID]int
	BindingEnabledByWS   map[uuid.UUID]bool
}

// SchedulerCandidate represents one queued compute job eligible for scheduling.
type SchedulerCandidate struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	Priority    int
	QueuedAt    time.Time
}

// SelectDispatchCandidates selects queued jobs to dispatch for one node while honoring
// paused state, online status, global_max_concurrency, binding.enabled, binding.max_concurrency,
// and ordering strictly by priority DESC, queued_at ASC, id ASC.
func SelectDispatchCandidates(state SchedulerNodeState, queued []SchedulerCandidate) []SchedulerCandidate {
	if !state.Online || state.Paused || len(queued) == 0 {
		return nil
	}
	globalMax := state.GlobalMaxConcurrency
	if globalMax <= 0 {
		globalMax = 1
	}
	activeGlobal := state.ActiveGlobal
	if activeGlobal >= globalMax {
		return nil
	}

	activeByWS := make(map[uuid.UUID]int, len(state.ActiveByWorkspace))
	for wsID, cnt := range state.ActiveByWorkspace {
		activeByWS[wsID] = cnt
	}

	sorted := make([]SchedulerCandidate, len(queued))
	copy(sorted, queued)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority > sorted[j].Priority
		}
		if !sorted[i].QueuedAt.Equal(sorted[j].QueuedAt) {
			return sorted[i].QueuedAt.Before(sorted[j].QueuedAt)
		}
		return sorted[i].ID.String() < sorted[j].ID.String()
	})

	selected := make([]SchedulerCandidate, 0)
	for _, c := range sorted {
		if activeGlobal >= globalMax {
			break
		}
		if state.BindingEnabledByWS != nil && !state.BindingEnabledByWS[c.WorkspaceID] {
			continue
		}
		wsMax := state.BindingMaxByWS[c.WorkspaceID]
		if wsMax <= 0 {
			wsMax = 1
		}
		if activeByWS[c.WorkspaceID] >= wsMax {
			continue
		}
		selected = append(selected, c)
		activeGlobal++
		activeByWS[c.WorkspaceID]++
	}
	return selected
}

func truncateLogTail(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	tail := s[len(s)-maxBytes:]
	// Advance past any UTF-8 continuation bytes so the returned suffix starts on a valid rune boundary.
	i := 0
	for i < len(tail) && (tail[i]&0xC0) == 0x80 {
		i++
	}
	return tail[i:]
}

func truncateUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func (h *Handler) nodeDispatchShard(nodeID uuid.UUID) int {
	hsh := fnv.New32a()
	_, _ = hsh.Write(nodeID[:])
	return int(hsh.Sum32() % uint32(len(h.dispatchLocks)))
}

// StartScheduler periodically sweeps expired transfer tickets, dispatches queued jobs
// for online compute nodes, and runs hourly S3 bundle/archive maintenance.
func (h *Handler) StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(schedulerSweepInterval)
	defer ticker.Stop()
	s3Ticker := time.NewTicker(s3SweepInterval)
	defer s3Ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s3Ticker.C:
			h.RunS3SweepOnce(ctx, time.Now().UTC())
		case <-ticker.C:
			h.transfers.CleanupExpired()
			if h.db == nil || h.db.ActivePool() == nil || h.hub == nil {
				continue
			}
			nodeIDs, err := h.listNodesWithQueuedJobs(ctx)
			if err != nil {
				slog.Warn("compute scheduler failed to list queued nodes", "err", err)
				continue
			}
			for _, nodeID := range nodeIDs {
				if !h.hub.IsOnline(nodeID) {
					continue
				}
				if dErr := h.TryDispatchNode(ctx, nodeID); dErr != nil {
					slog.Warn("compute scheduler dispatch failed", "node_id", nodeID, "err", dErr)
				}
			}
		}
	}
}

// RunS3SweepOnce performs one pass of S3 pending bundle expiration, stale archive timeout,
// and retention cleanup (when retention_days > 0).
func (h *Handler) RunS3SweepOnce(ctx context.Context, now time.Time) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	now = now.UTC()

	// 1. Fail stale pending/uploading artifact archives (> 2h without progress).
	archiveCutoff := now.Add(-archiveStaleTimeout)
	h.pruneStaleArchiveStates(archiveCutoff)
	if _, err := h.db.Exec(ctx, `
		UPDATE compute_jobs
		SET artifacts_archive_status = 'failed',
		    artifacts_archive_error = 'artifact archive timed out',
		    updated_at = NOW()
		WHERE artifacts_archive_status IN ('pending', 'uploading')
		  AND updated_at < $1
	`, archiveCutoff); err != nil {
		slog.Warn("s3 sweeper failed to timeout stale artifact archives", "err", err)
	}

	// 2. Abort/delete pending S3 bundles stuck past upload_url_ttl_sec + 30m.
	bundleCutoff := now.Add(-(h.effectiveUploadURLTTL() + pendingBundleGrace))
	h.sweepPendingS3Bundles(ctx, bundleCutoff)

	// 3. Retention cleanup when retention_days > 0 and S3 is readable.
	if h.storageReadyForRead() && h.storage.CurrentSettings().RetentionDays > 0 {
		h.sweepExpiredS3Bundles(ctx, now)
		h.sweepExpiredS3JobOutputs(ctx, now)
	}
}

func (h *Handler) sweepPendingS3Bundles(ctx context.Context, cutoff time.Time) {
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, storage_key, storage_bucket
		FROM compute_bundles
		WHERE storage_mode = 's3_stored'
		  AND upload_status = 'pending'
		  AND created_at < $1
		LIMIT 200
	`, cutoff)
	if err != nil {
		slog.Warn("s3 sweeper failed to query stale pending bundles", "err", err)
		return
	}
	type staleBundle struct {
		id     uuid.UUID
		wsID   uuid.UUID
		key    string
		bucket string
	}
	var list []staleBundle
	for rows.Next() {
		var b staleBundle
		if sErr := rows.Scan(&b.id, &b.wsID, &b.key, &b.bucket); sErr == nil {
			list = append(list, b)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("s3 sweeper stale bundle scan error", "err", rErr)
	}
	rows.Close()

	for _, b := range list {
		if tracked, ok := h.deleteMultipartUpload(b.id); ok && h.storageReadyForWrite() {
			_ = h.storage.AbortMultipart(ctx, tracked.storageKey, tracked.uploadID)
		}
		if b.key != "" && h.storageReadyForRead() {
			ref := storage.ObjectRef{Backend: storage.BackendS3, Bucket: b.bucket, Key: b.key}
			if dErr := h.storage.DeleteObject(ctx, ref); dErr != nil && !errors.Is(dErr, storage.ErrObjectNotFound) {
				slog.Warn("s3 sweeper failed to delete stale pending bundle object", "bundle_id", b.id, "err", dErr)
				continue
			}
		}
		if _, dErr := h.db.Exec(ctx, `
			DELETE FROM compute_bundles
			WHERE id = $1 AND workspace_id = $2 AND upload_status = 'pending'
		`, b.id, b.wsID); dErr != nil {
			slog.Warn("s3 sweeper failed to delete stale pending bundle row", "bundle_id", b.id, "err", dErr)
		}
	}
}

func (h *Handler) sweepExpiredS3Bundles(ctx context.Context, now time.Time) {
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, storage_key, storage_bucket
		FROM compute_bundles
		WHERE storage_mode = 's3_stored'
		  AND expires_at IS NOT NULL
		  AND expires_at < $1
		LIMIT 200
	`, now)
	if err != nil {
		slog.Warn("s3 sweeper failed to query expired bundles", "err", err)
		return
	}
	type expiredBundle struct {
		id     uuid.UUID
		wsID   uuid.UUID
		key    string
		bucket string
	}
	var list []expiredBundle
	for rows.Next() {
		var b expiredBundle
		if sErr := rows.Scan(&b.id, &b.wsID, &b.key, &b.bucket); sErr == nil {
			list = append(list, b)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("s3 sweeper expired bundle scan error", "err", rErr)
	}
	rows.Close()

	for _, b := range list {
		// Delete S3 object BEFORE marking purged so failures stay retryable.
		if b.key != "" {
			ref := storage.ObjectRef{Backend: storage.BackendS3, Bucket: b.bucket, Key: b.key}
			if dErr := h.storage.DeleteObject(ctx, ref); dErr != nil && !errors.Is(dErr, storage.ErrObjectNotFound) {
				slog.Warn("s3 sweeper failed to delete expired bundle object", "bundle_id", b.id, "err", dErr)
				continue
			}
		}
		if _, uErr := h.db.Exec(ctx, `
			UPDATE compute_bundles
			SET storage_mode = 'purged'
			WHERE id = $1 AND workspace_id = $2
		`, b.id, b.wsID); uErr != nil {
			slog.Warn("s3 sweeper failed to mark expired bundle purged", "bundle_id", b.id, "err", uErr)
		}
	}
}

func (h *Handler) sweepExpiredS3JobOutputs(ctx context.Context, now time.Time) {
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, artifacts_storage_bucket, artifacts_storage_prefix
		FROM compute_jobs
		WHERE artifacts_storage_backend = 's3'
		  AND artifacts_purged = FALSE
		  AND artifacts_expires_at IS NOT NULL
		  AND artifacts_expires_at < $1
		LIMIT 200
	`, now)
	if err != nil {
		slog.Warn("s3 sweeper failed to query expired job outputs", "err", err)
		return
	}
	type expiredJob struct {
		id     uuid.UUID
		wsID   uuid.UUID
		bucket string
		prefix string
	}
	var list []expiredJob
	for rows.Next() {
		var j expiredJob
		if sErr := rows.Scan(&j.id, &j.wsID, &j.bucket, &j.prefix); sErr == nil {
			list = append(list, j)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("s3 sweeper expired job output scan error", "err", rErr)
	}
	rows.Close()

	for _, j := range list {
		// Delete S3 prefix BEFORE marking artifacts_purged = TRUE.
		if j.prefix != "" {
			ref := storage.ObjectRef{Backend: storage.BackendS3, Bucket: j.bucket, Key: j.prefix}
			if _, dErr := h.storage.DeletePrefix(ctx, ref); dErr != nil && !errors.Is(dErr, storage.ErrObjectNotFound) {
				slog.Warn("s3 sweeper failed to delete expired job outputs prefix", "job_id", j.id, "err", dErr)
				continue
			}
		}
		if _, uErr := h.db.Exec(ctx, `
			UPDATE compute_jobs
			SET artifacts_purged = TRUE, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, j.id, j.wsID); uErr != nil {
			slog.Warn("s3 sweeper failed to mark expired job outputs purged", "job_id", j.id, "err", uErr)
		}
	}
}

func (h *Handler) listNodesWithQueuedJobs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT node_id
		FROM compute_jobs
		WHERE status = 'queued'
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var nid uuid.UUID
		if scanErr := rows.Scan(&nid); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, nid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

type dispatchedJob struct {
	id                      uuid.UUID
	workspaceID             uuid.UUID
	submittedBy             *uuid.UUID
	name                    string
	command                 string
	envPreset               string
	autoInstallRequirements bool
	extraEnv                map[string]string
	bundleID                *uuid.UUID
	bundleSHA256            string
	bundleFilename          string
	bundleStorageMode       string
	bundleStorageBucket     string
	bundleStorageKey        string
	bundleUploadStatus      string
	workingSubdir           string
	outputSubdir            string
	taskDir                 string
	condaEnvMode            string
	condaPythonVersion      string
	condaPackages           []string
	condaPipPackages        []string
	condaTorchGPU           string
	timeoutSec              int
	isolateStorage          bool
	isolatePython           bool
	allowTaskCondaEnv       bool
	sharedDataDirs          []SharedDataDirDTO
}

type bindingPolicyRow struct {
	enabled           bool
	maxConcurrency    int
	isolateStorage    bool
	isolatePython     bool
	allowTaskCondaEnv bool
	sharedDataDirs    []SharedDataDirDTO
}

// TryDispatchNode atomically claims eligible queued jobs for a node and sends compute.job_dispatch envelopes.
func (h *Handler) TryDispatchNode(ctx context.Context, nodeID uuid.UUID) error {
	if h.db == nil || h.db.ActivePool() == nil || h.hub == nil || !h.hub.IsOnline(nodeID) {
		return nil
	}

	mu := &h.dispatchLocks[h.nodeDispatchShard(nodeID)]
	mu.Lock()
	defer mu.Unlock()

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var nodeKind, nodeStatus string
	var cfgRaw, capsRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT node_kind, status, compute_config, compute_capabilities
		FROM nodes
		WHERE id = $1
		FOR UPDATE
	`, nodeID).Scan(&nodeKind, &nodeStatus, &cfgRaw, &capsRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if nodeKind != node.NodeKindCompute || nodeStatus == node.StatusRevoked {
		return nil
	}

	var cfg node.ComputeConfig
	if len(cfgRaw) > 2 {
		_ = json.Unmarshal(cfgRaw, &cfg)
	}
	var nodeCaps node.ComputeCapabilities
	if len(capsRaw) > 2 {
		_ = json.Unmarshal(capsRaw, &nodeCaps)
	}
	if cfg.Paused {
		return nil
	}

	state := SchedulerNodeState{
		NodeID:               nodeID,
		Online:               h.hub.IsOnline(nodeID),
		Paused:               cfg.Paused,
		GlobalMaxConcurrency: cfg.GlobalMaxConcurrency,
		ActiveByWorkspace:    make(map[uuid.UUID]int),
		BindingMaxByWS:       make(map[uuid.UUID]int),
		BindingEnabledByWS:   make(map[uuid.UUID]bool),
	}

	// Count active jobs globally and per workspace.
	activeRows, err := tx.Query(ctx, `
		SELECT workspace_id, COUNT(*)::int
		FROM compute_jobs
		WHERE node_id = $1 AND status IN ('preparing', 'running', 'cancelling')
		GROUP BY workspace_id
	`, nodeID)
	if err != nil {
		return err
	}
	for activeRows.Next() {
		var wsID uuid.UUID
		var cnt int
		if scanErr := activeRows.Scan(&wsID, &cnt); scanErr != nil {
			activeRows.Close()
			return scanErr
		}
		state.ActiveByWorkspace[wsID] = cnt
		state.ActiveGlobal += cnt
	}
	if err := activeRows.Err(); err != nil {
		activeRows.Close()
		return err
	}
	activeRows.Close()

	// Load binding policies for this node.
	policies := make(map[uuid.UUID]bindingPolicyRow)
	bindRows, err := tx.Query(ctx, `
		SELECT workspace_id, enabled, max_concurrency, isolate_storage, isolate_python, allow_task_conda_env, shared_data_dirs
		FROM node_workspace_bindings
		WHERE node_id = $1
	`, nodeID)
	if err != nil {
		return err
	}
	for bindRows.Next() {
		var wsID uuid.UUID
		var pol bindingPolicyRow
		var dirsRaw []byte
		if scanErr := bindRows.Scan(&wsID, &pol.enabled, &pol.maxConcurrency, &pol.isolateStorage, &pol.isolatePython, &pol.allowTaskCondaEnv, &dirsRaw); scanErr != nil {
			bindRows.Close()
			return scanErr
		}
		pol.sharedDataDirs = unmarshalSharedDataDirs(dirsRaw)
		policies[wsID] = pol
		state.BindingEnabledByWS[wsID] = pol.enabled
		state.BindingMaxByWS[wsID] = pol.maxConcurrency
	}
	if err := bindRows.Err(); err != nil {
		bindRows.Close()
		return err
	}
	bindRows.Close()

	// Load queued candidates ordered by priority DESC, queued_at ASC.
	candRows, err := tx.Query(ctx, `
		SELECT id, workspace_id, priority, queued_at
		FROM compute_jobs
		WHERE node_id = $1 AND status = 'queued'
		ORDER BY priority DESC, queued_at ASC, id ASC
		LIMIT 200
		FOR UPDATE SKIP LOCKED
	`, nodeID)
	if err != nil {
		return err
	}
	candidates := make([]SchedulerCandidate, 0)
	for candRows.Next() {
		var c SchedulerCandidate
		if scanErr := candRows.Scan(&c.ID, &c.WorkspaceID, &c.Priority, &c.QueuedAt); scanErr != nil {
			candRows.Close()
			return scanErr
		}
		candidates = append(candidates, c)
	}
	if err := candRows.Err(); err != nil {
		candRows.Close()
		return err
	}
	candRows.Close()

	selected := SelectDispatchCandidates(state, candidates)
	if len(selected) == 0 {
		return nil
	}

	dispatched := make([]dispatchedJob, 0, len(selected))
	for _, c := range selected {
		var dj dispatchedJob
		var envRaw, condaPkgsRaw, condaPipPkgsRaw []byte
		uErr := tx.QueryRow(ctx, `
			UPDATE compute_jobs
			SET status = 'preparing', started_at = COALESCE(started_at, NOW()), updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status = 'queued'
			RETURNING id, workspace_id, submitted_by, name, command, env_preset,
			          auto_install_requirements, extra_env, bundle_id,
			          working_subdir, output_subdir, task_dir, conda_env_mode, conda_python_version, conda_packages, conda_pip_packages, conda_torch_gpu,
			          timeout_sec
		`, c.ID, nodeID).Scan(
			&dj.id, &dj.workspaceID, &dj.submittedBy, &dj.name, &dj.command, &dj.envPreset,
			&dj.autoInstallRequirements, &envRaw, &dj.bundleID,
			&dj.workingSubdir, &dj.outputSubdir, &dj.taskDir, &dj.condaEnvMode, &dj.condaPythonVersion, &condaPkgsRaw, &condaPipPkgsRaw, &dj.condaTorchGPU,
			&dj.timeoutSec,
		)
		if errors.Is(uErr, pgx.ErrNoRows) {
			continue
		}
		if uErr != nil {
			return uErr
		}
		if len(envRaw) > 0 {
			_ = json.Unmarshal(envRaw, &dj.extraEnv)
		}
		if dj.extraEnv == nil {
			dj.extraEnv = map[string]string{}
		}
		if len(condaPkgsRaw) > 0 {
			_ = json.Unmarshal(condaPkgsRaw, &dj.condaPackages)
		}
		if len(condaPipPkgsRaw) > 0 {
			_ = json.Unmarshal(condaPipPkgsRaw, &dj.condaPipPackages)
		}
		if dj.bundleID != nil {
			_ = tx.QueryRow(ctx, `
				SELECT sha256, filename, storage_mode, storage_bucket, storage_key, upload_status
				FROM compute_bundles
				WHERE id = $1 AND workspace_id = $2
			`, *dj.bundleID, dj.workspaceID).Scan(
				&dj.bundleSHA256, &dj.bundleFilename,
				&dj.bundleStorageMode, &dj.bundleStorageBucket, &dj.bundleStorageKey, &dj.bundleUploadStatus,
			)
		}
		pol := policies[dj.workspaceID]
		dj.isolateStorage = pol.isolateStorage
		dj.isolatePython = pol.isolatePython
		dj.allowTaskCondaEnv = pol.allowTaskCondaEnv
		dj.sharedDataDirs = pol.sharedDataDirs
		dispatched = append(dispatched, dj)
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	revertToQueued := func(jobID uuid.UUID) {
		h.untrackActiveJob(jobID)
		revertCtx, cancel := context.WithTimeout(context.Background(), revertDispatchTimeout)
		defer cancel()
		_, _ = h.db.Exec(revertCtx, `
			UPDATE compute_jobs
			SET status = 'queued', started_at = NULL, updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status = 'preparing'
		`, jobID, nodeID)
	}

	failJobBeforeDispatch := func(dj dispatchedJob, msg string) {
		h.untrackActiveJob(dj.id)
		failCtx, cancel := context.WithTimeout(context.Background(), revertDispatchTimeout)
		defer cancel()
		_, _ = h.db.Exec(failCtx, `
			UPDATE compute_jobs
			SET status = 'failed', error_message = $3, finished_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status = 'preparing'
		`, dj.id, nodeID, truncateUTF8Prefix(msg, maxErrorMessageBytes))
		h.emitLog(dj.id, LogChunk{JobID: dj.id, Stream: "system", Data: msg, Timestamp: time.Now().UTC(), EOF: true})
		h.publishEvent(failCtx, dj.workspaceID, "compute.job.finished", dj.id, dj.submittedBy)
	}

	maxArchiveFiles := h.maxArchiveFilesSetting()
	var firstErr error
	for _, dj := range dispatched {
		h.trackActiveJob(dj.id, nodeID, dj.workspaceID, dj.submittedBy)
		payloadMap := map[string]any{
			"job_id":                    dj.id.String(),
			"workspace_id":              dj.workspaceID.String(),
			"name":                      dj.name,
			"command":                   dj.command,
			"env_preset":                dj.envPreset,
			"auto_install_requirements": dj.autoInstallRequirements,
			"extra_env":                 dj.extraEnv,
			"working_subdir":            dj.workingSubdir,
			"output_subdir":             dj.outputSubdir,
			"task_dir":                  dj.taskDir,
			"conda_env_mode":            dj.condaEnvMode,
			"conda_python_version":      dj.condaPythonVersion,
			"conda_packages":            dj.condaPackages,
			"conda_pip_packages":        dj.condaPipPackages,
			"conda_torch_gpu":           dj.condaTorchGPU,
			"allow_task_conda_env":      dj.allowTaskCondaEnv,
			"timeout_sec":               dj.timeoutSec,
			"isolate_storage":           dj.isolateStorage,
			"isolate_python":            dj.isolatePython,
			"shared_data_dirs":          dj.sharedDataDirs,
			"max_archive_files":         maxArchiveFiles,
		}
		if dj.bundleID != nil {
			payloadMap["bundle_id"] = dj.bundleID.String()
			payloadMap["bundle_sha256"] = dj.bundleSHA256
			payloadMap["bundle_filename"] = dj.bundleFilename
			if dj.bundleStorageMode == "s3_stored" {
				if !nodeCaps.S3Transfer {
					failJobBeforeDispatch(dj, "compute-agent version does not support S3 bundles; please upgrade")
					continue
				}
				if dj.bundleUploadStatus != "ready" {
					failJobBeforeDispatch(dj, "S3 bundle upload is not ready")
					continue
				}
				if !h.storageReadyForRead() {
					failJobBeforeDispatch(dj, "S3 object storage is not configured")
					continue
				}
				ref := storage.ObjectRef{
					Backend: storage.BackendS3,
					Bucket:  dj.bundleStorageBucket,
					Key:     dj.bundleStorageKey,
				}
				// IMPORTANT: Compute bundle downloads MUST use PresignOriginGet (direct COS presigned GET), NOT EdgeOne.
				downloadURL, _, sErr := h.storage.PresignOriginGet(ctx, ref, storage.PresignOptions{
					TTL: h.effectiveUploadURLTTL(),
				})
				if sErr != nil {
					failJobBeforeDispatch(dj, "failed to presign S3 bundle download URL")
					continue
				}
				payloadMap["bundle_download_url"] = downloadURL
			}
		}
		raw, mErr := json.Marshal(payloadMap)
		if mErr != nil {
			revertToQueued(dj.id)
			if firstErr == nil {
				firstErr = mErr
			}
			continue
		}
		if sErr := h.hub.SendEnvelope(nodeID, node.Envelope{
			Type:    "compute.job_dispatch",
			ID:      dj.id.String(),
			Payload: raw,
		}); sErr != nil {
			// Node disconnected right after commit; revert to queued so scheduler retries on reconnect.
			revertToQueued(dj.id)
			if firstErr == nil {
				firstErr = sErr
			}
		}
	}
	return firstErr
}

// HandleAgentMessage processes compute.* WebSocket frames forwarded by node.Handler.
func (h *Handler) HandleAgentMessage(ctx context.Context, nodeID, _ uuid.UUID, msgType string, payload json.RawMessage) {
	switch msgType {
	case "compute.bundle_ack":
		var ack BundleAckPayload
		if err := json.Unmarshal(payload, &ack); err == nil {
			h.resolveBundleAck(nodeID, ack)
		}
	case "compute.artifact_error":
		h.handleArtifactError(nodeID, payload)
	case "compute.job_ack":
		h.handleJobAck(ctx, nodeID, payload)
	case "compute.job_log":
		h.handleJobLog(ctx, nodeID, payload)
	case "compute.job_finished":
		h.handleJobFinished(ctx, nodeID, payload)
	case "compute.sync_state":
		h.handleSyncState(ctx, nodeID, payload)
	case "compute.gc_report":
		h.handleGCReport(ctx, nodeID, payload)
	case "compute.capabilities":
		h.handleCapabilities(ctx, nodeID, payload)
	case "compute.config":
		h.handleComputeConfig(ctx, nodeID, payload)
	case "compute.env_op_progress":
		h.handleEnvOpProgress(ctx, nodeID, payload)
	case "compute.artifacts_archive_progress":
		h.handleArchiveProgress(ctx, nodeID, payload)
	case "compute.archive_artifacts_ack":
		h.handleArchiveAck(ctx, nodeID, payload)
	default:
		slog.Debug("unhandled compute agent message", "node_id", nodeID, "type", msgType)
	}
}

type artifactErrorPayload struct {
	Ticket string `json:"ticket"`
	JobID  string `json:"job_id"`
	Error  string `json:"error"`
}

func (h *Handler) handleArtifactError(nodeID uuid.UUID, payload json.RawMessage) {
	var msg artifactErrorPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	ticket := strings.TrimSpace(msg.Ticket)
	if ticket == "" {
		return
	}
	var jobID uuid.UUID
	if rawJobID := strings.TrimSpace(msg.JobID); rawJobID != "" {
		parsed, err := id.Parse(rawJobID)
		if err != nil {
			return
		}
		jobID = parsed
	}
	errMsg := truncateUTF8Prefix(strings.TrimSpace(msg.Error), maxErrorMessageBytes)
	abortErr := ErrTransferAborted
	if errMsg != "" {
		abortErr = fmt.Errorf("%w: %s", ErrTransferAborted, errMsg)
	}
	if h.transfers.AbortPushForNode(nodeID, ticket, jobID, abortErr) {
		slog.Warn("compute.artifact_error aborted transfer", "node_id", nodeID, "job_id", jobID, "err", errMsg)
	}
}

type jobAckPayload struct {
	JobID     string     `json:"job_id"`
	Status    string     `json:"status"` // running | failed | rejected
	Error     string     `json:"error,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

func (h *Handler) handleJobAck(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var ack jobAckPayload
	if err := json.Unmarshal(payload, &ack); err != nil {
		return
	}
	jobID, err := id.Parse(strings.TrimSpace(ack.JobID))
	if err != nil {
		return
	}
	status := strings.ToLower(strings.TrimSpace(ack.Status))
	if status == "" || status == "running" {
		var jobWSID uuid.UUID
		var submittedBy *uuid.UUID
		var currentStatus string
		err := h.db.QueryRow(ctx, `
			UPDATE compute_jobs
			SET status = CASE WHEN status = 'preparing' THEN 'running' ELSE status END,
			    started_at = COALESCE(started_at, $3, NOW()),
			    updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status IN ('preparing', 'running', 'cancelling')
			RETURNING workspace_id, submitted_by, status
		`, jobID, nodeID, ack.StartedAt).Scan(&jobWSID, &submittedBy, &currentStatus)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Warn("compute.job_ack update failed", "job_id", jobID, "node_id", nodeID, "err", err)
			}
			return
		}
		h.trackActiveJob(jobID, nodeID, jobWSID, submittedBy)
		if currentStatus == "cancelling" {
			h.sendJobCancel(nodeID, jobWSID, jobID)
		}
		return
	}

	if status == "failed" || status == "rejected" {
		errMsg := truncateUTF8Prefix(strings.TrimSpace(ack.Error), maxErrorMessageBytes)
		var jobWSID uuid.UUID
		var submittedBy *uuid.UUID
		err := h.db.QueryRow(ctx, `
			UPDATE compute_jobs
			SET status = 'failed',
			    error_message = $3,
			    finished_at = NOW(),
			    updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status IN ('preparing', 'running', 'cancelling')
			RETURNING workspace_id, submitted_by
		`, jobID, nodeID, errMsg).Scan(&jobWSID, &submittedBy)
		if err != nil {
			return
		}
		h.untrackActiveJob(jobID)
		h.emitLog(jobID, LogChunk{JobID: jobID, Stream: "system", Data: errMsg, Timestamp: time.Now().UTC(), EOF: true})
		h.publishEvent(ctx, jobWSID, "compute.job.finished", jobID, submittedBy)
		_ = h.TryDispatchNode(ctx, nodeID)
	}
}

type jobLogPayload struct {
	JobID       string     `json:"job_id"`
	Stream      string     `json:"stream"`
	Data        string     `json:"data"`
	Offset      int64      `json:"offset,omitempty"`
	Stage       string     `json:"stage,omitempty"`
	ProgressPct *int       `json:"progress_pct,omitempty"`
	Timestamp   *time.Time `json:"ts,omitempty"`
}

func (h *Handler) handleJobLog(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.logSink == nil {
		return
	}
	var msg jobLogPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	jobID, err := id.Parse(strings.TrimSpace(msg.JobID))
	if err != nil {
		return
	}

	ref, ok := h.getTrackedJobOwner(jobID)
	if !ok {
		if h.db == nil || h.db.ActivePool() == nil {
			return
		}
		var jobNodeID, jobWSID uuid.UUID
		var submittedBy *uuid.UUID
		if qErr := h.db.QueryRow(ctx, `
			SELECT node_id, workspace_id, submitted_by
			FROM compute_jobs
			WHERE id = $1
		`, jobID).Scan(&jobNodeID, &jobWSID, &submittedBy); qErr != nil {
			return
		}
		h.trackActiveJob(jobID, jobNodeID, jobWSID, submittedBy)
		ref = activeJobRef{nodeID: jobNodeID, workspaceID: jobWSID, submittedBy: submittedBy}
	}
	// Drop spoofed log chunks originating from a different node.
	if ref.nodeID != nodeID {
		return
	}

	stream := strings.ToLower(strings.TrimSpace(msg.Stream))
	if stream != "stdout" && stream != "stderr" && stream != "system" {
		stream = "stdout"
	}
	ts := time.Now().UTC()
	if msg.Timestamp != nil && !msg.Timestamp.IsZero() {
		ts = msg.Timestamp.UTC()
	}
	h.emitLog(jobID, LogChunk{
		JobID:       jobID,
		Stream:      stream,
		Data:        msg.Data,
		Offset:      msg.Offset,
		Stage:       msg.Stage,
		ProgressPct: msg.ProgressPct,
		Timestamp:   ts,
	})
}

type jobFinishedPayload struct {
	JobID                      string                  `json:"job_id"`
	Status                     string                  `json:"status"` // succeeded | failed | cancelled | timeout
	ExitCode                   *int                    `json:"exit_code,omitempty"`
	ErrorMessage               string                  `json:"error_message,omitempty"`
	LogTail                    string                  `json:"log_tail,omitempty"`
	ArtifactsSummary           json.RawMessage         `json:"artifacts_summary,omitempty"`
	ArtifactsManifest          []ArtifactManifestEntry `json:"artifacts_manifest,omitempty"`
	ArtifactsManifestTruncated bool                    `json:"artifacts_manifest_truncated,omitempty"`
	GPUPeakUtil                *float64                `json:"gpu_peak_util,omitempty"`
	GPUPeakMemMB               *int64                  `json:"gpu_peak_mem_mb,omitempty"`
	FinishedAt                 *time.Time              `json:"finished_at,omitempty"`
}

func sanitizeArtifactsSummary(raw json.RawMessage) []byte {
	if len(raw) == 0 || !json.Valid(raw) {
		return []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return []byte("{}")
	}
	if val, exists := obj["total_bytes"]; exists {
		var clamped int64
		switch v := val.(type) {
		case json.Number:
			s := strings.TrimSpace(v.String())
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				if n > maxArtifactTotalBytes {
					clamped = maxArtifactTotalBytes
				} else if n > 0 {
					clamped = n
				}
			} else if strings.HasPrefix(s, "-") {
				clamped = 0
			} else if f, fErr := strconv.ParseFloat(s, 64); fErr == nil && f > float64(maxArtifactTotalBytes) {
				clamped = maxArtifactTotalBytes
			} else {
				clamped = 0
			}
		default:
			clamped = 0
		}
		obj["total_bytes"] = clamped
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return []byte("{}")
	}
	return out
}

func (h *Handler) handleJobFinished(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var msg jobFinishedPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	jobID, err := id.Parse(strings.TrimSpace(msg.JobID))
	if err != nil {
		return
	}
	status := strings.ToLower(strings.TrimSpace(msg.Status))
	if !isTerminalJobStatus(status) {
		status = "failed"
	}
	logTail := truncateLogTail(msg.LogTail, maxLogTailBytes)
	errMsg := truncateUTF8Prefix(strings.TrimSpace(msg.ErrorMessage), maxErrorMessageBytes)
	summaryJSON := sanitizeArtifactsSummary(msg.ArtifactsSummary)

	var jobWSID uuid.UUID
	var submittedBy *uuid.UUID
	var jobName, outputSubdir, taskDir string
	err = h.db.QueryRow(ctx, `
		UPDATE compute_jobs
		SET status = $3,
		    exit_code = $4,
		    error_message = $5,
		    log_tail = $6,
		    artifacts_summary = $7::jsonb,
		    gpu_peak_util = $8,
		    gpu_peak_mem_mb = $9,
		    finished_at = COALESCE($10, NOW()),
		    updated_at = NOW()
		WHERE id = $1 AND node_id = $2
		  AND status IN ('preparing', 'running', 'cancelling')
		RETURNING workspace_id, submitted_by, name, output_subdir, task_dir
	`, jobID, nodeID, status, msg.ExitCode, errMsg, logTail, summaryJSON,
		msg.GPUPeakUtil, msg.GPUPeakMemMB, msg.FinishedAt,
	).Scan(&jobWSID, &submittedBy, &jobName, &outputSubdir, &taskDir)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("compute.job_finished update failed", "job_id", jobID, "node_id", nodeID, "err", err)
		}
		return
	}

	h.untrackActiveJob(jobID)
	h.emitLog(jobID, LogChunk{JobID: jobID, Stream: "system", Timestamp: time.Now().UTC(), EOF: true})
	h.publishEvent(ctx, jobWSID, "compute.job.finished", jobID, submittedBy)
	h.recordAudit(ctx, jobWSID, &nodeID, submittedBy, "compute.job.finished", jobName, map[string]any{
		"job_id":    jobID.String(),
		"status":    status,
		"exit_code": msg.ExitCode,
	}, "")

	if h.storageReadyForWrite() && (len(msg.ArtifactsManifest) > 0 || msg.ArtifactsManifestTruncated) {
		nodeS3 := h.nodeSupportsS3Transfer(ctx, nodeID)
		h.maybeStartArtifactArchive(
			ctx, nodeID, jobWSID, jobID, submittedBy,
			outputSubdir, taskDir, summaryJSON,
			msg.ArtifactsManifest, msg.ArtifactsManifestTruncated, nodeS3,
		)
	}

	_ = h.TryDispatchNode(ctx, nodeID)
}

type syncActiveJob struct {
	JobID     string `json:"job_id"`
	Status    string `json:"status"` // preparing | running | cancelling
	LogOffset int64  `json:"log_offset"`
}

type syncStatePayload struct {
	ActiveJobs []syncActiveJob `json:"active_jobs"`
}

func (h *Handler) handleSyncState(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var msg syncStatePayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}

	reported := make(map[uuid.UUID]string, len(msg.ActiveJobs))
	for _, aj := range msg.ActiveJobs {
		jobID, err := id.Parse(strings.TrimSpace(aj.JobID))
		if err != nil {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(aj.Status))
		if st != "preparing" && st != "running" && st != "cancelling" {
			st = "running"
		}
		reported[jobID] = st
	}

	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, submitted_by, status, updated_at
		FROM compute_jobs
		WHERE node_id = $1 AND status IN ('preparing', 'running', 'cancelling')
	`, nodeID)
	if err != nil {
		slog.Warn("compute.sync_state query failed", "node_id", nodeID, "err", err)
		return
	}
	type dbActiveRow struct {
		id          uuid.UUID
		workspaceID uuid.UUID
		submittedBy *uuid.UUID
		status      string
		updatedAt   time.Time
	}
	var dbActive []dbActiveRow
	for rows.Next() {
		var r dbActiveRow
		if scanErr := rows.Scan(&r.id, &r.workspaceID, &r.submittedBy, &r.status, &r.updatedAt); scanErr == nil {
			dbActive = append(dbActive, r)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("compute.sync_state row iteration failed", "node_id", nodeID, "err", rErr)
	}
	rows.Close()

	now := time.Now().UTC()
	for _, row := range dbActive {
		if agentStatus, alive := reported[row.id]; alive {
			h.trackActiveJob(row.id, nodeID, row.workspaceID, row.submittedBy)
			if row.status == "cancelling" {
				// Re-send cancel in case the original frame was dropped during disconnect.
				h.sendJobCancel(nodeID, row.workspaceID, row.id)
			} else if row.status == "preparing" && agentStatus == "running" {
				_, _ = h.db.Exec(ctx, `
					UPDATE compute_jobs SET status = 'running', updated_at = NOW()
					WHERE id = $1 AND node_id = $2 AND status = 'preparing'
				`, row.id, nodeID)
			}
			continue
		}

		// Grace window avoids failing a brand-new in-flight compute.job_dispatch racing sync_state.
		if now.Sub(row.updatedAt) < 10*time.Second && row.status == "preparing" {
			continue
		}

		newStatus := "failed"
		errMsg := "job not reported by compute agent after reconnect"
		if row.status == "cancelling" {
			newStatus = "cancelled"
			errMsg = ""
		}
		var jobWSID uuid.UUID
		var submittedBy *uuid.UUID
		uErr := h.db.QueryRow(ctx, `
			UPDATE compute_jobs
			SET status = $3,
			    error_message = $4,
			    finished_at = NOW(),
			    updated_at = NOW()
			WHERE id = $1 AND node_id = $2 AND status IN ('preparing', 'running', 'cancelling')
			RETURNING workspace_id, submitted_by
		`, row.id, nodeID, newStatus, errMsg).Scan(&jobWSID, &submittedBy)
		if uErr == nil {
			h.untrackActiveJob(row.id)
			h.emitLog(row.id, LogChunk{JobID: row.id, Stream: "system", Data: errMsg, Timestamp: now, EOF: true})
			h.publishEvent(ctx, jobWSID, "compute.job.finished", row.id, submittedBy)
		}
	}

	_ = h.TryDispatchNode(ctx, nodeID)
}

type gcReportPayload struct {
	PurgedJobIDs    []string `json:"purged_job_ids"`
	PurgedBundleIDs []string `json:"purged_bundle_ids"`
	DiskFreeBytes   *int64   `json:"disk_free_bytes,omitempty"`
}

func parseUUIDBatch(raw []string, maxCount int) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		if len(out) >= maxCount {
			break
		}
		u, err := id.Parse(strings.TrimSpace(s))
		if err == nil {
			out = append(out, u)
		}
	}
	return out
}

func (h *Handler) handleGCReport(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var msg gcReportPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	if jobIDs := parseUUIDBatch(msg.PurgedJobIDs, maxGCReportIDs); len(jobIDs) > 0 {
		if _, err := h.db.Exec(ctx, `
			UPDATE compute_jobs
			SET artifacts_purged = TRUE, updated_at = NOW()
			WHERE node_id = $1 AND id = ANY($2::uuid[])
		`, nodeID, jobIDs); err != nil {
			slog.Warn("compute.gc_report jobs update failed", "node_id", nodeID, "err", err)
		}
	}
	if bundleIDs := parseUUIDBatch(msg.PurgedBundleIDs, maxGCReportIDs); len(bundleIDs) > 0 {
		if _, err := h.db.Exec(ctx, `
			UPDATE compute_bundles
			SET storage_mode = 'purged'
			WHERE node_id = $1 AND id = ANY($2::uuid[])
		`, nodeID, bundleIDs); err != nil {
			slog.Warn("compute.gc_report bundles update failed", "node_id", nodeID, "err", err)
		}
	}
	if msg.DiskFreeBytes != nil && *msg.DiskFreeBytes >= 0 {
		_, _ = h.db.Exec(ctx, `
			UPDATE nodes
			SET compute_capabilities = jsonb_set(COALESCE(compute_capabilities, '{}'::jsonb), '{disk_free_bytes}', to_jsonb($2::bigint), true),
			    updated_at = NOW()
			WHERE id = $1
		`, nodeID, *msg.DiskFreeBytes)
	}
}

type gpuIdentity struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
}

func capabilitiesNonVolatileFingerprint(caps node.ComputeCapabilities) string {
	gpuIDs := make([]gpuIdentity, len(caps.GPUs))
	for i, g := range caps.GPUs {
		gpuIDs[i] = gpuIdentity{Index: g.Index, Name: g.Name}
	}
	snap := struct {
		Envs           []node.ComputeEnvPreset `json:"envs"`
		CondaAvailable bool                    `json:"conda_available"`
		CondaBin       string                  `json:"conda_bin"`
		CUDAVersion    string                  `json:"cuda_version"`
		OSFamily       string                  `json:"os_family"`
		HasDesktop     bool                    `json:"has_desktop"`
		AgentPlatform  string                  `json:"agent_platform"`
		Slicer         *node.ComputeSlicerInfo `json:"slicer"`
		S3Transfer     bool                    `json:"s3_transfer"`
		GPUs           []gpuIdentity           `json:"gpus"`
	}{
		Envs:           caps.Envs,
		CondaAvailable: caps.CondaAvailable,
		CondaBin:       caps.CondaBin,
		CUDAVersion:    caps.CUDAVersion,
		OSFamily:       caps.OSFamily,
		HasDesktop:     caps.HasDesktop,
		AgentPlatform:  caps.AgentPlatform,
		Slicer:         caps.Slicer,
		S3Transfer:     caps.S3Transfer,
		GPUs:           gpuIDs,
	}
	b, _ := json.Marshal(snap)
	return string(b)
}

func (h *Handler) handleCapabilities(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var caps node.ComputeCapabilities
	if err := json.Unmarshal(payload, &caps); err != nil {
		return
	}
	capsBytes, err := json.Marshal(caps)
	if err != nil {
		return
	}

	var prevRaw []byte
	var prevFP string
	if err := h.db.QueryRow(ctx, `SELECT compute_capabilities FROM nodes WHERE id = $1 AND node_kind = 'compute'`, nodeID).Scan(&prevRaw); err == nil && len(prevRaw) > 2 {
		var prevCaps node.ComputeCapabilities
		if json.Unmarshal(prevRaw, &prevCaps) == nil {
			prevFP = capabilitiesNonVolatileFingerprint(prevCaps)
		}
	}
	nextFP := capabilitiesNonVolatileFingerprint(caps)

	if _, err := h.db.Exec(ctx, `
		UPDATE nodes SET compute_capabilities = $2::jsonb, last_seen_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND node_kind = 'compute'
	`, nodeID, capsBytes); err != nil {
		slog.Warn("compute.capabilities update failed", "node_id", nodeID, "err", err)
		return
	}

	if prevFP != nextFP && h.broker != nil {
		rows, qErr := h.db.Query(ctx, `SELECT workspace_id FROM node_workspace_bindings WHERE node_id = $1`, nodeID)
		if qErr == nil {
			wsIDs := make([]uuid.UUID, 0)
			for rows.Next() {
				var wsID uuid.UUID
				if sErr := rows.Scan(&wsID); sErr == nil {
					wsIDs = append(wsIDs, wsID)
				}
			}
			if rErr := rows.Err(); rErr != nil {
				slog.Warn("compute.capabilities binding scan failed", "node_id", nodeID, "err", rErr)
			}
			rows.Close()
			for _, wsID := range wsIDs {
				h.publishEvent(ctx, wsID, "compute.node.updated", nodeID, nil)
			}
		}
	}

	// If the frame also mirrors compute_config, persist it and trigger dispatch.
	var wrap struct {
		ComputeConfig *node.ComputeConfig `json:"compute_config"`
	}
	if json.Unmarshal(payload, &wrap) == nil && wrap.ComputeConfig != nil {
		h.persistComputeConfig(ctx, nodeID, *wrap.ComputeConfig)
	}
}

func (h *Handler) handleComputeConfig(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	var cfg node.ComputeConfig
	if err := json.Unmarshal(payload, &cfg); err != nil {
		return
	}
	h.persistComputeConfig(ctx, nodeID, cfg)
}

func (h *Handler) persistComputeConfig(ctx context.Context, nodeID uuid.UUID, cfg node.ComputeConfig) {
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	if _, err := h.db.Exec(ctx, `
		UPDATE nodes SET compute_config = $2::jsonb, updated_at = NOW()
		WHERE id = $1 AND node_kind = 'compute'
	`, nodeID, cfgBytes); err != nil {
		slog.Warn("compute_config update failed", "node_id", nodeID, "err", err)
		return
	}
	if !cfg.Paused {
		_ = h.TryDispatchNode(ctx, nodeID)
	}
}
