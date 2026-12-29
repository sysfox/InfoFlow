package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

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
