package storage

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestMemoryStoreDevicesTokenUniquenessAndAccountSwitch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := NewMemoryStore()

	if _, err := st.CreateApp(ctx, App{AppID: 1, AppKey: "k1", AppSecretEnc: []byte("v1:enc"), Name: "Demo"}); err != nil {
		t.Fatalf("CreateApp failed: %v", err)
	}

	// Register device A with push token T1.
	if _, err := st.RegisterDevice(ctx, Device{
		AppID: 1, DeviceID: "dev-a", UserID: "u1", Platform: "ios", Vendor: "apns", PushToken: "tok-1",
	}); err != nil {
		t.Fatalf("RegisterDevice dev-a failed: %v", err)
	}

	// Reinstall produces dev-b with the same APNs token T1 -> dev-a must be deactivated.
	if _, err := st.RegisterDevice(ctx, Device{
		AppID: 1, DeviceID: "dev-b", UserID: "u1", Platform: "ios", Vendor: "apns", PushToken: "tok-1",
	}); err != nil {
		t.Fatalf("RegisterDevice dev-b failed: %v", err)
	}

	devA, err := st.GetDevice(ctx, 1, "dev-a")
	if err != nil {
		t.Fatalf("GetDevice dev-a failed: %v", err)
	}
	if devA.Status != 0 || devA.PushToken != "" {
		t.Fatalf("expected dev-a deactivated on token reuse, got %+v", devA)
	}

	// Explicit logout unbind must clear user_id cleanly.
	if err := st.UnbindDeviceUser(ctx, 1, "dev-b"); err != nil {
		t.Fatalf("UnbindDeviceUser failed: %v", err)
	}
	devB, err := st.GetDevice(ctx, 1, "dev-b")
	if err != nil || devB.UserID != "" {
		t.Fatalf("expected empty user_id after unbind, got %+v, err=%v", devB, err)
	}

	// Explicit re-bind to another user.
	if err := st.BindDeviceUser(ctx, 1, "dev-b", "u2"); err != nil {
		t.Fatalf("BindDeviceUser failed: %v", err)
	}
	devs, err := st.ListActiveDevicesByUser(ctx, 1, "u2")
	if err != nil || len(devs) != 1 || devs[0].DeviceID != "dev-b" {
		t.Fatalf("ListActiveDevicesByUser(u2) = %+v, err=%v", devs, err)
	}
}

func TestMemoryStoreInboxSeqTargetingFallbackAndTagFilter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := NewMemoryStore()

	seq1, _ := st.NextUserInboxSeq(ctx, 1, "u1")
	seq2, _ := st.NextUserInboxSeq(ctx, 1, "u1")
	seq3, _ := st.NextUserInboxSeq(ctx, 1, "u1")
	if seq1 != 1 || seq2 != 2 || seq3 != 3 {
		t.Fatalf("unexpected seqs: %d, %d, %d", seq1, seq2, seq3)
	}

	now := time.Now().UTC()
	exp := now.Add(time.Hour)
	_, _ = st.InsertInboxMessage(ctx, InboxMessage{AppID: 1, UserID: "u1", InboxSeq: seq1, MsgID: 101, TaskID: 10, Payload: []byte("all"), ExpireAt: exp})
	_, _ = st.InsertInboxMessage(ctx, InboxMessage{AppID: 1, UserID: "u1", InboxSeq: seq2, MsgID: 102, TaskID: 10, TargetDeviceID: "dev-a", Payload: []byte("only-a"), ExpireAt: exp})
	_, _ = st.InsertInboxMessage(ctx, InboxMessage{AppID: 1, UserID: "u1", InboxSeq: seq3, MsgID: 103, TaskID: 10, Payload: []byte("fallback-b"), ExpireAt: exp})

	// Mark msg 103 as fallback-delivered to dev-b.
	if err := st.MarkInboxFallbackDevice(ctx, 1, 103, "dev-b", now.Add(-time.Minute)); err != nil {
		t.Fatalf("MarkInboxFallbackDevice failed: %v", err)
	}

	// dev-b should ONLY see msg 101 (msg 102 targets dev-a, msg 103 was vendor-fallback delivered to dev-b).
	syncB, err := st.SyncUserInbox(ctx, 1, "u1", 0, now.Add(-time.Minute), "dev-b", 10)
	if err != nil {
		t.Fatalf("SyncUserInbox dev-b failed: %v", err)
	}
	if len(syncB) != 1 || syncB[0].MsgID != 101 {
		t.Fatalf("dev-b sync got %+v, want only msg 101", syncB)
	}

	// dev-a should see all 3 messages.
	syncA, err := st.SyncUserInbox(ctx, 1, "u1", 0, now.Add(-time.Minute), "dev-a", 10)
	if err != nil || len(syncA) != 3 {
		t.Fatalf("dev-a sync len=%d err=%v, want 3", len(syncA), err)
	}

	// Structured tag filter (all + any + not) with keyset pagination.
	_, _ = st.RegisterDevice(ctx, Device{AppID: 1, DeviceID: "d1", Platform: "web", Tags: []string{"vip", "cn"}})
	_, _ = st.RegisterDevice(ctx, Device{AppID: 1, DeviceID: "d2", Platform: "web", Tags: []string{"vip", "us", "muted"}})
	_, _ = st.RegisterDevice(ctx, Device{AppID: 1, DeviceID: "d3", Platform: "web", Tags: []string{"vip", "us"}})

	matched, err := st.ListActiveDevicesByTagFilter(ctx, 1, TagFilter{
		All: []string{"vip"},
		Any: []string{"cn", "us"},
		Not: []string{"muted"},
	}, "", 10)
	if err != nil {
		t.Fatalf("ListActiveDevicesByTagFilter failed: %v", err)
	}
	if len(matched) != 2 || matched[0].DeviceID != "d1" || matched[1].DeviceID != "d3" {
		t.Fatalf("tag filter matched %+v, want [d1, d3]", matched)
	}
}

