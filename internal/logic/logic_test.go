package logic

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

func TestEndToEndQoS1OnlineReconnectSyncAndGovernance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, err := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("aa", 32)})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	idGen, _ := snowflake.New(1)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(128)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{
		OnInvalidToken: func(ctx context.Context, appID int64, vendor, token string) {
			_ = st.MarkDeviceTokenInvalid(ctx, appID, vendor, token)
		},
	})

	secret := []byte("app-secret-for-e2e-test-01234567")
	secretEnc, _ := ring.Encrypt(secret)
	_, err = st.CreateApp(ctx, storage.App{
		AppID: 1, AppKey: "app-e2e", AppSecretEnc: secretEnc, Name: "E2E", DailyUserCap: 5,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	// Register localized templates.
	_, _ = st.UpsertTemplate(ctx, storage.Template{
		AppID: 1, TemplateCode: "order_paid", Locale: "en-US",
		TitleTpl: "Paid #{{id}}", BodyTpl: "Thanks {{name}}!",
	})
	_, _ = st.UpsertTemplate(ctx, storage.Template{
		AppID: 1, TemplateCode: "order_paid", Locale: "zh-CN",
		TitleTpl: "订单 #{{id}} 已支付", BodyTpl: "感谢 {{name}}",
	})

	// Register two devices for u1: dev-web (online) and dev-ios (offline with APNs token).
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "dev-web", UserID: "u1", Platform: "web", Vendor: "none", Locale: "en-US"})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "dev-ios", UserID: "u1", Platform: "ios", Vendor: "apns", PushToken: "ios-tok", Locale: "en-US"})

	engine := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	gw := gateway.New(gateway.Options{
		GatewayID:         "gw-e2e",
		HeartbeatInterval: 2 * time.Second,
		HeartbeatTimeout:  6 * time.Second,
		InflightTimeout:   200 * time.Millisecond,
		DrainTimeout:      200 * time.Millisecond,
	}, rt, engine)
	engine.SetOnlinePusher(gw)
	gw.Start(ctx)
	defer gw.Shutdown(ctx)

	srv := httptest.NewServer(gw)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 1. Offline push before dev-web connects: dev-ios receives DryRun vendor push (marked fallback_devices);
	// dev-web is offline with no vendor token, so it should catch up on reconnect SYNC!
	res1, err := engine.SubmitPush(ctx, PushRequest{
		AppID:        1,
		BizMsgID:     "biz-order-1",
		TargetType:   "user",
		UserIDs:      []string{"u1"},
		TemplateCode: "order_paid",
		Payload:      PushPayload{Vars: map[string]string{"id": "88", "name": "Alice"}},
	})
	if err != nil {
		t.Fatalf("SubmitPush #1 failed: %v", err)
	}
	if res1.OfflineSent != 1 || res1.OnlineSent != 0 {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// 2. Connect dev-web via WS -> AUTH_RESP reports LatestInboxSeq == 1 -> SYNC_REQ catches up msg #1.
	tok, _ := gateway.SignClientToken(gateway.ClientClaims{AppID: 1, UserID: "u1", DeviceID: "dev-web", Exp: time.Now().Add(time.Hour).Unix()}, secret)
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	authBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{AppID: 1, Token: tok, DeviceID: "dev-web", Platform: "web", LastInboxSeq: 0})
	authRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1}, Body: authBody})
	_ = ws.Write(ctx, websocket.MessageBinary, authRaw)

	_, respRaw, _ := ws.Read(ctx)
	respFrame, _ := protocol.DecodeFrame(respRaw)
	var authResp protocol.AuthResp
	_ = protocol.UnmarshalPayload(respFrame.Header.Codec, respFrame.Body, &authResp)
	if !authResp.OK || authResp.LatestInboxSeq != 1 {
		t.Fatalf("authResp = %+v, want OK=true LatestInboxSeq=1", authResp)
	}

	syncBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.SyncReq{LastInboxSeq: 0, Limit: 10})
	syncRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdSyncReq, SeqID: 2}, Body: syncBody})
	_ = ws.Write(ctx, websocket.MessageBinary, syncRaw)

	_, syncRespRaw, _ := ws.Read(ctx)
	syncRespFrame, _ := protocol.DecodeFrame(syncRespRaw)
	var syncResp protocol.SyncResp
	_ = protocol.UnmarshalPayload(syncRespFrame.Header.Codec, syncRespFrame.Body, &syncResp)
	if len(syncResp.Messages) != 1 || syncResp.Messages[0].Title != "Paid #88" {
		t.Fatalf("dev-web SYNC got %+v, want 1 localized message", syncResp.Messages)
	}

	// 3. Meanwhile dev-ios ALREADY received vendor push for msg #1 -> SYNC for dev-ios must skip it (zero duplicate)!
	iosMsgs, _, _, err := engine.SyncUserInbox(ctx, 1, "u1", "dev-ios", 0, 10)
	if err != nil || len(iosMsgs) != 0 {
		t.Fatalf("dev-ios SYNC should skip fallback-delivered msg, got %+v err=%v", iosMsgs, err)
	}

	// 4. Online push while dev-web is connected -> instant delivery + PUSH_ACK.
	res2, err := engine.SubmitPush(ctx, PushRequest{
		AppID:      1,
		TargetType: "user",
		UserIDs:    []string{"u1"},
		Payload:    PushPayload{Title: "Live", Body: "Instant WS"},
	})
	if err != nil || res2.OnlineSent != 1 {
		t.Fatalf("SubmitPush #2 = (%+v, %v), want OnlineSent=1", res2, err)
	}
	_, pushRaw, _ := ws.Read(ctx)
	pushFrame, _ := protocol.DecodeFrame(pushRaw)
	var liveMsg protocol.PushMessage
	_ = protocol.UnmarshalPayload(pushFrame.Header.Codec, pushFrame.Body, &liveMsg)
	if liveMsg.Title != "Live" || liveMsg.InboxSeq != 2 {
		t.Fatalf("unexpected liveMsg: %+v", liveMsg)
	}

	ackBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.PushAck{MsgIDs: []int64{liveMsg.MsgID}, MaxInboxSeq: liveMsg.InboxSeq})
	ackRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdPushAck, SeqID: 3}, Body: ackBody})
	_ = ws.Write(ctx, websocket.MessageBinary, ackRaw)

	// 5. DND overnight check (22:00 - 08:00 UTC).
	sMin, eMin := int16(22*60), int16(8*60)
	dndDev := storage.Device{Timezone: "UTC", DNDStartMin: &sMin, DNDEndMin: &eMin}
	if !IsInDND(dndDev, time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC)) {
		t.Fatalf("expected 23:30 UTC inside overnight DND 22:00-08:00")
	}
	if IsInDND(dndDev, time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected 14:00 UTC outside overnight DND 22:00-08:00")
	}

	// 6. Broadcast defaults to QoS 0 (no user_inbox write amplification) and delivers ONCE to online device.
	resBC, err := engine.SubmitPush(ctx, PushRequest{
		AppID:      1,
		TargetType: "broadcast",
		Payload:    PushPayload{Title: "Announcement", Body: "QoS0"},
	})
	if err != nil || resBC.EffectiveQoS != 0 || resBC.OnlineSent != 1 {
		t.Fatalf("broadcast should default to QoS 0 and send once online, got %+v err=%v", resBC, err)
	}
	// Verify online dev-web receives exactly one broadcast frame (no duplicate).
	readCtx1, cancel1 := context.WithTimeout(ctx, time.Second)
	_, bcRaw, err := ws.Read(readCtx1)
	cancel1()
	if err != nil {
		t.Fatalf("expected 1 broadcast frame, got err=%v", err)
	}
	bcFrame, _ := protocol.DecodeFrame(bcRaw)
	if bcFrame.Header.Cmd != protocol.CmdPush {
		t.Fatalf("expected CmdPush, got 0x%02x", bcFrame.Header.Cmd)
	}
	readCtx2, cancel2 := context.WithTimeout(ctx, 100*time.Millisecond)
	_, _, dupErr := ws.Read(readCtx2)
	cancel2()
	if dupErr == nil {
		t.Fatalf("received duplicate broadcast frame on online connection")
	}
	// Verify online broadcast delivery was recorded in analytics funnel.
	bcFunnel, err := sink.TaskFunnel(ctx, 1, resBC.TaskID)
	if err != nil || bcFunnel[analytics.EventDispatched] < 1 {
		t.Fatalf("expected broadcast dispatched funnel >= 1, got %+v err=%v", bcFunnel, err)
	}
}

