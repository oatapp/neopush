package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisStreamBus implements Queue backed by Redis Streams with consumer groups,
// XACK, periodic XAUTOCLAIM recovery for crashed/failed entries, and DLQ dead-lettering.
type RedisStreamBus struct {
	client         *redis.Client
	consumer       string
	maxLen         int64
	reclaimMinIdle time.Duration
	maxDeliveries  int64
}

// NewRedisStreamBus creates a RedisStreamBus using client and consumerName.
func NewRedisStreamBus(client *redis.Client, consumerName string) *RedisStreamBus {
	if consumerName == "" {
		consumerName = fmt.Sprintf("node-%d", time.Now().UnixNano())
	}
	return &RedisStreamBus{
		client:         client,
		consumer:       consumerName,
		maxLen:         100000,
		reclaimMinIdle: 30 * time.Second,
		maxDeliveries:  5,
	}
}

func streamKey(lane Lane) string {
	return "np:bus:" + string(lane)
}

// Publish appends env to the Redis Stream corresponding to lane.
func (r *RedisStreamBus) Publish(ctx context.Context, lane Lane, env Envelope) error {
	if env.CreatedAt.IsZero() {
		env.CreatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("bus: marshal envelope: %w", err)
	}
	_, err = r.client.XAdd(ctx, &redis.XAddArgs{
		Stream: streamKey(lane),
		MaxLen: r.maxLen,
		Approx: true,
		Values: map[string]any{"data": raw},
	}).Result()
	if err != nil {
		return fmt.Errorf("bus: xadd %s: %w", lane, err)
	}
	return nil
}

// Consume reads from the Redis Stream consumer group until ctx is canceled,
// periodically reclaiming idle pending entries (PEL) via XAUTOCLAIM and dead-lettering poison entries.
func (r *RedisStreamBus) Consume(ctx context.Context, lane Lane, group string, handler Handler) error {
	stream := streamKey(lane)
	if group == "" {
		group = "neopush-workers"
	}
	if err := r.client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("bus: create stream group %s: %w", group, err)
	}

	nextReclaim := time.Now().Add(5 * time.Second)
	reclaimStart := "0-0"

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Periodically reclaim idle pending entries from failed/crashed workers.
		if !time.Now().Before(nextReclaim) {
			reclaimStart = r.reclaimPending(ctx, stream, group, reclaimStart, handler)
			nextReclaim = time.Now().Add(max(r.reclaimMinIdle/2, 5*time.Second))
		}

		res, err := r.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    group,
			Consumer: r.consumer,
			Streams:  []string{stream, ">"},
			Count:    32,
			Block:    500 * time.Millisecond,
		}).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.WarnContext(ctx, "bus xreadgroup error", "stream", stream, "error", err)
			timer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		for _, st := range res {
			for _, msg := range st.Messages {
				r.processMessage(ctx, stream, group, msg, handler)
			}
		}
	}
}

func (r *RedisStreamBus) reclaimPending(ctx context.Context, stream, group, start string, handler Handler) string {
	msgs, nextStart, err := r.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream:   stream,
		Group:    group,
		Consumer: r.consumer,
		MinIdle:  r.reclaimMinIdle,
		Start:    start,
		Count:    32,
	}).Result()
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "bus xautoclaim failed", "stream", stream, "error", err)
		}
		return "0-0"
	}
	for _, msg := range msgs {
		if r.maxDeliveries > 0 {
			pending, pErr := r.client.XPendingExt(ctx, &redis.XPendingExtArgs{
				Stream: stream,
				Group:  group,
				Start:  msg.ID,
				End:    msg.ID,
				Count:  1,
			}).Result()
			if pErr == nil && len(pending) == 1 && pending[0].RetryCount > r.maxDeliveries {
				r.deadLetter(ctx, stream, group, msg, "max_deliveries_exceeded")
				continue
			}
		}
		r.processMessage(ctx, stream, group, msg, handler)
	}
	if nextStart == "" {
		return "0-0"
	}
	return nextStart
}

func (r *RedisStreamBus) processMessage(ctx context.Context, stream, group string, msg redis.XMessage, handler Handler) {
	raw, _ := msg.Values["data"].(string)
	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		slog.WarnContext(ctx, "bus corrupt stream entry", "id", msg.ID, "error", err)
		r.deadLetter(ctx, stream, group, msg, "corrupt_json")
		return
	}
	env.ID = msg.ID
	if err := handler(ctx, env); err == nil {
		_ = r.client.XAck(ctx, stream, group, msg.ID).Err()
	}
}

func (r *RedisStreamBus) deadLetter(ctx context.Context, stream, group string, msg redis.XMessage, reason string) {
	raw, _ := msg.Values["data"].(string)
	_ = r.client.XAdd(ctx, &redis.XAddArgs{
		Stream: stream + ":dlq",
		MaxLen: 10000,
		Approx: true,
		Values: map[string]any{
			"orig_id": msg.ID,
			"reason":  reason,
			"data":    raw,
		},
	}).Err()
	_ = r.client.XAck(ctx, stream, group, msg.ID).Err()
	slog.WarnContext(ctx, "bus entry moved to DLQ", "stream", stream, "id", msg.ID, "reason", reason)
}

// Close is a no-op because the Redis client lifecycle is owned by the caller.
func (r *RedisStreamBus) Close() error { return nil }
