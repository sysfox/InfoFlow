package mcp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
)

type recordedAudit struct {
	wsID        uuid.UUID
	nodeID      *uuid.UUID
	actorUserID *uuid.UUID
	action      string
	target      string
	details     map[string]any
	sourceIP    string
}

type fakeComputeService struct {
	activeUsers map[uuid.UUID]bool
	roles       map[string]string
	bindings    map[string]compute.WorkspaceBindingDTO
	members     map[string]bool
	nodes       []compute.ComputeNodeDTO
	queue       []any
	jobs        map[uuid.UUID]compute.JobDTO
	logsResp    compute.JobLogsDTO
	artifacts   compute.ArtifactListDTO
	artText     string
	signedURL   string
	signedExp   time.Time

	lastLogsTailLines int
	lastLogsMaxBytes  int
	lastReadMaxBytes  int64
	lastReadPath      string
	lastListArtPath   string
	lastSignPath      string

	lastBundleFilename string
	lastBundleSizeHint int64
	lastBundleBytes    []byte
	bundleCallCount    int
	bundleErr          error

	nodeOnline        bool
	s3WriteEnabled    bool
	uploadURL         string
	uploadURLExp      time.Time
	lastUploadURLName string
	lastUploadURLSize int64
	s3InitResp        compute.InitS3BundleResponse
	s3InitCount       int
	s3CompleteBundle  compute.BundleDTO
	s3CompleteCount   int
	lastS3CompleteID  uuid.UUID

	lastCreateSource string
	lastCreateReq    compute.SubmitJobRequest
	createCallCount  int

	cancelCallCount  int
	loadJobCallCount int
	audits           []recordedAudit
}

func newFakeComputeService() *fakeComputeService {
	return &fakeComputeService{
		activeUsers:  make(map[uuid.UUID]bool),
		roles:        make(map[string]string),
		bindings:     make(map[string]compute.WorkspaceBindingDTO),
		members:      make(map[string]bool),
		jobs:         make(map[uuid.UUID]compute.JobDTO),
		signedURL:    "/api/v1/workspaces/ws/compute/jobs/job/artifacts/signed?token=secret-token",
		signedExp:    time.Now().UTC().Add(10 * time.Minute),
		nodeOnline:   true,
		uploadURL:    "/api/v1/workspaces/ws/compute/nodes/node/bundles/signed?token=upload-secret-token",
		uploadURLExp: time.Now().UTC().Add(15 * time.Minute),
	}
}

func keyWSUser(wsID, userID uuid.UUID) string {
	return wsID.String() + ":" + userID.String()
}

func keyWSNode(wsID, nodeID uuid.UUID) string {
	return wsID.String() + ":" + nodeID.String()
}

func keyWSNodeUser(wsID, nodeID, userID uuid.UUID) string {
	return wsID.String() + ":" + nodeID.String() + ":" + userID.String()
}

func (f *fakeComputeService) CheckUserActive(_ context.Context, userID uuid.UUID) (bool, error) {
	active, ok := f.activeUsers[userID]
	if !ok {
		return false, nil
	}
	return active, nil
}

func (f *fakeComputeService) AuthorizeWorkspaceMember(_ context.Context, wsID, userID uuid.UUID) (string, error) {
	role, ok := f.roles[keyWSUser(wsID, userID)]
	if !ok {
		return "", httpx.NotFound("workspace not found")
	}
	if role != auth.RoleOwner && role != auth.RoleAdmin && role != auth.RoleMember {
		return "", httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes")
	}
	return role, nil
}

func (f *fakeComputeService) AuthorizeComputeAccess(_ context.Context, wsID, nodeID, userID uuid.UUID, requireAdmin bool) (compute.ComputeAccess, error) {
	role, ok := f.roles[keyWSUser(wsID, userID)]
	if !ok {
		return compute.ComputeAccess{}, httpx.NotFound("workspace not found")
	}
	if role != auth.RoleOwner && role != auth.RoleAdmin && role != auth.RoleMember {
		return compute.ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes")
	}
	b, ok := f.bindings[keyWSNode(wsID, nodeID)]
	if !ok {
		return compute.ComputeAccess{}, httpx.NotFound("compute node not found")
	}
	isAdmin := auth.IsWorkspaceManager(role)
	if !isAdmin {
		if requireAdmin {
			return compute.ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "workspace owner or admin role is required")
		}
		if !f.members[keyWSNodeUser(wsID, nodeID, userID)] {
			return compute.ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "not authorized to access this compute node")
		}
	}
	if !b.Enabled && !requireAdmin {
		return compute.ComputeAccess{}, httpx.Forbidden("NODE_DISABLED", "compute node binding is disabled for this workspace")
	}
	return compute.ComputeAccess{
		WorkspaceRole:  role,
		IsAdmin:        isAdmin,
		CanSubmit:      b.Enabled,
		AllowMCP:       b.Enabled && b.AllowMCP,
		AllowMCPSubmit: b.Enabled && b.AllowMCP && b.AllowMCPSubmit,
		Binding:        b,
	}, nil
}

func (f *fakeComputeService) ListComputeNodesForMCP(_ context.Context, wsID, userID uuid.UUID) ([]compute.ComputeNodeDTO, error) {
	role, ok := f.roles[keyWSUser(wsID, userID)]
	if !ok {
		return nil, httpx.NotFound("workspace not found")
	}
	if role != auth.RoleOwner && role != auth.RoleAdmin && role != auth.RoleMember {
		return nil, httpx.Forbidden("FORBIDDEN", "guests cannot access compute nodes")
	}
	isAdmin := auth.IsWorkspaceManager(role)
	out := make([]compute.ComputeNodeDTO, 0)
	for _, n := range f.nodes {
		b, ok := f.bindings[keyWSNode(wsID, n.ID)]
		if !ok || !b.Enabled || !b.AllowMCP {
			continue
		}
		if !isAdmin && !f.members[keyWSNodeUser(wsID, n.ID, userID)] {
			continue
		}
		out = append(out, n)
	}
	return out, nil
}

func (f *fakeComputeService) GetNodeQueueEntries(_ context.Context, wsID, nodeID, userID uuid.UUID, isAdmin bool) ([]any, error) {
	if f.queue == nil {
		return []any{}, nil
	}
	return f.queue, nil
}

