//go:build integration

package router

import (
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisRouterLuaCASIntegration(t *testing.T) {
	addr := os.Getenv("NEOPUSH_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("NEOPUSH_TEST_REDIS_ADDR not set")
	}
	ctx := t.Context()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()

	rt := NewRedisRouter(rdb)
	appID := time.Now().UnixNano()

	if err := rt.HeartbeatGateway(ctx, "gw-it", 30*time.Second); err != nil {
		t.Fatalf("HeartbeatGateway failed: %v", err)
	}
	if err := rt.SetRoute(ctx, appID, "u1", "dev-1", Route{GatewayID: "gw-it", ConnID: "c1", Platform: "web"}); err != nil {
		t.Fatalf("SetRoute c1 failed: %v", err)
	}
	if err := rt.SetRoute(ctx, appID, "u1", "dev-1", Route{GatewayID: "gw-it", ConnID: "c2", Platform: "web"}); err != nil {
		t.Fatalf("SetRoute c2 failed: %v", err)
	}

	// Stale c1 must NOT remove c2.
	removed, err := rt.RemoveRouteCAS(ctx, appID, "u1", "dev-1", "c1")
	if err != nil || removed {
		t.Fatalf("stale RemoveRouteCAS = (%v, %v), want (false, nil)", removed, err)
	}
	// Matching c2 MUST remove c2.
	removed, err = rt.RemoveRouteCAS(ctx, appID, "u1", "dev-1", "c2")
	if err != nil || !removed {
		t.Fatalf("matching RemoveRouteCAS = (%v, %v), want (true, nil)", removed, err)
	}

	seq, err := rt.UpdateDeviceAckSeq(ctx, appID, "u1", "dev-1", 42)
	if err != nil || seq != 42 {
		t.Fatalf("UpdateDeviceAckSeq = (%d, %v), want (42, nil)", seq, err)
	}
	seq2, err := rt.UpdateDeviceAckSeq(ctx, appID, "u1", "dev-1", 10)
	if err != nil || seq2 != 42 {
		t.Fatalf("UpdateDeviceAckSeq lower = (%d, %v), want (42, nil)", seq2, err)
	}
}
