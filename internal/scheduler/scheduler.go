// Package scheduler executes PostgreSQL-backed scheduled and timezone-aware push tasks,
// runs daily partition maintenance, and manages short-term vendor backoff retries.
package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/storage"
	"github.com/redis/go-redis/v9"
)

// TaskExecutor runs claimed scheduled push tasks and per-timezone task slices.
type TaskExecutor interface {
	ExecuteScheduledTask(ctx context.Context, task storage.PushTask) error
	ExecuteTimezoneRun(ctx context.Context, run storage.TaskTimezoneRun) error
}

// Options configures scheduler polling cadence, worker concurrency, lease recovery,
// partition retention, optional Redis delay-queue retries, and dead-gateway lane reaping.
type Options struct {
	OwnerID                 string
	PollInterval            time.Duration
	ReapInterval            time.Duration
	LeaseDuration           time.Duration
	PartitionInterval       time.Duration
	PartitionAhead          int
	RetentionDays           int
	BatchSize               int
	Workers                 int
	DelayQueue              *RedisDelayQueue
	RetryHandler            func(ctx context.Context, item RetryItem) error
	DelayPollInterval       time.Duration
	DelayLease              time.Duration
	DeadGatewayReaper       func(ctx context.Context) (int, error)
	DeadGatewayReapInterval time.Duration
}

