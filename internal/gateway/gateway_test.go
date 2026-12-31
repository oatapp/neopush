package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/pkg/protocol"
)

type stubBackend struct {
	mu           sync.Mutex
	secret       []byte
	vapidPubKey  string
	latestSeq    int64
	syncMsgs     []protocol.PushMessage
	topics       map[string][]string
	delivered    []int64
	fallbacks    []int64
	receipts     []protocol.ReceiptReport
	regDevices   []ConnectedDeviceInfo
	fallbackDone chan int64
}

func newStubBackend() *stubBackend {
	return &stubBackend{
		secret:       []byte("test-app-secret-32-bytes-0123456"),
		topics:       make(map[string][]string),
		fallbackDone: make(chan int64, 16),
	}
}

func (s *stubBackend) GetAppSecret(_ context.Context, _ int64) ([]byte, error) {
	return s.secret, nil
}
func (s *stubBackend) RegisterConnectedDevice(_ context.Context, info ConnectedDeviceInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.regDevices = append(s.regDevices, info)
	return nil
}
func (s *stubBackend) GetAppVAPIDPublicKey(_ context.Context, _ int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vapidPubKey, nil
}
func (s *stubBackend) GetUserLatestInboxSeq(_ context.Context, _ int64, _ string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latestSeq, nil
}
func (s *stubBackend) SyncUserInbox(_ context.Context, _ int64, _, _ string, afterSeq int64, _ int) ([]protocol.PushMessage, bool, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.PushMessage
	for _, m := range s.syncMsgs {
		if m.InboxSeq > afterSeq {
			out = append(out, m)
		}
	}
	return out, false, s.latestSeq, nil
}
func (s *stubBackend) SubscribeTopics(_ context.Context, _ int64, userID string, topics []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.topics[userID] = append(s.topics[userID], topics...)
	return nil
}
func (s *stubBackend) UnsubscribeTopics(_ context.Context, _ int64, _ string, _ []string) error {
	return nil
}
func (s *stubBackend) ListUserTopics(_ context.Context, _ int64, userID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.topics[userID]...), nil
}
func (s *stubBackend) RecordDelivered(_ context.Context, _, _, msgID int64, _, _ string) {
	s.mu.Lock()
	s.delivered = append(s.delivered, msgID)
	s.mu.Unlock()
}
func (s *stubBackend) RecordReceipt(_ context.Context, _ int64, _, _ string, report protocol.ReceiptReport) {
	s.mu.Lock()
	s.receipts = append(s.receipts, report)
	s.mu.Unlock()
}
func (s *stubBackend) OnOfflineFallback(_ context.Context, _ int64, _, _ string, msg protocol.PushMessage) {
	s.mu.Lock()
	s.fallbacks = append(s.fallbacks, msg.MsgID)
	s.mu.Unlock()
	select {
	case s.fallbackDone <- msg.MsgID:
	default:
	}
}

func dialAndAuth(t *testing.T, wsURL string, appID int64, userID, deviceID string, secret []byte) (*websocket.Conn, protocol.AuthResp) {
	t.Helper()
	ctx := t.Context()

	tok, err := SignClientToken(ClientClaims{
		AppID:    appID,
		UserID:   userID,
		DeviceID: deviceID,
		Exp:      time.Now().Add(time.Hour).Unix(),
	}, secret)
	if err != nil {
		t.Fatalf("SignClientToken failed: %v", err)
	}

	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	body, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
		AppID:    appID,
		Token:    tok,
		DeviceID: deviceID,
		Platform: "web",
	})
	raw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, Codec: protocol.CodecProto, SeqID: 1},
		Body:   body,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("write auth frame failed: %v", err)
	}
	_, respRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read auth resp failed: %v", err)
	}
	f, err := protocol.DecodeFrame(respRaw)
	if err != nil || f.Header.Cmd != protocol.CmdAuthResp {
		t.Fatalf("unexpected auth resp frame: %+v err=%v", f.Header, err)
	}
	var resp protocol.AuthResp
	if err := protocol.UnmarshalPayload(f.Header.Codec, f.Body, &resp); err != nil || !resp.OK {
		t.Fatalf("auth failed: %+v err=%v", resp, err)
	}
	return ws, resp
}

