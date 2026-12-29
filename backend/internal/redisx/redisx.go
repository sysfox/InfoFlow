package redisx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	ModeHealthy  = "healthy"
	ModeDegraded = "degraded"
	ModeDisabled = "disabled"

	CircuitClosed   = "closed"
	CircuitOpen     = "open"
	CircuitHalfOpen = "half_open"

	maxFallbackCacheEntries = 4096
	maxMemLimiterEntries    = 8192
)

// fixedWindowScript atomically increments a fixed-window counter and sets PEXPIRE
// on first creation (or if a key has no TTL). Compatible with Redis 6.x and 7.x+
// (avoids Redis 7-only EXPIRE ... NX).
var fixedWindowScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
elseif redis.call("PTTL", KEYS[1]) < 0 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return current
`)

// Options tunes Redis health checks and circuit-breaker behavior.
type Options struct {
	HealthInterval   time.Duration
	CircuitCooldown  time.Duration
	FailureThreshold int
	OpTimeout        time.Duration
}

func (o Options) withDefaults() Options {
	if o.HealthInterval <= 0 {
		o.HealthInterval = 10 * time.Second
	}
	if o.CircuitCooldown <= 0 {
		o.CircuitCooldown = 15 * time.Second
	}
	if o.FailureThreshold <= 0 {
		o.FailureThreshold = 3
	}
	if o.OpTimeout <= 0 {
		o.OpTimeout = 1500 * time.Millisecond
	}
	return o
}

// Stats is a JSON-serializable snapshot of Redis availability and fallback usage.
type Stats struct {
	Mode                string    `json:"mode"`
	CircuitState        string    `json:"circuit_state"`
	Configured          bool      `json:"configured"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	TotalFailures       int64     `json:"total_failures"`
	FallbackHits        int64     `json:"fallback_hits"`
	LastError           string    `json:"last_error,omitempty"`
	LastTransitionAt    time.Time `json:"last_transition_at"`
	FallbackCacheSize   int       `json:"fallback_cache_size"`
}

type cacheEntry struct {
	data      []byte
	expiresAt time.Time
}

type fallbackCache struct {
	mu      sync.RWMutex
	entries map[string]cacheEntry
	maxSize int
}

func newFallbackCache(maxSize int) *fallbackCache {
	return &fallbackCache{
		entries: make(map[string]cacheEntry),
		maxSize: maxSize,
	}
}

func (fc *fallbackCache) get(key string, now time.Time) ([]byte, bool) {
	fc.mu.RLock()
	e, ok := fc.entries[key]
	fc.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if !e.expiresAt.IsZero() && now.After(e.expiresAt) {
		fc.mu.Lock()
		if cur, still := fc.entries[key]; still && !cur.expiresAt.IsZero() && now.After(cur.expiresAt) {
			delete(fc.entries, key)
		}
		fc.mu.Unlock()
		return nil, false
	}
	return e.data, true
}

func (fc *fallbackCache) set(key string, data []byte, ttl time.Duration, now time.Time) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if len(fc.entries) >= fc.maxSize {
		// Evict expired entries first.
		for k, v := range fc.entries {
			if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
				delete(fc.entries, k)
			}
		}
		// If still full, evict an arbitrary entry to stay bounded.
		if len(fc.entries) >= fc.maxSize {
			for k := range fc.entries {
				delete(fc.entries, k)
				break
			}
		}
	}
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	fc.entries[key] = cacheEntry{data: cp, expiresAt: exp}
}

func (fc *fallbackCache) del(keys ...string) {
	if len(keys) == 0 {
		return
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for _, k := range keys {
		delete(fc.entries, k)
	}
}

func (fc *fallbackCache) size() int {
	fc.mu.RLock()
	defer fc.mu.RUnlock()
	return len(fc.entries)
}

func (fc *fallbackCache) gc(now time.Time) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for k, v := range fc.entries {
		if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
			delete(fc.entries, k)
		}
	}
}

