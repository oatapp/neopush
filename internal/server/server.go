package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/deviceenv"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

var (
	errBodyTooLarge  = errors.New("server: request body exceeds limit")
	validRequestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// ReadinessCheck validates an external dependency (e.g. PostgreSQL or Redis) for /readyz.
type ReadinessCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Options configures optional server hardening, role isolation, rate limits, and readiness checks.
type Options struct {
	AdminToken            string
	NonceStore            NonceStore
	QPSLimiter            QPSLimiter
	APIReadTimeout        time.Duration
	APIWriteTimeout       time.Duration
	AllowUnsafeWebhookURL bool
	DisablePublicAPI      bool
	DisableWS             bool
	RetentionDays         int
	TrustedProxies        []netip.Prefix
	EnableHSTS            bool
	ReadinessChecks       []ReadinessCheck
}

// Server wires NeoPush's /v1 REST API, WebSocket gateway, internal admin/metrics listener, and optional Web Console UI.
type Server struct {
	store                 storage.Store
	engine                *logic.Engine
	gateway               *gateway.Gateway
	analytics             *analytics.Service
	keyring               *config.KeyRing
	idGen                 *snowflake.Generator
	nonces                NonceStore
	qpsLimiter            QPSLimiter
	authThrottler         *authn.LoginThrottler
	trustedProxies        []netip.Prefix
	enableHSTS            bool
	adminToken            string
	apiReadTimeout        time.Duration
	apiWriteTimeout       time.Duration
	allowUnsafeWebhookURL bool
	disablePublicAPI      bool
	disableWS             bool
	retentionDays         int
	readinessChecks       []ReadinessCheck
	uiHandler             http.Handler
	mux                   *http.ServeMux
	adminMux              *http.ServeMux
}

// New creates a configured Server with default options.
func New(
	store storage.Store,
	engine *logic.Engine,
	gw *gateway.Gateway,
	sink *analytics.Service,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	uiHandler http.Handler,
) *Server {
	return NewWithOptions(store, engine, gw, sink, keyring, idGen, uiHandler, Options{})
}

// NewWithOptions creates a configured Server with explicit hardening options.
func NewWithOptions(
	store storage.Store,
	engine *logic.Engine,
	gw *gateway.Gateway,
	sink *analytics.Service,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	uiHandler http.Handler,
	opts Options,
) *Server {
	nonces := opts.NonceStore
	if nonces == nil {
		nonces = NewNonceCache(5 * time.Minute)
	}
	qpsLimiter := opts.QPSLimiter
	if qpsLimiter == nil {
		qpsLimiter = NewMemoryQPSLimiter()
	}
	readTimeout := opts.APIReadTimeout
	if readTimeout <= 0 {
		readTimeout = 15 * time.Second
	}
	writeTimeout := opts.APIWriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = 30 * time.Second
	}
	s := &Server{
		store:                 store,
		engine:                engine,
		gateway:               gw,
		analytics:             sink,
		keyring:               keyring,
		idGen:                 idGen,
		nonces:                nonces,
		qpsLimiter:            qpsLimiter,
		authThrottler:         authn.NewLoginThrottler(30, 5*time.Minute),
		trustedProxies:        opts.TrustedProxies,
		enableHSTS:            opts.EnableHSTS,
		adminToken:            opts.AdminToken,
		apiReadTimeout:        readTimeout,
		apiWriteTimeout:       writeTimeout,
		allowUnsafeWebhookURL: opts.AllowUnsafeWebhookURL,
		disablePublicAPI:      opts.DisablePublicAPI,
		disableWS:             opts.DisableWS,
		retentionDays:         opts.RetentionDays,
		readinessChecks:       opts.ReadinessChecks,
		uiHandler:             uiHandler,
		mux:                   http.NewServeMux(),
		adminMux:              http.NewServeMux(),
	}
	s.registerRoutes()
	s.registerAdminRoutes()
	return s
}