func TestGatewayAuthHeartbeatTopicQoS1AndFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rt := router.NewMemoryRouter()
	be := newStubBackend()
	be.latestSeq = 5
	be.syncMsgs = []protocol.PushMessage{{MsgID: 900, InboxSeq: 5, Title: "Missed", Body: "Catchup"}}

	gw := New(Options{
		GatewayID:         "gw-test",
		HeartbeatInterval: 2 * time.Second,
		HeartbeatTimeout:  6 * time.Second,
		InflightTimeout:   80 * time.Millisecond,
		DrainTimeout:      200 * time.Millisecond,
	}, rt, be)
	gw.Start(ctx)

	srv := httptest.NewServer(gw)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	ws, authResp := dialAndAuth(t, wsURL, 1, "u1", "dev-1", be.secret)
	defer ws.Close(websocket.StatusNormalClosure, "")
	if authResp.LatestInboxSeq != 5 {
		t.Fatalf("LatestInboxSeq = %d, want 5", authResp.LatestInboxSeq)
	}

	// 1. PING -> PONG
	pingRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdPing, SeqID: 2}})
	_ = ws.Write(ctx, websocket.MessageBinary, pingRaw)
	_, pongRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read pong failed: %v", err)
	}
	pongFrame, _ := protocol.DecodeFrame(pongRaw)
	if pongFrame.Header.Cmd != protocol.CmdPong || pongFrame.Header.SeqID != 2 {
		t.Fatalf("unexpected pong frame: %+v", pongFrame.Header)
	}

	// 2. SUB_REQ -> SUB_RESP & PushToTopic
	subBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.SubReq{Action: "subscribe", Topics: []string{"news"}})
	subRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdSubReq, SeqID: 3}, Body: subBody})
	_ = ws.Write(ctx, websocket.MessageBinary, subRaw)
	_, subRespRaw, _ := ws.Read(ctx)
	subRespFrame, _ := protocol.DecodeFrame(subRespRaw)
	if subRespFrame.Header.Cmd != protocol.CmdSubResp {
		t.Fatalf("expected CmdSubResp, got 0x%02x", byte(subRespFrame.Header.Cmd))
	}
	if n := gw.PushToTopic(1, "news", protocol.PushMessage{MsgID: 77, Title: "Breaking"}); n != 1 {
		t.Fatalf("PushToTopic delivered %d, want 1", n)
	}
	_, topicRaw, _ := ws.Read(ctx)
	topicFrame, _ := protocol.DecodeFrame(topicRaw)
	if topicFrame.Header.Cmd != protocol.CmdPush {
		t.Fatalf("expected CmdPush from topic, got 0x%02x", byte(topicFrame.Header.Cmd))
	}

	// 3. QoS 1 push without ACK -> expect 1 retry with IsDup=true, then offline fallback callback.
	gw.PushToUser(1, "u1", "", protocol.QoS1, protocol.PushMessage{MsgID: 88, TaskID: 1, InboxSeq: 6, Title: "QoS1"})
	_, firstRaw, _ := ws.Read(ctx)
	firstFrame, _ := protocol.DecodeFrame(firstRaw)
	if firstFrame.Header.IsDup {
		t.Fatalf("first QoS1 frame must not have IsDup=true")
	}
	_, retryRaw, _ := ws.Read(ctx)
	retryFrame, _ := protocol.DecodeFrame(retryRaw)
	if !retryFrame.Header.IsDup {
		t.Fatalf("retried QoS1 frame must have IsDup=true")
	}
	select {
	case fbID := <-be.fallbackDone:
		if fbID != 88 {
			t.Fatalf("fallback msg_id = %d, want 88", fbID)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for QoS 1 offline fallback")
	}

	// 4. Graceful shutdown sends RECONNECT frame and completes cleanly.
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- gw.Shutdown(ctx)
	}()
	_, recRaw, err := ws.Read(ctx)
	if err == nil {
		recFrame, _ := protocol.DecodeFrame(recRaw)
		if recFrame.Header.Cmd != protocol.CmdReconnect {
			t.Fatalf("expected CmdReconnect on shutdown, got 0x%02x", byte(recFrame.Header.Cmd))
		}
	}
	_ = ws.Close(websocket.StatusNormalClosure, "reconnecting")
	if err := <-shutdownDone; err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestGatewayRejectsDeviceImpersonation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rt := router.NewMemoryRouter()
	be := newStubBackend()
	gw := New(Options{
		GatewayID:         "gw-impersonate",
		HeartbeatInterval: 2 * time.Second,
		HeartbeatTimeout:  6 * time.Second,
		DrainTimeout:      200 * time.Millisecond,
	}, rt, be)
	gw.Start(ctx)
	defer gw.Shutdown(ctx)

	srv := httptest.NewServer(gw)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Mint token strictly for dev-a, then try to claim dev-b in AUTH_REQ.
	tok, err := SignClientToken(ClientClaims{
		AppID: 1, UserID: "u1", DeviceID: "dev-a", Exp: time.Now().Add(time.Hour).Unix(),
	}, be.secret)
	if err != nil {
		t.Fatalf("SignClientToken: %v", err)
	}

	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	authBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
		AppID: 1, Token: tok, DeviceID: "dev-b", Platform: "ios",
	})
	authRaw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1},
		Body:   authBody,
	})
	_ = ws.Write(ctx, websocket.MessageBinary, authRaw)

	_, respRaw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read auth resp: %v", err)
	}
	respFrame, _ := protocol.DecodeFrame(respRaw)
	var authResp protocol.AuthResp
	_ = protocol.UnmarshalPayload(respFrame.Header.Codec, respFrame.Body, &authResp)
	if authResp.OK {
		t.Fatalf("expected device_id mismatch to be rejected, got OK=true")
	}
}

