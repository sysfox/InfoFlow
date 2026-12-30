package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

func TestSanitizeAndBuildTaskDir(t *testing.T) {
	id := uuid.MustParse("12345678-1234-1234-1234-1234567890ab")
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	got := BuildTaskDir(now, "RL Training Run #1", id)
	want := "task/2026-12-30/RL-Training-Run-1-12345678-1234-1234-1234-1234567890ab"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	gotCN := BuildTaskDir(now, "强化学习测试/实验:v2", id)
	if !strings.HasPrefix(gotCN, "task/2026-12-30/强化学习测试-实验-v2-") || !strings.HasSuffix(gotCN, id.String()) {
		t.Fatalf("unexpected Chinese task dir: %q", gotCN)
	}

	gotTraversal := BuildTaskDir(now, "../../../etc/passwd", id)
	if strings.Contains(gotTraversal, "..") {
		t.Fatalf("traversal leaked into task dir: %q", gotTraversal)
	}

	gotEmpty := SanitizeTaskDirName("///   ...")
	if gotEmpty != "task" {
		t.Fatalf("expected fallback 'task', got %q", gotEmpty)
	}

	longName := strings.Repeat("a", 80)
	sanitizedLong := SanitizeTaskDirName(longName)
	if len([]rune(sanitizedLong)) != 48 {
		t.Fatalf("expected length cap 48, got %d", len([]rune(sanitizedLong)))
	}
}

func TestValidateJobSubmissionPerTaskConda(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{})
	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:               "ppo-task",
		Command:            "python train.py",
		CondaEnvMode:       "per_task",
		CondaPythonVersion: "3.12",
		CondaPackages:      []string{"numpy>=1.26", "pytorch"},
		CondaPipPackages:   []string{"torch", "genesis-world==1.4.5"},
		CondaTorchGPU:      "auto",
	}); err != nil {
		t.Fatalf("expected valid per_task submission with auto GPU torch, got %v", err)
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:             "bad-pip-pkg",
		Command:          "python train.py",
		CondaEnvMode:     "per_task",
		CondaPipPackages: []string{"--extra-index-url=http://evil"},
	}); err == nil {
		t.Fatal("expected error for option-injection conda_pip_packages spec")
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:               "ppo-task-cu124",
		Command:            "python train.py",
		CondaEnvMode:       "per_task",
		CondaPythonVersion: "3.11",
		CondaTorchGPU:      "CU124",
	}); err != nil {
		t.Fatalf("expected valid per_task submission with CU124 GPU torch, got %v", err)
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:          "bad-torch-url",
		Command:       "python train.py",
		CondaEnvMode:  "per_task",
		CondaTorchGPU: "https://evil.com",
	}); err == nil {
		t.Fatal("expected error for URL injection in conda_torch_gpu")
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:          "bad-torch-tag",
		Command:       "python train.py",
		CondaEnvMode:  "per_task",
		CondaTorchGPU: "cu999",
	}); err == nil {
		t.Fatal("expected error for unsupported CUDA tag")
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:               "bad-py",
		Command:            "python train.py",
		CondaEnvMode:       "per_task",
		CondaPythonVersion: "2.7",
	}); err == nil {
		t.Fatal("expected error for invalid python version")
	}

	if err := h.ValidateJobSubmission(SubmitJobRequest{
		Name:          "bad-pkg",
		Command:       "python train.py",
		CondaEnvMode:  "per_task",
		CondaPackages: []string{"--evil-flag"},
	}); err == nil {
		t.Fatal("expected error for option-injection package spec")
	}
}

