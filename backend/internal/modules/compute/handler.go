package compute

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	maxJobOwnerCache           = 4096
	maxMultipartStateSize      = 1024
	maxArchiveStateSize        = 1024
	maxConsumedBundleUploadIDs = 4096
)

type activeJobRef struct {
	nodeID      uuid.UUID
	workspaceID uuid.UUID
	submittedBy *uuid.UUID
}

// Handler serves compute node discovery, multi-workspace bindings, member ACL,
// streaming transfers, job CRUD, and masked queue endpoints.
type Handler struct {
	db                     *db.Manager
	hub                    *node.Hub
	broker                 *realtime.Broker
	storage                storage.Service
	signingSecret          string
	opts                   Options
	transfers              *TransferRegistry
	logSink                LogSink
	logHub                 *LogHub
	envOps                 *EnvOpHub
	artifactKey            []byte
	bundleUploadKey        []byte
	releaseVersionResolver func(ctx context.Context, agentKind, osName, arch string) string

	bundleAcksMu sync.Mutex
	bundleAcks   map[uuid.UUID]pendingBundleAck

	consumedUploadsMu sync.Mutex
	consumedUploads   map[string]int64

	multipartMu      sync.Mutex
	multipartUploads map[uuid.UUID]pendingMultipartUpload

	archiveStatesMu sync.Mutex
	archiveStates   map[uuid.UUID]*archiveJobState

	jobOwnersMu sync.RWMutex
	jobOwners   map[uuid.UUID]activeJobRef

	dispatchLocks [64]sync.Mutex
}

func deriveSigningKey(secret, domain string) []byte {
	if secret == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("crypto/rand unavailable: " + err.Error())
		}
		return key
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(domain))
	return mac.Sum(nil)
}

func deriveArtifactSigningKey(secret string) []byte {
	return deriveSigningKey(secret, "infoflow:compute:artifact-download:v1")
}

func deriveBundleUploadSigningKey(secret string) []byte {
	return deriveSigningKey(secret, "infoflow:compute:bundle-upload:v1")
}

// NewHandler constructs a compute Handler wired to the shared node hub and realtime broker.
func NewHandler(dbMgr *db.Manager, hub *node.Hub, broker *realtime.Broker, opts Options) *Handler {
	lh := NewLogHub()
	return &Handler{
		db:               dbMgr,
		hub:              hub,
		broker:           broker,
		signingSecret:    opts.SigningSecret,
		opts:             opts,
		transfers:        NewTransferRegistry(opts.SigningSecret, defaultMaxTransfers),
		logSink:          lh,
		logHub:           lh,
		envOps:           NewEnvOpHub(),
		artifactKey:      deriveArtifactSigningKey(opts.SigningSecret),
		bundleUploadKey:  deriveBundleUploadSigningKey(opts.SigningSecret),
		bundleAcks:       make(map[uuid.UUID]pendingBundleAck),
		consumedUploads:  make(map[string]int64),
		multipartUploads: make(map[uuid.UUID]pendingMultipartUpload),
		archiveStates:    make(map[uuid.UUID]*archiveJobState),
		jobOwners:        make(map[uuid.UUID]activeJobRef),
	}
}

type computeBundleUsageProvider struct {
	db *db.Manager
}

func (p computeBundleUsageProvider) Name() string { return "compute_bundles" }

func (p computeBundleUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil || p.db.ActivePool() == nil {
		return 0, nil
	}
	var cnt int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint
		FROM compute_bundles
		WHERE storage_backend = 's3'
		  AND storage_mode = 's3_stored'
		  AND upload_status IN ('pending', 'ready')
		  AND ($1 = '' OR storage_bucket = $1)
	`, bucket).Scan(&cnt)
	return cnt, err
}

type computeOutputUsageProvider struct {
	db *db.Manager
}

func (p computeOutputUsageProvider) Name() string { return "compute_outputs" }

func (p computeOutputUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil || p.db.ActivePool() == nil {
		return 0, nil
	}
	var cnt int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint
		FROM compute_jobs
		WHERE artifacts_storage_backend = 's3'
		  AND artifacts_purged = FALSE
		  AND ($1 = '' OR artifacts_storage_bucket = $1)
	`, bucket).Scan(&cnt)
	return cnt, err
}

