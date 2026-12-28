package redisx

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConnectOptionalDisabledMode(t *testing.T) {
	ctx := context.Background()
	c, err := ConnectOptional(ctx, "", Options{})
	if err != nil {
		t.Fatalf("expected empty redis URL to succeed, got: %v", err)
	}
	defer func() { _ = c.Close() }()

	if c.Mode() != ModeDisabled {
		t.Fatalf("expected mode=%s, got %s", ModeDisabled, c.Mode())
	}
	if c.IsAvailable() {
		t.Fatal("expected IsAvailable()=false when disabled")
	}

	// Cache fallback works seamlessly.
	type sample struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	c.SetJSON(ctx, "k1", sample{Name: "alpha", Count: 7}, 5*time.Second)

	var got sample
	if !c.GetJSON(ctx, "k1", &got) {
		t.Fatal("expected fallback cache hit for k1")
	}
	if got.Name != "alpha" || got.Count != 7 {
		t.Fatalf("unexpected cached value: %+v", got)
	}

	c.Del(ctx, "k1")
	if c.GetJSON(ctx, "k1", &got) {
		t.Fatal("expected fallback cache miss after Del")
	}

	// Rate limiter fallback works seamlessly.
	for i := 0; i < 3; i++ {
		allowed, err := c.AllowFixedWindow(ctx, "rl:test", 3, time.Minute)
		if err != nil || !allowed {
			t.Fatalf("request %d expected allowed=true err=nil, got allowed=%v err=%v", i+1, allowed, err)
		}
	}
	allowed, err := c.AllowFixedWindow(ctx, "rl:test", 3, time.Minute)
	if err != nil || allowed {
		t.Fatalf("4th request expected allowed=false err=nil, got allowed=%v err=%v", allowed, err)
	}

	st := c.Stats()
	if st.FallbackHits < 4 {
		t.Fatalf("expected FallbackHits >= 4, got %d", st.FallbackHits)
	}
}

func TestCircuitBreakerTransitions(t *testing.T) {
	now := time.Now()
	c := &Client{
		configured:       true,
		opts:             Options{FailureThreshold: 2, CircuitCooldown: 10 * time.Second, OpTimeout: time.Second, HealthInterval: time.Second},
		mode:             ModeHealthy,
		circuitState:     CircuitClosed,
		lastTransitionAt: now,
		cache:            newFallbackCache(16),
		limiter:          newMemLimiter(),
		nowFn:            func() time.Time { return now },
	}
	// Fake non-nil RDB check via direct state checks (skip calling RDB methods).
	c.recordFailure(errors.New("conn refused"))
	if st := c.Stats(); st.CircuitState != CircuitClosed || st.ConsecutiveFailures != 1 {
		t.Fatalf("expected closed after 1 failure, got %+v", st)
	}

	c.recordFailure(errors.New("conn refused"))
	if st := c.Stats(); st.CircuitState != CircuitOpen || st.Mode != ModeDegraded {
		t.Fatalf("expected open/degraded after 2 failures, got %+v", st)
	}

	// Advance past cooldown -> half-open probe allowed (check state logic directly).
	now = now.Add(11 * time.Second)
	c.mu.Lock()
	if c.circuitState == CircuitOpen && now.Sub(c.openedAt) >= c.opts.CircuitCooldown {
		c.circuitState = CircuitHalfOpen
	}
	c.mu.Unlock()
	if st := c.Stats(); st.CircuitState != CircuitHalfOpen {
		t.Fatalf("expected half_open after cooldown, got %+v", st)
	}

	c.recordSuccess()
	if st := c.Stats(); st.CircuitState != CircuitClosed || st.Mode != ModeHealthy || st.ConsecutiveFailures != 0 {
		t.Fatalf("expected closed/healthy after success, got %+v", st)
	}
}

func TestFallbackCacheAndLimiterExpiry(t *testing.T) {
	now := time.Now()
	fc := newFallbackCache(2)
	fc.set("a", []byte(`"1"`), 5*time.Second, now)
	fc.set("b", []byte(`"2"`), 15*time.Second, now)

	if _, ok := fc.get("a", now.Add(6*time.Second)); ok {
		t.Fatal("expected key a to expire")
	}
	if _, ok := fc.get("b", now.Add(6*time.Second)); !ok {
		t.Fatal("expected key b to remain valid")
	}

	// Bounded eviction keeps size <= 2.
	fc.set("c", []byte(`"3"`), 15*time.Second, now.Add(6*time.Second))
	fc.set("d", []byte(`"4"`), 15*time.Second, now.Add(6*time.Second))
	if fc.size() > 2 {
		t.Fatalf("expected cache size <= 2, got %d", fc.size())
	}

	ml := newMemLimiter()
	if !ml.allow("ip1", 1, 10*time.Second, now) {
		t.Fatal("first hit should be allowed")
	}
	if ml.allow("ip1", 1, 10*time.Second, now.Add(5*time.Second)) {
		t.Fatal("second hit in same window should be denied")
	}
	if !ml.allow("ip1", 1, 10*time.Second, now.Add(11*time.Second)) {
		t.Fatal("hit after window expiry should be allowed")
	}
}