func TestGatewayOriginAndConnectionLimits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rt := router.NewMemoryRouter()
	be := newStubBackend()
	gw := New(Options{
		GatewayID:              "gw-limits",
		HeartbeatInterval:      2 * time.Second,
		HeartbeatTimeout:       6 * time.Second,
		DrainTimeout:           200 * time.Millisecond,
		AllowedOrigins:         []string{"app.example.com"},
		MaxConnections:         2,
		MaxConnsPerUser:        1,
		MaxUpgradesPerIPPerSec: 0,
	}, rt, be)
	gw.Start(ctx)
	defer gw.Shutdown(ctx)

	srv := httptest.NewServer(gw)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Disallowed cross-origin must be rejected with 403.
	badHdr := http.Header{"Origin": {"https://evil.example.com"}}
	if _, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: badHdr}); err == nil {
		t.Fatal("expected disallowed origin to be rejected")
	} else if resp != nil && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed origin status = %d, want 403", resp.StatusCode)
	}

	// Allowed origin succeeds.
	okHdr := http.Header{"Origin": {"https://app.example.com"}}
	c1, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: okHdr})
	if err != nil {
		t.Fatalf("allowed origin dial failed (resp=%v): %v", resp, err)
	}
	defer c1.CloseNow()
	tok1, _ := SignClientToken(ClientClaims{AppID: 1, UserID: "u1", DeviceID: "d1", Exp: time.Now().Add(time.Hour).Unix()}, be.secret)
	body1, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{AppID: 1, Token: tok1, DeviceID: "d1", Platform: "web"})
	raw1, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1}, Body: body1})
	_ = c1.Write(ctx, websocket.MessageBinary, raw1)
	_, r1, _ := c1.Read(ctx)
	rf1, _ := protocol.DecodeFrame(r1)
	var ar1 protocol.AuthResp
	_ = protocol.UnmarshalPayload(rf1.Header.Codec, rf1.Body, &ar1)
	if !ar1.OK {
		t.Fatalf("expected c1 auth OK, got %+v", ar1)
	}

	// Second device for same user violates MaxConnsPerUser=1.
	c2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("c2 dial failed: %v", err)
	}
	defer c2.CloseNow()
	tok2, _ := SignClientToken(ClientClaims{AppID: 1, UserID: "u1", DeviceID: "d2", Exp: time.Now().Add(time.Hour).Unix()}, be.secret)
	body2, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{AppID: 1, Token: tok2, DeviceID: "d2", Platform: "web"})
	raw2, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1}, Body: body2})
	_ = c2.Write(ctx, websocket.MessageBinary, raw2)
	_, r2, err := c2.Read(ctx)
	if err != nil {
		t.Fatalf("read c2 auth resp failed: %v", err)
	}
	rf2, _ := protocol.DecodeFrame(r2)
	var resp2 protocol.AuthResp
	_ = protocol.UnmarshalPayload(rf2.Header.Codec, rf2.Body, &resp2)
	if resp2.OK {
		t.Fatalf("expected second device for u1 rejected by MaxConnsPerUser=1")
	}

	// Native client (no Origin) for u2 succeeds, hitting MaxConnections=2.
	c3, resp3 := dialAndAuth(t, wsURL, 1, "u2", "d3", be.secret)
	defer c3.CloseNow()
	if !resp3.OK {
		t.Fatalf("expected u2 auth OK, got %+v", resp3)
	}

	// Third concurrent connection must be rejected with 503.
	if _, resp4, err := websocket.Dial(ctx, wsURL, nil); err == nil {
		t.Fatal("expected 3rd connection rejected by MaxConnections=2")
	} else if resp4 != nil && resp4.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("max conns status = %d, want 503", resp4.StatusCode)
	}
}