// WithStorage wires the shared storage.Service and registers compute UsageProviders.
func (h *Handler) WithStorage(svc storage.Service) *Handler {
	h.storage = svc
	if svc != nil {
		svc.RegisterUsageProvider(computeBundleUsageProvider{db: h.db})
		svc.RegisterUsageProvider(computeOutputUsageProvider{db: h.db})
	}
	return h
}

// WithSigningSecret overrides the signing secret used for resolving signed avatar URLs.
func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

func (h *Handler) storageReadyForWrite() bool {
	return h.storage != nil && h.storage.IsWriteS3()
}

// IsS3WriteEnabled reports whether S3 object storage is configured for writing new bundles.
func (h *Handler) IsS3WriteEnabled() bool {
	return h.storageReadyForWrite()
}

// IsNodeOnline reports whether the specified compute node currently has an active WS session.
func (h *Handler) IsNodeOnline(nodeID uuid.UUID) bool {
	return h.hub != nil && h.hub.IsOnline(nodeID)
}

func (h *Handler) storageReadyForRead() bool {
	return h.storage != nil && h.storage.HasReadableS3()
}

// LogHub returns the handler's per-job live log subscription hub.
func (h *Handler) LogHub() *LogHub {
	return h.logHub
}

// Transfers returns the handler's in-memory zero-disk transfer registry.
func (h *Handler) Transfers() *TransferRegistry {
	return h.transfers
}

// WithTransfers overrides the handler's transfer registry.
func (h *Handler) WithTransfers(reg *TransferRegistry) *Handler {
	if reg != nil {
		h.transfers = reg
	}
	return h
}

// WithLogSink wires a live log sink (e.g. LogHub) to receive compute.job_log chunks.
func (h *Handler) WithLogSink(sink LogSink) *Handler {
	h.logSink = sink
	if lh, ok := sink.(*LogHub); ok {
		h.logHub = lh
	}
	return h
}

// WithReleaseVersionResolver wires a resolver returning the latest known release version
// for a given (agentKind, osName, arch) tuple.
func (h *Handler) WithReleaseVersionResolver(fn func(ctx context.Context, agentKind, osName, arch string) string) *Handler {
	h.releaseVersionResolver = fn
	return h
}

func (h *Handler) emitLog(jobID uuid.UUID, chunk LogChunk) {
	if h.logSink == nil {
		return
	}
	if chunk.JobID == uuid.Nil {
		chunk.JobID = jobID
	}
	h.logSink.Publish(jobID, chunk)
}

func (h *Handler) trackActiveJob(jobID, nodeID, wsID uuid.UUID, submittedBy *uuid.UUID) {
	var subCopy *uuid.UUID
	if submittedBy != nil {
		u := *submittedBy
		subCopy = &u
	}
	h.jobOwnersMu.Lock()
	if len(h.jobOwners) >= maxJobOwnerCache {
		// Evict one arbitrary entry to keep cache strictly bounded.
		for k := range h.jobOwners {
			delete(h.jobOwners, k)
			break
		}
	}
	h.jobOwners[jobID] = activeJobRef{
		nodeID:      nodeID,
		workspaceID: wsID,
		submittedBy: subCopy,
	}
	h.jobOwnersMu.Unlock()
}

func (h *Handler) untrackActiveJob(jobID uuid.UUID) {
	h.jobOwnersMu.Lock()
	delete(h.jobOwners, jobID)
	h.jobOwnersMu.Unlock()
}

func (h *Handler) getTrackedJobOwner(jobID uuid.UUID) (activeJobRef, bool) {
	h.jobOwnersMu.RLock()
	ref, ok := h.jobOwners[jobID]
	h.jobOwnersMu.RUnlock()
	return ref, ok
}

