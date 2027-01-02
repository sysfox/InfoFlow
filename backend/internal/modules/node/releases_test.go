package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/ota"
)

func TestEvaluateNodeUpdateDecision(t *testing.T) {
	syncErr := errors.New("remote update check failed: HTTP 502")

	// When remote check/sync fails and local cached version equals node version,
	// we must return "error" instead of lying "up_to_date".
	if got := evaluateNodeUpdateDecision("0.3.0", "0.3.0", false, syncErr); got != "error" {
		t.Fatalf("expected error on failed sync with equal local version, got %q", got)
	}
	if got := evaluateNodeUpdateDecision("v0.3.0", "0.3.0", false, syncErr); got != "error" {
		t.Fatalf("expected error on failed sync with v-prefixed equal version, got %q", got)
	}
	if got := evaluateNodeUpdateDecision("0.3.1", "0.3.0", false, syncErr); got != "error" {
		t.Fatalf("expected error on failed sync when node is ahead of stale cache, got %q", got)
	}

	// Air-gapped case: remote check failed, but local cache already has strictly newer release.
	if got := evaluateNodeUpdateDecision("0.3.0", "0.3.1", false, syncErr); got != "dispatch" {
		t.Fatalf("expected dispatch when cached local version is strictly newer despite syncErr, got %q", got)
	}

	// Healthy check with equal version accurately reports up_to_date.
	if got := evaluateNodeUpdateDecision("0.3.0", "0.3.0", false, nil); got != "up_to_date" {
		t.Fatalf("expected up_to_date when sync succeeded and versions match, got %q", got)
	}

	// Explicit release_id pinning allows rollback/dispatch even with syncErr, and skips only on exact equality.
	if got := evaluateNodeUpdateDecision("0.3.1", "0.3.0", true, syncErr); got != "dispatch" {
		t.Fatalf("expected explicit release rollback to dispatch, got %q", got)
	}
	if got := evaluateNodeUpdateDecision("0.3.0", "0.3.0", true, syncErr); got != "up_to_date" {
		t.Fatalf("expected explicit release matching current version to report up_to_date, got %q", got)
	}
}

func TestEnsureLatestReleasesSyncedAlwaysChecksRemote(t *testing.T) {
	defer ota.EnableLoopbackForTesting()()
	var hits atomic.Int32
	var failCheck atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent-manifest.json" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if failCheck.Load() {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(ota.AgentManifest{
			Version: "0.3.0",
			Tag:     "v0.3.0",
			Assets: map[string]ota.AgentAsset{
				"linux-amd64": {
					OS:   "linux",
					Arch: "amd64",
					File: "infoflow-agent-v0.3.0-linux-amd64",
				},
			},
		})
	}))
	defer srv.Close()

	otaSvc := ota.NewService(nil, nil, ota.Options{
		DefaultBaseURL:    srv.URL,
		AllowInsecureHTTP: true,
	})
	h := NewHandler(nil, nil, nil, Options{})
	h.otaSvc = otaSvc

	// Two consecutive calls within < 1 second must both hit remote (no 60s skip).
	_, _ = h.ensureLatestReleasesSynced(context.Background(), nil, []string{"amd64"})
	_, _ = h.ensureLatestReleasesSynced(context.Background(), nil, []string{"amd64"})
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 remote manifest checks without 60s cooldown skip, got %d", got)
	}

	// Failed remote check must return an error rather than swallowing it.
	failCheck.Store(true)
	if _, err := h.ensureLatestReleasesSynced(context.Background(), nil, []string{"amd64"}); err == nil {
		t.Fatal("expected error when remote manifest check fails")
	}
	if otaSvc.LastCheckError() == "" {
		t.Fatal("expected LastCheckError to be recorded on failure")
	}
}

