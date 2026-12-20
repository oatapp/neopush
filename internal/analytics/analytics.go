// Package analytics records five-stage delivery funnel events plus failed/revoked terminal states,
// exposes Prometheus metrics, and delivers signed asynchronous webhooks with retries and dead-letter logging.
package analytics

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oatapp/neopush/internal/storage"
)

const (
	// Five primary conversion funnel stages.
	EventAccepted   = "accepted"
	EventDispatched = "dispatched"
	EventDelivered  = "delivered"
	EventDisplayed  = "displayed"
	EventClicked    = "clicked"

	// Two terminal/exception states outside the main conversion funnel.
	EventFailed  = "failed"
	EventRevoked = "revoked"
)

// Event represents a single delivery telemetry record sent through Sink.
type Event struct {
	AppID     int64     `json:"app_id"`
	TaskID    int64     `json:"task_id"`
	MsgID     int64     `json:"msg_id"`
	UserID    string    `json:"user_id,omitempty"`
	DeviceID  string    `json:"device_id"`
	Channel   string    `json:"channel"`
	EventType string    `json:"event_type"`
	ErrorCode string    `json:"error_code,omitempty"`
	ErrorMsg  string    `json:"error_msg,omitempty"`
	LatencyMS int       `json:"latency_ms,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// WebhookTarget resolves an application's webhook endpoint and decrypted HMAC signing secret.
type WebhookTarget struct {
	URL    string
	Secret []byte
}

// WebhookResolver fetches webhook configuration for an appID.
type WebhookResolver func(ctx context.Context, appID int64) (WebhookTarget, bool)

// Sink isolates analytics ingestion so v1 (PostgreSQL + memory/Redis rollup) swaps cleanly to v2 (ClickHouse).
type Sink interface {
	Record(ctx context.Context, ev Event) error
	TaskFunnel(ctx context.Context, appID, taskID int64) (map[string]int64, error)
	MessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]storage.DeliveryLog, error)
}

// Metrics holds lock-free Prometheus counters and gauges exposed at /metrics.
type Metrics struct {
	ActiveConnections atomic.Int64
	EventsAccepted    atomic.Int64
	EventsDispatched  atomic.Int64
	EventsDelivered   atomic.Int64
	EventsDisplayed   atomic.Int64
	EventsClicked     atomic.Int64
	EventsFailed      atomic.Int64
	EventsRevoked     atomic.Int64
	WebhookSuccess    atomic.Int64
	WebhookDeadLetter atomic.Int64
}

// ServeHTTP writes Prometheus text exposition format (version 0.0.4) with zero external dependencies.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprintf(w,
		"# HELP neopush_active_connections Current active long-lived WebSocket connections.\n"+
			"# TYPE neopush_active_connections gauge\n"+
			"neopush_active_connections %d\n"+
			"# HELP neopush_events_total Total push delivery funnel and terminal events.\n"+
			"# TYPE neopush_events_total counter\n"+
			"neopush_events_total{event=\"accepted\"} %d\n"+
			"neopush_events_total{event=\"dispatched\"} %d\n"+
			"neopush_events_total{event=\"delivered\"} %d\n"+
			"neopush_events_total{event=\"displayed\"} %d\n"+
			"neopush_events_total{event=\"clicked\"} %d\n"+
			"neopush_events_total{event=\"failed\"} %d\n"+
			"neopush_events_total{event=\"revoked\"} %d\n"+
			"# HELP neopush_webhooks_total Total webhook callback deliveries.\n"+
			"# TYPE neopush_webhooks_total counter\n"+
			"neopush_webhooks_total{status=\"success\"} %d\n"+
			"neopush_webhooks_total{status=\"dead_letter\"} %d\n",
		m.ActiveConnections.Load(),
		m.EventsAccepted.Load(),
		m.EventsDispatched.Load(),
		m.EventsDelivered.Load(),
		m.EventsDisplayed.Load(),
		m.EventsClicked.Load(),
		m.EventsFailed.Load(),
		m.EventsRevoked.Load(),
		m.WebhookSuccess.Load(),
		m.WebhookDeadLetter.Load(),
	)
}

// DeadLetter records a webhook callback that exhausted all retry attempts.
type DeadLetter struct {
	Event     Event
	URL       string
	LastError string
	FailedAt  time.Time
}

// Service implements Sink, Prometheus metrics, and asynchronous HMAC-signed webhook callbacks.
type Service struct {
	store           storage.Store
	metrics         *Metrics
	webhookResolver WebhookResolver
	httpClient      *http.Client
	webhookCh       chan Event
	maxRetries      int
	baseBackoff     time.Duration

	dlqMu sync.Mutex
	dlq   []DeadLetter

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewService creates an analytics Service backed by store. Call Start(ctx) to enable async webhooks.
func NewService(store storage.Store, resolver WebhookResolver) *Service {
	return &Service{
		store:           store,
		metrics:         &Metrics{},
		webhookResolver: resolver,
		httpClient:      &http.Client{Timeout: 5 * time.Second},
		webhookCh:       make(chan Event, 2048),
		maxRetries:      5,
		baseBackoff:     500 * time.Millisecond,
	}
}

// Metrics returns the Prometheus metrics collector.
func (s *Service) Metrics() *Metrics {
	return s.metrics
}

// Start launches the bounded background webhook delivery worker.
func (s *Service) Start(ctx context.Context) {
	workerCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.wg.Go(func() {
		s.webhookLoop(workerCtx)
	})
}

// Shutdown stops the webhook worker and waits for in-flight callbacks to finish.
func (s *Service) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// DeadLetters returns a snapshot of webhook deliveries that exhausted retries.
func (s *Service) DeadLetters() []DeadLetter {
	s.dlqMu.Lock()
	defer s.dlqMu.Unlock()
	return append([]DeadLetter(nil), s.dlq...)
}

// Record persists the delivery log, increments the task_funnel_stats rollup, updates Prometheus metrics,
// and enqueues an asynchronous webhook notification when configured.
func (s *Service) Record(ctx context.Context, ev Event) error {
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	s.bumpMetric(ev.EventType)

	if err := s.store.InsertDeliveryLog(ctx, storage.DeliveryLog{
		AppID:     ev.AppID,
		TaskID:    ev.TaskID,
		MsgID:     ev.MsgID,
		UserID:    ev.UserID,
		DeviceID:  ev.DeviceID,
		Channel:   ev.Channel,
		EventType: ev.EventType,
		ErrorCode: ev.ErrorCode,
		ErrorMsg:  ev.ErrorMsg,
		LatencyMS: ev.LatencyMS,
		CreatedAt: ev.CreatedAt,
	}); err != nil {
		return fmt.Errorf("analytics: insert delivery log: %w", err)
	}

	if ev.TaskID > 0 {
		if err := s.store.AddTaskFunnelCount(ctx, ev.AppID, ev.TaskID, ev.EventType, 1); err != nil {
			return fmt.Errorf("analytics: increment task funnel: %w", err)
		}
	}

	if s.webhookResolver != nil {
		select {
		case s.webhookCh <- ev:
		default:
			slog.WarnContext(ctx, "webhook queue full, dropping event", "app_id", ev.AppID, "msg_id", ev.MsgID)
		}
	}
	return nil
}

// TaskFunnel returns rollup funnel counts from task_funnel_stats.
func (s *Service) TaskFunnel(ctx context.Context, appID, taskID int64) (map[string]int64, error) {
	return s.store.GetTaskFunnelStats(ctx, appID, taskID)
}

// MessageTrace returns chronological delivery events for msgID with partition pruning.
func (s *Service) MessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]storage.DeliveryLog, error) {
	return s.store.ListMessageTrace(ctx, appID, msgID, since)
}

func (s *Service) bumpMetric(evType string) {
	switch evType {
	case EventAccepted:
		s.metrics.EventsAccepted.Add(1)
	case EventDispatched:
		s.metrics.EventsDispatched.Add(1)
	case EventDelivered:
		s.metrics.EventsDelivered.Add(1)
	case EventDisplayed:
		s.metrics.EventsDisplayed.Add(1)
	case EventClicked:
		s.metrics.EventsClicked.Add(1)
	case EventFailed:
		s.metrics.EventsFailed.Add(1)
	case EventRevoked:
		s.metrics.EventsRevoked.Add(1)
	}
}

func (s *Service) webhookLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.webhookCh:
			s.deliverWebhook(ctx, ev)
		}
	}
}

// SignWebhook computes the X-NeoPush-Signature header value ("sha256=<hex>") over "<ts>.<body>".
func SignWebhook(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) deliverWebhook(ctx context.Context, ev Event) {
	target, ok := s.webhookResolver(ctx, ev.AppID)
	if !ok || target.URL == "" {
		return
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return
	}

	var lastErr string
	backoff := s.baseBackoff
	for attempt := 1; attempt <= s.maxRetries; attempt++ {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
		if err != nil {
			lastErr = err.Error()
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-NeoPush-Timestamp", ts)
		if len(target.Secret) > 0 {
			req.Header.Set("X-NeoPush-Signature", SignWebhook(target.Secret, ts, body))
		}

		resp, err := s.httpClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				s.metrics.WebhookSuccess.Add(1)
				return
			}
			lastErr = fmt.Sprintf("http status %d", resp.StatusCode)
		} else {
			lastErr = err.Error()
		}

		if attempt < s.maxRetries {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff *= 2
		}
	}

	s.metrics.WebhookDeadLetter.Add(1)
	s.dlqMu.Lock()
	s.dlq = append(s.dlq, DeadLetter{
		Event:     ev,
		URL:       target.URL,
		LastError: lastErr,
		FailedAt:  time.Now().UTC(),
	})
	s.dlqMu.Unlock()
	slog.WarnContext(ctx, "webhook delivery exhausted retries", "app_id", ev.AppID, "url", target.URL, "error", lastErr)
}