func (f *fakeComputeService) ValidateJobSubmission(req compute.SubmitJobRequest) error {
	if strings.TrimSpace(req.Name) == "" {
		return httpx.BadRequest("INVALID_NAME", "name is required")
	}
	if strings.TrimSpace(req.Command) == "" {
		return httpx.BadRequest("INVALID_COMMAND", "command is required")
	}
	return nil
}

func (f *fakeComputeService) IsNodeOnline(_ uuid.UUID) bool {
	return f.nodeOnline
}

func (f *fakeComputeService) IsS3WriteEnabled() bool {
	return f.s3WriteEnabled
}

func (f *fakeComputeService) SignBundleUploadURL(_, _, _ uuid.UUID, filename string, sizeHint int64) (string, string, time.Time, error) {
	f.lastUploadURLName = filename
	f.lastUploadURLSize = sizeHint
	name := strings.TrimSpace(filename)
	if name == "" {
		name = "bundle.zip"
	}
	return f.uploadURL, name, f.uploadURLExp, nil
}

func (f *fakeComputeService) InitS3SingleBundle(_ context.Context, wsID, userID uuid.UUID, req compute.InitS3BundleRequest, _ string) (compute.InitS3BundleResponse, error) {
	f.s3InitCount++
	if f.s3InitResp.Bundle.ID == uuid.Nil {
		f.s3InitResp = compute.InitS3BundleResponse{
			Bundle: compute.BundleDTO{
				ID:           uuid.New(),
				WorkspaceID:  wsID,
				UploadedBy:   &userID,
				Filename:     req.Filename,
				SizeBytes:    req.SizeBytes,
				StorageMode:  "s3_stored",
				UploadStatus: "pending",
			},
			Mode:        "single",
			ContentType: "application/zip",
			UploadURL:   "https://s3.example.com/presigned?sig=s3-secret-token",
			ExpiresAt:   time.Now().UTC().Add(15 * time.Minute),
		}
	}
	return f.s3InitResp, nil
}

func (f *fakeComputeService) CompleteS3BundleByID(_ context.Context, wsID, bundleID, userID uuid.UUID, _ string) (compute.BundleDTO, error) {
	f.s3CompleteCount++
	f.lastS3CompleteID = bundleID
	if f.s3CompleteBundle.ID != uuid.Nil {
		return f.s3CompleteBundle, nil
	}
	return compute.BundleDTO{
		ID:           bundleID,
		WorkspaceID:  wsID,
		UploadedBy:   &userID,
		Filename:     "offline.zip",
		SizeBytes:    1234,
		StorageMode:  "s3_stored",
		UploadStatus: "ready",
	}, nil
}

func (f *fakeComputeService) StreamBundleFromReader(_ context.Context, wsID, nodeID, userID uuid.UUID, filename string, sizeHint int64, r io.Reader) (compute.BundleDTO, error) {
	f.bundleCallCount++
	f.lastBundleFilename = filename
	f.lastBundleSizeHint = sizeHint
	if f.bundleErr != nil {
		return compute.BundleDTO{}, f.bundleErr
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return compute.BundleDTO{}, err
	}
	f.lastBundleBytes = data
	nid := nodeID
	return compute.BundleDTO{
		ID:          uuid.New(),
		WorkspaceID: wsID,
		NodeID:      &nid,
		UploadedBy:  &userID,
		Filename:    filename,
		SizeBytes:   int64(len(data)),
		StorageMode: "node_cached",
	}, nil
}

func (f *fakeComputeService) CreateJob(_ context.Context, wsID, nodeID, userID uuid.UUID, source string, req compute.SubmitJobRequest) (compute.JobDTO, error) {
	f.createCallCount++
	f.lastCreateSource = source
	f.lastCreateReq = req
	sub := userID
	nid := nodeID
	job := compute.JobDTO{
		ID:                      uuid.New(),
		WorkspaceID:             wsID,
		NodeID:                  &nid,
		SubmittedBy:             &sub,
		Source:                  source,
		Name:                    req.Name,
		Command:                 req.Command,
		EnvPreset:               req.EnvPreset,
		AutoInstallRequirements: req.AutoInstallRequirements,
		ExtraEnv:                req.ExtraEnv,
		BundleID:                req.BundleID,
		WorkingSubdir:           req.WorkingSubdir,
		OutputSubdir:            req.OutputSubdir,
		Status:                  "queued",
		IsMine:                  true,
	}
	f.jobs[job.ID] = job
	return job, nil
}

func (f *fakeComputeService) LoadJob(_ context.Context, wsID, jobID uuid.UUID) (compute.JobDTO, error) {
	f.loadJobCallCount++
	job, ok := f.jobs[jobID]
	if !ok || job.WorkspaceID != wsID {
		return compute.JobDTO{}, httpx.NotFound("compute job not found")
	}
	return job, nil
}

func (f *fakeComputeService) GetJobLogsData(_ context.Context, wsID, jobID, userID uuid.UUID, tailLines, maxBytes int) (compute.JobLogsDTO, error) {
	job, err := f.LoadJob(context.Background(), wsID, jobID)
	if err != nil {
		return compute.JobLogsDTO{}, err
	}
	if job.NodeID == nil {
		return compute.JobLogsDTO{}, httpx.Conflict("JOB_NODE_DELETED", "compute node deleted")
	}
	access, err := f.AuthorizeComputeAccess(context.Background(), wsID, *job.NodeID, userID, false)
	if err != nil {
		return compute.JobLogsDTO{}, err
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return compute.JobLogsDTO{}, httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can access this job's logs")
	}
	f.lastLogsTailLines = tailLines
	f.lastLogsMaxBytes = maxBytes
	res := f.logsResp
	res.JobID = jobID
	res.Status = job.Status
	return res, nil
}

func (f *fakeComputeService) CancelJobForActor(_ context.Context, wsID, jobID, userID uuid.UUID, requireAllowMCP bool) (compute.JobDTO, string, error) {
	job, err := f.LoadJob(context.Background(), wsID, jobID)
	if err != nil {
		return compute.JobDTO{}, "", err
	}
	if job.NodeID == nil {
		return compute.JobDTO{}, "", httpx.Conflict("JOB_NODE_DELETED", "compute node deleted")
	}
	access, err := f.AuthorizeComputeAccess(context.Background(), wsID, *job.NodeID, userID, false)
	if err != nil {
		return compute.JobDTO{}, "", err
	}
	if requireAllowMCP && !access.AllowMCP {
		return compute.JobDTO{}, "", httpx.Forbidden("MCP_DISABLED", "MCP access is disabled for this compute node")
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return compute.JobDTO{}, "", httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can cancel this job")
	}
	f.cancelCallCount++
	prev := job.Status
	job.Status = "cancelled"
	f.jobs[jobID] = job
	return job, prev, nil
}

