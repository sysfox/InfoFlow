package node

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/buildinfo"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

// Handler serves all master-side sub-node management APIs and agent endpoints.
type Handler struct {
	db             *db.Manager
	redis          *redisx.Client
	broker         *realtime.Broker
	hub            *Hub
	telemetry      *TelemetryBroker
	releasesDir    string
	maxBinaryBytes int64
	signingSecret  string
	publicURL      string
	allowedOrigins []string
	requireHTTPS   bool
	otaSvc         *ota.Service
	storage        storage.Service

	// Alert engine state and hooks wired by alerts.go / monitors.go
	alertStateMu sync.Mutex
	alertState   map[string]*alertRuntimeState

	// Bounded per-printer status refresh throttle for ListPrinters?refresh=1
	printerPollMu   sync.Mutex
	printerLastPoll map[uuid.UUID]time.Time

	onTelemetry       func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string, snap TelemetrySnapshot)
	onOffline         func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string)
	onOnline          func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string)
	computeMsgHandler ComputeMessageHandler
	onComputeOnline   func(ctx context.Context, nodeID uuid.UUID)
	onComputeOffline  func(ctx context.Context, nodeID uuid.UUID)
}

var (
	getNodeDTOFn = func(h *Handler, ctx context.Context, wsID, nodeID uuid.UUID) (NodeDTO, error) {
		return h.getNodeDTO(ctx, wsID, nodeID)
	}
	getNodeDTOForViewerFn = func(h *Handler, ctx context.Context, wsID, nodeID uuid.UUID, includeDisabled bool) (NodeDTO, error) {
		if includeDisabled {
			return getNodeDTOFn(h, ctx, wsID, nodeID)
		}
		return h.getNodeDTOWithVisibility(ctx, wsID, nodeID, false)
	}
)

type Options struct {
	ReleasesDir    string
	MaxBinaryMB    int64
	SigningSecret  string
	PublicURL      string
	AllowedOrigins []string
	RequireHTTPS   bool
}

func NewHandler(dbMgr *db.Manager, rdb *redisx.Client, broker *realtime.Broker, opts Options) *Handler {
	maxMB := opts.MaxBinaryMB
	if maxMB <= 0 {
		maxMB = 64
	}
	dir := strings.TrimSpace(opts.ReleasesDir)
	if dir == "" {
		dir = "./data/agent-releases"
	}
	h := &Handler{
		db:             dbMgr,
		redis:          rdb,
		broker:         broker,
		hub:            NewHub(),
		releasesDir:    dir,
		maxBinaryBytes: maxMB * 1024 * 1024,
		signingSecret:  opts.SigningSecret,
		publicURL:      strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/"),
		allowedOrigins:  opts.AllowedOrigins,
		requireHTTPS:    opts.RequireHTTPS,
		alertState:      make(map[string]*alertRuntimeState),
		printerLastPoll: make(map[uuid.UUID]time.Time),
	}
	h.telemetry = NewTelemetryBroker(h)
	h.onTelemetry = h.evaluateTelemetryAlerts
	h.onOffline = h.evaluateOfflineAlert
	h.onOnline = h.resolveOfflineAlert
	return h
}

// Telemetry returns the live 5Hz telemetry broker.
func (h *Handler) Telemetry() *TelemetryBroker {
	return h.telemetry
}

// ServeTelemetrySSE streams live node and printer telemetry snapshots over SSE.
func (h *Handler) ServeTelemetrySSE(w http.ResponseWriter, r *http.Request) {
	if h.telemetry == nil {
		httpx.WriteError(w, httpx.Internal("telemetry broker unavailable"))
		return
	}
	h.telemetry.ServeTelemetrySSE(w, r)
}

func (h *Handler) Hub() *Hub {
	return h.hub
}

// WithOTA attaches the sub-node agent OTA service to the handler.
func (h *Handler) WithOTA(svc *ota.Service) *Handler {
	h.otaSvc = svc
	return h
}

// WithComputeMessageHandler wires a callback that receives compute.* WebSocket frames.
func (h *Handler) WithComputeMessageHandler(fn ComputeMessageHandler) *Handler {
	h.computeMsgHandler = fn
	return h
}

// WithComputeLifecycleHooks wires online/offline callbacks for compute nodes.
func (h *Handler) WithComputeLifecycleHooks(onOnline func(ctx context.Context, nodeID uuid.UUID), onOffline func(ctx context.Context, nodeID uuid.UUID)) *Handler {
	h.onComputeOnline = onOnline
	h.onComputeOffline = onOffline
	return h
}

