package node

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/alertroute"
	"github.com/jackc/pgx/v5"
)

type alertRuntimeState struct {
	ruleID      uuid.UUID
	nodeID      uuid.UUID
	metric      string
	firingSince time.Time
	lastFiredAt time.Time
	isFiring    bool
}

func (h *Handler) pruneAlertStateForRule(ruleID uuid.UUID) {
	h.alertStateMu.Lock()
	defer h.alertStateMu.Unlock()
	for k, st := range h.alertState {
		if st.ruleID == ruleID {
			delete(h.alertState, k)
		}
	}
}

func (h *Handler) pruneAlertStateForNode(nodeID uuid.UUID) {
	h.alertStateMu.Lock()
	defer h.alertStateMu.Unlock()
	for k, st := range h.alertState {
		if st.nodeID == nodeID {
			delete(h.alertState, k)
		}
	}
}

func (h *Handler) shouldFireOfflineAlert(rl NodeAlertRuleDTO, nodeID uuid.UUID, now time.Time) bool {
	key := rl.ID.String() + ":" + nodeID.String()
	h.alertStateMu.Lock()
	defer h.alertStateMu.Unlock()
	st, exists := h.alertState[key]
	if !exists {
		st = &alertRuntimeState{ruleID: rl.ID, nodeID: nodeID, metric: rl.Metric}
		h.alertState[key] = st
	}
	if st.isFiring {
		return false
	}
	cooldown := time.Duration(rl.CooldownSec) * time.Second
	if !st.lastFiredAt.IsZero() && cooldown > 0 && now.Sub(st.lastFiredAt) < cooldown {
		return false
	}
	st.isFiring = true
	st.lastFiredAt = now
	return true
}

func (h *Handler) markOfflineAlertResolved(nodeID uuid.UUID) {
	h.alertStateMu.Lock()
	defer h.alertStateMu.Unlock()
	for _, st := range h.alertState {
		if st.nodeID == nodeID && st.metric == "offline" {
			st.isFiring = false
			st.firingSince = time.Time{}
		}
	}
}

func evaluateCondition(value float64, operator string, threshold float64) bool {
	switch operator {
	case "gt":
		return value > threshold
	case "lt":
		return value < threshold
	case "eq":
		return value == threshold
	default:
		return false
	}
}

func metricValue(metric string, snap TelemetrySnapshot) (float64, bool) {
	switch metric {
	case "cpu":
		return snap.CPUPercent, true
	case "memory":
		return snap.MemPercent, true
	case "disk":
		return snap.DiskPercent, true
	case "load1":
		return snap.Load1, true
	case "net_traffic":
		return float64(snap.NetTotalIn + snap.NetTotalOut), true
	default:
		return 0, false
	}
}

