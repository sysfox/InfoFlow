package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestParseNextRun(t *testing.T) {
	base := time.Date(2026, 12, 29, 10, 15, 0, 0, time.UTC)

	next, err := parseNextRun("@every 5m", base)
	if err != nil || !next.Equal(base.Add(5*time.Minute)) {
		t.Fatalf("@every 5m failed: next=%v err=%v", next, err)
	}
	if _, err := parseNextRun("@every 5s", base); err == nil {
		t.Fatal("expected @every 5s to be rejected (< 30s)")
	}

	next, err = parseNextRun("*/10 * * * *", base)
	if err != nil || next.Minute() != 20 || next.Hour() != 10 {
		t.Fatalf("*/10 cron failed: next=%v err=%v", next, err)
	}

	next, err = parseNextRun("0 12 * * *", base)
	if err != nil || next.Hour() != 12 || next.Minute() != 0 {
		t.Fatalf("0 12 * * * failed: next=%v err=%v", next, err)
	}

	if _, err := parseNextRun("invalid cron", base); err == nil {
		t.Fatal("expected invalid cron error")
	}
}

func TestAlertConditionEvaluation(t *testing.T) {
	if !evaluateCondition(85.5, "gt", 80) {
		t.Fatal("expected 85.5 > 80")
	}
	if evaluateCondition(79.9, "gt", 80) {
		t.Fatal("expected 79.9 not > 80")
	}
	if !evaluateCondition(10, "lt", 20) {
		t.Fatal("expected 10 < 20")
	}
	if !evaluateCondition(1, "eq", 1) {
		t.Fatal("expected 1 == 1")
	}
	snap := TelemetrySnapshot{CPUPercent: 42.5, MemPercent: 60.1, DiskPercent: 75.0, Load1: 1.25}
	if v, ok := metricValue("cpu", snap); !ok || v != 42.5 {
		t.Fatalf("unexpected cpu value: %v %v", v, ok)
	}
}

func TestBlockedWebhookURL(t *testing.T) {
	cases := []struct {
		url     string
		blocked bool
	}{
		{"http://127.0.0.1:8080/hook", true},
		{"http://169.254.169.254/latest/meta-data/", true},
		{"http://10.0.0.5/internal", true},
		{"http://192.168.1.1/hook", true},
		{"http://100.100.100.200/latest/meta-data/", true}, // CGNAT / Alibaba metadata
		{"http://100.64.0.1/hook", true},                   // CGNAT / Tailscale
		{"http://[::ffff:100.64.0.1]/hook", true},          // IPv4-mapped IPv6 CGNAT
		{"http://[::ffff:127.0.0.1]/hook", true},           // IPv4-mapped IPv6 loopback
		{"http://0.0.0.1/hook", true},                      // 0.0.0.0/8 "this network"
		{"http://[64:ff9b::127.0.0.1]/hook", true},         // NAT64 wrapping loopback
		{"http://[2002:7f00:1::]/hook", true},              // 6to4
		{"http://[2001::1]/hook", true},                    // Teredo
		{"http://224.0.0.1/hook", true},                    // IPv4 multicast
		{"http://239.255.255.250/hook", true},              // IPv4 admin multicast
		{"http://[ff05::1]/hook", true},                    // IPv6 non-link-local multicast
		{"http://255.255.255.255/hook", true},              // IPv4 broadcast
		{"http://198.18.0.1/hook", true},                   // Benchmarking
		{"http://240.0.0.1/hook", true},                    // Reserved
		{"file:///etc/passwd", true},
		{"ftp://example.com/hook", true},
		{"https://93.184.216.34/webhook", false},            // Public IPv4 literal
		{"https://[2606:2800:220:1:248:1893:25c8:1946]/hook", false}, // Public IPv6 literal
	}
	for _, tc := range cases {
		if got := isBlockedWebhookURL(tc.url); got != tc.blocked {
			t.Errorf("isBlockedWebhookURL(%q) = %v, want %v", tc.url, got, tc.blocked)
		}
	}
}

