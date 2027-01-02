package logic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/deviceenv"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
)

const (
	// SourceAPI identifies pushes submitted via the S2S REST API.
	SourceAPI = storage.TaskSourceAPI
	// SourceWeb identifies pushes submitted from the web management backend.
	SourceWeb = storage.TaskSourceWeb
	// SourceSystem identifies pushes generated internally by the system.
	SourceSystem = storage.TaskSourceSystem

	maxPayloadTitleLen = 256
	maxPayloadBodyLen  = 4096
	maxCollapseKeyLen  = 64
	maxBizMsgIDLen     = 128
	maxExtraEntries    = 32
	maxExtraBytes      = 8192
)

// NormalizeSource validates an internal push task source, defaulting 0 to SourceAPI.
func NormalizeSource(src storage.TaskSource) (storage.TaskSource, error) {
	if src == 0 {
		return SourceAPI, nil
	}
	if !src.Valid() {
		return 0, fmt.Errorf("%w: invalid source %d (expected 1=api, 2=web, 3=system)", ErrValidation, src)
	}
	return src, nil
}

var (
	// ErrValidation indicates an invalid client push request or parameter.
	ErrValidation = errors.New("logic: invalid request")
	// ErrAppDisabled indicates the referenced application is disabled (status != 1).
	ErrAppDisabled = errors.New("logic: app is disabled")
)

// OnlinePusher decouples logic from gateway so gateway can run in-process (mode=all) or remotely via bus.
type OnlinePusher interface {
	PushToUser(appID int64, userID, targetDeviceID string, qos protocol.QoS, msg protocol.PushMessage) []string
	PushToTopic(appID int64, topic string, msg protocol.PushMessage) int
	PushToApp(appID int64, msg protocol.PushMessage) int
	PushRevoke(appID int64, userID string, notice protocol.RevokeNotice) int
}

// PushPayload represents the structured notification body submitted to SubmitPush.
type PushPayload struct {
	Title    string            `json:"title"`
	Body     string            `json:"body"`
	DeepLink string            `json:"deep_link,omitempty"`
	ImageURL string            `json:"image_url,omitempty"`
	Extra    map[string]string `json:"extra,omitempty"`
	Vars     map[string]string `json:"vars,omitempty"`
}

// PushRequest is the domain input for creating and dispatching a push task.
type PushRequest struct {
	AppID           int64              `json:"app_id"`
	BizMsgID        string             `json:"biz_msg_id,omitempty"`
	Source          storage.TaskSource `json:"-"`
	TargetType      string             `json:"target_type"` // user | device | topic | tag | broadcast
	UserIDs         []string           `json:"user_ids,omitempty"`
	DeviceIDs       []string           `json:"device_ids,omitempty"`
	Topic           string             `json:"topic,omitempty"`
	TagFilter       storage.TagFilter  `json:"tag_filter,omitempty"`
	TemplateCode    string             `json:"template_code,omitempty"`
	Payload         PushPayload        `json:"payload"`
	QoS             *int16             `json:"qos,omitempty"`
	CollapseKey     string             `json:"collapse_key,omitempty"`
	TTLSec          int                `json:"ttl_sec,omitempty"`
	ScheduleAt      *time.Time         `json:"schedule_at,omitempty"`
	RespectTimezone bool               `json:"respect_timezone,omitempty"`
	RateLimitQPS    int                `json:"rate_limit_qps,omitempty"`
}

// PushResult summarizes the accepted task and immediate delivery counts.
type PushResult struct {
	TaskID       int64  `json:"task_id"`
	Scheduled    bool   `json:"scheduled"`
	OnlineSent   int    `json:"online_sent"`
	OfflineSent  int    `json:"offline_sent"`
	Suppressed   int    `json:"suppressed"`
	EffectiveQoS int16  `json:"effective_qos"`
	Status       string `json:"status"`
}

// MarshalJSON encodes TaskID as a JSON string to preserve 64-bit precision in JS clients.
func (r PushResult) MarshalJSON() ([]byte, error) {
	type wire struct {
		TaskID       string `json:"task_id"`
		Scheduled    bool   `json:"scheduled"`
		OnlineSent   int    `json:"online_sent"`
		OfflineSent  int    `json:"offline_sent"`
		Suppressed   int    `json:"suppressed"`
		EffectiveQoS int16  `json:"effective_qos"`
		Status       string `json:"status"`
	}
	return json.Marshal(wire{
		TaskID:       strconv.FormatInt(r.TaskID, 10),
		Scheduled:    r.Scheduled,
		OnlineSent:   r.OnlineSent,
		OfflineSent:  r.OfflineSent,
		Suppressed:   r.Suppressed,
		EffectiveQoS: r.EffectiveQoS,
		Status:       r.Status,
	})
}