type recordingPusher struct {
	pushes []string // "userID:deviceID"
}

func (p *recordingPusher) PushToUser(_ int64, userID, targetDeviceID string, _ protocol.QoS, _ protocol.PushMessage) []string {
	p.pushes = append(p.pushes, userID+":"+targetDeviceID)
	if targetDeviceID != "" {
		return []string{targetDeviceID}
	}
	return []string{"*"}
}
func (p *recordingPusher) PushToTopic(_ int64, _ string, _ protocol.PushMessage) int { return 0 }
func (p *recordingPusher) PushToApp(_ int64, _ protocol.PushMessage) int             { return 0 }
func (p *recordingPusher) PushRevoke(_ int64, _ string, _ protocol.RevokeNotice) int { return 0 }

func TestDeliverToUserRespectsDNDAndTimezoneOnOnlineDevices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("bb", 32)})
	idGen, _ := snowflake.New(3)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(32)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})

	secEnc, _ := ring.Encrypt([]byte("secret-dnd-tz-test-0123456789abc"))
	_, _ = st.CreateApp(ctx, storage.App{
		AppID: 1, AppKey: "k-dnd", AppSecretEnc: secEnc, Name: "DND", DailyUserCap: 10, Status: 1,
	})

	// User u1 has a device in Asia/Shanghai with DND 22:00-08:00 local time.
	sMin, eMin := int16(22*60), int16(8*60)
	_, _ = st.RegisterDevice(ctx, storage.Device{
		AppID: 1, DeviceID: "dev-sh", UserID: "u1", Platform: "ios", Vendor: "apns",
		PushToken: "tok-sh", Timezone: "Asia/Shanghai", DNDStartMin: &sMin, DNDEndMin: &eMin,
	})

	engine := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	pusher := &recordingPusher{}
	engine.SetOnlinePusher(pusher)

	// 1. At 15:00 UTC (= 23:00 Asia/Shanghai), device is in DND -> must NOT push online, write inbox, or burn freq cap.
	engine.nowFunc = func() time.Time { return time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC) }
	resDND, err := engine.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Quiet", Body: "Suppressed"},
	})
	if err != nil {
		t.Fatalf("SubmitPush DND failed: %v", err)
	}
	if resDND.OnlineSent != 0 || resDND.OfflineSent != 0 || resDND.Suppressed != 1 {
		t.Fatalf("expected DND suppression, got %+v", resDND)
	}
	if len(pusher.pushes) != 0 {
		t.Fatalf("expected zero online pushes during DND, got %v", pusher.pushes)
	}
	seq, _ := st.GetUserLatestInboxSeq(ctx, 1, "u1")
	if seq != 0 {
		t.Fatalf("expected inbox seq 0 during DND suppression, got %d", seq)
	}

	// 2. Timezone slice for UTC (user is in Asia/Shanghai) at 04:00 UTC (= 12:00 Shanghai, outside DND):
	// UTC slice must NOT deliver to Asia/Shanghai user!
	engine.nowFunc = func() time.Time { return time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC) }
	task, _ := st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 999, AppID: 1, TargetType: "user", TargetExpr: []byte(`["u1"]`),
		Payload: []byte(`{"title":"TZ","body":"Slice"}`), QoS: 1, TTLSec: 3600,
		RespectTimezone: true, Status: storage.TaskPending,
	})
	_ = st.CreateTaskTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: task.TaskID, AppID: 1, Timezone: "UTC", FireAt: engine.nowFunc()})
	_ = st.CreateTaskTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: task.TaskID, AppID: 1, Timezone: "Asia/Shanghai", FireAt: engine.nowFunc()})

	if err := engine.ExecuteTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: task.TaskID, AppID: 1, Timezone: "UTC"}); err != nil {
		t.Fatalf("ExecuteTimezoneRun(UTC) failed: %v", err)
	}
	if len(pusher.pushes) != 0 {
		t.Fatalf("UTC slice must not push to Asia/Shanghai device, got %v", pusher.pushes)
	}

	if err := engine.ExecuteTimezoneRun(ctx, storage.TaskTimezoneRun{TaskID: task.TaskID, AppID: 1, Timezone: "Asia/Shanghai"}); err != nil {
		t.Fatalf("ExecuteTimezoneRun(Asia/Shanghai) failed: %v", err)
	}
	if len(pusher.pushes) != 1 || pusher.pushes[0] != "u1:dev-sh" {
		t.Fatalf("Asia/Shanghai slice should push once to u1:dev-sh, got %v", pusher.pushes)
	}
}

