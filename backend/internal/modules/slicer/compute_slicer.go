package slicer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/jackc/pgx/v5"
)

// ComputeHub is the minimal subset of *node.Hub required to run OrcaSlicer RPCs on compute nodes.
type ComputeHub interface {
	IsOnline(nodeID uuid.UUID) bool
	SendRequest(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (node.RPCResponse, error)
}

type computeSlicerRow struct {
	dto             ComputeSlicerNodeDTO
	bindingEnabled  bool
	bindingSlicerOn bool
}

var loadComputeSlicerRowFn = func(h *Handler, ctx context.Context, wsID, nodeID uuid.UUID) (computeSlicerRow, error) {
	return h.queryComputeSlicerNode(ctx, wsID, nodeID)
}

func (h *Handler) populateComputeSlicerMeta(row *computeSlicerRow, cfgRaw, capsRaw []byte) {
	row.dto.HostAllowSlicer = true
	if len(cfgRaw) > 2 {
		var cc node.ComputeConfig
		if json.Unmarshal(cfgRaw, &cc) == nil {
			row.dto.Paused = cc.Paused
			if cc.AllowSlicer != nil {
				row.dto.HostAllowSlicer = *cc.AllowSlicer
			}
		}
	}
	if len(capsRaw) > 2 {
		var caps node.ComputeCapabilities
		if json.Unmarshal(capsRaw, &caps) == nil && caps.Slicer != nil {
			row.dto.SlicerAvailable = caps.Slicer.Available
			row.dto.SlicerEngine = caps.Slicer.Engine
			row.dto.SlicerVersion = caps.Slicer.Version
		}
	}
	if row.dto.SlicerEngine == "" {
		row.dto.SlicerEngine = "orcaslicer"
	}
	if h.computeHub != nil {
		row.dto.Connected = h.computeHub.IsOnline(row.dto.ID)
		if row.dto.Connected && row.dto.Status == node.StatusOffline {
			row.dto.Status = node.StatusOnline
		}
	}
}

func (h *Handler) queryComputeSlicerNode(ctx context.Context, wsID, nodeID uuid.UUID) (computeSlicerRow, error) {
	var row computeSlicerRow
	var displayName string
	var cfgRaw, capsRaw []byte
	err := h.db.QueryRow(ctx, `
		SELECT n.id, n.name, b.display_name, n.status, n.os_name, n.arch, n.platform,
		       n.compute_config, n.compute_capabilities, b.enabled, b.allow_slicer
		FROM node_workspace_bindings b
		JOIN nodes n ON n.id = b.node_id
		WHERE b.workspace_id = $1 AND b.node_id = $2 AND n.node_kind = 'compute' AND n.status <> 'revoked'
	`, wsID, nodeID).Scan(
		&row.dto.ID, &row.dto.Name, &displayName, &row.dto.Status,
		&row.dto.OSName, &row.dto.Arch, &row.dto.Platform,
		&cfgRaw, &capsRaw, &row.bindingEnabled, &row.bindingSlicerOn,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return computeSlicerRow{}, httpx.NotFound("compute node not found")
		}
		return computeSlicerRow{}, err
	}
	if displayName != "" {
		row.dto.DisplayName = displayName
	} else {
		row.dto.DisplayName = row.dto.Name
	}
	h.populateComputeSlicerMeta(&row, cfgRaw, capsRaw)
	return row, nil
}

// listComputeSlicerNodesSQL lists slicer-enabled compute nodes bound to a workspace ($1).
// Non-manager members ($2 = false) only see nodes they were explicitly granted in
// compute_node_members ($3 = user id), matching compute.AuthorizeComputeAccess.
const listComputeSlicerNodesSQL = `
	SELECT n.id, n.name, b.display_name, n.status, n.os_name, n.arch, n.platform,
	       n.compute_config, n.compute_capabilities, b.enabled, b.allow_slicer
	FROM node_workspace_bindings b
	JOIN nodes n ON n.id = b.node_id
	WHERE b.workspace_id = $1
	  AND n.node_kind = 'compute'
	  AND b.enabled = TRUE
	  AND b.allow_slicer = TRUE
	  AND n.status <> 'revoked'
	  AND ($2::boolean OR EXISTS (
		SELECT 1 FROM compute_node_members m
		WHERE m.workspace_id = b.workspace_id AND m.node_id = b.node_id AND m.user_id = $3
	  ))
	ORDER BY n.status = 'online' DESC, COALESCE(NULLIF(b.display_name, ''), n.name) ASC, n.created_at DESC
`