func (f *fakeComputeService) ListArtifactsData(_ context.Context, wsID, jobID, userID uuid.UUID, relPath string) (compute.ArtifactListDTO, error) {
	job, err := f.LoadJob(context.Background(), wsID, jobID)
	if err != nil {
		return compute.ArtifactListDTO{}, err
	}
	if job.NodeID == nil {
		return compute.ArtifactListDTO{}, httpx.Conflict("JOB_NODE_DELETED", "compute node deleted")
	}
	access, err := f.AuthorizeComputeAccess(context.Background(), wsID, *job.NodeID, userID, false)
	if err != nil {
		return compute.ArtifactListDTO{}, err
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return compute.ArtifactListDTO{}, httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can access this job's artifacts")
	}
	f.lastListArtPath = relPath
	res := f.artifacts
	res.JobID = jobID
	res.Path = relPath
	return res, nil
}

func (f *fakeComputeService) ReadArtifactText(_ context.Context, wsID, jobID, userID uuid.UUID, relPath string, maxBytes int64) (string, error) {
	job, err := f.LoadJob(context.Background(), wsID, jobID)
	if err != nil {
		return "", err
	}
	if job.NodeID == nil {
		return "", httpx.Conflict("JOB_NODE_DELETED", "compute node deleted")
	}
	access, err := f.AuthorizeComputeAccess(context.Background(), wsID, *job.NodeID, userID, false)
	if err != nil {
		return "", err
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return "", httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can access this job's artifacts")
	}
	f.lastReadPath = relPath
	f.lastReadMaxBytes = maxBytes
	return f.artText, nil
}

func (f *fakeComputeService) SignArtifactDownloadURL(wsID, jobID, userID uuid.UUID, relPath string) (string, time.Time, error) {
	f.lastSignPath = relPath
	return f.signedURL, f.signedExp, nil
}

func (f *fakeComputeService) RecordAudit(_ context.Context, wsID uuid.UUID, nodeID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string) {
	cp := make(map[string]any, len(details))
	for k, v := range details {
		cp[k] = v
	}
	f.audits = append(f.audits, recordedAudit{
		wsID:        wsID,
		nodeID:      nodeID,
		actorUserID: actorUserID,
		action:      action,
		target:      target,
		details:     cp,
		sourceIP:    sourceIP,
	})
}

func newTestMCPHandler(fake *fakeComputeService, publicURL string) *Handler {
	h := NewHandler(nil, nil, "test-signing-secret", publicURL)
	h.svc = fake
	return h
}

func callMCPRaw(t *testing.T, h *Handler, p *auth.Principal, method string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
	}
	req := httptest.NewRequest(method, "/api/v1/mcp", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if p != nil {
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), *p))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func callTool(t *testing.T, h *Handler, p auth.Principal, name string, args map[string]any) jsonRPCResponse {
	t.Helper()
	rec := callMCPRaw(t, h, &p, http.MethodPost, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("tool %s returned HTTP %d: %s", name, rec.Code, rec.Body.String())
	}
	var resp jsonRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v (body=%s)", err, rec.Body.String())
	}
	return resp
}