func (h *Handler) evaluateTelemetryAlerts(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string, snap TelemetrySnapshot) {
	rows, err := h.db.Query(ctx, `
		SELECT id, name, metric, operator, threshold, duration_sec, cooldown_sec, target_node_ids, webhook_url
		FROM node_alert_rules
		WHERE workspace_id = $1 AND enabled = TRUE AND metric != 'offline'
	`, wsID)
	if err != nil {
		return
	}
	var rules []NodeAlertRuleDTO
	for rows.Next() {
		var rl NodeAlertRuleDTO
		var rawIDs []byte
		if scanErr := rows.Scan(&rl.ID, &rl.Name, &rl.Metric, &rl.Operator, &rl.Threshold, &rl.DurationSec, &rl.CooldownSec, &rawIDs, &rl.WebhookURL); scanErr != nil {
			continue
		}
		if len(rawIDs) > 0 {
			_ = json.Unmarshal(rawIDs, &rl.TargetNodeIDs)
		}
		rules = append(rules, rl)
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("telemetry alert rules iteration failed", "ws_id", wsID, "err", rErr)
	}
	rows.Close()

	now := time.Now().UTC()
	for _, rl := range rules {
		if len(rl.TargetNodeIDs) > 0 && !containsUUID(rl.TargetNodeIDs, nodeID) {
			continue
		}
		val, ok := metricValue(rl.Metric, snap)
		if !ok {
			continue
		}
		matched := evaluateCondition(val, rl.Operator, rl.Threshold)
		key := rl.ID.String() + ":" + nodeID.String()

		h.alertStateMu.Lock()
		st, exists := h.alertState[key]
		if !exists {
			st = &alertRuntimeState{ruleID: rl.ID, nodeID: nodeID, metric: rl.Metric}
			h.alertState[key] = st
		}

		var shouldFire, shouldResolve bool
		if matched {
			if st.firingSince.IsZero() {
				st.firingSince = now
			}
			sustained := now.Sub(st.firingSince) >= time.Duration(rl.DurationSec)*time.Second
			cooled := st.lastFiredAt.IsZero() || now.Sub(st.lastFiredAt) >= time.Duration(rl.CooldownSec)*time.Second
			if sustained && !st.isFiring && cooled {
				st.isFiring = true
				st.lastFiredAt = now
				shouldFire = true
			}
		} else {
			st.firingSince = time.Time{}
			if st.isFiring {
				st.isFiring = false
				shouldResolve = true
			}
		}
		h.alertStateMu.Unlock()

		if shouldFire {
			msg := fmt.Sprintf("Node %s triggered alert '%s': %s is %.2f (threshold %s %.2f)", nodeName, rl.Name, rl.Metric, val, rl.Operator, rl.Threshold)
			h.fireAlertEvent(ctx, wsID, rl, nodeID, "warning", val, msg)
		} else if shouldResolve {
			h.resolveAlertEvent(ctx, rl.ID, nodeID)
		}
	}
}