func TestBlockedWebhookAddrTable(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "100.100.100.200", "100.127.255.254",
		"0.0.0.0", "0.0.0.1", "198.18.0.1", "224.0.0.1", "239.1.2.3",
		"240.0.0.1", "255.255.255.255",
		"::", "::1", "::127.0.0.1", "::ffff:127.0.0.1", "::ffff:100.64.0.1",
		"::ffff:100.100.100.200", "::ffff:0.0.0.1", "64:ff9b::127.0.0.1",
		"64:ff9b:1::1", "2002::1", "2001::1", "2001:db8::1", "fc00::1",
		"fe80::1", "ff02::1", "ff05::1",
	}
	for _, s := range blocked {
		addr := netip.MustParseAddr(s)
		if !isBlockedWebhookAddr(addr) {
			t.Errorf("expected %s to be blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"}
	for _, s := range allowed {
		addr := netip.MustParseAddr(s)
		if isBlockedWebhookAddr(addr) {
			t.Errorf("expected public IP %s to be allowed", s)
		}
	}
}

func TestSafeWebhookTransportBlocksLoopbackDial(t *testing.T) {
	// Even if a request reaches the transport directly (e.g., via DNS rebinding or redirect),
	// DialContext must refuse to connect to loopback/private targets.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: newSafeWebhookTransport(),
	}
	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{}`))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected safe webhook transport to block loopback server")
	}
}

func TestOfflineAlertCooldownAndPruning(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{})
	ruleID := uuid.New()
	nodeID := uuid.New()
	otherNodeID := uuid.New()
	rl := NodeAlertRuleDTO{ID: ruleID, Metric: "offline", CooldownSec: 300}

	t0 := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	if !h.shouldFireOfflineAlert(rl, nodeID, t0) {
		t.Fatal("expected first offline transition to fire")
	}
	// Duplicate offline event while still firing must not re-fire.
	if h.shouldFireOfflineAlert(rl, nodeID, t0.Add(10*time.Second)) {
		t.Fatal("expected duplicate offline event while firing to be suppressed")
	}
	// Node reconnects -> clears isFiring, preserves lastFiredAt for cooldown.
	h.markOfflineAlertResolved(nodeID)
	// Rapid flap within cooldown_sec (300s) must be suppressed.
	if h.shouldFireOfflineAlert(rl, nodeID, t0.Add(60*time.Second)) {
		t.Fatal("expected flapping offline event within cooldown_sec to be suppressed")
	}
	// Once cooldown elapses, next offline transition fires again.
	if !h.shouldFireOfflineAlert(rl, nodeID, t0.Add(301*time.Second)) {
		t.Fatal("expected offline event after cooldown_sec to fire")
	}

	// Verify pruning removes entries on node/rule deletion.
	_ = h.shouldFireOfflineAlert(rl, otherNodeID, t0)
	h.pruneAlertStateForNode(nodeID)
	if _, exists := h.alertState[ruleID.String()+":"+nodeID.String()]; exists {
		t.Fatal("expected alertState for deleted node to be pruned")
	}
	if _, exists := h.alertState[ruleID.String()+":"+otherNodeID.String()]; !exists {
		t.Fatal("expected alertState for other node to remain")
	}
	h.pruneAlertStateForRule(ruleID)
	if len(h.alertState) != 0 {
		t.Fatalf("expected all alertState entries for deleted rule to be pruned, left=%d", len(h.alertState))
	}
}

func TestReleaseAndInstallerSignatures(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{SigningSecret: "test-secret-key"})
	relID := uuid.New()

	sig1 := h.signRelease("0.1.0", "linux", "amd64", "abc123")
	sig2 := h.signRelease("0.1.0", "linux", "amd64", "abc124")
	if len(sig1) != 64 || sig1 == sig2 {
		t.Fatalf("unexpected release signatures: %q vs %q", sig1, sig2)
	}

	futureExp := strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10)
	expUnix, _ := strconv.ParseInt(futureExp, 10, 64)
	dlSig := h.signInstallerDownload(relID, expUnix)
	if !h.verifyInstallerDownload(relID, futureExp, dlSig) {
		t.Fatal("expected valid signed installer URL to verify")
	}
	if h.verifyInstallerDownload(uuid.New(), futureExp, dlSig) {
		t.Fatal("expected wrong releaseID to fail signature verification")
	}
	if h.verifyInstallerDownload(relID, futureExp, "deadbeef") {
		t.Fatal("expected forged signature to fail")
	}

	pastExp := strconv.FormatInt(time.Now().Add(-10*time.Second).Unix(), 10)
	pastUnix, _ := strconv.ParseInt(pastExp, 10, 64)
	pastSig := h.signInstallerDownload(relID, pastUnix)
	if h.verifyInstallerDownload(relID, pastExp, pastSig) {
		t.Fatal("expected expired signed download URL to fail")
	}
}

func TestValidateRemotePath(t *testing.T) {
	if p, err := validateRemotePath("/var/log/../log/syslog"); err != nil || p != "/var/log/syslog" {
		t.Fatalf("expected cleaned path /var/log/syslog, got %q err=%v", p, err)
	}
	if _, err := validateRemotePath("relative/path"); err == nil {
		t.Fatal("expected relative path to be rejected")
	}
	if _, err := validateRemotePath("/tmp/bad\x00name"); err == nil {
		t.Fatal("expected null-byte path to be rejected")
	}
}

func TestServeInstallScriptInjectsMasterAndLF(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{PublicURL: "https://panel.example.com"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/install.sh", nil)
	rec := httptest.NewRecorder()
	h.ServeInstallScript(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `DEFAULT_MASTER_URL="https://panel.example.com"`) {
		t.Fatal("expected master URL injected into install script")
	}
	if strings.Contains(body, "\r") {
		t.Fatal("install script must use Unix LF line endings without CR")
	}
}

func TestIsValidReleaseVersion(t *testing.T) {
	valid := []string{"0.1.0", "0.2.0", "1.2.3-rc.1", "v1.0.0+build.123"}
	for _, v := range valid {
		if !isValidReleaseVersion(v) {
			t.Errorf("expected version %q to be valid", v)
		}
	}
	invalid := []string{"", "../evil", "0.1/0", "0.1\\0", "0.1 0", "a..b", ".hidden"}
	for _, v := range invalid {
		if isValidReleaseVersion(v) {
			t.Errorf("expected version %q to be rejected", v)
		}
	}
}

func TestReleaseMutationsRequireSystemAdmin(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
	})

	// Simulate a workspace owner who is NOT a system admin.
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	wsID := uuid.New()
	relID := uuid.New()
	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}

	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/nodes/releases", h.UploadRelease)
	r.Delete("/workspaces/{wsId}/nodes/releases/{releaseId}", h.DeleteRelease)
	r.Post("/workspaces/{wsId}/nodes/releases/{releaseId}/set-latest", h.SetLatestRelease)

	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"UploadRelease", http.MethodPost, "/workspaces/" + wsID.String() + "/nodes/releases"},
		{"DeleteRelease", http.MethodDelete, "/workspaces/" + wsID.String() + "/nodes/releases/" + relID.String()},
		{"SetLatestRelease", http.MethodPost, "/workspaces/" + wsID.String() + "/nodes/releases/" + relID.String() + "/set-latest"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 Forbidden for non-admin workspace owner, got %d: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("failed to decode error JSON: %v", err)
			}
			if body.Error.Code != "ADMIN_REQUIRED" {
				t.Fatalf("expected error code ADMIN_REQUIRED, got %q", body.Error.Code)
			}
		})
	}
}

func TestSystemdUnitValidation(t *testing.T) {
	valid := []string{
		"nginx.service",
		"infoflow-agent.service",
		"postgresql@16-main.service",
		"docker",
		"ssh_daemon.socket",
	}
	for _, u := range valid {
		if !isValidSystemdUnit(u) {
			t.Errorf("expected unit %q to be valid", u)
		}
	}
	invalid := []string{
		"",
		"--now",
		"--root=/tmp",
		"-H",
		"-",
		".hidden",
		"../etc/passwd",
		"foo..bar",
		"nginx;rm -rf /",
		"nginx service",
		strings.Repeat("a", 257),
	}
	for _, u := range invalid {
		if isValidSystemdUnit(u) {
			t.Errorf("expected unit %q to be rejected", u)
		}
	}
}

func TestFormatAttachmentDisposition(t *testing.T) {
	cases := []struct {
		raw      string
		fallback string
	}{
		{`normal.bin`, "download"},
		{`../../etc/passwd`, "download"},
		{`evil\`, "download"},
		{`bad"; filename*=UTF-8''pwn.exe`, "download"},
		{"hdr\r\nX-Evil: 1", "download"},
		{"", "fallback.bin"},
		{"..", "fallback.bin"},
	}
	for _, tc := range cases {
		cd := formatAttachmentDisposition(tc.raw, tc.fallback)
		if !strings.HasPrefix(cd, "attachment;") {
			t.Errorf("formatAttachmentDisposition(%q) = %q, want attachment header", tc.raw, cd)
		}
		if strings.ContainsAny(cd, "\r\n") {
			t.Errorf("formatAttachmentDisposition(%q) leaked CR/LF: %q", tc.raw, cd)
		}
		if strings.Contains(cd, "..") || strings.Contains(cd, "etc/") || strings.Contains(cd, "X-Evil") && strings.Contains(cd, "\n") {
			t.Errorf("formatAttachmentDisposition(%q) leaked path/header injection: %q", tc.raw, cd)
		}
		// Must not contain unquoted injected filename* parameter
		if strings.Contains(cd, `; filename*=`) {
			t.Errorf("formatAttachmentDisposition(%q) allowed parameter injection: %q", tc.raw, cd)
		}
	}
}