func TestEnvOpHubRejectsSpoofedNodeAndReplaysEvents(t *testing.T) {
	hub := NewEnvOpHub()
	opID := uuid.New()
	nodeID := uuid.New()
	otherNode := uuid.New()

	if err := hub.Register(EnvOpState{
		OperationID: opID,
		WorkspaceID: uuid.New(),
		NodeID:      nodeID,
		CreatedBy:   uuid.New(),
		Mode:        "shared",
		Name:        "rl",
		Stage:       "validating",
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	if _, ok := hub.Publish(otherNode, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       "failed",
		Done:        true,
	}); ok {
		t.Fatal("expected spoofed node update to be rejected")
	}

	hub.Publish(nodeID, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       "solving",
		ProgressPct: 30,
		LogChunk:    "Solving...\n",
	})
	hub.Publish(nodeID, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       "succeeded",
		ProgressPct: 100,
		Done:        true,
	})

	st, replay, _, unsub, ok := hub.Subscribe(opID)
	defer unsub()
	if !ok {
		t.Fatal("expected subscribe to succeed")
	}
	if !st.Done || st.Stage != "succeeded" || len(replay) != 2 {
		t.Fatalf("unexpected state/replay: done=%v stage=%s replay=%d", st.Done, st.Stage, len(replay))
	}
	if replay[0].Seq != 1 || replay[1].Seq != 2 {
		t.Fatalf("expected monotonic seq 1,2, got %d,%d", replay[0].Seq, replay[1].Seq)
	}
}

func TestStreamEnvOpSSEResumesFromSinceSeqAndLastEventID(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	opID := uuid.New()

	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	defer func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
	}()
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID) (string, error) {
		return auth.RoleAdmin, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, w, n uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{NodeID: n, WorkspaceID: w, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	if err := h.envOps.Register(EnvOpState{
		OperationID: opID,
		WorkspaceID: wsID,
		NodeID:      nodeID,
		CreatedBy:   userID,
		Mode:        "shared",
		Name:        "mujoco-gpu",
		Stage:       "validating",
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	h.envOps.Publish(nodeID, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       "solving",
		ProgressPct: 30,
		LogChunk:    "first-chunk\n",
	})
	h.envOps.Publish(nodeID, EnvOpProgressEvent{
		OperationID: opID,
		Stage:       "succeeded",
		ProgressPct: 100,
		LogChunk:    "second-chunk\n",
		Done:        true,
	})

	makeReq := func(target, lastEventID string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("wsId", wsID.String())
		rctx.URLParams.Add("nodeId", nodeID.String())
		rctx.URLParams.Add("opId", opID.String())
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = auth.ContextWithPrincipal(ctx, auth.Principal{UserID: userID, AuthKind: auth.AuthCookie})
		return req.WithContext(ctx)
	}

	// since_seq=1 skips event 1 and emits event 2 + done
	rec1 := httptest.NewRecorder()
	h.StreamEnvOpSSE(rec1, makeReq("/stream?since_seq=1", ""))
	body1 := rec1.Body.String()
	if strings.Contains(body1, "first-chunk") {
		t.Fatalf("expected first-chunk to be skipped, got:\n%s", body1)
	}
	if !strings.Contains(body1, "id: 2\nevent: progress") || !strings.Contains(body1, "second-chunk") || !strings.Contains(body1, "event: done") {
		t.Fatalf("expected event 2 and done, got:\n%s", body1)
	}

	// Last-Event-ID: 1 behaves identically
	rec2 := httptest.NewRecorder()
	h.StreamEnvOpSSE(rec2, makeReq("/stream", "1"))
	body2 := rec2.Body.String()
	if strings.Contains(body2, "first-chunk") || !strings.Contains(body2, "second-chunk") || !strings.Contains(body2, "event: done") {
		t.Fatalf("unexpected Last-Event-ID replay:\n%s", body2)
	}

	// since_seq=2 on completed op still sends terminal done event
	rec3 := httptest.NewRecorder()
	h.StreamEnvOpSSE(rec3, makeReq("/stream?since_seq=2", ""))
	body3 := rec3.Body.String()
	if strings.Contains(body3, "first-chunk") || strings.Contains(body3, "second-chunk") {
		t.Fatalf("expected no duplicate progress chunks, got:\n%s", body3)
	}
	if !strings.Contains(body3, "event: done") {
		t.Fatalf("expected terminal done event, got:\n%s", body3)
	}
}

func TestGetNodeEnvPackages(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	origOnline := nodeIsOnlineFn
	origRPC := callNodeRPCFn
	defer func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
		nodeIsOnlineFn = origOnline
		callNodeRPCFn = origRPC
	}()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, w, n uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{NodeID: n, WorkspaceID: w, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	mode := "ok"
	callNodeRPCFn = func(_ *Handler, _ context.Context, _ uuid.UUID, op string, _ any, _ time.Duration) (node.RPCResponse, error) {
		if op != "compute.env_packages" {
			t.Fatalf("unexpected RPC op: %s", op)
		}
		if mode == "unsupported" {
			return node.RPCResponse{OK: false, Error: "unsupported compute RPC: compute.env_packages"}, nil
		}
		return node.RPCResponse{
			OK:      true,
			Payload: json.RawMessage(`{"env_id":"conda:shared:mujoco-gpu","env_name":"Conda (mujoco-gpu)","python_version":"3.11.18","torch_cuda":"12.8","cuda_available":true,"packages":[{"name":"torch","version":"2.11.0+cu128"}]}`),
		}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	makeReq := func(target string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("wsId", wsID.String())
		rctx.URLParams.Add("nodeId", nodeID.String())
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = auth.ContextWithPrincipal(ctx, auth.Principal{UserID: userID, AuthKind: auth.AuthCookie})
		return req.WithContext(ctx)
	}

	// Missing env_id -> 400
	recBad := httptest.NewRecorder()
	h.GetNodeEnvPackages(recBad, makeReq("/envs/packages"))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// Happy path -> 200
	recOK := httptest.NewRecorder()
	h.GetNodeEnvPackages(recOK, makeReq("/envs/packages?env_id=conda:shared:mujoco-gpu"))
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), "2.11.0+cu128") {
		t.Fatalf("expected 200 with torch payload, got %d: %s", recOK.Code, recOK.Body.String())
	}

	// Older agent unsupported RPC -> 501
	mode = "unsupported"
	rec501 := httptest.NewRecorder()
	h.GetNodeEnvPackages(rec501, makeReq("/envs/packages?env_id=conda:shared:mujoco-gpu"))
	if rec501.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 for unsupported RPC, got %d: %s", rec501.Code, rec501.Body.String())
	}
}