// Scheduler coordinates multi-instance-safe scheduled execution and partition maintenance.
type Scheduler struct {
	opts     Options
	store    storage.Store
	executor TaskExecutor
	nowFunc  func() time.Time

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New creates a Scheduler backed by store and executor.
func New(opts Options, store storage.Store, executor TaskExecutor) *Scheduler {
	if opts.OwnerID == "" {
		opts.OwnerID = "scheduler-1"
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.ReapInterval <= 0 {
		opts.ReapInterval = 30 * time.Second
	}
	if opts.LeaseDuration <= 0 {
		opts.LeaseDuration = 3 * time.Minute
	}
	if opts.PartitionInterval <= 0 {
		opts.PartitionInterval = 6 * time.Hour
	}
	if opts.PartitionAhead <= 0 {
		opts.PartitionAhead = 7
	}
	if opts.RetentionDays <= 0 {
		opts.RetentionDays = 30
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 50
	}
	if opts.Workers <= 0 {
		opts.Workers = 4
	}
	if opts.DelayPollInterval <= 0 {
		opts.DelayPollInterval = time.Second
	}
	if opts.DelayLease <= 0 {
		opts.DelayLease = 30 * time.Second
	}
	if opts.DeadGatewayReapInterval <= 0 {
		opts.DeadGatewayReapInterval = 30 * time.Second
	}
	return &Scheduler{
		opts:     opts,
		store:    store,
		executor: executor,
		nowFunc:  time.Now,
	}
}

// Start launches the task-claiming, lease-reaping, partition-maintenance, and optional
// delay-queue / dead-gateway-reaper background loops.
func (s *Scheduler) Start(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel

	s.wg.Go(func() {
		s.pollLoop(runCtx)
	})
	s.wg.Go(func() {
		s.reapLoop(runCtx)
	})
	s.wg.Go(func() {
		s.partitionLoop(runCtx)
	})
	if s.opts.DelayQueue != nil && s.opts.RetryHandler != nil {
		s.wg.Go(func() {
			s.delayLoop(runCtx)
		})
	}
	if s.opts.DeadGatewayReaper != nil {
		s.wg.Go(func() {
			s.deadGatewayLoop(runCtx)
		})
	}
}

// Shutdown stops all scheduler loops and waits for active tasks to finish.
func (s *Scheduler) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// ReapExpiredOnce re-queues running tasks and timezone runs whose leases have expired.
func (s *Scheduler) ReapExpiredOnce(ctx context.Context) (int, error) {
	return s.store.ReapExpiredTaskLeases(ctx, s.nowFunc().UTC())
}

// TickOnce claims and concurrently executes one batch of due scheduled tasks and timezone runs.
func (s *Scheduler) TickOnce(ctx context.Context) (tasksRun, tzRuns int, err error) {
	now := s.nowFunc().UTC()

	tasks, err := s.store.ClaimDueScheduledTasksWithLease(ctx, now, s.opts.OwnerID, s.opts.LeaseDuration, s.opts.BatchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("scheduler: claim due tasks: %w", err)
	}
	runs, err := s.store.ClaimDueTimezoneRunsWithLease(ctx, now, s.opts.OwnerID, s.opts.LeaseDuration, s.opts.BatchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("scheduler: claim due timezone runs: %w", err)
	}

	sem := make(chan struct{}, s.opts.Workers)
	var batchWG sync.WaitGroup

	for _, t := range tasks {
		task := t
		sem <- struct{}{}
		batchWG.Go(func() {
			defer func() { <-sem }()
			if execErr := s.executor.ExecuteScheduledTask(ctx, task); execErr != nil {
				slog.ErrorContext(ctx, "scheduled task execution failed", "task_id", task.TaskID, "error", execErr)
			}
		})
		tasksRun++
	}

	for _, r := range runs {
		run := r
		sem <- struct{}{}
		batchWG.Go(func() {
			defer func() { <-sem }()
			if execErr := s.executor.ExecuteTimezoneRun(ctx, run); execErr != nil {
				slog.ErrorContext(ctx, "timezone run execution failed", "task_id", run.TaskID, "tz", run.Timezone, "error", execErr)
			}
		})
		tzRuns++
	}

	batchWG.Wait()
	return tasksRun, tzRuns, nil
}

// RunPartitionMaintenance pre-creates future daily partitions, drops expired ones, and checks DEFAULT partition health.
func (s *Scheduler) RunPartitionMaintenance(ctx context.Context) error {
	if err := s.store.EnsurePartitionsAhead(ctx, s.opts.PartitionAhead); err != nil {
		return fmt.Errorf("scheduler: ensure partitions ahead: %w", err)
	}
	dropped, err := s.store.DropExpiredPartitions(ctx, s.opts.RetentionDays)
	if err != nil {
		return fmt.Errorf("scheduler: drop expired partitions: %w", err)
	}
	if dropped > 0 {
		slog.InfoContext(ctx, "dropped expired daily partitions", "count", dropped, "retain_days", s.opts.RetentionDays)
	}
	health, err := s.store.CheckDefaultPartitionsNonEmpty(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: check default partitions: %w", err)
	}
	if health.InboxDefaultNonEmpty || health.LogsDefaultNonEmpty || health.AuditLogsDefaultNonEmpty {
		slog.WarnContext(ctx, "ALERT: default partition is non-empty; manual migration needed",
			"inbox_default_non_empty", health.InboxDefaultNonEmpty,
			"logs_default_non_empty", health.LogsDefaultNonEmpty,
			"audit_logs_default_non_empty", health.AuditLogsDefaultNonEmpty)
	}
	return nil
}

func (s *Scheduler) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, _, err := s.TickOnce(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "scheduler poll tick failed", "error", err)
			}
		}
	}
}

func (s *Scheduler) reapLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.ReapInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reaped, err := s.ReapExpiredOnce(ctx)
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "reap expired task leases failed", "error", err)
			} else if reaped > 0 {
				slog.WarnContext(ctx, "reaped expired task leases back to pending", "count", reaped)
			}
		}
	}
}

func (s *Scheduler) partitionLoop(ctx context.Context) {
	_ = s.RunPartitionMaintenance(ctx)
	ticker := time.NewTicker(s.opts.PartitionInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.RunPartitionMaintenance(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "partition maintenance failed", "error", err)
			}
		}
	}
}