func withSecurityHeaders(next http.Handler, hsts bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		if hsts {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// Handler returns the public http.Handler (/v1 S2S API, /ws gateway, /livez, /readyz, /healthz, optional console UI).
// Admin tenant-management routes and Prometheus /metrics are served exclusively on AdminHandler().
func (s *Server) Handler() http.Handler {
	return withSecurityHeaders(s.mux, s.enableHSTS)
}

// AdminHandler returns the internal http.Handler serving /metrics, /livez, /readyz, and token-protected admin routes.
func (s *Server) AdminHandler() http.Handler {
	return withSecurityHeaders(s.adminMux, s.enableHSTS)
}

// MountPublicHandler mounts an additional handler (such as Tenant Portal) on the public mux.
func (s *Server) MountPublicHandler(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
}

// MountAdminHandler mounts an additional handler (such as Admin Dashboard) on the internal admin mux.
func (s *Server) MountAdminHandler(pattern string, h http.Handler) {
	s.adminMux.Handle(pattern, h)
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) withAPIDeadlines(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := r.Header.Get("X-Request-ID")
		if !validRequestIDRe.MatchString(reqID) {
			reqID = newRequestID()
		}
		w.Header().Set("X-Request-ID", reqID)

		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(start.Add(s.apiReadTimeout))
		_ = rc.SetWriteDeadline(start.Add(s.apiWriteTimeout))

		sw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK}
		next(sw, r)

		dur := time.Since(start)
		if s.analytics != nil {
			s.analytics.Metrics().ObserveHTTP(sw.status, dur)
		}
		if sw.status >= 400 {
			slog.WarnContext(r.Context(), "http api request",
				"req_id", reqID, "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", dur.Milliseconds())
		}
	}
}

func (s *Server) registerRoutes() {
	// Liveness & readiness probes + WebSocket long-connection endpoint (no write deadline on /ws hijack).
	s.mux.HandleFunc("GET /livez", s.handleLivez)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.HandleFunc("GET /healthz", s.handleReadyz)
	if s.gateway != nil && !s.disableWS {
		s.mux.Handle("GET /ws", s.gateway)
	}

	if !s.disablePublicAPI {
		// S2S HMAC-authenticated /v1 API endpoints.
		s.mux.HandleFunc("POST /v1/auth/token", s.withAPIDeadlines(s.requireHMACAuth(s.handleMintClientToken)))
		s.mux.HandleFunc("POST /v1/push", s.withAPIDeadlines(s.requireHMACAuth(s.handleSubmitPush)))
		s.mux.HandleFunc("POST /v1/push/revoke", s.withAPIDeadlines(s.requireHMACAuth(s.handleRevokePush)))

		s.mux.HandleFunc("POST /v1/devices", s.withAPIDeadlines(s.requireHMACAuth(s.handleRegisterDevice)))
		s.mux.HandleFunc("GET /v1/devices", s.withAPIDeadlines(s.requireHMACAuth(s.handleListDevices)))
		s.mux.HandleFunc("GET /v1/devices/analytics", s.withAPIDeadlines(s.requireHMACAuth(s.handleDeviceAnalytics)))
		s.mux.HandleFunc("POST /v1/devices/{device_id}/bind", s.withAPIDeadlines(s.requireHMACAuth(s.handleBindDevice)))
		s.mux.HandleFunc("POST /v1/devices/{device_id}/unbind", s.withAPIDeadlines(s.requireHMACAuth(s.handleUnbindDevice)))
		s.mux.HandleFunc("PUT /v1/devices/{device_id}/tags", s.withAPIDeadlines(s.requireHMACAuth(s.handleUpdateTags)))
		s.mux.HandleFunc("DELETE /v1/devices/{device_id}", s.withAPIDeadlines(s.requireHMACAuth(s.handleDeleteDevice)))
		s.mux.HandleFunc("DELETE /v1/users/{user_id}", s.withAPIDeadlines(s.requireHMACAuth(s.handleDeleteUser)))

		s.mux.HandleFunc("POST /v1/topics/subscribe", s.withAPIDeadlines(s.requireHMACAuth(s.handleSubscribeTopics)))
		s.mux.HandleFunc("POST /v1/topics/unsubscribe", s.withAPIDeadlines(s.requireHMACAuth(s.handleUnsubscribeTopics)))
		s.mux.HandleFunc("POST /v1/templates", s.withAPIDeadlines(s.requireHMACAuth(s.handleUpsertTemplate)))
		s.mux.HandleFunc("POST /v1/receipts", s.withAPIDeadlines(s.requireHMACAuth(s.handleReportReceipt)))

		s.mux.HandleFunc("GET /v1/overview", s.withAPIDeadlines(s.requireHMACAuth(s.handleOverview)))
		s.mux.HandleFunc("GET /v1/tasks", s.withAPIDeadlines(s.requireHMACAuth(s.handleListTasks)))
		s.mux.HandleFunc("POST /v1/tasks/{task_id}/cancel", s.withAPIDeadlines(s.requireHMACAuth(s.handleCancelTask)))
		s.mux.HandleFunc("GET /v1/tasks/{task_id}/stats", s.withAPIDeadlines(s.requireHMACAuth(s.handleTaskStats)))
		s.mux.HandleFunc("GET /v1/messages/{msg_id}/trace", s.withAPIDeadlines(s.requireHMACAuth(s.handleMessageTrace)))
	}

	if s.uiHandler != nil {
		// Register on methodless "/" so methodless sub-mux mounts like "/portal/"
		// do not conflict under Go 1.22+ ServeMux precedence rules.
		s.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
				return
			}
			s.uiHandler.ServeHTTP(w, r)
		}))
	}
}

