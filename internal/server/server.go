package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

// Server wires NeoPush's /v1 REST API, WebSocket gateway, metrics, and optional Web Console UI.
type Server struct {
	store     storage.Store
	engine    *logic.Engine
	gateway   *gateway.Gateway
	analytics *analytics.Service
	keyring   *config.KeyRing
	idGen     *snowflake.Generator
	nonces    *NonceCache
	uiHandler http.Handler
	mux       *http.ServeMux
}

// New creates a configured Server with all /v1 routes mounted.
func New(
	store storage.Store,
	engine *logic.Engine,
	gw *gateway.Gateway,
	sink *analytics.Service,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	uiHandler http.Handler,
) *Server {
	s := &Server{
		store:     store,
		engine:    engine,
		gateway:   gw,
		analytics: sink,
		keyring:   keyring,
		idGen:     idGen,
		nonces:    NewNonceCache(5 * time.Minute),
		uiHandler: uiHandler,
		mux:       http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	// Health, metrics & WebSocket long-connection endpoint.
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	if s.analytics != nil {
		s.mux.Handle("GET /metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.gateway != nil {
				s.analytics.Metrics().ActiveConnections.Store(s.gateway.Manager().Count())
			}
			s.analytics.Metrics().ServeHTTP(w, r)
		}))
	}
	if s.gateway != nil {
		s.mux.Handle("GET /ws", s.gateway)
	}

	// Admin/console endpoints (v1 minimal console bootstrap & inspection).
	s.mux.HandleFunc("GET /v1/apps", s.handleListApps)
	s.mux.HandleFunc("POST /v1/apps", s.handleCreateApp)
	s.mux.HandleFunc("GET /v1/console/overview", s.handleConsoleOverview)

	// S2S HMAC-authenticated /v1 API endpoints.
	s.mux.HandleFunc("POST /v1/auth/token", s.requireHMACAuth(s.handleMintClientToken))
	s.mux.HandleFunc("POST /v1/push", s.requireHMACAuth(s.handleSubmitPush))
	s.mux.HandleFunc("POST /v1/push/revoke", s.requireHMACAuth(s.handleRevokePush))

	s.mux.HandleFunc("POST /v1/devices", s.requireHMACAuth(s.handleRegisterDevice))
	s.mux.HandleFunc("GET /v1/devices", s.requireHMACAuth(s.handleListDevices))
	s.mux.HandleFunc("POST /v1/devices/{device_id}/bind", s.requireHMACAuth(s.handleBindDevice))
	s.mux.HandleFunc("POST /v1/devices/{device_id}/unbind", s.requireHMACAuth(s.handleUnbindDevice))
	s.mux.HandleFunc("PUT /v1/devices/{device_id}/tags", s.requireHMACAuth(s.handleUpdateTags))
	s.mux.HandleFunc("DELETE /v1/devices/{device_id}", s.requireHMACAuth(s.handleDeleteDevice))
	s.mux.HandleFunc("DELETE /v1/users/{user_id}", s.requireHMACAuth(s.handleDeleteUser))

	s.mux.HandleFunc("POST /v1/topics/subscribe", s.requireHMACAuth(s.handleSubscribeTopics))
	s.mux.HandleFunc("POST /v1/topics/unsubscribe", s.requireHMACAuth(s.handleUnsubscribeTopics))
	s.mux.HandleFunc("POST /v1/templates", s.requireHMACAuth(s.handleUpsertTemplate))
	s.mux.HandleFunc("POST /v1/receipts", s.requireHMACAuth(s.handleReportReceipt))

	s.mux.HandleFunc("GET /v1/tasks", s.requireHMACAuth(s.handleListTasks))
	s.mux.HandleFunc("GET /v1/tasks/{task_id}/stats", s.requireHMACAuth(s.handleTaskStats))
	s.mux.HandleFunc("GET /v1/messages/{msg_id}/trace", s.requireHMACAuth(s.handleMessageTrace))

	if s.uiHandler != nil {
		s.mux.Handle("GET /", s.uiHandler)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	var conns int64
	if s.gateway != nil {
		conns = s.gateway.Manager().Count()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"active_connections": conns,
		"timestamp":          time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleConsoleOverview(w http.ResponseWriter, r *http.Request) {
	apps, _ := s.store.ListApps(r.Context())
	var conns int64
	if s.gateway != nil {
		conns = s.gateway.Manager().Count()
	}
	appSummaries := make([]map[string]any, 0, len(apps))
	for _, a := range apps {
		tasks, _ := s.store.ListPushTasks(r.Context(), a.AppID, 20)
		devs, _ := s.store.ListActiveDevicesByApp(r.Context(), a.AppID, "", 50)
		appSummaries = append(appSummaries, map[string]any{
			"app_id":       a.AppID,
			"app_key":      a.AppKey,
			"name":         a.Name,
			"device_count": len(devs),
			"recent_tasks": tasks,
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
	})
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	apps, err := s.store.ListApps(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type appView struct {
		AppID        int64     `json:"app_id"`
		AppKey       string    `json:"app_key"`
		Name         string    `json:"name"`
		QPSLimit     int       `json:"qps_limit"`
		DailyUserCap int       `json:"daily_user_cap"`
		Status       int16     `json:"status"`
		CreatedAt    time.Time `json:"created_at"`
	}
	out := make([]appView, 0, len(apps))
	for _, a := range apps {
		out = append(out, appView{
			AppID: a.AppID, AppKey: a.AppKey, Name: a.Name,
			QPSLimit: a.QPSLimit, DailyUserCap: a.DailyUserCap, Status: a.Status, CreatedAt: a.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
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
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.AppKey == "" || req.AppSecret == "" || req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "app_key, app_secret, and name are required")
		return
	}

	secEnc, err := s.keyring.Encrypt([]byte(req.AppSecret))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "encrypt app_secret failed")
		return
	}
	var vendorEnc, whEnc []byte
	if len(req.VendorConfigs) > 0 {
		vendorEnc, err = s.keyring.Encrypt(req.VendorConfigs)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "encrypt vendor_configs failed")
			return
		}
	}
	if req.WebhookSecret != "" {
		whEnc, err = s.keyring.Encrypt([]byte(req.WebhookSecret))
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "encrypt webhook_secret failed")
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
		status := http.StatusInternalServerError
		if errors.Is(err, storage.ErrConflict) {
			status = http.StatusConflict
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"app_id":  app.AppID,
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
		writeJSONError(w, http.StatusBadRequest, err.Error())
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
		writeJSONError(w, http.StatusInternalServerError, "resolve app secret failed")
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
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "expires_at": now + ttl})
}