func (h *Handler) requireSystemAdmin(ctx context.Context, userID uuid.UUID, msg string) error {
	isAdmin, err := isInstanceOwnerFn(ctx, h.db, userID)
	if err != nil {
		return err
	}
	if !isAdmin {
		return httpx.Forbidden("ADMIN_REQUIRED", msg)
	}
	return nil
}

func (h *Handler) requireComputeLifecycleAdmin(ctx context.Context, p auth.Principal, msg string) error {
	if err := h.requireSystemAdmin(ctx, p.UserID, msg); err != nil {
		return err
	}
	if p.AuthKind != auth.AuthCookie {
		return httpx.Forbidden("SESSION_REQUIRED", "interactive session is required for compute node lifecycle operations")
	}
	return nil
}

func (h *Handler) publishEvent(ctx context.Context, wsID uuid.UUID, evType string, nodeID uuid.UUID) {
	if h.broker == nil {
		return
	}
	nid := nodeID
	h.broker.Publish(ctx, realtime.Event{
		Type:        evType,
		WorkspaceID: wsID,
		EntityID:    &nid,
	})
}

func (h *Handler) resolvePublicURL(r *http.Request) string {
	if h.publicURL != "" {
		return h.publicURL
	}
	scheme := "http"
	if r.TLS != nil || h.requireHTTPS || httpx.IsTrustedHTTPSForwarded(r) {
		scheme = "https"
	}
	host := sanitizeHost(r.Host)
	return scheme + "://" + host
}

func sanitizeHost(h string) string {
	var b strings.Builder
	for _, c := range h {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == ':' || c == '[' || c == ']' {
			b.WriteRune(c)
		}
	}
	out := b.String()
	if out == "" {
		return "localhost:8080"
	}
	return out
}

func (h *Handler) scanNodeDTO(rows interface {
	Scan(dest ...any) error
}) (NodeDTO, error) {
	var dto NodeDTO
	var tagsRaw, ipsRaw, metricsRaw, computeCfgRaw, computeCapsRaw []byte
	err := rows.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.AuthCodeID, &dto.Name, &dto.NodeGroup,
		&dto.NodeKind, &computeCfgRaw, &computeCapsRaw,
		&tagsRaw, &dto.Note, &dto.MachineID, &dto.Status,
		&dto.AutoUpdate, &dto.AllowRemoteExec, &dto.AllowTerminal, &dto.AllowFileManage,
		&dto.Hostname, &dto.OSName, &dto.OSVersion, &dto.KernelVersion,
		&dto.Arch, &dto.Platform, &dto.Virtualization,
		&dto.CPUModel, &dto.CPUCores, &dto.MemTotalBytes, &dto.SwapTotalBytes, &dto.DiskTotalBytes,
		&ipsRaw, &dto.PublicIP, &dto.AgentVersion,
		&metricsRaw, &dto.NetTotalIn, &dto.NetTotalOut,
		&dto.LastSeenAt, &dto.EnrolledAt, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		return dto, err
	}
	dto.NodeKind = normalizeNodeKind(dto.NodeKind)
	if len(computeCfgRaw) > 2 {
		var cc ComputeConfig
		if json.Unmarshal(computeCfgRaw, &cc) == nil {
			dto.ComputeConfig = &cc
		}
	}
	if len(computeCapsRaw) > 2 {
		var caps ComputeCapabilities
		if json.Unmarshal(computeCapsRaw, &caps) == nil {
			dto.ComputeCapabilities = &caps
		}
	}
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &dto.Tags)
	}
	if dto.Tags == nil {
		dto.Tags = []string{}
	}
	if len(ipsRaw) > 0 {
		_ = json.Unmarshal(ipsRaw, &dto.IPAddresses)
	}
	if dto.IPAddresses == nil {
		dto.IPAddresses = []string{}
	}
	if live, ok := h.hub.GetLatestMetrics(dto.ID); ok {
		dto.LatestMetrics = &live
	} else if len(metricsRaw) > 2 {
		var m TelemetrySnapshot
		if json.Unmarshal(metricsRaw, &m) == nil {
			dto.LatestMetrics = &m
		}
	}
	if st, ok := h.hub.GetUpdateStatus(dto.ID); ok {
		cp := st
		dto.UpdateStatus = &cp
	}
	dto.Connected = h.hub.IsOnline(dto.ID)
	if dto.Connected && dto.Status == StatusOffline {
		dto.Status = StatusOnline
	}
	return dto, nil
}

