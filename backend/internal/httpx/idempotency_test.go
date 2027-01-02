package httpx

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIdempotencyMiddleware_Replay(t *testing.T) {
	store := NewIdempotencyStore(IdempotencyConfig{TTL: time.Minute})
	var calls int32

	handler := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"call":` + string(rune('0'+n)) + `}`))
	}))

	// First request executes handler
	r1 := httptest.NewRequest(http.MethodPost, "/api/v1/issues", strings.NewReader(`{}`))
	r1.Header.Set(IdempotencyKeyHeader, "req-1")
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201", w1.Code)
	}
	if w1.Header().Get(IdempotentReplayHeader) != "" {
		t.Fatalf("first request should not be marked replay")
	}

	// Second request with same key replays cached response
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/issues", strings.NewReader(`{}`))
	r2.Header.Set(IdempotencyKeyHeader, "req-1")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201", w2.Code)
	}
	if w2.Header().Get(IdempotentReplayHeader) != "true" {
		t.Fatalf("expected %s: true", IdempotentReplayHeader)
	}
	if w2.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay content-type = %q", w2.Header().Get("Content-Type"))
	}
	if w2.Body.String() != w1.Body.String() {
		t.Fatalf("replay body = %q, want %q", w2.Body.String(), w1.Body.String())
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("handler called %d times, want 1", calls)
	}
}

func TestIdempotencyMiddleware_ScopeIsolationAndTTLExpiry(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	store := NewIdempotencyStore(IdempotencyConfig{
		TTL: 30 * time.Second,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		ScopeFunc: func(r *http.Request) string {
			return r.Header.Get("X-User")
		},
	})

	var calls int32
	handler := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	// User A
	rA := httptest.NewRequest(http.MethodPost, "/items", nil)
	rA.Header.Set(IdempotencyKeyHeader, "same-key")
	rA.Header.Set("X-User", "user-a")
	handler.ServeHTTP(httptest.NewRecorder(), rA)

	// User B with same key should NOT collide with User A
	rB := httptest.NewRequest(http.MethodPost, "/items", nil)
	rB.Header.Set(IdempotencyKeyHeader, "same-key")
	rB.Header.Set("X-User", "user-b")
	wB := httptest.NewRecorder()
	handler.ServeHTTP(wB, rB)
	if wB.Header().Get(IdempotentReplayHeader) != "" {
		t.Fatal("different user scope must not replay another user's cached response")
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected 2 calls across distinct users, got %d", calls)
	}

	// Advance clock past TTL — User A should execute again
	mu.Lock()
	now = now.Add(31 * time.Second)
	mu.Unlock()

	wA2 := httptest.NewRecorder()
	handler.ServeHTTP(wA2, rA)
	if wA2.Header().Get(IdempotentReplayHeader) != "" {
		t.Fatal("expired entry must not replay")
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("expected 3 calls after TTL expiry, got %d", calls)
	}
}

func TestIdempotencyMiddleware_InFlightConflict(t *testing.T) {
	store := NewIdempotencyStore(IdempotencyConfig{TTL: time.Minute})
	started := make(chan struct{})
	release := make(chan struct{})

	handler := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	}))

	w1 := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r1 := httptest.NewRequest(http.MethodPost, "/slow", nil)
		r1.Header.Set(IdempotencyKeyHeader, "inflight-1")
		handler.ServeHTTP(w1, r1)
	}()

	<-started

	r2 := httptest.NewRequest(http.MethodPost, "/slow", nil)
	r2.Header.Set(IdempotencyKeyHeader, "inflight-1")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("concurrent duplicate status = %d, want 409", w2.Code)
	}
	if !strings.Contains(w2.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatalf("expected IDEMPOTENCY_CONFLICT in body, got %s", w2.Body.String())
	}

	close(release)
	<-done
	if w1.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", w1.Code)
	}
}

func TestIdempotencyMiddleware_Skips5xxAndOversizedBodies(t *testing.T) {
	store := NewIdempotencyStore(IdempotencyConfig{
		TTL:      time.Minute,
		MaxBytes: 32,
	})

	var calls5xx int32
	h5xx := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls5xx, 1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("recovered"))
	}))

	r1 := httptest.NewRequest(http.MethodPost, "/flaky", nil)
	r1.Header.Set(IdempotencyKeyHeader, "err-key")
	h5xx.ServeHTTP(httptest.NewRecorder(), r1)

	w2 := httptest.NewRecorder()
	h5xx.ServeHTTP(w2, r1)
	if w2.Code != http.StatusOK || w2.Header().Get(IdempotentReplayHeader) != "" {
		t.Fatalf("5xx response must not be cached; got code=%d replay=%q", w2.Code, w2.Header().Get(IdempotentReplayHeader))
	}

	var callsBig int32
	hBig := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&callsBig, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("a"), 64))
	}))

	rb := httptest.NewRequest(http.MethodPost, "/big", nil)
	rb.Header.Set(IdempotencyKeyHeader, "big-key")
	hBig.ServeHTTP(httptest.NewRecorder(), rb)
	wb2 := httptest.NewRecorder()
	hBig.ServeHTTP(wb2, rb)
	if wb2.Header().Get(IdempotentReplayHeader) != "" || atomic.LoadInt32(&callsBig) != 2 {
		t.Fatalf("oversized body must not be cached; calls=%d replay=%q", callsBig, wb2.Header().Get(IdempotentReplayHeader))
	}
}

func TestIdempotencyMiddleware_MaxEntriesEviction(t *testing.T) {
	store := NewIdempotencyStore(IdempotencyConfig{
		MaxEntries: 2,
		TTL:        time.Minute,
	})

	var calls int32
	handler := store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	for _, k := range []string{"k1", "k2", "k3"} {
		r := httptest.NewRequest(http.MethodPost, "/evict", nil)
		r.Header.Set(IdempotencyKeyHeader, k)
		handler.ServeHTTP(httptest.NewRecorder(), r)
	}

	// k1 should have been evicted (cap=2 holds k2, k3)
	r1 := httptest.NewRequest(http.MethodPost, "/evict", nil)
	r1.Header.Set(IdempotencyKeyHeader, "k1")
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Header().Get(IdempotentReplayHeader) != "" {
		t.Fatal("expected k1 to be evicted when MaxEntries=2")
	}
	if atomic.LoadInt32(&calls) != 4 {
		t.Fatalf("expected 4 calls after eviction, got %d", calls)
	}
}
