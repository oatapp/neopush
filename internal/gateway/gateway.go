package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/pkg/protocol"
)

const (
	maxTopicsPerConn            = 128
	defaultMaxFramesPerSec      = 60
	maxSyncedTracked            = 1000
	maxPushTokenLen             = 512
	maxWebPushSubBytes          = 4096
	maxAuthFrameBytes           = 16 * 1024
	maxTrackedIPs               = 50000
	maxViolationsPerConn        = 10
	maxPushAckMsgIDs            = 256
	defaultMaxConnsPerIP        = 256
	defaultMaxAuthFailuresPerIP = 20
	defaultAuthBlockDuration    = 5 * time.Minute
)

var (
	validVendorRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	validTopicRe  = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{1,128}$`)
)

// ConnectedDeviceInfo carries device, push channel, and environment metadata reported over an
// authenticated WebSocket session. AppID, UserID, and DeviceID are always server-authoritative.
type ConnectedDeviceInfo struct {
	AppID          int64
	UserID         string
	DeviceID       string
	Platform       string
	Vendor         string
	PushToken      string
	WebPushSub     json.RawMessage
	ClearPushToken bool
	Locale         string
	Timezone       string
	AppVersion     string
	OSName         string
	OSVersion      string
	BrowserName    string
	BrowserVersion string
	DeviceModel    string
	SDKVersion     string
	UserAgent      string
	EnvMeta        map[string]string
	DNDStartMin    *int16
	DNDEndMin      *int16
	HasDND         bool
}

type multiSecretBackend interface {
	GetAppSecrets(ctx context.Context, appID int64) ([][]byte, error)
}

type fallbackJob struct {
	appID    int64
	userID   string
	deviceID string
	msg      protocol.PushMessage
}

// Backend is the consumer-side interface gateway uses to interact with logic/analytics without touching PostgreSQL.
type Backend interface {
	GetAppSecret(ctx context.Context, appID int64) ([]byte, error)
	RegisterConnectedDevice(ctx context.Context, info ConnectedDeviceInfo) error
	GetAppVAPIDPublicKey(ctx context.Context, appID int64) (string, error)
	GetUserLatestInboxSeq(ctx context.Context, appID int64, userID string) (int64, error)
	SyncUserInbox(ctx context.Context, appID int64, userID, deviceID string, afterSeq int64, limit int) ([]protocol.PushMessage, bool, int64, error)
	SubscribeTopics(ctx context.Context, appID int64, userID string, topics []string) error
	UnsubscribeTopics(ctx context.Context, appID int64, userID string, topics []string) error
	ListUserTopics(ctx context.Context, appID int64, userID string) ([]string, error)
	RecordDelivered(ctx context.Context, appID, taskID, msgID int64, userID, deviceID string)
	RecordReceipt(ctx context.Context, appID int64, userID, deviceID string, report protocol.ReceiptReport)
	OnOfflineFallback(ctx context.Context, appID int64, userID, deviceID string, msg protocol.PushMessage)
}

// Options configures gateway timeouts, heartbeat cadence, origin/connection hardening, and graceful drain behavior.
type Options struct {
	GatewayID                   string
	HeartbeatInterval           time.Duration
	HeartbeatTimeout            time.Duration
	InflightTimeout             time.Duration
	DrainTimeout                time.Duration
	SecretCacheTTL              time.Duration
	AllowedOrigins              []string
	AllowAnyOrigin              bool
	AuthTimeout                 time.Duration
	MaxConnections              int64
	MaxConnsPerUser             int
	MaxConnsPerIP               int
	MaxPendingAuth              int64
	MaxUpgradesPerIPPerSec      float64
	MaxAuthFailuresPerIP        int
	AuthBlockDuration           time.Duration
	MaxFramesPerSec             float64
	TrustedProxies              []netip.Prefix
	AllowUnsafeWebPushEndpoints bool
}

type ipBucket struct {
	tokens float64
	last   time.Time
}

type ipUpgradeLimiter struct {
	mu        sync.Mutex
	rps       float64
	burst     float64
	buckets   map[string]*ipBucket
	nextSweep time.Time
}

func newIPUpgradeLimiter(rps float64) *ipUpgradeLimiter {
	if rps <= 0 {
		return nil
	}
	burst := max(rps*2, 4)
	return &ipUpgradeLimiter{
		rps:     rps,
		burst:   burst,
		buckets: make(map[string]*ipBucket),
	}
}

func (l *ipUpgradeLimiter) allow(ip string, now time.Time) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextSweep) || len(l.buckets) > 10000 {
		cutoff := now.Add(-2 * time.Minute)
		for k, b := range l.buckets {
			if b.last.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}
	b, ok := l.buckets[ip]
	if !ok {
		if len(l.buckets) >= maxTrackedIPs {
			return false
		}
		l.buckets[ip] = &ipBucket{tokens: l.burst - 1, last: now}
		return true
	}
	elapsed := now.Sub(b.last).Seconds()
	b.last = now
	b.tokens = min(l.burst, b.tokens+elapsed*l.rps)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type ipAuthEntry struct {
	failures     int
	blockedUntil time.Time
	lastSeen     time.Time
}

type ipAuthGuard struct {
	mu          sync.Mutex
	maxFailures int
	blockDur    time.Duration
	entries     map[string]*ipAuthEntry
	nextSweep   time.Time
}

func newIPAuthGuard(maxFailures int, blockDur time.Duration) *ipAuthGuard {
	if maxFailures <= 0 {
		return nil
	}
	if blockDur <= 0 {
		blockDur = defaultAuthBlockDuration
	}
	return &ipAuthGuard{
		maxFailures: maxFailures,
		blockDur:    blockDur,
		entries:     make(map[string]*ipAuthEntry),
	}
}

func (g *ipAuthGuard) sweepLocked(now time.Time) {
	if now.Before(g.nextSweep) && len(g.entries) <= 10000 {
		return
	}
	cutoff := now.Add(-g.blockDur * 2)
	for k, e := range g.entries {
		if e.lastSeen.Before(cutoff) && !e.blockedUntil.After(now) {
			delete(g.entries, k)
		}
	}
	g.nextSweep = now.Add(time.Minute)
}

func (g *ipAuthGuard) isBlocked(ip string, now time.Time) (bool, int) {
	if g == nil || ip == "" {
		return false, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	e, ok := g.entries[ip]
	if !ok || !e.blockedUntil.After(now) {
		return false, 0
	}
	secs := int(e.blockedUntil.Sub(now).Seconds()) + 1
	return true, max(secs, 1)
}

func (g *ipAuthGuard) recordFailure(ip string, now time.Time) {
	if g == nil || ip == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	e, ok := g.entries[ip]
	if !ok {
		if len(g.entries) >= maxTrackedIPs {
			return
		}
		e = &ipAuthEntry{}
		g.entries[ip] = e
	} else if now.Sub(e.lastSeen) > g.blockDur && !e.blockedUntil.After(now) {
		e.failures = 0
	}
	e.failures++
	e.lastSeen = now
	if e.failures >= g.maxFailures {
		e.blockedUntil = now.Add(g.blockDur)
	}
}

func (g *ipAuthGuard) recordSuccess(ip string) {
	if g == nil || ip == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.entries[ip]
	if !ok {
		return
	}
	e.failures--
	if e.failures <= 0 && !e.blockedUntil.After(time.Now()) {
		delete(g.entries, ip)
	}
}

type inflightEntry struct {
	msg     protocol.PushMessage
	codec   protocol.Codec
	sentAt  time.Time
	retried bool
	seqID   uint64
}

// ClientConn represents a single authenticated WebSocket client connection.
type ClientConn struct {
	ConnID    string
	AppID     int64
	UserID    string
	DeviceID  string
	Platform  string
	UserAgent string
	Codec     protocol.Codec

	ws           *websocket.Conn
	sendCh       chan []byte
	closeOnce    sync.Once
	closed       chan struct{}
	seqCounter   atomic.Uint64
	lastActiveMS atomic.Int64

	topicsMu sync.RWMutex
	topics   map[string]struct{}

	inflightMu    sync.Mutex
	inflight      map[int64]*inflightEntry
	inflightCount atomic.Int32

	syncedMu sync.Mutex
	synced   map[int64]int64 // msgID -> taskID for SYNC_RESP delivery ACK accounting

	rlTokens        float64
	rlLast          time.Time
	maxFramesPerSec float64
	maxFrameBurst   float64
	violations      int
}

func (c *ClientConn) allowFrame(now time.Time) bool {
	rps := c.maxFramesPerSec
	if rps <= 0 {
		rps = defaultMaxFramesPerSec
	}
	burst := c.maxFrameBurst
	if burst <= 0 {
		burst = max(rps*2, 20)
	}
	if c.rlLast.IsZero() {
		c.rlLast = now
		c.rlTokens = burst - 1
		return true
	}
	elapsed := now.Sub(c.rlLast).Seconds()
	c.rlLast = now
	c.rlTokens = min(burst, c.rlTokens+elapsed*rps)
	if c.rlTokens < 1 {
		return false
	}
	c.rlTokens--
	return true
}

func (c *ClientConn) nextSeq() uint64 {
	return c.seqCounter.Add(1)
}

func (c *ClientConn) touch() {
	c.lastActiveMS.Store(time.Now().UnixMilli())
}

func (c *ClientConn) addTopic(topic string) {
	c.topicsMu.Lock()
	if c.topics == nil {
		c.topics = make(map[string]struct{})
	}
	c.topics[topic] = struct{}{}
	c.topicsMu.Unlock()
}

func (c *ClientConn) removeTopic(topic string) {
	c.topicsMu.Lock()
	delete(c.topics, topic)
	c.topicsMu.Unlock()
}

// TopicsSnapshot returns a copy of topics currently attached to this connection.
func (c *ClientConn) TopicsSnapshot() []string {
	c.topicsMu.RLock()
	defer c.topicsMu.RUnlock()
	out := make([]string, 0, len(c.topics))
	for t := range c.topics {
		out = append(out, t)
	}
	return out
}

func (c *ClientConn) enqueue(raw []byte) bool {
	select {
	case <-c.closed:
		return false
	default:
	}
	select {
	case c.sendCh <- raw:
		return true
	default:
		return false
	}
}

func (c *ClientConn) sendFrame(cmd protocol.Command, qos protocol.QoS, isDup bool, seqID uint64, payload any) error {
	var body []byte
	if payload != nil {
		var err error
		body, err = protocol.MarshalPayload(c.Codec, payload)
		if err != nil {
			return fmt.Errorf("gateway: marshal cmd 0x%02x: %w", byte(cmd), err)
		}
	}
	raw, err := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{
			Version:  protocol.ProtocolVersion,
			IsDup:    isDup,
			QoS:      qos,
			Compress: protocol.CompressNone,
			Codec:    c.Codec,
			Cmd:      cmd,
			SeqID:    seqID,
		},
		Body: body,
	})
	if err != nil {
		return err
	}
	if !c.enqueue(raw) {
		return errors.New("gateway: send buffer full or connection closed")
	}
	return nil
}

func (c *ClientConn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.ws.Close(code, reason)
	})
}

// Gateway serves WebSocket Binary long connections, manages QoS 1 inflight retries, and coordinates graceful drain.
type Gateway struct {
	opts        Options
	router      router.Router
	backend     Backend
	secrets     *SecretCache
	manager     *ConnManager
	ipLimiter   *ipUpgradeLimiter
	authGuard   *ipAuthGuard
	ipConnsMu   sync.Mutex
	ipConns     map[string]int
	connSeq     atomic.Uint64
	pendingAuth atomic.Int64
	draining    atomic.Bool
	fallbackCh  chan fallbackJob
	started     atomic.Bool
	bgCancel    context.CancelFunc
	wg          sync.WaitGroup
}

// New creates a Gateway bound to rt and backend. Call Start(ctx) to run background heartbeat/retry/fallback loops.
func New(opts Options, rt router.Router, backend Backend) *Gateway {
	if opts.GatewayID == "" {
		opts.GatewayID = "gw-1"
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 30 * time.Second
	}
	if opts.HeartbeatTimeout <= opts.HeartbeatInterval {
		opts.HeartbeatTimeout = opts.HeartbeatInterval * 3
	}
	if opts.InflightTimeout <= 0 {
		opts.InflightTimeout = 5 * time.Second
	}
	if opts.DrainTimeout <= 0 {
		opts.DrainTimeout = 5 * time.Second
	}
	if opts.SecretCacheTTL <= 0 {
		opts.SecretCacheTTL = 60 * time.Second
	}
	if opts.AuthTimeout <= 0 {
		opts.AuthTimeout = 5 * time.Second
	}
	if opts.MaxConnsPerUser == 0 {
		opts.MaxConnsPerUser = 16
	}
	if opts.MaxConnsPerIP == 0 {
		opts.MaxConnsPerIP = defaultMaxConnsPerIP
	}
	if opts.MaxPendingAuth == 0 {
		opts.MaxPendingAuth = 2048
	}
	if opts.MaxAuthFailuresPerIP == 0 {
		opts.MaxAuthFailuresPerIP = defaultMaxAuthFailuresPerIP
	}
	if opts.AuthBlockDuration <= 0 {
		opts.AuthBlockDuration = defaultAuthBlockDuration
	}
	if opts.MaxFramesPerSec <= 0 {
		opts.MaxFramesPerSec = defaultMaxFramesPerSec
	}

	g := &Gateway{
		opts:       opts,
		router:     rt,
		backend:    backend,
		manager:    NewConnManager(),
		ipLimiter:  newIPUpgradeLimiter(opts.MaxUpgradesPerIPPerSec),
		authGuard:  newIPAuthGuard(opts.MaxAuthFailuresPerIP, opts.AuthBlockDuration),
		ipConns:    make(map[string]int),
		fallbackCh: make(chan fallbackJob, 2048),
	}
	if msb, ok := backend.(multiSecretBackend); ok {
		g.secrets = NewMultiSecretCache(opts.SecretCacheTTL, msb.GetAppSecrets)
	} else {
		g.secrets = NewSecretCache(opts.SecretCacheTTL, backend.GetAppSecret)
	}
	return g
}

// Manager exposes the sharded ConnManager for diagnostics and metrics.
func (g *Gateway) Manager() *ConnManager {
	return g.manager
}

// ConnectionCount returns the number of active connections managed by this gateway.
func (g *Gateway) ConnectionCount() int64 {
	if g == nil || g.manager == nil {
		return 0
	}
	return g.manager.Count()
}

// InvalidateAppSecret evicts appID from the local JWT signing secret cache.
func (g *Gateway) InvalidateAppSecret(appID int64) {
	g.secrets.Invalidate(appID)
}

// IsDraining reports whether the gateway is draining connections for shutdown.
func (g *Gateway) IsDraining() bool {
	return g.draining.Load()
}

// Start launches the gateway heartbeat loop, inflight retry/eviction scanner, and async fallback workers.
func (g *Gateway) Start(ctx context.Context) {
	bgCtx, cancel := context.WithCancel(ctx)
	g.bgCancel = cancel
	g.started.Store(true)

	// Initial heartbeat so routes registered immediately see this gateway alive.
	_ = g.router.HeartbeatGateway(bgCtx, g.opts.GatewayID, g.opts.HeartbeatTimeout)

	g.wg.Go(func() {
		g.heartbeatLoop(bgCtx)
	})
	g.wg.Go(func() {
		g.scannerLoop(bgCtx)
	})
	for range 4 {
		g.wg.Go(func() {
			g.fallbackWorker(bgCtx)
		})
	}
}

// StartBusConsumer subscribes this gateway to bus.GatewayLane(GatewayID) for cross-node online pushes and revocations.
func (g *Gateway) StartBusConsumer(ctx context.Context, q bus.Queue) {
	if q == nil {
		return
	}
	lane := bus.GatewayLane(g.opts.GatewayID)
	group := "gw-" + g.opts.GatewayID
	g.wg.Go(func() {
		_ = q.Consume(ctx, lane, group, func(_ context.Context, env bus.Envelope) error {
			switch env.Kind {
			case "online_push":
				var payload struct {
					QoS     protocol.QoS         `json:"qos"`
					Message protocol.PushMessage `json:"message"`
				}
				if err := json.Unmarshal(env.Payload, &payload); err != nil {
					slog.Warn("gateway invalid online_push bus payload", "id", env.ID, "error", err)
					return nil
				}
				g.PushToUser(env.AppID, env.UserID, env.DeviceID, payload.QoS, payload.Message)
			case "revoke":
				var payload struct {
					Notice protocol.RevokeNotice `json:"notice"`
				}
				if err := json.Unmarshal(env.Payload, &payload); err != nil {
					slog.Warn("gateway invalid revoke bus payload", "id", env.ID, "error", err)
					return nil
				}
				g.PushRevoke(env.AppID, env.UserID, payload.Notice)
			}
			return nil
		})
	})
}

func (g *Gateway) fallbackWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-g.fallbackCh:
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			g.backend.OnOfflineFallback(callCtx, job.appID, job.userID, job.deviceID, job.msg)
			cancel()
		}
	}
}

func (g *Gateway) enqueueFallback(ctx context.Context, appID int64, userID, deviceID string, msg protocol.PushMessage) {
	if !g.started.Load() {
		g.backend.OnOfflineFallback(ctx, appID, userID, deviceID, msg)
		return
	}
	select {
	case g.fallbackCh <- fallbackJob{appID: appID, userID: userID, deviceID: deviceID, msg: msg}:
	default:
		slog.WarnContext(ctx, "gateway fallback queue full, dropping fallback", "app_id", appID, "msg_id", msg.MsgID, "device_id", deviceID)
	}
}

func (g *Gateway) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(g.opts.HeartbeatInterval / 2)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := g.router.HeartbeatGateway(ctx, g.opts.GatewayID, g.opts.HeartbeatTimeout); err != nil {
				slog.WarnContext(ctx, "gateway heartbeat failed", "gw_id", g.opts.GatewayID, "error", err)
			}
		}
	}
}

func (g *Gateway) scannerLoop(ctx context.Context) {
	scanInterval := min(g.opts.InflightTimeout/4, time.Second)
	if scanInterval < 20*time.Millisecond {
		scanInterval = 20 * time.Millisecond
	}
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			g.scanConnections(ctx)
		}
	}
}

func (g *Gateway) scanConnections(ctx context.Context) {
	now := time.Now()
	idleCutoffMS := now.Add(-g.opts.HeartbeatTimeout).UnixMilli()

	g.manager.ForEach(func(conn *ClientConn) {
		// Evict zombie connections exceeding heartbeat timeout.
		if conn.lastActiveMS.Load() < idleCutoffMS {
			slog.InfoContext(ctx, "evicting idle gateway connection", "conn_id", conn.ConnID, "user_id", conn.UserID)
			conn.close(websocket.StatusGoingAway, "heartbeat timeout")
			return
		}

		// Fast path: skip inflight mutex completely when no QoS 1 frames are awaiting ACK.
		if conn.inflightCount.Load() == 0 {
			return
		}

		// Scan QoS 1 inflight window: retry once with IsDup=true, then fall back to offline vendor push.
		var toRetry []*inflightEntry
		var toFallback []*inflightEntry

		conn.inflightMu.Lock()
		for msgID, entry := range conn.inflight {
			if now.Sub(entry.sentAt) < g.opts.InflightTimeout {
				continue
			}
			if !entry.retried {
				entry.retried = true
				entry.sentAt = now
				cp := *entry
				toRetry = append(toRetry, &cp)
			} else {
				cp := *entry
				toFallback = append(toFallback, &cp)
				delete(conn.inflight, msgID)
			}
		}
		conn.inflightCount.Store(int32(len(conn.inflight)))
		conn.inflightMu.Unlock()

		for _, e := range toRetry {
			_ = conn.sendFrame(protocol.CmdPush, protocol.QoS1, true, e.seqID, e.msg)
		}
		for _, e := range toFallback {
			g.enqueueFallback(ctx, conn.AppID, conn.UserID, conn.DeviceID, e.msg)
		}
	})
}

func (g *Gateway) acquireIPConn(ip string) bool {
	if g.opts.MaxConnsPerIP <= 0 || ip == "" {
		return true
	}
	g.ipConnsMu.Lock()
	defer g.ipConnsMu.Unlock()
	if g.ipConns[ip] >= g.opts.MaxConnsPerIP {
		return false
	}
	g.ipConns[ip]++
	return true
}

func (g *Gateway) releaseIPConn(ip string) {
	if g.opts.MaxConnsPerIP <= 0 || ip == "" {
		return
	}
	g.ipConnsMu.Lock()
	if n := g.ipConns[ip]; n <= 1 {
		delete(g.ipConns, ip)
	} else {
		g.ipConns[ip] = n - 1
	}
	g.ipConnsMu.Unlock()
}

// ServeHTTP upgrades an HTTP request to a NeoPush WebSocket Binary long connection.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if g.draining.Load() {
		http.Error(w, "gateway draining", http.StatusServiceUnavailable)
		return
	}
	now := time.Now()
	ip := netguard.ClientIP(r, g.opts.TrustedProxies)
	if blocked, retryAfter := g.authGuard.isBlocked(ip, now); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		http.Error(w, "too many authentication failures", http.StatusTooManyRequests)
		return
	}
	if g.ipLimiter != nil && !g.ipLimiter.allow(ip, now) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "upgrade rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	if g.opts.MaxConnections > 0 && g.manager.Count() >= g.opts.MaxConnections {
		http.Error(w, "gateway at max connections", http.StatusServiceUnavailable)
		return
	}
	if !g.acquireIPConn(ip) {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many connections from ip", http.StatusTooManyRequests)
		return
	}
	defer g.releaseIPConn(ip)
	if g.opts.MaxPendingAuth > 0 {
		if cur := g.pendingAuth.Add(1); cur > g.opts.MaxPendingAuth {
			g.pendingAuth.Add(-1)
			http.Error(w, "too many pending auth connections", http.StatusServiceUnavailable)
			return
		}
	} else {
		g.pendingAuth.Add(1)
	}
	authReleased := false
	releasePendingAuth := func() {
		if !authReleased {
			authReleased = true
			g.pendingAuth.Add(-1)
		}
	}
	defer releasePendingAuth()

	acceptOpts := &websocket.AcceptOptions{}
	switch {
	case len(g.opts.AllowedOrigins) > 0:
		acceptOpts.OriginPatterns = g.opts.AllowedOrigins
	case g.opts.AllowAnyOrigin:
		acceptOpts.InsecureSkipVerify = true
	default:
		// Native clients omit Origin (allowed); browser requests must match same-origin.
		acceptOpts.InsecureSkipVerify = false
	}

	wsConn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		slog.DebugContext(r.Context(), "websocket accept failed", "error", err)
		return
	}
	// Tight pre-auth read limit; raised to MaxBodyLen after AUTH succeeds.
	wsConn.SetReadLimit(int64(protocol.HeaderSize) + 60 + maxAuthFrameBytes)

	g.wg.Add(1)
	defer g.wg.Done()
	g.handleConnection(r.Context(), wsConn, ip, r.UserAgent(), releasePendingAuth)
}

func validatePushChannel(vendor, pushToken string, webPushSub json.RawMessage, clearPushToken, allowUnsafeEndpoints bool) error {
	if clearPushToken {
		return nil
	}
	if len(pushToken) > maxPushTokenLen {
		return errors.New("push_token exceeds 512 bytes")
	}
	if vendor == "" {
		return nil
	}
	if !validVendorRe.MatchString(vendor) {
		return errors.New("invalid vendor identifier")
	}
	if vendor == "none" {
		return nil
	}
	if vendor == "webpush" {
		if len(webPushSub) == 0 || len(webPushSub) > maxWebPushSubBytes {
			return errors.New("web_push_sub must be a valid JSON object <= 4096 bytes")
		}
		var sub struct {
			Endpoint string `json:"endpoint"`
			Keys     struct {
				P256dh string `json:"p256dh"`
				Auth   string `json:"auth"`
			} `json:"keys"`
		}
		if err := json.Unmarshal(webPushSub, &sub); err != nil || sub.Endpoint == "" || sub.Keys.P256dh == "" || sub.Keys.Auth == "" {
			return errors.New("web_push_sub requires endpoint, keys.p256dh, and keys.auth")
		}
		if allowUnsafeEndpoints {
			if _, err := netguard.ValidateHTTPOrHTTPSURL(sub.Endpoint); err != nil {
				return errors.New("web_push_sub endpoint must be a valid http or https url")
			}
		} else {
			if _, err := netguard.ValidateHTTPSURL(sub.Endpoint); err != nil {
				return errors.New("web_push_sub endpoint must be a public https url")
			}
		}
		return nil
	}
	if pushToken == "" {
		return errors.New("push_token is required for non-webpush vendor")
	}
	return nil
}

func (g *Gateway) handleConnection(parentCtx context.Context, wsConn *websocket.Conn, clientIP, httpUserAgent string, releasePendingAuth func()) {
	connCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	// Step 1: Expect uncompressed binary AUTH_REQ within configured AuthTimeout.
	authCtx, authCancel := context.WithTimeout(connCtx, g.opts.AuthTimeout)
	msgType, raw, err := wsConn.Read(authCtx)
	authCancel()
	if err != nil || msgType != websocket.MessageBinary {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = wsConn.Close(websocket.StatusPolicyViolation, "expected binary AUTH_REQ")
		return
	}
	if len(raw) >= protocol.HeaderSize {
		if hdr, hErr := protocol.DecodeHeader(raw[:protocol.HeaderSize]); hErr == nil && hdr.Compress != protocol.CompressNone {
			g.authGuard.recordFailure(clientIP, time.Now())
			_ = wsConn.Close(websocket.StatusPolicyViolation, "compressed AUTH_REQ rejected")
			return
		}
	}
	frame, err := protocol.DecodeFrame(raw)
	if err != nil || frame.Header.Cmd != protocol.CmdAuthReq || frame.Header.Compress != protocol.CompressNone {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = wsConn.Close(websocket.StatusPolicyViolation, "invalid AUTH_REQ frame")
		return
	}

	var authReq protocol.AuthReq
	if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &authReq); err != nil {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "malformed auth payload"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "malformed auth payload")
		return
	}
	if authReq.Platform != "" && authReq.Platform != "web" && authReq.Platform != "ios" && authReq.Platform != "android" {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "invalid platform"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "invalid platform")
		return
	}

	secrets, err := g.secrets.GetAll(connCtx, authReq.AppID)
	if err != nil {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "unauthorized"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
	claims, err := VerifyClientTokenAny(authReq.Token, secrets, time.Now())
	if err != nil || claims.AppID != authReq.AppID {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "unauthorized"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
	if claims.DeviceID == "" {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "device_id claim required"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "device_id claim required")
		return
	}
	if authReq.DeviceID != "" && authReq.DeviceID != claims.DeviceID {
		g.authGuard.recordFailure(clientIP, time.Now())
		_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "device_id mismatch"})
		_ = wsConn.Close(websocket.StatusPolicyViolation, "device_id mismatch")
		return
	}
	g.authGuard.recordSuccess(clientIP)
	authReq.DeviceID = claims.DeviceID
	releasePendingAuth()
	wsConn.SetReadLimit(int64(protocol.HeaderSize) + 60 + int64(protocol.MaxBodyLen))

	connID := fmt.Sprintf("%s-%d", g.opts.GatewayID, g.connSeq.Add(1))
	ua := authReq.UserAgent
	if ua == "" {
		ua = httpUserAgent
	}
	cc := &ClientConn{
		ConnID:          connID,
		AppID:           claims.AppID,
		UserID:          claims.UserID,
		DeviceID:        authReq.DeviceID,
		Platform:        authReq.Platform,
		UserAgent:       ua,
		Codec:           frame.Header.Codec,
		ws:              wsConn,
		sendCh:          make(chan []byte, 256),
		closed:          make(chan struct{}),
		inflight:        make(map[int64]*inflightEntry),
		synced:          make(map[int64]int64),
		maxFramesPerSec: g.opts.MaxFramesPerSec,
		maxFrameBurst:   max(g.opts.MaxFramesPerSec*2, 20),
	}
	cc.touch()

	// Kick any stale local connection belonging to the exact same (appID, deviceID)
	// including anonymous devices, and enforce MaxConnsPerUser across distinct devices.
	if existing, ok := g.manager.GetByDevice(cc.AppID, cc.DeviceID); ok && existing.ConnID != cc.ConnID {
		_ = existing.sendFrame(protocol.CmdKick, protocol.QoS0, false, existing.nextSeq(), protocol.KickNotice{Reason: "reconnected_elsewhere"})
		existing.close(websocket.StatusPolicyViolation, "reconnected_elsewhere")
	}
	if cc.UserID != "" {
		existingConns := g.manager.GetByUser(cc.AppID, cc.UserID)
		otherDevices := 0
		for _, existing := range existingConns {
			if existing.DeviceID == cc.DeviceID && existing.ConnID != cc.ConnID {
				_ = existing.sendFrame(protocol.CmdKick, protocol.QoS0, false, existing.nextSeq(), protocol.KickNotice{Reason: "reconnected_elsewhere"})
				existing.close(websocket.StatusPolicyViolation, "reconnected_elsewhere")
				continue
			}
			otherDevices++
		}
		if g.opts.MaxConnsPerUser > 0 && otherDevices >= g.opts.MaxConnsPerUser {
			_ = writeImmediateFrame(connCtx, wsConn, frame.Header.Codec, protocol.CmdAuthResp, frame.Header.SeqID, protocol.AuthResp{OK: false, Error: "too many concurrent connections"})
			_ = wsConn.Close(websocket.StatusPolicyViolation, "too many concurrent connections")
			return
		}
	}

	// Load user's persisted topics into sharded manager and register route.
	var topics []string
	if cc.UserID != "" {
		topics, _ = g.backend.ListUserTopics(connCtx, cc.AppID, cc.UserID)
	}
	g.manager.Add(cc, topics)

	if cc.UserID != "" {
		_ = g.router.SetRoute(connCtx, cc.AppID, cc.UserID, cc.DeviceID, router.Route{
			GatewayID: g.opts.GatewayID,
			ConnID:    cc.ConnID,
			Platform:  cc.Platform,
			Timestamp: time.Now().UnixMilli(),
		})
	}

	authVendor := authReq.Vendor
	authPushToken := authReq.PushToken
	authWebPushSub := authReq.WebPushSub
	if err := validatePushChannel(authVendor, authPushToken, authWebPushSub, false, g.opts.AllowUnsafeWebPushEndpoints); err != nil {
		slog.WarnContext(connCtx, "ignoring invalid push channel metadata on AUTH_REQ",
			"app_id", cc.AppID, "device_id", cc.DeviceID, "error", err)
		authVendor, authPushToken, authWebPushSub = "", "", nil
	}
	if err := g.backend.RegisterConnectedDevice(connCtx, ConnectedDeviceInfo{
		AppID:          cc.AppID,
		UserID:         cc.UserID,
		DeviceID:       cc.DeviceID,
		Platform:       cc.Platform,
		Vendor:         authVendor,
		PushToken:      authPushToken,
		WebPushSub:     authWebPushSub,
		Locale:         authReq.Locale,
		Timezone:       authReq.Timezone,
		AppVersion:     authReq.AppVersion,
		OSName:         authReq.OSName,
		OSVersion:      authReq.OSVersion,
		BrowserName:    authReq.BrowserName,
		BrowserVersion: authReq.BrowserVersion,
		DeviceModel:    authReq.DeviceModel,
		SDKVersion:     authReq.SDKVersion,
		UserAgent:      ua,
		EnvMeta:        authReq.EnvMeta,
	}); err != nil {
		slog.WarnContext(connCtx, "auto-register connected device failed",
			"app_id", cc.AppID, "user_id", cc.UserID, "device_id", cc.DeviceID, "error", err)
	}

	var latestSeq int64
	if cc.UserID != "" {
		latestSeq, _ = g.backend.GetUserLatestInboxSeq(connCtx, cc.AppID, cc.UserID)
	}
	vapidPubKey, _ := g.backend.GetAppVAPIDPublicKey(connCtx, cc.AppID)

	// Start dedicated writer goroutine so concurrent sends never race on websocket.Write.
	var writerWG sync.WaitGroup
	writerWG.Go(func() {
		g.writeLoop(connCtx, cc)
	})

	_ = cc.sendFrame(protocol.CmdAuthResp, protocol.QoS0, false, frame.Header.SeqID, protocol.AuthResp{
		OK:             true,
		ConnID:         cc.ConnID,
		LatestInboxSeq: latestSeq,
		HeartbeatSec:   int32(g.opts.HeartbeatInterval.Seconds()),
		VAPIDPublicKey: vapidPubKey,
	})

	// Step 2: Main read loop.
	g.readLoop(connCtx, cc)

	// Step 3: Clean up connection, drain any unacked inflight QoS 1 messages to offline fallback, and CAS-remove route.
	cc.close(websocket.StatusNormalClosure, "closed")
	cancel()
	writerWG.Wait()
	g.manager.Remove(cc)

	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cleanupCancel()

	if cc.UserID != "" {
		_, _ = g.router.RemoveRouteCAS(cleanupCtx, cc.AppID, cc.UserID, cc.DeviceID, cc.ConnID)
	}
	g.flushInflightFallback(cleanupCtx, cc)
}

func (g *Gateway) writeLoop(ctx context.Context, cc *ClientConn) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-cc.closed:
			return
		case raw := <-cc.sendCh:
			writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := cc.ws.Write(writeCtx, websocket.MessageBinary, raw)
			cancel()
			if err != nil {
				cc.close(websocket.StatusGoingAway, "write failed")
				return
			}
		}
	}
}

func (g *Gateway) recordViolation(cc *ClientConn, code int32, msg string) bool {
	cc.violations++
	if cc.violations >= maxViolationsPerConn {
		_ = cc.sendFrame(protocol.CmdError, protocol.QoS0, false, cc.nextSeq(), protocol.ErrorFrame{Code: code, Message: "protocol violation limit exceeded"})
		cc.close(websocket.StatusPolicyViolation, "protocol violation limit exceeded")
		return true
	}
	if code != 429 || cc.violations == 1 {
		_ = cc.sendFrame(protocol.CmdError, protocol.QoS0, false, cc.nextSeq(), protocol.ErrorFrame{Code: code, Message: msg})
	}
	return false
}

func (g *Gateway) readLoop(ctx context.Context, cc *ClientConn) {
	for {
		msgType, raw, err := cc.ws.Read(ctx)
		if err != nil {
			return
		}
		if msgType != websocket.MessageBinary {
			if g.recordViolation(cc, 400, "binary frame required") {
				return
			}
			continue
		}
		frame, err := protocol.DecodeFrame(raw)
		if err != nil {
			if g.recordViolation(cc, 400, "invalid frame") {
				return
			}
			continue
		}
		if !cc.allowFrame(time.Now()) {
			if g.recordViolation(cc, 429, "rate limit exceeded") {
				return
			}
			continue
		}
		cc.touch()
		valid, disconnect := g.dispatchFrame(ctx, cc, frame)
		if disconnect {
			return
		}
		if valid && cc.violations > 0 {
			cc.violations--
		}
	}
}

func (g *Gateway) dispatchFrame(ctx context.Context, cc *ClientConn, frame protocol.Frame) (valid bool, disconnect bool) {
	switch frame.Header.Cmd {
	case protocol.CmdPing:
		_ = cc.sendFrame(protocol.CmdPong, protocol.QoS0, false, frame.Header.SeqID, nil)
		return true, false

	case protocol.CmdPushAck:
		var ack protocol.PushAck
		if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &ack); err != nil {
			return false, g.recordViolation(cc, 400, "invalid push_ack")
		}
		if len(ack.MsgIDs) > maxPushAckMsgIDs || ack.MaxInboxSeq < 0 {
			return false, g.recordViolation(cc, 400, "invalid push_ack bounds")
		}
		cc.inflightMu.Lock()
		var ackedEntries []*inflightEntry
		for _, id := range ack.MsgIDs {
			if e, ok := cc.inflight[id]; ok {
				ackedEntries = append(ackedEntries, e)
				delete(cc.inflight, id)
			}
		}
		cc.inflightCount.Store(int32(len(cc.inflight)))
		cc.inflightMu.Unlock()
		for _, e := range ackedEntries {
			g.backend.RecordDelivered(ctx, cc.AppID, e.msg.TaskID, e.msg.MsgID, cc.UserID, cc.DeviceID)
		}
		// Also account for deliveries of messages caught up via SYNC_RESP.
		type syncedAck struct{ msgID, taskID int64 }
		var syncedAcked []syncedAck
		cc.syncedMu.Lock()
		for _, id := range ack.MsgIDs {
			if taskID, ok := cc.synced[id]; ok {
				syncedAcked = append(syncedAcked, syncedAck{msgID: id, taskID: taskID})
				delete(cc.synced, id)
			}
		}
		cc.syncedMu.Unlock()
		for _, sa := range syncedAcked {
			g.backend.RecordDelivered(ctx, cc.AppID, sa.taskID, sa.msgID, cc.UserID, cc.DeviceID)
		}
		if cc.UserID != "" && ack.MaxInboxSeq > 0 {
			_, _ = g.router.UpdateDeviceAckSeq(ctx, cc.AppID, cc.UserID, cc.DeviceID, ack.MaxInboxSeq)
		}
		return true, false

	case protocol.CmdSyncReq:
		if cc.UserID == "" {
			_ = cc.sendFrame(protocol.CmdSyncResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SyncResp{})
			return true, false
		}
		var req protocol.SyncReq
		if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &req); err != nil {
			return false, g.recordViolation(cc, 400, "invalid sync_req")
		}
		if req.LastInboxSeq < 0 {
			return false, g.recordViolation(cc, 400, "invalid last_inbox_seq")
		}
		limit := int(req.Limit)
		if limit <= 0 || limit > 100 {
			limit = 50
		}
		msgs, hasMore, latestSeq, err := g.backend.SyncUserInbox(ctx, cc.AppID, cc.UserID, cc.DeviceID, req.LastInboxSeq, limit)
		if err != nil {
			_ = cc.sendFrame(protocol.CmdError, protocol.QoS0, false, cc.nextSeq(), protocol.ErrorFrame{Code: 500, Message: "sync failed", RefSeqID: frame.Header.SeqID})
			return true, false
		}
		cc.syncedMu.Lock()
		for _, m := range msgs {
			if len(cc.synced) >= maxSyncedTracked {
				break
			}
			cc.synced[m.MsgID] = m.TaskID
		}
		cc.syncedMu.Unlock()
		_ = cc.sendFrame(protocol.CmdSyncResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SyncResp{
			Messages:       msgs,
			HasMore:        hasMore,
			LatestInboxSeq: latestSeq,
		})
		return true, false

	case protocol.CmdSubReq:
		var req protocol.SubReq
		if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &req); err != nil {
			_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "invalid sub_req"})
			return false, false
		}
		if cc.UserID == "" {
			_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "user_id required for topics"})
			return false, false
		}
		if len(req.Topics) == 0 || len(req.Topics) > maxTopicsPerConn {
			_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "invalid topics count"})
			return false, false
		}
		for _, t := range req.Topics {
			if !validTopicRe.MatchString(t) {
				_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "invalid topic name"})
				return false, false
			}
		}
		switch req.Action {
		case "subscribe":
			if len(cc.TopicsSnapshot())+len(req.Topics) > maxTopicsPerConn {
				_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "topic subscription limit exceeded"})
				return false, false
			}
			if err := g.backend.SubscribeTopics(ctx, cc.AppID, cc.UserID, req.Topics); err != nil {
				slog.WarnContext(ctx, "subscribe topics backend failed", "app_id", cc.AppID, "user_id", cc.UserID, "error", err)
				_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "subscribe failed"})
				return true, false
			}
			for _, t := range req.Topics {
				g.manager.Subscribe(cc, t)
			}
		case "unsubscribe":
			if err := g.backend.UnsubscribeTopics(ctx, cc.AppID, cc.UserID, req.Topics); err != nil {
				slog.WarnContext(ctx, "unsubscribe topics backend failed", "app_id", cc.AppID, "user_id", cc.UserID, "error", err)
				_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "unsubscribe failed"})
				return true, false
			}
			for _, t := range req.Topics {
				g.manager.Unsubscribe(cc, t)
			}
		default:
			_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: false, Error: "unknown action"})
			return false, false
		}
		_ = cc.sendFrame(protocol.CmdSubResp, protocol.QoS0, false, frame.Header.SeqID, protocol.SubResp{OK: true})
		return true, false

	case protocol.CmdReceipt:
		var report protocol.ReceiptReport
		if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &report); err != nil {
			return false, g.recordViolation(cc, 400, "invalid receipt")
		}
		if report.MsgID <= 0 || report.TaskID < 0 || (report.EventType != "displayed" && report.EventType != "clicked") {
			return false, g.recordViolation(cc, 400, "invalid receipt fields")
		}
		g.backend.RecordReceipt(ctx, cc.AppID, cc.UserID, cc.DeviceID, report)
		return true, false

	case protocol.CmdDeviceUpdateReq:
		var req protocol.DeviceUpdateReq
		if err := protocol.UnmarshalPayload(frame.Header.Codec, frame.Body, &req); err != nil {
			_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: "invalid device_update_req"})
			return false, false
		}
		if req.Platform != "" && req.Platform != "web" && req.Platform != "ios" && req.Platform != "android" {
			_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: "platform must be web, ios, or android"})
			return false, false
		}
		if err := validatePushChannel(req.Vendor, req.PushToken, req.WebPushSub, req.ClearPushToken, g.opts.AllowUnsafeWebPushEndpoints); err != nil {
			_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: err.Error()})
			return false, false
		}
		hasDND := false
		var dndStart, dndEnd *int16
		if req.ClearDND {
			hasDND = true
		} else if req.DNDStartMin != nil || req.DNDEndMin != nil {
			if req.DNDStartMin == nil || req.DNDEndMin == nil {
				_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: "both dnd_start_min and dnd_end_min are required"})
				return false, false
			}
			if *req.DNDStartMin < 0 || *req.DNDStartMin > 1439 || *req.DNDEndMin < 0 || *req.DNDEndMin > 1439 {
				_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: "dnd minutes must be in [0, 1439]"})
				return false, false
			}
			hasDND = true
			dndStart = req.DNDStartMin
			dndEnd = req.DNDEndMin
		}
		ua := req.UserAgent
		if ua == "" {
			ua = cc.UserAgent
		}
		platform := req.Platform
		if platform == "" {
			platform = cc.Platform
		}
		if err := g.backend.RegisterConnectedDevice(ctx, ConnectedDeviceInfo{
			AppID:          cc.AppID,
			UserID:         cc.UserID,
			DeviceID:       cc.DeviceID,
			Platform:       platform,
			Vendor:         req.Vendor,
			PushToken:      req.PushToken,
			WebPushSub:     req.WebPushSub,
			ClearPushToken: req.ClearPushToken,
			Locale:         req.Locale,
			Timezone:       req.Timezone,
			AppVersion:     req.AppVersion,
			OSName:         req.OSName,
			OSVersion:      req.OSVersion,
			BrowserName:    req.BrowserName,
			BrowserVersion: req.BrowserVersion,
			DeviceModel:    req.DeviceModel,
			SDKVersion:     req.SDKVersion,
			UserAgent:      ua,
			EnvMeta:        req.EnvMeta,
			DNDStartMin:    dndStart,
			DNDEndMin:      dndEnd,
			HasDND:         hasDND,
		}); err != nil {
			slog.WarnContext(ctx, "device_update_req backend failed", "app_id", cc.AppID, "device_id", cc.DeviceID, "error", err)
			_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: false, Error: "update failed"})
			return true, false
		}
		_ = cc.sendFrame(protocol.CmdDeviceUpdateResp, protocol.QoS0, false, frame.Header.SeqID, protocol.DeviceUpdateResp{OK: true})
		return true, false

	default:
		return false, g.recordViolation(cc, 400, "unsupported command")
	}
}

// PushToUser delivers msg to online connections of (appID, userID), optionally filtered to targetDeviceID.
// It returns the set of device IDs that accepted the frame into their outbound queue.
func (g *Gateway) PushToUser(appID int64, userID, targetDeviceID string, qos protocol.QoS, msg protocol.PushMessage) []string {
	conns := g.manager.GetByUser(appID, userID)
	var delivered []string
	for _, cc := range conns {
		if targetDeviceID != "" && cc.DeviceID != targetDeviceID {
			continue
		}
		if g.deliverToConn(cc, qos, msg) {
			delivered = append(delivered, cc.DeviceID)
		}
	}
	return delivered
}

// PushToTopic delivers a QoS 0 message to all local connections subscribed to (appID, topic).
func (g *Gateway) PushToTopic(appID int64, topic string, msg protocol.PushMessage) int {
	conns := g.manager.GetByTopic(appID, topic)
	count := 0
	for _, cc := range conns {
		if g.deliverToConn(cc, protocol.QoS0, msg) {
			count++
		}
	}
	return count
}

// PushToApp broadcasts a QoS 0 message to all local connections of appID.
func (g *Gateway) PushToApp(appID int64, msg protocol.PushMessage) int {
	conns := g.manager.GetByApp(appID)
	count := 0
	for _, cc := range conns {
		if g.deliverToConn(cc, protocol.QoS0, msg) {
			count++
		}
	}
	return count
}

// PushRevoke sends a REVOKE frame to all online connections of appID (or a specific user if userID != "").
func (g *Gateway) PushRevoke(appID int64, userID string, notice protocol.RevokeNotice) int {
	var conns []*ClientConn
	if userID != "" {
		conns = g.manager.GetByUser(appID, userID)
	} else {
		conns = g.manager.GetByApp(appID)
	}
	sent := 0
	for _, cc := range conns {
		if err := cc.sendFrame(protocol.CmdRevoke, protocol.QoS1, false, cc.nextSeq(), notice); err == nil {
			sent++
		}
	}
	return sent
}

func (g *Gateway) deliverToConn(cc *ClientConn, qos protocol.QoS, msg protocol.PushMessage) bool {
	seqID := cc.nextSeq()
	if qos == protocol.QoS1 {
		cc.inflightMu.Lock()
		cc.inflight[msg.MsgID] = &inflightEntry{
			msg:    msg,
			codec:  cc.Codec,
			sentAt: time.Now(),
			seqID:  seqID,
		}
		cc.inflightCount.Store(int32(len(cc.inflight)))
		cc.inflightMu.Unlock()
	}
	if err := cc.sendFrame(protocol.CmdPush, qos, false, seqID, msg); err != nil {
		if qos == protocol.QoS1 {
			cc.inflightMu.Lock()
			delete(cc.inflight, msg.MsgID)
			cc.inflightCount.Store(int32(len(cc.inflight)))
			cc.inflightMu.Unlock()
		}
		return false
	}
	return true
}

func (g *Gateway) flushInflightFallback(ctx context.Context, cc *ClientConn) {
	cc.inflightMu.Lock()
	remaining := make([]*inflightEntry, 0, len(cc.inflight))
	for id, e := range cc.inflight {
		remaining = append(remaining, e)
		delete(cc.inflight, id)
	}
	cc.inflightCount.Store(0)
	cc.inflightMu.Unlock()

	for _, e := range remaining {
		g.enqueueFallback(ctx, cc.AppID, cc.UserID, cc.DeviceID, e.msg)
	}
}

// Shutdown performs graceful gateway drain: sends RECONNECT with random jitter, waits for inflight ACKs,
// falls back remaining unacked QoS 1 messages, closes all connections, and waits for all goroutines.
func (g *Gateway) Shutdown(ctx context.Context) error {
	g.draining.Store(true)
	if g.bgCancel != nil {
		g.bgCancel()
	}

	conns := g.manager.All()
	for _, cc := range conns {
		delayMS := int32(500 + rand.IntN(2500))
		_ = cc.sendFrame(protocol.CmdReconnect, protocol.QoS0, false, cc.nextSeq(), protocol.ReconnectNotice{
			Reason:  "gateway_shutdown",
			DelayMS: delayMS,
		})
	}

	// Brief drain window so clients can flush pending PUSH_ACKs before socket teardown.
	drainDeadline := min(g.opts.DrainTimeout, 2*time.Second)
	timer := time.NewTimer(drainDeadline)
	defer timer.Stop()

	waitTick := time.NewTicker(25 * time.Millisecond)
	defer waitTick.Stop()

drainLoop:
	for {
		if !g.hasInflight() && g.manager.Count() == 0 {
			break drainLoop
		}
		select {
		case <-ctx.Done():
			break drainLoop
		case <-timer.C:
			break drainLoop
		case <-waitTick.C:
		}
	}

	for _, cc := range g.manager.All() {
		cc.close(websocket.StatusGoingAway, "gateway_shutdown")
	}

	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *Gateway) hasInflight() bool {
	found := false
	g.manager.ForEach(func(cc *ClientConn) {
		if !found && cc.inflightCount.Load() > 0 {
			found = true
		}
	})
	return found
}

func writeImmediateFrame(ctx context.Context, ws *websocket.Conn, codec protocol.Codec, cmd protocol.Command, seqID uint64, payload any) error {
	body, err := protocol.MarshalPayload(codec, payload)
	if err != nil {
		return err
	}
	raw, err := protocol.EncodeFrame(protocol.Frame{
		Header: protocol.Header{
			Version: protocol.ProtocolVersion,
			Codec:   codec,
			Cmd:     cmd,
			SeqID:   seqID,
		},
		Body: body,
	})
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageBinary, raw)
}
