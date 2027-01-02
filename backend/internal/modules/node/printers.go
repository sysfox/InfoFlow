package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	maxPrinterUploadBytes    = 100 << 20 // 100 MiB
	printerChunkBytes        = 2 << 20   // 2 MiB raw chunk -> ~2.67 MiB base64
	printerPollThrottle      = 2 * time.Second
	printerPollMaxConcurrent = 8
	printerPollMapCap        = 4096
	printerOnlineStaleAfter  = 60 * time.Second
)

func computePrinterOnline(dto NodePrinterDTO, now time.Time) bool {
	if !dto.NodeConnected || strings.TrimSpace(dto.IP) == "" {
		return false
	}
	st := strings.TrimSpace(dto.LastState)
	if st == "" || strings.EqualFold(st, "offline") {
		return false
	}
	if dto.LastSeenAt == nil {
		return false
	}
	return now.Sub(*dto.LastSeenAt) <= printerOnlineStaleAfter
}

func extractPrinterState(statusRaw json.RawMessage) string {
	var st struct {
		State any `json:"state"`
	}
	if json.Unmarshal(statusRaw, &st) == nil {
		if s, ok := st.State.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return "unknown"
}

func (h *Handler) claimPrinterPollSlot(printerID uuid.UUID, now time.Time) bool {
	h.printerPollMu.Lock()
	defer h.printerPollMu.Unlock()
	if h.printerLastPoll == nil {
		h.printerLastPoll = make(map[uuid.UUID]time.Time)
	}
	if len(h.printerLastPoll) >= printerPollMapCap {
		cutoff := now.Add(-10 * time.Minute)
		for k, ts := range h.printerLastPoll {
			if ts.Before(cutoff) {
				delete(h.printerLastPoll, k)
			}
		}
		if len(h.printerLastPoll) >= printerPollMapCap {
			for k := range h.printerLastPoll {
				delete(h.printerLastPoll, k)
				break
			}
		}
	}
	if last, ok := h.printerLastPoll[printerID]; ok && now.Sub(last) < printerPollThrottle {
		return false
	}
	h.printerLastPoll[printerID] = now
	return true
}

var (
	allowedPrinterBrands = map[string]bool{
		"flashforge": true,
		"bambulab":   true,
	}
	allowedBambuCloudActions = map[string]bool{
		"login": true, "verify_code": true, "get_bound_devices": true,
		"bind_device_with_pin": true, "unbind_device": true, "rename_device": true,
		"get_ttcode": true, "list_tasks": true, "list_projects": true,
		"create_project": true, "get_slicer_settings": true, "get_user_uid": true,
		"get_device_versions": true, "cloud_mqtt_config": true,
	}
	allowedBambuCloudBaseURLs = map[string]string{
		"https://api.bambulab.com": "https://api.bambulab.com",
		"https://api.bambulab.cn":  "https://api.bambulab.cn",
	}
	allowedFFCloudBaseURLs = map[string]string{
		"https://api.fdmcloud.flashforge.com": "https://api.fdmcloud.flashforge.com",
	}
	allowedFFCloudActions = map[string]bool{
		"oauth_password_login": true, "send_mobile_captcha": true,
		"oauth_captcha_login": true, "oauth_refresh_token": true,
		"list_devices": true, "list_devices_paged": true,
		"device_details": true, "device_details_by_id": true,
		"bind_device": true, "unbind_device": true, "mqtt_config": true,
		"create_command": true, "list_local_files": true, "start_local_job": true,
		"list_timelapse_videos": true, "batch_timelapse": true,
		"get_upload_config": true, "create_cloud_slicer_job": true,
		"list_print_history": true, "check_software_update": true,
	}
)

type printerRecord struct {
	dto           NodePrinterDTO
	accessCodeEnc string
}

func normalizePrinterBrand(raw string) (string, error) {
	b := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(raw), "_", ""), "-", ""))
	switch b {
	case "flashforge", "ff":
		return "flashforge", nil
	case "bambulab", "bambu", "bl":
		return "bambulab", nil
	default:
		return "", httpx.BadRequest("INVALID_BRAND", "brand must be flashforge or bambulab")
	}
}

func validatePrinterIP(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", httpx.BadRequest("INVALID_IP", "invalid printer IP address")
	}
	return addr.String(), nil
}

func validateCloudBaseURL(brand, raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	lower := strings.ToLower(trimmed)
	var allowlist map[string]string
	switch brand {
	case "bambulab":
		allowlist = allowedBambuCloudBaseURLs
	case "flashforge":
		allowlist = allowedFFCloudBaseURLs
	default:
		return "", httpx.BadRequest("INVALID_BRAND", "unsupported cloud brand")
	}
	canonical, ok := allowlist[lower]
	if !ok {
		return "", httpx.BadRequest("INVALID_BASE_URL", "unsupported cloud base_url")
	}
	return canonical, nil
}

func isBlockedCameraAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() || addr.IsMulticast() {
		return true
	}
	// Block CGNAT (100.64.0.0/10, includes Alibaba IMDS 100.100.100.200) and NAT64 prefixes.
	cgnatPrefix := netip.MustParsePrefix("100.64.0.0/10")
	nat64WellKnown := netip.MustParsePrefix("64:ff9b::/96")
	nat64Local := netip.MustParsePrefix("64:ff9b:1::/48")
	if cgnatPrefix.Contains(addr) || nat64WellKnown.Contains(addr) || nat64Local.Contains(addr) {
		return true
	}
	return false
}

func validateCameraStreamURL(rawURL, printerIP string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url contains invalid control characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "invalid camera_stream_url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "rtsp" {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url scheme must be http, https, or rtsp")
	}
	if u.User != nil {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url must not contain userinfo")
	}
	host := u.Hostname()
	if host == "" {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url must include a host")
	}
	camAddr, err := netip.ParseAddr(host)
	if err != nil {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url host must be a literal IP matching the printer")
	}
	if isBlockedCameraAddr(camAddr) {
		return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url target IP is not allowed")
	}
	if ipStr := strings.TrimSpace(printerIP); ipStr != "" {
		printerAddr, pErr := netip.ParseAddr(ipStr)
		if pErr != nil || camAddr.Unmap() != printerAddr.Unmap() {
			return "", httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url host must match the registered printer IP")
		}
	}
	return trimmed, nil
}