func TestValidateReleaseForNodeTaxonomy(t *testing.T) {
	gatewayNode := NodeDTO{NodeKind: NodeKindGateway, OSName: "Ubuntu", Arch: "amd64"}
	computeLinuxAmd64 := NodeDTO{NodeKind: NodeKindCompute, Platform: "linux", OSName: "Ubuntu", Arch: "amd64"}
	computeLinuxArm64 := NodeDTO{NodeKind: NodeKindCompute, Platform: "linux", OSName: "Ubuntu", Arch: "aarch64"}
	computeWinAmd64 := NodeDTO{NodeKind: NodeKindCompute, Platform: "windows", OSName: "Windows 11", Arch: "x86_64"}

	cases := []struct {
		name    string
		rel     NodeReleaseDTO
		node    NodeDTO
		wantErr bool
	}{
		{
			name:    "gateway accepts gateway linux/amd64",
			rel:     NodeReleaseDTO{AgentKind: NodeKindGateway, OS: "linux", Arch: "amd64"},
			node:    gatewayNode,
			wantErr: false,
		},
		{
			name:    "gateway rejects windows release",
			rel:     NodeReleaseDTO{AgentKind: NodeKindGateway, OS: "windows", Arch: "amd64"},
			node:    gatewayNode,
			wantErr: true,
		},
		{
			name:    "gateway rejects compute release",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "linux", Arch: "amd64"},
			node:    gatewayNode,
			wantErr: true,
		},
		{
			name:    "compute accepts compute linux/amd64",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "linux", Arch: "amd64"},
			node:    computeLinuxAmd64,
			wantErr: false,
		},
		{
			name:    "compute accepts compute linux/arm64",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "linux", Arch: "arm64"},
			node:    computeLinuxArm64,
			wantErr: false,
		},
		{
			name:    "compute accepts compute windows/amd64",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "windows", Arch: "amd64"},
			node:    computeWinAmd64,
			wantErr: false,
		},
		{
			name:    "compute rejects gateway release on linux",
			rel:     NodeReleaseDTO{AgentKind: NodeKindGateway, OS: "linux", Arch: "amd64"},
			node:    computeLinuxAmd64,
			wantErr: true,
		},
		{
			name:    "compute rejects gateway release on windows",
			rel:     NodeReleaseDTO{AgentKind: NodeKindGateway, OS: "linux", Arch: "amd64"},
			node:    computeWinAmd64,
			wantErr: true,
		},
		{
			name:    "compute rejects windows release on linux node",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "windows", Arch: "amd64"},
			node:    computeLinuxAmd64,
			wantErr: true,
		},
		{
			name:    "compute rejects unsupported windows/arm64 release",
			rel:     NodeReleaseDTO{AgentKind: NodeKindCompute, OS: "windows", Arch: "arm64"},
			node:    NodeDTO{NodeKind: NodeKindCompute, Platform: "windows", Arch: "arm64"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReleaseForNode(tc.rel, tc.node)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateReleaseForNode(%+v, %+v) err=%v, wantErr=%v", tc.rel, tc.node, err, tc.wantErr)
			}
		})
	}
}

func TestNormalizeNodeOS(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		platform string
		osName   string
		want     string
	}{
		{"gateway always linux", NodeKindGateway, "windows", "Windows 11", "linux"},
		{"almalinux", NodeKindCompute, "", "AlmaLinux 9.4", "linux"},
		{"oracle linux", NodeKindCompute, "", "Oracle Linux Server 9", "linux"},
		{"linux mint", NodeKindCompute, "", "Linux Mint 21.3", "linux"},
		{"pop os", NodeKindCompute, "", "Pop!_OS 22.04 LTS", "linux"},
		{"linux-gnu", NodeKindCompute, "linux-gnu", "", "linux"},
		{"fallback past unknown platform to windows", NodeKindCompute, "unknown", "Windows 11 Pro", "windows"},
		{"fallback past unknown platform to linux", NodeKindCompute, "unix", "AlmaLinux 9", "linux"},
		{"all unrecognized returns first lower", NodeKindCompute, "FreeBSD", "FreeBSD 14", "freebsd"},
		{"all empty defaults linux", NodeKindCompute, "", "", "linux"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeNodeOS(tc.kind, tc.platform, tc.osName); got != tc.want {
				t.Fatalf("normalizeNodeOS(%q, %q, %q) = %q, want %q", tc.kind, tc.platform, tc.osName, got, tc.want)
			}
		})
	}
}

