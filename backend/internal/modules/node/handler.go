package node

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/jackc/pgx/v5"
)

// Handler serves all master-side sub-node management APIs and agent endpoints.
type Handler struct {
	db             *db.Manager
	redis          *redisx.Client
	broker         *realtime.Broker
	hub            *Hub
	releasesDir    string
	maxBinaryBytes int64
	signingSecret  string
	publicURL      string
	allowedOrigins []string
	requireHTTPS   bool
	otaSvc         *ota.Service

	// Alert engine state and hooks wired by alerts.go / monitors.go
	alertStateMu sync.Mutex
	alertState   map[string]*alertRuntimeState

	onTelemetry func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string, snap TelemetrySnapshot)
	onOffline   func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string)
	onOnline    func(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string)
}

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
		allowedOrigins: opts.AllowedOrigins,
		requireHTTPS:   opts.RequireHTTPS,
		alertState:     make(map[string]*alertRuntimeState),
	}
	h.onTelemetry = h.evaluateTelemetryAlerts
	h.onOffline = h.evaluateOfflineAlert
	h.onOnline = h.resolveOfflineAlert
	return h
}

func (h *Handler) Hub() *Hub {
	return h.hub
}

// WithOTA attaches the sub-node agent OTA service to the handler.
func (h *Handler) WithOTA(svc *ota.Service) *Handler {
	h.otaSvc = svc
	return h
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
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto == "https" || proto == "http" {
		scheme = proto
	} else if r.TLS != nil {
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
	var tagsRaw, ipsRaw, metricsRaw []byte
	err := rows.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.AuthCodeID, &dto.Name, &dto.NodeGroup,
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

func (h *Handler) localLatestVersionsByArch(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if h.db == nil || h.db.ActivePool() == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT ON (arch) arch, version
		FROM node_releases
		WHERE os = 'linux'
		ORDER BY arch, is_latest DESC, created_at DESC
	`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var arch, version string
		if rows.Scan(&arch, &version) == nil {
			norm := normalizeNodeArch(arch)
			out[norm] = strings.TrimSpace(version)
		}
	}
	return out
}

func (h *Handler) latestAvailableVersionsByArch(ctx context.Context) map[string]string {
	latest := h.localLatestVersionsByArch(ctx)
	if h.otaSvc != nil {
		for _, arch := range []string{"amd64", "arm64"} {
			remoteVer := h.otaSvc.CachedRemoteVersionForArch(arch)
			if remoteVer == "" {
				continue
			}
			localVer := latest[arch]
			if localVer == "" || ota.IsNewer(remoteVer, localVer) {
				latest[arch] = remoteVer
			}
		}
	}
	return latest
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

const nodeSelectCols = `
	id, workspace_id, auth_code_id, name, node_group,
	tags, note, machine_id, status,
	auto_update, allow_remote_exec, allow_terminal, allow_file_manage,
	hostname, os_name, os_version, kernel_version,
	arch, platform, virtualization,
	cpu_model, cpu_cores, mem_total_bytes, swap_total_bytes, disk_total_bytes,
	ip_addresses, public_ip, agent_version,
	latest_metrics, net_total_in, net_total_out,
	last_seen_at, enrolled_at, created_at, updated_at
`

// ListNodes returns all managed nodes in a workspace along with summary KPIs.
func (h *Handler) ListNodes(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	groupFilter := strings.TrimSpace(r.URL.Query().Get("group"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	search := escapeILIKE(strings.TrimSpace(r.URL.Query().Get("q")))

	rows, err := h.db.Query(r.Context(), `
		SELECT `+nodeSelectCols+`
		FROM nodes
		WHERE workspace_id = $1
		  AND ($2 = '' OR node_group = $2)
		  AND ($3 = '' OR status = $3)
		  AND ($4 = '' OR name ILIKE '%' || $4 || '%' ESCAPE '\' OR hostname ILIKE '%' || $4 || '%' ESCAPE '\' OR public_ip ILIKE '%' || $4 || '%' ESCAPE '\')
		ORDER BY status = 'online' DESC, name ASC, created_at DESC
	`, wsID, groupFilter, statusFilter, search)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	nodes := make([]NodeDTO, 0)
	var summary FleetSummaryDTO
	var cpuSum, memSum float64
	var metricNodes int

	latestByArch := h.latestAvailableVersionsByArch(r.Context())
	summary.LatestAgentVersion = newestVersionFromMap(latestByArch)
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
		enrichNodeAvailableVersion(&dto, latestByArch)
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
		SELECT COUNT(*) FROM node_alert_events WHERE workspace_id = $1 AND status = 'firing'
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, err := h.getNodeDTO(r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	enrichNodeAvailableVersion(&dto, h.latestAvailableVersionsByArch(r.Context()))
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) getNodeDTO(ctx context.Context, wsID, nodeID uuid.UUID) (NodeDTO, error) {
	row := h.db.QueryRow(ctx, `
		SELECT `+nodeSelectCols+`
		FROM nodes
		WHERE id = $1 AND workspace_id = $2
	`, nodeID, wsID)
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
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
			name = COALESCE(NULLIF($3, ''), name),
			node_group = COALESCE(NULLIF($4, ''), node_group),
			tags = COALESCE($5::jsonb, tags),
			note = COALESCE($6, note),
			auto_update = COALESCE($7, auto_update),
			allow_remote_exec = COALESCE($8, allow_remote_exec),
			allow_terminal = COALESCE($9, allow_terminal),
			allow_file_manage = COALESCE($10, allow_file_manage),
			updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING `+nodeSelectCols,
		nodeID, wsID,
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
		_ = h.hub.SendEnvelope(nodeID, "config_sync", map[string]any{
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name string
	err = h.db.QueryRow(r.Context(), `
		UPDATE nodes SET status = 'revoked', updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING name
	`, nodeID, wsID).Scan(&name)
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name string
	err = h.db.QueryRow(r.Context(), `
		DELETE FROM nodes WHERE id = $1 AND workspace_id = $2 RETURNING name
	`, nodeID, wsID).Scan(&name)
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Ensure node belongs to workspace.
	var exists bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM nodes WHERE id = $1 AND workspace_id = $2)`, nodeID, wsID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("node not found"))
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
		       disk_read_speed, disk_write_speed, tcp_conns, udp_conns, process_count, uptime_sec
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