func (s *Server) registerAdminRoutes() {
	s.adminMux.HandleFunc("GET /livez", s.handleLivez)
	s.adminMux.HandleFunc("GET /readyz", s.handleReadyz)
	s.adminMux.HandleFunc("GET /healthz", s.handleReadyz)
	if s.analytics != nil {
		s.adminMux.Handle("GET /metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.gateway != nil {
				s.analytics.Metrics().ActiveConnections.Store(s.gateway.Manager().Count())
			}
			s.analytics.Metrics().ServeHTTP(w, r)
		}))
	}

	// Register interim bearer-token admin endpoints only when an admin token is configured.
	if s.adminToken != "" {
		s.adminMux.HandleFunc("GET /v1/apps", s.withAPIDeadlines(s.requireAdminAuth(s.handleListApps)))
		s.adminMux.HandleFunc("POST /v1/apps", s.withAPIDeadlines(s.requireAdminAuth(s.handleCreateApp)))
		s.adminMux.HandleFunc("GET /v1/console/overview", s.withAPIDeadlines(s.requireAdminAuth(s.handleConsoleOverview)))
	}
}

func (s *Server) handleLivez(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "alive",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	var conns int64
	if s.gateway != nil {
		if s.gateway.IsDraining() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "draining",
			})
			return
		}
		conns = s.gateway.Manager().Count()
	}

	checkCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	checks := make(map[string]string, len(s.readinessChecks)+1)
	if s.store != nil {
		if err := s.store.Ping(checkCtx); err != nil {
			checks["storage"] = "error"
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"checks": checks,
			})
			return
		}
		checks["storage"] = "ok"
	}
	for _, rc := range s.readinessChecks {
		if rc.Check == nil {
			continue
		}
		if err := rc.Check(checkCtx); err != nil {
			checks[rc.Name] = "error"
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"checks": checks,
			})
			return
		}
		checks[rc.Name] = "ok"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"active_connections": conns,
		"checks":             checks,
		"timestamp":          time.Now().UTC().Format(time.RFC3339),
	})
}

type taskView struct {
	TaskID          string             `json:"task_id"`
	AppID           string             `json:"app_id"`
	BizMsgID        string             `json:"biz_msg_id,omitempty"`
	TargetType      string             `json:"target_type"`
	TargetExpr      json.RawMessage    `json:"target_expr"`
	Source          storage.TaskSource `json:"source"`
	TemplateCode    string             `json:"template_code,omitempty"`
	Payload         json.RawMessage    `json:"payload"`
	QoS             int16              `json:"qos"`
	CollapseKey     string             `json:"collapse_key,omitempty"`
	TTLSec          int                `json:"ttl_sec"`
	ScheduleAt      *time.Time         `json:"schedule_at,omitempty"`
	RespectTimezone bool               `json:"respect_timezone"`
	RateLimitQPS    int                `json:"rate_limit_qps"`
	Status          storage.TaskStatus `json:"status"`
	CreatedAt       time.Time          `json:"created_at"`
	UpdatedAt       time.Time          `json:"updated_at"`
}

func toTaskView(t storage.PushTask) taskView {
	return taskView{
		TaskID:          strconv.FormatInt(t.TaskID, 10),
		AppID:           strconv.FormatInt(t.AppID, 10),
		BizMsgID:        t.BizMsgID,
		TargetType:      t.TargetType,
		TargetExpr:      t.TargetExpr,
		Source:          t.Source,
		TemplateCode:    t.TemplateCode,
		Payload:         t.Payload,
		QoS:             t.QoS,
		CollapseKey:     t.CollapseKey,
		TTLSec:          t.TTLSec,
		ScheduleAt:      t.ScheduleAt,
		RespectTimezone: t.RespectTimezone,
		RateLimitQPS:    t.RateLimitQPS,
		Status:          t.Status,
		CreatedAt:       t.CreatedAt,
		UpdatedAt:       t.UpdatedAt,
	}
}

