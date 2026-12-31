package dispatcher

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func generateTestP256PEM(t *testing.T) (pemStr, pubB64, rawPrivB64 string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pemStr = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	ecdhPriv, err := priv.ECDH()
	if err != nil {
		t.Fatalf("to ecdh: %v", err)
	}
	pubB64 = base64.RawURLEncoding.EncodeToString(ecdhPriv.PublicKey().Bytes())
	rawPrivB64 = base64.RawURLEncoding.EncodeToString(ecdhPriv.Bytes())
	return pemStr, pubB64, rawPrivB64
}

func TestWebPushVAPIDAndRFC8291MockHTTP(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	_, vapidPub, vapidPriv := generateTestP256PEM(t)
	uaKey, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := make([]byte, 16)
	_, _ = rand.Read(authSecret)

	var gotEncoding, gotAuth string
	var gotBodyLen int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEncoding = r.Header.Get("Content-Encoding")
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBodyLen = len(b)
		w.Header().Set("Location", "https://push.example/msg/1")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	subJSON, _ := json.Marshal(map[string]any{
		"endpoint": srv.URL + "/push/sub1",
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	})

	d := NewDispatcherWithOptions(Options{
		DryRun:               false,
		AllowCustomEndpoints: true,
		HTTPClient:           srv.Client(),
	})
	res, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 10, Vendor: "webpush", WebPushSub: subJSON,
		Title: "Hi", Body: "Encrypted RFC 8291",
		Creds: VendorCredentials{
			WebPush: &WebPushConfig{
				Subject:         "mailto:ops@neopush.dev",
				VAPIDPublicKey:  vapidPub,
				VAPIDPrivateKey: vapidPriv,
			},
		},
	})
	if err != nil {
		t.Fatalf("WebPush Dispatch failed: %v", err)
	}
	if gotEncoding != "aes128gcm" || !strings.HasPrefix(gotAuth, "vapid t=") || gotBodyLen <= 86 || res.VendorMsgID == "" {
		t.Fatalf("unexpected webpush request/res: enc=%q auth=%q bodyLen=%d res=%+v", gotEncoding, gotAuth, gotBodyLen, res)
	}
}

func TestAPNsInvalidTokenCleanupAndFCMRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	p8PEM, _, _ := generateTestP256PEM(t)

	// 1. APNs returns 410 Unregistered -> triggers OnInvalidToken callback.
	apnsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "bearer ") {
			t.Errorf("missing apns bearer jwt")
		}
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
	}))
	defer apnsSrv.Close()

	var cleanedToken atomic.Value
	d := NewDispatcherWithOptions(Options{
		DryRun:               false,
		AllowCustomEndpoints: true,
		HTTPClient:           &http.Client{Timeout: 5 * time.Second},
		Hooks: Hooks{
			OnInvalidToken: func(_ context.Context, _ int64, vendor, token string) {
				cleanedToken.Store(vendor + ":" + token)
			},
		},
	})
	d.baseBackoff = 5 * time.Millisecond

	_, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 11, Vendor: "apns", PushToken: "dead-apns-tok", Title: "Test", Body: "Body",
		Creds: VendorCredentials{
			APNs: &APNsConfig{
				KeyID: "KEY123", TeamID: "TEAM123", BundleID: "dev.neopush.app",
				PrivateKey: p8PEM, Endpoint: apnsSrv.URL,
			},
		},
	})
	if !IsInvalidToken(err) {
		t.Fatalf("expected IsInvalidToken, got %v", err)
	}
	if cleanedToken.Load() != "apns:dead-apns-tok" {
		t.Fatalf("expected invalid token callback, got %v", cleanedToken.Load())
	}

	// 2. FCM fails twice with 503 then succeeds on attempt 3.
	var fcmAttempts atomic.Int32
	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fcmAttempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"status":"UNAVAILABLE"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/p1/messages/m99"}`))
	}))
	defer fcmSrv.Close()

	res, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 12, Vendor: "fcm", PushToken: "fcm-tok", Title: "Hi", Body: "Retry",
		Creds: VendorCredentials{
			FCM: &FCMConfig{ProjectID: "p1", AccessToken: "oauth-tok", Endpoint: fcmSrv.URL},
		},
	})
	if err != nil || res.VendorMsgID != "projects/p1/messages/m99" || fcmAttempts.Load() != 3 {
		t.Fatalf("FCM retry result = (%+v, %v), attempts=%d", res, err, fcmAttempts.Load())
	}
}

