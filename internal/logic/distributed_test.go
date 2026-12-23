package logic

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/scheduler"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

func dialAndAuthWS(t *testing.T, ctx context.Context, wsURL string, appID int64, userID, deviceID string, secret []byte) *websocket.Conn {
	t.Helper()
	tok, err := gateway.SignClientToken(gateway.ClientClaims{
		AppID: appID, UserID: userID, DeviceID: deviceID, Exp: time.Now().Add(time.Hour).Unix(),
	}, secret)
	if err != nil {
		t.Fatalf("SignClientToken: %v", err)
	}
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	body, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
		AppID: appID, Token: tok, DeviceID: deviceID, Platform: "web",
	})
	raw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1},
		Body:   body,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	_, respRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read auth resp: %v", err)
	}
	respFrame, _ := protocol.DecodeFrame(respRaw)
	var authResp protocol.AuthResp
	_ = protocol.UnmarshalPayload(respFrame.Header.Codec, respFrame.Body, &authResp)
	if !authResp.OK {
		t.Fatalf("auth failed: %+v", authResp)
	}
	return ws
}

func TestDistributedMultiGatewayBusAndDispatcherE2E(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("ee", 32)})
	idGen, _ := snowflake.New(5)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(256)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	sink.Start(ctx)
	defer sink.Shutdown()

	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})

	secret := []byte("dist-e2e-secret-0123456789abcdef")
	secEnc, _ := ring.Encrypt(secret)
	_, _ = st.CreateApp(ctx, storage.App{AppID: 1, TenantID: 1, AppKey: "dist_app", AppSecretEnc: secEnc, Name: "Dist", Status: 1})

	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "dev-a", UserID: "u1", Platform: "web", Vendor: "none"})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "dev-b", UserID: "u2", Platform: "web", Vendor: "none"})
	_, _ = st.RegisterDevice(ctx, storage.Device{AppID: 1, DeviceID: "dev-c", UserID: "u3", Platform: "ios", Vendor: "apns", PushToken: "apns-tok-3"})

	// Standalone logic engine with NO local gateway pusher (simulates --mode=logic).
	logicEng := NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	logicEng.SetAsyncBulk(true)
	logicEng.SetAsyncVendorDispatch(true)

	// Standalone dispatcher worker (simulates --mode=dispatcher).
	var workerWG sync.WaitGroup
	workerWG.Go(func() {
		logicEng.RunDispatcherWorkers(ctx, 4)
	})

	// Two separate gateway instances (simulates --mode=gateway x2).
	gwA := gateway.New(gateway.Options{GatewayID: "gw-a", HeartbeatInterval: 2 * time.Second, HeartbeatTimeout: 6 * time.Second, DrainTimeout: 200 * time.Millisecond}, rt, logicEng)
	gwB := gateway.New(gateway.Options{GatewayID: "gw-b", HeartbeatInterval: 2 * time.Second, HeartbeatTimeout: 6 * time.Second, DrainTimeout: 200 * time.Millisecond}, rt, logicEng)
	gwA.Start(ctx)
	gwB.Start(ctx)
	gwA.StartBusConsumer(ctx, q)
	gwB.StartBusConsumer(ctx, q)
	defer gwA.Shutdown(context.Background())
	defer gwB.Shutdown(context.Background())

	srvA := httptest.NewServer(gwA)
	defer srvA.Close()
	srvB := httptest.NewServer(gwB)
	defer srvB.Close()

	wsA := dialAndAuthWS(t, ctx, "ws"+strings.TrimPrefix(srvA.URL, "http"), 1, "u1", "dev-a", secret)
	defer wsA.Close(websocket.StatusNormalClosure, "")
	wsB := dialAndAuthWS(t, ctx, "ws"+strings.TrimPrefix(srvB.URL, "http"), 1, "u2", "dev-b", secret)
	defer wsB.Close(websocket.StatusNormalClosure, "")

	// 1. Push to u1 (connected to gw-a) from standalone logic -> routed over bus.GatewayLane("gw-a").
	res1, err := logicEng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u1"},
		Payload: PushPayload{Title: "CrossGW-A", Body: "Hello A"},
	})
	if err != nil || res1.OnlineSent != 1 {
		t.Fatalf("SubmitPush u1 = (%+v, %v), want OnlineSent=1", res1, err)
	}
	readCtx, rCancel := context.WithTimeout(ctx, 2*time.Second)
	_, rawA, err := wsA.Read(readCtx)
	rCancel()
	if err != nil {
		t.Fatalf("wsA did not receive cross-gateway push: %v", err)
	}
	fA, _ := protocol.DecodeFrame(rawA)
	var pmA protocol.PushMessage
	_ = protocol.UnmarshalPayload(fA.Header.Codec, fA.Body, &pmA)
	if pmA.Title != "CrossGW-A" {
		t.Fatalf("wsA got title %q, want CrossGW-A", pmA.Title)
	}

	// 2. Push to u2 (connected to gw-b) from standalone logic -> routed over bus.GatewayLane("gw-b").
	res2, err := logicEng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u2"},
		Payload: PushPayload{Title: "CrossGW-B", Body: "Hello B"},
	})
	if err != nil || res2.OnlineSent != 1 {
		t.Fatalf("SubmitPush u2 = (%+v, %v), want OnlineSent=1", res2, err)
	}
	readCtx2, rCancel2 := context.WithTimeout(ctx, 2*time.Second)
	_, rawB, err := wsB.Read(readCtx2)
	rCancel2()
	if err != nil {
		t.Fatalf("wsB did not receive cross-gateway push: %v", err)
	}
	fB, _ := protocol.DecodeFrame(rawB)
	var pmB protocol.PushMessage
	_ = protocol.UnmarshalPayload(fB.Header.Codec, fB.Body, &pmB)
	if pmB.Title != "CrossGW-B" {
		t.Fatalf("wsB got title %q, want CrossGW-B", pmB.Title)
	}

	// 3. Cross-gateway revoke for u1 arrives as CmdRevoke on wsA.
	if err := logicEng.RevokeMessage(ctx, 1, pmA.MsgID, "u1", "retracted"); err != nil {
		t.Fatalf("RevokeMessage failed: %v", err)
	}
	revCtx, revCancel := context.WithTimeout(ctx, 2*time.Second)
	_, revRaw, err := wsA.Read(revCtx)
	revCancel()
	if err != nil {
		t.Fatalf("wsA did not receive remote revoke: %v", err)
	}
	revFrame, _ := protocol.DecodeFrame(revRaw)
	if revFrame.Header.Cmd != protocol.CmdRevoke {
		t.Fatalf("expected CmdRevoke on wsA, got 0x%02x", revFrame.Header.Cmd)
	}

	// 4. Offline user u3 -> enqueued onto bus.LaneRealtime -> consumed by dispatcher worker -> DryRun vendor push + fallback mark.
	res3, err := logicEng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "user", UserIDs: []string{"u3"},
		Payload: PushPayload{Title: "Offline", Body: "Via Bus Dispatcher"},
	})
	if err != nil || res3.OfflineSent != 1 {
		t.Fatalf("SubmitPush u3 = (%+v, %v), want OfflineSent=1", res3, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stats, _ := sink.TaskFunnel(ctx, 1, res3.TaskID)
		if stats[analytics.EventDispatched] >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	stats3, _ := sink.TaskFunnel(ctx, 1, res3.TaskID)
	if stats3[analytics.EventDispatched] < 1 {
		t.Fatalf("expected dispatcher worker to record vendor dispatched event, got %+v", stats3)
	}

	// 5. Async broadcast returns immediately with status="queued" and executes via scheduler worker.
	resBC, err := logicEng.SubmitPush(ctx, PushRequest{
		AppID: 1, TargetType: "broadcast",
		Payload: PushPayload{Title: "AsyncBC", Body: "Queued"},
	})
	if err != nil || resBC.Status != "queued" {
		t.Fatalf("async broadcast = (%+v, %v), want status=queued", resBC, err)
	}
	sched := scheduler.New(scheduler.Options{OwnerID: "sched-e2e", Workers: 2}, st, logicEng)
	if n, _, err := sched.TickOnce(ctx); err != nil || n != 1 {
		t.Fatalf("scheduler TickOnce = (%d, %v), want (1, nil)", n, err)
	}

	// 6. Reconnecting dev-a on gw-a kicks the previous socket.
	wsA2 := dialAndAuthWS(t, ctx, "ws"+strings.TrimPrefix(srvA.URL, "http"), 1, "u1", "dev-a", secret)
	defer wsA2.Close(websocket.StatusNormalClosure, "")

	kickCtx, kickCancel := context.WithTimeout(ctx, 2*time.Second)
	gotKick := false
	for !gotKick {
		_, r, err := wsA.Read(kickCtx)
		if err != nil {
			// Connection closed by kick is also acceptable.
			gotKick = true
			break
		}
		f, _ := protocol.DecodeFrame(r)
		if f.Header.Cmd == protocol.CmdKick {
			gotKick = true
		}
	}
	kickCancel()
	if !gotKick {
		t.Fatalf("expected stale dev-a socket to be kicked on reconnect")
	}

	cancel()
	workerWG.Wait()
}
