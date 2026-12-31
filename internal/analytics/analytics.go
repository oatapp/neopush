// Package analytics records five-stage delivery funnel events plus failed/revoked terminal states,
// exposes Prometheus metrics, and delivers signed asynchronous webhooks with non-blocking retries
// and persisted dead-letter logging/replay.
package analytics

import (
	"bytes"
	"container/heap"
	"context"
	"crypto/hmac"
	"crypto/rand"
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

	"github.com/oatapp/neopush/internal/bus"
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
	EventID   string    `json:"event_id,omitempty"`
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

func newEventID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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
	AnalyticsDropped  atomic.Int64
	BusBackpressure   atomic.Int64
	BusDLQ            atomic.Int64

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

	mu                sync.RWMutex
	vendorOK          map[string]int64
	vendorFailed      map[string]int64
	poolStatsFn       func() PoolStats
	webhookQueueLenFn func() int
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

// SetWebhookQueueLenFunc registers a callback reporting queued webhook deliveries.
func (m *Metrics) SetWebhookQueueLenFunc(fn func() int) {
	m.mu.Lock()
	m.webhookQueueLenFn = fn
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
			"# HELP neopush_analytics_dropped_total Total analytics events dropped after exhausting retries.\n"+
			"# TYPE neopush_analytics_dropped_total counter\n"+
			"neopush_analytics_dropped_total %d\n"+
			"# HELP neopush_bus_backpressure_total Total bus publishes rejected by backpressure.\n"+
			"# TYPE neopush_bus_backpressure_total counter\n"+
			"neopush_bus_backpressure_total %d\n"+
			"# HELP neopush_bus_dlq_total Total bus records moved to a dead-letter queue.\n"+
			"# TYPE neopush_bus_dlq_total counter\n"+
			"neopush_bus_dlq_total %d\n"+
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
		m.AnalyticsDropped.Load(),
		m.BusBackpressure.Load(),
		m.BusDLQ.Load(),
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
	whQLenFn := m.webhookQueueLenFn
	m.mu.RUnlock()

	if whQLenFn != nil {
		_, _ = fmt.Fprintf(w,
			"# HELP neopush_webhook_queue_depth Current queued webhook delivery jobs.\n"+
				"# TYPE neopush_webhook_queue_depth gauge\n"+
				"neopush_webhook_queue_depth %d\n",
			whQLenFn(),
		)
	}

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

type webhookJob struct {
	ev      Event
	attempt int
	nextAt  time.Time
}

type webhookRetryHeap []webhookJob

func (h webhookRetryHeap) Len() int           { return len(h) }
func (h webhookRetryHeap) Less(i, j int) bool { return h[i].nextAt.Before(h[j].nextAt) }
func (h webhookRetryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *webhookRetryHeap) Push(x any)        { *h = append(*h, x.(webhookJob)) }
func (h *webhookRetryHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// Service implements Sink, Prometheus metrics, batched async DB persistence, optional durable bus ingestion,
// and a non-blocking multi-worker webhook pool with a dedicated timer-heap retry scheduler.
type Service struct {
	store               storage.Store
	metrics             *Metrics
	webhookResolver     WebhookResolver
	httpClient          *http.Client
	allowUnsafeWebhooks bool
	batchCh             chan Event
	webhookCh           chan webhookJob
	retryCh             chan webhookJob
	started             atomic.Bool
	maxRetries          int
	baseBackoff         time.Duration

	busQueue atomic.Pointer[bus.Queue]

	pendingMu     sync.RWMutex
	pendingFunnel map[funnelAggKey]int64

	appSemMu sync.Mutex
	appSems  map[int64]chan struct{}

	dlqMu sync.Mutex
	dlq   []DeadLetter

	retryQueueLen atomic.Int64

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewService creates an analytics Service backed by store. Call Start(ctx) to enable batched writes and async webhooks.
func NewService(store storage.Store, resolver WebhookResolver) *Service {
	s := &Service{
		store:           store,
		metrics:         &Metrics{},
		webhookResolver: resolver,
		httpClient:      netguard.NewSafeHTTPClient(5 * time.Second),
		batchCh:         make(chan Event, 8192),
		webhookCh:       make(chan webhookJob, 4096),
		retryCh:         make(chan webhookJob, 4096),
		pendingFunnel:   make(map[funnelAggKey]int64),
		appSems:         make(map[int64]chan struct{}),
		maxRetries:      5,
		baseBackoff:     500 * time.Millisecond,
	}
	s.metrics.SetWebhookQueueLenFunc(func() int {
		return len(s.webhookCh) + int(s.retryQueueLen.Load())
	})
	return s
}

// SetBus enables durable publishing of analytics events onto bus.LaneAnalytics.
func (s *Service) SetBus(q bus.Queue) {
	if q == nil {
		s.busQueue.Store(nil)
		return
	}
	s.busQueue.Store(&q)
}

// Metrics returns the Prometheus metrics collector.
func (s *Service) Metrics() *Metrics {
	return s.metrics
}

// Start launches the batched DB persistence worker, bounded multi-worker webhook pool,
// and non-blocking webhook retry scheduler.
func (s *Service) Start(ctx context.Context) {
	workerCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started.Store(true)

	s.wg.Go(func() {
		s.batchLoop(workerCtx)
	})
	s.wg.Go(func() {
		s.webhookRetryLoop(workerCtx)
	})
	for range webhookWorkerCount {
		s.wg.Go(func() {
			s.webhookLoop(workerCtx)
		})
	}
}

// RunBusConsumer consumes durable analytics_event envelopes from bus.LaneAnalytics
// and feeds them into the local batched DB writer and webhook pool.
func (s *Service) RunBusConsumer(ctx context.Context, q bus.Queue) {
	if q == nil {
		return
	}
	_ = q.Consume(ctx, bus.LaneAnalytics, "neopush-analytics", func(c context.Context, env bus.Envelope) error {
		if env.Kind != "analytics_event" {
			return nil
		}
		var ev Event
		if err := json.Unmarshal(env.Payload, &ev); err != nil {
			slog.WarnContext(c, "analytics discard invalid bus envelope", "id", env.ID, "error", err)
			return nil
		}
		return s.ingestLocal(c, ev)
	})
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

// Record updates Prometheus metrics, publishes onto the durable analytics bus when configured
// (falling back to local batched persistence on publish error), and schedules webhook delivery.
func (s *Service) Record(ctx context.Context, ev Event) error {
	if ev.EventID == "" {
		ev.EventID = newEventID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	s.bumpMetric(ev)

	if qp := s.busQueue.Load(); qp != nil {
		raw, err := json.Marshal(ev)
		if err == nil {
			pubErr := (*qp).Publish(ctx, bus.LaneAnalytics, bus.Envelope{
				Kind:     "analytics_event",
				AppID:    ev.AppID,
				TaskID:   ev.TaskID,
				MsgID:    ev.MsgID,
				UserID:   ev.UserID,
				DeviceID: ev.DeviceID,
				Payload:  raw,
			})
			if pubErr == nil {
				return nil
			}
			slog.WarnContext(ctx, "analytics bus publish failed, falling back to local ingest", "app_id", ev.AppID, "msg_id", ev.MsgID, "error", pubErr)
		}
	}

	return s.ingestLocal(ctx, ev)
}

func (s *Service) ingestLocal(ctx context.Context, ev Event) error {
	if ev.EventID == "" {
		ev.EventID = newEventID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}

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
				s.metrics.AnalyticsDropped.Add(1)
				s.decPending(ev.AppID, ev.TaskID, ev.EventType, 1)
				return err
			}
			s.decPending(ev.AppID, ev.TaskID, ev.EventType, 1)
		}
	} else {
		if err := s.persistSingle(ctx, ev); err != nil {
			s.metrics.AnalyticsDropped.Add(1)
			return err
		}
	}

	if s.webhookResolver != nil {
		select {
		case s.webhookCh <- webhookJob{ev: ev, attempt: 1}:
		default:
			s.metrics.AnalyticsDropped.Add(1)
			slog.WarnContext(ctx, "webhook queue full, dropping event", "app_id", ev.AppID, "msg_id", ev.MsgID)
		}
	}
	return nil
}

func (s *Service) decPending(appID, taskID int64, eventType string, delta int64) {
	if taskID <= 0 || delta <= 0 {
		return
	}
	k := funnelAggKey{appID: appID, taskID: taskID, eventType: eventType}
	s.pendingMu.Lock()
	s.pendingFunnel[k] -= delta
	if s.pendingFunnel[k] <= 0 {
		delete(s.pendingFunnel, k)
	}
	s.pendingMu.Unlock()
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

func (s *Service) flushLogsWithRetry(ctx context.Context, logs []storage.DeliveryLog) {
	backoffs := []time.Duration{50 * time.Millisecond, 150 * time.Millisecond}
	var err error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if err = s.store.BatchInsertDeliveryLogs(ctx, logs); err == nil {
			return
		}
		if attempt < len(backoffs) {
			timer := time.NewTimer(backoffs[attempt])
			select {
			case <-ctx.Done():
				timer.Stop()
				break
			case <-timer.C:
			}
		}
	}
	slog.WarnContext(ctx, "analytics batch insert failed after retries; falling back to per-record inserts", "count", len(logs), "error", err)
	for _, l := range logs {
		if iErr := s.store.InsertDeliveryLog(ctx, l); iErr != nil {
			s.metrics.AnalyticsDropped.Add(1)
			slog.WarnContext(ctx, "analytics single delivery log insert failed", "app_id", l.AppID, "msg_id", l.MsgID, "error", iErr)
		}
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
		s.flushLogsWithRetry(flushCtx, logs)

		for k, delta := range funnels {
			err := s.store.AddTaskFunnelCount(flushCtx, k.appID, k.taskID, k.eventType, delta)
			if err != nil {
				// Retry once before dropping so pendingFunnel never leaks upward indefinitely.
				err = s.store.AddTaskFunnelCount(flushCtx, k.appID, k.taskID, k.eventType, delta)
			}
			if err != nil {
				s.metrics.AnalyticsDropped.Add(delta)
				slog.WarnContext(flushCtx, "analytics funnel rollup failed after retry", "task_id", k.taskID, "event", k.eventType, "delta", delta, "error", err)
			}
			s.decPending(k.appID, k.taskID, k.eventType, delta)
		}
		buf = buf[:0]
	}

	for {
		select {
		case <-ctx.Done():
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

// TasksFunnel sums rollup funnel counts across taskIDs in a single store query,
// merged with any unflushed in-memory deltas.
func (s *Service) TasksFunnel(ctx context.Context, appID int64, taskIDs []int64) (map[string]int64, error) {
	if len(taskIDs) == 0 {
		return map[string]int64{}, nil
	}
	stats, err := s.store.GetTasksFunnelStats(ctx, appID, taskIDs)
	if err != nil {
		return nil, err
	}
	wanted := make(map[int64]struct{}, len(taskIDs))
	for _, id := range taskIDs {
		wanted[id] = struct{}{}
	}
	s.pendingMu.RLock()
	for k, delta := range s.pendingFunnel {
		if k.appID != appID || delta <= 0 {
			continue
		}
		if _, ok := wanted[k.taskID]; ok {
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
		case job := <-s.webhookCh:
			sem := s.tenantSem(job.ev.AppID)
			select {
			case sem <- struct{}{}:
				s.deliverWebhookAttempt(ctx, job)
				<-sem
			case <-ctx.Done():
				return
			}
		}
	}
}

// webhookRetryLoop schedules webhook backoff retries with a single timer min-heap
// so slow/failing tenants never block webhook worker goroutines or tenant semaphores.
func (s *Service) webhookRetryLoop(ctx context.Context) {
	var pq webhookRetryHeap
	heap.Init(&pq)
	var timer *time.Timer
	var timerC <-chan time.Time

	resetTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		if pq.Len() == 0 {
			timerC = nil
			return
		}
		wait := max(0, time.Until(pq[0].nextAt))
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			timer.Reset(wait)
		}
		timerC = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		s.retryQueueLen.Store(0)
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.retryCh:
			heap.Push(&pq, job)
			s.retryQueueLen.Store(int64(pq.Len()))
			resetTimer()
		case <-timerC:
			now := time.Now()
			for pq.Len() > 0 && !pq[0].nextAt.After(now) {
				due := heap.Pop(&pq).(webhookJob)
				s.retryQueueLen.Store(int64(pq.Len()))
				select {
				case s.webhookCh <- due:
				case <-ctx.Done():
					return
				default:
					// Queue full: re-queue briefly instead of blocking the timer loop.
					due.nextAt = now.Add(100 * time.Millisecond)
					heap.Push(&pq, due)
					s.retryQueueLen.Store(int64(pq.Len()))
					break
				}
			}
			resetTimer()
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

func (s *Service) retryDelay(attempt int) time.Duration {
	delay := s.baseBackoff
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay > 30*time.Second {
			return 30 * time.Second
		}
	}
	return delay
}

func (s *Service) deliverWebhookAttempt(ctx context.Context, job webhookJob) {
	ev := job.ev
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

	lastErr, permanent := s.postSignedWebhook(ctx, target, body)
	if lastErr == "" {
		s.metrics.WebhookSuccess.Add(1)
		return
	}
	if permanent || job.attempt >= s.maxRetries {
		s.recordDeadLetter(ctx, ev, target.URL, body, lastErr)
		return
	}
	nextJob := webhookJob{
		ev:      ev,
		attempt: job.attempt + 1,
		nextAt:  time.Now().Add(s.retryDelay(job.attempt)),
	}
	select {
	case s.retryCh <- nextJob:
	case <-ctx.Done():
	default:
		s.recordDeadLetter(ctx, ev, target.URL, body, "retry queue full: "+lastErr)
	}
}

func (s *Service) postSignedWebhook(ctx context.Context, target WebhookTarget, body []byte) (errMsg string, permanent bool) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return err.Error(), true
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NeoPush-Timestamp", ts)
	if len(target.Secret) > 0 {
		req.Header.Set("X-NeoPush-Signature", SignWebhook(target.Secret, ts, body))
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlockedAddress) || errors.Is(err, netguard.ErrRedirectBlocked) {
			return err.Error(), true
		}
		return err.Error(), false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "", false
	}
	return fmt.Sprintf("http status %d", resp.StatusCode), false
}

// ReplayWebhook performs a single fresh signed POST for a persisted dead-letter record.
func (s *Service) ReplayWebhook(ctx context.Context, dl storage.WebhookDeadLetter) error {
	if s.webhookResolver == nil {
		return errors.New("analytics: webhook resolver not configured")
	}
	target, ok := s.webhookResolver(ctx, dl.AppID)
	if !ok || target.URL == "" {
		return errors.New("analytics: webhook target not configured for app")
	}
	if !s.allowUnsafeWebhooks {
		if _, err := netguard.ValidateHTTPSURL(target.URL); err != nil {
			return err
		}
	}
	errMsg, _ := s.postSignedWebhook(ctx, target, dl.Payload)
	if errMsg != "" {
		return fmt.Errorf("analytics: replay webhook failed: %s", errMsg)
	}
	s.metrics.WebhookSuccess.Add(1)
	return nil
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