func TestHMSXiaomiAndDryRun(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	hmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"80000000","msg":"Success","requestId":"hms-1"}`))
	}))
	defer hmsSrv.Close()

	miSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0,"data":{"id":"mi-1"}}`))
	}))
	defer miSrv.Close()

	d := NewDispatcherWithOptions(Options{
		DryRun:               true,
		AllowCustomEndpoints: true,
		HTTPClient:           &http.Client{Timeout: 5 * time.Second},
	})
	resHMS, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 13, Vendor: "hms", PushToken: "hms-tok", Title: "HMS", Body: "Ok",
		Creds: VendorCredentials{HMS: &HMSConfig{AppID: "100", AccessToken: "t", Endpoint: hmsSrv.URL}},
	})
	if err != nil || resHMS.VendorMsgID != "hms-1" {
		t.Fatalf("HMS = (%+v, %v)", resHMS, err)
	}

	resMi, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 14, Vendor: "xiaomi", PushToken: "mi-tok", Title: "Mi", Body: "Ok",
		Creds: VendorCredentials{Xiaomi: &XiaomiConfig{AppSecret: "sec", PackageName: "dev.neopush", Endpoint: miSrv.URL}},
	})
	if err != nil || resMi.VendorMsgID != "mi-1" {
		t.Fatalf("Xiaomi = (%+v, %v)", resMi, err)
	}

	// DryRun succeeds cleanly when no real credentials are supplied.
	resDry, err := d.Dispatch(ctx, Request{AppID: 1, MsgID: 15, Vendor: "apns", PushToken: "tok", Title: "Dry", Body: "Run"})
	if err != nil || !resDry.DryRun {
		t.Fatalf("DryRun = (%+v, %v), want DryRun=true", resDry, err)
	}
}

func TestDispatcherBlocksCustomEndpointsAndSSRFByDefault(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	p8PEM, vapidPub, vapidPriv := generateTestP256PEM(t)
	uaKey, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := make([]byte, 16)
	_, _ = rand.Read(authSecret)

	d := NewDispatcher(false, Hooks{})

	if _, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 20, Vendor: "apns", PushToken: "tok", Title: "T", Body: "B",
		Creds: VendorCredentials{
			APNs: &APNsConfig{
				KeyID: "K", TeamID: "T", BundleID: "B", PrivateKey: p8PEM,
				Endpoint: "http://169.254.169.254/latest/meta-data",
			},
		},
	}); !IsFatal(err) {
		t.Fatalf("expected Fatal error for custom APNs endpoint by default, got %v", err)
	}

	if _, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 21, Vendor: "fcm", PushToken: "tok", Title: "T", Body: "B",
		Creds: VendorCredentials{
			FCM: &FCMConfig{
				ProjectID: "p1", AccessToken: "tok",
				Endpoint: "http://127.0.0.1:8080/internal",
			},
		},
	}); !IsFatal(err) {
		t.Fatalf("expected Fatal error for custom FCM endpoint by default, got %v", err)
	}

	subJSON, _ := json.Marshal(map[string]any{
		"endpoint": "https://169.254.169.254/push/sub",
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	})
	if _, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 22, Vendor: "webpush", WebPushSub: subJSON, Title: "T", Body: "B",
		Creds: VendorCredentials{
			WebPush: &WebPushConfig{
				Subject: "mailto:ops@neopush.dev", VAPIDPublicKey: vapidPub, VAPIDPrivateKey: vapidPriv,
			},
		},
	}); !IsInvalidToken(err) {
		t.Fatalf("expected InvalidToken error for SSRF webpush endpoint, got %v", err)
	}
}