func TestVerifyInstallerDownloadRejectsEmptySecret(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{SigningSecret: ""})
	relID := uuid.New()
	expUnix := time.Now().Add(5 * time.Minute).Unix()
	expStr := strconv.FormatInt(expUnix, 10)
	// Even if someone computes the HMAC with an empty key, verify must fail closed.
	emptyKeySig := h.signInstallerDownload(relID, expUnix)
	if h.verifyInstallerDownload(relID, expStr, emptyKeySig) {
		t.Fatal("verifyInstallerDownload must fail closed when signingSecret is empty")
	}
}

func TestReleaseArchNormalizationAndValidation(t *testing.T) {
	if got := normalizeNodeArch("X86_64"); got != "amd64" {
		t.Fatalf("expected X86_64 -> amd64, got %q", got)
	}
	if got := normalizeNodeArch("  AARCH64 "); got != "arm64" {
		t.Fatalf("expected AARCH64 -> arm64, got %q", got)
	}

	amd64Rel := NodeReleaseDTO{OS: "linux", Arch: "amd64"}
	arm64Node := NodeDTO{Arch: "aarch64"}
	if err := validateReleaseForNode(amd64Rel, arm64Node); err == nil {
		t.Fatal("expected arch mismatch (amd64 release on arm64 node) to be rejected")
	}

	amd64Node := NodeDTO{Arch: "X86_64"}
	if err := validateReleaseForNode(amd64Rel, amd64Node); err != nil {
		t.Fatalf("expected amd64 release on X86_64 node to succeed, got %v", err)
	}

	winRel := NodeReleaseDTO{OS: "windows", Arch: "amd64"}
	if err := validateReleaseForNode(winRel, amd64Node); err == nil {
		t.Fatal("expected non-linux release OS to be rejected")
	}
}

