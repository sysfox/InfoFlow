package slicer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWorkerTokenCryptoRoundTrip(t *testing.T) {
	secret := "test-signing-secret-123456"
	token := "orca_tok_abcdefgh1234"
	enc, err := encryptWorkerToken(secret, token)
	if err != nil {
		t.Fatalf("encryptWorkerToken failed: %v", err)
	}
	if !strings.HasPrefix(enc, "v1:") || enc == token {
		t.Fatalf("unexpected ciphertext: %q", enc)
	}
	dec, err := decryptWorkerToken(secret, enc)
	if err != nil {
		t.Fatalf("decryptWorkerToken failed: %v", err)
	}
	if dec != token {
		t.Fatalf("round-trip mismatch: got %q want %q", dec, token)
	}
	if _, err := decryptWorkerToken("wrong-secret", enc); err == nil {
		t.Fatal("expected decryption failure with wrong secret")
	}
	if mask := maskWorkerToken(token); mask != "****1234" {
		t.Fatalf("unexpected mask: %q", mask)
	}
	if mask := maskWorkerToken("ab"); mask != "****" {
		t.Fatalf("unexpected short mask: %q", mask)
	}
	if mask := maskWorkerToken(""); mask != "" {
		t.Fatalf("unexpected empty mask: %q", mask)
	}
}

func TestValidateWorkerEndpointSSRF(t *testing.T) {
	blockedRemote := []string{
		"http://127.0.0.1:7123",
		"http://10.0.0.1:7123",
		"http://172.16.0.5:7123",
		"http://192.168.1.20:7123",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]:7123",
		"file:///etc/passwd",
		"https://user:pass@1.1.1.1:7123",
		"https://1.1.1.1:7123?foo=bar",
	}
	for _, raw := range blockedRemote {
		if _, err := validateWorkerEndpoint(WorkerModeRemoteProxy, raw); err == nil {
			t.Errorf("expected remote_proxy to block %q", raw)
		}
	}

	if got, err := validateWorkerEndpoint(WorkerModeRemoteProxy, "https://93.184.216.34:7123/"); err != nil {
		t.Errorf("expected public IP allowed for remote_proxy, got err: %v", err)
	} else if got != "https://93.184.216.34:7123" {
		t.Errorf("expected normalized URL without trailing slash, got %q", got)
	}

	allowedDirect := []string{
		"http://127.0.0.1:7123/",
		"http://localhost:7123",
	}
	for _, raw := range allowedDirect {
		if _, err := validateWorkerEndpoint(WorkerModeBrowserDirect, raw); err != nil {
			t.Errorf("expected browser_direct to allow %q, got err: %v", raw, err)
		}
	}

	blockedDirect := []string{
		"http://93.184.216.34:7123",
		"https://slicer.example.com",
		"https://127.0.0.1:7123",
		"http://[::1]:7123",
		"http://127.0.0.1",
		"http://localhost",
		"http://127.0.0.1:7123/proxy",
		"http://localhost:7123/%2e%2e/x",
		"http://127.0.0.2:7123",
	}
	for _, raw := range blockedDirect {
		if _, err := validateWorkerEndpoint(WorkerModeBrowserDirect, raw); err == nil {
			t.Errorf("expected browser_direct to reject %q", raw)
		}
	}
}

func TestPresetValidation(t *testing.T) {
	if _, err := normalizePresetKind("process"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := normalizePresetKind("invalid"); err == nil {
		t.Fatal("expected error for invalid kind")
	}
	if _, err := validatePresetName("   "); err == nil {
		t.Fatal("expected error for empty name")
	}
	if _, err := validatePresetName(strings.Repeat("a", maxPresetNameLen+1)); err == nil {
		t.Fatal("expected error for overlong name")
	}
	if _, err := validatePresetSettings(json.RawMessage(`[1,2,3]`)); err == nil {
		t.Fatal("expected error for array settings")
	}
	oversized := `{"x":"` + strings.Repeat("a", maxPresetSettingsBytes) + `"}`
	if _, err := validatePresetSettings(json.RawMessage(oversized)); err == nil {
		t.Fatal("expected error for oversized settings")
	}
}

func TestProbeWorkerHealthAndRelaySlice(t *testing.T) {
	var seenHealthAuth, seenSliceAuth, seenContentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			seenHealthAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"engine":"orcaslicer","version":"2.3.0"}`))
		case "/slice":
			seenSliceAuth = r.Header.Get("Authorization")
			seenContentType = r.Header.Get("Content-Type")
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/vnd.ms-package.3dmanufacturing-3dmodel+xml")
			w.Header().Set("Content-Disposition", `attachment; filename="plate_1.gcode.3mf"`)
			w.Header().Set("X-Slice-Stats", `{"layerCount":10}`)
			_, _ = w.Write([]byte("PK\x03\x04fake3mf"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	secret := "secret-key"
	enc, err := encryptWorkerToken(secret, "my-worker-token")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	var seenSliceTimeout time.Duration
	h := NewHandler(nil, secret)
	h.httpClientFactory = func(timeout time.Duration) *http.Client {
		if timeout > seenSliceTimeout {
			seenSliceTimeout = timeout
		}
		return &http.Client{Timeout: timeout}
	}

	rec := workerRecord{authTokenEnc: enc}
	rec.dto.Mode = WorkerModeRemoteProxy
	rec.dto.EndpointURL = srv.URL
	rec.dto.Enabled = true

	health, err := h.probeWorkerHealth(context.Background(), rec)
	if err != nil {
		t.Fatalf("probeWorkerHealth error: %v", err)
	}
	if !health.OK || health.Status != "online" || health.Engine != "orcaslicer" || health.Version != "2.3.0" {
		t.Fatalf("unexpected health response: %+v", health)
	}
	if seenHealthAuth != "Bearer my-worker-token" {
		t.Fatalf("expected bearer header on /health, got %q", seenHealthAuth)
	}

	req := httptest.NewRequest(http.MethodPost, "/slice", bytes.NewBufferString("multipart-body"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	rr := httptest.NewRecorder()
	if err := h.relaySliceRequest(rr, req, rec); err != nil {
		t.Fatalf("relaySliceRequest error: %v", err)
	}
	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rr.Code)
	}
	if seenSliceAuth != "Bearer my-worker-token" {
		t.Fatalf("expected bearer header on /slice, got %q", seenSliceAuth)
	}
	if seenContentType != "multipart/form-data; boundary=abc" {
		t.Fatalf("expected content-type preserved, got %q", seenContentType)
	}
	if rr.Header().Get("X-Slice-Stats") != `{"layerCount":10}` {
		t.Fatalf("expected X-Slice-Stats preserved, got %q", rr.Header().Get("X-Slice-Stats"))
	}
	if seenSliceTimeout < 210*time.Second {
		t.Fatalf("expected relay upstream timeout >= 210s, got %s", seenSliceTimeout)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/vnd.ms-package.3dmanufacturing-3dmodel+xml" {
		t.Fatalf("expected upstream Content-Type preserved, got %q", got)
	}
	if rr.Body.String() != "PK\x03\x04fake3mf" {
		t.Fatalf("unexpected relayed body: %q", rr.Body.String())
	}

	// browser_direct must be rejected by server relay
	directRec := rec
	directRec.dto.Mode = WorkerModeBrowserDirect
	if _, err := h.probeWorkerHealth(context.Background(), directRec); err == nil {
		t.Fatal("expected probeWorkerHealth to reject browser_direct")
	}
	if err := h.relaySliceRequest(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/slice", nil), directRec); err == nil {
		t.Fatal("expected relaySliceRequest to reject browser_direct")
	}
}
