package node

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestValidateMonitorTarget_BlocksIMDSAndAllowsNormal(t *testing.T) {
	blocked := []struct {
		mtype  string
		target string
	}{
		{"http", "http://169.254.169.254/latest/meta-data/"},
		{"http", "http://169.254.170.2/v2/credentials"},
		{"http", "http://[::ffff:169.254.169.254]/latest/meta-data/"},
		{"http", "http://[fd00:ec2::254]/latest/meta-data/"},
		{"http", "http://[fe80::1]/"},
		{"http", "http://metadata.google.internal/computeMetadata/v1/"},
		{"http", "http://10.0.0.10:8080/health"},
		{"http", "http://192.168.1.20:9090/metrics"},
		{"http", "http://127.0.0.1:8080/readyz"},
		{"http", "http://localhost:8080/readyz"},
		{"http", "http://100.100.100.200/latest/meta-data/"},
		{"http", "http://[64:ff9b::a9fe:a9fe]/"},
		{"tcp", "169.254.169.254:80"},
		{"tcp", "[fd00:ec2::254]:80"},
		{"tcp", "[fe80::1%eth0]:80"},
		{"tcp", "10.0.0.10:5432"},
		{"tcp", "93.184.216.34"},
		{"tcp", "93.184.216.34:99999"},
	}
	for _, tc := range blocked {
		err := validateMonitorTarget(tc.mtype, tc.target)
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_TARGET" {
			t.Fatalf("expected 400 INVALID_TARGET for (%s, %q), got %v", tc.mtype, tc.target, err)
		}
	}

	origResolve := resolveMonitorHostFn
	t.Cleanup(func() { resolveMonitorHostFn = origResolve })
	resolveMonitorHostFn = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "rebind.example.com" {
			return nil, errors.New("resolved to blocked IP 169.254.169.254")
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	if err := validateMonitorTarget("http", "https://rebind.example.com/healthz"); err == nil {
		t.Fatal("expected domain resolving to blocked IP to be rejected")
	}

	allowed := []struct {
		mtype  string
		target string
	}{
		{"http", "https://93.184.216.34/healthz"},
		{"http", "https://example.com/healthz"},
		{"tcp", "93.184.216.34:443"},
		{"tcp", "example.com:443"},
	}
	for _, tc := range allowed {
		if err := validateMonitorTarget(tc.mtype, tc.target); err != nil {
			t.Fatalf("expected (%s, %q) to be allowed, got %v", tc.mtype, tc.target, err)
		}
	}
}
