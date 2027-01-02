package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

const (
	defaultMaxEnvOps      = 256
	defaultEnvOpRingSize  = 256
	defaultEnvOpSubBuf    = 64
	defaultMaxSubsPerOp   = 16
	defaultEnvOpIdleTTL   = 30 * time.Minute
	defaultEnvOpKeepalive = 20 * time.Second
	envRPCTimeout         = 15 * time.Second
	maxEnvOverrides       = 256
)

var condaEnvNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// EnvOpState describes the current state of a remote Conda environment creation operation.
type EnvOpState struct {
	OperationID   uuid.UUID              `json:"operation_id"`
	WorkspaceID   uuid.UUID              `json:"workspace_id"`
	NodeID        uuid.UUID              `json:"node_id"`
	CreatedBy     uuid.UUID              `json:"created_by"`
	Mode          string                 `json:"mode"` // "shared" | "task"
	Name          string                 `json:"name"`
	PythonVersion string                 `json:"python_version"`
	TargetDir     string                 `json:"target_dir"`
	Stage         string                 `json:"stage"`
	ProgressPct   int                    `json:"progress_pct"`
	Message       string                 `json:"message,omitempty"`
	Error         string                 `json:"error,omitempty"`
	EnvPreset     *node.ComputeEnvPreset `json:"env_preset,omitempty"`
	Done          bool                   `json:"done"`
	UpdatedAt     time.Time              `json:"updated_at"`
}

// EnvOpProgressEvent is a single progress/log event streamed over SSE for an EnvOp.
type EnvOpProgressEvent struct {
	Seq         uint64                 `json:"seq,omitempty"`
	OperationID uuid.UUID              `json:"operation_id"`
	Stage       string                 `json:"stage"`
	ProgressPct int                    `json:"progress_pct"`
	Message     string                 `json:"message,omitempty"`
	LogChunk    string                 `json:"log_chunk,omitempty"`
	TargetDir   string                 `json:"target_dir,omitempty"`
	EnvPreset   *node.ComputeEnvPreset `json:"env_preset,omitempty"`
	Error       string                 `json:"error,omitempty"`
	Done        bool                   `json:"done"`
	Timestamp   time.Time              `json:"ts"`
}

type envOpSub struct {
	ch chan EnvOpProgressEvent
}

type envOpRecord struct {
	state   EnvOpState
	nextSeq uint64
	ring    []EnvOpProgressEvent
	subs    map[*envOpSub]struct{}
}

// EnvOpHub tracks bounded in-memory Conda environment operations and streams progress over SSE.
type EnvOpHub struct {
	mu      sync.Mutex
	ops     map[uuid.UUID]*envOpRecord
	maxOps  int
	ringCap int
	idleTTL time.Duration
}

// NewEnvOpHub creates a bounded EnvOpHub.
func NewEnvOpHub() *EnvOpHub {
	return &EnvOpHub{
		ops:     make(map[uuid.UUID]*envOpRecord),
		maxOps:  defaultMaxEnvOps,
		ringCap: defaultEnvOpRingSize,
		idleTTL: defaultEnvOpIdleTTL,
	}
}

func (h *EnvOpHub) evictIdleLocked(now time.Time, forceOne bool) {
	var oldestID uuid.UUID
	var oldestAt time.Time
	found := false
	for oid, rec := range h.ops {
		if len(rec.subs) > 0 || !rec.state.Done {
			continue
		}
		if now.Sub(rec.state.UpdatedAt) >= h.idleTTL {
			delete(h.ops, oid)
			continue
		}
		if forceOne && (!found || rec.state.UpdatedAt.Before(oldestAt)) {
			oldestID = oid
			oldestAt = rec.state.UpdatedAt
			found = true
		}
	}
	if forceOne && len(h.ops) >= h.maxOps && found {
		delete(h.ops, oldestID)
	}
}