func TestApplyTaskUpdateClearFieldsAndDisabledCronValidation(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	existing := NodeTaskDTO{
		Name:        "backup",
		Command:     "echo hi",
		WorkingDir:  "/var/backups",
		TimeoutSec:  120,
		CronExpr:    "@every 5m",
		TargetGroup: "prod",
		Enabled:     true,
	}

	// Omitted (nil) pointer fields preserve existing values.
	keep, err := applyTaskUpdate(existing, taskUpdateRequest{}, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if keep.WorkingDir != "/var/backups" || keep.CronExpr != "@every 5m" || keep.TargetGroup != "prod" {
		t.Fatalf("nil fields must preserve existing values, got %+v", keep)
	}
	if keep.NextRunAt == nil {
		t.Fatal("expected NextRunAt populated when enabled and cron is set")
	}

	// Explicit empty strings clear optional fields and NextRunAt.
	empty := ""
	cleared, err := applyTaskUpdate(existing, taskUpdateRequest{
		WorkingDir:  &empty,
		CronExpr:    &empty,
		TargetGroup: &empty,
	}, now)
	if err != nil {
		t.Fatalf("unexpected error clearing fields: %v", err)
	}
	if cleared.WorkingDir != "" || cleared.CronExpr != "" || cleared.TargetGroup != "" || cleared.NextRunAt != nil {
		t.Fatalf("explicit empty strings must clear fields, got %+v", cleared)
	}

	// Invalid cron must be rejected even when enabled == false.
	badCron := "not a cron"
	disabled := false
	if _, err := applyTaskUpdate(existing, taskUpdateRequest{
		CronExpr: &badCron,
		Enabled:  &disabled,
	}, now); err == nil {
		t.Fatal("expected invalid cron to be rejected even when enabled is false")
	}

	// Valid cron with enabled == false succeeds and clears NextRunAt.
	goodCron := "0 * * * *"
	paused, err := applyTaskUpdate(existing, taskUpdateRequest{
		CronExpr: &goodCron,
		Enabled:  &disabled,
	}, now)
	if err != nil {
		t.Fatalf("unexpected error for disabled valid cron: %v", err)
	}
	if paused.NextRunAt != nil || paused.Enabled {
		t.Fatalf("expected disabled task to have nil NextRunAt, got %+v", paused)
	}
}

func TestEscapeILIKE(t *testing.T) {
	got := escapeILIKE(`node_1%test\foo`)
	want := `node\_1\%test\\foo`
	if got != want {
		t.Fatalf("escapeILIKE got %q, want %q", got, want)
	}
}

func TestHubUpdateStatusLifecycle(t *testing.T) {
	hub := NewHub()
	nodeID := uuid.New()

	if _, ok := hub.GetUpdateStatus(nodeID); ok {
		t.Fatal("expected empty update status initially")
	}

	hub.SetUpdateStatus(nodeID, NodeUpdateStatus{
		TargetVersion: "0.3.0",
		Stage:         "downloading",
		Message:       "downloading 0.3.0",
	})
	st, ok := hub.GetUpdateStatus(nodeID)
	if !ok || st.Stage != "downloading" || st.TargetVersion != "0.3.0" {
		t.Fatalf("unexpected status: %+v ok=%v", st, ok)
	}

	// Non-matching version does not mark succeeded.
	hub.MarkUpdateSucceededIfMatching(nodeID, "0.2.0")
	st, _ = hub.GetUpdateStatus(nodeID)
	if st.Stage != "downloading" {
		t.Fatalf("expected stage downloading after non-matching hello, got %q", st.Stage)
	}

	// Matching version transitions to succeeded.
	hub.MarkUpdateSucceededIfMatching(nodeID, "v0.3.0")
	st, ok = hub.GetUpdateStatus(nodeID)
	if !ok || st.Stage != "succeeded" {
		t.Fatalf("expected stage succeeded after matching hello, got %+v ok=%v", st, ok)
	}

	// Expired terminal state is pruned automatically.
	hub.SetUpdateStatus(nodeID, NodeUpdateStatus{
		TargetVersion: "0.3.0",
		Stage:         "succeeded",
		UpdatedAt:     time.Now().UTC().Add(-5 * time.Minute),
	})
	if _, ok := hub.GetUpdateStatus(nodeID); ok {
		t.Fatal("expected expired succeeded status to be pruned")
	}
}

func TestEnrichNodeAvailableVersion(t *testing.T) {
	latest := map[string]string{"amd64": "0.3.0", "arm64": "0.2.5"}

	outdated := NodeDTO{Status: StatusOnline, Arch: "x86_64", AgentVersion: "0.2.0"}
	enrichNodeAvailableVersion(&outdated, latest)
	if outdated.AvailableVersion != "0.3.0" {
		t.Fatalf("expected available_version=0.3.0, got %q", outdated.AvailableVersion)
	}

	upToDate := NodeDTO{Status: StatusOnline, Arch: "aarch64", AgentVersion: "0.2.5"}
	enrichNodeAvailableVersion(&upToDate, latest)
	if upToDate.AvailableVersion != "" {
		t.Fatalf("expected empty available_version for up-to-date node, got %q", upToDate.AvailableVersion)
	}

	revoked := NodeDTO{Status: StatusRevoked, Arch: "amd64", AgentVersion: "0.1.0"}
	enrichNodeAvailableVersion(&revoked, latest)
	if revoked.AvailableVersion != "" {
		t.Fatalf("expected empty available_version for revoked node, got %q", revoked.AvailableVersion)
	}

	if got := newestVersionFromMap(latest); got != "0.3.0" {
		t.Fatalf("expected newestVersionFromMap=0.3.0, got %q", got)
	}
}

func TestComputeNodeGlobalLifecycleRequiresSystemAdmin(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origGetNode := getNodeDTOFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		getNodeDTOFn = origGetNode
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	computeNode := NodeDTO{
		ID:              nodeID,
		WorkspaceID:     wsID,
		NodeKind:        NodeKindCompute,
		Name:            "gpu-node-1",
		Status:          StatusOnline,
		AllowRemoteExec: true,
		AllowTerminal:   true,
		AllowFileManage: true,
	}

	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	getNodeDTOFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (NodeDTO, error) {
		return computeNode, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}

	r := chi.NewRouter()
	r.Patch("/workspaces/{wsId}/nodes/{nodeId}", h.UpdateNode)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/revoke", h.RevokeNode)
	r.Delete("/workspaces/{wsId}/nodes/{nodeId}", h.DeleteNode)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/update", h.TriggerNodeUpdate)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/terminal/ticket", h.CreateTerminalTicket)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/exec", h.ExecCommand)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/power", h.PowerAction)
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/files/list", h.ListFiles)
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/files/read", h.ReadFile)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/files/write", h.WriteFile)

	base := "/workspaces/" + wsID.String() + "/nodes/" + nodeID.String()
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"UpdateNode", http.MethodPatch, base, `{"name":"renamed"}`},
		{"RevokeNode", http.MethodPost, base + "/revoke", ""},
		{"DeleteNode", http.MethodDelete, base, ""},
		{"TriggerNodeUpdate", http.MethodPost, base + "/update", ""},
		{"CreateTerminalTicket", http.MethodPost, base + "/terminal/ticket", ""},
		{"ExecCommand", http.MethodPost, base + "/exec", `{"command":"echo hi"}`},
		{"PowerAction", http.MethodPost, base + "/power", `{"action":"reboot"}`},
		{"ListFiles", http.MethodGet, base + "/files/list?path=/", ""},
		{"ReadFile", http.MethodGet, base + "/files/read?path=/etc/hostname", ""},
		{"WriteFile", http.MethodPost, base + "/files/write", `{"path":"/tmp/x","content":"y"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 Forbidden for non-system-admin workspace owner on compute %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("failed to decode error JSON: %v", err)
			}
			if body.Error.Code != "ADMIN_REQUIRED" {
				t.Fatalf("expected error code ADMIN_REQUIRED, got %q", body.Error.Code)
			}
		})
	}
}

func TestAuditLogsHideComputeDetailsFromOtherMembers(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origList := listAuditLogsFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		listAuditLogsFn = origList
	})

	wsID := uuid.New()
	userA := uuid.New()
	userB := uuid.New()
	seeded := []NodeAuditLogDTO{
		{ID: uuid.New(), WorkspaceID: wsID, ActorUserID: &userA, Action: "compute.job.submit", Target: "train-a"},
		{ID: uuid.New(), WorkspaceID: wsID, ActorUserID: &userB, Action: "compute.job.submit", Target: "train-b"},
		{ID: uuid.New(), WorkspaceID: wsID, ActorUserID: &userA, Action: "mcp.tool_call", Target: "list_compute_nodes"},
		{ID: uuid.New(), WorkspaceID: wsID, ActorUserID: &userB, Action: "mcp.tool_call", Target: "submit_compute_job"},
	}

	var gotIncludeAll bool
	listAuditLogsFn = func(_ *Handler, _ context.Context, _ uuid.UUID, _ *uuid.UUID, _ string, includeAllCompute bool, viewerID uuid.UUID, _, _ int) ([]NodeAuditLogDTO, int64, error) {
		gotIncludeAll = includeAllCompute
		out := make([]NodeAuditLogDTO, 0, len(seeded))
		for _, it := range seeded {
			if isAuditLogVisibleTo(it, includeAllCompute, viewerID) {
				out = append(out, it)
			}
		}
		return out, int64(len(out)), nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/audit-logs", h.ListAuditLogs)

	// Member (userA) and Guest are rejected with 403; only owner/admin roles are allowed.
	var allowedRoles []string
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, allowed ...string) (string, error) {
		allowedRoles = append([]string(nil), allowed...)
		return "", httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions")
	}
	reqMember := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/audit-logs", nil)
	reqMember = reqMember.WithContext(auth.ContextWithPrincipal(reqMember.Context(), auth.Principal{UserID: userA, AuthKind: auth.AuthCookie}))
	recMember := httptest.NewRecorder()
	r.ServeHTTP(recMember, reqMember)
	if recMember.Code != http.StatusForbidden {
		t.Fatalf("member audit list expected 403, got %d: %s", recMember.Code, recMember.Body.String())
	}
	if len(allowedRoles) != 2 || allowedRoles[0] != auth.RoleOwner || allowedRoles[1] != auth.RoleAdmin {
		t.Fatalf("expected ListAuditLogs to require [owner admin], got %v", allowedRoles)
	}

	// Owner sees all rows.
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	reqOwner := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/audit-logs", nil)
	reqOwner = reqOwner.WithContext(auth.ContextWithPrincipal(reqOwner.Context(), auth.Principal{UserID: userA, AuthKind: auth.AuthCookie}))
	recOwner := httptest.NewRecorder()
	r.ServeHTTP(recOwner, reqOwner)
	if recOwner.Code != http.StatusOK {
		t.Fatalf("owner audit list expected 200, got %d: %s", recOwner.Code, recOwner.Body.String())
	}
	if !gotIncludeAll {
		t.Fatal("expected includeAllCompute=true for RoleOwner")
	}

	// Admin sees both userA's and userB's rows.
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleAdmin, nil
	}
	reqAdmin := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/audit-logs", nil)
	reqAdmin = reqAdmin.WithContext(auth.ContextWithPrincipal(reqAdmin.Context(), auth.Principal{UserID: userA, AuthKind: auth.AuthCookie}))
	recAdmin := httptest.NewRecorder()
	r.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin audit list expected 200, got %d: %s", recAdmin.Code, recAdmin.Body.String())
	}
	if !gotIncludeAll {
		t.Fatal("expected includeAllCompute=true for RoleAdmin")
	}
	var adminResp struct {
		Data []NodeAuditLogDTO `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &adminResp); err != nil {
		t.Fatalf("decode admin response failed: %v", err)
	}
	if len(adminResp.Data) != 4 || adminResp.Meta.Total != 4 {
		t.Fatalf("expected RoleAdmin to see all 4 rows, got len=%d total=%d", len(adminResp.Data), adminResp.Meta.Total)
	}

	// Verify SQL privacy predicate explicitly filters compute.% and mcp.% by actor_user_id.
	if !strings.Contains(auditLogsPrivacyPredicate, "compute.%") ||
		!strings.Contains(auditLogsPrivacyPredicate, "mcp.%") ||
		!strings.Contains(auditLogsPrivacyPredicate, "actor_user_id") {
		t.Fatalf("auditLogsPrivacyPredicate missing required filters: %s", auditLogsPrivacyPredicate)
	}
}