// isComputeNodeMemberFn is overridable in tests.
var isComputeNodeMemberFn = compute.IsNodeMember

// requireComputeReadAccess authorizes workspace owner/admin/member callers and returns their role.
func (h *Handler) requireComputeReadAccess(r *http.Request) (uuid.UUID, auth.Principal, string, error) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, auth.Principal{}, "", err
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		return uuid.Nil, auth.Principal{}, "", err
	}
	return wsID, p, wsRole, nil
}

// requireComputeNodeAccess authorizes the caller for a specific compute node: workspace
// owners/admins always pass, while plain members need an explicit compute_node_members grant.
func (h *Handler) requireComputeNodeAccess(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	wsID, p, wsRole, err := h.requireComputeReadAccess(r)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if err := h.authorizeComputeNodeMember(r.Context(), wsRole, wsID, nodeID, p.UserID); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return wsID, nodeID, nil
}

func (h *Handler) authorizeComputeNodeMember(ctx context.Context, wsRole string, wsID, nodeID, userID uuid.UUID) error {
	if auth.IsWorkspaceManager(wsRole) {
		return nil
	}
	if wsRole != auth.RoleMember {
		return httpx.Forbidden("FORBIDDEN", "not authorized to access this compute node")
	}
	ok, err := isComputeNodeMemberFn(ctx, h.db, wsID, nodeID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.Forbidden("FORBIDDEN", "not authorized to access this compute node")
	}
	return nil
}