// Register creates a new tracked operation state.
func (h *EnvOpHub) Register(st EnvOpState) error {
	now := time.Now().UTC()
	st.UpdatedAt = now
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.ops) >= h.maxOps {
		h.evictIdleLocked(now, true)
	}
	if len(h.ops) >= h.maxOps {
		return httpx.NewError(http.StatusTooManyRequests, "ENV_OP_BUSY", "too many active environment operations")
	}
	h.ops[st.OperationID] = &envOpRecord{
		state: st,
		ring:  make([]EnvOpProgressEvent, 0, 16),
		subs:  make(map[*envOpSub]struct{}),
	}
	return nil
}

// Remove deletes an operation record (e.g. if initial RPC dispatch fails).
func (h *EnvOpHub) Remove(opID uuid.UUID) {
	h.mu.Lock()
	delete(h.ops, opID)
	h.mu.Unlock()
}

// Get returns a snapshot of the operation state if present.
func (h *EnvOpHub) Get(opID uuid.UUID) (EnvOpState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.ops[opID]
	if !ok {
		return EnvOpState{}, false
	}
	return rec.state, true
}

// Publish verifies nodeID matches the registered operation (anti-spoof), appends the event
// to the bounded ring, updates state, and fans out non-blockingly to subscribers.
func (h *EnvOpHub) Publish(nodeID uuid.UUID, ev EnvOpProgressEvent) (EnvOpState, bool) {
	now := time.Now().UTC()
	if ev.Timestamp.IsZero() {
		ev.Timestamp = now
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.ops[ev.OperationID]
	if !ok || rec.state.NodeID != nodeID {
		return EnvOpState{}, false
	}
	if rec.state.Done && !ev.Done {
		return rec.state, false
	}

	if ev.Stage != "" {
		rec.state.Stage = ev.Stage
	}
	if ev.ProgressPct >= rec.state.ProgressPct || ev.Done {
		rec.state.ProgressPct = ev.ProgressPct
	}
	if ev.Message != "" {
		rec.state.Message = ev.Message
	}
	if ev.TargetDir != "" {
		rec.state.TargetDir = ev.TargetDir
	}
	if ev.EnvPreset != nil {
		cp := *ev.EnvPreset
		rec.state.EnvPreset = &cp
	}
	if ev.Error != "" {
		rec.state.Error = ev.Error
	}
	if ev.Done {
		rec.state.Done = true
	}
	rec.state.UpdatedAt = now

	rec.nextSeq++
	ev.Seq = rec.nextSeq
	if len(rec.ring) >= h.ringCap {
		copy(rec.ring, rec.ring[1:])
		rec.ring[len(rec.ring)-1] = ev
	} else {
		rec.ring = append(rec.ring, ev)
	}

	for sub := range rec.subs {
		select {
		case sub.ch <- ev:
		default:
			// Drop oldest to keep subscriber non-blocking.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
	return rec.state, true
}

// Subscribe atomically snapshots state + buffered events and registers a live channel.
func (h *EnvOpHub) Subscribe(opID uuid.UUID) (EnvOpState, []EnvOpProgressEvent, <-chan EnvOpProgressEvent, func(), bool) {
	h.mu.Lock()
	rec, ok := h.ops[opID]
	if !ok {
		h.mu.Unlock()
		return EnvOpState{}, nil, nil, func() {}, false
	}
	if len(rec.subs) >= defaultMaxSubsPerOp {
		h.mu.Unlock()
		return rec.state, nil, nil, func() {}, false
	}
	state := rec.state
	replay := make([]EnvOpProgressEvent, len(rec.ring))
	copy(replay, rec.ring)
	sub := &envOpSub{ch: make(chan EnvOpProgressEvent, defaultEnvOpSubBuf)}
	rec.subs[sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			if cur, exists := h.ops[opID]; exists {
				if _, present := cur.subs[sub]; present {
					delete(cur.subs, sub)
					close(sub.ch)
				}
			}
			h.mu.Unlock()
		})
	}
	return state, replay, sub.ch, unsub, true
}

type envOpProgressPayload struct {
	OperationID string                 `json:"operation_id"`
	Stage       string                 `json:"stage"`
	ProgressPct int                    `json:"progress_pct"`
	Message     string                 `json:"message,omitempty"`
	LogChunk    string                 `json:"log_chunk,omitempty"`
	TargetDir   string                 `json:"target_dir,omitempty"`
	EnvPreset   *node.ComputeEnvPreset `json:"env_preset,omitempty"`
	Error       string                 `json:"error,omitempty"`
	Done        bool                   `json:"done"`
}

func (h *Handler) handleEnvOpProgress(ctx context.Context, nodeID uuid.UUID, payload json.RawMessage) {
	if h.envOps == nil {
		return
	}
	var msg envOpProgressPayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	opID, err := id.Parse(strings.TrimSpace(msg.OperationID))
	if err != nil {
		return
	}
	st, ok := h.envOps.Publish(nodeID, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       strings.TrimSpace(msg.Stage),
		ProgressPct: msg.ProgressPct,
		Message:     msg.Message,
		LogChunk:    msg.LogChunk,
		TargetDir:   msg.TargetDir,
		EnvPreset:   msg.EnvPreset,
		Error:       truncateUTF8Prefix(msg.Error, maxErrorMessageBytes),
		Done:        msg.Done,
		Timestamp:   time.Now().UTC(),
	})
	if ok && st.Done {
		h.publishEvent(ctx, st.WorkspaceID, "compute.node.updated", nodeID, nil)
	}
}

