package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultMaxPendingLag  = 200000
	defaultReclaimMinIdle = 30 * time.Second
	defaultMaxDeliveries  = 5
	defaultTrimInterval   = 15 * time.Second
	lagRefreshInterval    = 500 * time.Millisecond
	lagRefreshPublishes   = 64
)

// RedisStreamOptions configures durability, backpressure, reclamation, and trimming for RedisStreamBus.
type RedisStreamOptions struct {
	Consumer       string
	MaxPendingLag  int64
	ReclaimMinIdle time.Duration
	MaxDeliveries  int64
	TrimInterval   time.Duration
	OnBackpressure func(lane Lane)
	OnDLQ          func(lane Lane)
}

type laneLagState struct {
	lastLen   int64
	checkedAt time.Time
	pubSince  int
}

// RedisStreamBus implements Queue backed by Redis Streams with consumer groups,
// lag-based backpressure, consumer-group-safe XTRIM MINID, periodic XAUTOCLAIM recovery,
// dead-lettering, and dead gateway lane reaping.
type RedisStreamBus struct {
	client         redis.UniversalClient
	consumer       string
	maxPendingLag  int64
	reclaimMinIdle time.Duration
	maxDeliveries  int64
	trimInterval   time.Duration
	onBackpressure func(lane Lane)
	onDLQ          func(lane Lane)

	lagMu    sync.Mutex
	lagCache map[Lane]*laneLagState
}

// NewRedisStreamBus creates a RedisStreamBus using client and consumerName with default options.
func NewRedisStreamBus(client redis.UniversalClient, consumerName string) *RedisStreamBus {
	return NewRedisStreamBusWithOptions(client, RedisStreamOptions{Consumer: consumerName})
}

// NewRedisStreamBusWithOptions creates a RedisStreamBus with explicit backpressure/trim/recovery options.
func NewRedisStreamBusWithOptions(client redis.UniversalClient, opts RedisStreamOptions) *RedisStreamBus {
	consumer := opts.Consumer
	if consumer == "" {
		consumer = fmt.Sprintf("node-%d", time.Now().UnixNano())
	}
	maxLag := opts.MaxPendingLag
	if maxLag == 0 {
		maxLag = defaultMaxPendingLag
	}
	reclaim := opts.ReclaimMinIdle
	if reclaim <= 0 {
		reclaim = defaultReclaimMinIdle
	}
	maxDeliv := opts.MaxDeliveries
	if maxDeliv <= 0 {
		maxDeliv = defaultMaxDeliveries
	}
	trim := opts.TrimInterval
	if trim <= 0 {
		trim = defaultTrimInterval
	}
	return &RedisStreamBus{
		client:         client,
		consumer:       consumer,
		maxPendingLag:  maxLag,
		reclaimMinIdle: reclaim,
		maxDeliveries:  maxDeliv,
		trimInterval:   trim,
		onBackpressure: opts.OnBackpressure,
		onDLQ:          opts.OnDLQ,
		lagCache:       make(map[Lane]*laneLagState),
	}
}

func streamKey(lane Lane) string {
	return "np:bus:" + string(lane)
}

// Ping checks Redis connectivity for readiness probes.
func (r *RedisStreamBus) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *RedisStreamBus) checkBackpressure(ctx context.Context, lane Lane) error {
	if r.maxPendingLag <= 0 {
		return nil
	}
	now := time.Now()
	r.lagMu.Lock()
	st, ok := r.lagCache[lane]
	if !ok {
		st = &laneLagState{}
		r.lagCache[lane] = st
	}
	needRefresh := st.checkedAt.IsZero() || now.Sub(st.checkedAt) >= lagRefreshInterval || st.pubSince >= lagRefreshPublishes
	cachedLen := st.lastLen
	st.pubSince++
	r.lagMu.Unlock()

	if needRefresh {
		n, err := r.client.XLen(ctx, streamKey(lane)).Result()
		if err == nil {
			cachedLen = n
			r.lagMu.Lock()
			st.lastLen = n
			st.checkedAt = now
			st.pubSince = 0
			r.lagMu.Unlock()
		}
	}
	if cachedLen >= r.maxPendingLag {
		if r.onBackpressure != nil {
			r.onBackpressure(lane)
		}
		return fmt.Errorf("%w: lane=%s len=%d limit=%d", ErrBusBackpressure, lane, cachedLen, r.maxPendingLag)
	}
	return nil
}