func TestComputeNodeHostOpsDisabledForSystemAdminWhenFlagsOff(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origGetNode := getNodeDTOFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		getNodeDTOFn = origGetNode
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	getNodeDTOFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (NodeDTO, error) {
		return NodeDTO{
			ID:              nodeID,
			WorkspaceID:     wsID,
			NodeKind:        NodeKindCompute,
			Name:            "gpu-node-locked",
			Status:          StatusOnline,
			AllowRemoteExec: false,
			AllowTerminal:   false,
			AllowFileManage: false,
		}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}

	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/processes", h.ListProcesses)
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/services", h.ListServices)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/exec", h.ExecCommand)
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/files/list", h.ListFiles)
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/terminal/ticket", h.CreateTerminalTicket)

	base := "/workspaces/" + wsID.String() + "/nodes/" + nodeID.String()
	cases := []struct {
		name     string
		method   string
		path     string
		wantCode string
	}{
		{"ListProcesses", http.MethodGet, base + "/processes", "HOST_OPS_DISABLED"},
		{"ListServices", http.MethodGet, base + "/services", "HOST_OPS_DISABLED"},
		{"ExecCommand", http.MethodPost, base + "/exec", "EXEC_DISABLED"},
		{"ListFiles", http.MethodGet, base + "/files/list?path=/", "FILES_DISABLED"},
		{"CreateTerminalTicket", http.MethodPost, base + "/terminal/ticket", "TERMINAL_DISABLED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantCode) {
				t.Fatalf("expected error code %s for %s, got %s", tc.wantCode, tc.name, rec.Body.String())
			}
		})
	}
}