func (h *Handler) checkHostRemoteEnvAllowed(ctx context.Context, nodeID uuid.UUID) error {
	if h.db == nil || h.db.ActivePool() == nil {
		return nil
	}
	var cfgRaw []byte
	err := h.db.QueryRow(ctx, `SELECT compute_config FROM nodes WHERE id = $1`, nodeID).Scan(&cfgRaw)
	if err != nil || len(cfgRaw) <= 2 {
		return nil
	}
	var cc node.ComputeConfig
	if json.Unmarshal(cfgRaw, &cc) == nil && cc.AllowRemoteEnvManage != nil && !*cc.AllowRemoteEnvManage {
		return httpx.Forbidden("ENV_MANAGE_HOST_DISABLED", "remote environment management is disabled on this compute node")
	}
	return nil
}

type setEnvsReadOnlyRequest struct {
	Overrides      map[string]bool `json:"overrides"`
	SetAllReadOnly *bool           `json:"set_all_readonly"`
}

// SetNodeEnvsReadOnly updates environment read-only overrides on a compute node via WS RPC.
func (h *Handler) SetNodeEnvsReadOnly(w http.ResponseWriter, r *http.Request) {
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
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkHostRemoteEnvAllowed(r.Context(), nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	var req setEnvsReadOnlyRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(req.Overrides) == 0 && req.SetAllReadOnly == nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_REQUEST", "overrides or set_all_readonly is required"))
		return
	}
	if len(req.Overrides) > maxEnvOverrides {
		httpx.WriteError(w, httpx.BadRequest("INVALID_REQUEST", "too many environment overrides"))
		return
	}
	for k := range req.Overrides {
		if strings.TrimSpace(k) == "" || len(k) > 160 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ENV_ID", "invalid environment id"))
			return
		}
	}

	rpcPayload := map[string]any{}
	if len(req.Overrides) > 0 {
		rpcPayload["overrides"] = req.Overrides
	}
	if req.SetAllReadOnly != nil {
		rpcPayload["set_all_readonly"] = *req.SetAllReadOnly
	}
	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_set_readonly", rpcPayload, envRPCTimeout)
	if rpcErr != nil {
		if errors.Is(rpcErr, node.ErrNodeOffline) {
			httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
			return
		}
		if errors.Is(rpcErr, node.ErrRPCTimeout) {
			httpx.WriteError(w, httpx.NewError(http.StatusGatewayTimeout, "NODE_TIMEOUT", "timed out updating environment read-only state"))
			return
		}
		httpx.WriteError(w, rpcErr)
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("ENV_SET_READONLY_FAILED", resp.Error))
		return
	}

	var parsed struct {
		Envs      []node.ComputeEnvPreset `json:"envs"`
		Overrides map[string]bool         `json:"env_read_only_overrides"`
	}
	if err := json.Unmarshal(resp.Payload, &parsed); err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "INVALID_AGENT_RESPONSE", "invalid env_set_readonly response"))
		return
	}

	if h.db != nil && h.db.ActivePool() != nil {
		if envsJSON, err := json.Marshal(parsed.Envs); err == nil {
			_, _ = h.db.Exec(r.Context(), `
				UPDATE nodes
				SET compute_capabilities = jsonb_set(COALESCE(compute_capabilities, '{}'::jsonb), '{envs}', $2::jsonb, true),
				    updated_at = NOW()
				WHERE id = $1
			`, nodeID, envsJSON)
		}
		if ovJSON, err := json.Marshal(parsed.Overrides); err == nil {
			_, _ = h.db.Exec(r.Context(), `
				UPDATE nodes
				SET compute_config = jsonb_set(COALESCE(compute_config, '{}'::jsonb), '{env_read_only_overrides}', $2::jsonb, true),
				    updated_at = NOW()
				WHERE id = $1
			`, nodeID, ovJSON)
		}
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.env.set_readonly", nodeID.String(), map[string]any{
		"override_count":   len(req.Overrides),
		"set_all_readonly": req.SetAllReadOnly,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "compute.node.updated", nodeID, nil)

	httpx.WriteJSON(w, http.StatusOK, parsed)
}