func validatePrinterExtra(extra map[string]any, printerIP string) error {
	if extra == nil {
		return nil
	}
	rawCam, exists := extra["camera_stream_url"]
	if !exists || rawCam == nil {
		return nil
	}
	camURL, ok := rawCam.(string)
	if !ok {
		return httpx.BadRequest("INVALID_CAMERA_URL", "camera_stream_url must be a string")
	}
	validated, err := validateCameraStreamURL(camURL, printerIP)
	if err != nil {
		return err
	}
	if validated == "" {
		delete(extra, "camera_stream_url")
	} else {
		extra["camera_stream_url"] = validated
	}
	return nil
}

func validatePrinterPort(port int) error {
	if port < 0 || port > 65535 {
		return httpx.BadRequest("INVALID_PORT", "port must be between 0 and 65535")
	}
	return nil
}

func validatePrinterFilename(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "..") || strings.ContainsRune(s, '\\') {
		return "", httpx.BadRequest("INVALID_FILENAME", "invalid filename")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", httpx.BadRequest("INVALID_FILENAME", "invalid filename")
		}
	}
	return s, nil
}

// validatePrinterBaseName is like validatePrinterFilename but additionally forbids any path
// separator or leading slash (used for timelapse downloads that must stay under /timelapse).
func validatePrinterBaseName(raw string) (string, error) {
	s, err := validatePrinterFilename(raw)
	if err != nil {
		return "", err
	}
	if strings.Contains(s, "/") {
		return "", httpx.BadRequest("INVALID_FILENAME", "invalid filename")
	}
	return s, nil
}

func validatePrinterCommandParams(action string, params map[string]any) error {
	action = strings.TrimSpace(action)
	if action == "" {
		return httpx.BadRequest("EMPTY_ACTION", "action is required")
	}
	num := func(key string) (float64, bool) {
		v, ok := params[key]
		if !ok || v == nil {
			return 0, false
		}
		f, ok := v.(float64)
		return f, ok
	}
	switch action {
	case "set_nozzle_temp":
		if t, ok := num("temp_c"); ok && (t < 0 || t > 400) {
			return httpx.BadRequest("INVALID_TEMP", "nozzle temperature must be between 0 and 400 C")
		}
	case "set_bed_temp":
		if t, ok := num("temp_c"); ok && (t < 0 || t > 150) {
			return httpx.BadRequest("INVALID_TEMP", "bed temperature must be between 0 and 150 C")
		}
	case "set_chamber_temp":
		if t, ok := num("temp_c"); ok && (t < 0 || t > 100) {
			return httpx.BadRequest("INVALID_TEMP", "chamber temperature must be between 0 and 100 C")
		}
	case "set_fan_speed":
		if pct, ok := num("percent"); ok && (pct < 0 || pct > 100) {
			return httpx.BadRequest("INVALID_FAN", "fan speed percent must be between 0 and 100")
		}
	case "jog":
		if d, ok := num("distance_mm"); ok && (d < -500 || d > 500) {
			return httpx.BadRequest("INVALID_JOG", "jog distance must be between -500 and 500 mm")
		}
	}
	return nil
}

func (h *Handler) scanPrinterRecord(row interface{ Scan(dest ...any) error }) (printerRecord, error) {
	var rec printerRecord
	var tagsRaw, extraRaw, statusRaw []byte
	err := row.Scan(
		&rec.dto.ID, &rec.dto.WorkspaceID, &rec.dto.NodeID, &rec.dto.NodeName,
		&rec.dto.Brand, &rec.dto.Model, &rec.dto.Name, &rec.dto.Serial,
		&rec.dto.IP, &rec.dto.Port, &rec.accessCodeEnc, &rec.dto.AccessCodeHint,
		&rec.dto.ConnectionMode, &rec.dto.FirmwareVersion, &rec.dto.Verified,
		&rec.dto.Note, &tagsRaw, &extraRaw,
		&rec.dto.LastState, &statusRaw, &rec.dto.LastSeenAt,
		&rec.dto.CreatedBy, &rec.dto.CreatedAt, &rec.dto.UpdatedAt,
	)
	if err != nil {
		return rec, err
	}
	rec.dto.HasAccessCode = rec.accessCodeEnc != ""
	rec.dto.NodeConnected = h.hub.IsOnline(rec.dto.NodeID)
	rec.dto.Online = computePrinterOnline(rec.dto, time.Now().UTC())
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &rec.dto.Tags)
	}
	if rec.dto.Tags == nil {
		rec.dto.Tags = []string{}
	}
	if len(extraRaw) > 0 {
		_ = json.Unmarshal(extraRaw, &rec.dto.Extra)
	}
	if rec.dto.Extra == nil {
		rec.dto.Extra = map[string]any{}
	}
	if len(statusRaw) > 2 {
		rec.dto.LastStatus = json.RawMessage(statusRaw)
	}
	return rec, nil
}

const printerSelectCols = `
	p.id, p.workspace_id, p.node_id, COALESCE(n.name, ''),
	p.brand, p.model, p.name, p.serial,
	p.ip, p.port, p.access_code_enc, p.access_code_hint,
	p.connection_mode, p.firmware_version, p.verified,
	p.note, p.tags, p.extra,
	p.last_state, p.last_status, p.last_seen_at,
	p.created_by, p.created_at, p.updated_at
`

func (h *Handler) getPrinterRecord(ctx context.Context, wsID, printerID uuid.UUID) (printerRecord, error) {
	row := h.db.QueryRow(ctx, `
		SELECT `+printerSelectCols+`
		FROM node_printers p
		LEFT JOIN nodes n ON n.id = p.node_id
		WHERE p.id = $1 AND p.workspace_id = $2
	`, printerID, wsID)
	rec, err := h.scanPrinterRecord(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return printerRecord{}, httpx.NotFound("printer not found")
		}
		return printerRecord{}, err
	}
	return rec, nil
}