// ListComputeSlicerNodes lists compute nodes enabled as OrcaSlicer engines in the workspace.
func (h *Handler) ListComputeSlicerNodes(w http.ResponseWriter, r *http.Request) {
	wsID, p, wsRole, err := h.requireComputeReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rows, err := h.db.Query(r.Context(), listComputeSlicerNodesSQL, wsID, auth.IsWorkspaceManager(wsRole), p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]ComputeSlicerNodeDTO, 0)
	for rows.Next() {
		var row computeSlicerRow
		var displayName string
		var cfgRaw, capsRaw []byte
		if scanErr := rows.Scan(
			&row.dto.ID, &row.dto.Name, &displayName, &row.dto.Status,
			&row.dto.OSName, &row.dto.Arch, &row.dto.Platform,
			&cfgRaw, &capsRaw, &row.bindingEnabled, &row.bindingSlicerOn,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if displayName != "" {
			row.dto.DisplayName = displayName
		} else {
			row.dto.DisplayName = row.dto.Name
		}
		h.populateComputeSlicerMeta(&row, cfgRaw, capsRaw)
		items = append(items, row.dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

// CheckComputeSlicerHealth probes OrcaSlicer availability on an enabled compute node.
func (h *Handler) CheckComputeSlicerHealth(w http.ResponseWriter, r *http.Request) {
	wsID, nodeID, err := h.requireComputeNodeAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := loadComputeSlicerRowFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !row.bindingEnabled || !row.bindingSlicerOn {
		httpx.WriteError(w, httpx.Forbidden("SLICER_DISABLED", "OrcaSlicer engine is not enabled for this compute node"))
		return
	}

	now := time.Now().UTC()
	out := WorkerHealthResponse{
		Engine:    "orcaslicer",
		Status:    "offline",
		CheckedAt: now,
	}
	if h.computeHub == nil || !h.computeHub.IsOnline(nodeID) {
		out.Error = "compute node is offline"
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}

	rpcCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	resp, rpcErr := h.computeHub.SendRequest(rpcCtx, nodeID, "compute.slicer_health", map[string]any{}, 10*time.Second)
	if rpcErr != nil {
		out.Error = rpcErr.Error()
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	if !resp.OK {
		out.Error = resp.Error
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}

	var parsed struct {
		OK           bool                `json:"ok"`
		Enabled      bool                `json:"enabled"`
		Engine       string              `json:"engine"`
		Version      string              `json:"version"`
		Error        string              `json:"error"`
		InstallState *SlicerInstallState `json:"install_state"`
	}
	if err := json.Unmarshal(resp.Payload, &parsed); err != nil {
		out.Error = "invalid slicer health response"
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	out.OK = parsed.OK
	if parsed.Engine != "" {
		out.Engine = parsed.Engine
	}
	out.Version = parsed.Version
	out.Error = parsed.Error
	out.InstallState = parsed.InstallState
	if parsed.OK {
		out.Status = "online"
	} else if !parsed.Enabled {
		out.Status = "disabled"
	} else if parsed.InstallState != nil && (parsed.InstallState.Stage == "checking" || parsed.InstallState.Stage == "downloading" || parsed.InstallState.Stage == "extracting") {
		out.Status = "installing"
	} else {
		out.Status = "degraded"
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// InstallComputeSlicer asks an enabled online compute node to download and install managed OrcaSlicer.
func (h *Handler) InstallComputeSlicer(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := loadComputeSlicerRowFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !row.bindingEnabled || !row.bindingSlicerOn {
		httpx.WriteError(w, httpx.Forbidden("SLICER_DISABLED", "OrcaSlicer engine is not enabled for this compute node"))
		return
	}
	if !row.dto.HostAllowSlicer {
		httpx.WriteError(w, httpx.Forbidden("SLICER_HOST_DISABLED", "OrcaSlicer engine is disabled in node local settings"))
		return
	}
	if h.computeHub == nil || !h.computeHub.IsOnline(nodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "compute node is currently offline"))
		return
	}

	var req struct {
		Force bool `json:"force"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = httpx.DecodeJSON(r, &req)
	}

	rpcCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	resp, rpcErr := h.computeHub.SendRequest(rpcCtx, nodeID, "compute.slicer_install", map[string]any{
		"force": req.Force,
	}, 15*time.Second)
	if rpcErr != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "WORKER_UNREACHABLE", rpcErr.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("SLICER_INSTALL_FAILED", resp.Error))
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, json.RawMessage(resp.Payload))
}

func safeSliceFilename(raw string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	if base == "" || base == "." || base == "/" {
		return "model.stl"
	}
	return base
}

func sliceOutputStem(raw string) string {
	base := safeSliceFilename(raw)
	ext := filepath.Ext(base)
	if ext != "" && len(ext) < len(base) {
		return base[:len(base)-len(ext)]
	}
	return base
}

func parseOptionalArrange(raw string) (*bool, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return nil, nil
	}
	v, err := strconv.ParseBool(t)
	if err != nil {
		return nil, httpx.BadRequest("INVALID_ARRANGE", "arrange must be a boolean")
	}
	return &v, nil
}

const (
	defaultComputeSliceTimeoutSec = 180
	computeSliceRPCMargin         = 180 * time.Second
	computeSlicePullTicketTTL     = 3 * time.Minute
	computeSlicePushTicketTTL     = 7 * time.Minute
	maxSliceStatsHeaderBytes      = 4096
)

func buildComputeSliceRPCPayload(
	sliceID uuid.UUID,
	filename string,
	brand string,
	model string,
	arrange *bool,
	settings map[string]any,
	pullTicket string,
	pushTicket string,
) map[string]any {
	payload := map[string]any{
		"slice_id":            sliceID.String(),
		"filename":            filename,
		"settings":            settings,
		"input_transfer_url":  "/api/v1/agent/compute/transfers/" + pullTicket,
		"output_transfer_url": "/api/v1/agent/compute/transfers/" + pushTicket,
		"max_input_bytes":     maxWorkerSliceUploadBytes,
		"max_output_bytes":    maxWorkerSliceUploadBytes,
		"timeout_sec":         defaultComputeSliceTimeoutSec,
	}
	if b := strings.ToLower(strings.TrimSpace(brand)); b != "" {
		if len(b) > 64 {
			b = b[:64]
		}
		payload["brand"] = b
	}
	if m := strings.TrimSpace(model); m != "" {
		if len(m) > 128 {
			m = m[:128]
		}
		payload["model"] = m
	}
	if arrange != nil {
		payload["arrange"] = *arrange
	}
	return payload
}

func parseGcodeDurationSeconds(raw string) (int64, bool) {
	var total int64
	matched := false
	for _, tok := range strings.Fields(raw) {
		switch {
		case strings.HasSuffix(tok, "d"):
			n, err := strconv.ParseInt(strings.TrimSuffix(tok, "d"), 10, 64)
			if err != nil || n < 0 {
				return 0, false
			}
			total += n * 86400
			matched = true
		case strings.HasSuffix(tok, "h"):
			n, err := strconv.ParseInt(strings.TrimSuffix(tok, "h"), 10, 64)
			if err != nil || n < 0 {
				return 0, false
			}
			total += n * 3600
			matched = true
		case strings.HasSuffix(tok, "m"):
			n, err := strconv.ParseInt(strings.TrimSuffix(tok, "m"), 10, 64)
			if err != nil || n < 0 {
				return 0, false
			}
			total += n * 60
			matched = true
		case strings.HasSuffix(tok, "s"):
			n, err := strconv.ParseInt(strings.TrimSuffix(tok, "s"), 10, 64)
			if err != nil || n < 0 {
				return 0, false
			}
			total += n
			matched = true
		}
	}
	return total, matched
}

func mergeSliceStatsMap(stats map[string]any, raw json.RawMessage) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	if e, ok := parsed["engine"].(string); ok && strings.TrimSpace(e) != "" {
		stats["engine"] = strings.TrimSpace(e)
	}
	if v, ok := parsed["version"].(string); ok && strings.TrimSpace(v) != "" {
		stats["version"] = strings.TrimSpace(v)
	}
	if f, ok := parsed["filename"].(string); ok && strings.TrimSpace(f) != "" {
		stats["filename"] = strings.TrimSpace(f)
	}
	for _, key := range []string{"bytes", "layerCount", "estimatedSeconds", "filamentWeightG", "filamentLengthMm"} {
		if val, exists := parsed[key]; exists && val != nil {
			stats[key] = val
		}
	}
	if _, ok := stats["layerCount"]; !ok {
		if val, exists := parsed["layer_count"]; exists && val != nil {
			stats["layerCount"] = val
		}
	}
	if _, ok := stats["estimatedSeconds"]; !ok {
		if val, exists := parsed["estimated_seconds"]; exists && val != nil {
			stats["estimatedSeconds"] = val
		}
	}
	if _, ok := stats["filamentWeightG"]; !ok {
		if val, exists := parsed["filament_weight_g"]; exists && val != nil {
			stats["filamentWeightG"] = val
		}
	}
	if _, ok := stats["filamentLengthMm"]; !ok {
		if val, exists := parsed["filament_length_mm"]; exists && val != nil {
			stats["filamentLengthMm"] = val
		}
	}
}

func buildComputeSliceStats(row computeSlicerRow, rpcPayload json.RawMessage, firstChunk []byte, isZip bool) string {
	return buildComputeSliceStatsWithHeader(row, rpcPayload, nil, firstChunk, isZip)
}

func buildComputeSliceStatsWithHeader(row computeSlicerRow, rpcPayload, pushHeaderStats json.RawMessage, firstChunk []byte, isZip bool) string {
	engine := strings.TrimSpace(row.dto.SlicerEngine)
	if engine == "" {
		engine = "orcaslicer"
	}
	stats := map[string]any{
		"engine": engine,
		"source": "compute",
	}
	if ver := strings.TrimSpace(row.dto.SlicerVersion); ver != "" {
		stats["version"] = ver
	}

	mergeSliceStatsMap(stats, pushHeaderStats)
	mergeSliceStatsMap(stats, rpcPayload)

	if !isZip && len(firstChunk) > 0 {
		for _, line := range strings.Split(string(firstChunk), "\n") {
			t := strings.TrimSpace(line)
			if !strings.HasPrefix(t, ";") {
				continue
			}
			body := strings.TrimSpace(strings.TrimLeft(t, ";"))
			if _, ok := stats["layerCount"]; !ok {
				if rest, found := strings.CutPrefix(body, "total layer number:"); found {
					if n, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil && n >= 0 {
						stats["layerCount"] = n
					}
				}
			}
			if _, ok := stats["estimatedSeconds"]; !ok {
				if idx := strings.Index(body, "estimated printing time"); idx >= 0 {
					if eq := strings.Index(body[idx:], "="); eq >= 0 {
						if sec, ok := parseGcodeDurationSeconds(body[idx+eq+1:]); ok {
							stats["estimatedSeconds"] = sec
						}
					}
				}
			}
		}
	}

	encoded, err := json.Marshal(stats)
	if err != nil {
		return `{"engine":"orcaslicer","source":"compute"}`
	}
	return string(encoded)
}

type computeSliceRPCResult struct {
	resp node.RPCResponse
	err  error
}

// tryConsumeSliceRPC drains rpcCh without blocking and returns (payload, done).
// When done is true, the caller MUST NOT read from rpcCh again even if payload is nil.
func tryConsumeSliceRPC(rpcCh <-chan computeSliceRPCResult) (json.RawMessage, bool) {
	select {
	case res := <-rpcCh:
		if res.err == nil && res.resp.OK {
			return res.resp.Payload, true
		}
		return nil, true
	default:
		return nil, false
	}
}

// SliceWithComputeNode relays a 3D mesh to an enabled compute node running OrcaSlicer
// via single-use HMAC streaming transfer tickets (zero disk buffering on master).
func (h *Handler) SliceWithComputeNode(w http.ResponseWriter, r *http.Request) {
	wsID, nodeID, err := h.requireComputeNodeAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := loadComputeSlicerRowFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !row.bindingEnabled || !row.bindingSlicerOn {
		httpx.WriteError(w, httpx.Forbidden("SLICER_DISABLED", "OrcaSlicer engine is not enabled for this compute node"))
		return
	}
	if !row.dto.HostAllowSlicer {
		httpx.WriteError(w, httpx.Forbidden("SLICER_HOST_DISABLED", "OrcaSlicer engine is disabled in node local settings"))
		return
	}
	if row.dto.Paused {
		httpx.WriteError(w, httpx.Conflict("NODE_PAUSED", "compute node is currently paused"))
		return
	}
	if h.computeHub == nil || h.computeTransfers == nil {
		httpx.WriteError(w, httpx.Internal("compute slicer bridge is not configured"))
		return
	}
	if !h.computeHub.IsOnline(nodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "compute node is currently offline"))
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(computeSlicePushTicketTTL))
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkerSliceUploadBytes)

	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UPLOAD", "failed to parse multipart upload: "+err.Error()))
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "file field is required"))
		return
	}
	defer file.Close()

	settings := map[string]any{}
	if rawSettings := strings.TrimSpace(r.FormValue("settings")); rawSettings != "" {
		if len(rawSettings) > maxPresetSettingsBytes {
			httpx.WriteError(w, httpx.BadRequest("SETTINGS_TOO_LARGE", "settings JSON exceeds 256 KiB limit"))
			return
		}
		if err := json.Unmarshal([]byte(rawSettings), &settings); err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SETTINGS", "settings must be a valid JSON object"))
			return
		}
	}

	brand := r.FormValue("brand")
	model := r.FormValue("model")
	arrange, err := parseOptionalArrange(r.FormValue("arrange"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	filename := safeSliceFilename(header.Filename)
	sliceID := id.New()

	pullTicket, _, err := h.computeTransfers.CreatePullTicketWithTTL(compute.TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		Filename:    filename,
		MaxBytes:    maxWorkerSliceUploadBytes,
	}, io.NopCloser(io.LimitReader(file, maxWorkerSliceUploadBytes)), computeSlicePullTicketTTL)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "TRANSFER_BUSY", err.Error()))
		return
	}

	var pushMetaMu sync.Mutex
	var pushStatsHeader json.RawMessage
	var pushFilename string
	outPR, outPW := io.Pipe()
	pushTicket, _, err := h.computeTransfers.CreatePushTicketWithHeaders(compute.TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		Filename:    sliceOutputStem(filename) + ".gcode.3mf",
		MaxBytes:    maxWorkerSliceUploadBytes,
	}, outPW, computeSlicePushTicketTTL, func(hdr http.Header) {
		pushMetaMu.Lock()
		defer pushMetaMu.Unlock()
		if raw := strings.TrimSpace(hdr.Get("X-Slice-Stats")); raw != "" && len(raw) <= maxSliceStatsHeaderBytes && json.Valid([]byte(raw)) {
			pushStatsHeader = json.RawMessage(raw)
		}
		if fn := strings.TrimSpace(hdr.Get("X-Slice-Filename")); fn != "" && len(fn) <= 200 {
			pushFilename = safeSliceFilename(fn)
		}
	})
	if err != nil {
		_ = outPR.Close()
		_ = outPW.Close()
		h.computeTransfers.Abort(pullTicket, errors.New("failed to allocate output transfer"))
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "TRANSFER_BUSY", err.Error()))
		return
	}

	defer func() {
		_ = outPR.Close()
		h.computeTransfers.Abort(pullTicket, errors.New("slice request ended"))
		h.computeTransfers.Abort(pushTicket, errors.New("slice request ended"))
	}()

	rpcTimeout := time.Duration(defaultComputeSliceTimeoutSec)*time.Second + computeSliceRPCMargin
	rpcCtx, cancelRPC := context.WithTimeout(r.Context(), rpcTimeout)
	defer cancelRPC()

	ctxDone := make(chan struct{})
	go func() {
		select {
		case <-rpcCtx.Done():
			errObj := rpcCtx.Err()
			h.computeTransfers.Abort(pullTicket, errObj)
			h.computeTransfers.Abort(pushTicket, errObj)
			_ = outPW.CloseWithError(errObj)
		case <-ctxDone:
		}
	}()
	defer close(ctxDone)

	rpcCh := make(chan computeSliceRPCResult, 1)
	go func() {
		rpcPayload := buildComputeSliceRPCPayload(sliceID, filename, brand, model, arrange, settings, pullTicket, pushTicket)
		resp, rpcErr := h.computeHub.SendRequest(rpcCtx, nodeID, "compute.slicer_slice", rpcPayload, rpcTimeout)
		if rpcErr != nil {
			h.computeTransfers.Abort(pullTicket, rpcErr)
			h.computeTransfers.Abort(pushTicket, rpcErr)
			_ = outPW.CloseWithError(rpcErr)
		} else if !resp.OK {
			msg := resp.Error
			if msg == "" {
				msg = "compute node OrcaSlicer failed"
			}
			errObj := errors.New(msg)
			h.computeTransfers.Abort(pullTicket, errObj)
			h.computeTransfers.Abort(pushTicket, errObj)
			_ = outPW.CloseWithError(errObj)
		} else {
			// If the agent returned OK without completing the push upload, unblock outPR.Read immediately.
			incompleteErr := errors.New("compute node completed slice RPC without finishing output upload")
			h.computeTransfers.Abort(pushTicket, incompleteErr)
			_ = outPW.CloseWithError(incompleteErr)
		}
		rpcCh <- computeSliceRPCResult{resp: resp, err: rpcErr}
	}()

	// Peek initial chunk before sending HTTP 200 so errors surface as clean JSON
	// and plain G-code header metadata can be propagated in X-Slice-Stats without buffering the file.
	firstBuf := make([]byte, 8192)
	n, readErr := outPR.Read(firstBuf)
	if n == 0 {
		res := <-rpcCh
		if res.err != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "WORKER_UNREACHABLE", res.err.Error()))
			return
		}
		if !res.resp.OK {
			httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "SLICER_FAILED", res.resp.Error))
			return
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "SLICER_STREAM_FAILED", readErr.Error()))
			return
		}
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "SLICER_EMPTY", "compute node returned empty slice output"))
		return
	}

	isZip := n >= 2 && bytes.HasPrefix(firstBuf[:n], []byte{'P', 'K'})
	outExt := ".gcode"
	contentType := "text/plain; charset=utf-8"
	if isZip {
		outExt = ".gcode.3mf"
		contentType = "application/vnd.ms-package.3dmanufacturing-3dmodel+xml"
	}
	pushMetaMu.Lock()
	capturedStats := pushStatsHeader
	capturedFilename := pushFilename
	pushMetaMu.Unlock()

	outName := sliceOutputStem(filename) + outExt
	if capturedFilename != "" && strings.HasSuffix(strings.ToLower(capturedFilename), outExt) {
		outName = capturedFilename
	}

	earlyRPCPayload, rpcDone := tryConsumeSliceRPC(rpcCh)

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(outName, `"`, "_")))
	w.Header().Set("X-Slice-Stats", buildComputeSliceStatsWithHeader(row, earlyRPCPayload, capturedStats, firstBuf[:n], isZip))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(firstBuf[:n])
	if readErr == nil {
		_, _ = io.Copy(w, io.LimitReader(outPR, maxWorkerSliceUploadBytes-int64(n)))
	}
	if !rpcDone {
		<-rpcCh
	}
}
