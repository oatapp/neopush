// Package analytics records five-stage delivery funnel events plus failed/revoked terminal states,
// exposes Prometheus metrics, and delivers signed asynchronous webhooks with retries and persisted dead-letter logging.
package analytics

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oatapp/neopush/internal/netguard"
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

	maxInMemoryDLQ       = 1000
	webhookWorkerCount   = 8
	perTenantMaxInFlight = 2
	batchFlushSize       = 256
	batchFlushInterval   = 250 * time.Millisecond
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

// Sink isolates analytics ingestion so v1 (PostgreSQL batched CopyFrom) swaps cleanly to v2 (ClickHouse).
type Sink interface {
	Record(ctx context.Context, ev Event) error
	TaskFunnel(ctx context.Context, appID, taskID int64) (map[string]int64, error)
	MessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]storage.DeliveryLog, error)
}

// PoolStats reports PostgreSQL connection pool metrics for Prometheus scraping.
type PoolStats struct {
	Acquired int32
	Idle     int32
	Total    int32
}

// Metrics holds Prometheus counters, gauges, and latency histograms exposed at /metrics.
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

	// Vendor dispatch latency histogram buckets (<=50ms, <=200ms, <=500ms, <=2000ms, +Inf).
	VendorLatLe50   atomic.Int64
	VendorLatLe200  atomic.Int64
	VendorLatLe500  atomic.Int64
	VendorLatLe2000 atomic.Int64
	VendorLatCount  atomic.Int64
	VendorLatSumMS  atomic.Int64

	// HTTP request counters.
	HTTPRequests2xx atomic.Int64
	HTTPRequests4xx atomic.Int64
	HTTPRequests5xx atomic.Int64
	HTTPLatSumMS    atomic.Int64
	HTTPLatCount    atomic.Int64

	mu           sync.RWMutex
	vendorOK     map[string]int64
	vendorFailed map[string]int64
	poolStatsFn  func() PoolStats
}

// ObserveVendor records per-vendor dispatch success/failure and latency histogram buckets.
func (m *Metrics) ObserveVendor(vendor string, latencyMS int, ok bool) {
	if vendor == "" || vendor == "ws" {
		return
	}
	m.mu.Lock()
	if m.vendorOK == nil {
		m.vendorOK = make(map[string]int64)
		m.vendorFailed = make(map[string]int64)
	}
	if ok {
		m.vendorOK[vendor]++
	} else {
		m.vendorFailed[vendor]++
	}
	m.mu.Unlock()

	if latencyMS >= 0 {
		if latencyMS <= 50 {
			m.VendorLatLe50.Add(1)
		}
		if latencyMS <= 200 {
			m.VendorLatLe200.Add(1)
		}
		if latencyMS <= 500 {
			m.VendorLatLe500.Add(1)
		}
		if latencyMS <= 2000 {
			m.VendorLatLe2000.Add(1)
		}
		m.VendorLatCount.Add(1)
		m.VendorLatSumMS.Add(int64(latencyMS))
	}
}

// ObserveHTTP records HTTP response status class and duration.
func (m *Metrics) ObserveHTTP(status int, dur time.Duration) {
	switch {
	case status >= 500:
		m.HTTPRequests5xx.Add(1)
	case status >= 400:
		m.HTTPRequests4xx.Add(1)
	default:
		m.HTTPRequests2xx.Add(1)
	}
	m.HTTPLatCount.Add(1)
	m.HTTPLatSumMS.Add(dur.Milliseconds())
}

