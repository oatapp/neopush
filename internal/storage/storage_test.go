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
	if len(migs) < 3 || migs[0].Version != 1 || migs[1].Version != 2 || migs[2].Version != 3 {
		t.Fatalf("unexpected embedded migrations: %+v", migs)
	}
	want, err := ExpectedSchemaVersion()
	if err != nil || want != 3 {
		t.Fatalf("ExpectedSchemaVersion = (%d, %v), want (3, nil)", want, err)
	}
}

func TestMemoryStoreUpsertConnectedDevicePreservesMetadata(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := NewMemoryStore()

	// 1. Brand-new device connecting over WebSocket (never called RegisterDevice).
	dev, err := st.UpsertConnectedDevice(ctx, Device{
		AppID:      1,
		DeviceID:   "ws-web-1",
		UserID:     "u1",
		Platform:   "web",
		Locale:     "en-US",
		Timezone:   "Asia/Shanghai",
		AppVersion: "2.1.0",
	})
	if err != nil {
		t.Fatalf("UpsertConnectedDevice new device failed: %v", err)
	}
	if dev.Vendor != "none" || dev.Platform != "web" || dev.UserID != "u1" || dev.Locale != "en-US" || dev.Timezone != "Asia/Shanghai" || dev.AppVersion != "2.1.0" || dev.Status != 1 {
		t.Fatalf("unexpected new connected device: %+v", dev)
	}

	// 2. Existing device with vendor web_push_sub, tags, and DND must NOT lose them on WS reconnect.
	sMin, eMin := int16(1320), int16(480)
	sub := json.RawMessage(`{"endpoint":"https://push.example/sub1","keys":{"p256dh":"k","auth":"a"}}`)
	if _, err := st.RegisterDevice(ctx, Device{
		AppID:       1,
		DeviceID:    "ws-web-2",
		UserID:      "u2",
		Platform:    "web",
		Vendor:      "webpush",
		WebPushSub:  sub,
		Tags:        []string{"vip", "beta"},
		Locale:      "fr-FR",
		Timezone:    "Europe/Paris",
		AppVersion:  "1.0.0",
		DNDStartMin: &sMin,
		DNDEndMin:   &eMin,
	}); err != nil {
		t.Fatalf("RegisterDevice ws-web-2 failed: %v", err)
	}

	// Reconnect without optional locale/timezone/app_version and empty user_id -> preserve everything.
	reconnected, err := st.UpsertConnectedDevice(ctx, Device{
		AppID:    1,
		DeviceID: "ws-web-2",
		Platform: "web",
	})
	if err != nil {
		t.Fatalf("UpsertConnectedDevice reconnect failed: %v", err)
	}
	if reconnected.Vendor != "webpush" || string(reconnected.WebPushSub) != string(sub) {
		t.Fatalf("WS reconnect clobbered webpush config: %+v", reconnected)
	}
	if len(reconnected.Tags) != 2 || reconnected.Tags[0] != "vip" || reconnected.Tags[1] != "beta" {
		t.Fatalf("WS reconnect clobbered tags: %+v", reconnected.Tags)
	}
	if reconnected.DNDStartMin == nil || *reconnected.DNDStartMin != sMin || reconnected.DNDEndMin == nil || *reconnected.DNDEndMin != eMin {
		t.Fatalf("WS reconnect clobbered DND: start=%v end=%v", reconnected.DNDStartMin, reconnected.DNDEndMin)
	}
	if reconnected.UserID != "u2" || reconnected.Locale != "fr-FR" || reconnected.Timezone != "Europe/Paris" || reconnected.AppVersion != "1.0.0" {
		t.Fatalf("WS reconnect clobbered user/locale/tz/version: %+v", reconnected)
	}

	// 3. Previously invalidated device (status=0) reconnecting via WS is reactivated and stale token cleared.
	if _, err := st.RegisterDevice(ctx, Device{
		AppID: 1, DeviceID: "ws-ios-1", UserID: "u3", Platform: "ios", Vendor: "apns", PushToken: "dead-tok",
	}); err != nil {
		t.Fatalf("RegisterDevice ws-ios-1 failed: %v", err)
	}
	if err := st.MarkDeviceTokenInvalid(ctx, 1, "apns", "dead-tok"); err != nil {
		t.Fatalf("MarkDeviceTokenInvalid failed: %v", err)
	}
	reactivated, err := st.UpsertConnectedDevice(ctx, Device{
		AppID: 1, DeviceID: "ws-ios-1", UserID: "u3", Platform: "ios",
	})
	if err != nil {
		t.Fatalf("UpsertConnectedDevice reactivate failed: %v", err)
	}
	if reactivated.Status != 1 || reactivated.Vendor != "none" || reactivated.PushToken != "" {
		t.Fatalf("expected reactivated device with cleared stale token, got %+v", reactivated)
	}
}

