package router

import (
	"testing"
	"time"
)

func TestMemoryRouterCASAndStaleGatewayCleanup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	now := time.Now()
	rt := NewMemoryRouter()
	rt.nowFunc = func() time.Time { return now }

	_ = rt.HeartbeatGateway(ctx, "gw-1", 10*time.Second)
	_ = rt.SetRoute(ctx, 1, "u1", "dev-1", Route{GatewayID: "gw-1", ConnID: "conn-old", Platform: "web"})

	// Newer connection overwrites route before old disconnect runs.
	_ = rt.SetRoute(ctx, 1, "u1", "dev-1", Route{GatewayID: "gw-1", ConnID: "conn-new", Platform: "web"})

	// Old connection's CAS remove MUST NOT delete conn-new.
	removed, err := rt.RemoveRouteCAS(ctx, 1, "u1", "dev-1", "conn-old")
	if err != nil || removed {
		t.Fatalf("stale RemoveRouteCAS = (%v, %v), want (false, nil)", removed, err)
	}

	routes, err := rt.GetUserRoutes(ctx, 1, "u1")
	if err != nil || len(routes) != 1 || routes["dev-1"].ConnID != "conn-new" {
		t.Fatalf("expected conn-new intact, got %+v, err=%v", routes, err)
	}

	// Expire gw-1 heartbeat -> lazy cleanup removes stale route.
	now = now.Add(15 * time.Second)
	routes, err = rt.GetUserRoutes(ctx, 1, "u1")
	if err != nil || len(routes) != 0 {
		t.Fatalf("expected stale route cleaned after gw expiry, got %+v, err=%v", routes, err)
	}

	// Device ACK cursor must be strictly monotonic.
	v1, _ := rt.UpdateDeviceAckSeq(ctx, 1, "u1", "dev-1", 10)
	v2, _ := rt.UpdateDeviceAckSeq(ctx, 1, "u1", "dev-1", 5)
	v3, _ := rt.UpdateDeviceAckSeq(ctx, 1, "u1", "dev-1", 12)
	if v1 != 10 || v2 != 10 || v3 != 12 {
		t.Fatalf("ack cursor not monotonic: %d, %d, %d", v1, v2, v3)
	}
}