// SetPoolStatsFunc registers a callback to scrape PostgreSQL pool utilization.
func (m *Metrics) SetPoolStatsFunc(fn func() PoolStats) {
	m.mu.Lock()
	m.poolStatsFn = fn
	m.mu.Unlock()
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
			"neopush_webhooks_total{status=\"dead_letter\"} %d\n"+
			"# HELP neopush_http_requests_total Total HTTP requests by status class.\n"+
			"# TYPE neopush_http_requests_total counter\n"+
			"neopush_http_requests_total{class=\"2xx\"} %d\n"+
			"neopush_http_requests_total{class=\"4xx\"} %d\n"+
			"neopush_http_requests_total{class=\"5xx\"} %d\n"+
			"# HELP neopush_http_request_duration_ms_sum Total HTTP request duration in ms.\n"+
			"# TYPE neopush_http_request_duration_ms_sum counter\n"+
			"neopush_http_request_duration_ms_sum %d\n"+
			"neopush_http_request_duration_ms_count %d\n"+
			"# HELP neopush_vendor_dispatch_latency_ms Vendor push dispatch latency histogram in ms.\n"+
			"# TYPE neopush_vendor_dispatch_latency_ms histogram\n"+
			"neopush_vendor_dispatch_latency_ms_bucket{le=\"50\"} %d\n"+
			"neopush_vendor_dispatch_latency_ms_bucket{le=\"200\"} %d\n"+
			"neopush_vendor_dispatch_latency_ms_bucket{le=\"500\"} %d\n"+
			"neopush_vendor_dispatch_latency_ms_bucket{le=\"2000\"} %d\n"+
			"neopush_vendor_dispatch_latency_ms_bucket{le=\"+Inf\"} %d\n"+
			"neopush_vendor_dispatch_latency_ms_sum %d\n"+
			"neopush_vendor_dispatch_latency_ms_count %d\n",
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
		m.HTTPRequests2xx.Load(),
		m.HTTPRequests4xx.Load(),
		m.HTTPRequests5xx.Load(),
		m.HTTPLatSumMS.Load(),
		m.HTTPLatCount.Load(),
		m.VendorLatLe50.Load(),
		m.VendorLatLe200.Load(),
		m.VendorLatLe500.Load(),
		m.VendorLatLe2000.Load(),
		m.VendorLatCount.Load(),
		m.VendorLatSumMS.Load(),
		m.VendorLatCount.Load(),
	)

	m.mu.RLock()
	vendors := make([]string, 0, len(m.vendorOK)+len(m.vendorFailed))
	seen := make(map[string]struct{})
	for v := range m.vendorOK {
		seen[v] = struct{}{}
		vendors = append(vendors, v)
	}
	for v := range m.vendorFailed {
		if _, ok := seen[v]; !ok {
			vendors = append(vendors, v)
		}
	}
	slices.Sort(vendors)
	for _, v := range vendors {
		_, _ = fmt.Fprintf(w, "neopush_vendor_dispatch_total{vendor=%q,status=\"ok\"} %d\n", v, m.vendorOK[v])
		_, _ = fmt.Fprintf(w, "neopush_vendor_dispatch_total{vendor=%q,status=\"failed\"} %d\n", v, m.vendorFailed[v])
	}
	poolFn := m.poolStatsFn
	m.mu.RUnlock()

	if poolFn != nil {
		ps := poolFn()
		_, _ = fmt.Fprintf(w,
			"# HELP neopush_pg_pool_connections PostgreSQL connection pool counts.\n"+
				"# TYPE neopush_pg_pool_connections gauge\n"+
				"neopush_pg_pool_connections{state=\"acquired\"} %d\n"+
				"neopush_pg_pool_connections{state=\"idle\"} %d\n"+
				"neopush_pg_pool_connections{state=\"total\"} %d\n",
			ps.Acquired, ps.Idle, ps.Total,
		)
	}
}

// DeadLetter records a webhook callback that exhausted all retry attempts.
type DeadLetter struct {
	Event     Event
	URL       string
	LastError string
	FailedAt  time.Time
}

type funnelAggKey struct {
	appID     int64
	taskID    int64
	eventType string
}

