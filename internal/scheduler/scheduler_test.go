package scheduler

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/oatapp/neopush/internal/storage"
)

type recordingExecutor struct {
	mu       sync.Mutex
	tasks    []int64
	tzSlices []string
	store    storage.Store
}

func (r *recordingExecutor) ExecuteScheduledTask(ctx context.Context, task storage.PushTask) error {
	r.mu.Lock()
	r.tasks = append(r.tasks, task.TaskID)
	r.mu.Unlock()
	_, _ = r.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskCompleted)
	return nil
}

func (r *recordingExecutor) ExecuteTimezoneRun(ctx context.Context, run storage.TaskTimezoneRun) error {
	r.mu.Lock()
	r.tzSlices = append(r.tzSlices, run.Timezone)
	r.mu.Unlock()
	_, _ = r.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunCompleted)
	return nil
}

func TestSchedulerMultiInstanceNoDuplicateAndTimezoneSlices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := storage.NewMemoryStore()
	now := time.Now().UTC()
	due := now.Add(-time.Second)
	future := now.Add(time.Hour)

	_, _ = st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 1001, AppID: 1, TargetType: "user", TargetExpr: json.RawMessage(`["u1"]`),
		Payload: json.RawMessage(`{"title":"sched"}`), ScheduleAt: &due, Status: storage.TaskPending,
	})
	_, _ = st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 1002, AppID: 1, TargetType: "broadcast", TargetExpr: json.RawMessage(`"*"`),
		Payload: json.RawMessage(`{"title":"tz"}`), ScheduleAt: &due, RespectTimezone: true, Status: storage.TaskPending,
	})
	_ = st.CreateTaskTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: 1002, AppID: 1, Timezone: "Asia/Tokyo", FireAt: due})
	_ = st.CreateTaskTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: 1002, AppID: 1, Timezone: "America/New_York", FireAt: future})

	exec := &recordingExecutor{store: st}
	s1 := New(Options{BatchSize: 10}, st, exec)
	s2 := New(Options{BatchSize: 10}, st, exec)

	// Two scheduler instances ticking concurrently must execute task 1001 and Asia/Tokyo slice exactly once.
	var wg sync.WaitGroup
	wg.Go(func() { _, _, _ = s1.TickOnce(ctx) })
	wg.Go(func() { _, _, _ = s2.TickOnce(ctx) })
	wg.Wait()

	if len(exec.tasks) != 1 || exec.tasks[0] != 1001 {
		t.Fatalf("expected task 1001 executed once, got %v", exec.tasks)
	}
	if len(exec.tzSlices) != 1 || exec.tzSlices[0] != "Asia/Tokyo" {
		t.Fatalf("expected only Asia/Tokyo executed, got %v", exec.tzSlices)
	}

	// Verify America/New_York remains pending (partial timezone progress).
	rem, _ := st.CountRemainingTimezoneRuns(ctx, 1002)
	if rem != 1 {
		t.Fatalf("expected 1 remaining timezone slice, got %d", rem)
	}
}

func TestSchedulerLeaseExpirationRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := storage.NewMemoryStore()
	now := time.Now().UTC()
	due := now.Add(-time.Minute)

	_, _ = st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 2001, AppID: 1, TargetType: "broadcast", TargetExpr: json.RawMessage(`"*"`),
		Payload: json.RawMessage(`{"title":"crash-recover"}`), ScheduleAt: &due, Status: storage.TaskPending,
	})

	// Simulate worker-1 claiming the task with a short lease and then crashing without completing it.
	claimed, err := st.ClaimDueScheduledTasksWithLease(ctx, now, "worker-1", 10*time.Second, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim failed: %+v err=%v", claimed, err)
	}
	_ = st.UpdateTaskCursor(ctx, 2001, "dev-500", now.Add(10*time.Second))

	// After lease expires, ReapExpiredOnce resets task to pending while preserving cursor_last_id.
	exec := &recordingExecutor{store: st}
	sched := New(Options{OwnerID: "worker-2", BatchSize: 10}, st, exec)
	sched.nowFunc = func() time.Time { return now.Add(20 * time.Second) }

	reaped, err := sched.ReapExpiredOnce(ctx)
	if err != nil || reaped != 1 {
		t.Fatalf("ReapExpiredOnce = (%d, %v), want (1, nil)", reaped, err)
	}

	taskAfterReap, _ := st.GetPushTask(ctx, 1, 2001)
	if taskAfterReap.Status != storage.TaskPending || taskAfterReap.CursorLastID != "dev-500" {
		t.Fatalf("expected pending task preserving cursor dev-500, got %+v", taskAfterReap)
	}

	// Worker-2 can now claim and finish it.
	if n, _, err := sched.TickOnce(ctx); err != nil || n != 1 {
		t.Fatalf("TickOnce after reap = (%d, %v), want (1, nil)", n, err)
	}
}

func TestDelayQueueClusterSafeKeysAndAttemptID(t *testing.T) {
	t.Parallel()

	ready, inflight := delayShardKeys(3)
	if ready != "np:delay:{3}" || inflight != "np:delay:{3}:inflight" {
		t.Fatalf("unexpected shard keys: ready=%q inflight=%q", ready, inflight)
	}
	id1 := newAttemptID()
	id2 := newAttemptID()
	if id1 == "" || id2 == "" || id1 == id2 {
		t.Fatalf("expected distinct non-empty attempt IDs, got %q and %q", id1, id2)
	}
}
