//go:build integration

package nodeid

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisLeaserIntegration(t *testing.T) {
	addr := os.Getenv("NEOPUSH_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("NEOPUSH_TEST_REDIS_ADDR not set")
	}
	ctx := t.Context()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()

	leaser := NewRedisLeaserWithOptions(rdb, RedisOptions{
		TTL:           5 * time.Second,
		RenewInterval: 500 * time.Millisecond,
	})
	ownerA := "it-owner-a"
	ownerB := "it-owner-b"

	l1, err := leaser.AcquireFixed(ctx, 1020, ownerA)
	if err != nil {
		t.Fatalf("AcquireFixed ownerA: %v", err)
	}
	defer func() { _ = l1.Release(ctx) }()

	if _, err := leaser.AcquireFixed(ctx, 1020, ownerB); !errors.Is(err, ErrNodeIDInUse) {
		t.Fatalf("expected ErrNodeIDInUse, got %v", err)
	}

	l2, err := leaser.AcquireAuto(ctx, ownerB)
	if err != nil {
		t.Fatalf("AcquireAuto ownerB: %v", err)
	}
	defer func() { _ = l2.Release(ctx) }()
	if l2.NodeID == l1.NodeID {
		t.Fatalf("AcquireAuto returned colliding nodeID %d", l2.NodeID)
	}

	l1.StartRenew(ctx, nil)
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("Release l1: %v", err)
	}
	l3, err := leaser.AcquireFixed(ctx, 1020, ownerB)
	if err != nil {
		t.Fatalf("AcquireFixed after release: %v", err)
	}
	_ = l3.Release(ctx)
}