func TestMemoryStoreScheduledTaskClaimAndCAS(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := NewMemoryStore()

	due := time.Now().UTC().Add(-time.Second)
	_, err := st.CreatePushTask(ctx, PushTask{
		TaskID: 500, AppID: 1, BizMsgID: "biz-1", TargetType: "user",
		TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"hi"}`),
		ScheduleAt: &due, Status: TaskPending,
	})
	if err != nil {
		t.Fatalf("CreatePushTask failed: %v", err)
	}
	// Duplicate biz_msg_id must return ErrConflict.
	if _, err := st.CreatePushTask(ctx, PushTask{
		TaskID: 501, AppID: 1, BizMsgID: "biz-1", TargetType: "user",
		TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"dup"}`),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate biz_msg_id err = %v, want ErrConflict", err)
	}

	claimed1, err := st.ClaimDueScheduledTasks(ctx, time.Now().UTC(), 10)
	if err != nil || len(claimed1) != 1 {
		t.Fatalf("first claim len=%d err=%v, want 1", len(claimed1), err)
	}
	// Second claim must see zero tasks (already Running).
	claimed2, err := st.ClaimDueScheduledTasks(ctx, time.Now().UTC(), 10)
	if err != nil || len(claimed2) != 0 {
		t.Fatalf("second claim len=%d err=%v, want 0", len(claimed2), err)
	}

	ok, _ := st.UpdatePushTaskStatusCAS(ctx, 500, TaskPending, TaskCompleted)
	if ok {
		t.Fatalf("CAS from wrong expected status must fail")
	}
	ok, _ = st.UpdatePushTaskStatusCAS(ctx, 500, TaskRunning, TaskCompleted)
	if !ok {
		t.Fatalf("CAS from TaskRunning -> TaskCompleted must succeed")
	}
}

func TestEmbeddedMigrationsDiscovery(t *testing.T) {
	t.Parallel()
	migs, err := ListEmbeddedMigrations()
	if err != nil {
		t.Fatalf("ListEmbeddedMigrations failed: %v", err)
	}
	if len(migs) < 2 || migs[0].Version != 1 || migs[1].Version != 2 {
		t.Fatalf("unexpected embedded migrations: %+v", migs)
	}
	want, err := ExpectedSchemaVersion()
	if err != nil || want != 2 {
		t.Fatalf("ExpectedSchemaVersion = (%d, %v), want (2, nil)", want, err)
	}
}