type deviceView struct {
	AppID          string          `json:"app_id"`
	DeviceID       string          `json:"device_id"`
	UserID         string          `json:"user_id,omitempty"`
	Platform       string          `json:"platform"`
	Vendor         string          `json:"vendor"`
	PushToken      string          `json:"push_token,omitempty"`
	WebPushSub     json.RawMessage `json:"web_push_sub,omitempty"`
	Tags           []string        `json:"tags"`
	Locale         string          `json:"locale"`
	Timezone       string          `json:"timezone"`
	AppVersion     string          `json:"app_version,omitempty"`
	OSName         string          `json:"os_name,omitempty"`
	OSVersion      string          `json:"os_version,omitempty"`
	BrowserName    string          `json:"browser_name,omitempty"`
	BrowserVersion string          `json:"browser_version,omitempty"`
	DeviceModel    string          `json:"device_model,omitempty"`
	SDKVersion     string          `json:"sdk_version,omitempty"`
	UserAgent      string          `json:"user_agent,omitempty"`
	EnvMeta        json.RawMessage `json:"env_meta,omitempty"`
	DNDStartMin    *int16          `json:"dnd_start_min,omitempty"`
	DNDEndMin      *int16          `json:"dnd_end_min,omitempty"`
	Status         int16           `json:"status"`
	LastActiveAt   time.Time       `json:"last_active_at"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

func toDeviceView(d storage.Device) deviceView {
	return deviceView{
		AppID:          strconv.FormatInt(d.AppID, 10),
		DeviceID:       d.DeviceID,
		UserID:         d.UserID,
		Platform:       d.Platform,
		Vendor:         d.Vendor,
		PushToken:      d.PushToken,
		WebPushSub:     d.WebPushSub,
		Tags:           d.Tags,
		Locale:         d.Locale,
		Timezone:       d.Timezone,
		AppVersion:     d.AppVersion,
		OSName:         d.OSName,
		OSVersion:      d.OSVersion,
		BrowserName:    d.BrowserName,
		BrowserVersion: d.BrowserVersion,
		DeviceModel:    d.DeviceModel,
		SDKVersion:     d.SDKVersion,
		UserAgent:      d.UserAgent,
		EnvMeta:        d.EnvMeta,
		DNDStartMin:    d.DNDStartMin,
		DNDEndMin:      d.DNDEndMin,
		Status:         d.Status,
		LastActiveAt:   d.LastActiveAt,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
}

type deliveryLogView struct {
	ID        string    `json:"id"`
	AppID     string    `json:"app_id"`
	TaskID    string    `json:"task_id"`
	MsgID     string    `json:"msg_id"`
	UserID    string    `json:"user_id,omitempty"`
	DeviceID  string    `json:"device_id"`
	Channel   string    `json:"channel"`
	EventType string    `json:"event_type"`
	ErrorCode string    `json:"error_code,omitempty"`
	ErrorMsg  string    `json:"error_msg,omitempty"`
	LatencyMS int       `json:"latency_ms,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func toDeliveryLogView(l storage.DeliveryLog) deliveryLogView {
	return deliveryLogView{
		ID:        strconv.FormatInt(l.ID, 10),
		AppID:     strconv.FormatInt(l.AppID, 10),
		TaskID:    strconv.FormatInt(l.TaskID, 10),
		MsgID:     strconv.FormatInt(l.MsgID, 10),
		UserID:    l.UserID,
		DeviceID:  l.DeviceID,
		Channel:   l.Channel,
		EventType: l.EventType,
		ErrorCode: l.ErrorCode,
		ErrorMsg:  l.ErrorMsg,
		LatencyMS: l.LatencyMS,
		CreatedAt: l.CreatedAt,
	}
}

