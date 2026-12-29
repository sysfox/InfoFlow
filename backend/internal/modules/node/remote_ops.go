package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
)

const maxFileTransferBytes = 10 << 20 // 10 MiB

var (
	validUnitRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9@_.\-]{0,255}$`)
	validSignalRe = map[string]bool{
		"SIGTERM": true,
		"SIGKILL": true,
		"SIGHUP":  true,
		"SIGINT":  true,
		"TERM":    true,
		"KILL":    true,
		"HUP":     true,
	}
	validServiceActions = map[string]bool{
		"start":   true,
		"stop":    true,
		"restart": true,
		"reload":  true,
		"enable":  true,
		"disable": true,
	}
)

func isValidSystemdUnit(unit string) bool {
	return validUnitRe.MatchString(unit) && !strings.Contains(unit, "..")
}

func sanitizeAttachmentFilename(rawName, fallback string) string {
	cleaned := strings.ReplaceAll(rawName, "\\", "/")
	cleaned = path.Base(strings.TrimSpace(cleaned))
	var b strings.Builder
	for _, r := range cleaned {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == ';' {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." || out == "/" {
		out = fallback
	}
	return out
}

func formatAttachmentDisposition(rawName, fallback string) string {
	clean := sanitizeAttachmentFilename(rawName, fallback)
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": clean})
	if cd == "" {
		return mime.FormatMediaType("attachment", map[string]string{"filename": fallback})
	}
	return cd
}

type execCommandRequest struct {
	Command    string `json:"command"`
	WorkingDir string `json:"working_dir"`
	TimeoutSec int    `json:"timeout_sec"`
}

func (h *Handler) requireNodeControl(r *http.Request, capability string) (wsID uuid.UUID, dto NodeDTO, p auth.Principal, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		return
	}
	p = auth.MustPrincipal(r.Context())
	if _, err = requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		return
	}
	dto, err = getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		return
	}
	if dto.Status == StatusRevoked {
		err = httpx.Forbidden("NODE_REVOKED", "node has been revoked")
		return
	}
	if dto.NodeKind == NodeKindCompute {
		if err = h.requireSystemAdmin(r.Context(), p.UserID, "system admin privileges are required to control compute nodes"); err != nil {
			return
		}
	}
	switch capability {
	case "lifecycle":
		if dto.NodeKind == NodeKindCompute && p.AuthKind != auth.AuthCookie {
			err = httpx.Forbidden("SESSION_REQUIRED", "interactive session is required to trigger compute node updates")
			return
		}
	case "host":
		if dto.NodeKind == NodeKindCompute && !dto.AllowRemoteExec && !dto.AllowTerminal {
			err = httpx.Forbidden("HOST_OPS_DISABLED", "host inspection is disabled on this compute node")
			return
		}
	case "exec":
		if !dto.AllowRemoteExec {
			err = httpx.Forbidden("EXEC_DISABLED", "remote command execution is disabled on this node")
			return
		}
	case "files":
		if !dto.AllowFileManage {
			err = httpx.Forbidden("FILES_DISABLED", "remote file management is disabled on this node")
			return
		}
	case "terminal":
		if !dto.AllowTerminal {
			err = httpx.Forbidden("TERMINAL_DISABLED", "remote terminal is disabled on this node")
			return
		}
	}
	if !h.hub.IsOnline(dto.ID) {
		err = httpx.Conflict("NODE_OFFLINE", "node is currently offline")
		return
	}
	return
}

// ExecCommand runs a single shell command on a node and records its result in node_task_runs.
func (h *Handler) ExecCommand(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "exec")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req execCommandRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" {
		httpx.WriteError(w, httpx.BadRequest("EMPTY_COMMAND", "command is required"))
		return
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 60
	} else if req.TimeoutSec > 3600 {
		req.TimeoutSec = 3600
	}

	run := h.executeAndRecordRun(r.Context(), wsID, nil, dto, req.Command, req.WorkingDir, req.TimeoutSec, &p.UserID, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, run)
}

type batchExecRequest struct {
	NodeIDs    []uuid.UUID `json:"node_ids"`
	NodeGroup  string      `json:"node_group"`
	Command    string      `json:"command"`
	WorkingDir string      `json:"working_dir"`
	TimeoutSec int         `json:"timeout_sec"`
}

// BatchExec runs a command concurrently across multiple nodes or a group.
func (h *Handler) BatchExec(w http.ResponseWriter, r *http.Request) {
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

	var req batchExecRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" {
		httpx.WriteError(w, httpx.BadRequest("EMPTY_COMMAND", "command is required"))
		return
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 60
	} else if req.TimeoutSec > 3600 {
		req.TimeoutSec = 3600
	}

	targets, err := h.resolveTargetNodes(r.Context(), wsID, req.NodeIDs, req.NodeGroup)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(targets) == 0 {
		httpx.WriteError(w, httpx.BadRequest("NO_TARGETS", "no matching nodes found"))
		return
	}

	results := make([]NodeTaskRunDTO, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	sourceIP := httpx.ClientIP(r)

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, nodeDTO NodeDTO) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = h.executeAndRecordRun(r.Context(), wsID, nil, nodeDTO, req.Command, req.WorkingDir, req.TimeoutSec, &p.UserID, sourceIP)
		}(i, target)
	}
	wg.Wait()

	httpx.WriteJSON(w, http.StatusOK, results)
}

func (h *Handler) ensureGatewayTargetNodes(ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	var computeCount int
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM nodes
		WHERE id = ANY($2::uuid[])
		  AND node_kind = 'compute'
		  AND (
			workspace_id = $1
			OR EXISTS (SELECT 1 FROM node_workspace_bindings b WHERE b.node_id = nodes.id AND b.workspace_id = $1)
		  )
	`, wsID, nodeIDs).Scan(&computeCount); err != nil {
		return err
	}
	if computeCount > 0 {
		return httpx.BadRequest("INVALID_NODE_KIND", "compute nodes are not supported by gateway tasks, monitors, or alerts")
	}
	return nil
}

