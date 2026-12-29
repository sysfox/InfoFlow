package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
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
