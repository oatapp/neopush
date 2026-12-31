package logic

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/protocol"
)

const (
	// maxDirectTargets caps per-request user_ids/device_ids slices to bound synchronous work.
	maxDirectTargets = 1000
	// taskLeaseExtend is the lease extension duration written on every pagination checkpoint.
	taskLeaseExtend = 3 * time.Minute
)

// OnlinePushEnvelopePayload is serialized inside bus.Envelope{Kind: "online_push"}.
type OnlinePushEnvelopePayload struct {
	QoS     protocol.QoS         `json:"qos"`
	Message protocol.PushMessage `json:"message"`
}

// RevokeEnvelopePayload is serialized inside bus.Envelope{Kind: "revoke"}.
type RevokeEnvelopePayload struct {
	Notice protocol.RevokeNotice `json:"notice"`
}

// VendorPushEnvelopePayload is serialized inside bus.Envelope{Kind: "vendor_push"}.
type VendorPushEnvelopePayload struct {
	AppID        int64             `json:"app_id"`
	TaskID       int64             `json:"task_id"`
	MsgID        int64             `json:"msg_id"`
	UserID       string            `json:"user_id,omitempty"`
	DeviceID     string            `json:"device_id"`
	Vendor       string            `json:"vendor"`
	PushToken    string            `json:"push_token,omitempty"`
	WebPushSub   json.RawMessage   `json:"web_push_sub,omitempty"`
	Title        string            `json:"title"`
	Body         string            `json:"body"`
	CollapseKey  string            `json:"collapse_key,omitempty"`
	DeepLink     string            `json:"deep_link,omitempty"`
	ImageURL     string            `json:"image_url,omitempty"`
	TTLSec       int               `json:"ttl_sec"`
	Source       string            `json:"source,omitempty"`
	Extra        map[string]string `json:"extra,omitempty"`
	MarkFallback bool              `json:"mark_fallback,omitempty"`
}

// SetLocalGatewayID sets the gateway ID running in-process so routes on other gateways
// are forwarded over bus.GatewayLane(gwID).
func (e *Engine) SetLocalGatewayID(gwID string) {
	e.localGatewayID = gwID
}

// SetAsyncBulk enables persisting broadcast/topic/tag pushes as pending tasks for asynchronous worker execution.
func (e *Engine) SetAsyncBulk(enabled bool) {
	e.asyncBulk = enabled
}

// SetAsyncVendorDispatch routes offline vendor dispatches onto bus lanes for dispatcher workers.
func (e *Engine) SetAsyncVendorDispatch(enabled bool) {
	e.asyncVendorDispatch = enabled
}

// CancelTask cancels a pending or running push task belonging to appID.
func (e *Engine) CancelTask(ctx context.Context, appID, taskID int64) (bool, error) {
	return e.store.CancelPushTask(ctx, appID, taskID)
}

// SetAppCacheTTL enables short-TTL in-process caching of app metadata, decrypted HMAC secrets,
// vendor credentials, and webhook targets (0 disables caching).
func (e *Engine) SetAppCacheTTL(ttl time.Duration) {
	e.appCacheMu.Lock()
	e.appCacheTTL = ttl
	if ttl > 0 {
		if e.appByID == nil {
			e.appByID = make(map[int64]cachedAppEntry)
		}
		if e.appIDByKey == nil {
			e.appIDByKey = make(map[string]cachedAppKeyEntry)
		}
	} else {
		e.appByID = nil
		e.appIDByKey = nil
	}
	e.appCacheMu.Unlock()
}

// InvalidateAppCache evicts appID (and any app_key mapping pointing to it) from the engine cache.
func (e *Engine) InvalidateAppCache(appID int64) {
	e.appCacheMu.Lock()
	defer e.appCacheMu.Unlock()
	if e.appByID != nil {
		if prev, ok := e.appByID[appID]; ok && prev.app.AppKey != "" {
			delete(e.appIDByKey, prev.app.AppKey)
		}
		delete(e.appByID, appID)
	}
	for k, v := range e.appIDByKey {
		if v.appID == appID {
			delete(e.appIDByKey, k)
		}
	}
}

func (e *Engine) sweepAppCachesLocked(now time.Time) {
	if len(e.appByID) > 10000 {
		for k, v := range e.appByID {
			if !v.exp.After(now) {
				delete(e.appByID, k)
			}
		}
	}
	if len(e.appIDByKey) > 10000 {
		for k, v := range e.appIDByKey {
			if !v.exp.After(now) {
				delete(e.appIDByKey, k)
			}
		}
	}
}