func TestDispatchLatestUpdateForNodeFailsClosedOnLookupError(t *testing.T) {
	origLookup := lookupNodePlatformFn
	t.Cleanup(func() { lookupNodePlatformFn = origLookup })

	lookupErr := errors.New("transient db failure")
	lookupNodePlatformFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (string, string, string, error) {
		return "", "", "", lookupErr
	}

	h := NewHandler(nil, nil, nil, Options{PublicURL: "https://master.example.com"})
	nodeID := uuid.New()
	wsID := uuid.New()
	received := make(chan []byte, 1)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		ac := newAgentConn(nodeID, wsID, conn)
		h.hub.Register(ac)
		defer func() {
			ac.Close(websocket.CloseNormalClosure, "")
			h.hub.Unregister(ac)
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	clientConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer clientConn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for !h.hub.IsOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.hub.IsOnline(nodeID) {
		t.Fatal("expected fake agent online")
	}

	go func() {
		_, data, rErr := clientConn.ReadMessage()
		if rErr == nil {
			received <- data
		}
	}()

	dispatched, err := h.DispatchLatestUpdateForNode(context.Background(), wsID, nodeID, "amd64", "0.1.0")
	if dispatched {
		t.Fatal("expected dispatched=false when node platform lookup fails")
	}
	if !errors.Is(err, lookupErr) {
		t.Fatalf("expected lookup error %v, got %v", lookupErr, err)
	}
	select {
	case msg := <-received:
		t.Fatalf("expected zero update envelopes on lookup error, got %s", string(msg))
	case <-time.After(100 * time.Millisecond):
	}
}

func TestServeComputeInstallScripts(t *testing.T) {
	const masterURL = "https://compute-master.example.com"
	h := NewHandler(nil, nil, nil, Options{PublicURL: masterURL})

	t.Run("linux sh", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/install-compute.sh", nil)
		rec := httptest.NewRecorder()
		h.ServeComputeInstallSh(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for install-compute.sh, got %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/x-shellscript") {
			t.Fatalf("unexpected Content-Type for install-compute.sh: %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control: no-store, got %q", cc)
		}
		raw := rec.Body.Bytes()
		if bytes.Contains(raw, []byte{'\r'}) {
			t.Fatal("install-compute.sh response contains CR (\\r) bytes; must use Unix LF line endings")
		}
		body := string(raw)
		if !strings.HasPrefix(body, "#!/usr/bin/env bash\n") {
			t.Fatal("install-compute.sh must start with bash shebang")
		}
		if strings.Contains(body, "__DEFAULT_MASTER_URL__") {
			t.Fatal("install-compute.sh did not replace __DEFAULT_MASTER_URL__ placeholder")
		}
		if !strings.Contains(body, `DEFAULT_MASTER_URL="`+masterURL+`"`) {
			t.Fatalf("install-compute.sh missing injected master URL %q", masterURL)
		}
		if !strings.Contains(body, "INFOFLOW_AUTH_CODE") {
			t.Fatal("install-compute.sh must read auth code from INFOFLOW_AUTH_CODE")
		}
		if !strings.Contains(body, "agent_kind=compute&os=linux&arch=") {
			t.Fatal("install-compute.sh must query compute linux release endpoint")
		}
		if strings.Contains(body, `rm -rf "$CONFIG_DIR"`) {
			t.Fatal("install-compute.sh must not destructively rm -rf CONFIG_DIR")
		}
	})

	t.Run("windows ps1", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/install-compute.ps1", nil)
		rec := httptest.NewRecorder()
		h.ServeComputeInstallPs1(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for install-compute.ps1, got %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("unexpected Content-Type for install-compute.ps1: %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control: no-store, got %q", cc)
		}
		body := rec.Body.String()
		if strings.Contains(body, "__DEFAULT_MASTER_URL__") {
			t.Fatal("install-compute.ps1 did not replace __DEFAULT_MASTER_URL__ placeholder")
		}
		if !strings.Contains(body, `$DefaultMasterUrl = "`+masterURL+`"`) {
			t.Fatalf("install-compute.ps1 missing injected master URL %q", masterURL)
		}
		if !strings.Contains(body, "INFOFLOW_AUTH_CODE") {
			t.Fatal("install-compute.ps1 must read auth code from INFOFLOW_AUTH_CODE")
		}
		if !strings.Contains(body, "SmartScreen") {
			t.Fatal("install-compute.ps1 must include SmartScreen notice for unsigned binary")
		}
		if !strings.Contains(body, `HKCU:\Software\Microsoft\Windows\CurrentVersion\Run`) {
			t.Fatal("install-compute.ps1 must register HKCU Run autostart")
		}
		if !strings.Contains(body, "agent_kind=compute&os=windows&arch=amd64") {
			t.Fatal("install-compute.ps1 must query compute windows/amd64 release endpoint")
		}
		if strings.Contains(body, "$DestExe.tmp.$PID") {
			t.Fatal("install-compute.ps1 must not execute a temp binary without .exe suffix")
		}
		if !strings.Contains(body, ".tmp.$PID.exe") {
			t.Fatal("install-compute.ps1 must stage temporary binary with .exe suffix")
		}
	})
}