type templateView struct {
	AppID        string          `json:"app_id"`
	TemplateCode string          `json:"template_code"`
	Locale       string          `json:"locale"`
	TitleTpl     string          `json:"title_tpl"`
	BodyTpl      string          `json:"body_tpl"`
	ExtraTpl     json.RawMessage `json:"extra_tpl,omitempty"`
	Version      int             `json:"version"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

func toTemplateView(t storage.Template) templateView {
	return templateView{
		AppID:        strconv.FormatInt(t.AppID, 10),
		TemplateCode: t.TemplateCode,
		Locale:       t.Locale,
		TitleTpl:     t.TitleTpl,
		BodyTpl:      t.BodyTpl,
		ExtraTpl:     t.ExtraTpl,
		Version:      t.Version,
		CreatedAt:    t.CreatedAt,
		UpdatedAt:    t.UpdatedAt,
	}
}

func (s *Server) handleConsoleOverview(w http.ResponseWriter, r *http.Request) {
	cursor, limit, _, err := parsePagination(r, 50, 100)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListAppsPage(r.Context(), storage.AppListFilter{}, cursor, limit)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	var conns int64
	if s.gateway != nil {
		conns = s.gateway.Manager().Count()
	}
	appSummaries := make([]map[string]any, 0, len(page.Items))
	for _, a := range page.Items {
		tasksPage, _ := s.store.ListPushTasksPage(r.Context(), a.AppID, storage.TaskListFilter{}, "", 20)
		taskViews := make([]taskView, 0, len(tasksPage.Items))
		for _, t := range tasksPage.Items {
			taskViews = append(taskViews, toTaskView(t))
		}
		devCount, _ := s.store.CountActiveDevicesByApp(r.Context(), a.AppID)
		appSummaries = append(appSummaries, map[string]any{
			"app_id":       strconv.FormatInt(a.AppID, 10),
			"app_key":      a.AppKey,
			"name":         a.Name,
			"device_count": devCount,
			"recent_tasks": taskViews,
		})
	}
	metrics := map[string]int64{}
	if s.analytics != nil {
		m := s.analytics.Metrics()
		metrics = map[string]int64{
			"accepted":   m.EventsAccepted.Load(),
			"dispatched": m.EventsDispatched.Load(),
			"delivered":  m.EventsDelivered.Load(),
			"displayed":  m.EventsDisplayed.Load(),
			"clicked":    m.EventsClicked.Load(),
			"failed":     m.EventsFailed.Load(),
			"revoked":    m.EventsRevoked.Load(),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active_connections": conns,
		"apps":               appSummaries,
		"funnel_totals":      metrics,
		"next_cursor":        page.NextCursor,
		"has_more":           page.HasMore,
		"limit":              limit,
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devCount, err := s.store.CountActiveDevicesByApp(r.Context(), app.AppID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	taskCount, err := s.store.CountPushTasksByApp(r.Context(), app.AppID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	tasksPage, err := s.store.ListPushTasksPage(r.Context(), app.AppID, storage.TaskListFilter{}, "", 20)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	funnelTotals := map[string]int64{
		"accepted":   0,
		"dispatched": 0,
		"delivered":  0,
		"displayed":  0,
		"clicked":    0,
		"failed":     0,
		"revoked":    0,
	}
	taskIDs := make([]int64, 0, len(tasksPage.Items))
	recentTasks := make([]taskView, 0, len(tasksPage.Items))
	for _, t := range tasksPage.Items {
		taskIDs = append(taskIDs, t.TaskID)
		recentTasks = append(recentTasks, toTaskView(t))
	}
	if s.analytics != nil && len(taskIDs) > 0 {
		if agg, err := s.analytics.TasksFunnel(r.Context(), app.AppID, taskIDs); err == nil {
			for k := range funnelTotals {
				funnelTotals[k] = agg[k]
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_count":  devCount,
		"task_count":    taskCount,
		"funnel_totals": funnelTotals,
		"recent_tasks":  recentTasks,
	})
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tenantID int64
	if raw := r.URL.Query().Get("tenant_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
			return
		}
		tenantID = v
	}
	page, err := s.store.ListAppsPage(r.Context(), storage.AppListFilter{
		TenantID: tenantID,
		Search:   q,
	}, cursor, limit)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	type appView struct {
		AppID        string    `json:"app_id"`
		AppKey       string    `json:"app_key"`
		Name         string    `json:"name"`
		QPSLimit     int       `json:"qps_limit"`
		DailyUserCap int       `json:"daily_user_cap"`
		Status       int16     `json:"status"`
		CreatedAt    time.Time `json:"created_at"`
	}
	out := make([]appView, 0, len(page.Items))
	for _, a := range page.Items {
		out = append(out, appView{
			AppID: strconv.FormatInt(a.AppID, 10), AppKey: a.AppKey, Name: a.Name,
			QPSLimit: a.QPSLimit, DailyUserCap: a.DailyUserCap, Status: a.Status, CreatedAt: a.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps":        out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Server) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppKey        string          `json:"app_key"`
		AppSecret     string          `json:"app_secret"`
		Name          string          `json:"name"`
		VendorConfigs json.RawMessage `json:"vendor_configs,omitempty"`
		WebhookURL    string          `json:"webhook_url,omitempty"`
		WebhookSecret string          `json:"webhook_secret,omitempty"`
		QPSLimit      int             `json:"qps_limit,omitempty"`
		DailyUserCap  int             `json:"daily_user_cap,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.AppKey == "" || req.AppSecret == "" || req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "app_key, app_secret, and name are required")
		return
	}
	if !validAppKeyRe.MatchString(req.AppKey) {
		writeJSONError(w, http.StatusBadRequest, "invalid app_key format")
		return
	}
	if len(req.AppSecret) < 16 {
		writeJSONError(w, http.StatusBadRequest, "app_secret must be at least 16 characters")
		return
	}
	if req.WebhookURL != "" && !s.allowUnsafeWebhookURL {
		if _, err := netguard.ValidateHTTPSURL(req.WebhookURL); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid or disallowed webhook_url")
			return
		}
	}

	secEnc, err := s.keyring.Encrypt([]byte(req.AppSecret))
	if err != nil {
		s.writeDomainError(w, r, fmt.Errorf("encrypt app_secret: %w", err))
		return
	}
	var vendorEnc, whEnc []byte
	if len(req.VendorConfigs) > 0 {
		vendorEnc, err = s.keyring.Encrypt(req.VendorConfigs)
		if err != nil {
			s.writeDomainError(w, r, fmt.Errorf("encrypt vendor_configs: %w", err))
			return
		}
	}
	if req.WebhookSecret != "" {
		whEnc, err = s.keyring.Encrypt([]byte(req.WebhookSecret))
		if err != nil {
			s.writeDomainError(w, r, fmt.Errorf("encrypt webhook_secret: %w", err))
			return
		}
	}

	app, err := s.store.CreateApp(r.Context(), storage.App{
		AppID:            s.idGen.NextID(),
		AppKey:           req.AppKey,
		AppSecretEnc:     secEnc,
		Name:             req.Name,
		VendorConfigsEnc: vendorEnc,
		WebhookURL:       req.WebhookURL,
		WebhookSecretEnc: whEnc,
		QPSLimit:         req.QPSLimit,
		DailyUserCap:     req.DailyUserCap,
		Status:           1,
	})
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"app_id":  strconv.FormatInt(app.AppID, 10),
		"app_key": app.AppKey,
		"name":    app.Name,
	})
}

