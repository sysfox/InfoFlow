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
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

type alertRuntimeState struct {
	firingSince time.Time
	lastFiredAt time.Time
	isFiring    bool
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
			st = &alertRuntimeState{}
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
	rows.Close()

	for _, rl := range rules {
		if len(rl.TargetNodeIDs) > 0 && !containsUUID(rl.TargetNodeIDs, nodeID) {
			continue
		}
		msg := fmt.Sprintf("Node %s went offline (rule: %s)", nodeName, rl.Name)
		h.fireAlertEvent(ctx, wsID, rl, nodeID, "critical", 1, msg)
	}
}

func (h *Handler) resolveOfflineAlert(ctx context.Context, wsID, nodeID uuid.UUID, _ string) {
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

	if strings.TrimSpace(rl.WebhookURL) != "" {
		go h.dispatchAlertWebhook(rl.WebhookURL, map[string]any{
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

// isBlockedWebhookURL rejects non-http(s) schemes and private/loopback/link-local IPs to prevent SSRF.
func isBlockedWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return true
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil || len(ips) == 0 {
		return true
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return true
		}
	}
	return false
}

func (h *Handler) dispatchAlertWebhook(targetURL string, payload map[string]any) {
	if isBlockedWebhookURL(targetURL) {
		slog.Warn("blocked alert webhook URL (SSRF guard)", "url", targetURL)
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
		mac := hmac.New(sha256.New, []byte(h.signingSecret))
		mac.Write(body)
		req.Header.Set("X-InfoFlow-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if isBlockedWebhookURL(req.URL.String()) {
				return errors.New("redirect target blocked by SSRF guard")
			}
			return nil
		},
	}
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
		u, uErr := url.Parse(req.WebhookURL)
		if uErr != nil || (u.Scheme != "http" && u.Scheme != "https") {
			httpx.WriteError(w, httpx.BadRequest("INVALID_WEBHOOK", "webhook_url must be a valid http(s) URL"))
			return
		}
	}
	if req.CooldownSec <= 0 {
		req.CooldownSec = 300
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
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
	_ = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM node_alert_events WHERE workspace_id = $1`, wsID).Scan(&total)

	rows, err := h.db.Query(r.Context(), `
		SELECT e.id, e.workspace_id, e.rule_id, e.node_id, COALESCE(n.name, ''),
		       e.severity, e.status, e.metric, e.current_value, e.threshold,
		       e.message, e.triggered_at, e.resolved_at
		FROM node_alert_events e
		LEFT JOIN nodes n ON n.id = e.node_id
		WHERE e.workspace_id = $1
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