func TestFCMAndHMSOAuth2RefreshAndWebPushDeviceCleanup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// 1. FCM OAuth2 RS256 service account mint + 401 token-expired refresh retry.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))

	var fcmTokenCalls atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := fcmTokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-` + string(rune('0'+n)) + `","expires_in":3600}`))
	}))
	defer oauthSrv.Close()

	var fcmSendCalls atomic.Int32
	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fcmSendCalls.Add(1) == 1 {
			// Simulate expired access token on first call.
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"status":"UNAUTHENTICATED"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok-2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/p1/messages/refreshed"}`))
	}))
	defer fcmSrv.Close()

	// 2. HMS OAuth2 client_credentials mint + 80200003 refresh retry.
	var hmsTokenCalls atomic.Int32
	hmsOAuthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := hmsTokenCalls.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"hms-tok-` + string(rune('0'+n)) + `","expires_in":3600}`))
	}))
	defer hmsOAuthSrv.Close()

	var hmsSendCalls atomic.Int32
	hmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hmsSendCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":"80200003","msg":"OAuth Token Expired"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"80000000","msg":"Success","requestId":"hms-ok"}`))
	}))
	defer hmsSrv.Close()

	// 3. Web Push 410 Gone triggers OnInvalidDevice even when PushToken is empty.
	wpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer wpSrv.Close()

	var cleanedDevice atomic.Value
	d := NewDispatcherWithOptions(Options{
		DryRun:               false,
		AllowCustomEndpoints: true,
		HTTPClient:           &http.Client{Timeout: 5 * time.Second},
		Hooks: Hooks{
			OnInvalidDevice: func(_ context.Context, _ int64, deviceID, vendor string) {
				cleanedDevice.Store(vendor + ":" + deviceID)
			},
		},
	})
	d.baseBackoff = 5 * time.Millisecond

	saJSON, _ := json.Marshal(map[string]string{
		"project_id":   "p1",
		"client_email": "fcm@p1.iam.gserviceaccount.com",
		"private_key":  rsaPEM,
		"token_uri":    oauthSrv.URL,
	})
	resFCM, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 30, DeviceID: "d-fcm", Vendor: "fcm", PushToken: "tok", Title: "OAuth", Body: "Refresh",
		Creds: VendorCredentials{FCM: &FCMConfig{ServiceAccountJSON: string(saJSON), Endpoint: fcmSrv.URL}},
	})
	if err != nil || resFCM.VendorMsgID != "projects/p1/messages/refreshed" || fcmTokenCalls.Load() != 2 {
		t.Fatalf("FCM OAuth refresh = (%+v, %v), tokenCalls=%d", resFCM, err, fcmTokenCalls.Load())
	}

	resHMS, err := d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 31, DeviceID: "d-hms", Vendor: "hms", PushToken: "tok", Title: "HMS", Body: "Refresh",
		Creds: VendorCredentials{HMS: &HMSConfig{AppID: "100", ClientID: "cid", ClientSecret: "csec", TokenURL: hmsOAuthSrv.URL, Endpoint: hmsSrv.URL}},
	})
	if err != nil || resHMS.VendorMsgID != "hms-ok" || hmsTokenCalls.Load() != 2 {
		t.Fatalf("HMS OAuth refresh = (%+v, %v), tokenCalls=%d", resHMS, err, hmsTokenCalls.Load())
	}

	_, vapidPub, vapidPriv := generateTestP256PEM(t)
	uaKey, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := make([]byte, 16)
	_, _ = rand.Read(authSecret)
	subJSON, _ := json.Marshal(map[string]any{
		"endpoint": wpSrv.URL + "/sub",
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	})
	_, err = d.Dispatch(ctx, Request{
		AppID: 1, MsgID: 32, DeviceID: "dev-wp-1", Vendor: "webpush", WebPushSub: subJSON, Title: "Gone", Body: "Sub",
		Creds: VendorCredentials{WebPush: &WebPushConfig{Subject: "mailto:ops@neopush.dev", VAPIDPublicKey: vapidPub, VAPIDPrivateKey: vapidPriv}},
	})
	if !IsInvalidToken(err) || cleanedDevice.Load() != "webpush:dev-wp-1" {
		t.Fatalf("WebPush 410 cleanup failed: err=%v cleaned=%v", err, cleanedDevice.Load())
	}
}

type flakyStubProvider struct {
	name string
	fn   func(ctx context.Context) (Result, error)
}

func (f *flakyStubProvider) Name() string                                        { return f.name }
func (f *flakyStubProvider) Send(ctx context.Context, _ Request) (Result, error) { return f.fn(ctx) }

func TestParseRetryAfterAndCircuitBreaker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if got := parseRetryAfter("12"); got != 12*time.Second {
		t.Fatalf("parseRetryAfter(12) = %v, want 12s", got)
	}
	if got := parseRetryAfter("120"); got != maxParsedRetryAfter {
		t.Fatalf("parseRetryAfter(120) = %v, want %v", got, maxParsedRetryAfter)
	}
	if got := parseRetryAfter("invalid"); got != 0 {
		t.Fatalf("parseRetryAfter(invalid) = %v, want 0", got)
	}
	httpDate := time.Now().Add(5 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate); got <= 0 || got > 6*time.Second {
		t.Fatalf("parseRetryAfter(httpDate) = %v, want (0, 6s]", got)
	}

	var calls atomic.Int32
	shouldFail := true
	d := NewDispatcherWithOptions(Options{
		CircuitBreakerThreshold: 2,
		CircuitBreakerCooldown:  60 * time.Millisecond,
	})
	d.baseBackoff = 5 * time.Millisecond
	d.Register(&flakyStubProvider{
		name: "stub",
		fn: func(_ context.Context) (Result, error) {
			calls.Add(1)
			if shouldFail {
				return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: "stub", StatusCode: 503, Code: "down"}
			}
			return Result{VendorMsgID: "ok"}, nil
		},
	})

	// First dispatch fails twice -> opens breaker.
	if _, err := d.Dispatch(ctx, Request{Vendor: "stub"}); !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	callsAfterOpen := calls.Load()

	// Next dispatch must fail fast with circuit_open without calling provider.
	_, err := d.Dispatch(ctx, Request{Vendor: "stub"})
	if err == nil || !strings.Contains(err.Error(), "circuit_open") || calls.Load() != callsAfterOpen {
		t.Fatalf("expected circuit_open fast fail, err=%v calls=%d/%d", err, calls.Load(), callsAfterOpen)
	}

	// After cooldown, half-open probe succeeds and closes breaker.
	shouldFail = false
	time.Sleep(80 * time.Millisecond)
	res, err := d.Dispatch(ctx, Request{Vendor: "stub"})
	if err != nil || res.VendorMsgID != "ok" {
		t.Fatalf("expected half-open probe success, got (%+v, %v)", res, err)
	}
}