func (s *Scheduler) delayLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.DelayPollInterval)
	defer ticker.Stop()

	shards := s.opts.DelayQueue.Shards()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := s.nowFunc().UTC()
			for shard := range shards {
				if _, err := s.opts.DelayQueue.ReclaimExpired(ctx, shard, now, int64(s.opts.BatchSize)); err != nil && ctx.Err() == nil {
					slog.WarnContext(ctx, "delay queue reclaim failed", "shard", shard, "error", err)
				}
				items, err := s.opts.DelayQueue.ClaimDue(ctx, shard, now, s.opts.DelayLease, int64(s.opts.BatchSize))
				if err != nil {
					if ctx.Err() == nil {
						slog.WarnContext(ctx, "delay queue claim failed", "shard", shard, "error", err)
					}
					continue
				}
				for _, claimed := range items {
					if err := s.opts.RetryHandler(ctx, claimed.Item); err == nil {
						if ackErr := s.opts.DelayQueue.Ack(ctx, claimed.Shard, claimed.Raw); ackErr != nil && ctx.Err() == nil {
							slog.WarnContext(ctx, "delay queue ack failed", "shard", claimed.Shard, "error", ackErr)
						}
					} else if ctx.Err() == nil {
						slog.WarnContext(ctx, "delay retry handler failed; lease will expire for retry", "msg_id", claimed.Item.MsgID, "attempt_id", claimed.Item.AttemptID, "error", err)
					}
				}
			}
		}
	}
}

func (s *Scheduler) deadGatewayLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.DeadGatewayReapInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reaped, err := s.opts.DeadGatewayReaper(ctx)
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "dead gateway lane reaper failed", "error", err)
			} else if reaped > 0 {
				slog.InfoContext(ctx, "reaped dead gateway bus lanes", "count", reaped)
			}
		}
	}
}

// RetryItem represents a short-term delayed vendor retry entry stored in Redis ZSet np:delay:{shard}.
type RetryItem struct {
	AttemptID string          `json:"attempt_id,omitempty"`
	AppID     int64           `json:"app_id"`
	TaskID    int64           `json:"task_id"`
	MsgID     int64           `json:"msg_id"`
	DeviceID  string          `json:"device_id"`
	Attempt   int             `json:"attempt"`
	Payload   json.RawMessage `json:"payload"`
}

// ClaimedRetryItem pairs a decoded RetryItem with its raw ZSet member for Ack.
type ClaimedRetryItem struct {
	Item  RetryItem
	Raw   string
	Shard int
}

// All multi-key Lua scripts operate on hash-tagged keys np:delay:{shard} and np:delay:{shard}:inflight
// so they remain Redis Cluster slot-safe.
var luaDelayClaim = redis.NewScript(`
local ready = KEYS[1]
local inflight = KEYS[2]
local nowMS = ARGV[1]
local leaseUntilMS = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local items = redis.call("ZRANGEBYSCORE", ready, "-inf", nowMS, "LIMIT", 0, limit)
for _, member in ipairs(items) do
  redis.call("ZREM", ready, member)
  redis.call("ZADD", inflight, leaseUntilMS, member)
end
return items
`)

var luaDelayReclaim = redis.NewScript(`
local ready = KEYS[1]
local inflight = KEYS[2]
local nowMS = ARGV[1]
local limit = tonumber(ARGV[2])
local items = redis.call("ZRANGEBYSCORE", inflight, "-inf", nowMS, "LIMIT", 0, limit)
for _, member in ipairs(items) do
  redis.call("ZREM", inflight, member)
  redis.call("ZADD", ready, tonumber(nowMS), member)
end
return #items
`)

var luaDelayPopAtomic = redis.NewScript(`
local ready = KEYS[1]
local nowMS = ARGV[1]
local limit = tonumber(ARGV[2])
local items = redis.call("ZRANGEBYSCORE", ready, "-inf", nowMS, "LIMIT", 0, limit)
for _, member in ipairs(items) do
  redis.call("ZREM", ready, member)
end
return items
`)

// RedisDelayQueue stores short-term vendor backoff retries in Cluster-safe Redis ZSet shards
// with atomic lease-based ClaimDue / Ack / ReclaimExpired recovery.
type RedisDelayQueue struct {
	client redis.UniversalClient
	shards int
}

// NewRedisDelayQueue creates a RedisDelayQueue with shardCount ZSet shards.
func NewRedisDelayQueue(client redis.UniversalClient, shardCount int) *RedisDelayQueue {
	if shardCount <= 0 {
		shardCount = 8
	}
	return &RedisDelayQueue{client: client, shards: shardCount}
}