func TestComputeInstallScriptParityAndLF(t *testing.T) {
	pairs := []struct {
		embedded string
		repo     string
		mustLF   bool
	}{
		{
			embedded: "install_compute.sh",
			repo:     filepath.Join("..", "..", "..", "..", "scripts", "install-compute.sh"),
			mustLF:   true,
		},
		{
			embedded: "install_compute.ps1",
			repo:     filepath.Join("..", "..", "..", "..", "scripts", "install-compute.ps1"),
			mustLF:   false,
		},
	}

	for _, p := range pairs {
		t.Run(p.embedded, func(t *testing.T) {
			emb, err := os.ReadFile(p.embedded)
			if err != nil {
				t.Fatalf("failed to read embedded %s: %v", p.embedded, err)
			}
			repo, err := os.ReadFile(p.repo)
			if err != nil {
				t.Fatalf("failed to read repo %s: %v", p.repo, err)
			}
			if !bytes.Equal(emb, repo) {
				t.Fatalf("%s (%d bytes) and %s (%d bytes) diverged; must be byte-identical", p.embedded, len(emb), p.repo, len(repo))
			}
			if p.mustLF && bytes.Contains(emb, []byte{'\r'}) {
				t.Fatalf("%s contains CR (\\r) bytes; must use Unix LF line endings", p.embedded)
			}
		})
	}
}

func startFakeOnlineAgent(t *testing.T, h *Handler, wsID, nodeID uuid.UUID) chan []byte {
	t.Helper()
	received := make(chan []byte, 8)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		ac := newAgentConn(nodeID, wsID, conn)
		h.hub.Register(ac)
		defer func() {
			ac.Close(websocket.CloseNormalClosure, "")
			h.hub.Unregister(ac)
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	clientConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial fake agent failed: %v", err)
	}
	t.Cleanup(func() { _ = clientConn.Close() })

	deadline := time.Now().Add(2 * time.Second)
	for !h.hub.IsOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.hub.IsOnline(nodeID) {
		t.Fatalf("expected fake agent %s online", nodeID)
	}
	go func() {
		for {
			_, data, rErr := clientConn.ReadMessage()
			if rErr != nil {
				return
			}
			received <- data
		}
	}()
	return received
}