func (e *Engine) getEnabledAppCached(ctx context.Context, appID int64) (storage.App, [][]byte, dispatcher.VendorCredentials, error) {
	if e.appCacheTTL > 0 {
		now := e.nowFunc()
		e.appCacheMu.RLock()
		entry, ok := e.appByID[appID]
		e.appCacheMu.RUnlock()
		if ok && entry.exp.After(now) {
			if entry.notFound {
				return storage.App{}, nil, dispatcher.VendorCredentials{}, storage.ErrNotFound
			}
			if entry.app.Status != 1 {
				return storage.App{}, nil, dispatcher.VendorCredentials{}, ErrAppDisabled
			}
			if !entry.credsReady {
				creds := e.decryptVendorCreds(entry.app)
				e.appCacheMu.Lock()
				if cur, still := e.appByID[appID]; still {
					cur.creds = creds
					cur.credsReady = true
					e.appByID[appID] = cur
				}
				e.appCacheMu.Unlock()
				entry.creds = creds
			}
			return entry.app, entry.secrets, entry.creds, nil
		}
	}

	app, err := e.store.GetAppByID(ctx, appID)
	if err != nil {
		if e.appCacheTTL > 0 {
			now := e.nowFunc()
			negTTL := min(e.appCacheTTL, 15*time.Second)
			e.appCacheMu.Lock()
			e.sweepAppCachesLocked(now)
			e.appByID[appID] = cachedAppEntry{notFound: true, exp: now.Add(negTTL)}
			e.appCacheMu.Unlock()
		}
		return storage.App{}, nil, dispatcher.VendorCredentials{}, err
	}
	if app.Status != 1 {
		return storage.App{}, nil, dispatcher.VendorCredentials{}, ErrAppDisabled
	}
	secrets, err := e.decryptAppSecrets(app)
	if err != nil {
		return storage.App{}, nil, dispatcher.VendorCredentials{}, err
	}
	creds := e.decryptVendorCreds(app)
	if e.appCacheTTL > 0 {
		now := e.nowFunc()
		exp := now.Add(e.appCacheTTL)
		e.appCacheMu.Lock()
		e.sweepAppCachesLocked(now)
		e.appByID[appID] = cachedAppEntry{
			app:        app,
			secrets:    secrets,
			creds:      creds,
			credsReady: true,
			exp:        exp,
		}
		if app.AppKey != "" {
			e.appIDByKey[app.AppKey] = cachedAppKeyEntry{appID: app.AppID, exp: exp}
		}
		e.appCacheMu.Unlock()
	}
	return app, secrets, creds, nil
}

// GetAppSecrets returns all currently valid signing secrets for an enabled app
// (active secret first, followed by unexpired previous secret during a rotation grace window).
func (e *Engine) GetAppSecrets(ctx context.Context, appID int64) ([][]byte, error) {
	_, secrets, _, err := e.getEnabledAppCached(ctx, appID)
	if err != nil {
		return nil, err
	}
	return secrets, nil
}

// GetAppByKeyWithSecrets resolves an enabled app by appKey and returns all valid signing secrets.
func (e *Engine) GetAppByKeyWithSecrets(ctx context.Context, appKey string) (storage.App, [][]byte, error) {
	if e.appCacheTTL > 0 {
		now := e.nowFunc()
		e.appCacheMu.RLock()
		kEntry, ok := e.appIDByKey[appKey]
		var aEntry cachedAppEntry
		var aOK bool
		if ok && !kEntry.notFound && kEntry.exp.After(now) {
			aEntry, aOK = e.appByID[kEntry.appID]
		}
		e.appCacheMu.RUnlock()
		if ok && kEntry.exp.After(now) {
			if kEntry.notFound {
				return storage.App{}, nil, storage.ErrNotFound
			}
			if aOK && aEntry.exp.After(now) && !aEntry.notFound {
				if aEntry.app.Status != 1 {
					return storage.App{}, nil, ErrAppDisabled
				}
				return aEntry.app, aEntry.secrets, nil
			}
		}
	}

	app, err := e.store.GetAppByKey(ctx, appKey)
	if err != nil {
		if e.appCacheTTL > 0 {
			now := e.nowFunc()
			negTTL := min(e.appCacheTTL, 15*time.Second)
			e.appCacheMu.Lock()
			e.sweepAppCachesLocked(now)
			e.appIDByKey[appKey] = cachedAppKeyEntry{notFound: true, exp: now.Add(negTTL)}
			e.appCacheMu.Unlock()
		}
		return storage.App{}, nil, err
	}
	if app.Status != 1 {
		return storage.App{}, nil, ErrAppDisabled
	}
	secrets, err := e.decryptAppSecrets(app)
	if err != nil {
		return storage.App{}, nil, err
	}
	if e.appCacheTTL > 0 {
		now := e.nowFunc()
		exp := now.Add(e.appCacheTTL)
		e.appCacheMu.Lock()
		e.sweepAppCachesLocked(now)
		e.appIDByKey[appKey] = cachedAppKeyEntry{appID: app.AppID, exp: exp}
		e.appByID[app.AppID] = cachedAppEntry{
			app:     app,
			secrets: secrets,
			exp:     exp,
		}
		e.appCacheMu.Unlock()
	}
	return app, secrets, nil
}

