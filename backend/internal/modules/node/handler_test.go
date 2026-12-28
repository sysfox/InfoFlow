package node

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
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
		{"file:///etc/passwd", true},
		{"ftp://example.com/hook", true},
	}
	for _, tc := range cases {
		if got := isBlockedWebhookURL(tc.url); got != tc.blocked {
			t.Errorf("isBlockedWebhookURL(%q) = %v, want %v", tc.url, got, tc.blocked)
		}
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