// Publish appends env to the Redis Stream corresponding to lane without unconditional MAXLEN truncation.
// When the unconsumed stream length reaches MaxPendingLag, Publish returns ErrBusBackpressure.
func (r *RedisStreamBus) Publish(ctx context.Context, lane Lane, env Envelope) error {
	if err := r.checkBackpressure(ctx, lane); err != nil {
		return err
	}
	if env.CreatedAt.IsZero() {
		env.CreatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("bus: marshal envelope: %w", err)
	}
	_, err = r.client.XAdd(ctx, &redis.XAddArgs{
		Stream: streamKey(lane),
		Values: map[string]any{"data": raw},
	}).Result()
	if err != nil {
		return fmt.Errorf("bus: xadd %s: %w", lane, err)
	}
	return nil
}

// Consume reads from the Redis Stream consumer group until ctx is canceled,
// periodically reclaiming idle pending entries via XAUTOCLAIM, safely trimming only
// entries acknowledged by every consumer group (XTRIM MINID), and dead-lettering poison entries.
func (r *RedisStreamBus) Consume(ctx context.Context, lane Lane, group string, handler Handler) error {
	stream := streamKey(lane)
	if group == "" {
		group = "neopush-workers"
	}
	if err := r.client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("bus: create stream group %s: %w", group, err)
	}

	nextReclaim := time.Now().Add(5 * time.Second)
	nextTrim := time.Now().Add(r.trimInterval)
	reclaimStart := "0-0"

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		now := time.Now()
		if !now.Before(nextReclaim) {
			reclaimStart = r.reclaimPending(ctx, lane, stream, group, reclaimStart, handler)
			nextReclaim = now.Add(max(r.reclaimMinIdle/2, 5*time.Second))
		}
		if !now.Before(nextTrim) {
			r.safeTrimStream(ctx, stream)
			nextTrim = now.Add(r.trimInterval)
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
				r.processMessage(ctx, lane, stream, group, msg, handler)
			}
		}
	}
}

func (r *RedisStreamBus) safeTrimStream(ctx context.Context, stream string) {
	groups, err := r.client.XInfoGroups(ctx, stream).Result()
	if err != nil || len(groups) == 0 {
		return
	}
	var safeIDs []string
	for _, g := range groups {
		candidate := g.LastDeliveredID
		if g.Pending > 0 {
			p, pErr := r.client.XPending(ctx, stream, g.Name).Result()
			if pErr != nil {
				return
			}
			if p.Count > 0 && p.Lower != "" {
				candidate = p.Lower
			}
		}
		if candidate == "" || candidate == "0-0" {
			return
		}
		safeIDs = append(safeIDs, candidate)
	}
	minID := minStreamID(safeIDs)
	if minID == "" || minID == "0-0" {
		return
	}
	if err := r.client.XTrimMinIDApprox(ctx, stream, minID, 0).Err(); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "bus xtrim minid failed", "stream", stream, "min_id", minID, "error", err)
	}
}

// compareStreamIDs compares two Redis Stream IDs ("<ms>-<seq>").
// Returns -1 if a < b, 0 if a == b, 1 if a > b.
func compareStreamIDs(a, b string) int {
	aMS, aSeq := parseStreamID(a)
	bMS, bSeq := parseStreamID(b)
	switch {
	case aMS < bMS:
		return -1
	case aMS > bMS:
		return 1
	case aSeq < bSeq:
		return -1
	case aSeq > bSeq:
		return 1
	default:
		return 0
	}
}

func parseStreamID(id string) (ms, seq int64) {
	msStr, seqStr, ok := strings.Cut(id, "-")
	ms, _ = strconv.ParseInt(msStr, 10, 64)
	if ok {
		seq, _ = strconv.ParseInt(seqStr, 10, 64)
	}
	return ms, seq
}

func minStreamID(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	best := ids[0]
	for _, id := range ids[1:] {
		if compareStreamIDs(id, best) < 0 {
			best = id
		}
	}
	return best
}

