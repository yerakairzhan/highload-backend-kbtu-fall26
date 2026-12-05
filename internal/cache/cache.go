// Package cache is the Redis cache in front of PostgreSQL (cache-aside). It is
// an optimisation, never a dependency: any Redis error is a cache miss, so a
// dead Redis makes reads slower, not broken.
package cache

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync/atomic"
	"time"

	"sis4/internal/common/config"
	"sis4/internal/common/resilience"

	"github.com/redis/go-redis/v9"
	"github.com/sony/gobreaker/v2"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
)

var (
	client  *redis.Client
	timeout time.Duration
	breaker *gobreaker.CircuitBreaker[any]
	flights singleflight.Group

	Hits, Misses, Errors atomic.Int64
)

// Connect only configures the client: Redis may be down at start-up and the
// service must still come up.
func Connect(cfg config.CacheConfig) {
	client = redis.NewClient(&redis.Options{
		Addr:        cfg.Addr,
		DialTimeout: cfg.Timeout, ReadTimeout: cfg.Timeout, WriteTimeout: cfg.Timeout,
		MaxRetries: -1, // the breaker and the database fallback handle failures
	})
	timeout = cfg.Timeout
	breaker = resilience.NewBreaker("redis")
}

func Enabled() bool { return client != nil }

// BreakerState is "closed" (healthy), "open" (Redis skipped) or "half-open".
func BreakerState() string {
	if client == nil {
		return "disabled"
	}
	return breaker.State().String()
}

// do runs one Redis command under the breaker and a deadline of its own, so
// a slow Redis cannot use up the request's time budget.
func do(ctx context.Context, fn func(ctx context.Context) (any, error)) (any, error) {
	return breaker.Execute(func() (any, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		v, err := fn(ctx)
		if errors.Is(err, redis.Nil) { // a miss is an answer, not a failure
			return nil, nil
		}
		return v, err
	})
}

// Fetch returns the cached message under key, or calls load, caches its
// result for ttl and returns it. Concurrent misses on one key share a single
// load, so an expired hot key does not send a burst of identical queries to
// the database. Errors from load (such as "not found") are not cached.
func Fetch[T proto.Message](ctx context.Context, key string, ttl time.Duration, empty func() T, load func(ctx context.Context) (T, error)) (T, error) {
	if client == nil {
		return load(ctx)
	}
	raw, err := do(ctx, func(ctx context.Context) (any, error) { return client.Get(ctx, key).Bytes() })
	if b, ok := raw.([]byte); ok && err == nil {
		msg := empty()
		if proto.Unmarshal(b, msg) == nil {
			Hits.Add(1)
			return msg, nil
		}
	}
	if err != nil {
		Errors.Add(1)
	} else {
		Misses.Add(1)
	}
	v, err, _ := flights.Do(key, func() (any, error) {
		msg, err := load(ctx)
		if err != nil {
			return nil, err
		}
		if b, err := proto.Marshal(msg); err == nil {
			// +-10 % jitter: keys written together do not expire together.
			jittered := ttl + time.Duration((rand.Float64()-0.5)*0.2*float64(ttl))
			_, _ = do(ctx, func(ctx context.Context) (any, error) { return nil, client.Set(ctx, key, b, jittered).Err() })
		}
		return msg, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	// Callers sharing one load get the same message; they only read it.
	return v.(T), nil
}

// Delete invalidates keys after a write. If it fails, the TTL still bounds
// how long the stale value lives.
func Delete(ctx context.Context, keys ...string) {
	if client == nil || len(keys) == 0 {
		return
	}
	// The request may already be cancelled; the invalidation must still go out.
	ctx = context.WithoutCancel(ctx)
	_, _ = do(ctx, func(ctx context.Context) (any, error) { return nil, client.Del(ctx, keys...).Err() })
}
