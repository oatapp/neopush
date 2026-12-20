package logic

import (
	"context"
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

	// 6. Broadcast defaults to QoS 0 (no user_inbox write amplification).
	resBC, err := engine.SubmitPush(ctx, PushRequest{
		AppID:      1,
		TargetType: "broadcast",
		Payload:    PushPayload{Title: "Announcement", Body: "QoS0"},
	})
	if err != nil || resBC.EffectiveQoS != 0 {
		t.Fatalf("broadcast should default to QoS 0, got %+v err=%v", resBC, err)
	}
}
