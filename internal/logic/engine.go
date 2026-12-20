package logic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
	"github.com/oatapp/neopush/pkg/snowflake"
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
	AppID           int64             `json:"app_id"`
	BizMsgID        string            `json:"biz_msg_id,omitempty"`
	TargetType      string            `json:"target_type"` // user | device | topic | tag | broadcast
	UserIDs         []string          `json:"user_ids,omitempty"`
	DeviceIDs       []string          `json:"device_ids,omitempty"`
	Topic           string            `json:"topic,omitempty"`
	TagFilter       storage.TagFilter `json:"tag_filter,omitempty"`
	TemplateCode    string            `json:"template_code,omitempty"`
	Payload         PushPayload       `json:"payload"`
	QoS             *int16            `json:"qos,omitempty"`
	CollapseKey     string            `json:"collapse_key,omitempty"`
	TTLSec          int               `json:"ttl_sec,omitempty"`
	ScheduleAt      *time.Time        `json:"schedule_at,omitempty"`
	RespectTimezone bool              `json:"respect_timezone,omitempty"`
	RateLimitQPS    int               `json:"rate_limit_qps,omitempty"`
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

// Engine orchestrates push routing, QoS 1 inbox persistence, offline vendor fallback, and governance rules.
type Engine struct {
	store      storage.Store
	router     router.Router
	bus        bus.Queue
	dispatcher *dispatcher.Dispatcher
	analytics  analytics.Sink
	keyring    *config.KeyRing
	idGen      *snowflake.Generator
	freq       FrequencyLimiter
	pusher     OnlinePusher
	maxTTL     time.Duration
	nowFunc    func() time.Time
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

// GetAppSecret decrypts and returns the plaintext AppSecret for appID (used by gateway JWT cache and HMAC middleware).
func (e *Engine) GetAppSecret(ctx context.Context, appID int64) ([]byte, error) {
	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil {
		return nil, err
	}
	return e.keyring.Decrypt(app.AppSecretEnc)
}

// GetAppByKeyWithSecret resolves an enabled app by appKey and decrypts its AppSecret.
func (e *Engine) GetAppByKeyWithSecret(ctx context.Context, appKey string) (storage.App, []byte, error) {
	app, err := e.store.GetAppByKey(ctx, appKey)
	if err != nil {
		return storage.App{}, nil, err
	}
	sec, err := e.keyring.Decrypt(app.AppSecretEnc)
	if err != nil {
		return storage.App{}, nil, fmt.Errorf("logic: decrypt app_secret: %w", err)
	}
	return app, sec, nil
}

// ResolveWebhookTarget decrypts an app's webhook configuration for analytics callbacks.
func (e *Engine) ResolveWebhookTarget(ctx context.Context, appID int64) (analytics.WebhookTarget, bool) {
	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil || app.WebhookURL == "" {
		return analytics.WebhookTarget{}, false
	}
	var secret []byte
	if len(app.WebhookSecretEnc) > 0 {
		dec, err := e.keyring.Decrypt(app.WebhookSecretEnc)
		if err == nil {
			secret = dec
		}
	}
	return analytics.WebhookTarget{URL: app.WebhookURL, Secret: secret}, true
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
// It dispatches the message through the device's offline vendor channel and marks fallback_devices to prevent SYNC duplicates.
func (e *Engine) OnOfflineFallback(ctx context.Context, appID int64, userID, deviceID string, msg protocol.PushMessage) {
	dev, err := e.store.GetDevice(ctx, appID, deviceID)
	if err != nil || dev.Status != 1 || dev.Vendor == "" || dev.Vendor == "none" {
		return
	}
	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil {
		return
	}
	creds := e.decryptVendorCreds(app)
	ttlSec := int(time.Until(time.UnixMilli(msg.ExpireAtMS)).Seconds())
	if ttlSec <= 0 {
		ttlSec = 3600
	}
	if ok := e.sendVendor(ctx, app, creds, dev, msg.TaskID, msg.MsgID, msg.Title, msg.Body, msg.CollapseKey, msg.DeepLink, msg.ImageURL, ttlSec, msg.Extra); ok {
		since := e.nowFunc().UTC().Add(-e.maxTTL)
		_ = e.store.MarkInboxFallbackDevice(ctx, appID, msg.MsgID, deviceID, since)
	}
}

// SubmitPush validates, persists, and either schedules or immediately dispatches a push task.
func (e *Engine) SubmitPush(ctx context.Context, req PushRequest) (PushResult, error) {
	if req.AppID <= 0 {
		return PushResult{}, errors.New("logic: app_id is required")
	}
	app, err := e.store.GetAppByID(ctx, req.AppID)
	if err != nil {
		return PushResult{}, fmt.Errorf("logic: lookup app %d: %w", req.AppID, err)
	}
	if req.TTLSec <= 0 {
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
	status := storage.TaskRunning
	scheduled := req.ScheduleAt != nil && req.ScheduleAt.After(e.nowFunc())
	if scheduled {
		status = storage.TaskPending
	}

	task, err := e.store.CreatePushTask(ctx, storage.PushTask{
		TaskID:          taskID,
		AppID:           req.AppID,
		BizMsgID:        req.BizMsgID,
		TargetType:      req.TargetType,
		TargetExpr:      targetExpr,
		TemplateCode:    req.TemplateCode,
		Payload:         payloadRaw,
		QoS:             qos,
		CollapseKey:     req.CollapseKey,
		TTLSec:          req.TTLSec,
		ScheduleAt:      req.ScheduleAt,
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

	res, err := e.executeTask(ctx, app, task, "")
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
	if _, err := e.executeTask(ctx, app, task, ""); err != nil {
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
	if _, err := e.executeTask(ctx, app, task, run.Timezone); err != nil {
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

// RevokeMessage marks a QoS 1 message revoked in user_inbox and sends an online REVOKE frame.
func (e *Engine) RevokeMessage(ctx context.Context, appID, msgID int64, userID, reason string) error {
	since := e.nowFunc().UTC().Add(-e.maxTTL)
	if err := e.store.RevokeInboxMessage(ctx, appID, msgID, since); err != nil {
		return err
	}
	if e.pusher != nil {
		e.pusher.PushRevoke(appID, userID, protocol.RevokeNotice{MsgID: msgID, Reason: reason})
	}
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

func (e *Engine) executeTask(ctx context.Context, app storage.App, task storage.PushTask, filterTimezone string) (PushResult, error) {
	var payload PushPayload
	if err := json.Unmarshal(task.Payload, &payload); err != nil {
		return PushResult{}, fmt.Errorf("logic: unmarshal task payload: %w", err)
	}
	creds := e.decryptVendorCreds(app)
	pacer := NewPacer(task.RateLimitQPS)

	res := PushResult{TaskID: task.TaskID, EffectiveQoS: task.QoS}

	switch task.TargetType {
	case "user":
		var userIDs []string
		if err := json.Unmarshal(task.TargetExpr, &userIDs); err != nil {
			return res, fmt.Errorf("logic: unmarshal user_ids: %w", err)
		}
		for _, uid := range userIDs {
			if err := pacer.Wait(ctx); err != nil {
				return res, err
			}
			on, off, sup := e.deliverToUser(ctx, app, creds, task, payload, uid, "", filterTimezone)
			res.OnlineSent += on
			res.OfflineSent += off
			res.Suppressed += sup
		}

	case "device":
		var deviceIDs []string
		if err := json.Unmarshal(task.TargetExpr, &deviceIDs); err != nil {
			return res, fmt.Errorf("logic: unmarshal device_ids: %w", err)
		}
		for _, did := range deviceIDs {
			dev, err := e.store.GetDevice(ctx, app.AppID, did)
			if err != nil || dev.Status != 1 {
				continue
			}
			if filterTimezone != "" && dev.Timezone != filterTimezone {
				continue
			}
			if dev.UserID != "" && task.QoS == 1 {
				on, off, sup := e.deliverToUser(ctx, app, creds, task, payload, dev.UserID, dev.DeviceID, filterTimezone)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			} else {
				// Anonymous device (user_id == "") or QoS 0 device push bypasses user_inbox.
				on, off, sup := e.deliverQoS0Device(ctx, app, creds, task, payload, dev)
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
		// Fast path: broadcast QoS 0 directly to online topic subscribers on gateway.
		if e.pusher != nil && filterTimezone == "" {
			msg := e.buildPushMessage(ctx, app.AppID, task, payload, "zh-CN", e.idGen.NextID(), 0)
			res.OnlineSent += e.pusher.PushToTopic(app.AppID, topic, msg)
		}
		// Paginate topic subscribers via keyset pagination for offline vendor delivery.
		lastUID := ""
		for {
			uids, err := e.store.ListTopicUsers(ctx, app.AppID, topic, lastUID, 500)
			if err != nil || len(uids) == 0 {
				break
			}
			lastUID = uids[len(uids)-1]
			devs, err := e.store.ListActiveDevicesByUsers(ctx, app.AppID, uids)
			if err != nil {
				return res, err
			}
			for _, dev := range devs {
				if filterTimezone != "" && dev.Timezone != filterTimezone {
					continue
				}
				if err := pacer.Wait(ctx); err != nil {
					return res, err
				}
				_, off, sup := e.deliverQoS0Device(ctx, app, creds, task, payload, dev)
				res.OfflineSent += off
				res.Suppressed += sup
			}
			if len(uids) < 500 {
				break
			}
		}

	case "tag":
		var filter storage.TagFilter
		if err := json.Unmarshal(task.TargetExpr, &filter); err != nil {
			return res, fmt.Errorf("logic: unmarshal tag_filter: %w", err)
		}
		lastDev := ""
		for {
			devs, err := e.store.ListActiveDevicesByTagFilter(ctx, app.AppID, filter, lastDev, 500)
			if err != nil || len(devs) == 0 {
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
				on, off, sup := e.deliverQoS0Device(ctx, app, creds, task, payload, dev)
				res.OnlineSent += on
				res.OfflineSent += off
				res.Suppressed += sup
			}
			if len(devs) < 500 {
				break
			}
		}

	case "broadcast":
		if e.pusher != nil && filterTimezone == "" {
			msg := e.buildPushMessage(ctx, app.AppID, task, payload, "zh-CN", e.idGen.NextID(), 0)
			res.OnlineSent += e.pusher.PushToApp(app.AppID, msg)
		}
		lastDev := ""
		for {
			var (
				devs []storage.Device
				err  error
			)
			if filterTimezone != "" {
				devs, err = e.store.ListActiveDevicesByTimezone(ctx, app.AppID, filterTimezone, lastDev, 500)
			} else {
				devs, err = e.store.ListActiveDevicesByApp(ctx, app.AppID, lastDev, 500)
			}
			if err != nil || len(devs) == 0 {
				break
			}
			lastDev = devs[len(devs)-1].DeviceID
			for _, dev := range devs {
				if err := pacer.Wait(ctx); err != nil {
					return res, err
				}
				_, off, sup := e.deliverQoS0Device(ctx, app, creds, task, payload, dev)
				res.OfflineSent += off
				res.Suppressed += sup
			}
			if len(devs) < 500 {
				break
			}
		}

	default:
		return res, fmt.Errorf("logic: unsupported target_type %q", task.TargetType)
	}

	return res, nil
}

func (e *Engine) deliverToUser(
	ctx context.Context,
	app storage.App,
	creds dispatcher.VendorCredentials,
	task storage.PushTask,
	payload PushPayload,
	userID, targetDeviceID, filterTimezone string,
) (onlineSent, offlineSent, suppressed int) {
	now := e.nowFunc().UTC()
	devices, _ := e.store.ListActiveDevicesByUser(ctx, app.AppID, userID)

	// Determine user timezone from primary device (default UTC) for daily cap check.
	userTZ := "UTC"
	primaryLocale := "zh-CN"
	for _, d := range devices {
		if targetDeviceID == "" || d.DeviceID == targetDeviceID {
			if d.Timezone != "" {
				userTZ = d.Timezone
			}
			if d.Locale != "" {
				primaryLocale = d.Locale
			}
			break
		}
	}

	allowed, err := e.freq.Allow(ctx, app.AppID, userID, userTZ, app.DailyUserCap, now)
	if err == nil && !allowed {
		return 0, 0, 1
	}

	// Filter eligible devices (timezone slice, targetDeviceID, DND).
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

	msgID := e.idGen.NextID()
	var inboxSeq int64
	pm := e.buildPushMessage(ctx, app.AppID, task, payload, primaryLocale, msgID, 0)

	// Persist QoS 1 message with authoritative user_seq allocation before pushing online.
	if task.QoS == 1 {
		seq, err := e.store.NextUserInboxSeq(ctx, app.AppID, userID)
		if err != nil {
			slog.ErrorContext(ctx, "allocate user inbox seq failed", "app_id", app.AppID, "user_id", userID, "error", err)
			return 0, 0, suppressed
		}
		inboxSeq = seq
		pm.InboxSeq = inboxSeq
		encoded, err := protocol.MarshalPayload(protocol.CodecProto, pm)
		if err != nil {
			slog.ErrorContext(ctx, "marshal inbox push message failed", "error", err)
			return 0, 0, suppressed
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
			slog.ErrorContext(ctx, "insert user_inbox failed", "app_id", app.AppID, "user_id", userID, "error", err)
			return 0, 0, suppressed
		}
	}

	if e.analytics != nil {
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID,
			UserID: userID, DeviceID: targetDeviceID, Channel: "ws", EventType: analytics.EventAccepted,
		})
	}

	// Push to currently online devices via Gateway.
	var onlineDevices []string
	if e.pusher != nil {
		qos := protocol.QoS(task.QoS)
		onlineDevices = e.pusher.PushToUser(app.AppID, userID, targetDeviceID, qos, pm)
		onlineSent += len(onlineDevices)
		for _, devID := range onlineDevices {
			if e.analytics != nil {
				_ = e.analytics.Record(ctx, analytics.Event{
					AppID: app.AppID, TaskID: task.TaskID, MsgID: msgID,
					UserID: userID, DeviceID: devID, Channel: "ws", EventType: analytics.EventDispatched,
				})
			}
		}
	}

	// Offline devices (not currently connected on gateway) receive vendor offline push.
	for _, dev := range eligible {
		if slices.Contains(onlineDevices, dev.DeviceID) {
			continue
		}
		if dev.Vendor == "" || dev.Vendor == "none" {
			continue
		}
		devPM := e.buildPushMessage(ctx, app.AppID, task, payload, dev.Locale, msgID, inboxSeq)
		if e.sendVendor(ctx, app, creds, dev, task.TaskID, msgID, devPM.Title, devPM.Body, task.CollapseKey, devPM.DeepLink, devPM.ImageURL, task.TTLSec, devPM.Extra) {
			offlineSent++
			if task.QoS == 1 {
				// Record fallback_devices so this device skips duplicating the OS push on reconnect SYNC.
				_ = e.store.MarkInboxFallbackDevice(ctx, app.AppID, msgID, dev.DeviceID, now.Add(-time.Minute))
			}
		}
	}
	return onlineSent, offlineSent, suppressed
}

func (e *Engine) deliverQoS0Device(
	ctx context.Context,
	app storage.App,
	creds dispatcher.VendorCredentials,
	task storage.PushTask,
	payload PushPayload,
	dev storage.Device,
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
	pm := e.buildPushMessage(ctx, app.AppID, task, payload, dev.Locale, msgID, 0)

	if e.pusher != nil && dev.UserID != "" {
		if delivered := e.pusher.PushToUser(app.AppID, dev.UserID, dev.DeviceID, protocol.QoS0, pm); len(delivered) > 0 {
			return len(delivered), 0, 0
		}
	}
	if dev.Vendor != "" && dev.Vendor != "none" {
		if e.sendVendor(ctx, app, creds, dev, task.TaskID, msgID, pm.Title, pm.Body, task.CollapseKey, pm.DeepLink, pm.ImageURL, task.TTLSec, pm.Extra) {
			return 0, 1, 0
		}
	}
	return 0, 0, 0
}

func (e *Engine) buildPushMessage(ctx context.Context, appID int64, task storage.PushTask, payload PushPayload, locale string, msgID, inboxSeq int64) protocol.PushMessage {
	now := e.nowFunc().UTC()
	title := payload.Title
	body := payload.Body
	extra := maps.Clone(payload.Extra)

	if task.TemplateCode != "" {
		if tpl, err := ResolveTemplate(ctx, e.store, appID, task.TemplateCode, locale); err == nil {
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
		return json.Marshal(req.UserIDs)
	case "device":
		return json.Marshal(req.DeviceIDs)
	case "topic":
		return json.Marshal(req.Topic)
	case "tag":
		return json.Marshal(req.TagFilter)
	case "broadcast":
		return json.RawMessage(`"*"`), nil
	default:
		return nil, fmt.Errorf("logic: invalid target_type %q", req.TargetType)
	}
}