// RescanNodeEnvs triggers a fresh environment scan on a compute node.
func (h *Handler) RescanNodeEnvs(w http.ResponseWriter, r *http.Request) {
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
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_rescan", map[string]any{}, 30*time.Second)
	if rpcErr != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "ENV_RESCAN_FAILED", rpcErr.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("ENV_RESCAN_FAILED", resp.Error))
		return
	}

	var parsed struct {
		Envs           []node.ComputeEnvPreset `json:"envs"`
		CondaAvailable bool                    `json:"conda_available"`
		CondaBin       string                  `json:"conda_bin"`
		CUDAVersion    string                  `json:"cuda_version"`
	}
	if err := json.Unmarshal(resp.Payload, &parsed); err == nil && h.db != nil && h.db.ActivePool() != nil {
		patch := map[string]any{
			"envs":            parsed.Envs,
			"conda_available": parsed.CondaAvailable,
			"conda_bin":       parsed.CondaBin,
		}
		if parsed.CUDAVersion != "" {
			patch["cuda_version"] = parsed.CUDAVersion
		}
		if patchJSON, mErr := json.Marshal(patch); mErr == nil {
			_, _ = h.db.Exec(r.Context(), `
				UPDATE nodes
				SET compute_capabilities = COALESCE(compute_capabilities, '{}'::jsonb) || $2::jsonb,
				    updated_at = NOW()
				WHERE id = $1
			`, nodeID, patchJSON)
		}
	}

	h.publishEvent(r.Context(), wsID, "compute.node.updated", nodeID, nil)
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(resp.Payload))
}

type createCondaEnvRequest struct {
	Mode          string   `json:"mode"` // "shared" | "task"
	Name          string   `json:"name"`
	PythonVersion string   `json:"python_version"`
	CondaPackages []string `json:"conda_packages"`
	PipPackages   []string `json:"pip_packages"`
	TorchGPU      string   `json:"torch_gpu,omitempty"`
	ReadOnly      bool     `json:"read_only"`
}

