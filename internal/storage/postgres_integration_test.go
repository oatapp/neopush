//go:build integration

package storage

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("NEOPUSH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("NEOPUSH_TEST_POSTGRES_DSN not set")
	}
	ctx := t.Context()
	st, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore failed: %v", err)
	}
	defer st.Close()

	// Apply embedded migrations idempotently and verify schema version.
	if _, err := MigrateUp(ctx, st.Pool()); err != nil {
		t.Fatalf("MigrateUp failed: %v", err)
	}
	if err := VerifySchemaVersion(ctx, st.Pool()); err != nil {
		t.Fatalf("VerifySchemaVersion failed: %v", err)
	}

	if err := st.EnsurePartitionsAhead(ctx, 7); err != nil {
		t.Fatalf("EnsurePartitionsAhead failed: %v", err)
	}
	health, err := st.CheckDefaultPartitionsNonEmpty(ctx)
	if err != nil {
		t.Fatalf("CheckDefaultPartitionsNonEmpty failed: %v", err)
	}
	if health.InboxDefaultNonEmpty || health.LogsDefaultNonEmpty {
		t.Fatalf("unexpected non-empty default partition: %+v", health)
	}

	appID := time.Now().UnixNano()
	if _, err := st.CreateApp(ctx, App{
		AppID: appID, AppKey: "it_key_" + time.Now().Format("150405.000"), AppSecretEnc: []byte("v1:secret"), Name: "IT",
	}); err != nil {
		t.Fatalf("CreateApp failed: %v", err)
	}

	seq1, err := st.NextUserInboxSeq(ctx, appID, "u1")
	if err != nil || seq1 != 1 {
		t.Fatalf("NextUserInboxSeq = (%d, %v), want (1, nil)", seq1, err)
	}

	due := time.Now().UTC().Add(-time.Second)
	if _, err := st.CreatePushTask(ctx, PushTask{
		TaskID: appID + 1, AppID: appID, TargetType: "user", Source: TaskSourceWeb,
		TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"it"}`),
		ScheduleAt: &due, Status: TaskPending,
	}); err != nil {
		t.Fatalf("CreatePushTask failed: %v", err)
	}
	claimed, err := st.ClaimDueScheduledTasks(ctx, time.Now().UTC(), 10)
	if err != nil || len(claimed) == 0 {
		t.Fatalf("ClaimDueScheduledTasks = (%d, %v)", len(claimed), err)
	}
	srcWeb := TaskSourceWeb
	if gotWeb, err := st.ListPushTasksPage(ctx, appID, TaskListFilter{Source: &srcWeb}, "", 10); err != nil || len(gotWeb.Items) != 1 || gotWeb.Items[0].Source != TaskSourceWeb {
		t.Fatalf("ListPushTasksPage source=web = (%+v, %v)", gotWeb, err)
	}
	if _, err := st.CreatePushTask(ctx, PushTask{
		TaskID: appID + 2, AppID: appID, TargetType: "user", Source: TaskSourceSystem,
		TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"it-sys"}`),
		Status: TaskCompleted,
	}); err != nil {
		t.Fatalf("CreatePushTask system failed: %v", err)
	}
	srcSys := TaskSourceSystem
	if gotSys, err := st.ListPushTasksPage(ctx, appID, TaskListFilter{Source: &srcSys}, "", 10); err != nil || len(gotSys.Items) != 1 || gotSys.Items[0].Source != TaskSourceSystem {
		t.Fatalf("ListPushTasksPage source=system = (%+v, %v)", gotSys, err)
	}
	if gotSearch, err := st.ListPushTasksPage(ctx, appID, TaskListFilter{Search: "system"}, "", 10); err != nil || len(gotSearch.Items) != 1 || gotSearch.Items[0].TaskID != appID+2 {
		t.Fatalf("ListPushTasksPage search=system = (%+v, %v)", gotSearch, err)
	}

	// Verify UpsertConnectedDevice inserts new WS devices and preserves vendor/tags/DND on conflict.
	wsDev, err := st.UpsertConnectedDevice(ctx, Device{
		AppID: appID, DeviceID: "it-ws-1", UserID: "u1", Platform: "web",
		Locale: "en-US", Timezone: "Asia/Shanghai", AppVersion: "1.0.0",
	})
	if err != nil || wsDev.Status != 1 || wsDev.Vendor != "none" || wsDev.Locale != "en-US" {
		t.Fatalf("UpsertConnectedDevice new = (%+v, %v)", wsDev, err)
	}
	sMin, eMin := int16(1320), int16(480)
	sub := json.RawMessage(`{"endpoint":"https://push.example/it","keys":{"p256dh":"p","auth":"a"}}`)
	if _, err := st.RegisterDevice(ctx, Device{
		AppID: appID, DeviceID: "it-ws-1", UserID: "u1", Platform: "web",
		Vendor: "webpush", WebPushSub: sub, Tags: []string{"vip"},
		Locale: "en-US", Timezone: "Asia/Shanghai", DNDStartMin: &sMin, DNDEndMin: &eMin,
	}); err != nil {
		t.Fatalf("RegisterDevice it-ws-1 failed: %v", err)
	}
	touched, err := st.UpsertConnectedDevice(ctx, Device{
		AppID: appID, DeviceID: "it-ws-1", UserID: "u1", Platform: "web",
	})
	if err != nil || touched.Vendor != "webpush" || len(touched.Tags) != 1 || touched.DNDStartMin == nil || *touched.DNDStartMin != sMin {
		t.Fatalf("UpsertConnectedDevice clobbered existing fields: (%+v, %v)", touched, err)
	}

	// Verify environment telemetry, duplicate token deactivation, and GetDeviceAnalytics.
	if _, err := st.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{
		Device: Device{
			AppID: appID, DeviceID: "it-ws-1", Platform: "web",
			OSName: "macOS", OSVersion: "15.2", BrowserName: "Chrome", BrowserVersion: "131.0",
			SDKVersion: "web-1.1.0", UserAgent: "Mozilla/5.0",
			EnvMeta: json.RawMessage(`{"screen":"1440x900"}`),
		},
	}); err != nil {
		t.Fatalf("UpdateConnectedDevice env failed: %v", err)
	}
	stats, err := st.GetDeviceAnalytics(ctx, appID)
	if err != nil || stats.TotalActive < 1 || len(stats.ByBrowser) == 0 || stats.ByBrowser[0].Name != "Chrome" {
		t.Fatalf("GetDeviceAnalytics = (%+v, %v)", stats, err)
	}

	// Verify pagination & count methods on real PostgreSQL.
	if n, err := st.CountActiveDevicesByApp(ctx, appID); err != nil || n < 1 {
		t.Fatalf("CountActiveDevicesByApp = (%d, %v)", n, err)
	}
	if dp, err := st.ListDevicesPage(ctx, appID, DeviceListFilter{Platform: "web"}, "", 10); err != nil || len(dp.Items) < 1 {
		t.Fatalf("ListDevicesPage = (%+v, %v)", dp, err)
	}
	if n, err := st.CountPushTasksByApp(ctx, appID); err != nil || n < 1 {
		t.Fatalf("CountPushTasksByApp = (%d, %v)", n, err)
	}
	if tp, err := st.ListPushTasksPage(ctx, appID, TaskListFilter{}, "", 10); err != nil || len(tp.Items) < 1 {
		t.Fatalf("ListPushTasksPage = (%+v, %v)", tp, err)
	}
	if err := st.AddTaskFunnelCount(ctx, appID, appID+1, "delivered", 7); err != nil {
		t.Fatalf("AddTaskFunnelCount: %v", err)
	}
	if agg, err := st.GetTasksFunnelStats(ctx, appID, []int64{appID + 1}); err != nil || agg["delivered"] != 7 {
		t.Fatalf("GetTasksFunnelStats = (%+v, %v), want delivered=7", agg, err)
	}
}
