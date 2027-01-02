package httpx

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type stubErrorProvider struct{}

func (stubErrorProvider) Error() string { return "read only" }
func (stubErrorProvider) HTTPStatusError() (int, string, string) {
	return http.StatusServiceUnavailable, "DB_READ_ONLY", "database is in read-only failover mode"
}

func TestWriteErrorHandlesHTTPErrorProvider(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, stubErrorProvider{})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}
	var body struct {
		Error APIError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "DB_READ_ONLY" {
		t.Fatalf("expected DB_READ_ONLY, got %q", body.Error.Code)
	}
}

func TestRecovererMiddlewareCatchesPanic(t *testing.T) {
	h := RequestIDMiddleware(RecovererMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom test")
	})))

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("expected X-Request-ID header")
	}
}

type fakeLimiter struct {
	remaining int64
}

func (f *fakeLimiter) AllowFixedWindow(_ context.Context, _ string, _ int64, _ time.Duration) (bool, error) {
	if f.remaining <= 0 {
		return false, nil
	}
	f.remaining--
	return true, nil
}

func TestRateLimitMiddleware(t *testing.T) {
	lim := &fakeLimiter{remaining: 1}
	h := RateLimitMiddleware(lim, 1)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Health & ready endpoints and exact SSE/WS routes are exempt.
	for _, p := range []string{
		"/healthz",
		"/readyz",
		"/api/v1/workspaces/123/events",
		"/api/v1/workspaces/123/nodes/456/terminal/ws",
		"/api/v1/agent/ws",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected %s to bypass rate limit, got %d", p, rec.Code)
		}
	}

	// First normal API request passes, second gets 429.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first request, got %d", rec1.Code)
	}
	if rec1.Header().Get("X-RateLimit-Limit") != "1" {
		t.Fatalf("expected X-RateLimit-Limit=1, got %q", rec1.Header().Get("X-RateLimit-Limit"))
	}

	// Nested alerts/events and arbitrary /events or /terminal/ws paths MUST be rate-limited (now exhausted -> 429).
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/workspaces"},
		{http.MethodGet, "/api/v1/workspaces/123/nodes/alerts/events"},
		{http.MethodGet, "/api/v1/arbitrary/events"},
		{http.MethodGet, "/api/v1/arbitrary/terminal/ws"},
		{http.MethodPost, "/api/v1/workspaces/123/events"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on %s %s, got %d", tc.method, tc.path, rec.Code)
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatalf("expected Retry-After header on 429 for %s %s", tc.method, tc.path)
		}
	}
}

func TestClientIPTrustedProxies(t *testing.T) {
	t.Cleanup(func() { _ = ConfigureTrustedProxies(nil) })

	// 1. Default (no trusted proxies): ignore X-Forwarded-For completely.
	if err := ConfigureTrustedProxies(nil); err != nil {
		t.Fatalf("ConfigureTrustedProxies(nil): %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.10:54321"
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 5.6.7.8")
	if got := ClientIP(req); got != "198.51.100.10" {
		t.Fatalf("expected direct RemoteAddr 198.51.100.10 when no proxies trusted, got %q", got)
	}

	// 2. Configure trusted proxies: pick rightmost untrusted valid IP.
	if err := ConfigureTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8"}); err != nil {
		t.Fatalf("ConfigureTrustedProxies: %v", err)
	}

	cases := []struct {
		name       string
		remoteAddr string
		xff        []string
		want       string
	}{
		{
			name:       "untrusted remote ignores spoofed XFF",
			remoteAddr: "198.51.100.10:1234",
			xff:        []string{"203.0.113.99"},
			want:       "198.51.100.10",
		},
		{
			name:       "trusted proxy picks rightmost untrusted IP over spoofed leftmost",
			remoteAddr: "10.0.0.5:4321",
			xff:        []string{"1.1.1.1, 203.0.113.5"},
			want:       "203.0.113.5",
		},
		{
			name:       "multi-hop trusted proxies skip trusted hops right-to-left",
			remoteAddr: "10.0.0.5:4321",
			xff:        []string{"9.9.9.9, 203.0.113.5", "10.0.0.2, 127.0.0.1"},
			want:       "203.0.113.5",
		},
		{
			name:       "malformed XFF falls back to remote addr",
			remoteAddr: "10.0.0.5:4321",
			xff:        []string{"not-an-ip"},
			want:       "10.0.0.5",
		},
		{
			name:       "malformed left hop does not override valid right hop",
			remoteAddr: "10.0.0.5:4321",
			xff:        []string{"garbage, 203.0.113.7"},
			want:       "203.0.113.7",
		},
		{
			name:       "ipv4-mapped ipv6 trusted proxy unmaps cleanly",
			remoteAddr: "[::ffff:127.0.0.1]:5555",
			xff:        []string{"::ffff:203.0.113.8"},
			want:       "203.0.113.8",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := ClientIP(r); got != tc.want {
				t.Fatalf("ClientIP() = %q, want %q", got, tc.want)
			}
		})
	}

	if err := ConfigureTrustedProxies([]string{"bad-cidr/999"}); err == nil {
		t.Fatal("expected error for invalid CIDR")
	}
}