type windowBucket struct {
	count     int64
	expiresAt time.Time
}

type memLimiter struct {
	mu      sync.Mutex
	buckets map[string]windowBucket
	maxSize int
}

func newMemLimiter() *memLimiter {
	return newMemLimiterWithMax(maxMemLimiterEntries)
}

func newMemLimiterWithMax(maxSize int) *memLimiter {
	return &memLimiter{
		buckets: make(map[string]windowBucket),
		maxSize: maxSize,
	}
}

func (ml *memLimiter) allow(key string, limit int64, window time.Duration, now time.Time) bool {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	b, ok := ml.buckets[key]
	if ok && !now.After(b.expiresAt) {
		b.count++
		ml.buckets[key] = b
		return b.count <= limit
	}
	if !ok && ml.maxSize > 0 && len(ml.buckets) >= ml.maxSize {
		// Evict expired buckets first.
		for k, v := range ml.buckets {
			if now.After(v.expiresAt) {
				delete(ml.buckets, k)
			}
		}
		// If still at capacity, evict the soonest-expiring entry from a bounded sample.
		if len(ml.buckets) >= ml.maxSize {
			var evictKey string
			var oldest time.Time
			checked := 0
			for k, v := range ml.buckets {
				if evictKey == "" || v.expiresAt.Before(oldest) {
					evictKey = k
					oldest = v.expiresAt
				}
				checked++
				if checked >= 64 {
					break
				}
			}
			if evictKey != "" {
				delete(ml.buckets, evictKey)
			}
		}
	}
	ml.buckets[key] = windowBucket{count: 1, expiresAt: now.Add(window)}
	return 1 <= limit
}

func (ml *memLimiter) size() int {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return len(ml.buckets)
}

func (ml *memLimiter) gc(now time.Time) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	for k, b := range ml.buckets {
		if now.After(b.expiresAt) {
			delete(ml.buckets, k)
		}
	}
}

// Client wraps go-redis with a circuit breaker, bounded in-memory cache fallback,
// and an in-memory fixed-window rate limiter so InfoFlow keeps running without Redis.
type Client struct {
	RDB        *redis.Client
	opts       Options
	configured bool

	mu                  sync.RWMutex
	mode                string
	circuitState        string
	consecutiveFailures int
	openedAt            time.Time
	lastError           string
	lastTransitionAt    time.Time

	totalFailures atomic.Int64
	fallbackHits  atomic.Int64
	recoveryEpoch atomic.Uint64

	cache   *fallbackCache
	limiter *memLimiter
	nowFn   func() time.Time
}

// Connect keeps backward compatibility for callers requiring an initial Redis ping.
func Connect(ctx context.Context, redisURL string) (*Client, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	rdb := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return newHealthyClient(rdb, Options{}.withDefaults()), nil
}

// ConnectOptional initializes Redis if redisURL is provided. An empty URL returns a
// disabled client backed by in-memory fallbacks; an unreachable Redis starts in degraded
// mode (open circuit) and recovers automatically once the health monitor succeeds.
func ConnectOptional(ctx context.Context, redisURL string, opts Options) (*Client, error) {
	opts = opts.withDefaults()
	now := time.Now().UTC()

	if redisURL == "" {
		slog.Info("redis not configured; running in standalone in-memory fallback mode")
		return &Client{
			opts:             opts,
			configured:       false,
			mode:             ModeDisabled,
			circuitState:     CircuitOpen,
			lastTransitionAt: now,
			cache:            newFallbackCache(maxFallbackCacheEntries),
			limiter:          newMemLimiter(),
			nowFn:            time.Now,
		}, nil
	}

	parsed, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	rdb := redis.NewClient(parsed)

	c := newHealthyClient(rdb, opts)
	pingCtx, cancel := context.WithTimeout(ctx, opts.OpTimeout)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		c.openCircuit(err)
		slog.Warn("redis unreachable at startup; starting in degraded fallback mode", "err", err)
	}
	return c, nil
}