func validateSharedCondaName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !condaEnvNamePattern.MatchString(name) || strings.Contains(name, "..") {
		return "", httpx.BadRequest("INVALID_ENV_NAME", "environment name must match [A-Za-z0-9][A-Za-z0-9._-]{0,63}")
	}
	lower := strings.ToLower(name)
	if lower == "base" || lower == "root" || lower == "venv" {
		return "", httpx.BadRequest("INVALID_ENV_NAME", "reserved environment name")
	}
	return name, nil
}

// CreateNodeCondaEnv initiates an interactive streaming Conda environment creation on a compute node.
func (h *Handler) CreateNodeCondaEnv(w http.ResponseWriter, r *http.Request) {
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
	if p.AuthKind != auth.AuthCookie {
		httpx.WriteError(w, httpx.Forbidden("SESSION_REQUIRED", "interactive session is required for this operation"))
		return
	}

	var req createCondaEnvRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "shared"
	}
	if mode != "shared" && mode != "task" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_MODE", "mode must be 'shared' or 'task'"))
		return
	}

	access, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, mode == "shared")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if mode == "shared" {
		if !access.IsAdmin {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "workspace admin role is required to create shared Conda environments"))
			return
		}
		if !access.Binding.AllowSharedCondaEnv {
			httpx.WriteError(w, httpx.Forbidden("SHARED_CONDA_DISABLED", "shared Conda environment creation is disabled for this workspace"))
			return
		}
	} else {
		if !access.Binding.AllowTaskCondaEnv {
			httpx.WriteError(w, httpx.Forbidden("TASK_CONDA_DISABLED", "per-task Conda environment creation is disabled for this workspace"))
			return
		}
	}

	if err := h.checkHostRemoteEnvAllowed(r.Context(), nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	pyVer, err := validatePythonVersion(req.PythonVersion)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	condaPkgs, err := validatePackageSpecs(req.CondaPackages)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pipPkgs, err := validatePackageSpecs(req.PipPackages)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	torchGPU, err := validateTorchGPUTag(req.TorchGPU)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	opID := id.New()
	var name, taskDir, targetDir string
	if mode == "shared" {
		name, err = validateSharedCondaName(req.Name)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		targetDir = "envs/conda/" + name
	} else {
		name = strings.TrimSpace(req.Name)
		if name == "" {
			name = "task"
		}
		taskDir = BuildTaskDir(time.Now().UTC(), name, opID)
		targetDir = taskDir
	}

	st := EnvOpState{
		OperationID:   opID,
		WorkspaceID:   wsID,
		NodeID:        nodeID,
		CreatedBy:     p.UserID,
		Mode:          mode,
		Name:          name,
		PythonVersion: pyVer,
		TargetDir:     targetDir,
		Stage:         "validating",
		ProgressPct:   2,
		Message:       "Starting Conda environment operation...",
		UpdatedAt:     time.Now().UTC(),
	}
	if err := h.envOps.Register(st); err != nil {
		httpx.WriteError(w, err)
		return
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_conda_create", map[string]any{
		"operation_id":   opID.String(),
		"mode":           mode,
		"name":           name,
		"task_dir":       taskDir,
		"python_version": pyVer,
		"conda_packages": condaPkgs,
		"pip_packages":   pipPkgs,
		"torch_gpu":      torchGPU,
		"read_only":      req.ReadOnly,
	}, envRPCTimeout)
	if rpcErr != nil || !resp.OK {
		h.envOps.Remove(opID)
		if rpcErr != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "CONDA_CREATE_FAILED", rpcErr.Error()))
			return
		}
		httpx.WriteError(w, httpx.BadRequest("CONDA_CREATE_FAILED", resp.Error))
		return
	}

	auditDetails := map[string]any{
		"operation_id":   opID.String(),
		"mode":           mode,
		"python_version": pyVer,
		"target_dir":     targetDir,
	}
	if torchGPU != "" {
		auditDetails["torch_gpu"] = torchGPU
	}
	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.env.conda_create", name, auditDetails, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusAccepted, st)
}