func (s *Server) handleMintClientToken(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		UserID   string `json:"user_id"`
		DeviceID string `json:"device_id"`
		TTLSec   int64  `json:"ttl_sec,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.DeviceID == "" {
		writeJSONError(w, http.StatusBadRequest, "device_id is required")
		return
	}
	ttl := req.TTLSec
	if ttl <= 0 || ttl > 86400 {
		ttl = 3600
	}
	secret, err := s.engine.GetAppSecret(r.Context(), app.AppID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	now := time.Now().Unix()
	tok, err := gateway.SignClientToken(gateway.ClientClaims{
		AppID:    app.AppID,
		UserID:   req.UserID,
		DeviceID: req.DeviceID,
		Iat:      now,
		Exp:      now + ttl,
		KeyID:    s.keyring.ActiveVersion(),
	}, secret)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id":     strconv.FormatInt(app.AppID, 10),
		"token":      tok,
		"expires_at": now + ttl,
	})
}

func (s *Server) handleSubmitPush(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req logic.PushRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	req.AppID = app.AppID
	req.Source = logic.SourceAPI
	res, err := s.engine.SubmitPush(r.Context(), req)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleRevokePush(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		MsgID  flexInt64 `json:"msg_id"`
		UserID string    `json:"user_id,omitempty"`
		Reason string    `json:"reason,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	msgID := int64(req.MsgID)
	if msgID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "msg_id is required")
		return
	}
	if err := s.engine.RevokeMessage(r.Context(), app.AppID, msgID, req.UserID, req.Reason); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "msg_id": strconv.FormatInt(msgID, 10)})
}