func newHealthyClient(rdb *redis.Client, opts Options) *Client {
	return &Client{
		RDB:              rdb,
		opts:             opts,
		configured:       true,
		mode:             ModeHealthy,
		circuitState:     CircuitClosed,
		lastTransitionAt: time.Now().UTC(),
		cache:            newFallbackCache(maxFallbackCacheEntries),
		limiter:          newMemLimiter(),
		nowFn:            time.Now,
	}
}

func (c *Client) Close() error {
	if c == nil || c.RDB == nil {
		return nil
	}
	return c.RDB.Close()
}

// IsAvailable reports whether callers should attempt Redis operations right now.
func (c *Client) IsAvailable() bool {
	if c == nil || c.RDB == nil || !c.configured {
		return false
	}
	now := c.nowFn()

	c.mu.RLock()
	state := c.circuitState
	openedAt := c.openedAt
	c.mu.RUnlock()

	if state == CircuitClosed || state == CircuitHalfOpen {
		return true
	}
	if state == CircuitOpen && now.Sub(openedAt) >= c.opts.CircuitCooldown {
		c.mu.Lock()
		if c.circuitState == CircuitOpen && now.Sub(c.openedAt) >= c.opts.CircuitCooldown {
			c.circuitState = CircuitHalfOpen
			c.lastTransitionAt = now.UTC()
		}
		c.mu.Unlock()
		return true
	}
	return false
}

