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
	"strings"
	"time"

	"github.com/google/uuid"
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

// ListComputeSlicerNodes lists compute nodes enabled as OrcaSlicer engines in the workspace.
func (h *Handler) ListComputeSlicerNodes(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT n.id, n.name, b.display_name, n.status, n.os_name, n.arch, n.platform,
		       n.compute_config, n.compute_capabilities, b.enabled, b.allow_slicer
		FROM node_workspace_bindings b
		JOIN nodes n ON n.id = b.node_id
		WHERE b.workspace_id = $1
		  AND n.node_kind = 'compute'
		  AND b.enabled = TRUE
		  AND b.allow_slicer = TRUE
		  AND n.status <> 'revoked'
		ORDER BY n.status = 'online' DESC, COALESCE(NULLIF(b.display_name, ''), n.name) ASC, n.created_at DESC
	`, wsID)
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
	wsID, _, err := h.requireReadAccess(r)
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

// SliceWithComputeNode relays a 3D mesh to an enabled compute node running OrcaSlicer
// via single-use HMAC streaming transfer tickets (zero disk buffering on master).
func (h *Handler) SliceWithComputeNode(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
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
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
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

	filename := safeSliceFilename(header.Filename)
	sliceID := id.New()

	pullTicket, _, err := h.computeTransfers.CreatePullTicketWithTTL(compute.TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		Filename:    filename,
		MaxBytes:    maxWorkerSliceUploadBytes,
	}, io.NopCloser(io.LimitReader(file, maxWorkerSliceUploadBytes)), 2*time.Minute)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "TRANSFER_BUSY", err.Error()))
		return
	}

	outPR, outPW := io.Pipe()
	pushTicket, _, err := h.computeTransfers.CreatePushTicketWithTTL(compute.TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		Filename:    sliceOutputStem(filename) + ".gcode.3mf",
		MaxBytes:    maxWorkerSliceUploadBytes,
	}, outPW, 5*time.Minute)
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

	rpcCtx, cancelRPC := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancelRPC()

	type rpcResult struct {
		resp node.RPCResponse
		err  error
	}
	rpcCh := make(chan rpcResult, 1)
	go func() {
		resp, rpcErr := h.computeHub.SendRequest(rpcCtx, nodeID, "compute.slicer_slice", map[string]any{
			"slice_id":            sliceID.String(),
			"filename":            filename,
			"settings":            settings,
			"input_transfer_url":  "/api/v1/agent/compute/transfers/" + pullTicket,
			"output_transfer_url": "/api/v1/agent/compute/transfers/" + pushTicket,
			"max_input_bytes":     maxWorkerSliceUploadBytes,
			"max_output_bytes":    maxWorkerSliceUploadBytes,
			"timeout_sec":         180,
		}, 3*time.Minute)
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
		}
		rpcCh <- rpcResult{resp: resp, err: rpcErr}
	}()

	// Peek initial chunk before sending HTTP 200 so errors surface as clean JSON.
	firstBuf := make([]byte, 4096)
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
	outName := sliceOutputStem(filename) + outExt

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(outName, `"`, "_")))
	w.Header().Set("X-Slice-Stats", `{"engine":"orcaslicer","source":"compute"}`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(firstBuf[:n])
	if readErr == nil {
		_, _ = io.Copy(w, io.LimitReader(outPR, maxWorkerSliceUploadBytes-int64(n)))
	}
	<-rpcCh
}