func (s *Server) handleRegisterDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		DeviceID       string            `json:"device_id"`
		UserID         string            `json:"user_id,omitempty"`
		Platform       string            `json:"platform"`
		Vendor         string            `json:"vendor,omitempty"`
		PushToken      string            `json:"push_token,omitempty"`
		WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
		Tags           []string          `json:"tags,omitempty"`
		Locale         string            `json:"locale,omitempty"`
		Timezone       string            `json:"timezone,omitempty"`
		AppVersion     string            `json:"app_version,omitempty"`
		OSName         string            `json:"os_name,omitempty"`
		OSVersion      string            `json:"os_version,omitempty"`
		BrowserName    string            `json:"browser_name,omitempty"`
		BrowserVersion string            `json:"browser_version,omitempty"`
		DeviceModel    string            `json:"device_model,omitempty"`
		SDKVersion     string            `json:"sdk_version,omitempty"`
		UserAgent      string            `json:"user_agent,omitempty"`
		EnvMeta        map[string]string `json:"env_meta,omitempty"`
		DNDStartMin    *int16            `json:"dnd_start_min,omitempty"`
		DNDEndMin      *int16            `json:"dnd_end_min,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.DeviceID == "" || req.Platform == "" {
		writeJSONError(w, http.StatusBadRequest, "device_id and platform are required")
		return
	}
	if req.Platform != "web" && req.Platform != "ios" && req.Platform != "android" {
		writeJSONError(w, http.StatusBadRequest, "platform must be web, ios, or android")
		return
	}
	if req.DNDStartMin != nil && (*req.DNDStartMin < 0 || *req.DNDStartMin > 1439) {
		writeJSONError(w, http.StatusBadRequest, "dnd_start_min must be in [0, 1439]")
		return
	}
	if req.DNDEndMin != nil && (*req.DNDEndMin < 0 || *req.DNDEndMin > 1439) {
		writeJSONError(w, http.StatusBadRequest, "dnd_end_min must be in [0, 1439]")
		return
	}
	env := deviceenv.EnrichAndSanitize(deviceenv.Info{
		OSName:         req.OSName,
		OSVersion:      req.OSVersion,
		BrowserName:    req.BrowserName,
		BrowserVersion: req.BrowserVersion,
		DeviceModel:    req.DeviceModel,
		SDKVersion:     req.SDKVersion,
		UserAgent:      req.UserAgent,
		EnvMeta:        req.EnvMeta,
	})
	dev, err := s.store.RegisterDevice(r.Context(), storage.Device{
		AppID:          app.AppID,
		DeviceID:       req.DeviceID,
		UserID:         req.UserID,
		Platform:       req.Platform,
		Vendor:         req.Vendor,
		PushToken:      req.PushToken,
		WebPushSub:     req.WebPushSub,
		Tags:           req.Tags,
		Locale:         req.Locale,
		Timezone:       req.Timezone,
		AppVersion:     req.AppVersion,
		OSName:         env.OSName,
		OSVersion:      env.OSVersion,
		BrowserName:    env.BrowserName,
		BrowserVersion: env.BrowserVersion,
		DeviceModel:    env.DeviceModel,
		SDKVersion:     env.SDKVersion,
		UserAgent:      env.UserAgent,
		EnvMeta:        deviceenv.MarshalEnvMeta(env.EnvMeta),
		DNDStartMin:    req.DNDStartMin,
		DNDEndMin:      req.DNDEndMin,
	})
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDeviceView(dev))
}

func (s *Server) handleDeviceAnalytics(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	stats, err := s.store.GetDeviceAnalytics(r.Context(), app.AppID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	page, err := s.store.ListDevicesPage(r.Context(), app.AppID, storage.DeviceListFilter{
		UserID:   r.URL.Query().Get("user_id"),
		Platform: r.URL.Query().Get("platform"),
		Vendor:   r.URL.Query().Get("vendor"),
		Search:   q,
	}, cursor, limit)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	views := make([]deviceView, 0, len(page.Items))
	for _, d := range page.Items {
		views = append(views, toDeviceView(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices":     views,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Server) handleBindDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.UserID == "" {
		writeJSONError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	if err := s.store.BindDeviceUser(r.Context(), app.AppID, devID, req.UserID); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUnbindDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	if err := s.store.UnbindDeviceUser(r.Context(), app.AppID, devID); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUpdateTags(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	var req struct {
		Tags []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if err := s.store.UpdateDeviceTags(r.Context(), app.AppID, devID, req.Tags); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	if err := s.store.DeleteDevice(r.Context(), app.AppID, devID); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	userID := r.PathValue("user_id")
	days := max(90, s.retentionDays)
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	if err := s.store.DeleteUserData(r.Context(), app.AppID, userID, since); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleSubscribeTopics(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		UserID string   `json:"user_id"`
		Topics []string `json:"topics"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.SubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUnsubscribeTopics(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		UserID string   `json:"user_id"`
		Topics []string `json:"topics"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.UnsubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUpsertTemplate(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		TemplateCode string          `json:"template_code"`
		Locale       string          `json:"locale"`
		TitleTpl     string          `json:"title_tpl"`
		BodyTpl      string          `json:"body_tpl"`
		ExtraTpl     json.RawMessage `json:"extra_tpl,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if req.TemplateCode == "" {
		writeJSONError(w, http.StatusBadRequest, "template_code is required")
		return
	}
	tpl, err := s.store.UpsertTemplate(r.Context(), storage.Template{
		AppID:        app.AppID,
		TemplateCode: req.TemplateCode,
		Locale:       req.Locale,
		TitleTpl:     req.TitleTpl,
		BodyTpl:      req.BodyTpl,
		ExtraTpl:     req.ExtraTpl,
	})
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toTemplateView(tpl))
}