func TestWebSocketConnectAutoRegistersDeviceInStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, err := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("cc", 32)})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	idGen, _ := snowflake.New(4)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(64)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})

	secret := []byte("ws-autoreg-secret-0123456789abcd")
	secretEnc, _ := ring.Encrypt(secret)
	if _, err := st.CreateApp(ctx, storage.App{
		AppID: 1, AppKey: "app-ws-reg", AppSecretEnc: secretEnc, Name: "WS AutoReg", DailyUserCap: 10, Status: 1,
	}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	engine := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	gw := gateway.New(gateway.Options{
		GatewayID:         "gw-autoreg-e2e",
		HeartbeatInterval: 5 * time.Second,
		HeartbeatTimeout:  15 * time.Second,
		AllowAnyOrigin:    true,
	}, rt, engine)
	engine.SetOnlinePusher(gw)
	gw.Start(ctx)

	ts := httptest.NewServer(gw)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	// Connect a web client over WebSocket WITHOUT ever calling POST /v1/devices.
	tok, err := gateway.SignClientToken(gateway.ClientClaims{
		AppID: 1, UserID: "u-auto", DeviceID: "web-auto-dev", Exp: time.Now().Add(time.Hour).Unix(),
	}, secret)
	if err != nil {
		t.Fatalf("SignClientToken: %v", err)
	}
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer ws.CloseNow()

	authBody, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.AuthReq{
		AppID:    1,
		Token:    tok,
		DeviceID: "web-auto-dev",
		Platform: "web",
		Locale:   "en-US",
		Timezone: "Asia/Shanghai",
	})
	raw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, Codec: protocol.CodecJSON, SeqID: 1},
		Body:   authBody,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("write AUTH_REQ: %v", err)
	}
	_, respBytes, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read AUTH_RESP: %v", err)
	}
	rf, _ := protocol.DecodeFrame(respBytes)
	var authResp protocol.AuthResp
	if err := protocol.UnmarshalPayload(rf.Header.Codec, rf.Body, &authResp); err != nil || !authResp.OK {
		t.Fatalf("AUTH_RESP failed: %+v, err=%v", authResp, err)
	}

	// Device must immediately be visible in storage (which powers Portal /devices and GET /v1/devices).
	devs, err := st.ListActiveDevicesByApp(ctx, 1, "", 50)
	if err != nil {
		t.Fatalf("ListActiveDevicesByApp: %v", err)
	}
	if len(devs) != 1 || devs[0].DeviceID != "web-auto-dev" || devs[0].UserID != "u-auto" || devs[0].Platform != "web" || devs[0].Vendor != "none" || devs[0].Locale != "en-US" || devs[0].Timezone != "Asia/Shanghai" {
		t.Fatalf("expected auto-registered device in store, got %+v", devs)
	}

	// Verify RegisterConnectedDevice enriches env from UA and GetAppVAPIDPublicKey only returns public key.
	vendorEnc, _ := ring.Encrypt([]byte(`{"webpush":{"subject":"mailto:ops@example.com","vapid_public_key":"BPUB_123","vapid_private_key":"BPRIV_SECRET"}}`))
	if err := st.UpdateAppVendorConfigs(ctx, 1, vendorEnc); err != nil {
		t.Fatalf("UpdateAppVendorConfigs: %v", err)
	}
	pubKey, err := engine.GetAppVAPIDPublicKey(ctx, 1)
	if err != nil || pubKey != "BPUB_123" {
		t.Fatalf("GetAppVAPIDPublicKey = (%q, %v), want BPUB_123", pubKey, err)
	}
	if err := engine.RegisterConnectedDevice(ctx, gateway.ConnectedDeviceInfo{
		AppID:      1,
		UserID:     "u-auto",
		DeviceID:   "web-auto-dev",
		Platform:   "web",
		SDKVersion: "web-1.1.0",
		UserAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
		EnvMeta:    map[string]string{"screen": "1440x900"},
	}); err != nil {
		t.Fatalf("RegisterConnectedDevice enrich: %v", err)
	}
	enriched, err := st.GetDevice(ctx, 1, "web-auto-dev")
	if err != nil || enriched.OSName != "macOS" || enriched.BrowserName != "Chrome" || enriched.SDKVersion != "web-1.1.0" {
		t.Fatalf("expected UA-enriched device, got (%+v, %v)", enriched, err)
	}
}

