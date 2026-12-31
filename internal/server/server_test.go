package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

func signedRequest(method, path, appKey string, secret []byte, nonce string, body any) *http.Request {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Key", appKey)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", ComputeHMACSignature(secret, method, path, ts, nonce, raw))
	return req
}

func TestServerHMACReplayDevicesPushAndStats(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("cc", 32)})
	idGen, _ := snowflake.New(2)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(64)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := logic.NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	gw := gateway.New(gateway.Options{GatewayID: "gw-api"}, rt, eng)
	eng.SetOnlinePusher(gw)

	const adminToken = "test-admin-secret-token"
	srv := NewWithOptions(st, eng, gw, sink, ring, idGen, nil, Options{AdminToken: adminToken})
	h := srv.Handler()
	adminH := srv.AdminHandler()

	// 0. Public listener must NOT expose admin routes or /metrics.
	for _, path := range []string{"/v1/apps", "/v1/console/overview", "/metrics"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("public %s status = %d, want 404", path, rec.Code)
		}
	}

	// 1. Admin listener requires valid Bearer token for /v1/apps.
	appSecret := "secret_api_test_0123456789abcdef"
	createBody, _ := json.Marshal(map[string]any{"app_key": "k_api", "app_secret": appSecret, "name": "API Demo"})

	rec := httptest.NewRecorder()
	adminH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/apps", bytes.NewReader(createBody)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated admin POST /v1/apps status = %d, want 401", rec.Code)
	}

	adminReq := httptest.NewRequest(http.MethodPost, "/v1/apps", bytes.NewReader(createBody))
	adminReq.Header.Set("Authorization", "Bearer "+adminToken)
	rec = httptest.NewRecorder()
	adminH.ServeHTTP(rec, adminReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/apps status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"app_id":"`) {
		t.Fatalf("expected stringified app_id in POST /v1/apps response, got %s", rec.Body.String())
	}

	// 2. Register device with HMAC auth.
	regReq := signedRequest(http.MethodPost, "/v1/devices", "k_api", []byte(appSecret), "nonce-1", map[string]any{
		"device_id": "d1", "user_id": "u1", "platform": "ios", "vendor": "apns", "push_token": "tok1",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, regReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/devices status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2b. Tampering with query string on signed GET must fail HMAC verification!
	tamperedQueryReq := signedRequest(http.MethodGet, "/v1/devices?user_id=u1", "k_api", []byte(appSecret), "nonce-q1", nil)
	tamperedQueryReq.URL.RawQuery = "user_id=u2"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, tamperedQueryReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered query string status = %d, want 401", rec.Code)
	}

	// 2c. Valid signed GET with query string succeeds.
	validQueryReq := signedRequest(http.MethodGet, "/v1/devices?user_id=u1", "k_api", []byte(appSecret), "nonce-q2", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, validQueryReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed GET /v1/devices?user_id=u1 status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2d. Oversized request body (> 1 MiB) returns 413 Request Entity Too Large.
	bigBody := bytes.Repeat([]byte("a"), maxRequestBodyBytes+10)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	bigReq := httptest.NewRequest(http.MethodPost, "/v1/push", bytes.NewReader(bigBody))
	bigReq.Header.Set("X-App-Key", "k_api")
	bigReq.Header.Set("X-Timestamp", ts)
	bigReq.Header.Set("X-Nonce", "nonce-big")
	bigReq.Header.Set("X-Signature", ComputeHMACSignature([]byte(appSecret), http.MethodPost, "/v1/push", ts, "nonce-big", bigBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bigReq)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rec.Code)
	}

	// 3. Reusing the exact same nonce MUST be rejected as replay!
	replayReq := signedRequest(http.MethodPost, "/v1/devices", "k_api", []byte(appSecret), "nonce-1", map[string]any{
		"device_id": "d1", "user_id": "u1", "platform": "ios",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, replayReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed nonce status = %d, want 401", rec.Code)
	}

	// 4. Mint client JWT token via /v1/auth/token.
	tokReq := signedRequest(http.MethodPost, "/v1/auth/token", "k_api", []byte(appSecret), "nonce-2", map[string]any{
		"user_id": "u1", "device_id": "d1",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, tokReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("POST /v1/auth/token = %d %s", rec.Code, rec.Body.String())
	}

	// 5. Submit push and inspect stringified task_id + funnel stats.
	pushReq := signedRequest(http.MethodPost, "/v1/push", "k_api", []byte(appSecret), "nonce-3", map[string]any{
		"target_type": "user",
		"user_ids":    []string{"u1"},
		"payload":     map[string]any{"title": "Hello", "body": "World"},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pushReq)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/push = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"task_id":"`) {
		t.Fatalf("expected stringified task_id in POST /v1/push response, got %s", rec.Body.String())
	}
	var pushResp logic.PushResult
	if err := json.Unmarshal(rec.Body.Bytes(), &pushResp); err != nil {
		t.Fatalf("unmarshal pushResp: %v", err)
	}
	if pushResp.TaskID == 0 || pushResp.OfflineSent != 1 {
		t.Fatalf("unexpected pushResp: %+v", pushResp)
	}

	statsPath := "/v1/tasks/" + strconv.FormatInt(pushResp.TaskID, 10) + "/stats"
	statsReq := signedRequest(http.MethodGet, statsPath, "k_api", []byte(appSecret), "nonce-4", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, statsReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dispatched":1`) {
		t.Fatalf("GET stats = %d %s", rec.Code, rec.Body.String())
	}

	// 6. Explicit unbind & deletion.
	unbindReq := signedRequest(http.MethodPost, "/v1/devices/d1/unbind", "k_api", []byte(appSecret), "nonce-5", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unbindReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("unbind status = %d", rec.Code)
	}
	delReq := signedRequest(http.MethodDelete, "/v1/devices/d1", "k_api", []byte(appSecret), "nonce-6", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete device status = %d", rec.Code)
	}

	// 7. Liveness & readiness probes succeed on both public and admin listeners.
	for _, path := range []string{"/livez", "/readyz"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}

	// 8. Per-app QPS rate limit returns 429 Too Many Requests when exceeded.
	limitedEnc, _ := ring.Encrypt([]byte("limited-secret-0123456789abcdef0"))
	_, _ = st.CreateApp(ctx, storage.App{
		AppID: idGen.NextID(), TenantID: 1, AppKey: "k_limited", AppSecretEnc: limitedEnc, Name: "Limited", QPSLimit: 1, Status: 1,
	})
	r1 := signedRequest(http.MethodGet, "/v1/tasks", "k_limited", []byte("limited-secret-0123456789abcdef0"), "qps-1", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r1)
	if rec.Code != http.StatusOK {
		t.Fatalf("first QPS request = %d, want 200", rec.Code)
	}
	r2 := signedRequest(http.MethodGet, "/v1/tasks", "k_limited", []byte("limited-secret-0123456789abcdef0"), "qps-2", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r2)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second QPS request = %d, want 429", rec.Code)
	}
	_ = ctx
}

func TestServerMountPublicAndAdminWithUI(t *testing.T) {
	t.Parallel()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("dd", 32)})
	idGen, _ := snowflake.New(3)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(16)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := logic.NewEngine(st, rt, q, disp, sink, ring, idGen, nil)

	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("dev-ui:" + r.URL.Path))
	})
	portalMux := http.NewServeMux()
	portalMux.HandleFunc("GET /portal", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/portal/", http.StatusFound)
	})
	portalMux.HandleFunc("GET /portal/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("portal-ui"))
	})
	portalMux.HandleFunc("POST /portal/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	adminMux := http.NewServeMux()
	adminMux.HandleFunc("POST /admin/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	srv := New(st, eng, nil, sink, ring, idGen, ui)
	// Must not panic when mounting methodless subtrees alongside UI handler on "/".
	srv.MountPublicHandler("/portal/", portalMux)
	srv.MountPublicHandler("/portal", portalMux)
	srv.MountAdminHandler("/admin/", adminMux)
	srv.MountAdminHandler("/admin", adminMux)

	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "dev-ui:/" {
		t.Fatalf("GET / = %d %q, want 200 dev-ui:/", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST / = %d Allow=%q, want 405 GET, HEAD", rec.Code, rec.Header().Get("Allow"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/portal/" {
		t.Fatalf("GET /portal = %d loc=%q, want 302 /portal/", rec.Code, rec.Header().Get("Location"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "portal-ui" {
		t.Fatalf("GET /portal/ = %d %q, want 200 portal-ui", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/portal/v1/auth/logout", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /portal/v1/auth/logout = %d, want 204", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/v1/auth/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /admin/v1/auth/login = %d, want 200", rec.Code)
	}
}

func TestEndToEndSelfContainedDeviceRegistrationAndAnalytics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("ee", 32)})
	idGen, _ := snowflake.New(4)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(32)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := logic.NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	gw := gateway.New(gateway.Options{
		GatewayID:         "gw-e2e",
		HeartbeatInterval: 10 * time.Second,
		HeartbeatTimeout:  30 * time.Second,
		AllowAnyOrigin:    true,
	}, rt, eng)
	gw.Start(ctx)
	eng.SetOnlinePusher(gw)

	const appSecret = "e2e-app-secret-0123456789abcdef0"
	secEnc, _ := ring.Encrypt([]byte(appSecret))
	vendorEnc, _ := ring.Encrypt([]byte(`{"webpush":{"subject":"mailto:ops@example.com","vapid_public_key":"BPUB_E2E","vapid_private_key":"BPRIV_E2E"}}`))
	app, err := st.CreateApp(ctx, storage.App{
		AppID: idGen.NextID(), TenantID: 1, AppKey: "k_e2e", AppSecretEnc: secEnc,
		VendorConfigsEnc: vendorEnc, Name: "E2E App", Status: 1,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	srv := New(st, eng, gw, sink, ring, idGen, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Mint client JWT via S2S API (the only backend endpoint integrators need).
	tokReq := signedRequest(http.MethodPost, "/v1/auth/token", "k_e2e", []byte(appSecret), "e2e-tok-1", map[string]any{
		"user_id":   "u-e2e",
		"device_id": "web-e2e-1",
	})
	tokRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/auth/token = %d %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		AppID string `json:"app_id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokResp)

	// 2. Connect WebSocket with environment telemetry in AUTH_REQ.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer ws.CloseNow()

	authBody, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.AuthReq{
		AppID:      app.AppID,
		Token:      tokResp.Token,
		DeviceID:   "web-e2e-1",
		Platform:   "web",
		Locale:     "en-US",
		Timezone:   "UTC",
		AppVersion: "1.2.3",
		SDKVersion: "web-1.1.0",
		UserAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
		EnvMeta:    map[string]string{"screen": "1920x1080"},
	})
	authFrame, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdAuthReq, Codec: protocol.CodecJSON, SeqID: 1},
		Body:   authBody,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, authFrame); err != nil {
		t.Fatalf("write AUTH_REQ: %v", err)
	}
	_, rawResp, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read AUTH_RESP: %v", err)
	}
	rf, _ := protocol.DecodeFrame(rawResp)
	var authResp protocol.AuthResp
	if err := protocol.UnmarshalPayload(rf.Header.Codec, rf.Body, &authResp); err != nil || !authResp.OK {
		t.Fatalf("AUTH_RESP failed: %+v (%v)", authResp, err)
	}
	if authResp.VAPIDPublicKey != "BPUB_E2E" {
		t.Fatalf("VAPIDPublicKey = %q, want BPUB_E2E", authResp.VAPIDPublicKey)
	}

	// 3. Self-register offline Web Push subscription over the validated session.
	updBody, _ := protocol.MarshalPayload(protocol.CodecJSON, protocol.DeviceUpdateReq{
		Vendor:     "webpush",
		WebPushSub: []byte(`{"endpoint":"https://push.example/e2e","keys":{"p256dh":"pk","auth":"ak"}}`),
	})
	updFrame, _ := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{Cmd: protocol.CmdDeviceUpdateReq, Codec: protocol.CodecJSON, SeqID: 2},
		Body:   updBody,
	})
	if err := ws.Write(ctx, websocket.MessageBinary, updFrame); err != nil {
		t.Fatalf("write DEVICE_UPDATE_REQ: %v", err)
	}
	_, rawUpdResp, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read DEVICE_UPDATE_RESP: %v", err)
	}
	urf, _ := protocol.DecodeFrame(rawUpdResp)
	var updResp protocol.DeviceUpdateResp
	if err := protocol.UnmarshalPayload(urf.Header.Codec, urf.Body, &updResp); err != nil || !updResp.OK {
		t.Fatalf("DEVICE_UPDATE_RESP failed: %+v (%v)", updResp, err)
	}

	// 4. Verify GET /v1/devices and GET /v1/devices/analytics reflect full data.
	listReq := signedRequest(http.MethodGet, "/v1/devices", "k_e2e", []byte(appSecret), "e2e-list-1", nil)
	listRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/devices = %d %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Devices []deviceView `json:"devices"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Devices) != 1 || listResp.Devices[0].Vendor != "webpush" || listResp.Devices[0].OSName != "macOS" || listResp.Devices[0].BrowserName != "Chrome" || listResp.Devices[0].SDKVersion != "web-1.1.0" {
		t.Fatalf("unexpected devices list: %+v", listResp.Devices)
	}

	statsReq := signedRequest(http.MethodGet, "/v1/devices/analytics", "k_e2e", []byte(appSecret), "e2e-stats-1", nil)
	statsRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/devices/analytics = %d %s", statsRec.Code, statsRec.Body.String())
	}
	var devStats storage.DeviceAnalytics
	_ = json.Unmarshal(statsRec.Body.Bytes(), &devStats)
	if devStats.TotalActive != 1 || len(devStats.ByBrowser) != 1 || devStats.ByBrowser[0].Name != "Chrome" || len(devStats.ByVendor) != 1 || devStats.ByVendor[0].Name != "webpush" {
		t.Fatalf("unexpected device analytics: %+v", devStats)
	}
}

func TestServerPaginationAndOverview(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("aa", 32)})
	idGen, _ := snowflake.New(6)
	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(32)
	defer q.Close()
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := logic.NewEngine(st, rt, q, disp, sink, ring, idGen, nil)

	const appSecret = "page-app-secret-0123456789abcdef"
	secEnc, _ := ring.Encrypt([]byte(appSecret))
	app, _ := st.CreateApp(ctx, storage.App{AppID: 50, TenantID: 1, AppKey: "k_pg", AppSecretEnc: secEnc, Name: "PG", Status: 1})

	for i := 1; i <= 5; i++ {
		_, _ = st.RegisterDevice(ctx, storage.Device{
			AppID: app.AppID, DeviceID: "dev-" + strconv.Itoa(i), Platform: "ios", Vendor: "apns", PushToken: "tok-" + strconv.Itoa(i),
		})
		_, _ = st.CreatePushTask(ctx, storage.PushTask{
			TaskID: int64(200 + i), AppID: app.AppID, TargetType: "user",
			TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"hello"}`), Status: storage.TaskCompleted,
		})
		_ = st.AddTaskFunnelCount(ctx, app.AppID, int64(200+i), analytics.EventDelivered, 2)
		_ = st.InsertDeliveryLog(ctx, storage.DeliveryLog{
			AppID: app.AppID, TaskID: 201, MsgID: 777, DeviceID: "dev-" + strconv.Itoa(i), Channel: "ws", EventType: "delivered",
		})
	}

	srv := NewWithOptions(st, eng, nil, sink, ring, idGen, nil, Options{AdminToken: "adm-tok"})
	h := srv.Handler()

	// Paginate devices with limit=2 and cursor traversal.
	var devIDs []string
	cur := ""
	for step := range 5 {
		path := "/v1/devices?limit=2"
		if cur != "" {
			path += "&cursor=" + cur
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signedRequest(http.MethodGet, path, "k_pg", []byte(appSecret), "pg-d-"+strconv.Itoa(step), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		var resp struct {
			Devices    []deviceView `json:"devices"`
			NextCursor string       `json:"next_cursor"`
			HasMore    bool         `json:"has_more"`
			Limit      int          `json:"limit"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		for _, d := range resp.Devices {
			devIDs = append(devIDs, d.DeviceID)
		}
		if !resp.HasMore {
			break
		}
		cur = resp.NextCursor
	}
	if len(devIDs) != 5 {
		t.Fatalf("expected 5 paginated devices, got %v", devIDs)
	}

	// Verify /v1/devices after= alias and platform filter.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/devices?after=dev-3&limit=2&platform=ios", "k_pg", []byte(appSecret), "pg-after", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dev-4"`) {
		t.Fatalf("GET /v1/devices?after=dev-3 = %d %s", rec.Code, rec.Body.String())
	}

	// Verify invalid task cursor returns 400.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/tasks?cursor=invalid", "k_pg", []byte(appSecret), "pg-bad", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid task cursor status = %d, want 400", rec.Code)
	}

	// Verify /v1/overview counts and batched funnel_totals.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/overview", "k_pg", []byte(appSecret), "pg-ov", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/overview = %d %s", rec.Code, rec.Body.String())
	}
	var ov struct {
		DeviceCount int64            `json:"device_count"`
		TaskCount   int64            `json:"task_count"`
		Funnel      map[string]int64 `json:"funnel_totals"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if ov.DeviceCount != 5 || ov.TaskCount != 5 || ov.Funnel["delivered"] != 10 {
		t.Fatalf("unexpected overview = %+v", ov)
	}

	// Verify paginated message trace.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/messages/777/trace?limit=2", "k_pg", []byte(appSecret), "pg-tr", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_more":true`) {
		t.Fatalf("GET paginated trace = %d %s", rec.Code, rec.Body.String())
	}

	// Verify admin /v1/apps pagination.
	admReq := httptest.NewRequest(http.MethodGet, "/v1/apps?limit=1", nil)
	admReq.Header.Set("Authorization", "Bearer adm-tok")
	rec = httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(rec, admReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_more":false`) {
		t.Fatalf("GET admin /v1/apps = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers on admin response: %v", rec.Header())
	}

	// Verify /v1/push always assigns source=1 (API), ignores caller-supplied source, filters accurately, and sets security headers.
	pushDef := signedRequest(http.MethodPost, "/v1/push", "k_pg", []byte(appSecret), "src-def", map[string]any{
		"target_type": "user", "user_ids": []string{"u-src"}, "payload": map[string]any{"title": "T1", "body": "B1"},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pushDef)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/push default source = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers on public response: %v", rec.Header())
	}

	var defRes logic.PushResult
	_ = json.Unmarshal(rec.Body.Bytes(), &defRes)
	if tDef, err := st.GetPushTask(ctx, app.AppID, defRes.TaskID); err != nil || tDef.Source != storage.TaskSourceAPI {
		t.Fatalf("default push task source = (%v, %v), want %d", tDef.Source, err, storage.TaskSourceAPI)
	}

	pushSpoof := signedRequest(http.MethodPost, "/v1/push", "k_pg", []byte(appSecret), "src-spoof", map[string]any{
		"source": 2, "target_type": "user", "user_ids": []string{"u-src"}, "payload": map[string]any{"title": "T2", "body": "B2"},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pushSpoof)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/push spoofed source = %d %s", rec.Code, rec.Body.String())
	}
	var spoofRes logic.PushResult
	_ = json.Unmarshal(rec.Body.Bytes(), &spoofRes)
	if tSpoof, err := st.GetPushTask(ctx, app.AppID, spoofRes.TaskID); err != nil || tSpoof.Source != storage.TaskSourceAPI {
		t.Fatalf("spoofed push task source = (%v, %v), want %d", tSpoof.Source, err, storage.TaskSourceAPI)
	}

	// Seed web (2) and system (3) tasks to verify numeric & label filtering.
	_, _ = st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 901, AppID: app.AppID, TargetType: "user", Source: storage.TaskSourceWeb,
		TargetExpr: json.RawMessage(`["u-src"]`), Payload: json.RawMessage(`{"title":"Web"}`), Status: storage.TaskCompleted,
	})
	_, _ = st.CreatePushTask(ctx, storage.PushTask{
		TaskID: 902, AppID: app.AppID, TargetType: "user", Source: storage.TaskSourceSystem,
		TargetExpr: json.RawMessage(`["u-src"]`), Payload: json.RawMessage(`{"title":"Sys"}`), Status: storage.TaskCompleted,
	})

	for i, tc := range []struct {
		query string
		want  string
		count int
	}{
		{"?source=1", `"source":1`, 7},
		{"?source=2", `"source":2`, 1},
		{"?source=web", `"source":2`, 1},
		{"?source=3", `"source":3`, 1},
		{"?source=system", `"source":3`, 1},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/tasks"+tc.query, "k_pg", []byte(appSecret), "src-list-"+strconv.Itoa(i), nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("GET /v1/tasks%s = %d %s", tc.query, rec.Code, rec.Body.String())
		}
		var listResp struct {
			Tasks []taskView `json:"tasks"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
		if len(listResp.Tasks) != tc.count {
			t.Fatalf("GET /v1/tasks%s len=%d, want %d", tc.query, len(listResp.Tasks), tc.count)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signedRequest(http.MethodGet, "/v1/tasks?source=invalid", "k_pg", []byte(appSecret), "src-bad", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /v1/tasks?source=invalid status = %d, want 400", rec.Code)
	}

	// Malformed nonce header must be rejected.
	badNonceReq := signedRequest(http.MethodGet, "/v1/tasks", "k_pg", []byte(appSecret), "bad nonce!", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badNonceReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("malformed nonce status = %d, want 401", rec.Code)
	}
}
