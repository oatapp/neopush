package bus

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestMemoryBusLaneIsolation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	b := NewMemoryBus(16)
	defer b.Close()

	gotRT := make(chan Envelope, 1)
	gotBatch := make(chan Envelope, 1)

	var wg sync.WaitGroup
	wg.Go(func() {
		_ = b.Consume(ctx, LaneRealtime, "g1", func(_ context.Context, env Envelope) error {
			gotRT <- env
			return nil
		})
	})
	wg.Go(func() {
		_ = b.Consume(ctx, LaneBatch, "g1", func(_ context.Context, env Envelope) error {
			gotBatch <- env
			return nil
		})
	})

	_ = b.Publish(ctx, LaneRealtime, Envelope{Kind: "online_push", MsgID: 1, Payload: json.RawMessage(`{}`)})
	_ = b.Publish(ctx, LaneBatch, Envelope{Kind: "vendor_push", MsgID: 2, Payload: json.RawMessage(`{}`)})

	select {
	case e := <-gotRT:
		if e.MsgID != 1 {
			t.Fatalf("realtime got MsgID=%d want 1", e.MsgID)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for realtime envelope")
	}

	select {
	case e := <-gotBatch:
		if e.MsgID != 2 {
			t.Fatalf("batch got MsgID=%d want 2", e.MsgID)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for batch envelope")
	}

	cancel()
	wg.Wait()
}

func TestMemoryBusConcurrentCloseNoPanicAndGatewayLane(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if got := GatewayLane("gw-2"); got != Lane("gw:gw-2") {
		t.Fatalf("GatewayLane = %q, want gw:gw-2", got)
	}

	b := NewMemoryBus(8)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for i := range 200 {
				_ = b.Publish(ctx, GatewayLane("gw-2"), Envelope{Kind: "online_push", MsgID: int64(i)})
			}
		})
	}
	time.Sleep(time.Millisecond)
	_ = b.Close()
	wg.Wait()
}