// Shards returns the number of delay queue shards.
func (q *RedisDelayQueue) Shards() int {
	return q.shards
}

func delayShardKeys(shard int) (ready, inflight string) {
	tag := "{" + strconv.Itoa(shard) + "}"
	return "np:delay:" + tag, "np:delay:" + tag + ":inflight"
}

func (q *RedisDelayQueue) shardIndex(id int64) int {
	idx := int(id % int64(q.shards))
	if idx < 0 {
		idx = -idx
	}
	return idx
}

func newAttemptID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Enqueue adds item to its shard ZSet scheduled for fireAt, assigning a unique AttemptID if empty.
func (q *RedisDelayQueue) Enqueue(ctx context.Context, item RetryItem, fireAt time.Time) error {
	if item.AttemptID == "" {
		item.AttemptID = newAttemptID()
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("scheduler: marshal retry item: %w", err)
	}
	readyKey, _ := delayShardKeys(q.shardIndex(item.MsgID))
	return q.client.ZAdd(ctx, readyKey, redis.Z{
		Score:  float64(fireAt.UnixMilli()),
		Member: string(raw),
	}).Err()
}

// ClaimDue atomically moves up to limit due items from the ready ZSet into the inflight ZSet with lease.
func (q *RedisDelayQueue) ClaimDue(ctx context.Context, shard int, now time.Time, lease time.Duration, limit int64) ([]ClaimedRetryItem, error) {
	if lease <= 0 {
		lease = 30 * time.Second
	}
	if limit <= 0 {
		limit = 50
	}
	idx := shard % q.shards
	if idx < 0 {
		idx = -idx
	}
	readyKey, inflightKey := delayShardKeys(idx)
	raws, err := luaDelayClaim.Run(ctx, q.client, []string{readyKey, inflightKey},
		now.UnixMilli(), now.Add(lease).UnixMilli(), limit).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("scheduler: claim due shard %d: %w", idx, err)
	}
	out := make([]ClaimedRetryItem, 0, len(raws))
	for _, raw := range raws {
		var item RetryItem
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			_ = q.Ack(ctx, idx, raw)
			continue
		}
		out = append(out, ClaimedRetryItem{Item: item, Raw: raw, Shard: idx})
	}
	return out, nil
}

// Ack removes a processed raw retry member from the shard's inflight ZSet.
func (q *RedisDelayQueue) Ack(ctx context.Context, shard int, raw string) error {
	idx := shard % q.shards
	if idx < 0 {
		idx = -idx
	}
	_, inflightKey := delayShardKeys(idx)
	return q.client.ZRem(ctx, inflightKey, raw).Err()
}

// ReclaimExpired atomically returns expired inflight entries back to the ready ZSet.
func (q *RedisDelayQueue) ReclaimExpired(ctx context.Context, shard int, now time.Time, limit int64) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	idx := shard % q.shards
	if idx < 0 {
		idx = -idx
	}
	readyKey, inflightKey := delayShardKeys(idx)
	n, err := luaDelayReclaim.Run(ctx, q.client, []string{readyKey, inflightKey}, now.UnixMilli(), limit).Int()
	if err != nil {
		return 0, fmt.Errorf("scheduler: reclaim expired shard %d: %w", idx, err)
	}
	return n, nil
}

// PopDue atomically pops up to limit due retry items from shard using a single Lua script.
func (q *RedisDelayQueue) PopDue(ctx context.Context, shard int, now time.Time, limit int64) ([]RetryItem, error) {
	if limit <= 0 {
		limit = 50
	}
	idx := shard % q.shards
	if idx < 0 {
		idx = -idx
	}
	readyKey, _ := delayShardKeys(idx)
	raws, err := luaDelayPopAtomic.Run(ctx, q.client, []string{readyKey}, now.UnixMilli(), limit).StringSlice()
	if err != nil {
		return nil, err
	}
	out := make([]RetryItem, 0, len(raws))
	for _, raw := range raws {
		var item RetryItem
		if err := json.Unmarshal([]byte(raw), &item); err == nil {
			out = append(out, item)
		}
	}
	return out, nil
}
