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

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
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

	srv := New(st, eng, gw, sink, ring, idGen, nil)
	h := srv.Handler()

	// 1. Create app via POST /v1/apps.
	appSecret := "secret_api_test_0123456789abcdef"
	createBody, _ := json.Marshal(map[string]any{"app_key": "k_api", "app_secret": appSecret, "name": "API Demo"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/apps", bytes.NewReader(createBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/apps status = %d body=%s", rec.Code, rec.Body.String())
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

	// 5. Submit push and inspect funnel stats.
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
	var pushResp logic.PushResult
	_ = json.Unmarshal(rec.Body.Bytes(), &pushResp)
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

	// 6. Explicit unbind & GDPR deletion.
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
	_ = ctx
}
