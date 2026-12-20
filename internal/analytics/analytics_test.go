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