func (h *Handler) buildPrinterTarget(rec printerRecord) (map[string]any, error) {
	if strings.TrimSpace(rec.dto.IP) == "" {
		return nil, httpx.BadRequest("NO_PRINTER_IP", "printer has no LAN IP configured")
	}
	accessCode, err := decryptPrinterSecret(h.signingSecret, rec.accessCodeEnc)
	if err != nil {
		return nil, httpx.Internal("failed to decrypt printer credentials")
	}
	target := map[string]any{
		"printer_id": rec.dto.ID.String(),
		"brand":      rec.dto.Brand,
		"ip":         rec.dto.IP,
	}
	if rec.dto.Model != "" {
		target["model"] = rec.dto.Model
	}
	if rec.dto.Port > 0 {
		target["port"] = rec.dto.Port
	}
	if rec.dto.Serial != "" {
		target["serial"] = rec.dto.Serial
	}
	if accessCode != "" {
		target["access_code"] = accessCode
	}
	if camURL, ok := rec.dto.Extra["camera_stream_url"].(string); ok && strings.TrimSpace(camURL) != "" {
		validatedCam, err := validateCameraStreamURL(camURL, rec.dto.IP)
		if err != nil {
			return nil, err
		}
		if validatedCam != "" {
			target["camera_stream_url"] = validatedCam
		}
	}
	if tp, ok := rec.dto.Extra["tcp_port"].(float64); ok && tp > 0 {
		target["tcp_port"] = int(tp)
	}
	return target, nil
}

func nodeAllowsPrinterControl(dto NodeDTO) bool {
	if dto.NodeKind != NodeKindCompute {
		return true
	}
	return dto.ComputeConfig != nil && dto.ComputeConfig.AllowPrinterControl != nil && *dto.ComputeConfig.AllowPrinterControl
}

func (h *Handler) ensureGatewayNodeInWorkspace(ctx context.Context, wsID, nodeID uuid.UUID) (NodeDTO, error) {
	dto, err := getNodeDTOForViewerFn(h, ctx, wsID, nodeID, false)
	if err != nil {
		return NodeDTO{}, err
	}
	if !nodeAllowsPrinterControl(dto) {
		return NodeDTO{}, httpx.Forbidden("PRINTER_CONTROL_DISABLED", "3D printer operations require a gateway node or a compute node with allow_printer_control enabled")
	}
	return dto, nil
}

func (h *Handler) ensureNodeInWorkspace(ctx context.Context, wsID, nodeID uuid.UUID) (NodeDTO, error) {
	dto, err := h.ensureGatewayNodeInWorkspace(ctx, wsID, nodeID)
	if err != nil {
		return NodeDTO{}, err
	}
	if dto.Status == StatusRevoked {
		return NodeDTO{}, httpx.Forbidden("NODE_REVOKED", "node has been revoked")
	}
	if !h.hub.IsOnline(nodeID) {
		return NodeDTO{}, httpx.Conflict("NODE_OFFLINE", "node is currently offline")
	}
	return dto, nil
}

func (h *Handler) sendPrinterRPC(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (json.RawMessage, error) {
	resp, err := h.hub.SendRequest(ctx, nodeID, op, payload, timeout)
	if err != nil {
		return nil, httpx.Conflict("RPC_FAILED", err.Error())
	}
	if !resp.OK {
		return nil, httpx.BadRequest("PRINTER_ERROR", resp.Error)
	}
	return resp.Payload, nil
}

// ListPrinters returns all 3D printers registered in a workspace with summary KPIs.
func (h *Handler) ListPrinters(w http.ResponseWriter, r *http.Request) {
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

	var nodeFilter *uuid.UUID
	if rawNode := strings.TrimSpace(r.URL.Query().Get("node_id")); rawNode != "" {
		nid, pErr := id.Parse(rawNode)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id filter"))
			return
		}
		nodeFilter = &nid
	}
	brandFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("brand")))
	if brandFilter != "" && !allowedPrinterBrands[brandFilter] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BRAND", "brand must be flashforge or bambulab"))
		return
	}
	search := escapeILIKE(strings.TrimSpace(r.URL.Query().Get("q")))

	rows, err := h.db.Query(r.Context(), `
		SELECT `+printerSelectCols+`
		FROM node_printers p
		LEFT JOIN nodes n ON n.id = p.node_id
		WHERE p.workspace_id = $1
		  AND (
		    n.id IS NULL
		    OR n.node_kind = 'gateway'
		    OR (
		      n.node_kind = 'compute'
		      AND COALESCE((n.compute_config->>'allow_printer_control')::boolean, FALSE) = TRUE
		      AND EXISTS (
		        SELECT 1 FROM node_workspace_bindings b
		        WHERE b.node_id = n.id AND b.workspace_id = $1 AND b.enabled = TRUE
		      )
		    )
		  )
		  AND ($2::uuid IS NULL OR p.node_id = $2)
		  AND ($3 = '' OR p.brand = $3)
		  AND ($4 = '' OR p.name ILIKE '%' || $4 || '%' ESCAPE '\' OR p.serial ILIKE '%' || $4 || '%' ESCAPE '\' OR p.ip ILIKE '%' || $4 || '%' ESCAPE '\' OR p.model ILIKE '%' || $4 || '%' ESCAPE '\')
		ORDER BY p.created_at DESC
	`, wsID, nodeFilter, brandFilter, search)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")

	recs := make([]printerRecord, 0)
	for rows.Next() {
		rec, sErr := h.scanPrinterRecord(rows)
		if sErr != nil {
			httpx.WriteError(w, sErr)
			return
		}
		recs = append(recs, rec)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if refresh && len(recs) > 0 {
		now := time.Now().UTC()
		sem := make(chan struct{}, printerPollMaxConcurrent)
		var wg sync.WaitGroup
		for i := range recs {
			if !recs[i].dto.NodeConnected || strings.TrimSpace(recs[i].dto.IP) == "" {
				continue
			}
			if !h.claimPrinterPollSlot(recs[i].dto.ID, now) {
				continue
			}
			target, tErr := h.buildPrinterTarget(recs[i])
			if tErr != nil {
				continue
			}
			wg.Add(1)
			go func(idx int, nodeID, printerID uuid.UUID, tgt map[string]any) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				rpcCtx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
				defer cancel()
				raw, rpcErr := h.sendPrinterRPC(rpcCtx, nodeID, "printer_status", map[string]any{
					"target":        tgt,
					"include_raw":   false,
					"force_pushall": false,
				}, 4*time.Second)
				prevState := recs[idx].dto.LastState
				if rpcErr != nil {
					if r.Context().Err() != nil {
						return
					}
					recs[idx].dto.Online = false
					recs[idx].dto.LastState = "offline"
					if !strings.EqualFold(prevState, "offline") {
						_, _ = h.db.Exec(context.Background(), `
							UPDATE node_printers SET last_state = 'offline', updated_at = NOW()
							WHERE id = $1 AND workspace_id = $2
						`, printerID, wsID)
						h.publishEvent(context.Background(), wsID, "printer.updated", printerID)
					}
					return
				}
				var parsed struct {
					Status json.RawMessage `json:"status"`
				}
				if json.Unmarshal(raw, &parsed) != nil || len(parsed.Status) == 0 {
					if r.Context().Err() != nil {
						return
					}
					recs[idx].dto.Online = false
					recs[idx].dto.LastState = "offline"
					if !strings.EqualFold(prevState, "offline") {
						_, _ = h.db.Exec(context.Background(), `
							UPDATE node_printers SET last_state = 'offline', updated_at = NOW()
							WHERE id = $1 AND workspace_id = $2
						`, printerID, wsID)
						h.publishEvent(context.Background(), wsID, "printer.updated", printerID)
					}
					return
				}
				stateStr := extractPrinterState(parsed.Status)
				ts := time.Now().UTC()
				recs[idx].dto.LastState = stateStr
				recs[idx].dto.LastStatus = parsed.Status
				recs[idx].dto.LastSeenAt = &ts
				recs[idx].dto.Online = !strings.EqualFold(stateStr, "offline")

				_, _ = h.db.Exec(context.Background(), `
					UPDATE node_printers SET last_state = $3, last_status = $4::jsonb, last_seen_at = NOW(), updated_at = NOW()
					WHERE id = $1 AND workspace_id = $2
				`, printerID, wsID, stateStr, string(parsed.Status))
				if stateStr != prevState {
					h.publishEvent(context.Background(), wsID, "printer.updated", printerID)
				}
			}(i, recs[i].dto.NodeID, recs[i].dto.ID, target)
		}
		wg.Wait()
	}

	list := make([]NodePrinterDTO, 0, len(recs))
	var summary PrinterFleetSummaryDTO
	onlineNodes := make(map[uuid.UUID]struct{})
	for i := range recs {
		rec := recs[i]
		list = append(list, rec.dto)
		summary.TotalPrinters++
		if rec.dto.Brand == "flashforge" {
			summary.FlashForgeCount++
		} else if rec.dto.Brand == "bambulab" {
			summary.BambuLabCount++
		}
		if rec.dto.NodeConnected {
			onlineNodes[rec.dto.NodeID] = struct{}{}
		}
		if rec.dto.Online {
			summary.OnlinePrinterCount++
		}
		switch strings.ToLower(rec.dto.LastState) {
		case "printing":
			summary.PrintingCount++
		case "paused":
			summary.PausedCount++
		case "error":
			summary.ErrorCount++
		}
	}
	summary.OnlineNodeCount = len(onlineNodes)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data":    list,
		"summary": summary,
		"meta":    httpx.ListMeta{Total: int64(len(list)), Limit: len(list), Offset: 0},
	})
}