func TestBatchUpdateCollectsComputeTargetsAndEnforcesAuth(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origTargets := resolveUpdateTargetNodesFn
	origHasCompute := hasBoundComputeNodeFn
	origRelease := resolveReleaseForNodeFn
	origSync := ensureLatestReleasesSyncedForTargetsFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		resolveUpdateTargetNodesFn = origTargets
		hasBoundComputeNodeFn = origHasCompute
		resolveReleaseForNodeFn = origRelease
		ensureLatestReleasesSyncedForTargetsFn = origSync
	})

	wsID := uuid.New()
	userID := uuid.New()
	gwID := uuid.New()
	winComputeID := uuid.New()
	linuxComputeID := uuid.New()
	offlineComputeID := uuid.New()

	h := NewHandler(nil, nil, nil, Options{PublicURL: "https://master.example.com", SigningSecret: "test-secret"})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/nodes/batch-update", h.BatchUpdate)

	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}

	t.Run("non-admin explicit compute node_ids returns 403 ADMIN_REQUIRED", func(t *testing.T) {
		isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
		hasBoundComputeNodeFn = func(_ *Handler, _ context.Context, gotWS uuid.UUID, gotIDs []uuid.UUID) (bool, error) {
			if gotWS != wsID || len(gotIDs) != 1 || gotIDs[0] != winComputeID {
				t.Fatalf("unexpected hasBoundComputeNode args: ws=%s ids=%v", gotWS, gotIDs)
			}
			return true, nil
		}

		body, _ := json.Marshal(map[string]any{"node_ids": []uuid.UUID{winComputeID}})
		req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/batch-update", bytes.NewReader(body))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 ADMIN_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "ADMIN_REQUIRED") {
			t.Fatalf("expected ADMIN_REQUIRED error code, got %s", rec.Body.String())
		}
	})

	t.Run("sysadmin with PAT explicit compute node_ids returns 403 SESSION_REQUIRED", func(t *testing.T) {
		isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return true, nil }
		hasBoundComputeNodeFn = func(_ *Handler, _ context.Context, _ uuid.UUID, _ []uuid.UUID) (bool, error) {
			return true, nil
		}

		body, _ := json.Marshal(map[string]any{"node_ids": []uuid.UUID{linuxComputeID}})
		req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/batch-update", bytes.NewReader(body))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 SESSION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
			t.Fatalf("expected SESSION_REQUIRED error code, got %s", rec.Body.String())
		}
	})

	t.Run("sysadmin cookie session syncs deduplicated compute and gateway targets", func(t *testing.T) {
		startFakeOnlineAgent(t, h, wsID, gwID)
		winCh := startFakeOnlineAgent(t, h, wsID, winComputeID)
		linuxCh := startFakeOnlineAgent(t, h, wsID, linuxComputeID)

		isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return true, nil }
		hasBoundComputeNodeFn = func(_ *Handler, _ context.Context, _ uuid.UUID, _ []uuid.UUID) (bool, error) {
			t.Fatal("hasBoundComputeNode should not be called for authorized cookie sysadmin")
			return false, nil
		}
		resolveUpdateTargetNodesFn = func(_ *Handler, _ context.Context, gotWS uuid.UUID, _ []uuid.UUID, _ string, includeCompute bool) ([]NodeDTO, error) {
			if gotWS != wsID {
				t.Fatalf("unexpected wsID %s", gotWS)
			}
			if !includeCompute {
				t.Fatal("expected includeCompute=true for sysadmin cookie session")
			}
			return []NodeDTO{
				{ID: gwID, Name: "gw-1", NodeKind: NodeKindGateway, OSName: "Ubuntu", Arch: "amd64", AgentVersion: "0.4.0"},
				{ID: winComputeID, Name: "win-gpu", NodeKind: NodeKindCompute, Platform: "windows", OSName: "Windows 11", Arch: "x86_64", AgentVersion: "0.3.0"},
				{ID: linuxComputeID, Name: "linux-gpu", NodeKind: NodeKindCompute, Platform: "linux", OSName: "Ubuntu 24.04", Arch: "amd64", AgentVersion: "0.3.0"},
				{ID: offlineComputeID, Name: "linux-gpu-off", NodeKind: NodeKindCompute, Platform: "linux", OSName: "Ubuntu 24.04", Arch: "arm64", AgentVersion: "0.2.0"},
			}, nil
		}

		var synced []releaseTarget
		ensureLatestReleasesSyncedForTargetsFn = func(_ *Handler, _ context.Context, _ *uuid.UUID, targets []releaseTarget) (string, error) {
			synced = append([]releaseTarget(nil), targets...)
			return "0.4.0", nil
		}
		resolveReleaseForNodeFn = func(_ *Handler, _ *http.Request, dto NodeDTO, _ *uuid.UUID) (NodeReleaseDTO, error) {
			kind := normalizeNodeKind(dto.NodeKind)
			osName := normalizeNodeOS(kind, dto.Platform, dto.OSName)
			return NodeReleaseDTO{
				ID:        uuid.New(),
				AgentKind: kind,
				Version:   "0.4.0",
				OS:        osName,
				Arch:      normalizeNodeArch(dto.Arch),
				SHA256:    strings.Repeat("a", 64),
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/batch-update", bytes.NewReader([]byte(`{}`)))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
		}

		gotKeys := make(map[string]bool)
		for _, tgt := range synced {
			gotKeys[releasePlatformKey(tgt.agentKind, tgt.osName, tgt.arch)] = true
		}
		for _, want := range []string{"gateway:linux:amd64", "compute:windows:amd64", "compute:linux:amd64"} {
			if !gotKeys[want] {
				t.Fatalf("expected sync target %q in %v", want, gotKeys)
			}
		}
		if gotKeys["compute:linux:arm64"] {
			t.Fatalf("did not expect offline node target compute:linux:arm64 in %v", gotKeys)
		}
		if len(synced) != 3 {
			t.Fatalf("expected 3 deduplicated sync targets, got %d (%+v)", len(synced), synced)
		}

		var resp struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		statuses := make(map[string]string)
		for _, item := range resp.Data {
			statuses[item["name"].(string)] = item["status"].(string)
		}
		if statuses["gw-1"] != "up_to_date" || statuses["win-gpu"] != "dispatched" || statuses["linux-gpu"] != "dispatched" || statuses["linux-gpu-off"] != "offline" {
			t.Fatalf("unexpected batch update statuses: %+v", statuses)
		}

		for _, ch := range []chan []byte{winCh, linuxCh} {
			select {
			case msg := <-ch:
				if !strings.Contains(string(msg), `"type":"update"`) || !strings.Contains(string(msg), `"version":"0.4.0"`) {
					t.Fatalf("unexpected update message: %s", string(msg))
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for update dispatch to compute agent")
			}
		}
	})
}

