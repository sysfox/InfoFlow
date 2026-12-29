package redisx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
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

func TestRedisOnlySkipsFallbackCacheAndBumpsEpochOnRecovery(t *testing.T) {
	ctx := context.Background()
	c, err := ConnectOptional(ctx, "", Options{})
	if err != nil {
		t.Fatalf("ConnectOptional disabled: %v", err)
	}
	defer func() { _ = c.Close() }()

	type sess struct {
		User string `json:"user"`
	}
	// Populate local fallbackCache directly via SetJSON.
	c.SetJSON(ctx, "sess:1", sess{User: "alice"}, time.Minute)
	// GetJSONRedisOnly must NOT read from local fallbackCache.
	var got sess
	if c.GetJSONRedisOnly(ctx, "sess:1", &got) {
		t.Fatal("GetJSONRedisOnly must never hit local fallbackCache")
	}
	// SetJSONRedisOnly must NOT write to local fallbackCache.
	c.SetJSONRedisOnly(ctx, "sess:2", sess{User: "bob"}, time.Minute)
	if c.GetJSON(ctx, "sess:2", &got) {
		t.Fatal("SetJSONRedisOnly must never populate local fallbackCache")
	}
	if c.DelRedisOnly(ctx, "sess:1") {
		t.Fatal("DelRedisOnly should return false when Redis is unavailable")
	}

	// Verify recoveryEpoch advances on circuit open and on recovery.
	now := time.Now()
	rc := &Client{
		configured:       true,
		opts:             Options{FailureThreshold: 1, CircuitCooldown: time.Second, OpTimeout: time.Second, HealthInterval: time.Second},
		mode:             ModeHealthy,
		circuitState:     CircuitClosed,
		lastTransitionAt: now,
		cache:            newFallbackCache(8),
		limiter:          newMemLimiter(),
		nowFn:            func() time.Time { return now },
	}
	e0 := rc.RecoveryEpoch()
	rc.recordFailure(errors.New("redis down"))
	e1 := rc.RecoveryEpoch()
	if e1 <= e0 {
		t.Fatalf("expected recovery epoch to increment on circuit open: before=%d after=%d", e0, e1)
	}
	rc.recordSuccess()
	e2 := rc.RecoveryEpoch()
	if e2 <= e1 {
		t.Fatalf("expected recovery epoch to increment on circuit recovery: before=%d after=%d", e1, e2)
	}
	e3 := rc.BumpRecoveryEpoch()
	if e3 <= e2 {
		t.Fatalf("expected BumpRecoveryEpoch to increment: before=%d after=%d", e2, e3)
	}
}

func TestMemLimiterBoundedCapacity(t *testing.T) {
	now := time.Now()
	ml := newMemLimiterWithMax(3)

	for i := 0; i < 20; i++ {
		key := fmt.Sprintf("ip:%d", i)
		if !ml.allow(key, 5, time.Minute, now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("expected first request for %s to be allowed", key)
		}
		if ml.size() > 3 {
			t.Fatalf("memLimiter size %d exceeded maxSize 3", ml.size())
		}
	}
}

func TestAllowFixedWindowUsesRedis6CompatibleScript(t *testing.T) {
	// Minimal RESP mock server that rejects Redis 7-only EXPIRE ... NX and executes EVALSHA/EVAL.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var mu sync.Mutex
	counts := make(map[string]int64)
	sawEval := false
	sawExpireNX := false

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				for {
					args, err := readRESPArray(r)
					if err != nil || len(args) == 0 {
						return
					}
					cmd := strings.ToUpper(args[0])
					switch cmd {
					case "HELLO":
						// Tell go-redis to fall back to RESP2 if needed, or respond with minimal error so it uses RESP2.
						_, _ = c.Write([]byte("-ERR unknown command 'HELLO'\r\n"))
					case "CLIENT":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					case "EXPIRE":
						if len(args) >= 4 && strings.EqualFold(args[3], "NX") {
							mu.Lock()
							sawExpireNX = true
							mu.Unlock()
							_, _ = c.Write([]byte("-ERR syntax error\r\n"))
						} else {
							_, _ = c.Write([]byte(":1\r\n"))
						}
					case "EVALSHA":
						_, _ = c.Write([]byte("-NOSCRIPT No matching script\r\n"))
					case "EVAL":
						mu.Lock()
						sawEval = true
						key := ""
						if len(args) >= 4 {
							key = args[3]
						}
						counts[key]++
						n := counts[key]
						mu.Unlock()
						_, _ = fmt.Fprintf(c, ":%d\r\n", n)
					default:
						_, _ = c.Write([]byte("+OK\r\n"))
					}
				}
			}(conn)
		}
	}()

	rdb := redis.NewClient(&redis.Options{
		Addr:     ln.Addr().String(),
		Protocol: 2,
	})
	defer func() { _ = rdb.Close() }()

	client := newHealthyClient(rdb, Options{}.withDefaults())
	ctx := context.Background()

	for i := 1; i <= 2; i++ {
		allowed, err := client.AllowFixedWindow(ctx, "rl:k", 2, time.Minute)
		if err != nil || !allowed {
			t.Fatalf("call %d expected allowed=true err=nil, got allowed=%v err=%v", i, allowed, err)
		}
	}
	allowed, err := client.AllowFixedWindow(ctx, "rl:k", 2, time.Minute)
	if err != nil || allowed {
		t.Fatalf("call 3 expected allowed=false err=nil, got allowed=%v err=%v", allowed, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if sawExpireNX {
		t.Fatal("AllowFixedWindow must not send Redis 7-only EXPIRE ... NX")
	}
	if !sawEval {
		t.Fatal("expected AllowFixedWindow to execute Redis-6-compatible Lua script")
	}
	if client.Stats().CircuitState != CircuitClosed {
		t.Fatalf("expected circuit closed, got %s", client.Stats().CircuitState)
	}
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if !strings.HasPrefix(hdr, "$") {
			return nil, errors.New("expected bulk string")
		}
		sz, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}