func TestSetNodeEnvsReadOnlyAndCreateCondaRBAC(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	adminID := uuid.New()
	memberID := uuid.New()

	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	origOnline := nodeIsOnlineFn
	origRPC := callNodeRPCFn
	defer func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
		nodeIsOnlineFn = origOnline
		callNodeRPCFn = origRPC
	}()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, uid uuid.UUID) (string, error) {
		if uid == adminID {
			return auth.RoleAdmin, nil
		}
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, w, n uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{
			NodeID:              n,
			WorkspaceID:         w,
			Enabled:             true,
			AllowTaskCondaEnv:   false,
			AllowSharedCondaEnv: true,
		}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }
	var lastCreatePayload map[string]any
	callNodeRPCFn = func(_ *Handler, _ context.Context, _ uuid.UUID, op string, payload any, _ time.Duration) (node.RPCResponse, error) {
		if op == "compute.env_set_readonly" {
			return node.RPCResponse{
				OK:      true,
				Payload: json.RawMessage(`{"envs":[{"id":"conda:rl","kind":"conda","name":"Conda (rl)","read_only":false}],"env_read_only_overrides":{"conda:rl":false}}`),
			}, nil
		}
		if op == "compute.env_conda_create" {
			if m, ok := payload.(map[string]any); ok {
				lastCreatePayload = m
			}
		}
		return node.RPCResponse{OK: true, Payload: json.RawMessage(`{}`)}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	makeReq := func(method, body string, uid uuid.UUID, kind string) *http.Request {
		req := httptest.NewRequest(method, "/x", bytes.NewBufferString(body))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("wsId", wsID.String())
		rctx.URLParams.Add("nodeId", nodeID.String())
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = auth.ContextWithPrincipal(ctx, auth.Principal{UserID: uid, AuthKind: kind})
		return req.WithContext(ctx)
	}

	// 1. PAT rejected on SetNodeEnvsReadOnly
	rec1 := httptest.NewRecorder()
	h.SetNodeEnvsReadOnly(rec1, makeReq(http.MethodPatch, `{"overrides":{"conda:rl":false}}`, adminID, auth.AuthPAT))
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for PAT, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// 2. Cookie admin succeeds on SetNodeEnvsReadOnly
	rec2 := httptest.NewRecorder()
	h.SetNodeEnvsReadOnly(rec2, makeReq(http.MethodPatch, `{"overrides":{"conda:rl":false}}`, adminID, auth.AuthCookie))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin cookie, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 3. Non-admin member cannot create shared Conda env
	rec3 := httptest.NewRecorder()
	h.CreateNodeCondaEnv(rec3, makeReq(http.MethodPost, `{"mode":"shared","name":"team"}`, memberID, auth.AuthCookie))
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member shared create, got %d: %s", rec3.Code, rec3.Body.String())
	}

	// 4. Disabled allow_task_conda_env blocks task Conda creation
	rec4 := httptest.NewRecorder()
	h.CreateNodeCondaEnv(rec4, makeReq(http.MethodPost, `{"mode":"task","name":"exp1"}`, memberID, auth.AuthCookie))
	if rec4.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when allow_task_conda_env=false, got %d: %s", rec4.Code, rec4.Body.String())
	}

	// 5. Admin can create shared Conda env and torch_gpu is forwarded normalized
	rec5 := httptest.NewRecorder()
	h.CreateNodeCondaEnv(rec5, makeReq(http.MethodPost, `{"mode":"shared","name":"team","python_version":"3.11","torch_gpu":"CU124"}`, adminID, auth.AuthCookie))
	if rec5.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for shared conda create, got %d: %s", rec5.Code, rec5.Body.String())
	}
	var createResp struct {
		Data EnvOpState `json:"data"`
	}
	if err := json.Unmarshal(rec5.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create response failed: %v", err)
	}
	if createResp.Data.UpdatedAt.IsZero() {
		t.Fatalf("expected non-zero updated_at in 202 response, got %s", rec5.Body.String())
	}
	if lastCreatePayload["torch_gpu"] != "cu124" {
		t.Fatalf("expected torch_gpu='cu124' forwarded in RPC, got %#v", lastCreatePayload["torch_gpu"])
	}

	// 6. Invalid torch_gpu rejected with 400
	rec6 := httptest.NewRecorder()
	h.CreateNodeCondaEnv(rec6, makeReq(http.MethodPost, `{"mode":"shared","name":"team-bad","python_version":"3.11","torch_gpu":"https://evil.example"}`, adminID, auth.AuthCookie))
	if rec6.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid torch_gpu, got %d: %s", rec6.Code, rec6.Body.String())
	}
}