func releasePlatformKey(agentKind, osName, arch string) string {
	return normalizeNodeKind(agentKind) + ":" + strings.ToLower(strings.TrimSpace(osName)) + ":" + normalizeNodeArch(arch)
}

func (h *Handler) localLatestVersionsByTarget(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if h.db == nil || h.db.ActivePool() == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT ON (agent_kind, os, arch) agent_kind, os, arch, version
		FROM node_releases
		ORDER BY agent_kind, os, arch, is_latest DESC, created_at DESC
	`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var kind, osName, arch, version string
		if rows.Scan(&kind, &osName, &arch, &version) == nil {
			out[releasePlatformKey(kind, osName, arch)] = strings.TrimSpace(version)
		}
	}
	if err := rows.Err(); err != nil {
		slog.Warn("failed to iterate node_releases rows", "err", err)
	}
	return out
}

func (h *Handler) localLatestVersionsByArch(ctx context.Context) map[string]string {
	out := make(map[string]string)
	for k, v := range h.localLatestVersionsByTarget(ctx) {
		if strings.HasPrefix(k, NodeKindGateway+":linux:") {
			out[strings.TrimPrefix(k, NodeKindGateway+":linux:")] = v
		}
	}
	return out
}

func (h *Handler) latestAvailableVersionsByTarget(ctx context.Context) map[string]string {
	latest := h.localLatestVersionsByTarget(ctx)
	if h.otaSvc != nil {
		targets := []struct{ kind, osName, arch string }{
			{NodeKindGateway, "linux", "amd64"},
			{NodeKindGateway, "linux", "arm64"},
			{NodeKindCompute, "linux", "amd64"},
			{NodeKindCompute, "linux", "arm64"},
			{NodeKindCompute, "windows", "amd64"},
		}
		for _, t := range targets {
			remoteVer := h.otaSvc.CachedRemoteVersionForTarget(t.kind, t.osName, t.arch)
			if remoteVer == "" {
				continue
			}
			key := releasePlatformKey(t.kind, t.osName, t.arch)
			localVer := latest[key]
			if localVer == "" || ota.IsNewer(remoteVer, localVer) {
				latest[key] = remoteVer
			}
		}
	}
	return latest
}

// LatestAvailableVersionForTarget returns the latest known agent version (local release or
// cached remote OTA manifest) for the given (agentKind, osName, arch) tuple.
func (h *Handler) LatestAvailableVersionForTarget(ctx context.Context, agentKind, osName, arch string) string {
	latestByTarget := h.latestAvailableVersionsByTarget(ctx)
	return latestByTarget[releasePlatformKey(agentKind, osName, arch)]
}

func newestVersionFromMap(m map[string]string) string {
	best := ""
	for _, v := range m {
		if v == "" {
			continue
		}
		if best == "" || ota.IsNewer(v, best) {
			best = v
		}
	}
	return best
}

func enrichNodeAvailableVersion(dto *NodeDTO, latestByArch map[string]string) {
	if dto == nil || dto.Status == StatusRevoked {
		return
	}
	arch := normalizeNodeArch(dto.Arch)
	target := latestByArch[arch]
	if target == "" {
		return
	}
	cur := strings.TrimSpace(dto.AgentVersion)
	if cur == "" || ota.IsNewer(target, cur) {
		dto.AvailableVersion = target
	}
}

func enrichNodeAvailableVersionByTarget(dto *NodeDTO, latestByTarget map[string]string) {
	if dto == nil || dto.Status == StatusRevoked {
		return
	}
	kind := normalizeNodeKind(dto.NodeKind)
	osName := normalizeNodeOS(kind, dto.Platform, dto.OSName)
	target := latestByTarget[releasePlatformKey(kind, osName, dto.Arch)]
	if target == "" {
		return
	}
	cur := strings.TrimSpace(dto.AgentVersion)
	if cur == "" || ota.IsNewer(target, cur) {
		dto.AvailableVersion = target
	}
}

const nodeSelectCols = `
	id, workspace_id, auth_code_id, name, node_group,
	node_kind, compute_config, compute_capabilities,
	tags, note, machine_id, status,
	auto_update, allow_remote_exec, allow_terminal, allow_file_manage,
	hostname, os_name, os_version, kernel_version,
	arch, platform, virtualization,
	cpu_model, cpu_cores, mem_total_bytes, swap_total_bytes, disk_total_bytes,
	ip_addresses, public_ip, agent_version,
	latest_metrics, net_total_in, net_total_out,
	last_seen_at, enrolled_at, created_at, updated_at
`

const listNodesSQL = `
	SELECT ` + nodeSelectCols + `
	FROM nodes
	WHERE (
		(node_kind = 'gateway' AND workspace_id = $1)
		OR (node_kind = 'compute' AND EXISTS (
			SELECT 1 FROM node_workspace_bindings b
			WHERE b.node_id = nodes.id AND b.workspace_id = $1
			  AND ($6 OR b.enabled = TRUE)
		))
	)
	  AND ($2 = '' OR node_group = $2)
	  AND ($3 = '' OR status = $3)
	  AND ($4 = '' OR name ILIKE '%' || $4 || '%' ESCAPE '\' OR hostname ILIKE '%' || $4 || '%' ESCAPE '\' OR public_ip ILIKE '%' || $4 || '%' ESCAPE '\')
	  AND ($5 = '' OR node_kind = $5)
	ORDER BY status = 'online' DESC, name ASC, created_at DESC
`

const getNodeDTOSQL = `
	SELECT ` + nodeSelectCols + `
	FROM nodes
	WHERE id = $1 AND (
		(node_kind = 'gateway' AND workspace_id = $2)
		OR (node_kind = 'compute' AND EXISTS (
			SELECT 1 FROM node_workspace_bindings b
			WHERE b.node_id = nodes.id AND b.workspace_id = $2
			  AND ($3 OR b.enabled = TRUE)
		))
	)
`

func (h *Handler) canViewDisabledComputeBindings(ctx context.Context, wsRole string, userID uuid.UUID) (bool, error) {
	if wsRole == auth.RoleOwner || wsRole == auth.RoleAdmin {
		return true, nil
	}
	return isInstanceOwnerFn(ctx, h.db, userID)
}

// ListNodes returns all managed nodes in a workspace along with summary KPIs.
func (h *Handler) ListNodes(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	includeDisabled, err := h.canViewDisabledComputeBindings(r.Context(), wsRole, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	groupFilter := strings.TrimSpace(r.URL.Query().Get("group"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	kindFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kindFilter != "" && kindFilter != NodeKindGateway && kindFilter != NodeKindCompute {
		httpx.WriteError(w, httpx.BadRequest("INVALID_KIND", "kind must be 'gateway' or 'compute'"))
		return
	}
	search := escapeILIKE(strings.TrimSpace(r.URL.Query().Get("q")))

	rows, err := h.db.Query(r.Context(), listNodesSQL, wsID, groupFilter, statusFilter, search, kindFilter, includeDisabled)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	nodes := make([]NodeDTO, 0)
	var summary FleetSummaryDTO
	var cpuSum, memSum float64
	var metricNodes int

	latestByTarget := h.latestAvailableVersionsByTarget(r.Context())
	summary.LatestAgentVersion = newestVersionFromMap(latestByTarget)
	summary.ServerVersion = buildinfo.Version
	if h.otaSvc != nil {
		summary.RemoteAgentVersion = h.otaSvc.CachedRemoteVersion()
		summary.OTALastCheckedAt = h.otaSvc.LastCheckedAt()
		summary.OTACheckFailed = strings.TrimSpace(h.otaSvc.LastCheckError()) != ""
	}

	for rows.Next() {
		dto, scanErr := h.scanNodeDTO(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		enrichNodeAvailableVersionByTarget(&dto, latestByTarget)
		if dto.AvailableVersion != "" {
			summary.OutdatedNodes++
		}
		nodes = append(nodes, dto)
		summary.TotalNodes++
		summary.TotalCPUCores += dto.CPUCores
		summary.TotalNetIn += dto.NetTotalIn
		summary.TotalNetOut += dto.NetTotalOut
		switch dto.Status {
		case StatusOnline:
			summary.OnlineNodes++
			if dto.LatestMetrics != nil {
				cpuSum += dto.LatestMetrics.CPUPercent
				memSum += dto.LatestMetrics.MemPercent
				summary.TotalNetInSpeed += dto.LatestMetrics.NetInSpeed
				summary.TotalNetOutSpeed += dto.LatestMetrics.NetOutSpeed
				metricNodes++
			}
		case StatusRevoked:
			summary.RevokedNodes++
		default:
			summary.OfflineNodes++
		}
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if metricNodes > 0 {
		summary.AvgCPUPercent = cpuSum / float64(metricNodes)
		summary.AvgMemPercent = memSum / float64(metricNodes)
	}
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM node_alert_events e
		LEFT JOIN nodes n ON n.id = e.node_id
		WHERE e.workspace_id = $1 AND e.status = 'firing' AND (n.id IS NULL OR n.node_kind = 'gateway')
	`, wsID).Scan(&summary.FiringAlerts); err != nil {
		httpx.WriteError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data":    nodes,
		"summary": summary,
		"meta":    httpx.ListMeta{Total: int64(len(nodes)), Limit: len(nodes), Offset: 0},
	})
}