func TestMCPInitializeAndListTools(t *testing.T) {
	fake := newFakeComputeService()
	userID := uuid.New()
	fake.activeUsers[userID] = true
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}
	h := newTestMCPHandler(fake, "https://infoflow.example.com")

	// Reject non-POST and missing principal.
	if rec := callMCPRaw(t, h, &p, http.MethodGet, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v1/mcp status = %d, want 405", rec.Code)
	}
	if rec := callMCPRaw(t, h, nil, http.MethodPost, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/v1/mcp status = %d, want 401", rec.Code)
	}

	// initialize
	initRec := callMCPRaw(t, h, &p, http.MethodPost, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0.0"},
		},
	})
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", initRec.Code, initRec.Body.String())
	}
	var initResp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      any    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools map[string]any `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
		Error *jsonRPCError `json:"error"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal initResp: %v", err)
	}
	if initResp.Error != nil {
		t.Fatalf("initialize unexpected error: %+v", initResp.Error)
	}
	if initResp.Result.ProtocolVersion != "2025-03-26" {
		t.Fatalf("protocolVersion = %q, want 2025-03-26", initResp.Result.ProtocolVersion)
	}
	if initResp.Result.Capabilities.Tools == nil {
		t.Fatal("expected capabilities.tools object")
	}

	// notifications/initialized
	notifRec := callMCPRaw(t, h, &p, http.MethodPost, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized status = %d, want 202 (body=%s)", notifRec.Code, notifRec.Body.String())
	}
	if notifRec.Body.Len() != 0 {
		t.Fatalf("expected empty body for notification, got %q", notifRec.Body.String())
	}

	// tools/list
	listRec := callMCPRaw(t, h, &p, http.MethodPost, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, body = %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
		Error *jsonRPCError `json:"error"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if listResp.Error != nil {
		t.Fatalf("tools/list unexpected error: %+v", listResp.Error)
	}

	gotNames := make([]string, 0, len(listResp.Result.Tools))
	for _, tool := range listResp.Result.Tools {
		gotNames = append(gotNames, tool.Name)
		lower := strings.ToLower(tool.Name)
		for _, forbidden := range []string{"terminal", "pty", "ssh", "exec", "shell", "host_file", "power", "service", "printer", "binding"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("unexpected non-compute/privileged tool exposed: %q", tool.Name)
			}
		}
		if tool.InputSchema == nil || tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %q missing object inputSchema", tool.Name)
		}
	}
	sort.Strings(gotNames)

	wantNames := []string{
		"accept_intake",
		"cancel_compute_job",
		"complete_compute_bundle_upload",
		"create_compute_bundle_upload_url",
		"get_compute_artifact_download_url",
		"get_compute_job",
		"get_compute_job_logs",
		"get_compute_node_queue",
		"get_project_insights",
		"list_compute_job_artifacts",
		"list_compute_nodes",
		"list_entity_links",
		"list_inbox",
		"list_intake",
		"list_my_issues",
		"list_page_backlinks",
		"mark_inbox_read",
		"read_compute_artifact_text",
		"submit_compute_job",
		"upload_compute_bundle",
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("tools/list names mismatch:\n got=%v\nwant=%v", gotNames, wantNames)
	}
}

func TestMCPPermissionsRespectAllowMCPFlags(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	adminID := uuid.New()
	guestID := uuid.New()
	memberOK := uuid.New()
	memberOther := uuid.New()
	memberNoGrant := uuid.New()
	disabledID := uuid.New()
	jobID := uuid.New()

	setupFake := func(allowMCP, allowMCPSubmit bool) *fakeComputeService {
		f := newFakeComputeService()
		f.activeUsers[adminID] = true
		f.activeUsers[guestID] = true
		f.activeUsers[memberOK] = true
		f.activeUsers[memberOther] = true
		f.activeUsers[memberNoGrant] = true
		f.activeUsers[disabledID] = false

		f.roles[keyWSUser(wsID, adminID)] = auth.RoleAdmin
		f.roles[keyWSUser(wsID, guestID)] = auth.RoleGuest
		f.roles[keyWSUser(wsID, memberOK)] = auth.RoleMember
		f.roles[keyWSUser(wsID, memberOther)] = auth.RoleMember
		f.roles[keyWSUser(wsID, memberNoGrant)] = auth.RoleMember
		f.roles[keyWSUser(wsID, disabledID)] = auth.RoleAdmin

		f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
			ID:             uuid.New(),
			NodeID:         nodeID,
			WorkspaceID:    wsID,
			Enabled:        true,
			AllowMCP:       allowMCP,
			AllowMCPSubmit: allowMCPSubmit,
		}
		f.nodes = []compute.ComputeNodeDTO{{ID: nodeID, WorkspaceID: wsID, Name: "gpu-01", NodeKind: "compute"}}
		f.members[keyWSNodeUser(wsID, nodeID, memberOK)] = true
		f.members[keyWSNodeUser(wsID, nodeID, memberOther)] = true

		owner := memberOK
		f.jobs[jobID] = compute.JobDTO{
			ID:          jobID,
			WorkspaceID: wsID,
			NodeID:      &nodeID,
			SubmittedBy: &owner,
			Name:        "rl-run",
			Command:     "python train.py",
			Status:      "running",
		}
		f.logsResp = compute.JobLogsDTO{Logs: "step 1\n", Stream: "combined", Source: "agent_rpc"}
		f.artText = "loss=0.1\n"
		return f
	}

	t.Run("disabled user rejected on every call without audit noise", func(t *testing.T) {
		f := setupFake(true, true)
		h := newTestMCPHandler(f, "")
		resp := callTool(t, h, auth.Principal{UserID: disabledID, AuthKind: auth.AuthPAT}, "list_compute_nodes", map[string]any{
			"workspace_id": wsID.String(),
		})
		if resp.Error == nil {
			t.Fatalf("expected error for disabled user, got result")
		}
		if len(f.audits) != 0 {
			t.Fatalf("expected USER_DISABLED skipped by auditMCPDenied, got %+v", f.audits)
		}
	})

	t.Run("guest and non-member rejected before LoadJob on all 6 job tools (no existence oracle)", func(t *testing.T) {
		f := setupFake(true, true)
		h := newTestMCPHandler(f, "")
		outsiderID := uuid.New()
		f.activeUsers[outsiderID] = true
		missingJobID := uuid.New()

		jobTools := []struct {
			name  string
			extra map[string]any
		}{
			{"get_compute_job", nil},
			{"get_compute_job_logs", nil},
			{"cancel_compute_job", nil},
			{"list_compute_job_artifacts", nil},
			{"read_compute_artifact_text", map[string]any{"path": "metrics.txt"}},
			{"get_compute_artifact_download_url", nil},
		}

		for _, actor := range []struct {
			label    string
			userID   uuid.UUID
			wantCode int
		}{
			{"guest", guestID, errCodeForbidden},
			{"outsider", outsiderID, errCodeNotFound},
		} {
			p := auth.Principal{UserID: actor.userID, AuthKind: auth.AuthPAT}
			for _, tc := range jobTools {
				argsExisting := map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}
				argsMissing := map[string]any{"workspace_id": wsID.String(), "job_id": missingJobID.String()}
				for k, v := range tc.extra {
					argsExisting[k] = v
					argsMissing[k] = v
				}
				rExist := callTool(t, h, p, tc.name, argsExisting)
				rMiss := callTool(t, h, p, tc.name, argsMissing)
				if rExist.Error == nil || rMiss.Error == nil {
					t.Fatalf("%s %s expected error for both existing and missing job", actor.label, tc.name)
				}
				if rExist.Error.Code != actor.wantCode || rMiss.Error.Code != actor.wantCode {
					t.Fatalf("%s %s codes existing=%d missing=%d, want %d", actor.label, tc.name, rExist.Error.Code, rMiss.Error.Code, actor.wantCode)
				}
				if rExist.Error.Message != rMiss.Error.Message {
					t.Fatalf("%s %s existence oracle message mismatch: %q vs %q", actor.label, tc.name, rExist.Error.Message, rMiss.Error.Message)
				}
			}
		}
		if f.loadJobCallCount != 0 {
			t.Fatalf("expected LoadJob never called for guest/outsider, got %d calls", f.loadJobCallCount)
		}
	})

	t.Run("allow_mcp=false blocks all tools and hides node from list", func(t *testing.T) {
		f := setupFake(false, true)
		h := newTestMCPHandler(f, "")
		p := auth.Principal{UserID: adminID, AuthKind: auth.AuthPAT}

		listResp := callTool(t, h, p, "list_compute_nodes", map[string]any{"workspace_id": wsID.String()})
		if listResp.Error != nil {
			t.Fatalf("list_compute_nodes unexpected error: %+v", listResp.Error)
		}
		text := extractToolText(t, listResp)
		if strings.Contains(text, nodeID.String()) {
			t.Fatalf("expected node with allow_mcp=false to be excluded from list_compute_nodes, got %s", text)
		}

		calls := []struct {
			name string
			args map[string]any
		}{
			{"get_compute_node_queue", map[string]any{"workspace_id": wsID.String(), "node_id": nodeID.String()}},
			{"submit_compute_job", map[string]any{"workspace_id": wsID.String(), "node_id": nodeID.String(), "name": "j", "command": "echo ok"}},
			{"get_compute_job", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"get_compute_job_logs", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"cancel_compute_job", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"list_compute_job_artifacts", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"read_compute_artifact_text", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String(), "path": "metrics.txt"}},
			{"get_compute_artifact_download_url", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
		}
		for _, tc := range calls {
			resp := callTool(t, h, p, tc.name, tc.args)
			if resp.Error == nil {
				t.Fatalf("expected %s to be rejected when allow_mcp=false", tc.name)
			}
			if resp.Error.Code != errCodeForbidden {
				t.Fatalf("%s error code = %d, want %d (%s)", tc.name, resp.Error.Code, errCodeForbidden, resp.Error.Message)
			}
		}
		if f.createCallCount != 0 || f.cancelCallCount != 0 {
			t.Fatalf("expected no mutations when allow_mcp=false, create=%d cancel=%d", f.createCallCount, f.cancelCallCount)
		}
	})

	t.Run("allow_mcp_submit=false blocks submit while allowing read tools", func(t *testing.T) {
		f := setupFake(true, false)
		h := newTestMCPHandler(f, "")
		p := auth.Principal{UserID: memberOK, AuthKind: auth.AuthPAT}

		submitResp := callTool(t, h, p, "submit_compute_job", map[string]any{
			"workspace_id": wsID.String(),
			"node_id":      nodeID.String(),
			"name":         "blocked-job",
			"command":      "python run.py",
		})
		if submitResp.Error == nil || submitResp.Error.Code != errCodeForbidden {
			t.Fatalf("expected submit_compute_job forbidden when allow_mcp_submit=false, got %+v", submitResp.Error)
		}
		if f.createCallCount != 0 {
			t.Fatalf("expected CreateJob not called when allow_mcp_submit=false")
		}

		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"list_compute_nodes", map[string]any{"workspace_id": wsID.String()}},
			{"get_compute_node_queue", map[string]any{"workspace_id": wsID.String(), "node_id": nodeID.String()}},
			{"get_compute_job", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"get_compute_job_logs", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"list_compute_job_artifacts", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"read_compute_artifact_text", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String(), "path": "metrics.txt"}},
			{"get_compute_artifact_download_url", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
		} {
			resp := callTool(t, h, p, tc.name, tc.args)
			if resp.Error != nil {
				t.Fatalf("expected read tool %s allowed when allow_mcp_submit=false, got error: %+v", tc.name, resp.Error)
			}
		}
	})

	t.Run("guest and unauthorized member rejected, other member blocked from private job ops", func(t *testing.T) {
		f := setupFake(true, true)
		h := newTestMCPHandler(f, "")

		guestResp := callTool(t, h, auth.Principal{UserID: guestID, AuthKind: auth.AuthPAT}, "list_compute_nodes", map[string]any{
			"workspace_id": wsID.String(),
		})
		if guestResp.Error == nil || guestResp.Error.Code != errCodeForbidden {
			t.Fatalf("expected guest forbidden on list_compute_nodes, got %+v", guestResp.Error)
		}

		noGrantResp := callTool(t, h, auth.Principal{UserID: memberNoGrant, AuthKind: auth.AuthPAT}, "get_compute_node_queue", map[string]any{
			"workspace_id": wsID.String(),
			"node_id":      nodeID.String(),
		})
		if noGrantResp.Error == nil || noGrantResp.Error.Code != errCodeForbidden {
			t.Fatalf("expected unauthorized member forbidden, got %+v", noGrantResp.Error)
		}

		otherP := auth.Principal{UserID: memberOther, AuthKind: auth.AuthPAT}
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"get_compute_job_logs", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"cancel_compute_job", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"list_compute_job_artifacts", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
			{"read_compute_artifact_text", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String(), "path": "metrics.txt"}},
			{"get_compute_artifact_download_url", map[string]any{"workspace_id": wsID.String(), "job_id": jobID.String()}},
		} {
			resp := callTool(t, h, otherP, tc.name, tc.args)
			if resp.Error == nil || resp.Error.Code != errCodeForbidden {
				t.Fatalf("expected other member forbidden on %s, got %+v", tc.name, resp.Error)
			}
		}

		// Same-workspace member calling get_compute_job gets redacted command/env.
		getResp := callTool(t, h, otherP, "get_compute_job", map[string]any{
			"workspace_id": wsID.String(),
			"job_id":       jobID.String(),
		})
		if getResp.Error != nil {
			t.Fatalf("get_compute_job unexpected error: %+v", getResp.Error)
		}
		if strings.Contains(extractToolText(t, getResp), "python train.py") {
			t.Fatalf("expected other member's command redacted in get_compute_job")
		}
	})
}

func TestMCPSubmitInlineFilesEnforces5MiBLimit(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	f := newFakeComputeService()
	f.activeUsers[userID] = true
	f.roles[keyWSUser(wsID, userID)] = auth.RoleMember
	f.members[keyWSNodeUser(wsID, nodeID, userID)] = true
	f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: true,
	}
	h := newTestMCPHandler(f, "")
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}

	// Exceeding 5 MiB must fail with -32602 without calling StreamBundleFromReader or CreateJob.
	oversized := strings.Repeat("a", (5<<20)+1)
	overResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"name":         "too-big",
		"command":      "python train.py",
		"inline_files": []map[string]string{
			{"path": "data.txt", "content": oversized},
		},
	})
	if overResp.Error == nil || overResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 for inline_files > 5 MiB, got %+v", overResp.Error)
	}
	if f.bundleCallCount != 0 || f.createCallCount != 0 {
		t.Fatalf("expected no bundle/job calls on oversized inline_files, got bundle=%d create=%d", f.bundleCallCount, f.createCallCount)
	}

	// Unsafe paths (including >1024 bytes) must fail with -32602.
	tooLongPath := strings.Repeat("a", 1025)
	for _, badPath := range []string{"../escape.py", "a/../b.py", "/etc/passwd", "C:/evil.py", `a\b.py`, "a\x00b.py", "", ".", tooLongPath} {
		resp := callTool(t, h, p, "submit_compute_job", map[string]any{
			"workspace_id": wsID.String(),
			"node_id":      nodeID.String(),
			"name":         "bad-path",
			"command":      "python train.py",
			"inline_files": []map[string]string{
				{"path": badPath, "content": "x"},
			},
		})
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("expected -32602 for unsafe inline path %q, got %+v", badPath, resp.Error)
		}
	}

	// Duplicate normalized path must fail with -32602.
	dupResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"name":         "dup-path",
		"command":      "python train.py",
		"inline_files": []map[string]string{
			{"path": "train.py", "content": "a"},
			{"path": "./train.py", "content": "b"},
		},
	})
	if dupResp.Error == nil || dupResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 for duplicate inline path, got %+v", dupResp.Error)
	}

	// Providing both bundle_id and inline_files must fail with -32602.
	bothResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"name":         "both",
		"command":      "python train.py",
		"bundle_id":    uuid.New().String(),
		"inline_files": []map[string]string{
			{"path": "train.py", "content": "print(1)"},
		},
	})
	if bothResp.Error == nil || bothResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 when both bundle_id and inline_files are set, got %+v", bothResp.Error)
	}

	// Valid inline_files packs into an in-memory zip, streams via StreamBundleFromReader,
	// passes source="mcp" and auto_install_requirements=true, and omits sensitive content from audit logs.
	secretFileBody := "print('SUPER_SECRET_INLINE_CONTENT')"
	secretEnvVal := "SUPER_SECRET_ENV_VALUE"
	okResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id":              wsID.String(),
		"node_id":                   nodeID.String(),
		"name":                      "valid-inline-job",
		"command":                   "python src/train.py",
		"auto_install_requirements": true,
		"extra_env":                 map[string]string{"API_TOKEN": secretEnvVal},
		"inline_files": []map[string]string{
			{"path": "./src/train.py", "content": secretFileBody},
			{"path": "requirements.txt", "content": "numpy==2.0.0\n"},
		},
	})
	if okResp.Error != nil {
		t.Fatalf("valid submit_compute_job unexpected error: %+v", okResp.Error)
	}
	if f.bundleCallCount != 1 {
		t.Fatalf("bundleCallCount = %d, want 1", f.bundleCallCount)
	}
	if f.lastBundleSizeHint != int64(len(f.lastBundleBytes)) {
		t.Fatalf("sizeHint = %d, want zip len %d", f.lastBundleSizeHint, len(f.lastBundleBytes))
	}
	if !strings.HasSuffix(f.lastBundleFilename, ".zip") {
		t.Fatalf("expected .zip filename, got %q", f.lastBundleFilename)
	}

	zr, err := zip.NewReader(bytes.NewReader(f.lastBundleBytes), int64(len(f.lastBundleBytes)))
	if err != nil {
		t.Fatalf("invalid zip archive produced: %v", err)
	}
	gotFiles := map[string]string{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", zf.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", zf.Name, err)
		}
		gotFiles[zf.Name] = string(data)
	}
	if gotFiles["src/train.py"] != secretFileBody || gotFiles["requirements.txt"] != "numpy==2.0.0\n" {
		t.Fatalf("unexpected zip entries: %+v", gotFiles)
	}

	if f.createCallCount != 1 {
		t.Fatalf("createCallCount = %d, want 1", f.createCallCount)
	}
	if f.lastCreateSource != "mcp" {
		t.Fatalf("CreateJob source = %q, want mcp", f.lastCreateSource)
	}
	if !f.lastCreateReq.AutoInstallRequirements {
		t.Fatalf("expected auto_install_requirements=true")
	}
	if f.lastCreateReq.BundleID == nil {
		t.Fatalf("expected streamed bundle_id attached to CreateJob request")
	}

	// Verify audit entry recorded with action mcp.submit_compute_job, source="mcp", no secrets.
	if len(f.audits) == 0 {
		t.Fatal("expected audit log entry for submit_compute_job")
	}
	last := f.audits[len(f.audits)-1]
	if last.action != "mcp.submit_compute_job" {
		t.Fatalf("audit action = %q, want mcp.submit_compute_job", last.action)
	}
	if last.details["source"] != "mcp" {
		t.Fatalf("audit details.source = %v, want mcp", last.details["source"])
	}
	auditJSON, _ := json.Marshal(last.details)
	if strings.Contains(string(auditJSON), secretFileBody) || strings.Contains(string(auditJSON), secretEnvVal) {
		t.Fatalf("audit log leaked secret content or extra_env value: %s", string(auditJSON))
	}
}

func TestMCPReadArtifactCaps256KiBAndAuditLogsSourceMCP(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	jobID := uuid.New()

	f := newFakeComputeService()
	f.activeUsers[userID] = true
	f.roles[keyWSUser(wsID, userID)] = auth.RoleMember
	f.members[keyWSNodeUser(wsID, nodeID, userID)] = true
	f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: true,
	}
	owner := userID
	f.jobs[jobID] = compute.JobDTO{
		ID:          jobID,
		WorkspaceID: wsID,
		NodeID:      &nodeID,
		SubmittedBy: &owner,
		Name:        "sim-run",
		Status:      "succeeded",
	}
	f.artText = "epoch,loss\n1,0.5\n"
	f.logsResp = compute.JobLogsDTO{Logs: strings.Repeat("x", (64<<10)+100), Stream: "combined", Source: "db_tail"}

	h := newTestMCPHandler(f, "https://infoflow.example.com")
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}

	// Requesting 1 MiB must clamp max_bytes down to 256 KiB.
	resp := callTool(t, h, p, "read_compute_artifact_text", map[string]any{
		"workspace_id": wsID.String(),
		"job_id":       jobID.String(),
		"path":         "metrics/train.csv",
		"max_bytes":    1 << 20,
	})
	if resp.Error != nil {
		t.Fatalf("read_compute_artifact_text unexpected error: %+v", resp.Error)
	}
	if f.lastReadMaxBytes != 256<<10 {
		t.Fatalf("ReadArtifactText maxBytes = %d, want %d", f.lastReadMaxBytes, 256<<10)
	}

	// Negative max_bytes rejected with -32602.
	negResp := callTool(t, h, p, "read_compute_artifact_text", map[string]any{
		"workspace_id": wsID.String(),
		"job_id":       jobID.String(),
		"path":         "metrics/train.csv",
		"max_bytes":    -5,
	})
	if negResp.Error == nil || negResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 for negative max_bytes, got %+v", negResp.Error)
	}

	// Audit entry must have action mcp.read_compute_artifact_text, source="mcp", and no file content.
	foundReadAudit := false
	for _, a := range f.audits {
		if a.action == "mcp.read_compute_artifact_text" && a.details["source"] == "mcp" {
			foundReadAudit = true
			raw, _ := json.Marshal(a.details)
			if strings.Contains(string(raw), "epoch,loss") {
				t.Fatalf("audit log leaked artifact text content: %s", string(raw))
			}
		}
	}
	if !foundReadAudit {
		t.Fatalf("missing mcp.read_compute_artifact_text audit log with source=mcp: %+v", f.audits)
	}

	// get_compute_job_logs caps at 64 KiB defensively.
	logResp := callTool(t, h, p, "get_compute_job_logs", map[string]any{
		"workspace_id": wsID.String(),
		"job_id":       jobID.String(),
		"tail_lines":   5000,
	})
	if logResp.Error != nil {
		t.Fatalf("get_compute_job_logs unexpected error: %+v", logResp.Error)
	}
	if f.lastLogsMaxBytes != 64<<10 {
		t.Fatalf("GetJobLogsData maxBytes = %d, want %d", f.lastLogsMaxBytes, 64<<10)
	}
	var logPayload struct {
		Logs      string `json:"logs"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(extractToolText(t, logResp)), &logPayload); err != nil {
		t.Fatalf("unmarshal log payload: %v", err)
	}
	if len(logPayload.Logs) > 64<<10 || !logPayload.Truncated {
		t.Fatalf("expected logs truncated to <= 64 KiB, got len=%d truncated=%v", len(logPayload.Logs), logPayload.Truncated)
	}

	// tools/call with _meta must be accepted.
	metaRec := callMCPRaw(t, h, &p, http.MethodPost, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_compute_nodes",
			"arguments": map[string]any{"workspace_id": wsID.String()},
			"_meta":     map[string]any{"progressToken": "tok-1"},
		},
	})
	if metaRec.Code != http.StatusOK {
		t.Fatalf("tools/call with _meta HTTP %d: %s", metaRec.Code, metaRec.Body.String())
	}
	var metaResp jsonRPCResponse
	if err := json.Unmarshal(metaRec.Body.Bytes(), &metaResp); err != nil {
		t.Fatalf("unmarshal metaResp: %v", err)
	}
	if metaResp.Error != nil {
		t.Fatalf("tools/call with _meta unexpected error: %+v", metaResp.Error)
	}

	// get_compute_artifact_download_url prepends publicURL and does not log the token in audit details.
	dlResp := callTool(t, h, p, "get_compute_artifact_download_url", map[string]any{
		"workspace_id": wsID.String(),
		"job_id":       jobID.String(),
		"path":         "metrics/train.csv",
	})
	if dlResp.Error != nil {
		t.Fatalf("get_compute_artifact_download_url unexpected error: %+v", dlResp.Error)
	}
	dlText := extractToolText(t, dlResp)
	if !strings.Contains(dlText, "https://infoflow.example.com/api/v1/workspaces/") {
		t.Fatalf("expected publicURL prefix in signed download URL, got %s", dlText)
	}
	lastAudit := f.audits[len(f.audits)-1]
	if lastAudit.action != "mcp.get_compute_artifact_download_url" || lastAudit.details["source"] != "mcp" {
		t.Fatalf("unexpected download URL audit entry: %+v", lastAudit)
	}
	if raw, _ := json.Marshal(lastAudit.details); strings.Contains(string(raw), "secret-token") {
		t.Fatalf("audit log leaked signed download token: %s", string(raw))
	}
}