var (
	getWorkspaceRoleFn = auth.GetWorkspaceRole
	isInstanceOwnerFn  = auth.IsInstanceOwner

	loadBindingFn = func(ctx context.Context, dbMgr *db.Manager, wsID, nodeID uuid.UUID) (WorkspaceBindingDTO, error) {
		return queryBinding(ctx, dbMgr, wsID, nodeID)
	}
	isMemberAuthorizedFn = func(ctx context.Context, dbMgr *db.Manager, wsID, nodeID, userID uuid.UUID) (bool, error) {
		var authorized bool
		err := dbMgr.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM compute_node_members
				WHERE workspace_id = $1 AND node_id = $2 AND user_id = $3
			)
		`, wsID, nodeID, userID).Scan(&authorized)
		return authorized, err
	}
	loadComputeNodeFn = func(h *Handler, ctx context.Context, wsID, nodeID uuid.UUID) (ComputeNodeDTO, error) {
		return h.queryComputeNode(ctx, wsID, nodeID)
	}
	listQueueRowsFn = func(h *Handler, ctx context.Context, nodeID uuid.UUID) ([]QueueJobRow, error) {
		return h.queryNodeQueueRows(ctx, nodeID)
	}
)

// IsNodeMember reports whether userID has an explicit compute_node_members grant on nodeID
// in wsID. Non-admin workspace members must pass this check to use a compute node.
func IsNodeMember(ctx context.Context, dbMgr *db.Manager, wsID, nodeID, userID uuid.UUID) (bool, error) {
	return isMemberAuthorizedFn(ctx, dbMgr, wsID, nodeID, userID)
}

func (h *Handler) requireSystemAdminSession(ctx context.Context, p auth.Principal, msg string) error {
	isAdmin, err := isInstanceOwnerFn(ctx, h.db, p.UserID)
	if err != nil {
		return err
	}
	if !isAdmin {
		return httpx.Forbidden("ADMIN_REQUIRED", msg)
	}
	if p.AuthKind != auth.AuthCookie {
		return httpx.Forbidden("SESSION_REQUIRED", "interactive session is required for this operation")
	}
	return nil
}

func (h *Handler) requireWorkspaceAdminSession(ctx context.Context, wsID uuid.UUID, p auth.Principal) (string, error) {
	role, err := getWorkspaceRoleFn(ctx, h.db, wsID, p.UserID)
	if err != nil {
		return "", err
	}
	if !auth.IsWorkspaceManager(role) {
		return "", httpx.Forbidden("FORBIDDEN", "workspace owner or admin role is required")
	}
	if p.AuthKind != auth.AuthCookie {
		return "", httpx.Forbidden("SESSION_REQUIRED", "interactive session is required for this operation")
	}
	return role, nil
}

func (h *Handler) recordAudit(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string) {
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		raw = []byte("{}")
	}
	_, err = h.db.Exec(ctx, `
		INSERT INTO node_audit_logs (id, workspace_id, node_id, actor_user_id, action, target, details, source_ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, id.New(), wsID, nodeID, actorUserID, action, target, raw, sourceIP)
	if err != nil {
		slog.Warn("failed to record compute audit log", "action", action, "ws_id", wsID, "err", err)
	}
}

func (h *Handler) publishEvent(ctx context.Context, wsID uuid.UUID, evType string, nodeID uuid.UUID, targetUserID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	nid := nodeID
	h.broker.Publish(ctx, realtime.Event{
		Type:         evType,
		WorkspaceID:  wsID,
		EntityID:     &nid,
		TargetUserID: targetUserID,
	})
}

func effectiveDisplayName(nodeName, bindingDisplayName string) string {
	if bindingDisplayName != "" {
		return bindingDisplayName
	}
	return nodeName
}

func redactBindingForViewer(b WorkspaceBindingDTO, isAdmin bool) WorkspaceBindingDTO {
	out := b
	if out.SharedDataDirs == nil {
		out.SharedDataDirs = []SharedDataDirDTO{}
		return out
	}
	copied := make([]SharedDataDirDTO, len(out.SharedDataDirs))
	for i, d := range out.SharedDataDirs {
		if isAdmin {
			copied[i] = d
		} else {
			copied[i] = SharedDataDirDTO{Alias: d.Alias}
		}
	}
	out.SharedDataDirs = copied
	return out
}