func TestTriggerNodeUpdateComputeExplicitReleaseSkipsSync(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origGetNode := getNodeDTOFn
	origRelease := resolveReleaseForNodeFn
	origSync := ensureLatestReleasesSyncedForTargetsFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		getNodeDTOFn = origGetNode
		resolveReleaseForNodeFn = origRelease
		ensureLatestReleasesSyncedForTargetsFn = origSync
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	relID := uuid.New()

	h := NewHandler(nil, nil, nil, Options{PublicURL: "https://master.example.com", SigningSecret: "test-secret"})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/update", h.TriggerNodeUpdate)
	msgCh := startFakeOnlineAgent(t, h, wsID, nodeID)

	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	getNodeDTOFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (NodeDTO, error) {
		return NodeDTO{
			ID:           nodeID,
			WorkspaceID:  wsID,
			Name:         "win-compute",
			NodeKind:     NodeKindCompute,
			Platform:     "windows",
			OSName:       "Windows 11",
			Arch:         "amd64",
			Status:       StatusOnline,
			AgentVersion: "0.3.0",
		}, nil
	}
	ensureLatestReleasesSyncedForTargetsFn = func(_ *Handler, _ context.Context, _ *uuid.UUID, _ []releaseTarget) (string, error) {
		t.Fatal("sync should not run when explicit release_id is set and sync_if_needed is false")
		return "", nil
	}
	resolveReleaseForNodeFn = func(_ *Handler, _ *http.Request, dto NodeDTO, gotRelID *uuid.UUID) (NodeReleaseDTO, error) {
		if gotRelID == nil || *gotRelID != relID {
			t.Fatalf("expected explicit release_id %s, got %v", relID, gotRelID)
		}
		if dto.NodeKind != NodeKindCompute {
			t.Fatalf("expected compute node DTO, got %s", dto.NodeKind)
		}
		return NodeReleaseDTO{
			ID:        relID,
			AgentKind: NodeKindCompute,
			Version:   "0.3.5",
			OS:        "windows",
			Arch:      "amd64",
			SHA256:    strings.Repeat("b", 64),
			Signature: "sig",
			SizeBytes: 1234,
		}, nil
	}

	body, _ := json.Marshal(map[string]any{
		"release_id":     relID,
		"sync_if_needed": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/"+nodeID.String()+"/update", bytes.NewReader(body))
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case msg := <-msgCh:
		if !strings.Contains(string(msg), `"type":"update"`) || !strings.Contains(string(msg), relID.String()) {
			t.Fatalf("unexpected dispatched message: %s", string(msg))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for explicit update dispatch")
	}
	st, ok := h.hub.GetUpdateStatus(nodeID)
	if !ok || st.Stage != "dispatched" || st.TargetVersion != "0.3.5" {
		t.Fatalf("unexpected update status in hub: ok=%v st=%+v", ok, st)
	}
}

func TestEnsureLatestReleasesSyncedForTargetsComputePlatforms(t *testing.T) {
	defer ota.EnableLoopbackForTesting()()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent-manifest.json" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(ota.AgentManifest{
			Version: "0.4.0",
			Tag:     "v0.4.0",
			Assets: map[string]ota.AgentAsset{
				"compute-windows-amd64": {OS: "windows", Arch: "amd64", File: "infoflow-compute-agent-v0.4.0-windows-amd64.exe"},
				"compute-linux-amd64":   {OS: "linux", Arch: "amd64", File: "infoflow-compute-agent-v0.4.0-linux-amd64"},
			},
		})
	}))
	defer srv.Close()

	otaSvc := ota.NewService(nil, nil, ota.Options{
		DefaultBaseURL:    srv.URL,
		AllowInsecureHTTP: true,
	})
	h := NewHandler(nil, nil, nil, Options{})
	h.otaSvc = otaSvc

	_, _ = h.ensureLatestReleasesSyncedForTargets(context.Background(), nil, []releaseTarget{
		{agentKind: NodeKindCompute, osName: "windows", arch: "amd64"},
		{agentKind: NodeKindCompute, osName: "linux", arch: "amd64"},
	})
	if hits.Load() != 1 {
		t.Fatalf("expected 1 remote manifest check, got %d", hits.Load())
	}
}