func TestCapabilitiesNonVolatileFingerprint(t *testing.T) {
	base := node.ComputeCapabilities{
		GPUs: []node.GPUMetric{
			{Index: 0, Name: "RTX 4090", UtilPercent: 12, MemUsedMB: 2048, MemTotalMB: 24576, TempC: 45},
		},
		Envs: []node.ComputeEnvPreset{
			{ID: "venv", Kind: "venv", Name: "Workspace venv", IsDefault: true},
		},
		DiskFreeBytes:  1024,
		CondaAvailable: false,
	}
	baseFP := capabilitiesNonVolatileFingerprint(base)

	volatile := base
	volatile.DiskFreeBytes = 999999
	volatile.GPUs = []node.GPUMetric{
		{Index: 0, Name: "RTX 4090", UtilPercent: 98, MemUsedMB: 20000, MemTotalMB: 24576, TempC: 79},
	}
	if got := capabilitiesNonVolatileFingerprint(volatile); got != baseFP {
		t.Fatalf("expected volatile fields to produce same fingerprint:\nbase=%s\ngot =%s", baseFP, got)
	}

	envAdded := base
	envAdded.CondaAvailable = true
	envAdded.Envs = append([]node.ComputeEnvPreset(nil), base.Envs...)
	envAdded.Envs = append(envAdded.Envs, node.ComputeEnvPreset{
		ID: "conda:rl", Kind: "conda", Name: "Conda (rl)", ReadOnly: true,
	})
	if capabilitiesNonVolatileFingerprint(envAdded) == baseFP {
		t.Fatal("expected env addition / conda_available change to change fingerprint")
	}

	cudaChanged := base
	cudaChanged.CUDAVersion = "12.6"
	if capabilitiesNonVolatileFingerprint(cudaChanged) == baseFP {
		t.Fatal("expected cuda_version change to change fingerprint")
	}
}
