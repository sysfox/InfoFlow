package ota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/google/uuid"
)

func TestParseAndCompareSemver(t *testing.T) {
	if _, ok := ParseSemver("0.1.0-rc.1"); ok {
		t.Fatal("expected prerelease to be rejected")
	}
	if _, ok := ParseSemver("0.1"); ok {
		t.Fatal("expected 2-part version to be rejected")
	}
	if s, ok := ParseSemver("v1.2.3"); !ok || s.Major != 1 || s.Minor != 2 || s.Patch != 3 {
		t.Fatalf("unexpected parse result: %+v ok=%v", s, ok)
	}
	if !IsNewer("0.2.0", "0.1.9") {
		t.Fatal("expected 0.2.0 > 0.1.9")
	}
	if !IsNewer("v1.0.0", "0.9.9") {
		t.Fatal("expected v1.0.0 > 0.9.9")
	}
	if IsNewer("0.1.0", "0.2.0") {
		t.Fatal("expected 0.1.0 not newer than 0.2.0")
	}
	if IsNewer("0.2.0", "0.2.0") {
		t.Fatal("expected equal versions not newer")
	}
	if IsNewer("invalid", "0.1.0") {
		t.Fatal("expected invalid version not newer")
	}
}

func TestValidateRemoteAndAssetURLs(t *testing.T) {
	if err := ValidateRemoteURL("https://github.com/sysfox/InfoFlow/releases/latest/download", false); err != nil {
		t.Fatalf("expected valid GitHub HTTPS URL, got %v", err)
	}
	if err := ValidateRemoteURL("http://github.com/sysfox/InfoFlow", false); err == nil {
		t.Fatal("expected HTTP URL to be rejected when allowInsecureHTTP=false")
	}
	if err := ValidateRemoteURL("https://127.0.0.1/agent-manifest.json", false); err == nil {
		t.Fatal("expected loopback IP to be rejected")
	}
	if err := ValidateRemoteURL("https://10.0.0.1/agent-manifest.json", false); err == nil {
		t.Fatal("expected private IP to be rejected")
	}
	for _, bad := range []string{
		"http://127.0.0.1/agent-manifest.json",
		"http://localhost/agent-manifest.json",
		"http://10.0.0.1/agent-manifest.json",
		"http://100.100.100.200/latest/meta-data/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[64:ff9b::a9fe:a9fe]/agent-manifest.json",
		"http://metadata.google.internal/agent-manifest.json",
	} {
		if err := ValidateRemoteURL(bad, true); err == nil {
			t.Fatalf("expected %q to be rejected even when allowInsecureHTTP=true", bad)
		}
	}
	if err := ValidateRemoteURL("https://user:pass@example.com/agent-manifest.json", false); err == nil {
		t.Fatal("expected embedded credentials to be rejected")
	}
	if err := ValidateAssetDownloadURL(
		"https://objects.githubusercontent.com/some/path",
		"https://github.com/sysfox/InfoFlow/releases/latest/download",
		false,
	); err != nil {
		t.Fatalf("expected official GitHub asset host to be allowed, got %v", err)
	}
	if err := ValidateAssetDownloadURL(
		"https://evil.example.com/agent",
		"https://github.com/sysfox/InfoFlow/releases/latest/download",
		false,
	); err == nil {
		t.Fatal("expected untrusted cross-host download to be rejected")
	}
	if err := ValidateAssetDownloadURL(
		"https://mirror.example.com/infoflow/infoflow-agent-v0.2.0-linux-amd64",
		"https://mirror.example.com/infoflow",
		false,
	); err != nil {
		t.Fatalf("expected same-origin mirror asset to be allowed, got %v", err)
	}
}

type fakeImporter struct {
	imported      []ImportAgentReleaseInput
	skipNext      bool
	importErr     error
	dispatchCalls int
}