func (h *Handler) evaluateOfflineAlert(ctx context.Context, wsID, nodeID uuid.UUID, nodeName string) {
	rows, err := h.db.Query(ctx, `
		SELECT id, name, metric, operator, threshold, duration_sec, cooldown_sec, target_node_ids, webhook_url
		FROM node_alert_rules
		WHERE workspace_id = $1 AND enabled = TRUE AND metric = 'offline'
	`, wsID)
	if err != nil {
		return
	}
	var rules []NodeAlertRuleDTO
	for rows.Next() {
		var rl NodeAlertRuleDTO
		var rawIDs []byte
		if rows.Scan(&rl.ID, &rl.Name, &rl.Metric, &rl.Operator, &rl.Threshold, &rl.DurationSec, &rl.CooldownSec, &rawIDs, &rl.WebhookURL) == nil {
			if len(rawIDs) > 0 {
				_ = json.Unmarshal(rawIDs, &rl.TargetNodeIDs)
			}
			rules = append(rules, rl)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		slog.Warn("offline alert rules iteration failed", "ws_id", wsID, "err", rErr)
	}
	rows.Close()

	now := time.Now().UTC()
	for _, rl := range rules {
		if len(rl.TargetNodeIDs) > 0 && !containsUUID(rl.TargetNodeIDs, nodeID) {
			continue
		}
		if !h.shouldFireOfflineAlert(rl, nodeID, now) {
			continue
		}
		msg := fmt.Sprintf("Node %s went offline (rule: %s)", nodeName, rl.Name)
		h.fireAlertEvent(ctx, wsID, rl, nodeID, "critical", 1, msg)
	}
}

func (h *Handler) resolveOfflineAlert(ctx context.Context, wsID, nodeID uuid.UUID, _ string) {
	h.markOfflineAlertResolved(nodeID)
	_, _ = h.db.Exec(ctx, `
		UPDATE node_alert_events SET status = 'resolved', resolved_at = NOW()
		WHERE workspace_id = $1 AND node_id = $2 AND metric = 'offline' AND status = 'firing'
	`, wsID, nodeID)
}

func (h *Handler) fireAlertEvent(ctx context.Context, wsID uuid.UUID, rl NodeAlertRuleDTO, nodeID uuid.UUID, severity string, current float64, msg string) {
	evID := id.New()
	_, err := h.db.Exec(ctx, `
		INSERT INTO node_alert_events (id, workspace_id, rule_id, node_id, severity, status, metric, current_value, threshold, message)
		VALUES ($1, $2, $3, $4, $5, 'firing', $6, $7, $8, $9)
	`, evID, wsID, rl.ID, nodeID, severity, rl.Metric, current, rl.Threshold, msg)
	if err != nil {
		slog.Warn("failed to insert alert event", "rule_id", rl.ID, "err", err)
		return
	}
	h.publishEvent(ctx, wsID, "node.alert", nodeID)

	go func() {
		routeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, rErr := alertroute.RouteEvent(routeCtx, h.db, h.broker, alertroute.AlertEvent{
			WorkspaceID: wsID,
			SourceType:  "node_alert",
			Severity:    severity,
			NodeID:      &nodeID,
			EntityType:  "alert_event",
			EntityID:    &evID,
			Title:       rl.Name,
			Description: msg,
		}); rErr != nil {
			slog.Warn("alert route dispatch failed", "event_id", evID, "err", rErr)
		}
	}()

	if strings.TrimSpace(rl.WebhookURL) != "" {
		go h.dispatchAlertWebhook(wsID, rl.WebhookURL, map[string]any{
			"event_id":      evID.String(),
			"rule_id":       rl.ID.String(),
			"rule_name":     rl.Name,
			"node_id":       nodeID.String(),
			"severity":      severity,
			"metric":        rl.Metric,
			"current_value": current,
			"threshold":     rl.Threshold,
			"message":       msg,
			"triggered_at":  time.Now().UTC(),
		})
	}
}

func (h *Handler) resolveAlertEvent(ctx context.Context, ruleID, nodeID uuid.UUID) {
	_, _ = h.db.Exec(ctx, `
		UPDATE node_alert_events SET status = 'resolved', resolved_at = NOW()
		WHERE rule_id = $1 AND node_id = $2 AND status = 'firing'
	`, ruleID, nodeID)
}

var blockedWebhookPrefixes = func() []netip.Prefix {
	cidrs := []string{
		// IPv4 IANA special-purpose / non-global ranges
		"0.0.0.0/8",       // "This network" (RFC 1122)
		"10.0.0.0/8",      // Private-use (RFC 1918)
		"100.64.0.0/10",   // Shared Address Space / CGNAT (RFC 6598, cloud metadata 100.100.100.200)
		"127.0.0.0/8",     // Loopback (RFC 1122)
		"169.254.0.0/16",  // Link-local / cloud metadata (RFC 3927)
		"172.16.0.0/12",   // Private-use (RFC 1918)
		"192.0.0.0/24",    // IETF Protocol Assignments (RFC 6890)
		"192.0.2.0/24",    // TEST-NET-1 (RFC 5737)
		"192.88.99.0/24",  // 6to4 Relay Anycast (deprecated, RFC 7526)
		"192.168.0.0/16",  // Private-use (RFC 1918)
		"198.18.0.0/15",   // Benchmarking (RFC 2544)
		"198.51.100.0/24", // TEST-NET-2 (RFC 5737)
		"203.0.113.0/24",  // TEST-NET-3 (RFC 5737)
		"224.0.0.0/4",     // Multicast (RFC 5771)
		"240.0.0.0/4",     // Reserved / Broadcast 255.255.255.255 (RFC 1112)
		// IPv6 IANA special-purpose / tunneling / non-global ranges
		"::/96",           // Unspecified, loopback ::1, deprecated IPv4-compatible
		"::ffff:0:0/96",   // IPv4-mapped IPv6
		"::ffff:0:0:0/96", // IPv4-translated (RFC 2765)
		"64:ff9b::/96",    // NAT64 well-known prefix (RFC 6052)
		"64:ff9b:1::/48",  // NAT64 local-use (RFC 8215)
		"100::/64",        // Discard-Only (RFC 6666)
		"2001::/32",       // Teredo tunneling (RFC 4380)
		"2001:2::/48",     // Benchmarking (RFC 5180)
		"2001:10::/28",    // ORCHID (deprecated)
		"2001:20::/28",    // ORCHIDv2 (RFC 7343)
		"2001:db8::/32",   // Documentation (RFC 3849)
		"2002::/16",       // 6to4 tunneling (RFC 3056)
		"fc00::/7",        // Unique-Local (RFC 4193)
		"fe80::/10",       // Link-local unicast (RFC 4291)
		"fec0::/10",       // Deprecated site-local
		"ff00::/8",        // Multicast (RFC 4291)
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}()

// isBlockedWebhookAddr returns true for any invalid, zoned, private, loopback,
// link-local, CGNAT, multicast, tunneling, documentation, or otherwise non-global IP.
func isBlockedWebhookAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, p := range blockedWebhookPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveAndValidateWebhookHost(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("webhook hostname is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedWebhookAddr(addr) {
			return nil, fmt.Errorf("webhook target IP %s is blocked by SSRF policy", addr)
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		if err == nil {
			err = errors.New("no IP addresses resolved")
		}
		return nil, err
	}
	safe := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if isBlockedWebhookAddr(a) {
			return nil, fmt.Errorf("webhook target %q resolved to blocked IP %s", host, a)
		}
		safe = append(safe, a.Unmap())
	}
	return safe, nil
}

// isBlockedWebhookURL rejects non-http(s) schemes and any private/reserved/non-global IPs to prevent SSRF.
func isBlockedWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = resolveAndValidateWebhookHost(ctx, u.Hostname())
	return err != nil
}