func TestAppCacheTimezoneCacheFreqEvictionAndMultiUserBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// 1. Timezone cache returns consistent *time.Location pointers (falls back to UTC if tzdata absent).
	loc1 := loadTimezoneOrUTC("Asia/Shanghai")
	loc2 := loadTimezoneOrUTC("Asia/Shanghai")
	if loc1 != loc2 {
		t.Fatalf("expected cached location pointer, got %p vs %p", loc1, loc2)
	}
	if _, tzErr := time.LoadLocation("Asia/Shanghai"); tzErr == nil && loc1 == time.UTC {
		t.Fatalf("expected non-UTC location when tzdata is available")
	}

	// 2. MemoryFrequencyLimiter sweeps stale days.
	lim := NewMemoryFrequencyLimiter()
	oldTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, _ = lim.Allow(ctx, 1, "u-old", "UTC", 5, oldTime)
	newTime := oldTime.Add(72 * time.Hour)
	_, _ = lim.Allow(ctx, 1, "u-new", "UTC", 5, newTime)
	lim.mu.Lock()
	countLen := len(lim.counts)
	lim.mu.Unlock()
	if countLen != 1 {
		t.Fatalf("expected stale day entry evicted, got %d entries", countLen)
	}

	// 3. Engine app cache caches secrets and invalidates cleanly.
	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("ff", 32)})
	idGen, _ := snowflake.New(7)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(32)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	eng.SetAppCacheTTL(time.Minute)

	sec1 := []byte("secret-v1-0123456789abcdef012345")
	sec1Enc, _ := ring.Encrypt(sec1)
	_, _ = st.CreateApp(ctx, storage.App{AppID: 1, AppKey: "k-cache", AppSecretEnc: sec1Enc, Name: "Cache", Status: 1})

	_, got1, err := eng.GetAppByKeyWithSecret(ctx, "k-cache")
	if err != nil || string(got1) != string(sec1) {
		t.Fatalf("GetAppByKeyWithSecret = (%s, %v)", got1, err)
	}

	// Rotate secret in store -> cached value stays until invalidated.
	sec2 := []byte("secret-v2-0123456789abcdef012345")
	sec2Enc, _ := ring.Encrypt(sec2)
	_ = st.UpdateAppSecret(ctx, 1, sec2Enc)
	_, stillV1, _ := eng.GetAppByKeyWithSecret(ctx, "k-cache")
	if string(stillV1) != string(sec1) {
		t.Fatalf("expected cached secret before invalidation")
	}
	eng.InvalidateAppCache(1)
	_, nowV2, _ := eng.GetAppByKeyWithSecret(ctx, "k-cache")
	if string(nowV2) != string(sec2) {
		t.Fatalf("expected refreshed secret after invalidation, got %s", nowV2)
	}

	// 4. Multi-user push batches device fetch and caches templates.
	_, _ = st.UpsertTemplate(ctx, storage.Template{
		AppID: 1, TemplateCode: "welcome", Locale: "en-US",
		TitleTpl: "Hi {{name}}", BodyTpl: "Welcome!",
	})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "d-u1", UserID: "u1", Platform: "ios", Vendor: "apns", PushToken: "t1", Locale: "en-US"})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "d-u2", UserID: "u2", Platform: "ios", Vendor: "apns", PushToken: "t2", Locale: "en-US"})
	res, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u1", "u2"},
		TemplateCode: "welcome", Payload: PushPayload{Vars: map[string]string{"name": "Team"}},
	})
	if err != nil || res.OfflineSent != 2 {
		t.Fatalf("multi-user SubmitPush = (%+v, %v), want OfflineSent=2", res, err)
	}
}