// UnmarshalJSON decodes TaskID from either a JSON string or integer.
func (r *PushResult) UnmarshalJSON(data []byte) error {
	type wire struct {
		TaskID       json.RawMessage `json:"task_id"`
		Scheduled    bool            `json:"scheduled"`
		OnlineSent   int             `json:"online_sent"`
		OfflineSent  int             `json:"offline_sent"`
		Suppressed   int             `json:"suppressed"`
		EffectiveQoS int16           `json:"effective_qos"`
		Status       string          `json:"status"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	id, err := parseFlexInt64(w.TaskID)
	if err != nil {
		return fmt.Errorf("logic: parse task_id: %w", err)
	}
	r.TaskID = id
	r.Scheduled = w.Scheduled
	r.OnlineSent = w.OnlineSent
	r.OfflineSent = w.OfflineSent
	r.Suppressed = w.Suppressed
	r.EffectiveQoS = w.EffectiveQoS
	r.Status = w.Status
	return nil
}

func parseFlexInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return 0, err
		}
		if s == "" {
			return 0, nil
		}
		return strconv.ParseInt(s, 10, 64)
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return 0, err
	}
	return v, nil
}

// Engine orchestrates push routing, QoS 1 inbox persistence, offline vendor fallback, and governance rules.
type Engine struct {
	store               storage.Store
	router              router.Router
	bus                 bus.Queue
	dispatcher          *dispatcher.Dispatcher
	analytics           analytics.Sink
	keyring             *config.KeyRing
	idGen               *snowflake.Generator
	freq                FrequencyLimiter
	pusher              OnlinePusher
	localGatewayID      string
	asyncBulk           bool
	asyncVendorDispatch bool
	maxTTL              time.Duration
	nowFunc             func() time.Time

	appCacheTTL time.Duration
	appCacheMu  sync.RWMutex
	appByID     map[int64]cachedAppEntry
	appIDByKey  map[string]cachedAppKeyEntry
}

type cachedAppEntry struct {
	app          storage.App
	secrets      [][]byte
	creds        dispatcher.VendorCredentials
	credsReady   bool
	webhook      analytics.WebhookTarget
	webhookOK    bool
	webhookReady bool
	notFound     bool
	exp          time.Time
}

type cachedAppKeyEntry struct {
	appID    int64
	notFound bool
	exp      time.Time
}

type taskTemplateCache struct {
	entries map[string]*storage.Template
}

// NewEngine constructs a push Engine with its dependencies.
func NewEngine(
	store storage.Store,
	rt router.Router,
	q bus.Queue,
	disp *dispatcher.Dispatcher,
	sink analytics.Sink,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	freq FrequencyLimiter,
) *Engine {
	if freq == nil {
		freq = NewMemoryFrequencyLimiter()
	}
	return &Engine{
		store:      store,
		router:     rt,
		bus:        q,
		dispatcher: disp,
		analytics:  sink,
		keyring:    keyring,
		idGen:      idGen,
		freq:       freq,
		maxTTL:     30 * 24 * time.Hour,
		nowFunc:    time.Now,
	}
}

// SetOnlinePusher attaches the local Gateway (or remote gateway adapter) for live delivery.
func (e *Engine) SetOnlinePusher(p OnlinePusher) {
	e.pusher = p
}

// GetAppSecret decrypts and returns the plaintext AppSecret for an enabled appID.
func (e *Engine) GetAppSecret(ctx context.Context, appID int64) ([]byte, error) {
	secrets, err := e.GetAppSecrets(ctx, appID)
	if err != nil {
		return nil, err
	}
	return secrets[0], nil
}

// GetAppByKeyWithSecret resolves an enabled app by appKey and decrypts its AppSecret.
func (e *Engine) GetAppByKeyWithSecret(ctx context.Context, appKey string) (storage.App, []byte, error) {
	app, secrets, err := e.GetAppByKeyWithSecrets(ctx, appKey)
	if err != nil {
		return storage.App{}, nil, err
	}
	return app, secrets[0], nil
}

// ResolveWebhookTarget decrypts an app's webhook configuration for analytics callbacks.
func (e *Engine) ResolveWebhookTarget(ctx context.Context, appID int64) (analytics.WebhookTarget, bool) {
	if e.appCacheTTL > 0 {
		now := e.nowFunc()
		e.appCacheMu.RLock()
		entry, ok := e.appByID[appID]
		e.appCacheMu.RUnlock()
		if ok && entry.exp.After(now) {
			if entry.notFound {
				return analytics.WebhookTarget{}, false
			}
			if entry.webhookReady {
				return entry.webhook, entry.webhookOK
			}
		}
	}
	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil || app.WebhookURL == "" {
		if e.appCacheTTL > 0 && err == nil {
			e.appCacheMu.Lock()
			if entry, ok := e.appByID[appID]; ok {
				entry.webhook = analytics.WebhookTarget{}
				entry.webhookOK = false
				entry.webhookReady = true
				e.appByID[appID] = entry
			}
			e.appCacheMu.Unlock()
		}
		return analytics.WebhookTarget{}, false
	}
	var secret []byte
	if len(app.WebhookSecretEnc) > 0 {
		dec, err := e.keyring.Decrypt(app.WebhookSecretEnc)
		if err == nil {
			secret = dec
		}
	}
	target := analytics.WebhookTarget{URL: app.WebhookURL, Secret: secret}
	if e.appCacheTTL > 0 {
		e.appCacheMu.Lock()
		if entry, ok := e.appByID[appID]; ok {
			entry.webhook = target
			entry.webhookOK = true
			entry.webhookReady = true
			e.appByID[appID] = entry
		}
		e.appCacheMu.Unlock()
	}
	return target, true
}

// RegisterConnectedDevice auto-registers or updates a device discovered via an authenticated
// WebSocket session, enriching and sanitizing environment metadata from User-Agent when needed.
func (e *Engine) RegisterConnectedDevice(ctx context.Context, info gateway.ConnectedDeviceInfo) error {
	if info.DeviceID == "" {
		return nil
	}
	env := deviceenv.EnrichAndSanitize(deviceenv.Info{
		OSName:         info.OSName,
		OSVersion:      info.OSVersion,
		BrowserName:    info.BrowserName,
		BrowserVersion: info.BrowserVersion,
		DeviceModel:    info.DeviceModel,
		SDKVersion:     info.SDKVersion,
		UserAgent:      info.UserAgent,
		EnvMeta:        info.EnvMeta,
	})
	_, err := e.store.UpdateConnectedDevice(ctx, storage.ConnectedDeviceUpdate{
		Device: storage.Device{
			AppID:          info.AppID,
			DeviceID:       info.DeviceID,
			UserID:         info.UserID,
			Platform:       info.Platform,
			Vendor:         info.Vendor,
			PushToken:      info.PushToken,
			WebPushSub:     info.WebPushSub,
			Locale:         info.Locale,
			Timezone:       info.Timezone,
			AppVersion:     info.AppVersion,
			OSName:         env.OSName,
			OSVersion:      env.OSVersion,
			BrowserName:    env.BrowserName,
			BrowserVersion: env.BrowserVersion,
			DeviceModel:    env.DeviceModel,
			SDKVersion:     env.SDKVersion,
			UserAgent:      env.UserAgent,
			EnvMeta:        deviceenv.MarshalEnvMeta(env.EnvMeta),
			DNDStartMin:    info.DNDStartMin,
			DNDEndMin:      info.DNDEndMin,
		},
		ClearPushToken: info.ClearPushToken,
		HasDND:         info.HasDND,
	})
	return err
}

// GetAppVAPIDPublicKey returns the app's configured Web Push VAPID public key (if any).
// Private keys are never returned.
func (e *Engine) GetAppVAPIDPublicKey(ctx context.Context, appID int64) (string, error) {
	app, _, creds, err := e.getEnabledAppCached(ctx, appID)
	if err != nil || app.Status != 1 {
		return "", nil
	}
	if creds.WebPush == nil {
		return "", nil
	}
	return creds.WebPush.VAPIDPublicKey, nil
}

// GetUserLatestInboxSeq returns the authoritative user inbox sequence cursor from user_seq.
func (e *Engine) GetUserLatestInboxSeq(ctx context.Context, appID int64, userID string) (int64, error) {
	return e.store.GetUserLatestInboxSeq(ctx, appID, userID)
}

// SyncUserInbox returns partition-pruned, device-filtered missed QoS 1 messages for a reconnecting client.
func (e *Engine) SyncUserInbox(ctx context.Context, appID int64, userID, deviceID string, afterSeq int64, limit int) ([]protocol.PushMessage, bool, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	since := e.nowFunc().UTC().Add(-e.maxTTL)
	rows, err := e.store.SyncUserInbox(ctx, appID, userID, afterSeq, since, deviceID, limit+1)
	if err != nil {
		return nil, false, 0, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	out := make([]protocol.PushMessage, 0, len(rows))
	for _, r := range rows {
		var pm protocol.PushMessage
		if err := protocol.UnmarshalPayload(protocol.CodecProto, r.Payload, &pm); err != nil {
			if jErr := json.Unmarshal(r.Payload, &pm); jErr != nil {
				continue
			}
		}
		pm.InboxSeq = r.InboxSeq
		pm.MsgID = r.MsgID
		pm.TaskID = r.TaskID
		out = append(out, pm)
	}
	latest, err := e.store.GetUserLatestInboxSeq(ctx, appID, userID)
	if err != nil {
		return nil, false, 0, err
	}
	return out, hasMore, latest, nil
}

// SubscribeTopics persists topic subscriptions for (appID, userID).
func (e *Engine) SubscribeTopics(ctx context.Context, appID int64, userID string, topics []string) error {
	for _, t := range topics {
		if t == "" {
			continue
		}
		if err := e.store.SubscribeTopic(ctx, appID, t, userID); err != nil {
			return err
		}
	}
	return nil
}

// UnsubscribeTopics removes topic subscriptions for (appID, userID).
func (e *Engine) UnsubscribeTopics(ctx context.Context, appID int64, userID string, topics []string) error {
	for _, t := range topics {
		if t == "" {
			continue
		}
		if err := e.store.UnsubscribeTopic(ctx, appID, t, userID); err != nil {
			return err
		}
	}
	return nil
}

// ListUserTopics returns all topics subscribed by (appID, userID).
func (e *Engine) ListUserTopics(ctx context.Context, appID int64, userID string) ([]string, error) {
	return e.store.ListUserTopics(ctx, appID, userID)
}

// RecordDelivered records a client PUSH_ACK delivery event in analytics.
func (e *Engine) RecordDelivered(ctx context.Context, appID, taskID, msgID int64, userID, deviceID string) {
	if e.analytics == nil {
		return
	}
	_ = e.analytics.Record(ctx, analytics.Event{
		AppID:     appID,
		TaskID:    taskID,
		MsgID:     msgID,
		UserID:    userID,
		DeviceID:  deviceID,
		Channel:   "ws",
		EventType: analytics.EventDelivered,
	})
}

// RecordReceipt records client-reported displayed or clicked funnel events.
func (e *Engine) RecordReceipt(ctx context.Context, appID int64, userID, deviceID string, report protocol.ReceiptReport) {
	if e.analytics == nil {
		return
	}
	if report.EventType != analytics.EventDisplayed && report.EventType != analytics.EventClicked {
		return
	}
	_ = e.analytics.Record(ctx, analytics.Event{
		AppID:     appID,
		TaskID:    report.TaskID,
		MsgID:     report.MsgID,
		UserID:    userID,
		DeviceID:  deviceID,
		Channel:   "ws",
		EventType: report.EventType,
	})
}

// OnOfflineFallback is called by gateway when a QoS 1 message times out after retry or on graceful drain.
// It dispatches the message through the device's offline vendor channel (or bus queue) and marks fallback_devices.
func (e *Engine) OnOfflineFallback(ctx context.Context, appID int64, userID, deviceID string, msg protocol.PushMessage) {
	dev, err := e.store.GetDevice(ctx, appID, deviceID)
	if err != nil || dev.Status != 1 || dev.Vendor == "" || dev.Vendor == "none" {
		return
	}
	ttlSec := int(time.Until(time.UnixMilli(msg.ExpireAtMS)).Seconds())
	if ttlSec <= 0 {
		ttlSec = 3600
	}
	if e.asyncVendorDispatch && e.bus != nil {
		e.enqueueVendorJob(ctx, bus.LaneRealtime, VendorPushEnvelopePayload{
			AppID:        appID,
			TaskID:       msg.TaskID,
			MsgID:        msg.MsgID,
			UserID:       userID,
			DeviceID:     dev.DeviceID,
			Vendor:       dev.Vendor,
			PushToken:    dev.PushToken,
			WebPushSub:   dev.WebPushSub,
			Title:        msg.Title,
			Body:         msg.Body,
			CollapseKey:  msg.CollapseKey,
			DeepLink:     msg.DeepLink,
			ImageURL:     msg.ImageURL,
			TTLSec:       ttlSec,
			Source:       msg.Source,
			Extra:        msg.Extra,
			MarkFallback: true,
		})
		return
	}
	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil || app.Status != 1 {
		return
	}
	creds := e.decryptVendorCreds(app)
	if ok := e.sendVendor(ctx, app, creds, dev, msg.TaskID, msg.MsgID, msg.Title, msg.Body, msg.CollapseKey, msg.DeepLink, msg.ImageURL, ttlSec, msg.Source, msg.Extra); ok {
		since := e.nowFunc().UTC().Add(-e.maxTTL)
		_ = e.store.MarkInboxFallbackDevice(ctx, appID, msg.MsgID, deviceID, since)
	}
}

// SubmitPush validates, persists, and either schedules or immediately dispatches a push task.
func (e *Engine) SubmitPush(ctx context.Context, req PushRequest) (PushResult, error) {
	if req.AppID <= 0 {
		return PushResult{}, fmt.Errorf("%w: app_id is required", ErrValidation)
	}
	if req.QoS != nil && (*req.QoS < 0 || *req.QoS > 1) {
		return PushResult{}, fmt.Errorf("%w: qos must be 0 or 1", ErrValidation)
	}
	maxTTLSec := int(e.maxTTL.Seconds())
	if req.TTLSec < 0 || req.TTLSec > maxTTLSec {
		return PushResult{}, fmt.Errorf("%w: ttl_sec must be between 1 and %d", ErrValidation, maxTTLSec)
	}
	if req.RateLimitQPS < 0 {
		return PushResult{}, fmt.Errorf("%w: rate_limit_qps must be non-negative", ErrValidation)
	}
	source, err := NormalizeSource(req.Source)
	if err != nil {
		return PushResult{}, err
	}
	if len(req.BizMsgID) > maxBizMsgIDLen {
		return PushResult{}, fmt.Errorf("%w: biz_msg_id exceeds %d bytes", ErrValidation, maxBizMsgIDLen)
	}
	if len(req.CollapseKey) > maxCollapseKeyLen {
		return PushResult{}, fmt.Errorf("%w: collapse_key exceeds %d bytes", ErrValidation, maxCollapseKeyLen)
	}
	if len(req.Payload.Title) > maxPayloadTitleLen {
		return PushResult{}, fmt.Errorf("%w: payload.title exceeds %d bytes", ErrValidation, maxPayloadTitleLen)
	}
	if len(req.Payload.Body) > maxPayloadBodyLen {
		return PushResult{}, fmt.Errorf("%w: payload.body exceeds %d bytes", ErrValidation, maxPayloadBodyLen)
	}
	if len(req.Payload.Extra) > maxExtraEntries {
		return PushResult{}, fmt.Errorf("%w: payload.extra exceeds %d entries", ErrValidation, maxExtraEntries)
	}
	extraBytes := 0
	for k, v := range req.Payload.Extra {
		extraBytes += len(k) + len(v)
	}
	if extraBytes > maxExtraBytes {
		return PushResult{}, fmt.Errorf("%w: payload.extra exceeds %d bytes", ErrValidation, maxExtraBytes)
	}
	if req.Payload.DeepLink != "" {
		if err := netguard.ValidateSafeDeepLink(req.Payload.DeepLink); err != nil {
			return PushResult{}, fmt.Errorf("%w: %v", ErrValidation, err)
		}
	}
	if req.Payload.ImageURL != "" {
		if _, err := netguard.ValidateHTTPOrHTTPSURL(req.Payload.ImageURL); err != nil {
			return PushResult{}, fmt.Errorf("%w: invalid payload.image_url: %v", ErrValidation, err)
		}
	}
	app, err := e.store.GetAppByID(ctx, req.AppID)
	if err != nil {
		return PushResult{}, fmt.Errorf("logic: lookup app %d: %w", req.AppID, err)
	}
	if app.Status != 1 {
		return PushResult{}, ErrAppDisabled
	}
	if req.TTLSec == 0 {
		req.TTLSec = 86400
	}

	// Enforce v1 broadcast write-amplification boundary: topic/tag/broadcast default to QoS 0.
	qos := int16(1)
	if req.TargetType == "topic" || req.TargetType == "tag" || req.TargetType == "broadcast" {
		qos = 0
	} else if req.QoS != nil {
		qos = *req.QoS
	}

	targetExpr, err := marshalTargetExpr(req)
	if err != nil {
		return PushResult{}, err
	}
	payloadRaw, err := json.Marshal(req.Payload)
	if err != nil {
		return PushResult{}, fmt.Errorf("logic: marshal payload: %w", err)
	}

	taskID := e.idGen.NextID()
	now := e.nowFunc().UTC()
	status := storage.TaskRunning
	scheduled := req.ScheduleAt != nil && req.ScheduleAt.After(now)
	queuedAsync := false
	scheduleAt := req.ScheduleAt
	if scheduled {
		status = storage.TaskPending
	} else if e.asyncBulk && (req.TargetType == "topic" || req.TargetType == "tag" || req.TargetType == "broadcast") {
		// Offload bulk fan-out from the HTTP request goroutine onto the leased scheduler worker pool.
		status = storage.TaskPending
		queuedAsync = true
		scheduleAt = &now
	}

	task, err := e.store.CreatePushTask(ctx, storage.PushTask{
		TaskID:          taskID,
		AppID:           req.AppID,
		BizMsgID:        req.BizMsgID,
		TargetType:      req.TargetType,
		TargetExpr:      targetExpr,
		Source:          source,
		TemplateCode:    req.TemplateCode,
		Payload:         payloadRaw,
		QoS:             qos,
		CollapseKey:     req.CollapseKey,
		TTLSec:          req.TTLSec,
		ScheduleAt:      scheduleAt,
		RespectTimezone: req.RespectTimezone,
		RateLimitQPS:    req.RateLimitQPS,
		Status:          status,
	})
	if err != nil {
		return PushResult{}, err
	}

	if scheduled {
		if req.RespectTimezone {
			if err := e.planTimezoneRuns(ctx, task); err != nil {
				return PushResult{}, err
			}
		}
		return PushResult{TaskID: task.TaskID, Scheduled: true, EffectiveQoS: qos, Status: "scheduled"}, nil
	}
	if queuedAsync {
		return PushResult{TaskID: task.TaskID, Scheduled: false, EffectiveQoS: qos, Status: "queued"}, nil
	}

	res, err := e.executeTask(ctx, app, task, "", "")
	if err != nil {
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskFailed)
		return PushResult{}, err
	}
	_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskCompleted)
	res.Status = "completed"
	return res, nil
}

// ExecuteScheduledTask executes a claimed scheduled PushTask (called by internal/scheduler).
func (e *Engine) ExecuteScheduledTask(ctx context.Context, task storage.PushTask) error {
	app, err := e.store.GetAppByID(ctx, task.AppID)
	if err != nil {
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskFailed)
		return err
	}
	if app.Status != 1 {
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskFailed)
		return ErrAppDisabled
	}
	if _, err := e.executeTask(ctx, app, task, "", task.CursorLastID); err != nil {
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskFailed)
		return err
	}
	_, _ = e.store.UpdatePushTaskStatusCAS(ctx, task.TaskID, storage.TaskRunning, storage.TaskCompleted)
	return nil
}

// ExecuteTimezoneRun executes a single timezone slice of a respect_timezone scheduled task.
func (e *Engine) ExecuteTimezoneRun(ctx context.Context, run storage.TaskTimezoneRun) error {
	task, err := e.store.GetPushTask(ctx, run.AppID, run.TaskID)
	if err != nil {
		_, _ = e.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunFailed)
		return err
	}
	app, err := e.store.GetAppByID(ctx, run.AppID)
	if err != nil {
		_, _ = e.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunFailed)
		return err
	}
	if app.Status != 1 {
		_, _ = e.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunFailed)
		return ErrAppDisabled
	}
	if _, err := e.executeTask(ctx, app, task, run.Timezone, run.CursorLastID); err != nil {
		_, _ = e.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunFailed)
		return err
	}
	_, _ = e.store.UpdateTaskTimezoneRunStatusCAS(ctx, run.TaskID, run.Timezone, storage.TZRunRunning, storage.TZRunCompleted)

	remaining, err := e.store.CountRemainingTimezoneRuns(ctx, run.TaskID)
	if err == nil && remaining == 0 {
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, run.TaskID, storage.TaskPending, storage.TaskCompleted)
		_, _ = e.store.UpdatePushTaskStatusCAS(ctx, run.TaskID, storage.TaskRunning, storage.TaskCompleted)
	}
	return nil
}

// RevokeMessage marks a QoS 1 message revoked in user_inbox and sends online REVOKE frames locally and across gateways.
func (e *Engine) RevokeMessage(ctx context.Context, appID, msgID int64, userID, reason string) error {
	since := e.nowFunc().UTC().Add(-e.maxTTL)
	if err := e.store.RevokeInboxMessage(ctx, appID, msgID, since); err != nil {
		return err
	}
	if e.pusher != nil {
		e.pusher.PushRevoke(appID, userID, protocol.RevokeNotice{MsgID: msgID, Reason: reason})
	}
	e.publishRemoteRevoke(ctx, appID, msgID, userID, reason)
	if e.analytics != nil {
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID:     appID,
			MsgID:     msgID,
			UserID:    userID,
			DeviceID:  "*",
			Channel:   "ws",
			EventType: analytics.EventRevoked,
		})
	}
	return nil
}

func (e *Engine) planTimezoneRuns(ctx context.Context, task storage.PushTask) error {
	tzs, err := e.store.ListDistinctActiveTimezones(ctx, task.AppID)
	if err != nil {
		return err
	}
	if len(tzs) == 0 {
		tzs = []string{"UTC"}
	}
	// Interpret schedule_at's wall clock (YYYY-MM-DD HH:MM:SS) in each target timezone.
	wall := task.ScheduleAt.UTC()
	for _, tz := range tzs {
		loc := loadTimezoneOrUTC(tz)
		fireAt := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, loc).UTC()
		if err := e.store.CreateTaskTimezoneRun(ctx, storage.TaskTimezoneRun{
			TaskID:   task.TaskID,
			AppID:    task.AppID,
			Timezone: tz,
			FireAt:   fireAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) executeTask(ctx context.Context, app storage.App, task storage.PushTask, filterTimezone, startCursor string) (PushResult, error) {
	var payload PushPayload
	if err := json.Unmarshal(task.Payload, &payload); err != nil {
		return PushResult{}, fmt.Errorf("logic: unmarshal task payload: %w", err)
	}
	creds := e.decryptVendorCreds(app)
	pacer := NewPacer(task.RateLimitQPS)

	var tplCache *taskTemplateCache
	if task.TemplateCode != "" {
		tplCache = &taskTemplateCache{entries: make(map[string]*storage.Template)}
	}

	res := PushResult{TaskID: task.TaskID, EffectiveQoS: task.QoS}

	checkpoint := func(cursor string) {
		leaseUntil := e.nowFunc().UTC().Add(taskLeaseExtend)
		if filterTimezone != "" {
			_ = e.store.UpdateTimezoneRunCursor(ctx, task.TaskID, filterTimezone, cursor, leaseUntil)
		} else {
			_ = e.store.UpdateTaskCursor(ctx, task.TaskID, cursor, leaseUntil)
		}
	}

	switch task.TargetType {
	case "user":
		var userIDs []string
		if err := json.Unmarshal(task.TargetExpr, &userIDs); err != nil {
			return res, fmt.Errorf("logic: unmarshal user_ids: %w", err)
		}
		if len(userIDs) == 1 {
			if err := pacer.Wait(ctx); err != nil {
				return res, err
			}
			on, off, sup, err := e.deliverToUserWithDevices(ctx, app, creds, task, payload, userIDs[0], "", filterTimezone, nil, false, tplCache)
			if err != nil {
				return res, err
			}
			res.OnlineSent += on
			res.OfflineSent += off
			res.Suppressed += sup
		} else {
			const userChunkSize = 500
			for start := 0; start < len(userIDs); start += userChunkSize {
				end := min(start+userChunkSize, len(userIDs))
				chunk := userIDs[start:end]
				allDevs, err := e.store.ListActiveDevicesByUsers(ctx, app.AppID, chunk)
				if err != nil {
					return res, fmt.Errorf("logic: batch list active devices: %w", err)
				}
				byUser := make(map[string][]storage.Device, len(chunk))
				for _, d := range allDevs {
					byUser[d.UserID] = append(byUser[d.UserID], d)
				}
				for _, uid := range chunk {
					if err := pacer.Wait(ctx); err != nil {
						return res, err
					}
					on, off, sup, err := e.deliverToUserWithDevices(ctx, app, creds, task, payload, uid, "", filterTimezone, byUser[uid], true, tplCache)
					if err != nil {
						return res, err
					}
					res.OnlineSent += on
					res.OfflineSent += off
					res.Suppressed += sup
				}
			}
		}

	case "device":
		var deviceIDs []string
		if err := json.Unmarshal(task.TargetExpr, &deviceIDs); err != nil {
			return res, fmt.Errorf("logic: unmarshal device_ids: %w", err)
		}
		for _, did := range deviceIDs {
			dev, err := e.store.GetDevice(ctx, app.AppID, did)
			if err != nil {
				if errors.Is(err, storage.ErrNotFound) {
					continue
				}
				return res, fmt.Errorf("logic: get device %s: %w", did, err)
			}
			if dev.Status != 1 {
				continue
			}
			if filterTimezone != "" && dev.Timezone != filterTimezone {
				continue
			}
			if dev.UserID != "" && task.QoS == 1 {
				on, off, sup, err := e.deliverToUserWithDevices(ctx, app, creds, task, payload, dev.UserID, dev.DeviceID, filterTimezone, nil, false, tplCache)
				if err != nil {
					return res, err
				}
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			} else {
				// Anonymous device (user_id == "") or QoS 0 device push bypasses user_inbox.
				on, off, sup := e.deliverQoS0DeviceWithCache(ctx, app, creds, task, payload, dev, bus.LaneRealtime, tplCache)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			}
		}

	case "topic":
		var topic string
		if err := json.Unmarshal(task.TargetExpr, &topic); err != nil {
			return res, fmt.Errorf("logic: unmarshal topic: %w", err)
		}
		// Paginate topic subscribers via resumable keyset pagination so DND, frequency caps,
		// locale templates, analytics, and cancellation apply consistently without double delivery.
		lastUID := startCursor
		for {
			if e.isTaskCancelled(ctx, app.AppID, task.TaskID) {
				return res, nil
			}
			uids, err := e.store.ListTopicUsers(ctx, app.AppID, topic, lastUID, 500)
			if err != nil {
				return res, fmt.Errorf("logic: list topic users: %w", err)
			}
			if len(uids) == 0 {
				break
			}
			lastUID = uids[len(uids)-1]
			devs, err := e.store.ListActiveDevicesByUsers(ctx, app.AppID, uids)
			if err != nil {
				return res, fmt.Errorf("logic: list active devices by users: %w", err)
			}
			for _, dev := range devs {
				if filterTimezone != "" && dev.Timezone != filterTimezone {
					continue
				}
				if err := pacer.Wait(ctx); err != nil {
					return res, err
				}
				on, off, sup := e.deliverQoS0DeviceWithCache(ctx, app, creds, task, payload, dev, bus.LaneBatch, tplCache)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			}
			checkpoint(lastUID)
			if len(uids) < 500 {
				break
			}
		}

	case "tag":
		var filter storage.TagFilter
		if err := json.Unmarshal(task.TargetExpr, &filter); err != nil {
			return res, fmt.Errorf("logic: unmarshal tag_filter: %w", err)
		}
		lastDev := startCursor
		for {
			if e.isTaskCancelled(ctx, app.AppID, task.TaskID) {
				return res, nil
			}
			devs, err := e.store.ListActiveDevicesByTagFilter(ctx, app.AppID, filter, lastDev, 500)
			if err != nil {
				return res, fmt.Errorf("logic: list devices by tag filter: %w", err)
			}
			if len(devs) == 0 {
				break
			}
			lastDev = devs[len(devs)-1].DeviceID
			for _, dev := range devs {
				if filterTimezone != "" && dev.Timezone != filterTimezone {
					continue
				}
				if err := pacer.Wait(ctx); err != nil {
					return res, err
				}
				on, off, sup := e.deliverQoS0DeviceWithCache(ctx, app, creds, task, payload, dev, bus.LaneBatch, tplCache)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			}
			checkpoint(lastDev)
			if len(devs) < 500 {
				break
			}
		}

	case "broadcast":
		lastDev := startCursor
		for {
			if e.isTaskCancelled(ctx, app.AppID, task.TaskID) {
				return res, nil
			}
			var (
				devs []storage.Device
				err  error
			)
			if filterTimezone != "" {
				devs, err = e.store.ListActiveDevicesByTimezone(ctx, app.AppID, filterTimezone, lastDev, 500)
			} else {
				devs, err = e.store.ListActiveDevicesByApp(ctx, app.AppID, lastDev, 500)
			}
			if err != nil {
				return res, fmt.Errorf("logic: list broadcast devices: %w", err)
			}
			if len(devs) == 0 {
				break
			}
			lastDev = devs[len(devs)-1].DeviceID
			for _, dev := range devs {
				if err := pacer.Wait(ctx); err != nil {
					return res, err
				}
				on, off, sup := e.deliverQoS0DeviceWithCache(ctx, app, creds, task, payload, dev, bus.LaneBatch, tplCache)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			}
			checkpoint(lastDev)
			if len(devs) < 500 {
				break
			}
		}

	default:
		return res, fmt.Errorf("%w: unsupported target_type %q", ErrValidation, task.TargetType)
	}

	return res, nil
}

func (e *Engine) deliverToUserWithDevices(
	ctx context.Context,
	app storage.App,
	creds dispatcher.VendorCredentials,
	task storage.PushTask,
	payload PushPayload,
	userID, targetDeviceID, filterTimezone string,
	prefetched []storage.Device,
	hasPrefetched bool,
	tplCache *taskTemplateCache,
) (onlineSent, offlineSent, suppressed int, err error) {
	now := e.nowFunc().UTC()
	var devices []storage.Device
	if hasPrefetched {
		devices = prefetched
	} else {
		devices, err = e.store.ListActiveDevicesByUser(ctx, app.AppID, userID)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("logic: list active devices for user %s: %w", userID, err)
		}
	}

	// Filter eligible devices (targetDeviceID, timezone slice, DND) BEFORE consuming frequency quota
	// or writing user_inbox so suppressed or non-matching timezone slices never emit pushes.
	var eligible []storage.Device
	for _, d := range devices {
		if targetDeviceID != "" && d.DeviceID != targetDeviceID {
			continue
		}
		if filterTimezone != "" && d.Timezone != filterTimezone {
			continue
		}
		if IsInDND(d, now) {
			suppressed++
			continue
		}
		eligible = append(eligible, d)
	}

	// If a timezone filter is active, or the user has registered devices and none are eligible
	// (e.g., all in DND or targetDeviceID not matched), skip quota, inbox write, and online push.
	if len(eligible) == 0 && (filterTimezone != "" || len(devices) > 0) {
		return 0, 0, suppressed, nil
	}

	// Determine user timezone and locale from the first eligible device (default UTC / zh-CN).
	userTZ := "UTC"
	primaryLocale := "zh-CN"
	if len(eligible) > 0 {
		d := eligible[0]
		if d.Timezone != "" {
			userTZ = d.Timezone
		}
		if d.Locale != "" {
			primaryLocale = d.Locale
		}
	}

	allowed, freqErr := e.freq.Allow(ctx, app.AppID, userID, userTZ, app.DailyUserCap, now)
	if freqErr == nil && !allowed {
		return 0, 0, suppressed + 1, nil
	}

	msgID := e.idGen.NextID()
	var inboxSeq int64
	pm := e.buildPushMessageWithCache(ctx, app.AppID, task, payload, primaryLocale, msgID, 0, tplCache)

	// Persist QoS 1 message with authoritative user_seq allocation before pushing online.
	if task.QoS == 1 {
		seq, err := e.store.NextUserInboxSeq(ctx, app.AppID, userID)
		if err != nil {
			return 0, 0, suppressed, fmt.Errorf("logic: allocate user inbox seq: %w", err)
		}
		inboxSeq = seq
		pm.InboxSeq = inboxSeq
		encoded, err := protocol.MarshalPayload(protocol.CodecProto, pm)
		if err != nil {
			return 0, 0, suppressed, fmt.Errorf("logic: marshal inbox push message: %w", err)
		}
		if _, err := e.store.InsertInboxMessage(ctx, storage.InboxMessage{
			AppID:          app.AppID,
			UserID:         userID,
			InboxSeq:       inboxSeq,
			MsgID:          msgID,
			TaskID:         task.TaskID,
			TargetDeviceID: targetDeviceID,
			CollapseKey:    task.CollapseKey,
			Payload:        encoded,
			ExpireAt:       now.Add(time.Duration(task.TTLSec) * time.Second),
			CreatedAt:      now,
		}); err != nil {
			return 0, 0, suppressed, fmt.Errorf("logic: insert user_inbox: %w", err)
		}
	}

	if e.analytics != nil {
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID,
			UserID: userID, DeviceID: targetDeviceID, Channel: "ws", EventType: analytics.EventAccepted,
		})
	}

	// Push to currently online eligible devices across local and remote gateways via Router + Bus.
	allowAll := len(devices) == 0 || (len(eligible) == len(devices) && filterTimezone == "" && suppressed == 0)
	onlineDevices := e.pushOnlineViaRoutes(ctx, app.AppID, userID, targetDeviceID, protocol.QoS(task.QoS), pm, eligible, allowAll)
	onlineSent += len(onlineDevices)
	e.recordOnlineDispatched(ctx, app.AppID, task.TaskID, msgID, userID, onlineDevices)

	// Offline devices (not currently connected on any live gateway) receive vendor offline push.
	for _, dev := range eligible {
		if slices.Contains(onlineDevices, dev.DeviceID) {
			continue
		}
		if dev.Vendor == "" || dev.Vendor == "none" {
			continue
		}
		devPM := e.buildPushMessageWithCache(ctx, app.AppID, task, payload, dev.Locale, msgID, inboxSeq, tplCache)
		if e.asyncVendorDispatch && e.bus != nil {
			if e.enqueueVendorJob(ctx, bus.LaneRealtime, VendorPushEnvelopePayload{
				AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID, UserID: userID, DeviceID: dev.DeviceID,
				Vendor: dev.Vendor, PushToken: dev.PushToken, WebPushSub: dev.WebPushSub,
				Title: devPM.Title, Body: devPM.Body, CollapseKey: task.CollapseKey,
				DeepLink: devPM.DeepLink, ImageURL: devPM.ImageURL, TTLSec: task.TTLSec, Source: devPM.Source, Extra: devPM.Extra,
				MarkFallback: task.QoS == 1,
			}) {
				offlineSent++
			}
			continue
		}
		if e.sendVendor(ctx, app, creds, dev, task.TaskID, msgID, devPM.Title, devPM.Body, task.CollapseKey, devPM.DeepLink, devPM.ImageURL, task.TTLSec, devPM.Source, devPM.Extra) {
			offlineSent++
			if task.QoS == 1 {
				// Record fallback_devices so this device skips duplicating the OS push on reconnect SYNC.
				_ = e.store.MarkInboxFallbackDevice(ctx, app.AppID, msgID, dev.DeviceID, now.Add(-time.Minute))
			}
		}
	}
	return onlineSent, offlineSent, suppressed, nil
}

func (e *Engine) deliverQoS0DeviceWithCache(
	ctx context.Context,
	app storage.App,
	creds dispatcher.VendorCredentials,
	task storage.PushTask,
	payload PushPayload,
	dev storage.Device,
	vendorLane bus.Lane,
	tplCache *taskTemplateCache,
) (onlineSent, offlineSent, suppressed int) {
	now := e.nowFunc().UTC()
	if IsInDND(dev, now) {
		return 0, 0, 1
	}
	if dev.UserID != "" {
		allowed, err := e.freq.Allow(ctx, app.AppID, dev.UserID, dev.Timezone, app.DailyUserCap, now)
		if err == nil && !allowed {
			return 0, 0, 1
		}
	}

	msgID := e.idGen.NextID()
	pm := e.buildPushMessageWithCache(ctx, app.AppID, task, payload, dev.Locale, msgID, 0, tplCache)

	if e.analytics != nil {
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID,
			UserID: dev.UserID, DeviceID: dev.DeviceID, Channel: "ws", EventType: analytics.EventAccepted,
		})
	}

	if dev.UserID != "" {
		if delivered := e.pushOnlineViaRoutes(ctx, app.AppID, dev.UserID, dev.DeviceID, protocol.QoS0, pm, []storage.Device{dev}, false); len(delivered) > 0 {
			e.recordOnlineDispatched(ctx, app.AppID, task.TaskID, msgID, dev.UserID, delivered)
			return len(delivered), 0, 0
		}
	}
	if dev.Vendor != "" && dev.Vendor != "none" {
		if e.asyncVendorDispatch && e.bus != nil {
			if e.enqueueVendorJob(ctx, vendorLane, VendorPushEnvelopePayload{
				AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID, UserID: dev.UserID, DeviceID: dev.DeviceID,
				Vendor: dev.Vendor, PushToken: dev.PushToken, WebPushSub: dev.WebPushSub,
				Title: pm.Title, Body: pm.Body, CollapseKey: task.CollapseKey,
				DeepLink: pm.DeepLink, ImageURL: pm.ImageURL, TTLSec: task.TTLSec, Source: pm.Source, Extra: pm.Extra,
			}) {
				return 0, 1, 0
			}
			return 0, 0, 0
		}
		if e.sendVendor(ctx, app, creds, dev, task.TaskID, msgID, pm.Title, pm.Body, task.CollapseKey, pm.DeepLink, pm.ImageURL, task.TTLSec, pm.Source, pm.Extra) {
			return 0, 1, 0
		}
	}
	return 0, 0, 0
}

func (e *Engine) buildPushMessageWithCache(ctx context.Context, appID int64, task storage.PushTask, payload PushPayload, locale string, msgID, inboxSeq int64, tplCache *taskTemplateCache) protocol.PushMessage {
	now := e.nowFunc().UTC()
	title := payload.Title
	body := payload.Body
	extra := maps.Clone(payload.Extra)

	if task.TemplateCode != "" {
		var (
			tpl storage.Template
			ok  bool
		)
		if tplCache != nil {
			if cached, hit := tplCache.entries[locale]; hit {
				if cached != nil {
					tpl = *cached
					ok = true
				}
			} else if resolved, err := ResolveTemplate(ctx, e.store, appID, task.TemplateCode, locale); err == nil {
				cp := resolved
				tplCache.entries[locale] = &cp
				tpl = resolved
				ok = true
			} else {
				tplCache.entries[locale] = nil
			}
		} else if resolved, err := ResolveTemplate(ctx, e.store, appID, task.TemplateCode, locale); err == nil {
			tpl = resolved
			ok = true
		}
		if ok {
			var tplExtra map[string]string
			title, body, tplExtra = RenderTemplate(tpl.TitleTpl, tpl.BodyTpl, tpl.ExtraTpl, payload.Vars)
			if extra == nil && len(tplExtra) > 0 {
				extra = tplExtra
			} else {
				for k, v := range tplExtra {
					if _, exists := extra[k]; !exists {
						extra[k] = v
					}
				}
			}
		}
	}

	return protocol.PushMessage{
		MsgID:       msgID,
		TaskID:      task.TaskID,
		InboxSeq:    inboxSeq,
		Title:       title,
		Body:        body,
		CollapseKey: task.CollapseKey,
		DeepLink:    payload.DeepLink,
		ImageURL:    payload.ImageURL,
		Extra:       extra,
		CreatedAtMS: now.UnixMilli(),
		ExpireAtMS:  now.Add(time.Duration(task.TTLSec) * time.Second).UnixMilli(),
		Source:      task.Source.String(),
	}
}

func (e *Engine) sendVendor(
	ctx context.Context,
	app storage.App,
	creds dispatcher.VendorCredentials,
	dev storage.Device,
	taskID, msgID int64,
	title, body, collapseKey, deepLink, imageURL string,
	ttlSec int,
	source string,
	extra map[string]string,
) bool {
	if e.dispatcher == nil {
		return false
	}
	res, err := e.dispatcher.Dispatch(ctx, dispatcher.Request{
		AppID:       app.AppID,
		TaskID:      taskID,
		MsgID:       msgID,
		UserID:      dev.UserID,
		DeviceID:    dev.DeviceID,
		Vendor:      dev.Vendor,
		PushToken:   dev.PushToken,
		WebPushSub:  dev.WebPushSub,
		Title:       title,
		Body:        body,
		CollapseKey: collapseKey,
		DeepLink:    deepLink,
		ImageURL:    imageURL,
		TTLSec:      ttlSec,
		Source:      source,
		Extra:       extra,
		Creds:       creds,
	})
	if err != nil {
		if e.analytics != nil {
			_ = e.analytics.Record(ctx, analytics.Event{
				AppID: app.AppID, TaskID: taskID, MsgID: msgID, UserID: dev.UserID, DeviceID: dev.DeviceID,
				Channel: dev.Vendor, EventType: analytics.EventFailed, ErrorMsg: err.Error(),
			})
		}
		return false
	}
	if e.analytics != nil {
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID: app.AppID, TaskID: taskID, MsgID: msgID, UserID: dev.UserID, DeviceID: dev.DeviceID,
			Channel: dev.Vendor, EventType: analytics.EventDispatched, LatencyMS: res.LatencyMS,
		})
	}
	return true
}

func (e *Engine) decryptVendorCreds(app storage.App) dispatcher.VendorCredentials {
	if len(app.VendorConfigsEnc) == 0 || e.keyring == nil {
		return dispatcher.VendorCredentials{}
	}
	plain, err := e.keyring.Decrypt(app.VendorConfigsEnc)
	if err != nil {
		return dispatcher.VendorCredentials{}
	}
	var creds dispatcher.VendorCredentials
	_ = json.Unmarshal(plain, &creds)
	return creds
}

func marshalTargetExpr(req PushRequest) (json.RawMessage, error) {
	switch req.TargetType {
	case "user":
		if len(req.UserIDs) == 0 {
			return nil, fmt.Errorf("%w: user_ids must not be empty", ErrValidation)
		}
		if len(req.UserIDs) > maxDirectTargets {
			return nil, fmt.Errorf("%w: user_ids exceeds max %d", ErrValidation, maxDirectTargets)
		}
		return json.Marshal(req.UserIDs)
	case "device":
		if len(req.DeviceIDs) == 0 {
			return nil, fmt.Errorf("%w: device_ids must not be empty", ErrValidation)
		}
		if len(req.DeviceIDs) > maxDirectTargets {
			return nil, fmt.Errorf("%w: device_ids exceeds max %d", ErrValidation, maxDirectTargets)
		}
		return json.Marshal(req.DeviceIDs)
	case "topic":
		if req.Topic == "" {
			return nil, fmt.Errorf("%w: topic must not be empty", ErrValidation)
		}
		return json.Marshal(req.Topic)
	case "tag":
		return json.Marshal(req.TagFilter)
	case "broadcast":
		return json.RawMessage(`"*"`), nil
	default:
		return nil, fmt.Errorf("%w: invalid target_type %q", ErrValidation, req.TargetType)
	}
}