// Service implements Sink, Prometheus metrics, batched async DB persistence, and a multi-worker webhook pool.
type Service struct {
	store               storage.Store
	metrics             *Metrics
	webhookResolver     WebhookResolver
	httpClient          *http.Client
	allowUnsafeWebhooks bool
	batchCh             chan Event
	webhookCh           chan Event
	started             atomic.Bool
	maxRetries          int
	baseBackoff         time.Duration

	pendingMu     sync.RWMutex
	pendingFunnel map[funnelAggKey]int64

	appSemMu sync.Mutex
	appSems  map[int64]chan struct{}

	dlqMu sync.Mutex
	dlq   []DeadLetter

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewService creates an analytics Service backed by store. Call Start(ctx) to enable batched writes and async webhooks.
func NewService(store storage.Store, resolver WebhookResolver) *Service {
	return &Service{
		store:           store,
		metrics:         &Metrics{},
		webhookResolver: resolver,
		httpClient:      netguard.NewSafeHTTPClient(5 * time.Second),
		batchCh:         make(chan Event, 8192),
		webhookCh:       make(chan Event, 4096),
		pendingFunnel:   make(map[funnelAggKey]int64),
		appSems:         make(map[int64]chan struct{}),
		maxRetries:      5,
		baseBackoff:     500 * time.Millisecond,
	}
}

// Metrics returns the Prometheus metrics collector.
func (s *Service) Metrics() *Metrics {
	return s.metrics
}

// Start launches the batched DB persistence worker and bounded multi-worker webhook pool.
func (s *Service) Start(ctx context.Context) {
	workerCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started.Store(true)

	s.wg.Go(func() {
		s.batchLoop(workerCtx)
	})
	for range webhookWorkerCount {
		s.wg.Go(func() {
			s.webhookLoop(workerCtx)
		})
	}
}

// Shutdown stops background workers, flushes buffered delivery logs/funnels, and waits for completion.
func (s *Service) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// DeadLetters returns a snapshot of recent in-memory webhook dead letters (bounded at 1000).
func (s *Service) DeadLetters() []DeadLetter {
	s.dlqMu.Lock()
	defer s.dlqMu.Unlock()
	return append([]DeadLetter(nil), s.dlq...)
}

// Record updates Prometheus metrics, buffers delivery logs & funnel deltas asynchronously (when started),
// and enqueues an asynchronous webhook notification when configured.
func (s *Service) Record(ctx context.Context, ev Event) error {
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	s.bumpMetric(ev)

	if s.started.Load() {
		if ev.TaskID > 0 {
			k := funnelAggKey{appID: ev.AppID, taskID: ev.TaskID, eventType: ev.EventType}
			s.pendingMu.Lock()
			s.pendingFunnel[k]++
			s.pendingMu.Unlock()
		}
		select {
		case s.batchCh <- ev:
		default:
			slog.WarnContext(ctx, "analytics batch queue full, persisting synchronously", "app_id", ev.AppID, "msg_id", ev.MsgID)
			if err := s.persistSingle(ctx, ev); err != nil {
				return err
			}
			if ev.TaskID > 0 {
				k := funnelAggKey{appID: ev.AppID, taskID: ev.TaskID, eventType: ev.EventType}
				s.pendingMu.Lock()
				if s.pendingFunnel[k] > 0 {
					s.pendingFunnel[k]--
				}
				s.pendingMu.Unlock()
			}
		}
	} else {
		if err := s.persistSingle(ctx, ev); err != nil {
			return err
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

func (s *Service) persistSingle(ctx context.Context, ev Event) error {
	if err := s.store.InsertDeliveryLog(ctx, toStorageLog(ev)); err != nil {
		return fmt.Errorf("analytics: insert delivery log: %w", err)
	}
	if ev.TaskID > 0 {
		if err := s.store.AddTaskFunnelCount(ctx, ev.AppID, ev.TaskID, ev.EventType, 1); err != nil {
			return fmt.Errorf("analytics: increment task funnel: %w", err)
		}
	}
	return nil
}

func toStorageLog(ev Event) storage.DeliveryLog {
	return storage.DeliveryLog{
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
	}
}

func (s *Service) batchLoop(ctx context.Context) {
	ticker := time.NewTicker(batchFlushInterval)
	defer ticker.Stop()

	buf := make([]Event, 0, batchFlushSize)
	flush := func(flushCtx context.Context) {
		if len(buf) == 0 {
			return
		}
		logs := make([]storage.DeliveryLog, 0, len(buf))
		funnels := make(map[funnelAggKey]int64)
		for _, ev := range buf {
			logs = append(logs, toStorageLog(ev))
			if ev.TaskID > 0 {
				funnels[funnelAggKey{appID: ev.AppID, taskID: ev.TaskID, eventType: ev.EventType}]++
			}
		}
		if err := s.store.BatchInsertDeliveryLogs(flushCtx, logs); err != nil {
			slog.WarnContext(flushCtx, "analytics batch insert failed", "count", len(logs), "error", err)
		}
		for k, delta := range funnels {
			if err := s.store.AddTaskFunnelCount(flushCtx, k.appID, k.taskID, k.eventType, delta); err != nil {
				slog.WarnContext(flushCtx, "analytics funnel rollup failed", "task_id", k.taskID, "event", k.eventType, "error", err)
				continue
			}
			s.pendingMu.Lock()
			s.pendingFunnel[k] -= delta
			if s.pendingFunnel[k] <= 0 {
				delete(s.pendingFunnel, k)
			}
			s.pendingMu.Unlock()
		}
		buf = buf[:0]
	}

	for {
		select {
		case <-ctx.Done():
			// Drain remaining queued events with a short bounded shutdown context.
			for {
				select {
				case ev := <-s.batchCh:
					buf = append(buf, ev)
				default:
					drainCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					flush(drainCtx)
					cancel()
					return
				}
			}
		case ev := <-s.batchCh:
			buf = append(buf, ev)
			if len(buf) >= batchFlushSize {
				flush(ctx)
			}
		case <-ticker.C:
			flush(ctx)
		}
	}
}

// TaskFunnel returns rollup funnel counts combining persisted task_funnel_stats and unflushed in-memory deltas.
func (s *Service) TaskFunnel(ctx context.Context, appID, taskID int64) (map[string]int64, error) {
	stats, err := s.store.GetTaskFunnelStats(ctx, appID, taskID)
	if err != nil {
		return nil, err
	}
	s.pendingMu.RLock()
	for k, delta := range s.pendingFunnel {
		if k.appID == appID && k.taskID == taskID && delta > 0 {
			stats[k.eventType] += delta
		}
	}
	s.pendingMu.RUnlock()
	return stats, nil
}

// MessageTrace returns chronological delivery events for msgID with partition pruning.
func (s *Service) MessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]storage.DeliveryLog, error) {
	return s.store.ListMessageTrace(ctx, appID, msgID, since)
}

func (s *Service) bumpMetric(ev Event) {
	switch ev.EventType {
	case EventAccepted:
		s.metrics.EventsAccepted.Add(1)
	case EventDispatched:
		s.metrics.EventsDispatched.Add(1)
		s.metrics.ObserveVendor(ev.Channel, ev.LatencyMS, true)
	case EventDelivered:
		s.metrics.EventsDelivered.Add(1)
	case EventDisplayed:
		s.metrics.EventsDisplayed.Add(1)
	case EventClicked:
		s.metrics.EventsClicked.Add(1)
	case EventFailed:
		s.metrics.EventsFailed.Add(1)
		s.metrics.ObserveVendor(ev.Channel, ev.LatencyMS, false)
	case EventRevoked:
		s.metrics.EventsRevoked.Add(1)
	}
}

func (s *Service) tenantSem(appID int64) chan struct{} {
	s.appSemMu.Lock()
	defer s.appSemMu.Unlock()
	sem, ok := s.appSems[appID]
	if !ok {
		sem = make(chan struct{}, perTenantMaxInFlight)
		s.appSems[appID] = sem
	}
	return sem
}

func (s *Service) webhookLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.webhookCh:
			sem := s.tenantSem(ev.AppID)
			select {
			case sem <- struct{}{}:
				s.deliverWebhook(ctx, ev)
				<-sem
			case <-ctx.Done():
				return
			}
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

	if !s.allowUnsafeWebhooks {
		if _, err := netguard.ValidateHTTPSURL(target.URL); err != nil {
			s.recordDeadLetter(ctx, ev, target.URL, body, err.Error())
			return
		}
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
			if errors.Is(err, netguard.ErrBlockedAddress) || errors.Is(err, netguard.ErrRedirectBlocked) {
				break
			}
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

	s.recordDeadLetter(ctx, ev, target.URL, body, lastErr)
}

func (s *Service) recordDeadLetter(ctx context.Context, ev Event, url string, body []byte, lastErr string) {
	s.metrics.WebhookDeadLetter.Add(1)
	now := time.Now().UTC()

	s.dlqMu.Lock()
	if len(s.dlq) >= maxInMemoryDLQ {
		s.dlq = s.dlq[1:]
	}
	s.dlq = append(s.dlq, DeadLetter{
		Event:     ev,
		URL:       url,
		LastError: lastErr,
		FailedAt:  now,
	})
	s.dlqMu.Unlock()

	persistCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = s.store.InsertWebhookDeadLetter(persistCtx, storage.WebhookDeadLetter{
		AppID:     ev.AppID,
		TaskID:    ev.TaskID,
		MsgID:     ev.MsgID,
		URL:       url,
		Payload:   body,
		LastError: lastErr,
		FailedAt:  now,
	})
	cancel()

	slog.WarnContext(ctx, "webhook delivery exhausted retries", "app_id", ev.AppID, "url", url, "error", lastErr)
}
