package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/pkg/protocol"
)

type registeredConnDevice struct {
	appID      int64
	userID     string
	deviceID   string
	platform   string
	locale     string
	timezone   string
	appVersion string
}

type stubBackend struct {
	mu           sync.Mutex
	secret       []byte
	latestSeq    int64
	syncMsgs     []protocol.PushMessage
	topics       map[string][]string
	delivered    []int64
	fallbacks    []int64
	receipts     []protocol.ReceiptReport
	regDevices   []registeredConnDevice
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
func (s *stubBackend) RegisterConnectedDevice(_ context.Context, appID int64, userID, deviceID, platform, locale, timezone, appVersion string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.regDevices = append(s.regDevices, registeredConnDevice{
		appID:      appID,
		userID:     userID,
		deviceID:   deviceID,
		platform:   platform,
		locale:     locale,
		timezone:   timezone,
		appVersion: appVersion,
	})
	return nil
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

	ws, _, err := websocket.Dial(ctx, wsURL, nil)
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

	be.mu.Lock()
	defer be.mu.Unlock()
	if len(be.regDevices) != 1 {
		t.Fatalf("expected 1 auto-registered device, got %d", len(be.regDevices))
	}
	got := be.regDevices[0]
	if got.appID != 1 || got.userID != "user-ws" || got.deviceID != "web-auto-1" || got.platform != "web" || got.locale != "en-US" || got.timezone != "America/New_York" || got.appVersion != "3.0.1" {
		t.Fatalf("unexpected auto-registered device payload: %+v", got)
	}
}
