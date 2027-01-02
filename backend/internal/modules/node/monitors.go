package node

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

func (h *Handler) fetchMonitorsForNode(ctx context.Context, wsID, nodeID uuid.UUID) ([]MonitorSpec, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, name, monitor_type, target, interval_sec, timeout_sec, target_node_ids
		FROM node_monitors
		WHERE workspace_id = $1 AND enabled = TRUE
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	specs := make([]MonitorSpec, 0)
	for rows.Next() {
		var sp MonitorSpec
		var rawTargets []byte
		if scanErr := rows.Scan(&sp.ID, &sp.Name, &sp.MonitorType, &sp.Target, &sp.IntervalSec, &sp.TimeoutSec, &rawTargets); scanErr != nil {
			return nil, scanErr
		}
		var targets []uuid.UUID
		if len(rawTargets) > 0 {
			_ = json.Unmarshal(rawTargets, &targets)
		}
		if len(targets) > 0 && !containsUUID(targets, nodeID) {
			continue
		}
		specs = append(specs, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return specs, nil
}

func (h *Handler) loadMonitorsForNode(ctx context.Context, wsID, nodeID uuid.UUID) []MonitorSpec {
	specs, err := h.fetchMonitorsForNode(ctx, wsID, nodeID)
	if err != nil {
		slog.Warn("failed to load monitors for node", "ws_id", wsID, "node_id", nodeID, "err", err)
		return []MonitorSpec{}
	}
	return specs
}

func (h *Handler) syncMonitorsToWorkspace(ctx context.Context, wsID uuid.UUID) {
	for _, nid := range h.hub.OnlineGatewayNodeIDs(wsID) {
		specs, err := h.fetchMonitorsForNode(ctx, wsID, nid)
		if err != nil {
			slog.Warn("skipping monitor sync due to DB error", "ws_id", wsID, "node_id", nid, "err", err)
			continue
		}
		_ = h.hub.sendMessage(nid, "monitors_sync", map[string]any{"monitors": specs})
	}
}

func (h *Handler) handleMonitorResult(ctx context.Context, a nodeRowAuth, mr MonitorResultPayload) {
	checkedAt := clampAgentTimestamp(mr.CheckedAt, time.Now().UTC())
	// Verify monitor belongs to node's workspace, is enabled, and targets this node.
	var enabled bool
	var rawTargets []byte
	if err := h.db.QueryRow(ctx, `
		SELECT enabled, target_node_ids
		FROM node_monitors
		WHERE id = $1 AND workspace_id = $2
	`, mr.MonitorID, a.WorkspaceID).Scan(&enabled, &rawTargets); err != nil || !enabled {
		return
	}
	var targets []uuid.UUID
	if len(rawTargets) > 0 {
		_ = json.Unmarshal(rawTargets, &targets)
	}
	if len(targets) > 0 && !containsUUID(targets, a.ID) {
		return
	}
	_, err := h.db.Exec(ctx, `
		INSERT INTO node_monitor_results (monitor_id, node_id, success, latency_ms, status_code, error_msg, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, mr.MonitorID, a.ID, mr.Success, mr.LatencyMS, mr.StatusCode, truncate(mr.ErrorMsg, 500), checkedAt)
	if err != nil {
		slog.Warn("failed to insert monitor result", "monitor_id", mr.MonitorID, "node_id", a.ID, "err", err)
	}
}

type monitorUpsertRequest struct {
	Name          string      `json:"name"`
	MonitorType   string      `json:"monitor_type"` // tcp, http
	Target        string      `json:"target"`
	IntervalSec   int         `json:"interval_sec"`
	TimeoutSec    int         `json:"timeout_sec"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	Enabled       *bool       `json:"enabled"`
}

func (h *Handler) ListMonitors(w http.ResponseWriter, r *http.Request) {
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

	rows, err := h.db.Query(r.Context(), `
		SELECT m.id, m.workspace_id, m.name, m.monitor_type, m.target, m.interval_sec, m.timeout_sec,
		       m.target_node_ids, m.enabled, m.created_by, m.created_at, m.updated_at,
		       COALESCE(stats.uptime_pct, 0), COALESCE(stats.avg_latency, 0),
		       last_r.success, last_r.checked_at
		FROM node_monitors m
		LEFT JOIN LATERAL (
			SELECT
				ROUND(100.0 * COUNT(*) FILTER (WHERE success) / NULLIF(COUNT(*), 0), 2)::double precision AS uptime_pct,
				COALESCE(AVG(latency_ms) FILTER (WHERE success), 0)::double precision AS avg_latency
			FROM node_monitor_results
			WHERE monitor_id = m.id AND checked_at >= NOW() - INTERVAL '24 hours'
		) stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT success, checked_at FROM node_monitor_results
			WHERE monitor_id = m.id
			ORDER BY checked_at DESC LIMIT 1
		) last_r ON TRUE
		WHERE m.workspace_id = $1
		ORDER BY m.created_at DESC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeMonitorDTO, 0)
	for rows.Next() {
		var dto NodeMonitorDTO
		var rawIDs []byte
		if scanErr := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.MonitorType, &dto.Target,
			&dto.IntervalSec, &dto.TimeoutSec, &rawIDs, &dto.Enabled,
			&dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
			&dto.UptimePct24h, &dto.AvgLatencyMS, &dto.LastSuccess, &dto.LastCheckedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if len(rawIDs) > 0 {
			_ = json.Unmarshal(rawIDs, &dto.TargetNodeIDs)
		}
		if dto.TargetNodeIDs == nil {
			dto.TargetNodeIDs = []uuid.UUID{}
		}
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, int64(len(list)), len(list), 0)
}

var (
	linkLocalV4Prefix = netip.MustParsePrefix("169.254.0.0/16")
	linkLocalV6Prefix = netip.MustParsePrefix("fe80::/10")
	awsIMDSV6Addr     = netip.MustParseAddr("fd00:ec2::254")

	resolveMonitorHostFn = resolveAndValidateWebhookHost
)

func isBlockedIMDSHost(rawHost string) bool {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if host == "" {
		return false
	}
	if host == "metadata.google.internal" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	// Strip IPv6 zone ID (e.g. fe80::1%eth0) before parsing.
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return linkLocalV4Prefix.Contains(addr) || linkLocalV6Prefix.Contains(addr) || addr == awsIMDSV6Addr || isBlockedWebhookAddr(addr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := resolveMonitorHostFn(ctx, host)
	return err != nil
}

func validateMonitorTarget(monitorType, target string) error {
	if monitorType == "http" {
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return httpx.BadRequest("INVALID_TARGET", "http monitor target must start with http:// or https://")
		}
		if isBlockedIMDSHost(u.Hostname()) {
			return httpx.BadRequest("INVALID_TARGET", "private, loopback, or metadata endpoints are not allowed as monitor targets")
		}
		return nil
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil || strings.TrimSpace(host) == "" {
		return httpx.BadRequest("INVALID_TARGET", "tcp monitor target must be in host:port format")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return httpx.BadRequest("INVALID_TARGET", "tcp monitor target port must be between 1 and 65535")
	}
	if isBlockedIMDSHost(host) {
		return httpx.BadRequest("INVALID_TARGET", "private, loopback, or metadata endpoints are not allowed as monitor targets")
	}
	return nil
}

func (h *Handler) CreateMonitor(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req monitorUpsertRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.MonitorType = strings.ToLower(strings.TrimSpace(req.MonitorType))
	req.Target = strings.TrimSpace(req.Target)
	if req.Name == "" || req.Target == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_MONITOR", "name and target are required"))
		return
	}
	if req.MonitorType != "tcp" && req.MonitorType != "http" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TYPE", "monitor_type must be 'tcp' or 'http'"))
		return
	}
	if err := validateMonitorTarget(req.MonitorType, req.Target); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.IntervalSec <= 0 {
		req.IntervalSec = 60
	} else if req.IntervalSec < 5 {
		req.IntervalSec = 5
	} else if req.IntervalSec > 3600 {
		req.IntervalSec = 3600
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 5
	} else if req.TimeoutSec > 60 {
		req.TimeoutSec = 60
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if err := h.ensureGatewayTargetNodes(r.Context(), wsID, req.TargetNodeIDs); err != nil {
		httpx.WriteError(w, err)
		return
	}
	idsBytes, _ := json.Marshal(req.TargetNodeIDs)
	if len(idsBytes) == 0 || string(idsBytes) == "null" {
		idsBytes = []byte("[]")
	}

	var dto NodeMonitorDTO
	var rawIDs []byte
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO node_monitors (id, workspace_id, name, monitor_type, target, interval_sec, timeout_sec, target_node_ids, enabled, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, workspace_id, name, monitor_type, target, interval_sec, timeout_sec, target_node_ids, enabled, created_by, created_at, updated_at
	`, id.New(), wsID, req.Name, req.MonitorType, req.Target, req.IntervalSec, req.TimeoutSec, idsBytes, enabled, p.UserID).Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.MonitorType, &dto.Target,
		&dto.IntervalSec, &dto.TimeoutSec, &rawIDs, &dto.Enabled,
		&dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(rawIDs) > 0 {
		_ = json.Unmarshal(rawIDs, &dto.TargetNodeIDs)
	}
	if dto.TargetNodeIDs == nil {
		dto.TargetNodeIDs = []uuid.UUID{}
	}

	h.syncMonitorsToWorkspace(r.Context(), wsID)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "monitor.create", dto.Name, map[string]any{"type": dto.MonitorType, "target": dto.Target}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusCreated, dto)
}

func (h *Handler) DeleteMonitor(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	monID, err := httpx.ParseUUIDParam(r, "monitorId")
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
	err = h.db.QueryRow(r.Context(), `DELETE FROM node_monitors WHERE id = $1 AND workspace_id = $2 RETURNING name`, monID, wsID).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("monitor not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	h.syncMonitorsToWorkspace(r.Context(), wsID)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "monitor.delete", name, nil, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) GetMonitorResults(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	monID, err := httpx.ParseUUIDParam(r, "monitorId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM node_monitors WHERE id = $1 AND workspace_id = $2)`, monID, wsID).Scan(&exists); err != nil || !exists {
		httpx.WriteError(w, httpx.NotFound("monitor not found"))
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT mr.id, mr.monitor_id, mr.node_id, COALESCE(n.name, ''),
		       mr.success, mr.latency_ms, mr.status_code, mr.error_msg, mr.checked_at
		FROM node_monitor_results mr
		LEFT JOIN nodes n ON n.id = mr.node_id
		WHERE mr.monitor_id = $1
		ORDER BY mr.checked_at DESC
		LIMIT 200
	`, monID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	results := make([]NodeMonitorResultDTO, 0)
	for rows.Next() {
		var it NodeMonitorResultDTO
		if scanErr := rows.Scan(&it.ID, &it.MonitorID, &it.NodeID, &it.NodeName, &it.Success, &it.LatencyMS, &it.StatusCode, &it.ErrorMsg, &it.CheckedAt); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		results = append(results, it)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, results)
}

func containsUUID(list []uuid.UUID, target uuid.UUID) bool {
	for _, id := range list {
		if id == target {
			return true
		}
	}
	return false
}