// newSafeWebhookTransport pins each outbound connection to the exact validated IP
// resolved inside DialContext, eliminating DNS rebinding TOCTOU races.
func newSafeWebhookTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: -1,
	}
	return &http.Transport{
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			safeAddrs, err := resolveAndValidateWebhookHost(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, a := range safeAddrs {
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		},
	}
}

// deriveAlertWebhookKey domain-separates the instance signing secret per workspace
// so external webhook receivers never see raw HMACs under the root secret.
func deriveAlertWebhookKey(signingSecret string, wsID uuid.UUID) []byte {
	mac := hmac.New(sha256.New, []byte(signingSecret))
	mac.Write([]byte("infoflow:alert-webhook:v1:" + wsID.String()))
	return mac.Sum(nil)
}

func signAlertWebhookBody(signingSecret string, wsID uuid.UUID, body []byte) string {
	mac := hmac.New(sha256.New, deriveAlertWebhookKey(signingSecret, wsID))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newAlertWebhookClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout:   8 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (h *Handler) dispatchAlertWebhook(wsID uuid.UUID, targetURL string, payload map[string]any) {
	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		slog.Warn("blocked alert webhook URL (invalid scheme/host)", "url", targetURL)
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if h.signingSecret != "" {
		req.Header.Set("X-InfoFlow-Signature", signAlertWebhookBody(h.signingSecret, wsID, body))
	}
	client := newAlertWebhookClient(newSafeWebhookTransport())
	resp, err := client.Do(req)
	if err != nil {
		slog.Warn("alert webhook delivery failed", "url", targetURL, "err", err)
		return
	}
	_ = resp.Body.Close()
}

type alertRuleUpsertRequest struct {
	Name          string      `json:"name"`
	Metric        string      `json:"metric"`
	Operator      string      `json:"operator"`
	Threshold     float64     `json:"threshold"`
	DurationSec   int         `json:"duration_sec"`
	CooldownSec   int         `json:"cooldown_sec"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	WebhookURL    string      `json:"webhook_url"`
	Enabled       *bool       `json:"enabled"`
}

func (h *Handler) ListAlertRules(w http.ResponseWriter, r *http.Request) {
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
		SELECT id, workspace_id, name, metric, operator, threshold, duration_sec, cooldown_sec,
		       target_node_ids, webhook_url, enabled, created_by, created_at, updated_at
		FROM node_alert_rules
		WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeAlertRuleDTO, 0)
	for rows.Next() {
		var dto NodeAlertRuleDTO
		var rawIDs []byte
		if scanErr := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.Metric, &dto.Operator,
			&dto.Threshold, &dto.DurationSec, &dto.CooldownSec, &rawIDs,
			&dto.WebhookURL, &dto.Enabled, &dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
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

func (h *Handler) CreateAlertRule(w http.ResponseWriter, r *http.Request) {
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

	var req alertRuleUpsertRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Metric = strings.ToLower(strings.TrimSpace(req.Metric))
	req.Operator = strings.ToLower(strings.TrimSpace(req.Operator))
	req.WebhookURL = strings.TrimSpace(req.WebhookURL)
	if req.Name == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_RULE", "name is required"))
		return
	}
	switch req.Metric {
	case "offline", "cpu", "memory", "disk", "load1", "net_traffic":
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_METRIC", "metric must be offline, cpu, memory, disk, load1, or net_traffic"))
		return
	}
	if req.Operator == "" {
		req.Operator = "gt"
	}
	if req.Operator != "gt" && req.Operator != "lt" && req.Operator != "eq" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_OPERATOR", "operator must be gt, lt, or eq"))
		return
	}
	if req.WebhookURL != "" {
		if isBlockedWebhookURL(req.WebhookURL) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_WEBHOOK", "webhook_url must be a valid public http(s) URL"))
			return
		}
	}
	if req.DurationSec < 0 || req.DurationSec > 86400 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DURATION", "duration_sec must be between 0 and 86400"))
		return
	}
	if req.CooldownSec < 0 || req.CooldownSec > 86400 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_COOLDOWN", "cooldown_sec must be between 0 and 86400"))
		return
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

	var dto NodeAlertRuleDTO
	var rawIDs []byte
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO node_alert_rules (id, workspace_id, name, metric, operator, threshold, duration_sec, cooldown_sec, target_node_ids, webhook_url, enabled, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, workspace_id, name, metric, operator, threshold, duration_sec, cooldown_sec, target_node_ids, webhook_url, enabled, created_by, created_at, updated_at
	`, id.New(), wsID, req.Name, req.Metric, req.Operator, req.Threshold, req.DurationSec, req.CooldownSec, idsBytes, req.WebhookURL, enabled, p.UserID).Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.Metric, &dto.Operator,
		&dto.Threshold, &dto.DurationSec, &dto.CooldownSec, &rawIDs,
		&dto.WebhookURL, &dto.Enabled, &dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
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
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "alert_rule.create", dto.Name, map[string]any{"metric": dto.Metric, "threshold": dto.Threshold}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusCreated, dto)
}