func TestComputeNodeTriggerUpdateRejectsPATWhenOffline(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origGetNode := getNodeDTOFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		getNodeDTOFn = origGetNode
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
		return auth.RoleOwner, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	getNodeDTOFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (NodeDTO, error) {
		return NodeDTO{
			ID:          nodeID,
			WorkspaceID: wsID,
			NodeKind:    NodeKindCompute,
			Name:        "gpu-offline",
			Status:      StatusOffline,
		}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/update", h.TriggerNodeUpdate)

	req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/"+nodeID.String()+"/update", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthPAT,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SESSION_REQUIRED for PAT on offline compute node, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
		t.Fatalf("expected error code SESSION_REQUIRED, got %s", rec.Body.String())
	}
}

func TestListNodesAndGetNodeFilterDisabledComputeBindingsForMembers(t *testing.T) {
	if !strings.Contains(listNodesSQL, "($6 OR b.enabled = TRUE)") {
		t.Fatalf("listNodesSQL missing non-admin enabled binding filter: %s", listNodesSQL)
	}
	if !strings.Contains(getNodeDTOSQL, "($3 OR b.enabled = TRUE)") {
		t.Fatalf("getNodeDTOSQL missing non-admin enabled binding filter: %s", getNodeDTOSQL)
	}

	origRole := requireWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origViewer := getNodeDTOForViewerFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		getNodeDTOForViewerFn = origViewer
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	var gotIncludeDisabled bool
	getNodeDTOForViewerFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID, includeDisabled bool) (NodeDTO, error) {
		gotIncludeDisabled = includeDisabled
		return NodeDTO{ID: nodeID, WorkspaceID: wsID, NodeKind: NodeKindCompute}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/{nodeId}", h.GetNode)

	cases := []struct {
		name     string
		wsRole   string
		sysAdmin bool
		want     bool
	}{
		{"regular_member_hides_disabled", auth.RoleMember, false, false},
		{"sys_admin_member_sees_disabled", auth.RoleMember, true, true},
		{"workspace_admin_sees_disabled", auth.RoleAdmin, false, true},
		{"workspace_owner_sees_disabled", auth.RoleOwner, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
				return tc.wsRole, nil
			}
			isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
				return tc.sysAdmin, nil
			}
			req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/"+nodeID.String(), nil)
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
			}
			if gotIncludeDisabled != tc.want {
				t.Fatalf("includeDisabled = %v, want %v", gotIncludeDisabled, tc.want)
			}
		})
	}
}