// DeleteNodeCondaEnv removes a managed shared Conda environment (conda:shared:<name>).
func (h *Handler) DeleteNodeCondaEnv(w http.ResponseWriter, r *http.Request) {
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
	rawEnvID := chi.URLParam(r, "envId")
	envID, err := url.PathUnescape(rawEnvID)
	if err != nil {
		envID = rawEnvID
	}
	envID = strings.TrimSpace(envID)
	if !strings.HasPrefix(envID, "conda:shared:") {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ENV_ID", "only managed shared Conda environments can be deleted"))
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.Binding.AllowSharedCondaEnv {
		httpx.WriteError(w, httpx.Forbidden("SHARED_CONDA_DISABLED", "shared Conda environment management is disabled for this workspace"))
		return
	}
	if err := h.checkHostRemoteEnvAllowed(r.Context(), nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_conda_delete", map[string]any{
		"env_id": envID,
	}, 30*time.Second)
	if rpcErr != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "CONDA_DELETE_FAILED", rpcErr.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("CONDA_DELETE_FAILED", resp.Error))
		return
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.env.conda_delete", envID, nil, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "compute.node.updated", nodeID, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) authorizeEnvOpAccess(ctx context.Context, wsID, nodeID, opID, userID uuid.UUID) (EnvOpState, error) {
	access, err := h.AuthorizeComputeAccess(ctx, wsID, nodeID, userID, false)
	if err != nil {
		return EnvOpState{}, err
	}
	st, ok := h.envOps.Get(opID)
	if !ok || st.WorkspaceID != wsID || st.NodeID != nodeID {
		return EnvOpState{}, httpx.NotFound("environment operation not found")
	}
	if !access.IsAdmin && st.CreatedBy != userID {
		return EnvOpState{}, httpx.Forbidden("FORBIDDEN", "not authorized to inspect this environment operation")
	}
	return st, nil
}

// GetEnvOp returns the latest snapshot of a Conda environment operation.
func (h *Handler) GetEnvOp(w http.ResponseWriter, r *http.Request) {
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
	opID, err := httpx.ParseUUIDParam(r, "opId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	st, err := h.authorizeEnvOpAccess(r.Context(), wsID, nodeID, opID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

// StreamEnvOpSSE streams live progress and logs for an interactive Conda environment operation.
func (h *Handler) StreamEnvOpSSE(w http.ResponseWriter, r *http.Request) {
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
	opID, err := httpx.ParseUUIDParam(r, "opId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.authorizeEnvOpAccess(r.Context(), wsID, nodeID, opID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "STREAM_UNSUPPORTED", "streaming not supported"))
		return
	}

	state, replay, ch, unsub, ok := h.envOps.Subscribe(opID)
	if !ok {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "STREAM_BUSY", "too many subscribers for this operation"))
		return
	}
	defer unsub()

	sinceSeq := parseEnvOpSinceSeq(r)
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	sentDone := false
	for _, ev := range replay {
		if sinceSeq > 0 && ev.Seq > 0 && ev.Seq <= sinceSeq {
			continue
		}
		if err := writeSSEEnvOpEvent(w, flusher, "progress", ev.Seq, ev); err != nil {
			return
		}
		if ev.Done {
			_ = writeSSEEnvOpEvent(w, flusher, "done", ev.Seq, ev)
			sentDone = true
			return
		}
	}
	if state.Done && !sentDone {
		_ = writeSSEEnvOpEvent(w, flusher, "done", 0, state)
		return
	}

	ticker := time.NewTicker(defaultEnvOpKeepalive)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !h.verifyStreamPrincipal(r.Context(), p) {
				return
			}
			if _, err := h.authorizeEnvOpAccess(r.Context(), wsID, nodeID, opID, p.UserID); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := writeSSEEnvOpEvent(w, flusher, "progress", ev.Seq, ev); err != nil {
				return
			}
			if ev.Done {
				_ = writeSSEEnvOpEvent(w, flusher, "done", ev.Seq, ev)
				return
			}
		}
	}
}

