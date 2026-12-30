package aiassist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

func TestIsBlockedAddrAndValidateBaseURL(t *testing.T) {
	if !isBlockedAddr(netip.MustParseAddr("127.0.0.1"), false) {
		t.Fatal("loopback must be blocked when allowLoopback=false")
	}
	if isBlockedAddr(netip.MustParseAddr("127.0.0.1"), true) {
		t.Fatal("loopback must be allowed when allowLoopback=true")
	}
	if !isBlockedAddr(netip.MustParseAddr("169.254.169.254"), true) {
		t.Fatal("link-local metadata IP must stay blocked even when allowLoopback=true")
	}
	if !isBlockedAddr(netip.MustParseAddr("10.0.0.1"), true) {
		t.Fatal("RFC1918 private IP must stay blocked even when allowLoopback=true")
	}
	if isBlockedAddr(netip.MustParseAddr("8.8.8.8"), false) {
		t.Fatal("public IP must be allowed")
	}

	if _, err := validateBaseURL("http://user:pass@8.8.8.8/v1", false); err == nil {
		t.Fatal("expected credentials in base_url to be rejected")
	}
	if _, err := validateBaseURL("https://8.8.8.8/v1?key=123", false); err == nil {
		t.Fatal("expected query params in base_url to be rejected")
	}
	if _, err := validateBaseURL("https://8.8.8.8/v1#frag", false); err == nil {
		t.Fatal("expected fragment in base_url to be rejected")
	}
	if _, err := validateBaseURL("ftp://8.8.8.8/v1", false); err == nil {
		t.Fatal("expected non-http scheme to be rejected")
	}
	if _, err := validateBaseURL("http://127.0.0.1:11434/v1", false); err == nil {
		t.Fatal("expected loopback to be rejected when allowLoopback=false")
	}
	norm, err := validateBaseURL("http://127.0.0.1:11434/v1/", true)
	if err != nil || norm != "http://127.0.0.1:11434/v1" {
		t.Fatalf("expected normalized loopback url for ollama, got %q err=%v", norm, err)
	}
}

func TestAPIKeyCryptoAndMask(t *testing.T) {
	secret := "test-signing-secret-xyz"
	plain := "sk-1234567890abcdef"
	enc, err := encryptAPIKey(secret, plain)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	if !strings.HasPrefix(enc, encPrefixV1) {
		t.Fatalf("expected v1 prefix, got %q", enc)
	}
	dec, err := decryptAPIKey(secret, enc)
	if err != nil || dec != plain {
		t.Fatalf("decrypt mismatch: got %q err=%v", dec, err)
	}
	if _, err := decryptAPIKey("wrong-secret", enc); err == nil {
		t.Fatal("expected wrong secret decryption to fail")
	}
	if maskAPIKey(plain) != "****cdef" {
		t.Fatalf("unexpected mask: %q", maskAPIKey(plain))
	}
	if maskAPIKey("ab") != "****" {
		t.Fatalf("unexpected short mask: %q", maskAPIKey("ab"))
	}
}

func TestTruncateUpstreamErrorAndPublicMessage(t *testing.T) {
	huge := "bad\r\n" + strings.Repeat("你", 600)
	got := truncateUpstreamError(huge)
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("expected newlines stripped, got %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("expected ellipsis suffix, got len=%d", utf8.RuneCountInString(got))
	}
	if utf8.RuneCountInString(got) != maxUpstreamErrorLen+3 {
		t.Fatalf("expected %d runes, got %d", maxUpstreamErrorLen+3, utf8.RuneCountInString(got))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"message": "SECRET_TOKEN_LEAK " + strings.Repeat("x", 2048),
			},
		})
	}))
	defer srv.Close()

	cfg := resolvedConfig{
		Provider:    "ollama",
		BaseURL:     srv.URL,
		Model:       "llama3",
		Temperature: 0,
		MaxTokens:   64,
		TimeoutSec:  5,
	}
	_, err := callChatCompletion(context.Background(), cfg, "sys", "user", true)
	if err == nil {
		t.Fatal("expected upstream error")
	}
	if len(err.Error()) > maxUpstreamErrorLen+64 {
		t.Fatalf("expected truncated error string, got length %d", len(err.Error()))
	}
	pub := publicProviderErrorMessage(err)
	if pub != "ai provider request failed (HTTP 500)" {
		t.Fatalf("unexpected public error message: %q", pub)
	}
	if strings.Contains(pub, "SECRET_TOKEN_LEAK") {
		t.Fatal("public error message must not leak upstream error detail")
	}
}

func TestCallChatCompletionRejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("a", maxLLMResponseBytes+10)))
	}))
	defer srv.Close()

	cfg := resolvedConfig{
		Provider:   "ollama",
		BaseURL:    srv.URL,
		Model:      "llama3",
		TimeoutSec: 5,
	}
	if _, err := callChatCompletion(context.Background(), cfg, "sys", "user", true); err == nil {
		t.Fatal("expected oversized response error")
	}
}

func TestFixedWindowLimiterAndHandlerGuard(t *testing.T) {
	lim := newFixedWindowLimiter(5)
	now := time.Now().UTC()

	for i := 0; i < 3; i++ {
		if !lim.allow("k", 3, time.Minute, now) {
			t.Fatalf("expected request %d allowed", i+1)
		}
	}
	if lim.allow("k", 3, time.Minute, now) {
		t.Fatal("expected 4th request to be rate limited")
	}
	if !lim.allow("k", 3, time.Minute, now.Add(61*time.Second)) {
		t.Fatal("expected request allowed after window reset")
	}

	for i := 0; i < 50; i++ {
		lim.allow(fmt.Sprintf("key-%d", i), 1, time.Hour, now)
	}
	if len(lim.entries) > 5 {
		t.Fatalf("limiter exceeded maxKeys=5: got %d", len(lim.entries))
	}

	h := NewHandler(nil, nil, Options{})
	wsID := uuid.New()
	u1 := uuid.New()
	for i := 0; i < assistUserLimitPerMin; i++ {
		rec := httptest.NewRecorder()
		if !h.checkAssistRateLimit(rec, wsID, u1) {
			t.Fatalf("expected request %d for u1 to pass", i+1)
		}
	}
	rec := httptest.NewRecorder()
	if h.checkAssistRateLimit(rec, wsID, u1) {
		t.Fatal("expected u1 to be rate limited after exceeding per-user limit")
	}
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected 429 with Retry-After=60, got code=%d header=%q", rec.Code, rec.Header().Get("Retry-After"))
	}

	// Exhaust remaining workspace quota across other users.
	rem := assistWorkspaceLimitMin - assistUserLimitPerMin
	for i := 0; i < rem; i++ {
		w := httptest.NewRecorder()
		if !h.checkAssistRateLimit(w, wsID, uuid.New()) {
			t.Fatalf("expected workspace request %d to pass", i+1)
		}
	}
	wWS := httptest.NewRecorder()
	if h.checkAssistRateLimit(wWS, wsID, uuid.New()) {
		t.Fatal("expected workspace limit to reject request")
	}
	if wWS.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for workspace limit, got %d", wWS.Code)
	}
}

func TestStripJSONFence(t *testing.T) {
	in := "```json\n{\"summary\":\"ok\"}\n```"
	if got := stripJSONFence(in); got != `{"summary":"ok"}` {
		t.Fatalf("unexpected stripped json: %q", got)
	}
}
