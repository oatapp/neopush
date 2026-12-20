package dispatcher

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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

	d := NewDispatcher(false, Hooks{})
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
	d := NewDispatcher(false, Hooks{
		OnInvalidToken: func(_ context.Context, _ int64, vendor, token string) {
			cleanedToken.Store(vendor + ":" + token)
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

	d := NewDispatcher(true, Hooks{})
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