// AuthorizeComputeAccess enforces workspace role, binding existence, member ACL, and enabled status.
// When requireAdmin is false, disabled bindings are rejected with 403 NODE_DISABLED.
// When requireAdmin is true, workspace owner/admin may still access disabled bindings (e.g. to re-enable them).
func (h *Handler) AuthorizeComputeAccess(ctx context.Context, wsID, nodeID, userID uuid.UUID, requireAdmin bool) (ComputeAccess, error) {
	wsRole, err := getWorkspaceRoleFn(ctx, h.db, wsID, userID)
	if err != nil {
		return ComputeAccess{}, err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes")
	}

	isSysAdmin, err := isInstanceOwnerFn(ctx, h.db, userID)
	if err != nil {
		return ComputeAccess{}, err
	}

	binding, err := loadBindingFn(ctx, h.db, wsID, nodeID)
	if err != nil {
		return ComputeAccess{}, err
	}

	isWSAdmin := auth.IsWorkspaceManager(wsRole)
	if !isWSAdmin {
		if requireAdmin {
			return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "workspace owner or admin role is required")
		}
		ok, mErr := isMemberAuthorizedFn(ctx, h.db, wsID, nodeID, userID)
		if mErr != nil {
			return ComputeAccess{}, mErr
		}
		if !ok {
			return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "not authorized to access this compute node")
		}
	}

	if !binding.Enabled && !requireAdmin {
		return ComputeAccess{}, httpx.Forbidden("NODE_DISABLED", "compute node binding is disabled for this workspace")
	}

	return ComputeAccess{
		WorkspaceRole:  wsRole,
		IsSystemAdmin:  isSysAdmin,
		IsAdmin:        isWSAdmin,
		CanSubmit:      binding.Enabled,
		AllowMCP:       binding.Enabled && binding.AllowMCP,
		AllowMCPSubmit: binding.Enabled && binding.AllowMCP && binding.AllowMCPSubmit,
		Binding:        binding,
	}, nil
}

const computeNodeSelectCols = `
	n.id, $1::uuid, n.name, n.node_kind, n.status,
	n.hostname, n.os_name, n.os_version, n.arch, n.platform,
	n.cpu_model, n.cpu_cores, n.mem_total_bytes, n.disk_total_bytes, n.agent_version, n.auto_update,
	n.compute_config, n.compute_capabilities, n.latest_metrics, n.last_seen_at,
	b.id, b.node_id, b.workspace_id, b.display_name, b.enabled,
	b.allow_mcp, b.allow_mcp_submit, b.allow_slicer, b.allow_task_conda_env, b.allow_shared_conda_env, b.max_concurrency, b.storage_quota_gb,
	b.isolate_storage, b.isolate_python, b.shared_data_dirs,
	b.created_by, b.created_at, b.updated_at,
	(SELECT COUNT(*) FROM compute_jobs j WHERE j.node_id = n.id AND j.status IN ('preparing', 'running', 'cancelling'))::int,
	(SELECT COUNT(*) FROM compute_jobs j WHERE j.node_id = n.id AND j.status = 'queued')::int
`

func (h *Handler) scanComputeNode(row interface{ Scan(dest ...any) error }) (ComputeNodeDTO, error) {
	var dto ComputeNodeDTO
	var cfgRaw, capsRaw, metricsRaw, sharedDirsRaw []byte
	err := row.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.NodeKind, &dto.Status,
		&dto.Hostname, &dto.OSName, &dto.OSVersion, &dto.Arch, &dto.Platform,
		&dto.CPUModel, &dto.CPUCores, &dto.MemTotalBytes, &dto.DiskTotalBytes, &dto.AgentVersion, &dto.AutoUpdate,
		&cfgRaw, &capsRaw, &metricsRaw, &dto.LastSeenAt,
		&dto.Binding.ID, &dto.Binding.NodeID, &dto.Binding.WorkspaceID, &dto.Binding.DisplayName, &dto.Binding.Enabled,
		&dto.Binding.AllowMCP, &dto.Binding.AllowMCPSubmit, &dto.Binding.AllowSlicer, &dto.Binding.AllowTaskCondaEnv, &dto.Binding.AllowSharedCondaEnv, &dto.Binding.MaxConcurrency, &dto.Binding.StorageQuotaGB,
		&dto.Binding.IsolateStorage, &dto.Binding.IsolatePython, &sharedDirsRaw,
		&dto.Binding.CreatedBy, &dto.Binding.CreatedAt, &dto.Binding.UpdatedAt,
		&dto.RunningJobs, &dto.QueuedJobs,
	)
	if err != nil {
		return dto, err
	}

	dto.Binding.NodeName = dto.Name
	dto.Binding.SharedDataDirs = unmarshalSharedDataDirs(sharedDirsRaw)
	dto.DisplayName = effectiveDisplayName(dto.Name, dto.Binding.DisplayName)

	if len(cfgRaw) > 2 {
		var cc node.ComputeConfig
		if json.Unmarshal(cfgRaw, &cc) == nil {
			dto.ComputeConfig = &cc
		}
	}
	if len(capsRaw) > 2 {
		var caps node.ComputeCapabilities
		if json.Unmarshal(capsRaw, &caps) == nil {
			dto.ComputeCapabilities = &caps
		}
	}
	if h.hub != nil {
		if live, ok := h.hub.GetLatestMetrics(dto.ID); ok {
			dto.LatestMetrics = &live
		}
		if st, ok := h.hub.GetUpdateStatus(dto.ID); ok {
			cp := st
			dto.UpdateStatus = &cp
		}
		dto.Connected = h.hub.IsOnline(dto.ID)
		if dto.Connected && dto.Status == node.StatusOffline {
			dto.Status = node.StatusOnline
		}
	}
	if dto.LatestMetrics == nil && len(metricsRaw) > 2 {
		var m node.TelemetrySnapshot
		if json.Unmarshal(metricsRaw, &m) == nil {
			dto.LatestMetrics = &m
		}
	}
	return dto, nil
}