func TestSubmitPushSourceAndValidationHardening(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("aa", 32)})
	idGen, _ := snowflake.New(9)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(32)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)

	secEnc, _ := ring.Encrypt([]byte("secret-src-0123456789abcdef012345"))
	_, _ = st.CreateApp(ctx, storage.App{AppID: 1, AppKey: "k-src", AppSecretEnc: secEnc, Name: "Src", Status: 1})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "d1", UserID: "u1", Platform: "web", Vendor: "none"})

	// Default source is SourceAPI (1).
	resAPI, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "API"},
	})
	if err != nil {
		t.Fatalf("SubmitPush default source: %v", err)
	}
	tAPI, _ := st.GetPushTask(ctx, 1, resAPI.TaskID)
	if tAPI.Source != SourceAPI {
		t.Fatalf("task.Source = %d, want %d", tAPI.Source, SourceAPI)
	}

	// Internal SourceWeb (2) and SourceSystem (3) propagate into inbox PushMessage as readable labels.
	resWeb, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, Source: SourceWeb, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "Web", DeepLink: "https://example.com/a"},
	})
	if err != nil {
		t.Fatalf("SubmitPush web source: %v", err)
	}
	tWeb, _ := st.GetPushTask(ctx, 1, resWeb.TaskID)
	if tWeb.Source != SourceWeb {
		t.Fatalf("task.Source = %d, want %d", tWeb.Source, SourceWeb)
	}
	resSys, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, Source: SourceSystem, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "System"},
	})
	if err != nil {
		t.Fatalf("SubmitPush system source: %v", err)
	}
	tSys, _ := st.GetPushTask(ctx, 1, resSys.TaskID)
	if tSys.Source != SourceSystem {
		t.Fatalf("task.Source = %d, want %d", tSys.Source, SourceSystem)
	}
	msgs, _, _, err := eng.SyncUserInbox(ctx, 1, "u1", "d1", 0, 10)
	if err != nil || len(msgs) != 3 || msgs[0].Source != "api" || msgs[1].Source != "web" || msgs[2].Source != "system" {
		t.Fatalf("SyncUserInbox sources mismatch: msgs=%+v err=%v", msgs, err)
	}

	// JSON decoding into PushRequest must ignore caller-supplied source fields.
	var decoded PushRequest
	if err := json.Unmarshal([]byte(`{"source":2,"target_type":"user"}`), &decoded); err != nil {
		t.Fatalf("unmarshal numeric source: %v", err)
	}
	if decoded.Source != 0 {
		t.Fatalf("expected JSON source=2 to be ignored, got %d", decoded.Source)
	}
	if err := json.Unmarshal([]byte(`{"source":"web","target_type":"user"}`), &decoded); err != nil {
		t.Fatalf("unmarshal string source: %v", err)
	}
	if decoded.Source != 0 {
		t.Fatalf("expected JSON source=\"web\" to be ignored, got %d", decoded.Source)
	}

	// Invalid numeric source and unsafe deep_link must be rejected.
	if _, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, Source: storage.TaskSource(99), TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "Bad"},
	}); err == nil {
		t.Fatalf("expected invalid source to fail")
	}
	if _, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, Source: SourceAPI, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "Bad", DeepLink: "javascript:alert(1)"},
	}); err == nil {
		t.Fatalf("expected javascript: deep_link to fail")
	}
	if _, err := eng.SubmitPush(ctx, PushRequest{
		AppID: 1, Source: SourceAPI, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "Hi", Body: "Bad", ImageURL: "ftp://example.com/a.png"},
	}); err == nil {
		t.Fatalf("expected non-http(s) image_url to fail")
	}
}