// ReapDeadGatewayLanes scans np:bus:gw:* streams, identifies dead gateways via isAlive,
// forwards orphaned envelopes to onOrphan, and deletes the dead stream keys.
func (r *RedisStreamBus) ReapDeadGatewayLanes(
	ctx context.Context,
	isAlive func(ctx context.Context, gwID string) (bool, error),
	onOrphan func(ctx context.Context, env Envelope) error,
) (int, error) {
	if isAlive == nil {
		return 0, nil
	}
	const prefix = "np:bus:gw:"
	var cursor uint64
	reaped := 0

	for {
		keys, next, err := r.client.Scan(ctx, cursor, prefix+"*", 64).Result()
		if err != nil {
			return reaped, fmt.Errorf("bus: scan gateway lanes: %w", err)
		}
		for _, key := range keys {
			if strings.HasSuffix(key, ":dlq") {
				continue
			}
			gwID := strings.TrimPrefix(key, prefix)
			if gwID == "" {
				continue
			}
			alive, aErr := isAlive(ctx, gwID)
			if aErr != nil {
				slog.WarnContext(ctx, "bus check gateway alive failed", "gw_id", gwID, "error", aErr)
				continue
			}
			if alive {
				continue
			}
			if err := r.drainAndDeleteStream(ctx, key, onOrphan); err != nil {
				slog.WarnContext(ctx, "bus reap dead gateway lane failed", "stream", key, "error", err)
				continue
			}
			reaped++
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return reaped, nil
}

func (r *RedisStreamBus) drainAndDeleteStream(ctx context.Context, stream string, onOrphan func(ctx context.Context, env Envelope) error) error {
	if onOrphan != nil {
		start := "-"
		for {
			msgs, err := r.client.XRangeN(ctx, stream, start, "+", 100).Result()
			if err != nil {
				return err
			}
			if len(msgs) == 0 {
				break
			}
			for _, msg := range msgs {
				raw, _ := msg.Values["data"].(string)
				var env Envelope
				if err := json.Unmarshal([]byte(raw), &env); err == nil {
					env.ID = msg.ID
					if oErr := onOrphan(ctx, env); oErr != nil {
						slog.WarnContext(ctx, "bus orphan handler failed", "stream", stream, "id", msg.ID, "error", oErr)
					}
				}
			}
			lastID := msgs[len(msgs)-1].ID
			start = "(" + lastID
			if len(msgs) < 100 {
				break
			}
		}
	}
	if err := r.client.Del(ctx, stream).Err(); err != nil {
		return err
	}
	if dlqLen, err := r.client.XLen(ctx, stream+":dlq").Result(); err == nil && dlqLen == 0 {
		_ = r.client.Del(ctx, stream+":dlq").Err()
	}
	return nil
}

func (r *RedisStreamBus) reclaimPending(ctx context.Context, lane Lane, stream, group, start string, handler Handler) string {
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
				r.deadLetter(ctx, lane, stream, group, msg, "max_deliveries_exceeded")
				continue
			}
		}
		r.processMessage(ctx, lane, stream, group, msg, handler)
	}
	if nextStart == "" {
		return "0-0"
	}
	return nextStart
}

func (r *RedisStreamBus) processMessage(ctx context.Context, lane Lane, stream, group string, msg redis.XMessage, handler Handler) {
	raw, _ := msg.Values["data"].(string)
	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		slog.WarnContext(ctx, "bus corrupt stream entry", "id", msg.ID, "error", err)
		r.deadLetter(ctx, lane, stream, group, msg, "corrupt_json")
		return
	}
	env.ID = msg.ID
	if err := handler(ctx, env); err == nil {
		_ = r.client.XAck(ctx, stream, group, msg.ID).Err()
	}
}

func (r *RedisStreamBus) deadLetter(ctx context.Context, lane Lane, stream, group string, msg redis.XMessage, reason string) {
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
	if r.onDLQ != nil {
		r.onDLQ(lane)
	}
	slog.WarnContext(ctx, "bus entry moved to DLQ", "stream", stream, "id", msg.ID, "reason", reason)
}

// Close is a no-op because the Redis client lifecycle is owned by the caller.
func (r *RedisStreamBus) Close() error { return nil }
