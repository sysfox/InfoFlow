package redisx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

type Client struct {
	RDB *redis.Client
}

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
	return &Client{RDB: rdb}, nil
}

func (c *Client) Close() error {
	if c == nil || c.RDB == nil {
		return nil
	}
	return c.RDB.Close()
}

func (c *Client) Ping(ctx context.Context) error {
	return c.RDB.Ping(ctx).Err()
}

// GetJSON reads a cached JSON object. Returns false on cache miss or transient Redis errors.
func (c *Client) GetJSON(ctx context.Context, key string, dst any) bool {
	val, err := c.RDB.Get(ctx, key).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.Warn("redis cache read failed", "key", key, "err", err)
		}
		return false
	}
	if err := json.Unmarshal([]byte(val), dst); err != nil {
		slog.Warn("redis cache unmarshal failed", "key", key, "err", err)
		return false
	}
	return true
}

func (c *Client) SetJSON(ctx context.Context, key string, val any, ttl time.Duration) {
	b, err := json.Marshal(val)
	if err != nil {
		slog.Warn("redis cache marshal failed", "key", key, "err", err)
		return
	}
	if err := c.RDB.Set(ctx, key, b, ttl).Err(); err != nil {
		slog.Warn("redis cache write failed", "key", key, "err", err)
	}
}

func (c *Client) Del(ctx context.Context, keys ...string) {
	if len(keys) == 0 {
		return
	}
	if err := c.RDB.Del(ctx, keys...).Err(); err != nil {
		slog.Warn("redis del failed", "keys", keys, "err", err)
	}
}

// AllowFixedWindow checks a fixed-window counter in Redis.
// Returns (allowed, err). Callers decide how to handle Redis outages.
func (c *Client) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	pipe := c.RDB.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return incr.Val() <= limit, nil
}

func (c *Client) PublishJSON(ctx context.Context, channel string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.RDB.Publish(ctx, channel, b).Err()
}

func (c *Client) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	return c.RDB.Subscribe(ctx, channels...)
}