func TestIPUpgradeLimiter(t *testing.T) {
	t.Parallel()
	lim := newIPUpgradeLimiter(1)
	now := time.Now()
	allowed := 0
	for range 10 {
		if lim.allow("10.0.0.1", now) {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("expected burst=4 allowed upgrades, got %d", allowed)
	}
}

func TestGatewayAutoRegistersConnectedDeviceOnAuth(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rt := router.NewMemoryRouter()
	be := newStubBackend()
	be.vapidPubKey = "BPUB_KEY_TEST"
	gw := New(Options{
		GatewayID:         "gw-autoreg",
		HeartbeatInterval: 10 * time.Second,
		HeartbeatTimeout:  30 * time.Second,
		AllowAnyOrigin:    true,
	}, rt, be)
	gw.Start(ctx)

	ts := httptest.NewServer(gw)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	tok, err := SignClientToken(ClientClaims{
		AppID:    1,
		UserID:   "user-ws",
		DeviceID: "web-auto-1",
		Exp:      time.Now().Add(time.Hour).Unix(),
	}, be.secret)
	if err != nil {
		t.Fatalf("SignClientToken failed: %v", err)
	}

	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": []string{"TestAgent/1.0 (Macintosh; Intel Mac OS X 10_15_7)"}},
	})
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	defer ws.CloseNow()

	body, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.AuthReq{
		AppID:      1,
		Token:      tok,
		DeviceID:   "web-auto-1",
		Platform:   "web",
		Locale:     "en-US",
		Timezone:   "America/New_York",
		AppVersion: "3.0.1",
		OSName:     "macOS",
		SDKVersion: "web-1.1.0",
	})
	raw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, Codec: protocol.CodecJSON, SeqID: 1},
		Body:   body,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("write AUTH_REQ failed: %v", err)
	}
	_, respBytes, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read AUTH_RESP failed: %v", err)
	}
	rf, err := protocol.DecodeFrame(respBytes)
	if err != nil {
		t.Fatalf("decode AUTH_RESP failed: %v", err)
	}
	var authResp protocol.AuthResp
	if err := protocol.UnmarshalPayload(rf.Header.Codec, rf.Body, &authResp); err != nil || !authResp.OK {
		t.Fatalf("AUTH_RESP failed: %+v, err=%v", authResp, err)
	}
	if authResp.VAPIDPublicKey != "BPUB_KEY_TEST" {
		t.Fatalf("expected VAPIDPublicKey in AUTH_RESP, got %q", authResp.VAPIDPublicKey)
	}

	// Valid DEVICE_UPDATE_REQ over authenticated session.
	dndStart, dndEnd := int16(1380), int16(420)
	updBody, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.DeviceUpdateReq{
		Vendor:      "webpush",
		WebPushSub:  []byte(`{"endpoint":"https://push.example/sub","keys":{"p256dh":"p","auth":"a"}}`),
		DNDStartMin: &dndStart,
		DNDEndMin:   &dndEnd,
		EnvMeta:     map[string]string{"screen": "1440x900"},
	})
	updRaw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdDeviceUpdateReq, Codec: protocol.CodecJSON, SeqID: 2},
		Body:   updBody,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, updRaw); err != nil {
		t.Fatalf("write DEVICE_UPDATE_REQ failed: %v", err)
	}
	_, updRespBytes, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read DEVICE_UPDATE_RESP failed: %v", err)
	}
	urf, _ := protocol.DecodeFrame(updRespBytes)
	var updResp protocol.DeviceUpdateResp
	if err := protocol.UnmarshalPayload(urf.Header.Codec, urf.Body, &updResp); err != nil || !updResp.OK || urf.Header.SeqID != 2 {
		t.Fatalf("expected OK DEVICE_UPDATE_RESP seq=2, got (%+v, seq=%d, err=%v)", updResp, urf.Header.SeqID, err)
	}

	// Invalid vendor rejected with OK=false.
	badBody, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.DeviceUpdateReq{Vendor: "INVALID!"})
	badRaw, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdDeviceUpdateReq, Codec: protocol.CodecJSON, SeqID: 3},
		Body:   badBody,
	})
	_ = ws.Write(ctx, websocket.MessageBinary, badRaw)
	_, badRespBytes, _ := ws.Read(ctx)
	brf, _ := protocol.DecodeFrame(badRespBytes)
	var badResp protocol.DeviceUpdateResp
	_ = protocol.UnmarshalPayload(brf.Header.Codec, brf.Body, &badResp)
	if badResp.OK {
		t.Fatalf("expected invalid vendor to be rejected, got %+v", badResp)
	}

	be.mu.Lock()
	defer be.mu.Unlock()
	if len(be.regDevices) != 2 {
		t.Fatalf("expected 2 RegisterConnectedDevice calls, got %d", len(be.regDevices))
	}
	got := be.regDevices[0]
	if got.AppID != 1 || got.UserID != "user-ws" || got.DeviceID != "web-auto-1" || got.Platform != "web" || got.Locale != "en-US" || got.Timezone != "America/New_York" || got.AppVersion != "3.0.1" || got.OSName != "macOS" || !strings.HasPrefix(got.UserAgent, "TestAgent/1.0") {
		t.Fatalf("unexpected auto-registered device payload: %+v", got)
	}
	upd := be.regDevices[1]
	if upd.Vendor != "webpush" || !upd.HasDND || upd.DNDStartMin == nil || *upd.DNDStartMin != 1380 || upd.EnvMeta["screen"] != "1440x900" {
		t.Fatalf("unexpected device update payload: %+v", upd)
	}
}