func (h *Handler) DeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM node_alert_rules WHERE id = $1 AND workspace_id = $2`, ruleID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("alert rule not found"))
		return
	}
	h.pruneAlertStateForRule(ruleID)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "alert_rule.delete", ruleID.String(), nil, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListAlertEvents(w http.ResponseWriter, r *http.Request) {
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
	limit, offset := httpx.ParsePagination(r, 50, 200)
	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM node_alert_events e
		LEFT JOIN nodes n ON n.id = e.node_id
		WHERE e.workspace_id = $1 AND (n.id IS NULL OR n.node_kind = 'gateway')
	`, wsID).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT e.id, e.workspace_id, e.rule_id, e.node_id, COALESCE(n.name, ''),
		       e.severity, e.status, e.metric, e.current_value, e.threshold,
		       e.message, e.triggered_at, e.resolved_at
		FROM node_alert_events e
		LEFT JOIN nodes n ON n.id = e.node_id
		WHERE e.workspace_id = $1 AND (n.id IS NULL OR n.node_kind = 'gateway')
		ORDER BY e.status = 'firing' DESC, e.triggered_at DESC
		LIMIT $2 OFFSET $3
	`, wsID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeAlertEventDTO, 0)
	for rows.Next() {
		var it NodeAlertEventDTO
		if scanErr := rows.Scan(
			&it.ID, &it.WorkspaceID, &it.RuleID, &it.NodeID, &it.NodeName,
			&it.Severity, &it.Status, &it.Metric, &it.CurrentValue, &it.Threshold,
			&it.Message, &it.TriggeredAt, &it.ResolvedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		list = append(list, it)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, total, limit, offset)
}

func (h *Handler) ResolveAlertEvent(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	evID, err := httpx.ParseUUIDParam(r, "eventId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	err = h.db.QueryRow(r.Context(), `
		UPDATE node_alert_events SET status = 'resolved', resolved_at = COALESCE(resolved_at, NOW())
		WHERE id = $1 AND workspace_id = $2
		RETURNING id
	`, evID, wsID).Scan(&evID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("alert event not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