func TestMemoryStoreUpdateConnectedDeviceAndAnalytics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := NewMemoryStore()

	// Seed device holding an APNs token that will be rotated to a new device_id.
	if _, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device: Device{
			AppID: 1, DeviceID: "ios-old", UserID: "u1", Platform: "ios",
			Vendor: "apns", PushToken: "tok-shared",
			OSName: "iOS", OSVersion: "17.5", DeviceModel: "iPhone15,2",
			SDKVersion: "ios-1.1.0", AppVersion: "1.0.0",
			EnvMeta: json.RawMessage(`{"a":"1","b":"2"}`),
		},
	}); err != nil {
		t.Fatalf("seed ios-old failed: %v", err)
	}

	// New device takes over tok-shared -> ios-old must be deactivated.
	sMin, eMin := int16(1380), int16(420)
	if _, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device: Device{
			AppID: 1, DeviceID: "ios-new", UserID: "u1", Platform: "ios",
			Vendor: "apns", PushToken: "tok-shared",
			OSName: "iOS", OSVersion: "18.2", DeviceModel: "iPhone16,2",
			SDKVersion: "ios-1.1.0", AppVersion: "1.1.0",
			Locale: "en-US", Timezone: "America/New_York",
			DNDStartMin: &sMin, DNDEndMin: &eMin,
			EnvMeta: json.RawMessage(`{"b":"20","c":"3"}`),
		},
		HasDND: true,
	}); err != nil {
		t.Fatalf("seed ios-new failed: %v", err)
	}

	oldDev, err := st.GetDevice(ctx, 1, "ios-old")
	if err != nil || oldDev.Status != 0 || oldDev.PushToken != "" {
		t.Fatalf("expected ios-old deactivated on duplicate token, got (%+v, %v)", oldDev, err)
	}

	// Partial env update merges EnvMeta and preserves OS/model/token/DND.
	merged, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device: Device{
			AppID: 1, DeviceID: "ios-new",
			EnvMeta: json.RawMessage(`{"d":"4"}`),
		},
	})
	if err != nil {
		t.Fatalf("partial merge failed: %v", err)
	}
	if merged.OSName != "iOS" || merged.OSVersion != "18.2" || merged.Vendor != "apns" || merged.PushToken != "tok-shared" {
		t.Fatalf("partial update clobbered fields: %+v", merged)
	}
	if merged.DNDStartMin == nil || *merged.DNDStartMin != sMin {
		t.Fatalf("partial update clobbered DND: %+v", merged)
	}
	var meta map[string]string
	if err := json.Unmarshal(merged.EnvMeta, &meta); err != nil || meta["b"] != "20" || meta["d"] != "4" {
		t.Fatalf("unexpected merged env_meta: %s (%v)", merged.EnvMeta, err)
	}

	// Add a web device with browser info.
	if _, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device: Device{
			AppID: 1, DeviceID: "web-1", UserID: "u2", Platform: "web",
			Vendor: "webpush", WebPushSub: json.RawMessage(`{"endpoint":"https://p/1","keys":{"p256dh":"k","auth":"a"}}`),
			OSName: "macOS", OSVersion: "15.2", BrowserName: "Chrome", BrowserVersion: "131.0",
			SDKVersion: "web-1.1.0", AppVersion: "2.0.0", Locale: "en-US", Timezone: "UTC",
		},
	}); err != nil {
		t.Fatalf("seed web-1 failed: %v", err)
	}

	stats, err := st.GetDeviceAnalytics(ctx, 1)
	if err != nil {
		t.Fatalf("GetDeviceAnalytics failed: %v", err)
	}
	if stats.TotalActive != 2 {
		t.Fatalf("TotalActive = %d, want 2", stats.TotalActive)
	}
	if len(stats.ByBrowser) != 1 || stats.ByBrowser[0].Name != "Chrome" || stats.ByBrowser[0].Count != 1 {
		t.Fatalf("unexpected ByBrowser: %+v", stats.ByBrowser)
	}
	if len(stats.ByOS) != 2 {
		t.Fatalf("unexpected ByOS: %+v", stats.ByOS)
	}

	// ClearPushToken & Clear DND.
	cleared, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device:         Device{AppID: 1, DeviceID: "ios-new"},
		ClearPushToken: true,
		HasDND:         true,
	})
	if err != nil || cleared.Vendor != "none" || cleared.PushToken != "" || cleared.DNDStartMin != nil || cleared.DNDEndMin != nil {
		t.Fatalf("expected cleared token and DND, got (%+v, %v)", cleared, err)
	}
}