func (e *Engine) decryptAppSecrets(app storage.App) ([][]byte, error) {
	cur, err := e.keyring.Decrypt(app.AppSecretEnc)
	if err != nil {
		return nil, fmt.Errorf("logic: decrypt app_secret: %w", err)
	}
	secrets := [][]byte{cur}
	if len(app.AppSecretPrevEnc) > 0 && app.AppSecretPrevExpiresAt != nil && app.AppSecretPrevExpiresAt.After(e.nowFunc()) {
		if prev, err := e.keyring.Decrypt(app.AppSecretPrevEnc); err == nil {
			secrets = append(secrets, prev)
		}
	}
	return secrets, nil
}

// pushOnlineViaRoutes delivers a push message to online sockets across local and remote gateways.
func (e *Engine) pushOnlineViaRoutes(
	ctx context.Context,
	appID int64,
	userID, targetDeviceID string,
	qos protocol.QoS,
	pm protocol.PushMessage,
	eligible []storage.Device,
	allowAllDevices bool,
) []string {
	var delivered []string

	// First check distributed routes in Router (MemoryRouter or RedisRouter).
	if e.router != nil && userID != "" {
		routes, err := e.router.GetUserRoutes(ctx, appID, userID)
		if err == nil && len(routes) > 0 {
			eligibleSet := make(map[string]storage.Device, len(eligible))
			for _, d := range eligible {
				eligibleSet[d.DeviceID] = d
			}
			for devID, rt := range routes {
				if targetDeviceID != "" && devID != targetDeviceID {
					continue
				}
				if !allowAllDevices {
					if _, ok := eligibleSet[devID]; !ok {
						continue
					}
				}
				if e.pusher != nil && (e.localGatewayID == "" || rt.GatewayID == e.localGatewayID) {
					sent := e.pusher.PushToUser(appID, userID, devID, qos, pm)
					delivered = append(delivered, sent...)
					continue
				}
				if e.bus != nil && rt.GatewayID != "" {
					raw, err := json.Marshal(OnlinePushEnvelopePayload{QoS: qos, Message: pm})
					if err != nil {
						continue
					}
					if err := e.bus.Publish(ctx, bus.GatewayLane(rt.GatewayID), bus.Envelope{
						Kind:      "online_push",
						AppID:     appID,
						TaskID:    pm.TaskID,
						MsgID:     pm.MsgID,
						UserID:    userID,
						DeviceID:  devID,
						GatewayID: rt.GatewayID,
						QoS:       int16(qos),
						Payload:   raw,
					}); err == nil {
						delivered = append(delivered, devID)
					}
				}
			}
			return delivered
		}
	}

	// Fallback to direct in-process gateway when no router entries exist (e.g. unit-test stubs).
	if e.pusher == nil {
		return nil
	}
	if allowAllDevices {
		return e.pusher.PushToUser(appID, userID, targetDeviceID, qos, pm)
	}
	for _, dev := range eligible {
		if targetDeviceID != "" && dev.DeviceID != targetDeviceID {
			continue
		}
		sent := e.pusher.PushToUser(appID, userID, dev.DeviceID, qos, pm)
		delivered = append(delivered, sent...)
	}
	return delivered
}