func TestScheduleTelemetryAlertEvalTrailingEdge(t *testing.T) {
	var mu sync.Mutex
	var seen []float64
	gotCh := make(chan float64, 4)

	h := NewHandler(nil, nil, nil, Options{})
	h.onTelemetry = func(_ context.Context, _, _ uuid.UUID, _ string, snap TelemetrySnapshot) {
		mu.Lock()
		seen = append(seen, snap.CPUPercent)
		mu.Unlock()
		gotCh <- snap.CPUPercent
	}

	ac := newAgentConn(uuid.New(), uuid.New(), nil)
	defer ac.stopPendingAlertEval()
	a := nodeRowAuth{ID: ac.NodeID, WorkspaceID: ac.WorkspaceID, Name: "web-01", NodeKind: NodeKindGateway}
	base := time.Now().UTC()

	// 1. Leading edge evaluates immediately.
	h.scheduleTelemetryAlertEval(context.Background(), ac, a, TelemetrySnapshot{CPUPercent: 42.5}, base)
	select {
	case v := <-gotCh:
		if v != 42.5 {
			t.Fatalf("leading edge cpu = %v, want 42.5", v)
		}
	default:
		t.Fatal("expected immediate leading-edge alert evaluation")
	}

	// 2. Rapid samples inside AlertEvalMinInterval coalesce to the latest snapshot (96.4).
	h.scheduleTelemetryAlertEval(context.Background(), ac, a, TelemetrySnapshot{CPUPercent: 70.0}, base.Add(100*time.Millisecond))
	h.scheduleTelemetryAlertEval(context.Background(), ac, a, TelemetrySnapshot{CPUPercent: 96.4}, base.Add(200*time.Millisecond))

	select {
	case v := <-gotCh:
		t.Fatalf("unexpected immediate evaluation inside throttle window: %v", v)
	case <-time.After(150 * time.Millisecond):
	}

	select {
	case v := <-gotCh:
		if v != 96.4 {
			t.Fatalf("trailing edge cpu = %v, want 96.4", v)
		}
	case <-time.After(AlertEvalMinInterval + time.Second):
		t.Fatal("expected trailing-edge alert evaluation for latest coalesced snapshot")
	}

	mu.Lock()
	if len(seen) != 2 || seen[0] != 42.5 || seen[1] != 96.4 {
		t.Fatalf("unexpected evaluated sequence: %v", seen)
	}
	mu.Unlock()

	// 3. Compute nodes never evaluate alerts.
	compute := a
	compute.NodeKind = NodeKindCompute
	h.scheduleTelemetryAlertEval(context.Background(), ac, compute, TelemetrySnapshot{CPUPercent: 99.9}, base.Add(2*AlertEvalMinInterval))
	select {
	case v := <-gotCh:
		t.Fatalf("expected compute node to skip alert evaluation, got %v", v)
	case <-time.After(50 * time.Millisecond):
	}

	// 4. Stopping a pending timer on disconnect cancels it cleanly without invoking onTelemetry.
	ac2 := newAgentConn(uuid.New(), uuid.New(), nil)
	a2 := nodeRowAuth{ID: ac2.NodeID, WorkspaceID: ac2.WorkspaceID, Name: "web-02", NodeKind: NodeKindGateway}
	h.scheduleTelemetryAlertEval(context.Background(), ac2, a2, TelemetrySnapshot{CPUPercent: 10.0}, base)
	<-gotCh
	h.scheduleTelemetryAlertEval(context.Background(), ac2, a2, TelemetrySnapshot{CPUPercent: 95.0}, base.Add(100*time.Millisecond))
	close(ac2.done)
	ac2.stopPendingAlertEval()
	select {
	case v := <-gotCh:
		t.Fatalf("unexpected trailing evaluation after disconnect: %v", v)
	case <-time.After(100 * time.Millisecond):
	}
}