func (h *Handler) resolveTargetNodes(ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID, group string) ([]NodeDTO, error) {
	group = strings.TrimSpace(group)
	rows, err := h.db.Query(ctx, `
		SELECT `+nodeSelectCols+`
		FROM nodes
		WHERE workspace_id = $1
		  AND node_kind = 'gateway'
		  AND status != 'revoked'
		  AND ($2::uuid[] IS NULL OR cardinality($2::uuid[]) = 0 OR id = ANY($2::uuid[]))
		  AND ($3 = '' OR node_group = $3)
		ORDER BY name ASC
	`, wsID, nodeIDs, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]NodeDTO, 0)
	for rows.Next() {
		dto, scanErr := h.scanNodeDTO(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, dto)
	}
	return out, rows.Err()
}

func (h *Handler) executeAndRecordRun(ctx context.Context, wsID uuid.UUID, taskID *uuid.UUID, nodeDTO NodeDTO, command, workingDir string, timeoutSec int, actorID *uuid.UUID, sourceIP string) NodeTaskRunDTO {
	runID := id.New()
	now := time.Now().UTC()
	run := NodeTaskRunDTO{
		ID:          runID,
		WorkspaceID: wsID,
		TaskID:      taskID,
		NodeID:      nodeDTO.ID,
		NodeName:    nodeDTO.Name,
		Command:     command,
		WorkingDir:  workingDir,
		Status:      "running",
		TriggeredBy: actorID,
		StartedAt:   &now,
		CreatedAt:   now,
	}

	if !nodeDTO.AllowRemoteExec {
		fin := time.Now().UTC()
		run.Status = "failed"
		run.Stderr = "remote command execution disabled on this node"
		run.FinishedAt = &fin
		h.persistTaskRun(ctx, run)
		return run
	}
	if !h.hub.IsOnline(nodeDTO.ID) {
		fin := time.Now().UTC()
		run.Status = "offline"
		run.Stderr = "node is offline"
		run.FinishedAt = &fin
		h.persistTaskRun(ctx, run)
		return run
	}

	_, _ = h.db.Exec(ctx, `
		INSERT INTO node_task_runs (id, workspace_id, task_id, node_id, command, working_dir, status, triggered_by, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'running', $7, $8)
	`, run.ID, run.WorkspaceID, run.TaskID, run.NodeID, run.Command, run.WorkingDir, run.TriggeredBy, run.StartedAt)

	rpcTimeout := time.Duration(timeoutSec+10) * time.Second
	resp, err := h.hub.SendRequest(ctx, nodeDTO.ID, "exec", ExecRequestPayload{
		Command:    command,
		WorkingDir: workingDir,
		TimeoutSec: timeoutSec,
	}, rpcTimeout)
	fin := time.Now().UTC()
	run.FinishedAt = &fin

	if err != nil {
		run.Status = "failed"
		run.Stderr = err.Error()
		run.DurationMS = fin.Sub(now).Milliseconds()
	} else if !resp.OK {
		run.Status = "failed"
		run.Stderr = resp.Error
		run.DurationMS = fin.Sub(now).Milliseconds()
	} else {
		var res ExecResultPayload
		if uErr := json.Unmarshal(resp.Payload, &res); uErr != nil {
			run.Status = "failed"
			run.Stderr = "malformed exec response: " + uErr.Error()
		} else {
			code := res.ExitCode
			run.ExitCode = &code
			run.Stdout = res.Stdout
			run.Stderr = res.Stderr
			run.DurationMS = res.DurationMS
			if res.TimedOut {
				run.Status = "timeout"
			} else if res.ExitCode == 0 {
				run.Status = "succeeded"
			} else {
				run.Status = "failed"
			}
		}
	}

	// Always persist final run status and audit record with a detached context so
	// caller disconnect after dispatch cannot leave runs stuck 'running' or drop audit trails.
	persistCtx, persistCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer persistCancel()

	_, _ = h.db.Exec(persistCtx, `
		UPDATE node_task_runs SET
			status = $2, exit_code = $3, stdout = $4, stderr = $5,
			duration_ms = $6, finished_at = $7
		WHERE id = $1
	`, run.ID, run.Status, run.ExitCode, run.Stdout, run.Stderr, run.DurationMS, run.FinishedAt)

	h.recordAudit(persistCtx, wsID, &nodeDTO.ID, actorID, "node.exec", truncate(command, 200), map[string]any{
		"run_id":      run.ID.String(),
		"status":      run.Status,
		"exit_code":   run.ExitCode,
		"duration_ms": run.DurationMS,
	}, sourceIP)

	return run
}