func (e *Engine) publishRemoteRevoke(ctx context.Context, appID, msgID int64, userID, reason string) {
	if e.router == nil || e.bus == nil || userID == "" {
		return
	}
	routes, err := e.router.GetUserRoutes(ctx, appID, userID)
	if err != nil {
		return
	}
	seenGWs := make(map[string]struct{})
	raw, err := json.Marshal(RevokeEnvelopePayload{Notice: protocol.RevokeNotice{MsgID: msgID, Reason: reason}})
	if err != nil {
		return
	}
	for _, rt := range routes {
		if rt.GatewayID == "" || rt.GatewayID == e.localGatewayID {
			continue
		}
		if _, dup := seenGWs[rt.GatewayID]; dup {
			continue
		}
		seenGWs[rt.GatewayID] = struct{}{}
		_ = e.bus.Publish(ctx, bus.GatewayLane(rt.GatewayID), bus.Envelope{
			Kind:      "revoke",
			AppID:     appID,
			MsgID:     msgID,
			UserID:    userID,
			GatewayID: rt.GatewayID,
			Payload:   raw,
		})
	}
}

func (e *Engine) enqueueVendorJob(ctx context.Context, lane bus.Lane, job VendorPushEnvelopePayload) bool {
	if e.bus == nil {
		return false
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return false
	}
	if err := e.bus.Publish(ctx, lane, bus.Envelope{
		Kind:     "vendor_push",
		AppID:    job.AppID,
		TaskID:   job.TaskID,
		MsgID:    job.MsgID,
		UserID:   job.UserID,
		DeviceID: job.DeviceID,
		Vendor:   job.Vendor,
		Payload:  raw,
	}); err != nil {
		slog.WarnContext(ctx, "enqueue vendor push job failed", "app_id", job.AppID, "msg_id", job.MsgID, "error", err)
		return false
	}
	return true
}

// RunDispatcherWorkers consumes vendor_push jobs from LaneRealtime and LaneBatch with bounded concurrency.
// It blocks until ctx is canceled.
func (e *Engine) RunDispatcherWorkers(ctx context.Context, concurrency int) {
	if e.bus == nil {
		return
	}
	if concurrency <= 0 {
		concurrency = 32
	}
	sem := make(chan struct{}, concurrency)

	handleEnv := func(c context.Context, env bus.Envelope) error {
		if env.Kind != "vendor_push" {
			return nil
		}
		var job VendorPushEnvelopePayload
		if err := json.Unmarshal(env.Payload, &job); err != nil {
			slog.WarnContext(c, "discard invalid vendor_push envelope", "id", env.ID, "error", err)
			return nil
		}
		select {
		case sem <- struct{}{}:
		case <-c.Done():
			return c.Err()
		}
		defer func() { <-sem }()

		app, _, creds, err := e.getEnabledAppCached(c, job.AppID)
		if err != nil || app.Status != 1 {
			return nil
		}
		dev := storage.Device{
			AppID:      job.AppID,
			DeviceID:   job.DeviceID,
			UserID:     job.UserID,
			Vendor:     job.Vendor,
			PushToken:  job.PushToken,
			WebPushSub: job.WebPushSub,
		}
		if ok := e.sendVendor(c, app, creds, dev, job.TaskID, job.MsgID, job.Title, job.Body, job.CollapseKey, job.DeepLink, job.ImageURL, job.TTLSec, job.Source, job.Extra); ok && job.MarkFallback {
			since := e.nowFunc().UTC().Add(-e.maxTTL)
			_ = e.store.MarkInboxFallbackDevice(c, job.AppID, job.MsgID, job.DeviceID, since)
		}
		return nil
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		_ = e.bus.Consume(ctx, bus.LaneRealtime, "neopush-dispatcher-rt", handleEnv)
	})
	wg.Go(func() {
		_ = e.bus.Consume(ctx, bus.LaneBatch, "neopush-dispatcher-batch", handleEnv)
	})
	wg.Wait()
}

func (e *Engine) isTaskCancelled(ctx context.Context, appID, taskID int64) bool {
	t, err := e.store.GetPushTask(ctx, appID, taskID)
	return err == nil && t.Status == storage.TaskCancelled
}

func (e *Engine) recordOnlineDispatched(ctx context.Context, appID, taskID, msgID int64, userID string, devices []string) {
	if e.analytics == nil {
		return
	}
	seen := make([]string, 0, len(devices))
	for _, devID := range devices {
		if slices.Contains(seen, devID) {
			continue
		}
		seen = append(seen, devID)
		_ = e.analytics.Record(ctx, analytics.Event{
			AppID: appID, TaskID: taskID, MsgID: msgID,
			UserID: userID, DeviceID: devID, Channel: "ws", EventType: analytics.EventDispatched,
		})
	}
}
