package node

import (
	"errors"
	"net/http"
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
		{"tcp", "169.254.169.254:80"},
		{"tcp", "[fd00:ec2::254]:80"},
		{"tcp", "[fe80::1%eth0]:80"},
	}
	for _, tc := range blocked {
		err := validateMonitorTarget(tc.mtype, tc.target)
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_TARGET" {
			t.Fatalf("expected 400 INVALID_TARGET for (%s, %q), got %v", tc.mtype, tc.target, err)
		}
	}

	allowed := []struct {
		mtype  string
		target string
	}{
		{"http", "https://example.com/healthz"},
		{"http", "http://10.0.0.10:8080/health"},
		{"http", "http://192.168.1.20:9090/metrics"},
		{"http", "http://127.0.0.1:8080/readyz"},
		{"tcp", "10.0.0.10:5432"},
		{"tcp", "example.com:443"},
	}
	for _, tc := range allowed {
		if err := validateMonitorTarget(tc.mtype, tc.target); err != nil {
			t.Fatalf("expected (%s, %q) to be allowed, got %v", tc.mtype, tc.target, err)
		}
	}
}