func (s *Server) handleReportReceipt(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		MsgID     flexInt64 `json:"msg_id"`
		TaskID    flexInt64 `json:"task_id"`
		UserID    string    `json:"user_id,omitempty"`
		DeviceID  string    `json:"device_id"`
		EventType string    `json:"event_type"` // displayed | clicked
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeDecodeError(w, err)
		return
	}
	if int64(req.MsgID) <= 0 || req.DeviceID == "" {
		writeJSONError(w, http.StatusBadRequest, "msg_id and device_id are required")
		return
	}
	if req.EventType != analytics.EventDisplayed && req.EventType != analytics.EventClicked {
		writeJSONError(w, http.StatusBadRequest, "event_type must be displayed or clicked")
		return
	}
	s.engine.RecordReceipt(r.Context(), app.AppID, req.UserID, req.DeviceID, protocol.ReceiptReport{
		MsgID:       int64(req.MsgID),
		TaskID:      int64(req.TaskID),
		EventType:   req.EventType,
		TimestampMS: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	statusPtr, err := parseTaskStatusParam(r.URL.Query().Get("status"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sourcePtr, err := storage.ParseTaskSource(r.URL.Query().Get("source"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListPushTasksPage(r.Context(), app.AppID, storage.TaskListFilter{
		Status: statusPtr,
		Source: sourcePtr,
		Search: q,
	}, cursor, limit)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	views := make([]taskView, 0, len(page.Items))
	for _, t := range page.Items {
		views = append(views, toTaskView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks":       views,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	taskID, err := strconv.ParseInt(r.PathValue("task_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	cancelled, err := s.engine.CancelTask(r.Context(), app.AppID, taskID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": strconv.FormatInt(taskID, 10), "cancelled": cancelled})
}

func (s *Server) handleTaskStats(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	taskID, err := strconv.ParseInt(r.PathValue("task_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	stats, err := s.analytics.TaskFunnel(r.Context(), app.AppID, taskID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": strconv.FormatInt(taskID, 10), "funnel": stats})
}

func (s *Server) handleMessageTrace(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	msgID, err := strconv.ParseInt(r.PathValue("msg_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid msg_id")
		return
	}
	cursor, limit, _, err := parsePagination(r, 100, 500)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	since := time.Now().UTC().Add(-30 * 24 * time.Hour)
	page, err := s.store.ListMessageTracePage(r.Context(), app.AppID, msgID, since, cursor, limit)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	views := make([]deliveryLogView, 0, len(page.Items))
	for _, l := range page.Items {
		views = append(views, toDeliveryLogView(l))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"msg_id":      strconv.FormatInt(msgID, 10),
		"events":      views,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func parsePagination(r *http.Request, defaultLimit, maxLimit int) (cursor string, limit int, q string, err error) {
	cursor = r.URL.Query().Get("cursor")
	q = strings.TrimSpace(r.URL.Query().Get("q"))
	limit = defaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, pErr := strconv.Atoi(raw)
		if pErr != nil || v <= 0 {
			return "", 0, "", errors.New("invalid limit parameter")
		}
		limit = v
	}
	limit = storage.ClampPageLimit(limit, defaultLimit, maxLimit)
	return cursor, limit, q, nil
}

func parseTaskStatusParam(raw string) (*storage.TaskStatus, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "all" {
		return nil, nil
	}
	var st storage.TaskStatus
	switch s {
	case "0", "pending":
		st = storage.TaskPending
	case "1", "running":
		st = storage.TaskRunning
	case "2", "completed":
		st = storage.TaskCompleted
	case "3", "cancelled", "canceled":
		st = storage.TaskCancelled
	case "4", "failed":
		st = storage.TaskFailed
	default:
		return nil, errors.New("invalid status filter")
	}
	return &st, nil
}

func (s *Server) writeDecodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBodyTooLarge) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body exceeds 1 MiB limit")
		return
	}
	writeJSONError(w, http.StatusBadRequest, "invalid json request body")
}

func (s *Server) writeDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, logic.ErrValidation), errors.Is(err, storage.ErrInvalidCursor):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, logic.ErrAppDisabled):
		writeJSONError(w, http.StatusForbidden, "application is disabled")
	case errors.Is(err, storage.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, storage.ErrConflict):
		writeJSONError(w, http.StatusConflict, "resource already exists")
	default:
		slog.ErrorContext(r.Context(), "http request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return err
		}
		*f = flexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*f = flexInt64(v)
	return nil
}

func decodeJSON(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxRequestBodyBytes {
		return errBodyTooLarge
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