func (h *Handler) persistTaskRun(ctx context.Context, run NodeTaskRunDTO) {
	persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = h.db.Exec(persistCtx, `
		INSERT INTO node_task_runs (id, workspace_id, task_id, node_id, command, working_dir, status, exit_code, stdout, stderr, duration_ms, triggered_by, started_at, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, run.ID, run.WorkspaceID, run.TaskID, run.NodeID, run.Command, run.WorkingDir, run.Status, run.ExitCode, run.Stdout, run.Stderr, run.DurationMS, run.TriggeredBy, run.StartedAt, run.FinishedAt)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func validateRemotePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", httpx.BadRequest("INVALID_PATH", "path must not contain null bytes")
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		return "/", nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", httpx.BadRequest("INVALID_PATH", "path must be absolute")
	}
	return path.Clean(p), nil
}

// --- File Manager ---

func (h *Handler) ListFiles(w http.ResponseWriter, r *http.Request) {
	_, dto, _, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetPath, err := validateRemotePath(r.URL.Query().Get("path"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.proxyRPC(w, r, dto.ID, "file_list", map[string]any{"path": targetPath}, 20*time.Second)
}

func (h *Handler) ReadFile(w http.ResponseWriter, r *http.Request) {
	_, dto, _, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetPath, err := validateRemotePath(r.URL.Query().Get("path"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.proxyRPC(w, r, dto.ID, "file_read", map[string]any{"path": targetPath, "max_bytes": maxFileTransferBytes}, 30*time.Second)
}

type writeFileRequest struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	IsBase64  bool   `json:"is_base64"`
	ModeOctal string `json:"mode_octal"`
}

func (h *Handler) WriteFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req writeFileRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	cleanPath, err := validateRemotePath(req.Path)
	if err != nil || cleanPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid absolute file path is required"))
		return
	}
	var contentB64 string
	if req.IsBase64 {
		decoded, decErr := base64.StdEncoding.DecodeString(req.Content)
		if decErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BASE64", "invalid base64 content"))
			return
		}
		if len(decoded) > maxFileTransferBytes {
			httpx.WriteError(w, httpx.BadRequest("FILE_TOO_LARGE", "file exceeds 10 MiB limit"))
			return
		}
		contentB64 = req.Content
	} else {
		if len(req.Content) > maxFileTransferBytes {
			httpx.WriteError(w, httpx.BadRequest("FILE_TOO_LARGE", "file exceeds 10 MiB limit"))
			return
		}
		contentB64 = base64.StdEncoding.EncodeToString([]byte(req.Content))
	}

	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.write", cleanPath, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "file_write", map[string]any{
		"path":        cleanPath,
		"content_b64": contentB64,
		"mode_octal":  req.ModeOctal,
	}, 30*time.Second)
}

func (h *Handler) UploadFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))

	r.Body = http.MaxBytesReader(w, r.Body, maxFileTransferBytes+1024*1024)
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UPLOAD", "failed to parse upload form"))
		return
	}
	destPath, err := validateRemotePath(r.FormValue("path"))
	if err != nil || destPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid destination path is required"))
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "file field is required"))
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxFileTransferBytes+1))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(data) > maxFileTransferBytes {
		httpx.WriteError(w, httpx.BadRequest("FILE_TOO_LARGE", "file exceeds 10 MiB limit"))
		return
	}

	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.upload", destPath, map[string]any{
		"filename":   header.Filename,
		"size_bytes": len(data),
	}, httpx.ClientIP(r))

	h.proxyRPC(w, r, dto.ID, "file_write", map[string]any{
		"path":        destPath,
		"content_b64": base64.StdEncoding.EncodeToString(data),
	}, 60*time.Second)
}

func (h *Handler) DownloadFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	cleanPath, err := validateRemotePath(r.URL.Query().Get("path"))
	if err != nil || cleanPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid absolute file path is required"))
		return
	}
	resp, err := h.hub.SendRequest(r.Context(), dto.ID, "file_read", map[string]any{
		"path":      cleanPath,
		"max_bytes": maxFileTransferBytes,
	}, 60*time.Second)
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("RPC_FAILED", err.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("FILE_READ_FAILED", resp.Error))
		return
	}
	var payload struct {
		ContentB64 string `json:"content_b64"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(resp.Payload, &payload); err != nil {
		httpx.WriteError(w, httpx.Internal("invalid agent file response"))
		return
	}
	raw, err := base64.StdEncoding.DecodeString(payload.ContentB64)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("invalid base64 payload from agent"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.download", cleanPath, map[string]any{"size_bytes": len(raw)}, httpx.ClientIP(r))

	fallbackName := sanitizeAttachmentFilename(path.Base(cleanPath), "download")
	name := payload.Name
	if strings.TrimSpace(name) == "" {
		name = fallbackName
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", formatAttachmentDisposition(name, fallbackName))
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *Handler) MkdirFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	cleanPath, err := validateRemotePath(req.Path)
	if err != nil || cleanPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid directory path is required"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.mkdir", cleanPath, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "file_mkdir", map[string]any{"path": cleanPath}, 15*time.Second)
}

func (h *Handler) RenameFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	fromPath, err := validateRemotePath(req.From)
	if err != nil || fromPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid source path is required"))
		return
	}
	toPath, err := validateRemotePath(req.To)
	if err != nil || toPath == "/" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PATH", "valid destination path is required"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.rename", fromPath+" -> "+toPath, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "file_rename", map[string]any{"from": fromPath, "to": toPath}, 15*time.Second)
}