func (f *fakeImporter) ImportAgentRelease(_ context.Context, in ImportAgentReleaseInput) (ImportAgentReleaseResult, error) {
	if f.importErr != nil {
		return ImportAgentReleaseResult{}, f.importErr
	}
	f.imported = append(f.imported, in)
	return ImportAgentReleaseResult{
		ReleaseID: uuid.New(),
		Version:   in.Version,
		OS:        in.OS,
		Arch:      in.Arch,
		SHA256:    in.SHA256,
		Imported:  !f.skipNext,
		Skipped:   f.skipNext,
	}, nil
}

func (f *fakeImporter) DispatchLatestUpdateAll(_ context.Context) ([]AgentAutoDispatchResult, error) {
	f.dispatchCalls++
	return []AgentAutoDispatchResult{{NodeID: uuid.New(), Name: "node-1", Status: "dispatched", Version: "0.2.0"}}, nil
}

func (f *fakeImporter) DispatchLatestUpdateForNode(_ context.Context, _, _ uuid.UUID, _, _ string) (bool, error) {
	f.dispatchCalls++
	return true, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCheckAndSyncAgentsFlow(t *testing.T) {
	allowLoopbackForTests = true
	t.Cleanup(func() { allowLoopbackForTests = false })
	amd64Data := []byte("fake-static-amd64-agent-binary")
	arm64Data := []byte("fake-static-arm64-agent-binary")
	tamper := false

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent-manifest.json":
			armSHA := sha256Hex(arm64Data)
			if tamper {
				armSHA = "0000000000000000000000000000000000000000000000000000000000000000"
			}
			m := AgentManifest{
				Version:      "0.2.0",
				Tag:          "v0.2.0",
				ReleaseDate:  "2026-12-29",
				ReleaseNotes: "Test release notes",
				Assets: map[string]AgentAsset{
					"linux-amd64": {
						OS:        "linux",
						Arch:      "amd64",
						File:      "infoflow-agent-v0.2.0-linux-amd64",
						URL:       srv.URL + "/infoflow-agent-v0.2.0-linux-amd64",
						SizeBytes: int64(len(amd64Data)),
						SHA256:    sha256Hex(amd64Data),
					},
					"linux-arm64": {
						OS:        "linux",
						Arch:      "arm64",
						File:      "infoflow-agent-v0.2.0-linux-arm64",
						URL:       srv.URL + "/infoflow-agent-v0.2.0-linux-arm64",
						SizeBytes: int64(len(arm64Data)),
						SHA256:    armSHA,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/infoflow-agent-v0.2.0-linux-amd64":
			_, _ = w.Write(amd64Data)
		case "/infoflow-agent-v0.2.0-linux-arm64":
			_, _ = w.Write(arm64Data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	imp := &fakeImporter{}
	svc := NewService(nil, imp, Options{
		DefaultBaseURL:    srv.URL,
		AllowInsecureHTTP: true,
		MaxBinaryBytes:    1024 * 1024,
	})

	snap, err := svc.CheckNow(context.Background())
	if err != nil {
		t.Fatalf("CheckNow failed: %v", err)
	}
	if snap.RemoteManifest == nil || snap.RemoteManifest.Version != "0.2.0" {
		t.Fatalf("unexpected remote manifest: %+v", snap.RemoteManifest)
	}

	res, err := svc.SyncAgents(context.Background(), true, nil)
	if err != nil {
		t.Fatalf("SyncAgents failed: %v", err)
	}
	if len(imp.imported) != 2 {
		t.Fatalf("expected 2 imported binaries, got %d", len(imp.imported))
	}
	if imp.dispatchCalls != 1 {
		t.Fatalf("expected 1 auto-dispatch call, got %d", imp.dispatchCalls)
	}
	if len(res.Dispatched) != 1 || res.Dispatched[0].Status != "dispatched" {
		t.Fatalf("unexpected dispatch results: %+v", res.Dispatched)
	}

	// Tampered SHA-256 must fail closed for arm64 while still reporting per-arch outcome.
	tamper = true
	imp.imported = nil
	res2, err := svc.SyncAgents(context.Background(), false, nil)
	if err == nil {
		t.Fatal("expected error when SHA-256 verification fails")
	}
	if len(imp.imported) != 1 || imp.imported[0].Arch != "amd64" {
		t.Fatalf("expected only verified amd64 binary to be imported, got %+v", imp.imported)
	}
	if res2.Items[1].Status != "failed" {
		t.Fatalf("expected arm64 item status=failed, got %+v", res2.Items[1])
	}

	// Importer conflict error is propagated cleanly.
	tamper = false
	imp.importErr = errors.New("conflict")
	if _, err := svc.SyncAgents(context.Background(), false, nil); err == nil {
		t.Fatal("expected importer error to propagate")
	}

	if got := svc.CachedRemoteVersion(); got != "0.2.0" {
		t.Fatalf("expected CachedRemoteVersion=0.2.0, got %q", got)
	}
	if got := svc.CachedRemoteVersionForArch("amd64"); got != "0.2.0" {
		t.Fatalf("expected CachedRemoteVersionForArch(amd64)=0.2.0, got %q", got)
	}
	if got := svc.CachedRemoteVersionForArch("riscv64"); got != "" {
		t.Fatalf("expected empty CachedRemoteVersionForArch for missing arch, got %q", got)
	}
	if svc.LastCheckedAt() == nil {
		t.Fatal("expected LastCheckedAt to be populated")
	}
	if got := svc.LastCheckError(); got != "" {
		t.Fatalf("expected empty LastCheckError after healthy check, got %q", got)
	}

	// Verify LastCheckError records failures and clears on subsequent success.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer failSrv.Close()

	failSvc := NewService(nil, imp, Options{
		DefaultBaseURL:    failSrv.URL,
		AllowInsecureHTTP: true,
		MaxBinaryBytes:    1024 * 1024,
	})
	if _, err := failSvc.CheckNow(context.Background()); err == nil {
		t.Fatal("expected CheckNow to fail against 502 server")
	}
	if failSvc.LastCheckError() == "" {
		t.Fatal("expected LastCheckError to be non-empty after failed check")
	}
	failSvc.opts.DefaultBaseURL = srv.URL
	if _, err := failSvc.CheckNow(context.Background()); err != nil {
		t.Fatalf("expected CheckNow recovery to succeed, got %v", err)
	}
	if got := failSvc.LastCheckError(); got != "" {
		t.Fatalf("expected LastCheckError to clear after successful check, got %q", got)
	}
}

func TestFetchAgentManifestSendsNoCacheHeaders(t *testing.T) {
	allowLoopbackForTests = true
	t.Cleanup(func() { allowLoopbackForTests = false })
	var gotCacheControl, gotPragma string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCacheControl = r.Header.Get("Cache-Control")
		gotPragma = r.Header.Get("Pragma")
		_ = json.NewEncoder(w).Encode(AgentManifest{
			Version: "0.3.1",
			Tag:     "v0.3.1",
			Assets:  map[string]AgentAsset{},
		})
	}))
	defer srv.Close()

	if _, err := fetchAgentManifest(srv.URL, true, defaultManifestFetchTimout); err != nil {
		t.Fatalf("fetchAgentManifest failed: %v", err)
	}
	if gotCacheControl != "no-cache" {
		t.Fatalf("expected Cache-Control: no-cache, got %q", gotCacheControl)
	}
	if gotPragma != "no-cache" {
		t.Fatalf("expected Pragma: no-cache, got %q", gotPragma)
	}
}

func TestSafeHTTPClientBlocksRedirectsAndRebinding(t *testing.T) {
	allowLoopbackForTests = true
	t.Cleanup(func() { allowLoopbackForTests = false })

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer src.Close()

	client := newSafeHTTPClient(5e9, src.URL, true)
	resp, err := client.Get(src.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 without following redirect, got %d", resp.StatusCode)
	}

	origLookup := lookupOTANetIP
	t.Cleanup(func() { lookupOTANetIP = origLookup })
	lookupOTANetIP = func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
	}
	if _, err := resolveAndValidateOTAHost(context.Background(), "evil.example.com"); err == nil {
		t.Fatal("expected DNS resolution to 169.254.169.254 to be blocked")
	}
}

func TestPublicURLContextRoundTrip(t *testing.T) {
	if got := PublicURLFromContext(context.Background()); got != "" {
		t.Fatalf("expected empty public URL, got %q", got)
	}
	ctx := WithPublicURL(context.Background(), "https://panel.example.com/")
	if got := PublicURLFromContext(ctx); got != "https://panel.example.com" {
		t.Fatalf("expected trimmed public URL, got %q", got)
	}
}

func TestAgentManifestParsesComputeAssets(t *testing.T) {
	defer EnableLoopbackForTesting()()
	rawManifest := `{
		"version": "0.4.0",
		"tag": "v0.4.0",
		"releaseDate": "2026-12-29",
		"assets": {
			"gateway-linux-amd64": {
				"agent_kind": "gateway",
				"os": "linux",
				"arch": "amd64",
				"file": "infoflow-agent-v0.4.0-linux-amd64",
				"size_bytes": 100,
				"sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			},
			"compute-windows-amd64": {
				"agent_kind": "compute",
				"os": "windows",
				"arch": "amd64",
				"file": "infoflow-compute-agent-v0.4.0-windows-amd64.exe",
				"size_bytes": 200,
				"sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			},
			"linux-amd64": {
				"os": "linux",
				"arch": "amd64",
				"file": "infoflow-agent-v0.4.0-linux-amd64",
				"size_bytes": 100,
				"sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			}
		}
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent-manifest.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(rawManifest))
	}))
	defer srv.Close()

	manifest, err := fetchAgentManifest(srv.URL, true, defaultManifestFetchTimout)
	if err != nil {
		t.Fatalf("fetchAgentManifest failed: %v", err)
	}
	if got := manifest.Assets["gateway-linux-amd64"].AgentKind; got != AgentKindGateway {
		t.Fatalf("expected gateway-linux-amd64 agent_kind=gateway, got %q", got)
	}
	if got := manifest.Assets["compute-windows-amd64"].AgentKind; got != AgentKindCompute {
		t.Fatalf("expected compute-windows-amd64 agent_kind=compute, got %q", got)
	}
	if got := manifest.Assets["compute-windows-amd64"].OS; got != "windows" {
		t.Fatalf("expected compute-windows-amd64 os=windows, got %q", got)
	}
	if got := manifest.Assets["linux-amd64"].AgentKind; got != AgentKindGateway {
		t.Fatalf("expected legacy linux-amd64 agent_kind to default to gateway, got %q", got)
	}
}

func TestMarkSyncedVersionOnlyAdvances(t *testing.T) {
	svc := NewService(nil, nil, Options{})
	svc.MarkSyncedVersion("")
	if got := svc.Status(context.Background()).LastSyncVersion; got != "" {
		t.Fatalf("expected empty LastSyncVersion, got %q", got)
	}

	svc.MarkSyncedVersion("0.6.1")
	snap := svc.Status(context.Background())
	if snap.LastSyncVersion != "0.6.1" {
		t.Fatalf("expected 0.6.1, got %q", snap.LastSyncVersion)
	}
	if snap.LastSyncedAt == nil {
		t.Fatal("expected LastSyncedAt to be set")
	}

	// Older version must not downgrade LastSyncVersion
	svc.MarkSyncedVersion("0.5.0")
	if got := svc.Status(context.Background()).LastSyncVersion; got != "0.6.1" {
		t.Fatalf("expected 0.6.1 to remain after older mark, got %q", got)
	}

	// Newer version advances LastSyncVersion
	svc.MarkSyncedVersion("0.7.0")
	if got := svc.Status(context.Background()).LastSyncVersion; got != "0.7.0" {
		t.Fatalf("expected 0.7.0, got %q", got)
	}
}