func TestEffectiveReleaseDownloadFilename(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		osName   string
		want     string
	}{
		{"windows appends exe", "infoflow-compute-agent-v0.4.0-windows-amd64", "windows", "infoflow-compute-agent-v0.4.0-windows-amd64.exe"},
		{"windows preserves exe", "infoflow-compute-agent-v0.4.0-windows-amd64.exe", "windows", "infoflow-compute-agent-v0.4.0-windows-amd64.exe"},
		{"windows preserves uppercase EXE", "agent.EXE", "WINDOWS", "agent.EXE"},
		{"linux untouched", "infoflow-compute-agent-v0.4.0-linux-amd64", "linux", "infoflow-compute-agent-v0.4.0-linux-amd64"},
		{"strips path traversal", "../../evil.exe", "windows", "evil.exe"},
		{"empty fallback windows", "   ", "windows", "infoflow-agent.exe"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := effectiveReleaseDownloadFilename(tc.filename, tc.osName); got != tc.want {
				t.Fatalf("effectiveReleaseDownloadFilename(%q, %q) = %q, want %q", tc.filename, tc.osName, got, tc.want)
			}
		})
	}
}

func TestGetWorkspaceReleaseDownloadURL(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origLookup := lookupReleaseByIDFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		lookupReleaseByIDFn = origLookup
	})

	wsID := uuid.New()
	relID := uuid.New()
	userID := uuid.New()
	tmpBin := filepath.Join(t.TempDir(), "infoflow-compute-agent.exe")
	if err := os.WriteFile(tmpBin, []byte("MZdemo"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(nil, nil, nil, Options{
		PublicURL:     "https://master.example.com",
		SigningSecret: "test-signing-secret",
	})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/releases/{releaseId}/download-url", h.GetWorkspaceReleaseDownloadURL)

	t.Run("rejects guest or unauthorized role", func(t *testing.T) {
		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
			return "", httpx.Forbidden("FORBIDDEN", "insufficient workspace role")
		}
		req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/releases/"+relID.String()+"/download-url", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns 404 when binary missing on disk", func(t *testing.T) {
		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
			return auth.RoleMember, nil
		}
		lookupReleaseByIDFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (NodeReleaseDTO, string, error) {
			return NodeReleaseDTO{ID: relID, AgentKind: NodeKindCompute, OS: "windows", Arch: "amd64"}, filepath.Join(t.TempDir(), "missing.exe"), nil
		}
		req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/releases/"+relID.String()+"/download-url", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns verifiable signed download url", func(t *testing.T) {
		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
			return auth.RoleMember, nil
		}
		lookupReleaseByIDFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (NodeReleaseDTO, string, error) {
			return NodeReleaseDTO{
				ID:        relID,
				AgentKind: NodeKindCompute,
				Version:   "0.4.0",
				OS:        "windows",
				Arch:      "amd64",
				Filename:  "infoflow-compute-agent-v0.4.0-windows-amd64.exe",
				SizeBytes: 6,
			}, tmpBin, nil
		}
		req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/releases/"+relID.String()+"/download-url", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control: no-store, got %q", cc)
		}
		var env struct {
			Data struct {
				Release      NodeReleaseDTO `json:"release"`
				DownloadURL  string         `json:"download_url"`
				DownloadPath string         `json:"download_path"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if !strings.HasPrefix(env.Data.DownloadPath, "/api/v1/agent/releases/"+relID.String()+"/download?") {
			t.Fatalf("unexpected download_path: %q", env.Data.DownloadPath)
		}
		parsed, err := url.Parse(env.Data.DownloadURL)
		if err != nil {
			t.Fatalf("invalid download_url %q: %v", env.Data.DownloadURL, err)
		}
		exp := parsed.Query().Get("exp")
		sig := parsed.Query().Get("sig")
		if !h.verifyInstallerDownload(relID, exp, sig) {
			t.Fatalf("returned signed url failed verification: %s", env.Data.DownloadURL)
		}
	})

	t.Run("falls back to releasesDir when stored absolute path moved", func(t *testing.T) {
		relDir := t.TempDir()
		fileName := "infoflow-compute-agent-0.4.0-windows-amd64-deadbeef"
		fallbackPath := filepath.Join(relDir, fileName)
		if err := os.WriteFile(fallbackPath, []byte("MZfallback"), 0o600); err != nil {
			t.Fatal(err)
		}
		hFallback := NewHandler(nil, nil, nil, Options{
			ReleasesDir:   relDir,
			PublicURL:     "https://master.example.com",
			SigningSecret: "test-signing-secret",
		})
		rFallback := chi.NewRouter()
		rFallback.Get("/workspaces/{wsId}/nodes/releases/{releaseId}/download-url", hFallback.GetWorkspaceReleaseDownloadURL)

		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
			return auth.RoleMember, nil
		}
		lookupReleaseByIDFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (NodeReleaseDTO, string, error) {
			return NodeReleaseDTO{ID: relID, AgentKind: NodeKindCompute, OS: "windows", Arch: "amd64"}, "/old/mount/path/" + fileName, nil
		}
		req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/releases/"+relID.String()+"/download-url", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID}))
		rec := httptest.NewRecorder()
		rFallback.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 with releasesDir fallback, got %d: %s", rec.Code, rec.Body.String())
		}
		if _, err := hFallback.resolveReleaseFilePath("/old/mount/path/../" + fileName); err != nil {
			t.Fatalf("expected clean basename fallback to resolve file: %v", err)
		}
		if _, err := hFallback.resolveReleaseFilePath(".."); err == nil {
			t.Fatal("expected '..' path to be rejected")
		}
	})
}