// DiscoverPrinters triggers LAN UDP/SSDP discovery on an online sub-node.
func (h *Handler) DiscoverPrinters(w http.ResponseWriter, r *http.Request) {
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

	var req struct {
		NodeID     string `json:"node_id"`
		TimeoutSec int    `json:"timeout_sec"`
		Brand      string `json:"brand"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := id.Parse(req.NodeID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "valid node_id is required"))
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 6
	} else if req.TimeoutSec > 15 {
		req.TimeoutSec = 15
	}
	brand := strings.ToLower(strings.TrimSpace(req.Brand))
	if brand == "" {
		brand = "all"
	}

	raw, err := h.sendPrinterRPC(r.Context(), nodeID, "printer_discover", map[string]any{
		"timeout_sec": req.TimeoutSec,
		"brand":       brand,
	}, time.Duration(req.TimeoutSec+10)*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

type createPrinterRequest struct {
	NodeID         string         `json:"node_id"`
	Brand          string         `json:"brand"`
	Model          string         `json:"model"`
	Name           string         `json:"name"`
	Serial         string         `json:"serial"`
	IP             string         `json:"ip"`
	Port           int            `json:"port"`
	TCPPort        int            `json:"tcp_port"`
	AccessCode     string         `json:"access_code"`
	ConnectionMode string         `json:"connection_mode"`
	Verify         *bool          `json:"verify"`
	Note           string         `json:"note"`
	Tags           []string       `json:"tags"`
	Extra          map[string]any `json:"extra"`
	TimeoutSec     int            `json:"timeout_sec"`
}

// CreatePrinter pairs (optionally verifying via sub-node) and saves a 3D printer.
func (h *Handler) CreatePrinter(w http.ResponseWriter, r *http.Request) {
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

	var req createPrinterRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := id.Parse(req.NodeID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "valid node_id is required"))
		return
	}
	brand, err := normalizePrinterBrand(req.Brand)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ipStr, err := validatePrinterIP(req.IP)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validatePrinterPort(req.Port); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validatePrinterPort(req.TCPPort); err != nil {
		httpx.WriteError(w, err)
		return
	}
	connMode := strings.ToLower(strings.TrimSpace(req.ConnectionMode))
	if connMode == "" {
		connMode = "lan"
	}
	if connMode != "lan" && connMode != "cloud" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_MODE", "connection_mode must be lan or cloud"))
		return
	}

	verify := connMode == "lan"
	if req.Verify != nil {
		verify = *req.Verify
	}
	if connMode == "lan" && ipStr == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_IP", "LAN printer requires ip"))
		return
	}

	name := strings.TrimSpace(req.Name)
	model := strings.TrimSpace(req.Model)
	serial := strings.TrimSpace(req.Serial)
	port := req.Port
	fw := ""
	verified := false
	extra := req.Extra
	if extra == nil {
		extra = map[string]any{}
	}
	if err := validatePrinterExtra(extra, ipStr); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.TCPPort > 0 {
		extra["tcp_port"] = req.TCPPort
	}

	// Ensure target node belongs to workspace; verify via agent RPC when requested.
	if verify {
		if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		pairPayload := map[string]any{
			"brand":       brand,
			"ip":          ipStr,
			"verify":      true,
			"timeout_sec": req.TimeoutSec,
		}
		if port > 0 {
			pairPayload["port"] = port
		}
		if req.TCPPort > 0 {
			pairPayload["tcp_port"] = req.TCPPort
		}
		if serial != "" {
			pairPayload["serial"] = serial
		}
		if req.AccessCode != "" {
			pairPayload["access_code"] = req.AccessCode
		}
		if model != "" {
			pairPayload["model"] = model
		}
		raw, err := h.sendPrinterRPC(r.Context(), nodeID, "printer_pair", pairPayload, 30*time.Second)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		var pairResp struct {
			Paired struct {
				Model           string         `json:"model"`
				Name            string         `json:"name"`
				Serial          string         `json:"serial"`
				Port            int            `json:"port"`
				FirmwareVersion string         `json:"firmware_version"`
				Verified        bool           `json:"verified"`
				Extra           map[string]any `json:"extra"`
			} `json:"paired"`
		}
		if json.Unmarshal(raw, &pairResp) == nil {
			if model == "" && pairResp.Paired.Model != "" {
				model = pairResp.Paired.Model
			}
			if name == "" && pairResp.Paired.Name != "" {
				name = pairResp.Paired.Name
			}
			if serial == "" && pairResp.Paired.Serial != "" {
				serial = pairResp.Paired.Serial
			}
			if port == 0 && pairResp.Paired.Port > 0 {
				port = pairResp.Paired.Port
			}
			if pairResp.Paired.FirmwareVersion != "" {
				fw = pairResp.Paired.FirmwareVersion
			}
			verified = pairResp.Paired.Verified
			for k, v := range pairResp.Paired.Extra {
				if _, exists := extra[k]; !exists {
					extra[k] = v
				}
			}
		}
	} else {
		if _, err := h.ensureGatewayNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if name == "" {
		if model != "" {
			name = model
		} else if serial != "" {
			name = serial
		} else {
			name = brand + " " + ipStr
		}
	}

	encCode, err := encryptPrinterSecret(h.signingSecret, req.AccessCode)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("failed to encrypt printer credentials"))
		return
	}
	hint := maskAccessCode(req.AccessCode)
	tagsBytes, _ := json.Marshal(nonNilSlice(req.Tags))
	extraBytes, _ := json.Marshal(extra)
	printerID := id.New()

	var savedID uuid.UUID
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO node_printers (
			id, workspace_id, node_id, brand, model, name, serial, ip, port,
			access_code_enc, access_code_hint, connection_mode, firmware_version,
			verified, note, tags, extra, created_by
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, $11, $12, $13,
			$14, $15, $16::jsonb, $17::jsonb, $18
		)
		ON CONFLICT (node_id, serial) WHERE serial <> '' DO UPDATE SET
			brand = EXCLUDED.brand,
			model = EXCLUDED.model,
			name = EXCLUDED.name,
			ip = EXCLUDED.ip,
			port = EXCLUDED.port,
			access_code_enc = CASE WHEN EXCLUDED.access_code_enc <> '' THEN EXCLUDED.access_code_enc ELSE node_printers.access_code_enc END,
			access_code_hint = CASE WHEN EXCLUDED.access_code_hint <> '' THEN EXCLUDED.access_code_hint ELSE node_printers.access_code_hint END,
			connection_mode = EXCLUDED.connection_mode,
			firmware_version = CASE WHEN EXCLUDED.firmware_version <> '' THEN EXCLUDED.firmware_version ELSE node_printers.firmware_version END,
			verified = EXCLUDED.verified,
			note = EXCLUDED.note,
			tags = EXCLUDED.tags,
			extra = EXCLUDED.extra,
			updated_at = NOW()
		RETURNING id
	`,
		printerID, wsID, nodeID, brand, model, name, serial, ipStr, port,
		encCode, hint, connMode, fw,
		verified, req.Note, string(tagsBytes), string(extraBytes), p.UserID,
	).Scan(&savedID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rec, err := h.getPrinterRecord(r.Context(), wsID, savedID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "printer.create", rec.dto.Name, map[string]any{
		"printer_id": savedID.String(),
		"brand":      rec.dto.Brand,
		"model":      rec.dto.Model,
		"serial":     rec.dto.Serial,
		"ip":         rec.dto.IP,
		"verified":   rec.dto.Verified,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "printer.created", savedID)
	if h.telemetry != nil {
		h.telemetry.OnWorkspacePrintersChanged(r.Context(), wsID)
	}

	httpx.WriteJSON(w, http.StatusCreated, rec.dto)
}

// GetPrinter returns metadata and last cached status for one 3D printer.
func (h *Handler) GetPrinter(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rec.dto)
}

type updatePrinterRequest struct {
	NodeID     *string        `json:"node_id"`
	Model      *string        `json:"model"`
	Name       *string        `json:"name"`
	Serial     *string        `json:"serial"`
	IP         *string        `json:"ip"`
	Port       *int           `json:"port"`
	TCPPort    *int           `json:"tcp_port"`
	AccessCode *string        `json:"access_code"`
	Note       *string        `json:"note"`
	Tags       []string       `json:"tags"`
	Extra      map[string]any `json:"extra"`
}

func applyUpdatePrinterTCPPort(extra, existingExtra map[string]any, tcpPort *int) (map[string]any, bool, error) {
	if tcpPort == nil {
		return extra, false, nil
	}
	if err := validatePrinterPort(*tcpPort); err != nil {
		return nil, false, err
	}
	src := extra
	if src == nil {
		src = existingExtra
	}
	merged := make(map[string]any, len(src)+1)
	for k, v := range src {
		merged[k] = v
	}
	if *tcpPort > 0 {
		merged["tcp_port"] = *tcpPort
	} else {
		delete(merged, "tcp_port")
	}
	return merged, true, nil
}

// UpdatePrinter modifies printer metadata or credentials and drops stale agent sessions.
func (h *Handler) UpdatePrinter(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	existing, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updatePrinterRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var newNodeID *uuid.UUID
	if req.NodeID != nil && strings.TrimSpace(*req.NodeID) != "" {
		nid, pErr := id.Parse(*req.NodeID)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id"))
			return
		}
		if _, err := h.ensureGatewayNodeInWorkspace(r.Context(), wsID, nid); err != nil {
			httpx.WriteError(w, err)
			return
		}
		newNodeID = &nid
	}
	if req.IP != nil {
		validated, vErr := validatePrinterIP(*req.IP)
		if vErr != nil {
			httpx.WriteError(w, vErr)
			return
		}
		req.IP = &validated
	}
	if req.Port != nil {
		if err := validatePrinterPort(*req.Port); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var encCode, hint *string
	if req.AccessCode != nil && strings.TrimSpace(*req.AccessCode) != "" {
		c, cErr := encryptPrinterSecret(h.signingSecret, *req.AccessCode)
		if cErr != nil {
			httpx.WriteError(w, httpx.Internal("failed to encrypt printer credentials"))
			return
		}
		m := maskAccessCode(*req.AccessCode)
		encCode = &c
		hint = &m
	}
	var tagsBytes, extraBytes []byte
	if req.Tags != nil {
		tagsBytes, _ = json.Marshal(req.Tags)
	}
	effectiveIP := existing.dto.IP
	if req.IP != nil {
		effectiveIP = *req.IP
	}
	if req.Extra != nil {
		if err := validatePrinterExtra(req.Extra, effectiveIP); err != nil {
			httpx.WriteError(w, err)
			return
		}
		extraBytes, _ = json.Marshal(req.Extra)
	} else if req.IP != nil {
		if err := validatePrinterExtra(existing.dto.Extra, effectiveIP); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if mergedExtra, changed, tErr := applyUpdatePrinterTCPPort(req.Extra, existing.dto.Extra, req.TCPPort); tErr != nil {
		httpx.WriteError(w, tErr)
		return
	} else if changed {
		extraBytes, _ = json.Marshal(mergedExtra)
	}

	_, err = h.db.Exec(r.Context(), `
		UPDATE node_printers SET
			node_id = COALESCE($3, node_id),
			model = COALESCE($4, model),
			name = COALESCE(NULLIF($5, ''), name),
			serial = COALESCE($6, serial),
			ip = COALESCE($7, ip),
			port = COALESCE($8, port),
			access_code_enc = COALESCE($9, access_code_enc),
			access_code_hint = COALESCE($10, access_code_hint),
			note = COALESCE($11, note),
			tags = COALESCE($12::jsonb, tags),
			extra = COALESCE($13::jsonb, extra),
			updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
	`,
		printerID, wsID,
		newNodeID, req.Model, trimPtr(req.Name), trimPtr(req.Serial),
		req.IP, req.Port, encCode, hint, req.Note,
		nullableJSON(tagsBytes), nullableJSON(extraBytes),
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Best-effort disconnect old agent session so next request picks up new config.
	if _, ok := h.ensureNodeInWorkspace(r.Context(), wsID, existing.dto.NodeID); ok == nil {
		_, _ = h.hub.SendRequest(r.Context(), existing.dto.NodeID, "printer_disconnect", map[string]any{
			"printer_id": printerID.String(),
		}, 5*time.Second)
	}

	updated, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &updated.dto.NodeID, &p.UserID, "printer.update", updated.dto.Name, map[string]any{
		"printer_id": printerID.String(),
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "printer.updated", printerID)
	if h.telemetry != nil {
		h.telemetry.OnWorkspacePrintersChanged(r.Context(), wsID)
	}
	httpx.WriteJSON(w, http.StatusOK, updated.dto)
}

// DeletePrinter disconnects and deletes a registered 3D printer.
func (h *Handler) DeletePrinter(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err == nil {
		_, _ = h.hub.SendRequest(r.Context(), rec.dto.NodeID, "printer_disconnect", map[string]any{
			"printer_id": printerID.String(),
		}, 5*time.Second)
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM node_printers WHERE id = $1 AND workspace_id = $2`, printerID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &rec.dto.NodeID, &p.UserID, "printer.delete", rec.dto.Name, map[string]any{
		"printer_id": printerID.String(),
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "printer.deleted", printerID)
	if h.telemetry != nil {
		h.telemetry.OnWorkspacePrintersChanged(r.Context(), wsID, printerID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetPrinterStatus fetches live telemetry via the sub-node and caches the latest snapshot.
func (h *Handler) GetPrinterStatus(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	includeRaw := r.URL.Query().Get("include_raw") == "true" || r.URL.Query().Get("include_raw") == "1"
	forcePushall := r.URL.Query().Get("force_pushall") == "true" || r.URL.Query().Get("force_pushall") == "1"
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_status", map[string]any{
		"target":        target,
		"include_raw":   includeRaw,
		"force_pushall": forcePushall,
	}, 20*time.Second)
	if err != nil {
		if r.Context().Err() == nil && !strings.EqualFold(rec.dto.LastState, "offline") {
			_, _ = h.db.Exec(context.Background(), `
				UPDATE node_printers SET last_state = 'offline', updated_at = NOW()
				WHERE id = $1 AND workspace_id = $2
			`, printerID, wsID)
			h.publishEvent(context.Background(), wsID, "printer.updated", printerID)
		}
		httpx.WriteError(w, err)
		return
	}

	// Persist cached state snapshot.
	var parsed struct {
		Status json.RawMessage `json:"status"`
	}
	if json.Unmarshal(raw, &parsed) == nil && len(parsed.Status) > 0 {
		stateStr := extractPrinterState(parsed.Status)
		_, _ = h.db.Exec(context.Background(), `
			UPDATE node_printers SET last_state = $3, last_status = $4::jsonb, last_seen_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, printerID, wsID, stateStr, string(parsed.Status))
		if stateStr != rec.dto.LastState {
			h.publishEvent(context.Background(), wsID, "printer.updated", printerID)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) ConnectPrinter(w http.ResponseWriter, r *http.Request) {
	h.simplePrinterLifecycle(w, r, "printer_connect")
}

func (h *Handler) DisconnectPrinter(w http.ResponseWriter, r *http.Request) {
	h.simplePrinterLifecycle(w, r, "printer_disconnect")
}

func (h *Handler) simplePrinterLifecycle(w http.ResponseWriter, r *http.Request, op string) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var payload any
	if op == "printer_connect" {
		target, tErr := h.buildPrinterTarget(rec)
		if tErr != nil {
			httpx.WriteError(w, tErr)
			return
		}
		payload = map[string]any{"target": target}
	} else {
		payload = map[string]any{"printer_id": printerID.String()}
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, op, payload, 20*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

// ExecutePrinterCommand sends a control command to the printer through its sub-node.
func (h *Handler) ExecutePrinterCommand(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	if err := validatePrinterCommandParams(req.Action, req.Params); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_command", map[string]any{
		"target": target,
		"action": req.Action,
		"params": req.Params,
	}, 30*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &rec.dto.NodeID, &p.UserID, "printer.command", rec.dto.Name, map[string]any{
		"printer_id": printerID.String(),
		"action":     req.Action,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "printer.updated", printerID)
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) ListPrinterFiles(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if dir == "" {
		dir = "/"
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_list_files", map[string]any{
		"target": target,
		"dir":    dir,
	}, 30*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) FetchPrinterThumbnail(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	filename, err := validatePrinterFilename(r.URL.Query().Get("filename"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_fetch_thumbnail", map[string]any{
		"target":   target,
		"filename": filename,
	}, 30*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var out struct {
		ContentB64  string `json:"content_b64"`
		ContentType string `json:"content_type"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		httpx.WriteError(w, httpx.Internal("invalid thumbnail payload"))
		return
	}
	imgBytes, err := base64.StdEncoding.DecodeString(out.ContentB64)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("invalid thumbnail base64"))
		return
	}
	ct := out.ContentType
	if ct == "" {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(imgBytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(imgBytes)
}

func (h *Handler) StartPrinterJob(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req map[string]any
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rawName, _ := req["filename"].(string)
	filename, err := validatePrinterFilename(rawName)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	req["target"] = target
	req["filename"] = filename
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_start_print", req, 30*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &rec.dto.NodeID, &p.UserID, "printer.print_start", filename, map[string]any{
		"printer_id": printerID.String(),
	}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) DeletePrinterFile(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	filePath, err := validatePrinterFilename(r.URL.Query().Get("path"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_delete_file", map[string]any{
		"target": target,
		"path":   filePath,
	}, 30*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, &rec.dto.NodeID, &p.UserID, "printer.file_delete", filePath, map[string]any{
		"printer_id": printerID.String(),
	}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) UploadPrinterFile(w http.ResponseWriter, r *http.Request) {
	h.handleChunkedPrinterUpload(w, r, false)
}

func (h *Handler) InspectPrinter3MF(w http.ResponseWriter, r *http.Request) {
	h.handleChunkedPrinterUpload(w, r, true)
}

func (h *Handler) handleChunkedPrinterUpload(w http.ResponseWriter, r *http.Request, inspectOnly bool) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, maxPrinterUploadBytes+(2<<20))
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UPLOAD", "failed to parse upload form"))
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "file field is required"))
		return
	}
	defer file.Close()

	filename := strings.TrimSpace(r.FormValue("filename"))
	if filename == "" {
		filename = header.Filename
	}
	filename = sanitizeAttachmentFilename(filename, "job.gcode")

	var uploadExtras map[string]any
	if !inspectOnly {
		parsedExtras, pErr := parsePrinterUploadExtras(
			r.FormValue("options"),
			r.FormValue("material_mappings"),
			r.FormValue("ams_mapping2"),
		)
		if pErr != nil {
			httpx.WriteError(w, pErr)
			return
		}
		uploadExtras = parsedExtras
	}

	beginRaw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_upload_begin", map[string]any{
		"filename": filename,
	}, 20*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var beginResp struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(beginRaw, &beginResp); err != nil || beginResp.UploadID == "" {
		httpx.WriteError(w, httpx.Internal("invalid upload_begin response"))
		return
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = h.hub.SendRequest(context.Background(), rec.dto.NodeID, "printer_upload_abort", map[string]any{
				"upload_id": beginResp.UploadID,
			}, 10*time.Second)
		}
	}()

	buf := make([]byte, printerChunkBytes)
	total := 0
	for {
		n, rErr := io.ReadFull(file, buf)
		if n > 0 {
			total += n
			if total > maxPrinterUploadBytes {
				httpx.WriteError(w, httpx.BadRequest("FILE_TOO_LARGE", "file exceeds 100 MiB limit"))
				return
			}
			if _, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_upload_chunk", map[string]any{
				"upload_id": beginResp.UploadID,
				"chunk_b64": base64.StdEncoding.EncodeToString(buf[:n]),
			}, 30*time.Second); err != nil {
				httpx.WriteError(w, err)
				return
			}
		}
		if errors.Is(rErr, io.EOF) || errors.Is(rErr, io.ErrUnexpectedEOF) {
			break
		}
		if rErr != nil {
			httpx.WriteError(w, rErr)
			return
		}
	}

	commitPayload := map[string]any{
		"upload_id":    beginResp.UploadID,
		"filename":     filename,
		"inspect_only": inspectOnly,
	}
	if !inspectOnly {
		target, tErr := h.buildPrinterTarget(rec)
		if tErr != nil {
			httpx.WriteError(w, tErr)
			return
		}
		commitPayload["target"] = target
		for k, v := range uploadExtras {
			commitPayload[k] = v
		}
	}

	commitRaw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_upload_commit", commitPayload, 120*time.Second)
	committed = true
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !inspectOnly {
		h.recordAudit(r.Context(), wsID, &rec.dto.NodeID, &p.UserID, "printer.upload", filename, map[string]any{
			"printer_id": printerID.String(),
			"size_bytes": total,
		}, httpx.ClientIP(r))
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(commitRaw))
}

func parsePrinterUploadExtras(optStr, mmStr, am2Str string) (map[string]any, error) {
	out := make(map[string]any)
	if s := strings.TrimSpace(optStr); s != "" {
		var opts map[string]any
		if err := json.Unmarshal([]byte(s), &opts); err != nil || opts == nil {
			return nil, httpx.BadRequest("INVALID_OPTIONS", "options must be a valid JSON object")
		}
		out["options"] = opts
	}
	if s := strings.TrimSpace(mmStr); s != "" {
		var mm []any
		if err := json.Unmarshal([]byte(s), &mm); err != nil || mm == nil {
			return nil, httpx.BadRequest("INVALID_MATERIAL_MAPPINGS", "material_mappings must be a valid JSON array")
		}
		out["material_mappings"] = mm
	}
	if s := strings.TrimSpace(am2Str); s != "" {
		var am2 []any
		if err := json.Unmarshal([]byte(s), &am2); err != nil || am2 == nil {
			return nil, httpx.BadRequest("INVALID_AMS_MAPPING2", "ams_mapping2 must be a valid JSON array")
		}
		out["ams_mapping2"] = am2
	}
	return out, nil
}

// DownloadPrinterTimelapse streams a Bambu Lab SD card timelapse video to the browser in chunks.
func (h *Handler) DownloadPrinterTimelapse(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	filename, err := validatePrinterBaseName(r.URL.Query().Get("filename"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	prepRaw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_timelapse_prepare", map[string]any{
		"target":   target,
		"filename": filename,
	}, 120*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var prep struct {
		DownloadID string `json:"download_id"`
		SizeBytes  int64  `json:"size_bytes"`
		Filename   string `json:"filename"`
	}
	if err := json.Unmarshal(prepRaw, &prep); err != nil || prep.DownloadID == "" {
		httpx.WriteError(w, httpx.Internal("invalid timelapse_prepare response"))
		return
	}
	finished := false
	defer func() {
		if !finished {
			_, _ = h.hub.SendRequest(context.Background(), rec.dto.NodeID, "printer_timelapse_abort", map[string]any{
				"download_id": prep.DownloadID,
			}, 10*time.Second)
		}
	}()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", formatAttachmentDisposition(prep.Filename, "timelapse.avi"))
	if prep.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(prep.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)

	var offset int64
	for {
		chunkRaw, cErr := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_timelapse_read_chunk", map[string]any{
			"download_id": prep.DownloadID,
			"offset":      offset,
			"max_bytes":   printerChunkBytes,
		}, 30*time.Second)
		if cErr != nil {
			return
		}
		var ch struct {
			ChunkB64 string `json:"chunk_b64"`
			EOF      bool   `json:"eof"`
		}
		if json.Unmarshal(chunkRaw, &ch) != nil {
			return
		}
		if ch.ChunkB64 != "" {
			data, dErr := base64.StdEncoding.DecodeString(ch.ChunkB64)
			if dErr != nil {
				return
			}
			n, wErr := w.Write(data)
			if wErr != nil {
				return
			}
			offset += int64(n)
		}
		if ch.EOF {
			finished = true
			return
		}
	}
}

func (h *Handler) GetPrinterCameraSnapshot(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, rec.dto.NodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw, err := h.sendPrinterRPC(r.Context(), rec.dto.NodeID, "printer_camera_snapshot", map[string]any{
		"target": target,
	}, 20*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var out struct {
		JPEGB64             string          `json:"jpeg_b64"`
		UnsupportedSnapshot bool            `json:"unsupported_snapshot"`
		CameraInfo          json.RawMessage `json:"camera_info"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		httpx.WriteError(w, httpx.Internal("invalid camera snapshot payload"))
		return
	}
	if out.UnsupportedSnapshot || out.JPEGB64 == "" {
		httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
		return
	}
	imgBytes, err := base64.StdEncoding.DecodeString(out.JPEGB64)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("invalid snapshot base64"))
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(imgBytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(imgBytes)
}

func (h *Handler) LoadPrinterHMSCatalog(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		NodeID  string `json:"node_id"`
		JSONStr string `json:"json_str"`
		Lang    string `json:"lang"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := id.Parse(req.NodeID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "valid node_id is required"))
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	raw, err := h.sendPrinterRPC(r.Context(), nodeID, "printer_hms_load", map[string]any{
		"json_str": req.JSONStr,
		"lang":     req.Lang,
	}, 20*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) DecodePrinterHMS(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		NodeID string  `json:"node_id"`
		Attr   *uint64 `json:"attr"`
		Code   *uint64 `json:"code"`
		ECode  string  `json:"ecode"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := id.Parse(req.NodeID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "valid node_id is required"))
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	payload := map[string]any{"ecode": req.ECode}
	if req.Attr != nil {
		payload["attr"] = *req.Attr
	}
	if req.Code != nil {
		payload["code"] = *req.Code
	}
	raw, err := h.sendPrinterRPC(r.Context(), nodeID, "printer_hms_decode", payload, 15*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (h *Handler) BambuCloudAction(w http.ResponseWriter, r *http.Request) {
	h.proxyPrinterCloud(w, r, "bambulab", allowedBambuCloudActions, "printer_cloud_bambu")
}

func (h *Handler) FlashForgeCloudAction(w http.ResponseWriter, r *http.Request) {
	h.proxyPrinterCloud(w, r, "flashforge", allowedFFCloudActions, "printer_cloud_flashforge")
}

func (h *Handler) proxyPrinterCloud(w http.ResponseWriter, r *http.Request, brand string, allowlist map[string]bool, op string) {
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
	var req map[string]any
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	action, _ := req["action"].(string)
	if !allowlist[action] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ACTION", "unsupported cloud action"))
		return
	}
	rawNodeID, _ := req["node_id"].(string)
	nodeID, err := id.Parse(rawNodeID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "valid node_id is required"))
		return
	}
	if _, err := h.ensureNodeInWorkspace(r.Context(), wsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rpcPayload := map[string]any{
		"action": action,
	}
	if rawBase, exists := req["base_url"]; exists && rawBase != nil {
		baseStr, ok := rawBase.(string)
		if !ok {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BASE_URL", "base_url must be a string"))
			return
		}
		canonicalBase, bErr := validateCloudBaseURL(brand, baseStr)
		if bErr != nil {
			httpx.WriteError(w, bErr)
			return
		}
		if canonicalBase != "" {
			rpcPayload["base_url"] = canonicalBase
		}
	}
	if region, ok := req["region"].(string); ok && strings.TrimSpace(region) != "" {
		rpcPayload["region"] = strings.TrimSpace(region)
	}
	if token, ok := req["token"].(string); ok && strings.TrimSpace(token) != "" {
		rpcPayload["token"] = strings.TrimSpace(token)
	}
	if params, ok := req["params"]; ok && params != nil {
		rpcPayload["params"] = params
	}
	raw, err := h.sendPrinterRPC(r.Context(), nodeID, op, rpcPayload, 45*time.Second)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	// Never log passwords or cloud tokens in audit logs.
	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "printer.cloud."+brand, action, nil, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