func extractToolText(t *testing.T, resp jsonRPCResponse) string {
	t.Helper()
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatalf("empty tool result content: %s", string(raw))
	}
	return res.Content[0].Text
}

func buildTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := io.WriteString(fw, content); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestMCPUploadComputeBundleAndSubmitZipBase64(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	f := newFakeComputeService()
	f.activeUsers[userID] = true
	f.roles[keyWSUser(wsID, userID)] = auth.RoleMember
	f.members[keyWSNodeUser(wsID, nodeID, userID)] = true
	f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: true,
	}
	h := newTestMCPHandler(f, "")
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}

	validZip := buildTestZip(t, map[string]string{
		"src/main.py":      "print('hello')\n",
		"requirements.txt": "numpy\n",
	})
	validB64 := base64.StdEncoding.EncodeToString(validZip)

	// 1. upload_compute_bundle rejects invalid base64, invalid zip, non-.zip filename, and > 10 MiB.
	for _, tc := range []struct {
		name     string
		filename string
		b64      string
	}{
		{"invalid_base64", "a.zip", "%%%not-base64%%%"},
		{"not_a_zip", "a.zip", base64.StdEncoding.EncodeToString([]byte("plain text"))},
		{"wrong_ext", "a.tar.gz", validB64},
		{"path_sep_name", "../a.zip", validB64},
		{"empty_zip", "empty.zip", base64.StdEncoding.EncodeToString(buildTestZip(t, map[string]string{}))},
		{"zip_slip", "slip.zip", base64.StdEncoding.EncodeToString(buildTestZip(t, map[string]string{"../evil.py": "x"}))},
		{"oversized_b64", "big.zip", strings.Repeat("A", base64.StdEncoding.EncodedLen((10<<20)+1))},
	} {
		resp := callTool(t, h, p, "upload_compute_bundle", map[string]any{
			"workspace_id": wsID.String(),
			"node_id":      nodeID.String(),
			"filename":     tc.filename,
			"zip_base64":   tc.b64,
		})
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("%s: expected -32602, got %+v", tc.name, resp.Error)
		}
	}

	// Reject zip containing symlink entry.
	var symBuf bytes.Buffer
	zw := zip.NewWriter(&symBuf)
	hdr := &zip.FileHeader{Name: "link.py", Method: zip.Store}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("create symlink entry: %v", err)
	}
	_, _ = io.WriteString(w, "/etc/passwd")
	_ = zw.Close()
	symResp := callTool(t, h, p, "upload_compute_bundle", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "sym.zip",
		"zip_base64":   base64.StdEncoding.EncodeToString(symBuf.Bytes()),
	})
	if symResp.Error == nil || symResp.Error.Code != -32602 {
		t.Fatalf("symlink zip: expected -32602, got %+v", symResp.Error)
	}

	if f.bundleCallCount != 0 {
		t.Fatalf("expected 0 bundle stream calls on invalid inputs, got %d", f.bundleCallCount)
	}

	// 2. Valid upload_compute_bundle streams zip bytes and returns bundle DTO without logging base64.
	upResp := callTool(t, h, p, "upload_compute_bundle", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "project.zip",
		"zip_base64":   validB64,
	})
	if upResp.Error != nil {
		t.Fatalf("upload_compute_bundle unexpected error: %+v", upResp.Error)
	}
	if f.bundleCallCount != 1 || f.lastBundleFilename != "project.zip" || !bytes.Equal(f.lastBundleBytes, validZip) {
		t.Fatalf("unexpected streamed bundle: count=%d filename=%q len=%d", f.bundleCallCount, f.lastBundleFilename, len(f.lastBundleBytes))
	}
	upAudit := f.audits[len(f.audits)-1]
	if upAudit.action != "mcp.upload_compute_bundle" || upAudit.details["source"] != "mcp" {
		t.Fatalf("unexpected audit entry: %+v", upAudit)
	}
	if raw, _ := json.Marshal(upAudit.details); strings.Contains(string(raw), validB64) {
		t.Fatalf("audit log leaked zip_base64: %s", string(raw))
	}

	// 3. submit_compute_job enforces mutual exclusivity and accepts bundle_zip_base64.
	bothResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id":      wsID.String(),
		"node_id":           nodeID.String(),
		"name":              "both",
		"command":           "python src/main.py",
		"bundle_id":         uuid.New().String(),
		"bundle_zip_base64": validB64,
	})
	if bothResp.Error == nil || bothResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 when bundle_id and bundle_zip_base64 are both set, got %+v", bothResp.Error)
	}

	onlyNameResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id":    wsID.String(),
		"node_id":         nodeID.String(),
		"name":            "only-name",
		"command":         "python src/main.py",
		"bundle_filename": "x.zip",
	})
	if onlyNameResp.Error == nil || onlyNameResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 when bundle_filename is set without bundle_zip_base64, got %+v", onlyNameResp.Error)
	}

	subResp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id":      wsID.String(),
		"node_id":           nodeID.String(),
		"name":              "zip-job",
		"command":           "python src/main.py",
		"bundle_filename":   "job-code.zip",
		"bundle_zip_base64": validB64,
	})
	if subResp.Error != nil {
		t.Fatalf("submit_compute_job with bundle_zip_base64 error: %+v", subResp.Error)
	}
	if f.bundleCallCount != 2 || f.lastBundleFilename != "job-code.zip" || f.lastCreateReq.BundleID == nil {
		t.Fatalf("unexpected submit state: bundleCalls=%d filename=%q bundleID=%v", f.bundleCallCount, f.lastBundleFilename, f.lastCreateReq.BundleID)
	}

	// 4. allow_mcp_submit=false blocks upload_compute_bundle.
	f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: false,
	}
	denyResp := callTool(t, h, p, "upload_compute_bundle", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"zip_base64":   validB64,
	})
	if denyResp.Error == nil || denyResp.Error.Code != -32003 {
		t.Fatalf("expected -32003 when allow_mcp_submit=false, got %+v", denyResp.Error)
	}
}