func TestConnManagerForEachAndInflightCount(t *testing.T) {
	t.Parallel()
	mgr := NewConnManager()
	c1 := &ClientConn{ConnID: "c1", AppID: 1, UserID: "u1", DeviceID: "d1", sendCh: make(chan []byte, 4), closed: make(chan struct{}), inflight: make(map[int64]*inflightEntry)}
	c2 := &ClientConn{ConnID: "c2", AppID: 1, UserID: "u2", DeviceID: "d2", sendCh: make(chan []byte, 4), closed: make(chan struct{}), inflight: make(map[int64]*inflightEntry)}
	mgr.Add(c1, nil)
	mgr.Add(c2, nil)

	seen := map[string]bool{}
	mgr.ForEach(func(cc *ClientConn) {
		seen[cc.ConnID] = true
	})
	if len(seen) != 2 || !seen["c1"] || !seen["c2"] {
		t.Fatalf("ForEach visited %v, want c1 and c2", seen)
	}

	gw := New(Options{GatewayID: "gw-cnt"}, router.NewMemoryRouter(), newStubBackend())
	if !gw.deliverToConn(c1, protocol.QoS1, protocol.PushMessage{MsgID: 101, Title: "t"}) {
		t.Fatalf("expected deliverToConn to enqueue frame")
	}
	if got := c1.inflightCount.Load(); got != 1 {
		t.Fatalf("inflightCount = %d, want 1", got)
	}
	gw.flushInflightFallback(t.Context(), c1)
	if got := c1.inflightCount.Load(); got != 0 {
		t.Fatalf("inflightCount after flush = %d, want 0", got)
	}
}

