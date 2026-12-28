package httpx

import (
	"context"
	"encoding/json"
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

	// Health & ready endpoints are always exempt.
	for _, p := range []string{"/healthz", "/readyz", "/api/v1/workspaces/123/events"} {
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

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces", nil))
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on second request, got %d", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}
}
