package server

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// QPSLimiter enforces per-application API request rate limits (apps.qps_limit).
type QPSLimiter interface {
	Allow(ctx context.Context, appID int64, qpsLimit int) (bool, error)
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// MemoryQPSLimiter enforces per-app QPS token buckets in process memory.
type MemoryQPSLimiter struct {
	mu      sync.Mutex
	buckets map[int64]*tokenBucket
}

// NewMemoryQPSLimiter creates an in-memory per-app QPS limiter.
func NewMemoryQPSLimiter() *MemoryQPSLimiter {
	return &MemoryQPSLimiter{
		buckets: make(map[int64]*tokenBucket),
	}
}

// Allow consumes one request token for appID at rate qpsLimit requests/sec.
func (m *MemoryQPSLimiter) Allow(_ context.Context, appID int64, qpsLimit int) (bool, error) {
	if qpsLimit <= 0 {
		return true, nil
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	b, ok := m.buckets[appID]
	if !ok {
		m.buckets[appID] = &tokenBucket{tokens: float64(qpsLimit) - 1, last: now}
		return true, nil
	}
	elapsed := now.Sub(b.last).Seconds()
	b.last = now
	b.tokens = min(float64(qpsLimit), b.tokens+elapsed*float64(qpsLimit))
	if b.tokens < 1 {
		return false, nil
	}
	b.tokens--
	return true, nil
}

var luaQPSIncr = redis.NewScript(`
local cur = redis.call("INCR", KEYS[1])
if cur == 1 then
  redis.call("EXPIRE", KEYS[1], 2)
end
return cur
`)

// RedisQPSLimiter enforces distributed per-app QPS limits across multiple replicas via atomic Redis Lua INCR+EXPIRE.
type RedisQPSLimiter struct {
	client redis.UniversalClient
}

// NewRedisQPSLimiter creates a Redis-backed QPSLimiter (standalone, Sentinel, or Cluster).
func NewRedisQPSLimiter(client redis.UniversalClient) *RedisQPSLimiter {
	return &RedisQPSLimiter{client: client}
}

// Allow increments the current 1-second window counter for appID in Redis and checks qpsLimit.
func (r *RedisQPSLimiter) Allow(ctx context.Context, appID int64, qpsLimit int) (bool, error) {
	if qpsLimit <= 0 {
		return true, nil
	}
	key := fmt.Sprintf("np:qps:%d:%d", appID, time.Now().Unix())
	cur, err := luaQPSIncr.Run(ctx, r.client, []string{key}).Int64()
	if err != nil {
		return false, fmt.Errorf("server: redis qps limit: %w", err)
	}
	return int(cur) <= qpsLimit, nil
}