func TestIsSameOriginOrAllowedRequestSchemeEnforcement(t *testing.T) {
	t.Cleanup(func() { _ = ConfigureTrustedProxies(nil) })

	// 1. HTTPS via r.TLS rejects http:// origin with matching host.
	tlsReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/v1/workspaces", nil)
	tlsReq.Host = "app.example.com"
	tlsReq.TLS = &tls.ConnectionState{}
	if IsSameOriginOrAllowedRequest(tlsReq, "http://app.example.com", nil, false) {
		t.Fatal("expected http:// origin to be rejected against TLS request")
	}
	if !IsSameOriginOrAllowedRequest(tlsReq, "https://app.example.com", nil, false) {
		t.Fatal("expected https:// origin to be accepted against TLS request")
	}

	// 2. HTTPS via requireHTTPS (CookieSecure) rejects http:// origin even when backend TLS is terminated by proxy.
	plainReq := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/v1/workspaces", nil)
	plainReq.Host = "app.example.com"
	if IsSameOriginOrAllowedRequest(plainReq, "http://app.example.com", nil, true) {
		t.Fatal("expected http:// origin to be rejected when requireHTTPS=true")
	}
	if !IsSameOriginOrAllowedRequest(plainReq, "https://app.example.com", nil, true) {
		t.Fatal("expected https:// origin to be accepted when requireHTTPS=true")
	}

	// 3. Trusted proxy X-Forwarded-Proto: https rejects http:// origin.
	_ = ConfigureTrustedProxies([]string{"10.0.0.0/8"})
	proxyReq := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/v1/workspaces", nil)
	proxyReq.Host = "app.example.com"
	proxyReq.RemoteAddr = "10.0.0.2:12345"
	proxyReq.Header.Set("X-Forwarded-Proto", "https")
	if IsSameOriginOrAllowedRequest(proxyReq, "http://app.example.com", nil, false) {
		t.Fatal("expected http:// origin to be rejected when trusted proxy sends X-Forwarded-Proto: https")
	}

	// 4. Plain local HTTP without TLS or requireHTTPS accepts http:// same-host.
	localReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/v1/workspaces", nil)
	localReq.Host = "localhost:8080"
	if !IsSameOriginOrAllowedRequest(localReq, "http://localhost:8080", nil, false) {
		t.Fatal("expected http://localhost:8080 to be accepted on local HTTP")
	}

	// 5. Non-http(s) schemes and malformed origins are rejected.
	for _, bad := range []string{"javascript://app.example.com", "https://user@app.example.com", "https://app.example.com/path"} {
		if IsSameOriginOrAllowedRequest(tlsReq, bad, nil, true) {
			t.Fatalf("expected malformed/non-http origin %q to be rejected", bad)
		}
		if IsSameOriginOrAllowed(bad, "app.example.com", nil) {
			t.Fatalf("expected IsSameOriginOrAllowed to reject %q", bad)
		}
	}

	// 6. Explicitly allowed CORS origin succeeds.
	if !IsSameOriginOrAllowedRequest(tlsReq, "https://portal.other.test", []string{"https://portal.other.test"}, true) {
		t.Fatal("expected explicitly allowed CORS origin to pass")
	}
}

func TestCORSMiddlewareAllowsComputeBundleHeader(t *testing.T) {
	h := CORSMiddleware([]string{"http://127.0.0.1:5173"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/workspaces/ws/compute/nodes/n/bundles", nil)
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization, x-bundle-size, x-requested-with")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for preflight, got %d", rec.Code)
	}
	allowHeaders := rec.Header().Get("Access-Control-Allow-Headers")
	if allowHeaders == "" || !containsHeaderToken(allowHeaders, "X-Bundle-Size") {
		t.Fatalf("expected Access-Control-Allow-Headers to include X-Bundle-Size, got %q", allowHeaders)
	}
	if !containsHeaderToken(allowHeaders, "Cache-Control") {
		t.Fatalf("expected Access-Control-Allow-Headers to include Cache-Control for SSE preflights, got %q", allowHeaders)
	}
}