// Mode returns "healthy", "degraded", or "disabled".
func (c *Client) Mode() string {
	if c == nil || !c.configured {
		return ModeDisabled
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.mode
}

// Stats returns a snapshot of the Redis client's health and fallback metrics.
func (c *Client) Stats() Stats {
	if c == nil {
		return Stats{Mode: ModeDisabled, CircuitState: CircuitOpen}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Stats{
		Mode:                c.mode,
		CircuitState:        c.circuitState,
		Configured:          c.configured,
		ConsecutiveFailures: c.consecutiveFailures,
		TotalFailures:       c.totalFailures.Load(),
		FallbackHits:        c.fallbackHits.Load(),
		LastError:           c.lastError,
		LastTransitionAt:    c.lastTransitionAt,
		FallbackCacheSize:   c.cache.size(),
	}
}

func (c *Client) recordSuccess() {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasDegraded := c.mode != ModeHealthy || c.circuitState != CircuitClosed
	c.consecutiveFailures = 0
	c.mode = ModeHealthy
	c.circuitState = CircuitClosed
	c.lastError = ""
	if wasDegraded {
		c.recoveryEpoch.Add(1)
		c.lastTransitionAt = c.nowFn().UTC()
		slog.Info("redis circuit closed; recovered healthy mode", "recovery_epoch", c.recoveryEpoch.Load())
	}
}

func (c *Client) recordFailure(err error) {
	if err == nil || errors.Is(err, redis.Nil) {
		return
	}
	c.totalFailures.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.consecutiveFailures++
	c.lastError = err.Error()
	if c.circuitState == CircuitHalfOpen || c.consecutiveFailures >= c.opts.FailureThreshold {
		if c.circuitState != CircuitOpen {
			c.recoveryEpoch.Add(1)
			c.lastTransitionAt = c.nowFn().UTC()
			slog.Warn("redis circuit opened; falling back to in-memory mode",
				"consecutive_failures", c.consecutiveFailures, "err", err)
		}
		c.circuitState = CircuitOpen
		c.mode = ModeDegraded
		c.openedAt = c.nowFn()
	}
}

func (c *Client) openCircuit(err error) {
	c.totalFailures.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.circuitState != CircuitOpen {
		c.recoveryEpoch.Add(1)
	}
	c.consecutiveFailures = c.opts.FailureThreshold
	c.circuitState = CircuitOpen
	c.mode = ModeDegraded
	c.openedAt = c.nowFn()
	c.lastTransitionAt = c.nowFn().UTC()
	if err != nil {
		c.lastError = err.Error()
	}
}

// RecoveryEpoch returns a monotonically increasing epoch bumped whenever the Redis
// circuit opens, recovers, or is explicitly invalidated via BumpRecoveryEpoch.
func (c *Client) RecoveryEpoch() uint64 {
	if c == nil {
		return 0
	}
	return c.recoveryEpoch.Load()
}

// BumpRecoveryEpoch advances the recovery epoch to immediately invalidate epoch-scoped Redis cache keys.
func (c *Client) BumpRecoveryEpoch() uint64 {
	if c == nil {
		return 0
	}
	return c.recoveryEpoch.Add(1)
}

// StartHealthMonitor periodically probes Redis and garbage-collects expired fallback entries.
func (c *Client) StartHealthMonitor(ctx context.Context) {
	if c == nil {
		return
	}
	ticker := time.NewTicker(c.opts.HealthInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := c.nowFn()
			c.cache.gc(now)
			c.limiter.gc(now)
			if !c.configured || c.RDB == nil {
				continue
			}
			pingCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
			err := c.RDB.Ping(pingCtx).Err()
			cancel()
			if err == nil {
				c.recordSuccess()
			} else {
				c.recordFailure(err)
			}
		}
	}
}

func (c *Client) Ping(ctx context.Context) error {
	if c == nil || !c.configured || c.RDB == nil {
		return errors.New("redis disabled")
	}
	pingCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	defer cancel()
	err := c.RDB.Ping(pingCtx).Err()
	if err != nil {
		c.recordFailure(err)
		return err
	}
	c.recordSuccess()
	return nil
}

// GetJSON reads a cached JSON object from Redis, falling back to bounded in-memory cache when degraded/disabled.
func (c *Client) GetJSON(ctx context.Context, key string, dst any) bool {
	if c == nil {
		return false
	}
	if c.IsAvailable() {
		opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
		val, err := c.RDB.Get(opCtx, key).Result()
		cancel()
		if err == nil {
			c.recordSuccess()
			if err := json.Unmarshal([]byte(val), dst); err != nil {
				slog.Warn("redis cache unmarshal failed", "key", key, "err", err)
				return false
			}
			return true
		}
		if errors.Is(err, redis.Nil) {
			c.recordSuccess()
			return false
		}
		c.recordFailure(err)
		slog.Warn("redis cache read failed; checking fallback", "key", key, "err", err)
	}

	c.fallbackHits.Add(1)
	raw, ok := c.cache.get(key, c.nowFn())
	if !ok {
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false
	}
	return true
}

// SetJSON writes a JSON object to Redis (when available) and keeps the local fallback cache updated.
func (c *Client) SetJSON(ctx context.Context, key string, val any, ttl time.Duration) {
	if c == nil {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		slog.Warn("redis cache marshal failed", "key", key, "err", err)
		return
	}
	c.cache.set(key, b, ttl, c.nowFn())

	if !c.IsAvailable() {
		c.fallbackHits.Add(1)
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	err = c.RDB.Set(opCtx, key, b, ttl).Err()
	cancel()
	if err != nil {
		c.recordFailure(err)
		slog.Warn("redis cache write failed", "key", key, "err", err)
		return
	}
	c.recordSuccess()
}

// Del removes keys from both the local fallback cache and Redis (when available).
func (c *Client) Del(ctx context.Context, keys ...string) {
	if c == nil || len(keys) == 0 {
		return
	}
	c.cache.del(keys...)
	if !c.IsAvailable() {
		c.fallbackHits.Add(1)
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	err := c.RDB.Del(opCtx, keys...).Err()
	cancel()
	if err != nil {
		c.recordFailure(err)
		slog.Warn("redis del failed", "keys", keys, "err", err)
		return
	}
	c.recordSuccess()
}

// GetJSONRedisOnly reads a JSON object directly from Redis without consulting the local fallback cache.
// Security-sensitive entries (such as auth sessions) use this so revoked entries are never resurrected
// from stale per-instance memory; callers fall back to PostgreSQL on a miss.
func (c *Client) GetJSONRedisOnly(ctx context.Context, key string, dst any) bool {
	if c == nil || !c.IsAvailable() {
		return false
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	val, err := c.RDB.Get(opCtx, key).Result()
	cancel()
	if err == nil {
		c.recordSuccess()
		if err := json.Unmarshal([]byte(val), dst); err != nil {
			slog.Warn("redis cache unmarshal failed", "key", key, "err", err)
			return false
		}
		return true
	}
	if errors.Is(err, redis.Nil) {
		c.recordSuccess()
		return false
	}
	c.recordFailure(err)
	slog.Warn("redis cache read failed", "key", key, "err", err)
	return false
}

// SetJSONRedisOnly writes a JSON object directly to Redis without storing it in the local fallback cache.
func (c *Client) SetJSONRedisOnly(ctx context.Context, key string, val any, ttl time.Duration) {
	if c == nil || ttl <= 0 || !c.IsAvailable() {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		slog.Warn("redis cache marshal failed", "key", key, "err", err)
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	err = c.RDB.Set(opCtx, key, b, ttl).Err()
	cancel()
	if err != nil {
		c.recordFailure(err)
		slog.Warn("redis cache write failed", "key", key, "err", err)
		return
	}
	c.recordSuccess()
}

// DelRedisOnly deletes keys directly from Redis without touching the local fallback cache.
// Returns true if Redis acknowledged the delete (or no keys were given), false if unavailable or errored.
func (c *Client) DelRedisOnly(ctx context.Context, keys ...string) bool {
	if c == nil || len(keys) == 0 {
		return true
	}
	if !c.IsAvailable() {
		return false
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	err := c.RDB.Del(opCtx, keys...).Err()
	cancel()
	if err != nil {
		c.recordFailure(err)
		slog.Warn("redis del failed", "keys", keys, "err", err)
		return false
	}
	c.recordSuccess()
	return true
}

// AllowFixedWindow checks a fixed-window counter in Redis, transparently falling back
// to an in-memory fixed-window limiter if Redis is disabled or unavailable.
func (c *Client) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	if c == nil {
		return true, nil
	}
	if c.IsAvailable() {
		opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
		windowMS := window.Milliseconds()
		if windowMS < 1 {
			windowMS = 1
		}
		count, err := fixedWindowScript.Run(opCtx, c.RDB, []string{key}, windowMS).Int64()
		cancel()
		if err == nil {
			c.recordSuccess()
			return count <= limit, nil
		}
		c.recordFailure(err)
		slog.Warn("redis rate limiter failed; using in-memory fallback", "key", key, "err", err)
	}

	c.fallbackHits.Add(1)
	return c.limiter.allow(key, limit, window, c.nowFn()), nil
}

func (c *Client) PublishJSON(ctx context.Context, channel string, payload any) error {
	if c == nil || !c.IsAvailable() {
		return errors.New("redis unavailable")
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithTimeout(ctx, c.opts.OpTimeout)
	defer cancel()
	if err := c.RDB.Publish(opCtx, channel, b).Err(); err != nil {
		c.recordFailure(err)
		return err
	}
	c.recordSuccess()
	return nil
}

func (c *Client) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	if c == nil || c.RDB == nil {
		return nil
	}
	return c.RDB.Subscribe(ctx, channels...)
}

func (c *Client) PSubscribe(ctx context.Context, patterns ...string) *redis.PubSub {
	if c == nil || c.RDB == nil {
		return nil
	}
	return c.RDB.PSubscribe(ctx, patterns...)
}