func (h *Handler) queryComputeNode(ctx context.Context, wsID, nodeID uuid.UUID) (ComputeNodeDTO, error) {
	row := h.db.QueryRow(ctx, `
		SELECT `+computeNodeSelectCols+`
		FROM node_workspace_bindings b
		JOIN nodes n ON n.id = b.node_id
		WHERE b.workspace_id = $1 AND b.node_id = $2 AND n.node_kind = 'compute'
	`, wsID, nodeID)
	dto, err := h.scanComputeNode(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ComputeNodeDTO{}, httpx.NotFound("compute node not found")
		}
		return ComputeNodeDTO{}, err
	}
	return dto, nil
}

// CheckUserActive reports whether the user exists and is not disabled.
func (h *Handler) CheckUserActive(ctx context.Context, userID uuid.UUID) (bool, error) {
	return checkUserActiveFn(h, ctx, userID)
}

// RecordAudit writes an audit entry into node_audit_logs.
func (h *Handler) RecordAudit(ctx context.Context, wsID uuid.UUID, nodeID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string) {
	h.recordAudit(ctx, wsID, nodeID, actorUserID, action, target, details, sourceIP)
}

func (h *Handler) queryComputeNodes(ctx context.Context, wsID, userID uuid.UUID, isAdmin, requireMCP bool) ([]ComputeNodeDTO, error) {
	mcpClause := ""
	if requireMCP {
		mcpClause = "\n\t\t\t  AND b.enabled = TRUE AND b.allow_mcp = TRUE"
	}

	var (
		rows pgx.Rows
		err  error
	)
	if isAdmin {
		rows, err = h.db.Query(ctx, `
			SELECT `+computeNodeSelectCols+`
			FROM node_workspace_bindings b
			JOIN nodes n ON n.id = b.node_id
			WHERE b.workspace_id = $1 AND n.node_kind = 'compute'`+mcpClause+`
			ORDER BY b.enabled DESC, n.status = 'online' DESC, COALESCE(NULLIF(b.display_name, ''), n.name) ASC, n.created_at DESC
		`, wsID)
	} else {
		rows, err = h.db.Query(ctx, `
			SELECT `+computeNodeSelectCols+`
			FROM node_workspace_bindings b
			JOIN nodes n ON n.id = b.node_id
			WHERE b.workspace_id = $1
			  AND n.node_kind = 'compute'
			  AND b.enabled = TRUE`+mcpClause+`
			  AND EXISTS (
				SELECT 1 FROM compute_node_members m
				WHERE m.workspace_id = $1 AND m.node_id = n.id AND m.user_id = $2
			  )
			ORDER BY n.status = 'online' DESC, COALESCE(NULLIF(b.display_name, ''), n.name) ASC, n.created_at DESC
		`, wsID, userID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]ComputeNodeDTO, 0)
	for rows.Next() {
		dto, scanErr := h.scanComputeNode(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		dto.IsAdmin = isAdmin
		dto.CanSubmit = dto.Binding.Enabled
		dto.Binding = redactBindingForViewer(dto.Binding, isAdmin)
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// AuthorizeWorkspaceMember verifies that userID belongs to wsID with a non-guest role.
func (h *Handler) AuthorizeWorkspaceMember(ctx context.Context, wsID, userID uuid.UUID) (string, error) {
	wsRole, err := getWorkspaceRoleFn(ctx, h.db, wsID, userID)
	if err != nil {
		return "", err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return "", httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes")
	}
	return wsRole, nil
}

// ListComputeNodesForMCP lists compute nodes visible to the caller in the workspace
// with both enabled=true and allow_mcp=true (and explicit member ACL for non-admins).
func (h *Handler) ListComputeNodesForMCP(ctx context.Context, wsID, userID uuid.UUID) ([]ComputeNodeDTO, error) {
	wsRole, err := h.AuthorizeWorkspaceMember(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	return h.queryComputeNodes(ctx, wsID, userID, auth.IsWorkspaceManager(wsRole), true)
}

func normalizeComputeOS(platform, osName string) string {
	for _, candidate := range []string{platform, osName} {
		c := strings.ToLower(strings.TrimSpace(candidate))
		if c == "" {
			continue
		}
		if strings.Contains(c, "win") && !strings.Contains(c, "darwin") {
			return "windows"
		}
	}
	return "linux"
}

func normalizeComputeArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (h *Handler) enrichComputeNodeUpdateInfo(ctx context.Context, dto *ComputeNodeDTO) {
	if dto == nil || dto.Status == node.StatusRevoked {
		return
	}
	osName := normalizeComputeOS(dto.Platform, dto.OSName)
	arch := normalizeComputeArch(dto.Arch)

	var latest string
	if h.releaseVersionResolver != nil {
		latest = strings.TrimSpace(h.releaseVersionResolver(ctx, node.NodeKindCompute, osName, arch))
	} else if h.db != nil && h.db.ActivePool() != nil {
		err := h.db.QueryRow(ctx, `
			SELECT version
			FROM node_releases
			WHERE agent_kind = 'compute' AND os = $1 AND arch = $2
			ORDER BY is_latest DESC, created_at DESC
			LIMIT 1
		`, osName, arch).Scan(&latest)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Warn("failed to resolve latest compute release version", "os", osName, "arch", arch, "err", err)
			}
			return
		}
		latest = strings.TrimSpace(latest)
	}
	if latest == "" {
		return
	}
	cur := strings.TrimSpace(dto.AgentVersion)
	if cur == "" || ota.IsNewer(latest, cur) {
		dto.AvailableVersion = latest
	}
}

// ListComputeNodes lists compute nodes visible to the caller in the workspace.
// Disabled bindings are hidden from non-admin members and returned with enabled=false for admins.
func (h *Handler) ListComputeNodes(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := getWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes"))
		return
	}
	isSysAdmin, err := isInstanceOwnerFn(r.Context(), h.db, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	items, err := h.queryComputeNodes(r.Context(), wsID, p.UserID, auth.IsWorkspaceManager(wsRole), false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for i := range items {
		items[i].IsSystemAdmin = isSysAdmin
		h.enrichComputeNodeUpdateInfo(r.Context(), &items[i])
	}
	httpx.WriteList(w, http.StatusOK, items, int64(len(items)), len(items), 0)
}

// GetComputeNode returns one compute node enriched with binding policy and live metrics.
// Disabled bindings are hidden (404) from non-admin members and clearly marked enabled=false for admins.
func (h *Handler) GetComputeNode(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := getWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes"))
		return
	}
	isAdmin := auth.IsWorkspaceManager(wsRole)

	dto, err := loadComputeNodeFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !isAdmin {
		ok, mErr := isMemberAuthorizedFn(r.Context(), h.db, wsID, nodeID, p.UserID)
		if mErr != nil {
			httpx.WriteError(w, mErr)
			return
		}
		if !ok {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "not authorized to access this compute node"))
			return
		}
		if !dto.Binding.Enabled {
			httpx.WriteError(w, httpx.NotFound("compute node not found"))
			return
		}
	}

	isSysAdmin, err := isInstanceOwnerFn(r.Context(), h.db, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto.IsAdmin = isAdmin
	dto.IsSystemAdmin = isSysAdmin
	dto.CanSubmit = dto.Binding.Enabled
	dto.Binding = redactBindingForViewer(dto.Binding, isAdmin)
	h.enrichComputeNodeUpdateInfo(r.Context(), &dto)
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) queryNodeQueueRows(ctx context.Context, nodeID uuid.UUID) ([]QueueJobRow, error) {
	rows, err := h.db.Query(ctx, `
		SELECT j.id, j.workspace_id, j.node_id, j.submitted_by, COALESCE(u.name, ''),
		       j.source, j.name, j.command, j.env_preset, j.auto_install_requirements,
		       j.extra_env, j.bundle_id, j.working_subdir, j.output_subdir,
		       j.task_dir, j.conda_env_mode, j.conda_python_version, j.conda_packages, j.conda_pip_packages, j.conda_torch_gpu,
		       j.status, j.priority, j.timeout_sec, j.queued_at, j.started_at, j.created_at
		FROM compute_jobs j
		LEFT JOIN users u ON u.id = j.submitted_by
		WHERE j.node_id = $1
		  AND j.status IN ('preparing', 'running', 'cancelling', 'queued')
		ORDER BY
		  CASE j.status
		    WHEN 'running' THEN 0
		    WHEN 'preparing' THEN 1
		    WHEN 'cancelling' THEN 2
		    ELSE 3
		  END ASC,
		  j.priority DESC,
		  j.queued_at ASC,
		  j.id ASC
		LIMIT 500
	`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]QueueJobRow, 0)
	for rows.Next() {
		var row QueueJobRow
		var envRaw, condaPkgsRaw, condaPipPkgsRaw []byte
		if scanErr := rows.Scan(
			&row.ID, &row.WorkspaceID, &row.NodeID, &row.SubmittedBy, &row.SubmitterName,
			&row.Source, &row.Name, &row.Command, &row.EnvPreset, &row.AutoInstallRequirements,
			&envRaw, &row.BundleID, &row.WorkingSubdir, &row.OutputSubdir,
			&row.TaskDir, &row.CondaEnvMode, &row.CondaPythonVersion, &condaPkgsRaw, &condaPipPkgsRaw, &row.CondaTorchGPU,
			&row.Status, &row.Priority, &row.TimeoutSec, &row.QueuedAt, &row.StartedAt, &row.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		if len(condaPkgsRaw) > 0 {
			_ = json.Unmarshal(condaPkgsRaw, &row.CondaPackages)
		}
		if len(condaPipPkgsRaw) > 0 {
			_ = json.Unmarshal(condaPipPkgsRaw, &row.CondaPipPackages)
		}
		if len(envRaw) > 0 {
			_ = json.Unmarshal(envRaw, &row.ExtraEnv)
		}
		if row.ExtraEnv == nil {
			row.ExtraEnv = map[string]string{}
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// GetNodeQueueEntries returns the masked queue projection for a compute node.
// Foreign workspace jobs are strictly redacted to occupancy fields only.
func (h *Handler) GetNodeQueueEntries(ctx context.Context, wsID, nodeID, userID uuid.UUID, isAdmin bool) ([]any, error) {
	rows, err := listQueueRowsFn(h, ctx, nodeID)
	if err != nil {
		return nil, err
	}
	items := make([]any, 0, len(rows))
	queuedPos := 0
	for _, row := range rows {
		pos := 0
		if row.Status == "queued" {
			queuedPos++
			pos = queuedPos
		}
		items = append(items, BuildQueueEntry(row, wsID, userID, isAdmin, pos))
	}
	return items, nil
}

// GetNodeQueue returns the active and queued jobs for a compute node.
// Foreign workspace jobs are strictly masked to is_external, status, queue_position, and started_at.
// Same-workspace member views redact command, extra_env, and internal paths of other members' jobs.
func (h *Handler) GetNodeQueue(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	access, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, false)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "NODE_DISABLED" {
			// Allow workspace owner/admin to still inspect draining jobs when binding is disabled.
			adminAccess, adminErr := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, true)
			if adminErr != nil {
				httpx.WriteError(w, err)
				return
			}
			access = adminAccess
		} else {
			httpx.WriteError(w, err)
			return
		}
	}

	items, err := h.GetNodeQueueEntries(r.Context(), wsID, nodeID, p.UserID, access.IsAdmin)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, int64(len(items)), len(items), 0)
}