func (s *Server) handleSubmitPush(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req logic.PushRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.AppID = app.AppID
	res, err := s.engine.SubmitPush(r.Context(), req)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleRevokePush(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		MsgID  int64  `json:"msg_id"`
		UserID string `json:"user_id,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.MsgID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "msg_id is required")
		return
	}
	if err := s.engine.RevokeMessage(r.Context(), app.AppID, req.MsgID, req.UserID, req.Reason); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "msg_id": req.MsgID})
}

func (s *Server) handleRegisterDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		DeviceID    string          `json:"device_id"`
		UserID      string          `json:"user_id,omitempty"`
		Platform    string          `json:"platform"`
		Vendor      string          `json:"vendor,omitempty"`
		PushToken   string          `json:"push_token,omitempty"`
		WebPushSub  json.RawMessage `json:"web_push_sub,omitempty"`
		Tags        []string        `json:"tags,omitempty"`
		Locale      string          `json:"locale,omitempty"`
		Timezone    string          `json:"timezone,omitempty"`
		AppVersion  string          `json:"app_version,omitempty"`
		DNDStartMin *int16          `json:"dnd_start_min,omitempty"`
		DNDEndMin   *int16          `json:"dnd_end_min,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DeviceID == "" || req.Platform == "" {
		writeJSONError(w, http.StatusBadRequest, "device_id and platform are required")
		return
	}
	dev, err := s.store.RegisterDevice(r.Context(), storage.Device{
		AppID:       app.AppID,
		DeviceID:    req.DeviceID,
		UserID:      req.UserID,
		Platform:    req.Platform,
		Vendor:      req.Vendor,
		PushToken:   req.PushToken,
		WebPushSub:  req.WebPushSub,
		Tags:        req.Tags,
		Locale:      req.Locale,
		Timezone:    req.Timezone,
		AppVersion:  req.AppVersion,
		DNDStartMin: req.DNDStartMin,
		DNDEndMin:   req.DNDEndMin,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dev)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	userID := r.URL.Query().Get("user_id")
	if userID != "" {
		devs, err := s.store.ListActiveDevicesByUser(r.Context(), app.AppID, userID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"devices": devs})
		return
	}
	lastID := r.URL.Query().Get("after")
	devs, err := s.store.ListActiveDevicesByApp(r.Context(), app.AppID, lastID, 100)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devs})
}

func (s *Server) handleBindDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.UserID == "" {
		writeJSONError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	if err := s.store.BindDeviceUser(r.Context(), app.AppID, devID, req.UserID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUnbindDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	if err := s.store.UnbindDeviceUser(r.Context(), app.AppID, devID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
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
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateDeviceTags(r.Context(), app.AppID, devID, req.Tags); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	devID := r.PathValue("device_id")
	if err := s.store.DeleteDevice(r.Context(), app.AppID, devID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	userID := r.PathValue("user_id")
	since := time.Now().UTC().Add(-90 * 24 * time.Hour)
	if err := s.store.DeleteUserData(r.Context(), app.AppID, userID, since); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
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
	if err := decodeJSON(r, &req); err != nil || req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.SubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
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
	if err := decodeJSON(r, &req); err != nil || req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.UnsubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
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
	if err := decodeJSON(r, &req); err != nil || req.TemplateCode == "" {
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
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tpl)
}

func (s *Server) handleReportReceipt(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	var req struct {
		MsgID     int64  `json:"msg_id"`
		TaskID    int64  `json:"task_id"`
		UserID    string `json:"user_id,omitempty"`
		DeviceID  string `json:"device_id"`
		EventType string `json:"event_type"` // displayed | clicked
	}
	if err := decodeJSON(r, &req); err != nil || req.MsgID <= 0 || req.DeviceID == "" {
		writeJSONError(w, http.StatusBadRequest, "msg_id and device_id are required")
		return
	}
	s.engine.RecordReceipt(r.Context(), app.AppID, req.UserID, req.DeviceID, protocol.ReceiptReport{
		MsgID:       req.MsgID,
		TaskID:      req.TaskID,
		EventType:   req.EventType,
		TimestampMS: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	tasks, err := s.store.ListPushTasks(r.Context(), app.AppID, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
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
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": taskID, "funnel": stats})
}

func (s *Server) handleMessageTrace(w http.ResponseWriter, r *http.Request) {
	app, _ := AppFromContext(r.Context())
	msgID, err := strconv.ParseInt(r.PathValue("msg_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid msg_id")
		return
	}
	since := time.Now().UTC().Add(-30 * 24 * time.Hour)
	logs, err := s.analytics.MessageTrace(r.Context(), app.AppID, msgID, since)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"msg_id": msgID, "events": logs})
}

func decodeJSON(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
