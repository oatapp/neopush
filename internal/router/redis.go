package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// luaRemoveRouteCAS atomically removes a device field from the user route hash ONLY when conn_id matches.
var luaRemoveRouteCAS = redis.NewScript(`
local raw = redis.call("HGET", KEYS[1], ARGV[1])
if not raw then
  return 0
end
local ok, obj = pcall(cjson.decode, raw)
if not ok or not obj or obj.conn_id ~= ARGV[2] then
  return 0
end
redis.call("HDEL", KEYS[1], ARGV[1])
return 1
`)

// luaMonotonicMax updates a numeric Redis key only if the candidate value exceeds the current value.
var luaMonotonicMax = redis.NewScript(`
local cur = tonumber(redis.call("GET", KEYS[1]) or "0")
local cand = tonumber(ARGV[1])
if cand > cur then
  redis.call("SET", KEYS[1], ARGV[1])
  if tonumber(ARGV[2]) > 0 then
    redis.call("EXPIRE", KEYS[1], tonumber(ARGV[2]))
  end
  return cand
end
return cur
`)

const defaultGWAliveCacheTTL = 2 * time.Second

// RedisRouter implements Router backed by Redis Hashes and Lua CAS scripts,
// with a short positive gateway-liveness cache to avoid redundant EXISTS RTTs on every push.
type RedisRouter struct {
	client       redis.UniversalClient
	gwAliveMu    sync.RWMutex
	gwAliveCache map[string]time.Time
	gwCacheTTL   time.Duration
}

// NewRedisRouter wraps a configured go-redis universal client (standalone, Sentinel, or Cluster).
func NewRedisRouter(client redis.UniversalClient) *RedisRouter {
	return &RedisRouter{
		client:       client,
		gwAliveCache: make(map[string]time.Time),
		gwCacheTTL:   defaultGWAliveCacheTTL,
	}
}

func (r *RedisRouter) isGatewayAliveCached(ctx context.Context, gatewayID string) (bool, error) {
	now := time.Now()
	r.gwAliveMu.RLock()
	exp, ok := r.gwAliveCache[gatewayID]
	r.gwAliveMu.RUnlock()
	if ok && exp.After(now) {
		return true, nil
	}
	alive, err := r.IsGatewayAlive(ctx, gatewayID)
	if err != nil {
		return false, err
	}
	if alive {
		r.gwAliveMu.Lock()
		if len(r.gwAliveCache) > 4096 {
			for k, e := range r.gwAliveCache {
				if !e.After(now) {
					delete(r.gwAliveCache, k)
				}
			}
		}
		r.gwAliveCache[gatewayID] = now.Add(r.gwCacheTTL)
		r.gwAliveMu.Unlock()
	}
	return alive, nil
}

func routeKey(appID int64, userID string) string {
	return fmt.Sprintf("np:route:%d:%s", appID, userID)
}

func gwAliveKey(gwID string) string {
	return "np:gw:alive:" + gwID
}

func deviceAckKey(appID int64, userID, deviceID string) string {
	return fmt.Sprintf("np:ack:%d:%s:%s", appID, userID, deviceID)
}

// SetRoute writes the JSON route entry into np:route:{app:uid} under field deviceID.
func (r *RedisRouter) SetRoute(ctx context.Context, appID int64, userID, deviceID string, route Route) error {
	if route.Timestamp == 0 {
		route.Timestamp = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(route)
	if err != nil {
		return fmt.Errorf("router: marshal route: %w", err)
	}
	if err := r.client.HSet(ctx, routeKey(appID, userID), deviceID, raw).Err(); err != nil {
		return fmt.Errorf("router: hset route: %w", err)
	}
	return nil
}

// RemoveRouteCAS executes the Lua CAS script to prevent a stale disconnect from deleting a newer connection's route.
func (r *RedisRouter) RemoveRouteCAS(ctx context.Context, appID int64, userID, deviceID, expectedConnID string) (bool, error) {
	res, err := luaRemoveRouteCAS.Run(ctx, r.client, []string{routeKey(appID, userID)}, deviceID, expectedConnID).Int()
	if err != nil {
		return false, fmt.Errorf("router: lua cas remove: %w", err)
	}
	return res == 1, nil
}

// GetUserRoutes returns live routes for (appID, userID) and lazily purges entries owned by dead gateways via Lua CAS.
func (r *RedisRouter) GetUserRoutes(ctx context.Context, appID int64, userID string) (map[string]Route, error) {
	rawMap, err := r.client.HGetAll(ctx, routeKey(appID, userID)).Result()
	if err != nil {
		return nil, fmt.Errorf("router: hgetall route: %w", err)
	}
	out := make(map[string]Route, len(rawMap))
	gwCache := make(map[string]bool)

	for devID, val := range rawMap {
		var rt Route
		if err := json.Unmarshal([]byte(val), &rt); err != nil {
			continue
		}
		alive, checked := gwCache[rt.GatewayID]
		if !checked {
			alive, err = r.isGatewayAliveCached(ctx, rt.GatewayID)
			if err != nil {
				return nil, err
			}
			gwCache[rt.GatewayID] = alive
		}
		if !alive {
			_, _ = r.RemoveRouteCAS(ctx, appID, userID, devID, rt.ConnID)
			continue
		}
		out[devID] = rt
	}
	return out, nil
}

// HeartbeatGateway refreshes np:gw:alive:{gw_id} with ttl.
func (r *RedisRouter) HeartbeatGateway(ctx context.Context, gatewayID string, ttl time.Duration) error {
	if err := r.client.Set(ctx, gwAliveKey(gatewayID), time.Now().UnixMilli(), ttl).Err(); err != nil {
		return fmt.Errorf("router: heartbeat gateway: %w", err)
	}
	return nil
}

// IsGatewayAlive checks whether np:gw:alive:{gw_id} exists.
func (r *RedisRouter) IsGatewayAlive(ctx context.Context, gatewayID string) (bool, error) {
	n, err := r.client.Exists(ctx, gwAliveKey(gatewayID)).Result()
	if err != nil {
		return false, fmt.Errorf("router: check gateway alive: %w", err)
	}
	return n > 0, nil
}

// UpdateDeviceAckSeq monotonically advances np:ack:{app:uid}:{device_id} via Lua.
func (r *RedisRouter) UpdateDeviceAckSeq(ctx context.Context, appID int64, userID, deviceID string, seq int64) (int64, error) {
	const ttlSec = 30 * 24 * 3600
	res, err := luaMonotonicMax.Run(ctx, r.client, []string{deviceAckKey(appID, userID, deviceID)}, seq, ttlSec).Int64()
	if err != nil {
		return 0, fmt.Errorf("router: update device ack seq: %w", err)
	}
	return res, nil
}

// GetDeviceAckSeq returns the stored device ACK cursor (0 if absent).
func (r *RedisRouter) GetDeviceAckSeq(ctx context.Context, appID int64, userID, deviceID string) (int64, error) {
	raw, err := r.client.Get(ctx, deviceAckKey(appID, userID, deviceID)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("router: get device ack seq: %w", err)
	}
	seq, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("router: parse ack seq %q: %w", raw, err)
	}
	return seq, nil
}
