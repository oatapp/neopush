//go:build integration

package scheduler

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisDelayQueueClaimAckReclaimIntegration(t *testing.T) {
	addr := os.Getenv("NEOPUSH_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("NEOPUSH_TEST_REDIS_ADDR not set")
	}
	ctx := t.Context()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()

	q := NewRedisDelayQueue(rdb, 1)
	readyKey, inflightKey := delayShardKeys(0)
	defer func() { _ = rdb.Del(ctx, readyKey, inflightKey).Err() }()

	now := time.Now().UTC()
	// Enqueue two identical payloads; unique AttemptIDs must prevent deduplication collision.
	for range 2 {
		if err := q.Enqueue(ctx, RetryItem{
			AppID: 1, TaskID: 2, MsgID: 3, DeviceID: "d1", Attempt: 1, Payload: json.RawMessage(`{}`),
		}, now.Add(-time.Second)); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}

	claimed, err := q.ClaimDue(ctx, 0, now, 150*time.Millisecond, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("ClaimDue = (%d, %v), want (2, nil)", len(claimed), err)
	}
	if claimed[0].Item.AttemptID == claimed[1].Item.AttemptID {
		t.Fatalf("expected unique AttemptIDs, got %q", claimed[0].Item.AttemptID)
	}

	// Ack the first; leave the second to expire.
	if err := q.Ack(ctx, 0, claimed[0].Raw); err != nil {
		t.Fatalf("Ack: %v", err)
	}

	// After lease expires, ReclaimExpired returns only the unacked item to ready.
	reclaimed, err := q.ReclaimExpired(ctx, 0, now.Add(300*time.Millisecond), 10)
	if err != nil || reclaimed != 1 {
		t.Fatalf("ReclaimExpired = (%d, %v), want (1, nil)", reclaimed, err)
	}

	popped, err := q.PopDue(ctx, 0, now.Add(400*time.Millisecond), 10)
	if err != nil || len(popped) != 1 || popped[0].AttemptID != claimed[1].Item.AttemptID {
		t.Fatalf("PopDue after reclaim = (%+v, %v)", popped, err)
	}
}