func parseEnvOpSinceSeq(r *http.Request) uint64 {
	raw := strings.TrimSpace(r.URL.Query().Get("since_seq"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func writeSSEEnvOpEvent(w http.ResponseWriter, flusher http.Flusher, event string, seq uint64, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if seq > 0 {
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, event, raw); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// CancelEnvOp sends compute.env_op_cancel to abort an in-progress Conda environment operation.
func (h *Handler) CancelEnvOp(w http.ResponseWriter, r *http.Request) {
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
	opID, err := httpx.ParseUUIDParam(r, "opId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if p.AuthKind != auth.AuthCookie {
		httpx.WriteError(w, httpx.Forbidden("SESSION_REQUIRED", "interactive session is required for this operation"))
		return
	}
	st, err := h.authorizeEnvOpAccess(r.Context(), wsID, nodeID, opID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if st.Done {
		httpx.WriteJSON(w, http.StatusOK, st)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_op_cancel", map[string]any{
		"operation_id": opID.String(),
	}, 10*time.Second)
	if rpcErr != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "CANCEL_FAILED", rpcErr.Error()))
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("CANCEL_FAILED", resp.Error))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(resp.Payload))
}

// GetNodeEnvPackages inspects installed packages inside a Python/Conda environment on a
// compute node and, when bundle_id is provided and cached on that node, returns its
// requirements.txt contents for client-side diffing.
func (h *Handler) GetNodeEnvPackages(w http.ResponseWriter, r *http.Request) {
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
	envID := strings.TrimSpace(r.URL.Query().Get("env_id"))
	if envID == "" || len(envID) > 160 || strings.ContainsAny(envID, "\r\n\t") {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ENV_ID", "valid env_id query parameter is required"))
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, false); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !nodeIsOnlineFn(h, nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	rpcPayload := map[string]any{
		"env_id": envID,
	}
	if rawBundleID := strings.TrimSpace(r.URL.Query().Get("bundle_id")); rawBundleID != "" && h.db != nil && h.db.ActivePool() != nil {
		bundleID, bErr := id.Parse(rawBundleID)
		if bErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BUNDLE_ID", "invalid bundle_id"))
			return
		}
		var sha, filename, storageMode string
		var bNodeID *uuid.UUID
		qErr := h.db.QueryRow(r.Context(), `
			SELECT sha256, filename, storage_mode, node_id
			FROM compute_bundles
			WHERE id = $1 AND workspace_id = $2
		`, bundleID, wsID).Scan(&sha, &filename, &storageMode, &bNodeID)
		if qErr == nil && (storageMode == "s3_stored" || (bNodeID != nil && *bNodeID == nodeID)) {
			rpcPayload["workspace_id"] = wsID.String()
			rpcPayload["bundle_id"] = bundleID.String()
			rpcPayload["bundle_sha256"] = sha
			rpcPayload["bundle_filename"] = filename
			if rawSub := strings.TrimSpace(r.URL.Query().Get("working_subdir")); rawSub != "" {
				wsSub, subErr := validateSafeRelSubdir(rawSub)
				if subErr != nil {
					httpx.WriteError(w, subErr)
					return
				}
				if wsSub != "" {
					rpcPayload["working_subdir"] = wsSub
				}
			}
		}
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.env_packages", rpcPayload, 20*time.Second)
	if rpcErr != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "ENV_PACKAGES_FAILED", rpcErr.Error()))
		return
	}
	if !resp.OK {
		if strings.Contains(strings.ToLower(resp.Error), "unsupported compute rpc") {
			httpx.WriteError(w, httpx.NewError(http.StatusNotImplemented, "ENV_PACKAGES_UNSUPPORTED", "compute node agent does not support package inspection yet"))
			return
		}
		httpx.WriteError(w, httpx.BadRequest("ENV_PACKAGES_FAILED", resp.Error))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(resp.Payload))
}