func TestWriteErrorSetsRetryAfterOn429(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, TooManyRequestsWithRetryAfter("slow down", 42))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "42" {
		t.Fatalf("expected Retry-After=42, got %q", got)
	}

	recDefault := httptest.NewRecorder()
	WriteError(recDefault, TooManyRequests("slow down"))
	if got := recDefault.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("expected default Retry-After=60, got %q", got)
	}
}

func TestWriteErrorForRequestDrainsEarly403And429(t *testing.T) {
	payload := []byte(`{"email":"alice@example.com","password":"secret"}`)
	for _, tc := range []struct {
		name string
		err  *APIError
		want int
	}{
		{"forbidden", Forbidden("SESSION_REQUIRED", "session required"), http.StatusForbidden},
		{"rate_limited", TooManyRequestsWithRetryAfter("slow down", 30), http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewReader(payload))
			rec := httptest.NewRecorder()
			WriteErrorForRequest(rec, req, tc.err)
			if rec.Code != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, rec.Code)
			}
			rem, _ := io.ReadAll(req.Body)
			if len(rem) != 0 {
				t.Fatalf("expected request body to be drained, %d bytes left", len(rem))
			}
			if tc.want == http.StatusTooManyRequests && rec.Header().Get("Retry-After") != "30" {
				t.Fatalf("expected Retry-After=30, got %q", rec.Header().Get("Retry-After"))
			}
		})
	}
}

func TestWriteErrorForRequestIgnoresContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/1/events", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	WriteErrorForRequest(rec, req, context.Canceled)
	if rec.Body.Len() != 0 {
		t.Fatalf("expected empty body on context.Canceled, got %q", rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	WriteError(rec2, context.Canceled)
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected empty body on WriteError(context.Canceled), got %q", rec2.Body.String())
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected no log output on WriteError(context.Canceled), got %q", logBuf.String())
	}
}

func TestSetNoStore(t *testing.T) {
	rec := httptest.NewRecorder()
	SetNoStore(rec)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", got)
	}
	if got := rec.Header().Get("Pragma"); got != "no-cache" {
		t.Fatalf("expected Pragma=no-cache, got %q", got)
	}
}

func TestJSONResponsesSetRestrictiveCSPAndHTMLUntouched(t *testing.T) {
	const wantCSP = "default-src 'none'; frame-ancestors 'none'"

	for _, tc := range []struct {
		name string
		fn   func(http.ResponseWriter)
	}{
		{"WriteJSON", func(w http.ResponseWriter) { WriteJSON(w, http.StatusOK, map[string]any{"ok": true}) }},
		{"WriteList", func(w http.ResponseWriter) { WriteList(w, http.StatusOK, []string{}, 0, 50, 0) }},
		{"WriteError", func(w http.ResponseWriter) { WriteError(w, BadRequest("BAD", "bad")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.fn(rec)
			if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
				t.Fatalf("expected CSP=%q, got %q", wantCSP, got)
			}
		})
	}

	// Non-API HTML response through SecurityHeadersMiddleware must NOT get JSON CSP.
	htmlHandler := SecurityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html></html>"))
	}))
	recHTML := httptest.NewRecorder()
	htmlHandler.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := recHTML.Header().Get("Content-Security-Policy"); got != "" {
		t.Fatalf("expected HTML response CSP to remain empty, got %q", got)
	}
}

func containsHeaderToken(headerList, target string) bool {
	for start := 0; start < len(headerList); {
		end := start
		for end < len(headerList) && headerList[end] != ',' {
			end++
		}
		tok := headerList[start:end]
		for len(tok) > 0 && (tok[0] == ' ' || tok[0] == '\t') {
			tok = tok[1:]
		}
		for len(tok) > 0 && (tok[len(tok)-1] == ' ' || tok[len(tok)-1] == '\t') {
			tok = tok[:len(tok)-1]
		}
		if len(tok) == len(target) {
			eq := true
			for i := 0; i < len(tok); i++ {
				a, b := tok[i], target[i]
				if a >= 'A' && a <= 'Z' {
					a += 'a' - 'A'
				}
				if b >= 'A' && b <= 'Z' {
					b += 'a' - 'A'
				}
				if a != b {
					eq = false
					break
				}
			}
			if eq {
				return true
			}
		}
		start = end + 1
	}
	return false
}
