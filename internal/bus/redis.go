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

// RedisStreamBus implements Queue backed by Redis Streams with consumer groups and XACK.
type RedisStreamBus struct {
	client   *redis.Client
	consumer string
	maxLen   int64
}

// NewRedisStreamBus creates a RedisStreamBus using client and consumerName.
func NewRedisStreamBus(client *redis.Client, consumerName string) *RedisStreamBus {
	if consumerName == "" {
		consumerName = fmt.Sprintf("node-%d", time.Now().UnixNano())
	}
	return &RedisStreamBus{
		client:   client,
		consumer: consumerName,
		maxLen:   100000,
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

// Consume reads from the Redis Stream consumer group until ctx is canceled.
func (r *RedisStreamBus) Consume(ctx context.Context, lane Lane, group string, handler Handler) error {
	stream := streamKey(lane)
	if group == "" {
		group = "neopush-workers"
	}
	if err := r.client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("bus: create stream group %s: %w", group, err)
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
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
			time.Sleep(200 * time.Millisecond)
			continue
		}
		for _, st := range res {
			for _, msg := range st.Messages {
				raw, _ := msg.Values["data"].(string)
				var env Envelope
				if err := json.Unmarshal([]byte(raw), &env); err != nil {
					slog.WarnContext(ctx, "bus corrupt stream entry", "id", msg.ID, "error", err)
					_ = r.client.XAck(ctx, stream, group, msg.ID).Err()
					continue
				}
				env.ID = msg.ID
				if err := handler(ctx, env); err == nil {
					_ = r.client.XAck(ctx, stream, group, msg.ID).Err()
				}
			}
		}
	}
}

// Close is a no-op because the Redis client lifecycle is owned by the caller.
func (r *RedisStreamBus) Close() error { return nil }