func (h *Handler) DeleteFile(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "files")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		var body struct {
			Path string `json:"path"`
		}
		if r.ContentLength > 0 {
			_ = httpx.DecodeJSON(r, &body)
			rawPath = body.Path
		}
	}
	cleanPath, err := validateRemotePath(rawPath)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if cleanPath == "/" {
		httpx.WriteError(w, httpx.Forbidden("PATH_FORBIDDEN", "refusing to delete root directory"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "file.delete", cleanPath, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "file_delete", map[string]any{"path": cleanPath}, 20*time.Second)
}

// --- Process & Systemd Services ---

func (h *Handler) ListProcesses(w http.ResponseWriter, r *http.Request) {
	_, dto, _, err := h.requireNodeControl(r, "host")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.proxyRPC(w, r, dto.ID, "process_list", nil, 15*time.Second)
}

func (h *Handler) SignalProcess(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "exec")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pidStr := chi.URLParam(r, "pid")
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PID", "pid must be an integer greater than 1"))
		return
	}
	var req struct {
		Signal string `json:"signal"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	sig := strings.ToUpper(strings.TrimSpace(req.Signal))
	if sig == "" {
		sig = "SIGTERM"
	}
	if !validSignalRe[sig] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_SIGNAL", "signal must be SIGTERM, SIGKILL, SIGHUP, or SIGINT"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "process.signal", pidStr, map[string]any{"signal": sig}, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "process_signal", map[string]any{"pid": pid, "signal": sig}, 15*time.Second)
}

func (h *Handler) ListServices(w http.ResponseWriter, r *http.Request) {
	_, dto, _, err := h.requireNodeControl(r, "host")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.proxyRPC(w, r, dto.ID, "service_list", nil, 20*time.Second)
}

func (h *Handler) ControlService(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "exec")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	unit := strings.TrimSpace(chi.URLParam(r, "name"))
	action := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "action")))
	if !isValidSystemdUnit(unit) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UNIT", "invalid systemd unit name"))
		return
	}
	if !validServiceActions[action] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ACTION", "action must be start, stop, restart, reload, enable, or disable"))
		return
	}
	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "service."+action, unit, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "service_action", map[string]any{"name": unit, "action": action}, 30*time.Second)
}

// --- Power / Agent Lifecycle ---

func (h *Handler) PowerAction(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "exec")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req struct {
		Action string `json:"action"` // restart_agent, reboot, shutdown, uninstall
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "restart_agent", "reboot", "shutdown", "uninstall":
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_ACTION", "action must be restart_agent, reboot, shutdown, or uninstall"))
		return
	}

	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "node.power."+action, dto.Name, nil, httpx.ClientIP(r))
	h.proxyRPC(w, r, dto.ID, "power", map[string]any{"action": action}, 15*time.Second)
}

func (h *Handler) proxyRPC(w http.ResponseWriter, r *http.Request, nodeID uuid.UUID, op string, payload any, timeout time.Duration) {
	resp, err := h.hub.SendRequest(r.Context(), nodeID, op, payload, timeout)
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("RPC_FAILED", err.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("AGENT_ERROR", resp.Error))
		return
	}
	var out any = map[string]any{}
	if len(resp.Payload) > 0 {
		out = json.RawMessage(resp.Payload)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
