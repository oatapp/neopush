// Package scheduler executes PostgreSQL-backed scheduled and timezone-aware push tasks,
// runs daily partition maintenance, and manages short-term vendor backoff retries.
package scheduler

import (
	"context"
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

// Options configures scheduler polling cadence, worker concurrency, lease recovery, and partition retention settings.
type Options struct {
	OwnerID           string
	PollInterval      time.Duration
	ReapInterval      time.Duration
	LeaseDuration     time.Duration
	PartitionInterval time.Duration
	PartitionAhead    int
	RetentionDays     int
	BatchSize         int
	Workers           int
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
	return &Scheduler{
		opts:     opts,
		store:    store,
		executor: executor,
		nowFunc:  time.Now,
	}
}

// Start launches the task-claiming, lease-reaping, and partition-maintenance background loops.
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
	if health.InboxDefaultNonEmpty || health.LogsDefaultNonEmpty {
		slog.WarnContext(ctx, "ALERT: default partition is non-empty; manual migration needed",
			"inbox_default_non_empty", health.InboxDefaultNonEmpty,
			"logs_default_non_empty", health.LogsDefaultNonEmpty)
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

// RetryItem represents a short-term delayed vendor retry entry stored in Redis ZSet np:delay:{shard}.
type RetryItem struct {
	AppID    int64           `json:"app_id"`
	TaskID   int64           `json:"task_id"`
	MsgID    int64           `json:"msg_id"`
	DeviceID string          `json:"device_id"`
	Attempt  int             `json:"attempt"`
	Payload  json.RawMessage `json:"payload"`
}

// RedisDelayQueue stores short-term vendor backoff retries in Redis ZSet shards.
type RedisDelayQueue struct {
	client *redis.Client
	shards int
}

// NewRedisDelayQueue creates a RedisDelayQueue with shardCount ZSet keys.
func NewRedisDelayQueue(client *redis.Client, shardCount int) *RedisDelayQueue {
	if shardCount <= 0 {
		shardCount = 8
	}
	return &RedisDelayQueue{client: client, shards: shardCount}
}

func (q *RedisDelayQueue) shardKey(id int64) string {
	idx := id % int64(q.shards)
	if idx < 0 {
		idx = -idx
	}
	return "np:delay:" + strconv.FormatInt(idx, 10)
}

// Enqueue adds item to the ZSet scheduled for fireAt.
func (q *RedisDelayQueue) Enqueue(ctx context.Context, item RetryItem, fireAt time.Time) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("scheduler: marshal retry item: %w", err)
	}
	return q.client.ZAdd(ctx, q.shardKey(item.MsgID), redis.Z{
		Score:  float64(fireAt.UnixMilli()),
		Member: string(raw),
	}).Err()
}

// PopDue atomically pops up to limit due retry items from shard using ZRANGEBYSCORE + ZREM.
func (q *RedisDelayQueue) PopDue(ctx context.Context, shard int, now time.Time, limit int64) ([]RetryItem, error) {
	key := "np:delay:" + strconv.Itoa(shard%q.shards)
	raws, err := q.client.ZRangeByScore(ctx, key, &redis.ZRangeBy{
		Min:   "-inf",
		Max:   strconv.FormatInt(now.UnixMilli(), 10),
		Count: limit,
	}).Result()
	if err != nil {
		return nil, err
	}
	var out []RetryItem
	for _, raw := range raws {
		n, err := q.client.ZRem(ctx, key, raw).Result()
		if err != nil || n == 0 {
			continue
		}
		var item RetryItem
		if err := json.Unmarshal([]byte(raw), &item); err == nil {
			out = append(out, item)
		}
	}
	return out, nil
}
