package analytics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oatapp/neopush/internal/storage"
)

func TestAnalyticsFunnelMetricsAndWebhookSigningRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storage.NewMemoryStore()

	secret := []byte("whsec_test_123")
	var attempts atomic.Int32
	var sigValid atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get("X-NeoPush-Timestamp")
		sig := r.Header.Get("X-NeoPush-Signature")
		if sig == SignWebhook(secret, ts, body) {
			sigValid.Store(true)
		}
		if attempts.Add(1) < 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := NewService(st, func(_ context.Context, _ int64) (WebhookTarget, bool) {
		return WebhookTarget{URL: srv.URL, Secret: secret}, true
	})
	svc.httpClient = srv.Client()
	svc.allowUnsafeWebhooks = true
	svc.baseBackoff = 10 * time.Millisecond
	svc.Start(ctx)
	defer svc.Shutdown()

	for _, ev := range []string{EventAccepted, EventDispatched, EventDelivered, EventDisplayed, EventClicked} {
		if err := svc.Record(ctx, Event{
			AppID: 1, TaskID: 100, MsgID: 500, UserID: "u1", DeviceID: "d1", Channel: "ws", EventType: ev,
		}); err != nil {
			t.Fatalf("Record(%s) failed: %v", ev, err)
		}
	}

	stats, err := svc.TaskFunnel(ctx, 1, 100)
	if err != nil {
		t.Fatalf("TaskFunnel failed: %v", err)
	}
	if stats[EventAccepted] != 1 || stats[EventClicked] != 1 {
		t.Fatalf("unexpected funnel stats: %+v", stats)
	}

	// Wait for webhook retry to succeed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.Metrics().WebhookSuccess.Load() == 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if svc.Metrics().WebhookSuccess.Load() == 0 || !sigValid.Load() {
		t.Fatalf("expected signed webhook success after retry, attempts=%d sigValid=%v", attempts.Load(), sigValid.Load())
	}

	// Verify Prometheus exposition format.
	rec := httptest.NewRecorder()
	svc.Metrics().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `neopush_events_total{event="clicked"} 1`) {
		t.Fatalf("metrics output missing clicked counter: %s", rec.Body.String())
	}
}

func TestAnalyticsWebhookBlocksSSRFByDefault(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storage.NewMemoryStore()

	svc := NewService(st, func(_ context.Context, _ int64) (WebhookTarget, bool) {
		return WebhookTarget{URL: "https://169.254.169.254/hook", Secret: []byte("s")}, true
	})
	svc.Start(ctx)
	defer svc.Shutdown()

	if err := svc.Record(ctx, Event{
		AppID: 1, TaskID: 1, MsgID: 1, DeviceID: "d1", Channel: "ws", EventType: EventAccepted,
	}); err != nil {
		t.Fatalf("Record failed: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.Metrics().WebhookDeadLetter.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if svc.Metrics().WebhookDeadLetter.Load() != 1 {
		t.Fatalf("expected SSRF webhook to be rejected into DLQ immediately, got dlq=%d", svc.Metrics().WebhookDeadLetter.Load())
	}
}

type failBatchOnceStore struct {
	*storage.MemoryStore
}

func (f *failBatchOnceStore) BatchInsertDeliveryLogs(_ context.Context, _ []storage.DeliveryLog) error {
	return context.DeadlineExceeded
}

func TestAnalyticsBatchFallbackReplayAndNonBlockingWebhook(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := &failBatchOnceStore{MemoryStore: storage.NewMemoryStore()}
	var gotEventID string
	var healthyDelivered atomic.Int32
	var slowAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "slow") {
			slowAttempts.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if strings.Contains(string(body), `"event_id"`) {
			gotEventID = "present"
		}
		healthyDelivered.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := NewService(st, func(_ context.Context, appID int64) (WebhookTarget, bool) {
		if appID == 1 {
			return WebhookTarget{URL: srv.URL + "/slow", Secret: []byte("s")}, true
		}
		return WebhookTarget{URL: srv.URL + "/ok", Secret: []byte("s")}, true
	})
	svc.httpClient = srv.Client()
	svc.allowUnsafeWebhooks = true
	svc.baseBackoff = 500 * time.Millisecond
	svc.maxRetries = 2
	svc.Start(ctx)
	defer svc.Shutdown()

	// App 1 fails and enters non-blocking retry; App 2 must deliver immediately without waiting.
	for range 12 {
		_ = svc.Record(ctx, Event{AppID: 1, TaskID: 10, MsgID: 1, DeviceID: "d1", Channel: "ws", EventType: EventAccepted})
	}
	_ = svc.Record(ctx, Event{AppID: 2, TaskID: 20, MsgID: 2, DeviceID: "d2", Channel: "ws", EventType: EventAccepted})

	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) && healthyDelivered.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if healthyDelivered.Load() != 1 || gotEventID != "present" {
		t.Fatalf("expected healthy webhook delivered quickly with event_id, delivered=%d event_id=%q", healthyDelivered.Load(), gotEventID)
	}

	// Flush must fall back to per-record insert when BatchInsertDeliveryLogs fails.
	traceDeadline := time.Now().Add(2 * time.Second)
	var trace []storage.DeliveryLog
	var err error
	for time.Now().Before(traceDeadline) {
		trace, err = st.ListMessageTrace(ctx, 2, 2, time.Now().Add(-time.Hour))
		if err == nil && len(trace) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || len(trace) != 1 {
		t.Fatalf("expected per-record fallback trace for msg 2, got len=%d err=%v", len(trace), err)
	}

	// ReplayWebhook against healthy app succeeds.
	if err := svc.ReplayWebhook(ctx, storage.WebhookDeadLetter{AppID: 2, Payload: []byte(`{"event_id":"replayed"}`)}); err != nil {
		t.Fatalf("ReplayWebhook failed: %v", err)
	}

	// Prometheus output includes new durability/bus gauges & counters.
	rec := httptest.NewRecorder()
	svc.Metrics().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, needle := range []string{"neopush_analytics_dropped_total", "neopush_bus_backpressure_total", "neopush_bus_dlq_total", "neopush_webhook_queue_depth"} {
		if !strings.Contains(body, needle) {
			t.Fatalf("metrics output missing %q", needle)
		}
	}
}