func TestMCPCreateAndCompleteBundleUploadURL(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	f := newFakeComputeService()
	f.activeUsers[userID] = true
	f.roles[keyWSUser(wsID, userID)] = auth.RoleMember
	f.members[keyWSNodeUser(wsID, nodeID, userID)] = true
	f.bindings[keyWSNode(wsID, nodeID)] = compute.WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: true,
	}
	h := newTestMCPHandler(f, "https://infoflow.example.com")
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}

	// 1. Online node -> node_stream signed URL with publicURL prefix, token not leaked in audit.
	nodeResp := callTool(t, h, p, "create_compute_bundle_upload_url", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "large-project.zip",
		"size_bytes":   20 * 1024 * 1024,
	})
	if nodeResp.Error != nil {
		t.Fatalf("create_compute_bundle_upload_url (node_stream) error: %+v", nodeResp.Error)
	}
	nodeText := extractToolText(t, nodeResp)
	if !strings.Contains(nodeText, `"mode":"node_stream"`) || !strings.Contains(nodeText, "https://infoflow.example.com/api/v1/workspaces/") {
		t.Fatalf("unexpected node_stream response: %s", nodeText)
	}
	if raw, _ := json.Marshal(f.audits[len(f.audits)-1].details); strings.Contains(string(raw), "upload-secret-token") {
		t.Fatalf("audit log leaked upload token: %s", string(raw))
	}

	// 2. Offline node with S3 enabled falls back to s3_single when size_bytes and sha256 are supplied.
	f.nodeOnline = false
	f.s3WriteEnabled = true
	missResp := callTool(t, h, p, "create_compute_bundle_upload_url", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "offline.zip",
	})
	if missResp.Error == nil || missResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 when offline+S3 without size_bytes/sha256, got %+v", missResp.Error)
	}

	sha := strings.Repeat("a", 64)
	s3Resp := callTool(t, h, p, "create_compute_bundle_upload_url", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "offline.zip",
		"size_bytes":   1234,
		"sha256":       sha,
	})
	if s3Resp.Error != nil {
		t.Fatalf("create_compute_bundle_upload_url (s3_single) error: %+v", s3Resp.Error)
	}
	s3Text := extractToolText(t, s3Resp)
	if !strings.Contains(s3Text, `"mode":"s3_single"`) || !strings.Contains(s3Text, `"next_step":"complete_compute_bundle_upload"`) {
		t.Fatalf("unexpected s3_single response: %s", s3Text)
	}
	if raw, _ := json.Marshal(f.audits[len(f.audits)-1].details); strings.Contains(string(raw), "s3-secret-token") {
		t.Fatalf("audit log leaked S3 presigned URL: %s", string(raw))
	}

	// 3. complete_compute_bundle_upload finalizes bundle.
	bundleID := uuid.New()
	compResp := callTool(t, h, p, "complete_compute_bundle_upload", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"bundle_id":    bundleID.String(),
	})
	if compResp.Error != nil {
		t.Fatalf("complete_compute_bundle_upload error: %+v", compResp.Error)
	}
	if f.s3CompleteCount != 1 || f.lastS3CompleteID != bundleID {
		t.Fatalf("unexpected complete state: count=%d id=%v", f.s3CompleteCount, f.lastS3CompleteID)
	}

	// 4. Offline node without S3 -> -32005 unavailable (503).
	f.s3WriteEnabled = false
	offResp := callTool(t, h, p, "create_compute_bundle_upload_url", map[string]any{
		"workspace_id": wsID.String(),
		"node_id":      nodeID.String(),
		"filename":     "offline.zip",
	})
	if offResp.Error == nil || offResp.Error.Code != -32005 {
		t.Fatalf("expected -32005 when offline and S3 disabled, got %+v", offResp.Error)
	}
}
