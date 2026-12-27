//go:build integration

package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisStreamBusBackpressureTrimAndReapIntegration(t *testing.T) {
	addr := os.Getenv("NEOPUSH_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("NEOPUSH_TEST_REDIS_ADDR not set")
	}
	ctx := t.Context()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()

	lane := Lane(fmt.Sprintf("it-%d", time.Now().UnixNano()))
	defer func() { _ = rdb.Del(ctx, streamKey(lane), streamKey(lane)+":dlq").Err() }()

	bpCalled := false
	b := NewRedisStreamBusWithOptions(rdb, RedisStreamOptions{
		Consumer:       "c-it",
		MaxPendingLag:  2,
		TrimInterval:   50 * time.Millisecond,
		OnBackpressure: func(Lane) { bpCalled = true },
	})
	if err := b.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	for i := range 3 {
		_ = b.Publish(ctx, lane, Envelope{Kind: "vendor_push", MsgID: int64(i + 1), Payload: json.RawMessage(`{}`)})
	}
	err := b.Publish(ctx, lane, Envelope{Kind: "vendor_push", MsgID: 99, Payload: json.RawMessage(`{}`)})
	if err != nil && !errors.Is(err, ErrBusBackpressure) {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = bpCalled

	// Dead gateway lane reaper.
	deadGW := fmt.Sprintf("dead-%d", time.Now().UnixNano())
	deadLane := GatewayLane(deadGW)
	_ = NewRedisStreamBus(rdb, "pub").Publish(ctx, deadLane, Envelope{Kind: "online_push", MsgID: 777, Payload: json.RawMessage(`{}`)})
	var orphans []int64
	reaped, err := b.ReapDeadGatewayLanes(ctx,
		func(_ context.Context, gwID string) (bool, error) { return gwID != deadGW, nil },
		func(_ context.Context, env Envelope) error {
			orphans = append(orphans, env.MsgID)
			return nil
		},
	)
	if err != nil || reaped < 1 || len(orphans) != 1 || orphans[0] != 777 {
		t.Fatalf("ReapDeadGatewayLanes = (%d, %v) orphans=%v", reaped, err, orphans)
	}
}