// GetNode returns detailed metadata and live telemetry for one node.
func (h *Handler) GetNode(w http.ResponseWriter, r *http.Request) {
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
	wsRole, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	includeDisabled, err := h.canViewDisabledComputeBindings(r.Context(), wsRole, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, err := getNodeDTOForViewerFn(h, r.Context(), wsID, nodeID, includeDisabled)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	enrichNodeAvailableVersionByTarget(&dto, h.latestAvailableVersionsByTarget(r.Context()))
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) getNodeDTO(ctx context.Context, wsID, nodeID uuid.UUID) (NodeDTO, error) {
	return h.getNodeDTOWithVisibility(ctx, wsID, nodeID, true)
}

func (h *Handler) getNodeDTOWithVisibility(ctx context.Context, wsID, nodeID uuid.UUID, includeDisabled bool) (NodeDTO, error) {
	row := h.db.QueryRow(ctx, getNodeDTOSQL, nodeID, wsID, includeDisabled)
	dto, err := h.scanNodeDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return NodeDTO{}, httpx.NotFound("node not found")
		}
		return NodeDTO{}, err
	}
	return dto, nil
}

type updateNodeRequest struct {
	Name            *string  `json:"name"`
	NodeGroup       *string  `json:"node_group"`
	Tags            []string `json:"tags"`
	Note            *string  `json:"note"`
	AutoUpdate      *bool    `json:"auto_update"`
	AllowRemoteExec *bool    `json:"allow_remote_exec"`
	AllowTerminal   *bool    `json:"allow_terminal"`
	AllowFileManage *bool    `json:"allow_file_manage"`
}