func TestGatewaySecurityHardening(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("jwt claim bounds nbf iat ttl", func(t *testing.T) {
		t.Parallel()
		secret := []byte("0123456789abcdef0123456789abcdef")
		now := time.Now()
		// Future nbf rejected.
		tokNbf, _ := SignClientToken(ClientClaims{
			AppID: 1, UserID: "u1", DeviceID: "d1",
			Iat: now.Unix(), Nbf: now.Add(5 * time.Minute).Unix(), Exp: now.Add(time.Hour).Unix(),
		}, secret)
		if _, err := VerifyClientToken(tokNbf, secret, now); err == nil {
			t.Fatalf("expected future nbf token rejected")
		}
		// Future iat rejected.
		tokIat, _ := SignClientToken(ClientClaims{
			AppID: 1, UserID: "u1", DeviceID: "d1",
			Iat: now.Add(5 * time.Minute).Unix(), Exp: now.Add(time.Hour).Unix(),
		}, secret)
		if _, err := VerifyClientToken(tokIat, secret, now); err == nil {
			t.Fatalf("expected future iat token rejected")
		}
		// Excessive TTL rejected.
		tokTTL, _ := SignClientToken(ClientClaims{
			AppID: 1, UserID: "u1", DeviceID: "d1",
			Iat: now.Unix(), Exp: now.Add(30 * 24 * time.Hour).Unix(),
		}, secret)
		if _, err := VerifyClientToken(tokTTL, secret, now); err == nil {
			t.Fatalf("expected excessive TTL token rejected")
		}
		// Control char in device_id rejected.
		tokCtrl, _ := SignClientToken(ClientClaims{
			AppID: 1, UserID: "u1", DeviceID: "d1\nbad",
			Iat: now.Unix(), Exp: now.Add(time.Hour).Unix(),
		}, secret)
		if _, err := VerifyClientToken(tokCtrl, secret, now); err == nil {
			t.Fatalf("expected control char in device_id rejected")
		}
	})

	t.Run("per-ip conn cap anonymous and auth failure lockout", func(t *testing.T) {
		t.Parallel()
		rt := router.NewMemoryRouter()
		be := newStubBackend()
		gw := New(Options{
			GatewayID:              "gw-sec",
			HeartbeatInterval:      2 * time.Second,
			HeartbeatTimeout:       6 * time.Second,
			DrainTimeout:           200 * time.Millisecond,
			MaxConnsPerIP:          2,
			MaxAuthFailuresPerIP:   2,
			AuthBlockDuration:      time.Minute,
			MaxUpgradesPerIPPerSec: 0,
			TrustedProxies:         []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		}, rt, be)
		gw.Start(ctx)
		defer gw.Shutdown(ctx)

		srv := httptest.NewServer(gw)
		defer srv.Close()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

		// Anonymous connections share MaxConnsPerIP=2 on spoofed-free peer IP.
		c1, r1 := dialAndAuth(t, wsURL, 1, "", "anon-1", be.secret)
		defer c1.CloseNow()
		c2, r2 := dialAndAuth(t, wsURL, 1, "", "anon-2", be.secret)
		defer c2.CloseNow()
		if !r1.OK || !r2.OK {
			t.Fatalf("expected anonymous conns OK, got %+v %+v", r1, r2)
		}
		if _, resp3, err := websocket.Dial(ctx, wsURL, nil); err == nil {
			t.Fatalf("expected 3rd conn from same IP rejected")
		} else if resp3 != nil && resp3.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("3rd conn status = %d, want 429", resp3.StatusCode)
		}

		// Auth failure lockout using trusted proxy X-Forwarded-For isolates IP 198.51.100.7.
		badHdr := http.Header{"X-Forwarded-For": {"198.51.100.7"}}
		for range 2 {
			bc, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: badHdr})
			if err != nil {
				t.Fatalf("dial for bad auth failed: %v", err)
			}
			// Send compressed AUTH_REQ (must be rejected pre-auth and count as failure).
			authBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
				AppID: 99999, Token: "bad.tok.sig", DeviceID: "dx", Platform: "web",
			})
			raw, _ := protocol.EncodeFrame(protocol.Frame{
				Header: protocol.Header{Cmd: protocol.CmdAuthReq, Compress: protocol.CompressLZ4, SeqID: 1},
				Body:   authBody,
			})
			_ = bc.Write(ctx, websocket.MessageBinary, raw)
			_, _, _ = bc.Read(ctx)
			_ = bc.CloseNow()
		}
		if _, respBlocked, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: badHdr}); err == nil {
			t.Fatalf("expected blocked IP rejected before WS upgrade")
		} else if respBlocked != nil && respBlocked.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("blocked IP status = %d, want 429", respBlocked.StatusCode)
		}
	})

	t.Run("unknown app returns generic unauthorized error and invalid platform rejected", func(t *testing.T) {
		t.Parallel()
		rt := router.NewMemoryRouter()
		be := newStubBackend()
		gw := New(Options{GatewayID: "gw-err", MaxUpgradesPerIPPerSec: 0}, rt, be)
		gw.Start(ctx)
		defer gw.Shutdown(ctx)

		srv := httptest.NewServer(gw)
		defer srv.Close()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer ws.CloseNow()
		body, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.AuthReq{
			AppID: 99999, Token: "a.b.c", DeviceID: "d1", Platform: "web",
		})
		raw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdAuthReq, SeqID: 1}, Body: body})
		_ = ws.Write(ctx, websocket.MessageBinary, raw)
		_, respBytes, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read resp: %v", err)
		}
		rf, _ := protocol.DecodeFrame(respBytes)
		var ar protocol.AuthResp
		_ = protocol.UnmarshalPayload(rf.Header.Codec, rf.Body, &ar)
		if ar.OK || ar.Error != "unauthorized" {
			t.Fatalf("expected generic unauthorized error, got %+v", ar)
		}
	})

	t.Run("violation strike counter disconnects abusive client and validates topics/ack", func(t *testing.T) {
		t.Parallel()
		rt := router.NewMemoryRouter()
		be := newStubBackend()
		gw := New(Options{
			GatewayID:              "gw-strike",
			MaxUpgradesPerIPPerSec: 0,
			MaxFramesPerSec:        1000,
		}, rt, be)
		gw.Start(ctx)
		defer gw.Shutdown(ctx)

		srv := httptest.NewServer(gw)
		defer srv.Close()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

		ws, ar := dialAndAuth(t, wsURL, 1, "u1", "d-abuse", be.secret)
		defer ws.CloseNow()
		if !ar.OK {
			t.Fatalf("auth failed: %+v", ar)
		}

		// Invalid topic name rejected cleanly.
		subBody, _ := protocol.MarshalPayload(protocol.CodecProto, protocol.SubReq{Action: "subscribe", Topics: []string{"bad topic!"}})
		subRaw, _ := protocol.EncodeFrame(protocol.Frame{Header: protocol.Header{Cmd: protocol.CmdSubReq, SeqID: 2}, Body: subBody})
		_ = ws.Write(ctx, websocket.MessageBinary, subRaw)
		_, srBytes, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read SubResp: %v", err)
		}
		srf, _ := protocol.DecodeFrame(srBytes)
		var sr protocol.SubResp
		_ = protocol.UnmarshalPayload(srf.Header.Codec, srf.Body, &sr)
		if sr.OK {
			t.Fatalf("expected invalid topic rejected")
		}

		// Send repeated invalid text frames until strike limit closes the socket.
		closedByServer := false
		for range maxViolationsPerConn + 2 {
			if err := ws.Write(ctx, websocket.MessageText, []byte("not-binary")); err != nil {
				closedByServer = true
				break
			}
			_, _, err := ws.Read(ctx)
			if err != nil {
				closedByServer = true
				break
			}
		}
		if !closedByServer {
			t.Fatalf("expected abusive connection to be closed after violation limit")
		}
	})
}