func TestDispatcherLargeRetryAfterSkipsInlineSleep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var hookedDelay time.Duration
	d := NewDispatcherWithOptions(Options{
		Hooks: Hooks{
			OnRetryable: func(_ context.Context, _ Request, _ int, delay time.Duration) {
				hookedDelay = delay
			},
		},
	})
	d.Register(&flakyStubProvider{
		name: "ratelimited",
		fn: func(_ context.Context) (Result, error) {
			return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: "ratelimited", StatusCode: 429, RetryAfter: 30 * time.Second}
		},
	})
	start := time.Now()
	_, err := d.Dispatch(ctx, Request{Vendor: "ratelimited"})
	if !IsRetryable(err) || time.Since(start) > time.Second || hookedDelay != 30*time.Second {
		t.Fatalf("expected fast return with RetryAfter hook, err=%v dur=%v hooked=%v", err, time.Since(start), hookedDelay)
	}
}

func TestDispatcherPropagatesSourceAcrossVendors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	p8PEM, _, _ := generateTestP256PEM(t)

	var gotAPNs, gotFCM, gotHMS map[string]any
	var gotXiaomi string

	apnsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotAPNs)
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotFCM)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"m1"}`))
	}))
	defer fcmSrv.Close()

	hmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotHMS)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"80000000","requestId":"r1"}`))
	}))
	defer hmsSrv.Close()

	miSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotXiaomi = string(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0,"data":{"id":"mi-1"}}`))
	}))
	defer miSrv.Close()

	d := NewDispatcherWithOptions(Options{AllowCustomEndpoints: true, HTTPClient: &http.Client{Timeout: 5 * time.Second}})

	if _, err := d.Dispatch(ctx, Request{
		MsgID: 1, TaskID: 2, Vendor: "apns", PushToken: "t", Title: "T", Body: "B", Source: "web",
		Creds: VendorCredentials{APNs: &APNsConfig{KeyID: "K", TeamID: "T", BundleID: "B", PrivateKey: p8PEM, Endpoint: apnsSrv.URL}},
	}); err != nil || gotAPNs["source"] != "web" {
		t.Fatalf("APNs source = %v, err=%v", gotAPNs["source"], err)
	}

	if _, err := d.Dispatch(ctx, Request{
		MsgID: 1, TaskID: 2, Vendor: "fcm", PushToken: "t", Title: "T", Body: "B", Source: "api",
		Extra: map[string]string{"source": "spoofed"},
		Creds: VendorCredentials{FCM: &FCMConfig{ProjectID: "p1", AccessToken: "tok", Endpoint: fcmSrv.URL}},
	}); err != nil {
		t.Fatalf("FCM dispatch: %v", err)
	}
	fcmData := gotFCM["message"].(map[string]any)["data"].(map[string]any)
	if fcmData["source"] != "api" {
		t.Fatalf("FCM data.source = %v, want api (must override extra)", fcmData["source"])
	}

	if _, err := d.Dispatch(ctx, Request{
		MsgID: 1, TaskID: 2, Vendor: "hms", PushToken: "t", Title: "T", Body: "B", Source: "web",
		Creds: VendorCredentials{HMS: &HMSConfig{AppID: "123", AccessToken: "tok", Endpoint: hmsSrv.URL}},
	}); err != nil {
		t.Fatalf("HMS dispatch: %v", err)
	}
	hmsDataStr := gotHMS["message"].(map[string]any)["data"].(string)
	if !strings.Contains(hmsDataStr, `"source":"web"`) {
		t.Fatalf("HMS message.data = %s, want source=web", hmsDataStr)
	}

	if _, err := d.Dispatch(ctx, Request{
		MsgID: 1, TaskID: 2, Vendor: "xiaomi", PushToken: "t", Title: "T", Body: "B", Source: "web",
		Creds: VendorCredentials{Xiaomi: &XiaomiConfig{AppSecret: "s", PackageName: "dev.np", Endpoint: miSrv.URL}},
	}); err != nil || !strings.Contains(gotXiaomi, "extra.source=web") {
		t.Fatalf("Xiaomi body = %q, err=%v", gotXiaomi, err)
	}
}