// UpdateNode modifies metadata or capability flags for a node.
func (h *Handler) UpdateNode(w http.ResponseWriter, r *http.Request) {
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
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	existing, err := getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if existing.NodeKind == NodeKindCompute {
		if err := h.requireComputeLifecycleAdmin(r.Context(), p, "system admin privileges are required to update compute nodes"); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var req updateNodeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var tagsBytes []byte
	if req.Tags != nil {
		tagsBytes, _ = json.Marshal(req.Tags)
	}

	row := h.db.QueryRow(r.Context(), `
		UPDATE nodes SET
			name = COALESCE(NULLIF($2, ''), name),
			node_group = COALESCE(NULLIF($3, ''), node_group),
			tags = COALESCE($4::jsonb, tags),
			note = COALESCE($5, note),
			auto_update = COALESCE($6, auto_update),
			allow_remote_exec = COALESCE($7, allow_remote_exec),
			allow_terminal = COALESCE($8, allow_terminal),
			allow_file_manage = COALESCE($9, allow_file_manage),
			updated_at = NOW()
		WHERE id = $1
		RETURNING `+nodeSelectCols,
		nodeID,
		trimPtr(req.Name), trimPtr(req.NodeGroup), nullableJSON(tagsBytes), req.Note,
		req.AutoUpdate, req.AllowRemoteExec, req.AllowTerminal, req.AllowFileManage,
	)
	dto, err := h.scanNodeDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("node not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	// Push updated capability flags to connected agent immediately.
	if h.hub.IsOnline(nodeID) {
		_ = h.hub.sendMessage(nodeID, "config_sync", map[string]any{
			"auto_update":       dto.AutoUpdate,
			"allow_remote_exec": dto.AllowRemoteExec,
			"allow_terminal":    dto.AllowTerminal,
			"allow_file_manage": dto.AllowFileManage,
		})
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "node.update", dto.Name, map[string]any{
		"auto_update":       dto.AutoUpdate,
		"allow_remote_exec": dto.AllowRemoteExec,
		"allow_terminal":    dto.AllowTerminal,
		"allow_file_manage": dto.AllowFileManage,
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusOK, dto)
}

// RevokeNode immediately revokes node credentials and disconnects any active agent WebSocket.
func (h *Handler) RevokeNode(w http.ResponseWriter, r *http.Request) {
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
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	existing, err := getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if existing.NodeKind == NodeKindCompute {
		if err := h.requireComputeLifecycleAdmin(r.Context(), p, "system admin privileges are required to revoke compute nodes"); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var name string
	err = h.db.QueryRow(r.Context(), `
		UPDATE nodes SET status = 'revoked', updated_at = NOW()
		WHERE id = $1
		RETURNING name
	`, nodeID).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("node not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.hub.DisconnectNode(nodeID, "node revoked by administrator")
	h.hub.DeleteNodeCache(nodeID)
	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "node.revoke", name, nil, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "node.revoked", nodeID)

	w.WriteHeader(http.StatusNoContent)
}

// DeleteNode disconnects and permanently removes a node and its history from the workspace.
func (h *Handler) DeleteNode(w http.ResponseWriter, r *http.Request) {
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
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	existing, err := getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if existing.NodeKind == NodeKindCompute {
		if err := h.requireComputeLifecycleAdmin(r.Context(), p, "system admin privileges are required to delete compute nodes"); err != nil {
			httpx.WriteError(w, err)
			return
		}
		_, _ = h.db.Exec(r.Context(), `
			UPDATE compute_jobs
			SET node_name_snapshot = $2
			WHERE node_id = $1 AND node_name_snapshot = ''
		`, nodeID, existing.Name)
	}

	var name string
	err = h.db.QueryRow(r.Context(), `
		DELETE FROM nodes WHERE id = $1 RETURNING name
	`, nodeID).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("node not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.hub.DisconnectNode(nodeID, "node deleted by administrator")
	h.hub.DeleteNodeCache(nodeID)
	h.pruneAlertStateForNode(nodeID)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "node.delete", name, map[string]any{"node_id": nodeID.String()}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "node.deleted", nodeID)

	w.WriteHeader(http.StatusNoContent)
}

// GetNodeMetrics returns time-series telemetry samples for charts.
func (h *Handler) GetNodeMetrics(w http.ResponseWriter, r *http.Request) {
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
	wsRole, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	includeDisabled, err := h.canViewDisabledComputeBindings(r.Context(), wsRole, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Ensure node is accessible in workspace (via binding for compute nodes).
	if _, err := getNodeDTOForViewerFn(h, r.Context(), wsID, nodeID, includeDisabled); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rangeStr := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("range")))
	dur := time.Hour
	switch rangeStr {
	case "15m":
		dur = 15 * time.Minute
	case "1h", "":
		dur = time.Hour
	case "6h":
		dur = 6 * time.Hour
	case "24h":
		dur = 24 * time.Hour
	case "7d":
		dur = 7 * 24 * time.Hour
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_RANGE", "range must be one of 15m, 1h, 6h, 24h, 7d"))
		return
	}

	since := time.Now().UTC().Add(-dur)
	rows, err := h.db.Query(r.Context(), `
		SELECT recorded_at, cpu_percent, mem_percent, swap_percent, disk_percent,
		       load1, load5, load15, net_in_speed, net_out_speed, net_total_in, net_total_out,
		       disk_read_speed, disk_write_speed, tcp_conns, udp_conns, process_count, uptime_sec,
		       gpu_percent, gpu_mem_percent
		FROM node_metrics
		WHERE node_id = $1 AND recorded_at >= $2
		ORDER BY recorded_at ASC
		LIMIT 2000
	`, nodeID, since)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	points := make([]NodeMetricPointDTO, 0)
	for rows.Next() {
		var pt NodeMetricPointDTO
		if scanErr := rows.Scan(
			&pt.RecordedAt, &pt.CPUPercent, &pt.MemPercent, &pt.SwapPercent, &pt.DiskPercent,
			&pt.Load1, &pt.Load5, &pt.Load15, &pt.NetInSpeed, &pt.NetOutSpeed, &pt.NetTotalIn, &pt.NetTotalOut,
			&pt.DiskReadSpeed, &pt.DiskWriteSpeed, &pt.TCPConns, &pt.UDPConns, &pt.ProcessCount, &pt.UptimeSec,
			&pt.GPUPercent, &pt.GPUMemPercent,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		points = append(points, pt)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, points)
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}

func nullableJSON(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}

// escapeILIKE escapes \, %, and _ so user filter inputs are matched literally under ESCAPE '\'.
func escapeILIKE(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
