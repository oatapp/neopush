package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type appUserKey struct {
	appID  int64
	userID string
}

type appDeviceKey struct {
	appID    int64
	deviceID string
}

type appBizKey struct {
	appID    int64
	bizMsgID string
}

type templateKey struct {
	appID  int64
	code   string
	locale string
}

type topicKey struct {
	appID int64
	topic string
}

type tzRunKey struct {
	taskID   int64
	timezone string
}

type funnelKey struct {
	appID     int64
	taskID    int64
	eventType string
}

// MemoryStore is a thread-safe in-memory Store implementation for unit tests and zero-dependency development.
type MemoryStore struct {
	mu               sync.RWMutex
	tenantsByID      map[int64]Tenant
	tenantsBySlug    map[string]int64
	appsByID         map[int64]App
	appsByKey        map[string]int64
	devices          map[appDeviceKey]Device
	templates        map[templateKey]Template
	tasks            map[int64]PushTask
	tasksByBiz       map[appBizKey]int64
	tzRuns           map[tzRunKey]TaskTimezoneRun
	topics           map[topicKey]map[string]struct{}
	userSeq          map[appUserKey]int64
	inbox            map[appUserKey][]InboxMessage
	logs             []DeliveryLog
	nextLogID        int64
	funnelCounts     map[funnelKey]int64
	webhookDLQ       []WebhookDeadLetter
	nextDLQID        int64
	adminsByID       map[int64]AdminUser
	adminsByUsername map[string]int64
	tenantUsersByID  map[int64]TenantUser
	tenantUsersBySub map[tenantUserIssuerKey]int64
	tenantMembers    map[tenantMemberKey]TenantMembership
	auditLogs        []AuditLog
	nextAuditID      int64
}

// NewMemoryStore initializes an empty MemoryStore seeded with default tenant 1.
func NewMemoryStore() *MemoryStore {
	now := time.Now().UTC()
	defaultTenant := Tenant{
		TenantID:  1,
		Slug:      "default",
		Name:      "Default Tenant",
		Status:    1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return &MemoryStore{
		tenantsByID:      map[int64]Tenant{1: defaultTenant},
		tenantsBySlug:    map[string]int64{"default": 1},
		appsByID:         make(map[int64]App),
		appsByKey:        make(map[string]int64),
		devices:          make(map[appDeviceKey]Device),
		templates:        make(map[templateKey]Template),
		tasks:            make(map[int64]PushTask),
		tasksByBiz:       make(map[appBizKey]int64),
		tzRuns:           make(map[tzRunKey]TaskTimezoneRun),
		topics:           make(map[topicKey]map[string]struct{}),
		userSeq:          make(map[appUserKey]int64),
		inbox:            make(map[appUserKey][]InboxMessage),
		funnelCounts:     make(map[funnelKey]int64),
		adminsByID:       make(map[int64]AdminUser),
		adminsByUsername: make(map[string]int64),
		tenantUsersByID:  make(map[int64]TenantUser),
		tenantUsersBySub: make(map[tenantUserIssuerKey]int64),
		tenantMembers:    make(map[tenantMemberKey]TenantMembership),
	}
}

func cloneApp(a App) App {
	a.AppSecretEnc = cloneBytes(a.AppSecretEnc)
	a.AppSecretPrevEnc = cloneBytes(a.AppSecretPrevEnc)
	a.VendorConfigsEnc = cloneBytes(a.VendorConfigsEnc)
	a.WebhookSecretEnc = cloneBytes(a.WebhookSecretEnc)
	if a.AppSecretPrevExpiresAt != nil {
		ts := *a.AppSecretPrevExpiresAt
		a.AppSecretPrevExpiresAt = &ts
	}
	return a
}

func cloneTask(t PushTask) PushTask {
	t.TargetExpr = cloneBytes(t.TargetExpr)
	t.Payload = cloneBytes(t.Payload)
	if t.ScheduleAt != nil {
		ts := *t.ScheduleAt
		t.ScheduleAt = &ts
	}
	if t.LeaseUntil != nil {
		ts := *t.LeaseUntil
		t.LeaseUntil = &ts
	}
	return t
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

func cloneDevice(d Device) Device {
	d.WebPushSub = cloneBytes(d.WebPushSub)
	d.EnvMeta = cloneBytes(d.EnvMeta)
	d.Tags = slices.Clone(d.Tags)
	if d.DNDStartMin != nil {
		v := *d.DNDStartMin
		d.DNDStartMin = &v
	}
	if d.DNDEndMin != nil {
		v := *d.DNDEndMin
		d.DNDEndMin = &v
	}
	return d
}

func mergeEnvMetaJSON(existing, incoming json.RawMessage) json.RawMessage {
	if len(incoming) == 0 || string(incoming) == "{}" {
		if len(existing) == 0 {
			return json.RawMessage(`{}`)
		}
		return cloneBytes(existing)
	}
	base := make(map[string]string)
	if len(existing) > 0 {
		_ = json.Unmarshal(existing, &base)
	}
	var patch map[string]string
	if err := json.Unmarshal(incoming, &patch); err != nil {
		if len(existing) == 0 {
			return json.RawMessage(`{}`)
		}
		return cloneBytes(existing)
	}
	for k, v := range patch {
		base[k] = v
	}
	out, err := json.Marshal(base)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func normalizeEnvMetaJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`)
	}
	return raw
}

// CreateApp persists a new tenant application.
func (m *MemoryStore) CreateApp(_ context.Context, app App) (App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.appsByID[app.AppID]; exists {
		return App{}, fmt.Errorf("%w: duplicate app_id %d", ErrConflict, app.AppID)
	}
	if _, exists := m.appsByKey[app.AppKey]; exists {
		return App{}, fmt.Errorf("%w: duplicate app_key %q", ErrConflict, app.AppKey)
	}
	now := time.Now().UTC()
	if app.TenantID <= 0 {
		app.TenantID = 1
	}
	if app.QPSLimit <= 0 {
		app.QPSLimit = 5000
	}
	if app.Status == 0 {
		app.Status = 1
	}
	app.CreatedAt = now
	app.UpdatedAt = now
	stored := cloneApp(app)

	m.appsByID[app.AppID] = stored
	m.appsByKey[app.AppKey] = app.AppID
	return cloneApp(stored), nil
}

// GetAppByKey returns an enabled app matching appKey.
func (m *MemoryStore) GetAppByKey(_ context.Context, appKey string) (App, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	id, ok := m.appsByKey[appKey]
	if !ok {
		return App{}, ErrNotFound
	}
	app := m.appsByID[id]
	if app.Status != 1 {
		return App{}, ErrNotFound
	}
	return app, nil
}

// GetAppByID returns an app by appID.
func (m *MemoryStore) GetAppByID(_ context.Context, appID int64) (App, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	app, ok := m.appsByID[appID]
	if !ok {
		return App{}, ErrNotFound
	}
	return app, nil
}

// ListApps returns all registered applications ordered by AppID.
func (m *MemoryStore) ListApps(_ context.Context) ([]App, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]App, 0, len(m.appsByID))
	for _, a := range m.appsByID {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b App) int {
		if a.AppID < b.AppID {
			return -1
		}
		if a.AppID > b.AppID {
			return 1
		}
		return 0
	})
	return out, nil
}

// UpdateAppVendorConfigs replaces encrypted vendor credentials for appID.
func (m *MemoryStore) UpdateAppVendorConfigs(_ context.Context, appID int64, enc []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	app.VendorConfigsEnc = cloneBytes(enc)
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// UpdateAppSecret replaces the encrypted AppSecret for appID.
func (m *MemoryStore) UpdateAppSecret(_ context.Context, appID int64, enc []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	app.AppSecretEnc = cloneBytes(enc)
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// RegisterDevice atomically deactivates stale devices sharing the same active push token and upserts dev.
func (m *MemoryStore) RegisterDevice(_ context.Context, dev Device) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	if dev.Vendor == "" {
		dev.Vendor = "none"
	}
	if dev.Locale == "" {
		dev.Locale = "zh-CN"
	}
	if dev.Timezone == "" {
		dev.Timezone = "UTC"
	}

	// Deactivate any other active device holding the same (app_id, vendor, push_token).
	if dev.Vendor != "none" && dev.PushToken != "" {
		for k, existing := range m.devices {
			if k.appID == dev.AppID && k.deviceID != dev.DeviceID &&
				existing.Status == 1 && existing.Vendor == dev.Vendor && existing.PushToken == dev.PushToken {
				existing.Status = 0
				existing.PushToken = ""
				existing.UpdatedAt = now
				m.devices[k] = existing
			}
		}
	}

	dev.EnvMeta = normalizeEnvMetaJSON(dev.EnvMeta)
	key := appDeviceKey{appID: dev.AppID, deviceID: dev.DeviceID}
	if prev, ok := m.devices[key]; ok {
		if dev.UserID == "" {
			dev.UserID = prev.UserID
		}
		if dev.Vendor == "none" {
			dev.PushToken = ""
			dev.WebPushSub = nil
		} else {
			if dev.PushToken == "" {
				dev.PushToken = prev.PushToken
			}
			if len(dev.WebPushSub) == 0 {
				dev.WebPushSub = prev.WebPushSub
			}
		}
		if dev.AppVersion == "" {
			dev.AppVersion = prev.AppVersion
		}
		if dev.OSName == "" {
			dev.OSName = prev.OSName
		}
		if dev.OSVersion == "" {
			dev.OSVersion = prev.OSVersion
		}
		if dev.BrowserName == "" {
			dev.BrowserName = prev.BrowserName
		}
		if dev.BrowserVersion == "" {
			dev.BrowserVersion = prev.BrowserVersion
		}
		if dev.DeviceModel == "" {
			dev.DeviceModel = prev.DeviceModel
		}
		if dev.SDKVersion == "" {
			dev.SDKVersion = prev.SDKVersion
		}
		if dev.UserAgent == "" {
			dev.UserAgent = prev.UserAgent
		}
		dev.EnvMeta = mergeEnvMetaJSON(prev.EnvMeta, dev.EnvMeta)
		if dev.Tags == nil {
			dev.Tags = prev.Tags
		}
		dev.CreatedAt = prev.CreatedAt
	} else {
		dev.CreatedAt = now
	}
	dev.Status = 1
	dev.LastActiveAt = now
	dev.UpdatedAt = now
	stored := cloneDevice(dev)
	m.devices[key] = stored
	return cloneDevice(stored), nil
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func normalizeConnectedDevice(dev Device) (out Device, platformProvided, localeProvided, timezoneProvided bool) {
	out = dev
	switch out.Platform {
	case "web", "ios", "android":
		platformProvided = true
	default:
		out.Platform = "web"
	}
	out.Locale = truncateRunes(out.Locale, 16)
	if out.Locale != "" {
		localeProvided = true
	} else {
		out.Locale = "zh-CN"
	}
	out.Timezone = truncateRunes(out.Timezone, 64)
	if out.Timezone != "" {
		timezoneProvided = true
	} else {
		out.Timezone = "UTC"
	}
	out.AppVersion = truncateRunes(out.AppVersion, 32)
	out.OSName = truncateRunes(out.OSName, 32)
	out.OSVersion = truncateRunes(out.OSVersion, 32)
	out.BrowserName = truncateRunes(out.BrowserName, 32)
	out.BrowserVersion = truncateRunes(out.BrowserVersion, 32)
	out.DeviceModel = truncateRunes(out.DeviceModel, 64)
	out.SDKVersion = truncateRunes(out.SDKVersion, 32)
	out.UserAgent = truncateRunes(out.UserAgent, 512)
	out.EnvMeta = normalizeEnvMetaJSON(out.EnvMeta)
	return out, platformProvided, localeProvided, timezoneProvided
}

// UpsertConnectedDevice registers or touches a device discovered via an authenticated WebSocket connection
// without clobbering existing vendor push tokens, web_push_sub, tags, or DND preferences.
func (m *MemoryStore) UpsertConnectedDevice(ctx context.Context, dev Device) (Device, error) {
	return m.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{Device: dev})
}

// UpdateConnectedDevice upserts device metadata from an authenticated WebSocket session,
// optionally updating or clearing offline push tokens (with duplicate deactivation) and DND.
func (m *MemoryStore) UpdateConnectedDevice(_ context.Context, upd ConnectedDeviceUpdate) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	norm, platformProvided, localeProvided, timezoneProvided := normalizeConnectedDevice(upd.Device)
	vendorProvided := !upd.ClearPushToken && norm.Vendor != "" && norm.Vendor != "none"

	if vendorProvided && norm.PushToken != "" {
		for k, existing := range m.devices {
			if k.appID == norm.AppID && k.deviceID != norm.DeviceID &&
				existing.Status == 1 && existing.Vendor == norm.Vendor && existing.PushToken == norm.PushToken {
				existing.Status = 0
				existing.PushToken = ""
				existing.UpdatedAt = now
				m.devices[k] = existing
			}
		}
	}

	key := appDeviceKey{appID: norm.AppID, deviceID: norm.DeviceID}
	if prev, ok := m.devices[key]; ok {
		if norm.UserID != "" {
			prev.UserID = norm.UserID
		}
		if platformProvided {
			prev.Platform = norm.Platform
		}
		switch {
		case upd.ClearPushToken:
			prev.Vendor = "none"
			prev.PushToken = ""
			prev.WebPushSub = nil
		case vendorProvided:
			prev.Vendor = norm.Vendor
			prev.PushToken = norm.PushToken
			prev.WebPushSub = cloneBytes(norm.WebPushSub)
		case prev.Status == 0:
			prev.Vendor = "none"
			prev.PushToken = ""
			prev.WebPushSub = nil
		}
		if localeProvided {
			prev.Locale = norm.Locale
		}
		if timezoneProvided {
			prev.Timezone = norm.Timezone
		}
		if norm.AppVersion != "" {
			prev.AppVersion = norm.AppVersion
		}
		if norm.OSName != "" {
			prev.OSName = norm.OSName
		}
		if norm.OSVersion != "" {
			prev.OSVersion = norm.OSVersion
		}
		if norm.BrowserName != "" {
			prev.BrowserName = norm.BrowserName
		}
		if norm.BrowserVersion != "" {
			prev.BrowserVersion = norm.BrowserVersion
		}
		if norm.DeviceModel != "" {
			prev.DeviceModel = norm.DeviceModel
		}
		if norm.SDKVersion != "" {
			prev.SDKVersion = norm.SDKVersion
		}
		if norm.UserAgent != "" {
			prev.UserAgent = norm.UserAgent
		}
		prev.EnvMeta = mergeEnvMetaJSON(prev.EnvMeta, norm.EnvMeta)
		if upd.HasDND {
			prev.DNDStartMin = norm.DNDStartMin
			prev.DNDEndMin = norm.DNDEndMin
		}
		prev.Status = 1
		prev.LastActiveAt = now
		prev.UpdatedAt = now
		stored := cloneDevice(prev)
		m.devices[key] = stored
		return cloneDevice(stored), nil
	}

	vendor := "none"
	var pushToken string
	var webPushSub json.RawMessage
	if vendorProvided {
		vendor = norm.Vendor
		pushToken = norm.PushToken
		webPushSub = cloneBytes(norm.WebPushSub)
	}
	var dndStart, dndEnd *int16
	if upd.HasDND {
		dndStart = norm.DNDStartMin
		dndEnd = norm.DNDEndMin
	}

	created := Device{
		AppID:          norm.AppID,
		DeviceID:       norm.DeviceID,
		UserID:         norm.UserID,
		Platform:       norm.Platform,
		Vendor:         vendor,
		PushToken:      pushToken,
		WebPushSub:     webPushSub,
		Locale:         norm.Locale,
		Timezone:       norm.Timezone,
		AppVersion:     norm.AppVersion,
		OSName:         norm.OSName,
		OSVersion:      norm.OSVersion,
		BrowserName:    norm.BrowserName,
		BrowserVersion: norm.BrowserVersion,
		DeviceModel:    norm.DeviceModel,
		SDKVersion:     norm.SDKVersion,
		UserAgent:      norm.UserAgent,
		EnvMeta:        norm.EnvMeta,
		DNDStartMin:    dndStart,
		DNDEndMin:      dndEnd,
		Status:         1,
		LastActiveAt:   now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	stored := cloneDevice(created)
	m.devices[key] = stored
	return cloneDevice(stored), nil
}

func topDimCounts(m map[string]int64, limit int) []DimCount {
	if len(m) == 0 {
		return []DimCount{}
	}
	out := make([]DimCount, 0, len(m))
	for k, v := range m {
		out = append(out, DimCount{Name: k, Count: v})
	}
	slices.SortFunc(out, func(a, b DimCount) int {
		if a.Count != b.Count {
			if a.Count > b.Count {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// GetDeviceAnalytics returns top-20 active device breakdowns across environment and channel dimensions.
func (m *MemoryStore) GetDeviceAnalytics(_ context.Context, appID int64) (DeviceAnalytics, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var total int64
	byPlatform := make(map[string]int64)
	byOSName := make(map[string]int64)
	byOS := make(map[string]int64)
	byBrowser := make(map[string]int64)
	byVendor := make(map[string]int64)
	byAppVer := make(map[string]int64)
	bySDKVer := make(map[string]int64)
	byLocale := make(map[string]int64)
	byTimezone := make(map[string]int64)

	for _, dev := range m.devices {
		if dev.AppID != appID || dev.Status != 1 {
			continue
		}
		total++
		if dev.Platform != "" {
			byPlatform[dev.Platform]++
		}
		if dev.OSName != "" {
			byOSName[dev.OSName]++
			osFull := dev.OSName
			if dev.OSVersion != "" {
				osFull += " " + dev.OSVersion
			}
			byOS[osFull]++
		}
		if dev.BrowserName != "" {
			byBrowser[dev.BrowserName]++
		}
		if dev.Vendor != "" {
			byVendor[dev.Vendor]++
		}
		if dev.AppVersion != "" {
			byAppVer[dev.AppVersion]++
		}
		if dev.SDKVersion != "" {
			bySDKVer[dev.SDKVersion]++
		}
		if dev.Locale != "" {
			byLocale[dev.Locale]++
		}
		if dev.Timezone != "" {
			byTimezone[dev.Timezone]++
		}
	}

	const topN = 20
	return DeviceAnalytics{
		TotalActive: total,
		ByPlatform:  topDimCounts(byPlatform, topN),
		ByOSName:    topDimCounts(byOSName, topN),
		ByOS:        topDimCounts(byOS, topN),
		ByBrowser:   topDimCounts(byBrowser, topN),
		ByVendor:    topDimCounts(byVendor, topN),
		ByAppVer:    topDimCounts(byAppVer, topN),
		BySDKVer:    topDimCounts(bySDKVer, topN),
		ByLocale:    topDimCounts(byLocale, topN),
		ByTimezone:  topDimCounts(byTimezone, topN),
	}, nil
}

// BindDeviceUser explicitly binds a device to userID.
func (m *MemoryStore) BindDeviceUser(_ context.Context, appID int64, deviceID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := appDeviceKey{appID: appID, deviceID: deviceID}
	dev, ok := m.devices[key]
	if !ok {
		return ErrNotFound
	}
	dev.UserID = userID
	dev.LastActiveAt = time.Now().UTC()
	dev.UpdatedAt = dev.LastActiveAt
	m.devices[key] = dev
	return nil
}

// UnbindDeviceUser explicitly clears user_id on a device (e.g. on logout).
func (m *MemoryStore) UnbindDeviceUser(_ context.Context, appID int64, deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := appDeviceKey{appID: appID, deviceID: deviceID}
	dev, ok := m.devices[key]
	if !ok {
		return ErrNotFound
	}
	dev.UserID = ""
	dev.UpdatedAt = time.Now().UTC()
	m.devices[key] = dev
	return nil
}

// ClearDevicePushToken clears vendor token metadata for a device.
func (m *MemoryStore) ClearDevicePushToken(_ context.Context, appID int64, deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := appDeviceKey{appID: appID, deviceID: deviceID}
	dev, ok := m.devices[key]
	if !ok {
		return ErrNotFound
	}
	dev.Vendor = "none"
	dev.PushToken = ""
	dev.WebPushSub = nil
	dev.UpdatedAt = time.Now().UTC()
	m.devices[key] = dev
	return nil
}

// DeleteDevice permanently removes a device record.
func (m *MemoryStore) DeleteDevice(_ context.Context, appID int64, deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.devices, appDeviceKey{appID: appID, deviceID: deviceID})
	return nil
}

// DeleteUserData permanently removes all devices, inbox messages, sequence cursor, and topic subscriptions for a user.
func (m *MemoryStore) DeleteUserData(_ context.Context, appID int64, userID string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, dev := range m.devices {
		if k.appID == appID && dev.UserID == userID {
			delete(m.devices, k)
		}
	}
	uk := appUserKey{appID: appID, userID: userID}
	delete(m.inbox, uk)
	delete(m.userSeq, uk)
	for tk, users := range m.topics {
		if tk.appID == appID {
			delete(users, userID)
		}
	}
	return nil
}

// GetDevice fetches a device by (appID, deviceID).
func (m *MemoryStore) GetDevice(_ context.Context, appID int64, deviceID string) (Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	dev, ok := m.devices[appDeviceKey{appID: appID, deviceID: deviceID}]
	if !ok {
		return Device{}, ErrNotFound
	}
	return cloneDevice(dev), nil
}

// ListActiveDevicesByUser returns active devices bound to userID.
func (m *MemoryStore) ListActiveDevicesByUser(_ context.Context, appID int64, userID string) ([]Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []Device
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.UserID == userID && dev.Status == 1 {
			out = append(out, cloneDevice(dev))
		}
	}
	sortDevicesByID(out)
	return out, nil
}

// ListActiveDevicesByUsers returns active devices bound to any user in userIDs.
func (m *MemoryStore) ListActiveDevicesByUsers(_ context.Context, appID int64, userIDs []string) ([]Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	set := make(map[string]struct{}, len(userIDs))
	for _, u := range userIDs {
		set[u] = struct{}{}
	}
	var out []Device
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.Status == 1 {
			if _, ok := set[dev.UserID]; ok {
				out = append(out, cloneDevice(dev))
			}
		}
	}
	sortDevicesByID(out)
	return out, nil
}

// ListActiveDevicesByApp returns a keyset-paginated slice of active devices in appID.
func (m *MemoryStore) ListActiveDevicesByApp(_ context.Context, appID int64, lastDeviceID string, limit int) ([]Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []Device
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.Status == 1 && dev.DeviceID > lastDeviceID {
			out = append(out, cloneDevice(dev))
		}
	}
	sortDevicesByID(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkDeviceTokenInvalid marks any active device holding (appID, vendor, token) as invalid.
func (m *MemoryStore) MarkDeviceTokenInvalid(_ context.Context, appID int64, vendor, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	for k, dev := range m.devices {
		if k.appID == appID && dev.Vendor == vendor && dev.PushToken == token && dev.Status == 1 {
			dev.Status = 0
			dev.UpdatedAt = now
			m.devices[k] = dev
		}
	}
	return nil
}

// UpdateDeviceTags replaces the tags slice on a device.
func (m *MemoryStore) UpdateDeviceTags(_ context.Context, appID int64, deviceID string, tags []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := appDeviceKey{appID: appID, deviceID: deviceID}
	dev, ok := m.devices[k]
	if !ok {
		return ErrNotFound
	}
	dev.Tags = slices.Clone(tags)
	dev.UpdatedAt = time.Now().UTC()
	m.devices[k] = dev
	return nil
}

// ListActiveDevicesByTagFilter evaluates structured all/any/not tag filters with keyset pagination.
func (m *MemoryStore) ListActiveDevicesByTagFilter(_ context.Context, appID int64, filter TagFilter, lastDeviceID string, limit int) ([]Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []Device
	for _, dev := range m.devices {
		if dev.AppID != appID || dev.Status != 1 || dev.DeviceID <= lastDeviceID {
			continue
		}
		if matchesTagFilter(dev.Tags, filter) {
			out = append(out, cloneDevice(dev))
		}
	}
	sortDevicesByID(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListActiveDevicesByTimezone returns keyset-paginated active devices in a specific IANA timezone.
func (m *MemoryStore) ListActiveDevicesByTimezone(_ context.Context, appID int64, timezone, lastDeviceID string, limit int) ([]Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []Device
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.Status == 1 && dev.Timezone == timezone && dev.DeviceID > lastDeviceID {
			out = append(out, cloneDevice(dev))
		}
	}
	sortDevicesByID(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListDistinctActiveTimezones returns sorted distinct timezones among active devices for appID.
func (m *MemoryStore) ListDistinctActiveTimezones(_ context.Context, appID int64) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	seen := make(map[string]struct{})
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.Status == 1 {
			seen[dev.Timezone] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for tz := range seen {
		out = append(out, tz)
	}
	slices.Sort(out)
	return out, nil
}

// UpsertTemplate creates or updates a localized template, incrementing its version on update.
func (m *MemoryStore) UpsertTemplate(_ context.Context, tpl Template) (Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	if tpl.Locale == "" {
		tpl.Locale = "zh-CN"
	}
	if len(tpl.ExtraTpl) == 0 {
		tpl.ExtraTpl = json.RawMessage(`{}`)
	}
	k := templateKey{appID: tpl.AppID, code: tpl.TemplateCode, locale: tpl.Locale}
	if prev, ok := m.templates[k]; ok {
		tpl.Version = prev.Version + 1
		tpl.CreatedAt = prev.CreatedAt
	} else {
		tpl.Version = 1
		tpl.CreatedAt = now
	}
	tpl.UpdatedAt = now
	tpl.ExtraTpl = cloneBytes(tpl.ExtraTpl)
	m.templates[k] = tpl
	return tpl, nil
}

// GetTemplate fetches a localized template.
func (m *MemoryStore) GetTemplate(_ context.Context, appID int64, code, locale string) (Template, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	tpl, ok := m.templates[templateKey{appID: appID, code: code, locale: locale}]
	if !ok {
		return Template{}, ErrNotFound
	}
	return tpl, nil
}

// CreatePushTask stores a push task while enforcing unique (app_id, biz_msg_id) when biz_msg_id is non-empty.
func (m *MemoryStore) CreatePushTask(_ context.Context, task PushTask) (PushTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if task.BizMsgID != "" {
		bk := appBizKey{appID: task.AppID, bizMsgID: task.BizMsgID}
		if _, dup := m.tasksByBiz[bk]; dup {
			return PushTask{}, fmt.Errorf("%w: duplicate biz_msg_id %q", ErrConflict, task.BizMsgID)
		}
		m.tasksByBiz[bk] = task.TaskID
	}
	now := time.Now().UTC()
	if task.TTLSec <= 0 {
		task.TTLSec = 86400
	}
	if task.Source == 0 {
		task.Source = TaskSourceAPI
	}
	task.CreatedAt = now
	task.UpdatedAt = now
	task.TargetExpr = cloneBytes(task.TargetExpr)
	task.Payload = cloneBytes(task.Payload)
	m.tasks[task.TaskID] = task
	return task, nil
}

// GetPushTask fetches a push task by (appID, taskID).
func (m *MemoryStore) GetPushTask(_ context.Context, appID, taskID int64) (PushTask, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	task, ok := m.tasks[taskID]
	if !ok || task.AppID != appID {
		return PushTask{}, ErrNotFound
	}
	return task, nil
}

// ListPushTasks returns recent push tasks for appID sorted newest-first.
func (m *MemoryStore) ListPushTasks(_ context.Context, appID int64, limit int) ([]PushTask, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []PushTask
	for _, t := range m.tasks {
		if t.AppID == appID {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b PushTask) int {
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return 1
		}
		return 0
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ClaimDueScheduledTasks atomically transitions due non-timezone scheduled tasks from Pending to Running.
func (m *MemoryStore) ClaimDueScheduledTasks(_ context.Context, now time.Time, limit int) ([]PushTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var due []PushTask
	for _, t := range m.tasks {
		if t.Status == TaskPending && !t.RespectTimezone && t.ScheduleAt != nil && !t.ScheduleAt.After(now) {
			due = append(due, t)
		}
	}
	slices.SortFunc(due, func(a, b PushTask) int {
		return a.ScheduleAt.Compare(*b.ScheduleAt)
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	ts := time.Now().UTC()
	for i := range due {
		due[i].Status = TaskRunning
		due[i].UpdatedAt = ts
		m.tasks[due[i].TaskID] = due[i]
	}
	return due, nil
}

// UpdatePushTaskStatusCAS transitions taskID from expected to next if its current status matches expected.
func (m *MemoryStore) UpdatePushTaskStatusCAS(_ context.Context, taskID int64, expected, next TaskStatus) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok || t.Status != expected {
		return false, nil
	}
	t.Status = next
	t.UpdatedAt = time.Now().UTC()
	m.tasks[taskID] = t
	return true, nil
}

// CreateTaskTimezoneRun records a per-timezone slice for a scheduled task (idempotent).
func (m *MemoryStore) CreateTaskTimezoneRun(_ context.Context, run TaskTimezoneRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := tzRunKey{taskID: run.TaskID, timezone: run.Timezone}
	if _, exists := m.tzRuns[k]; exists {
		return nil
	}
	now := time.Now().UTC()
	run.Status = TZRunPending
	run.CreatedAt = now
	run.UpdatedAt = now
	m.tzRuns[k] = run
	return nil
}

// ClaimDueTimezoneRuns atomically claims due timezone slices from Pending to Running.
func (m *MemoryStore) ClaimDueTimezoneRuns(_ context.Context, now time.Time, limit int) ([]TaskTimezoneRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var due []TaskTimezoneRun
	for _, r := range m.tzRuns {
		if r.Status == TZRunPending && !r.FireAt.After(now) {
			due = append(due, r)
		}
	}
	slices.SortFunc(due, func(a, b TaskTimezoneRun) int {
		return a.FireAt.Compare(b.FireAt)
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	ts := time.Now().UTC()
	for i := range due {
		due[i].Status = TZRunRunning
		due[i].UpdatedAt = ts
		m.tzRuns[tzRunKey{taskID: due[i].TaskID, timezone: due[i].Timezone}] = due[i]
	}
	return due, nil
}

// UpdateTaskTimezoneRunStatusCAS transitions a timezone run status with CAS semantics.
func (m *MemoryStore) UpdateTaskTimezoneRunStatusCAS(_ context.Context, taskID int64, tz string, expected, next TimezoneRunStatus) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := tzRunKey{taskID: taskID, timezone: tz}
	r, ok := m.tzRuns[k]
	if !ok || r.Status != expected {
		return false, nil
	}
	r.Status = next
	r.UpdatedAt = time.Now().UTC()
	m.tzRuns[k] = r
	return true, nil
}

// CountRemainingTimezoneRuns counts pending or running timezone slices for taskID.
func (m *MemoryStore) CountRemainingTimezoneRuns(_ context.Context, taskID int64) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var n int64
	for _, r := range m.tzRuns {
		if r.TaskID == taskID && (r.Status == TZRunPending || r.Status == TZRunRunning) {
			n++
		}
	}
	return n, nil
}

// NextUserInboxSeq atomically increments and returns the authoritative inbox_seq for (appID, userID).
func (m *MemoryStore) NextUserInboxSeq(_ context.Context, appID int64, userID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := appUserKey{appID: appID, userID: userID}
	m.userSeq[k]++
	return m.userSeq[k], nil
}

// GetUserLatestInboxSeq returns the latest authoritative inbox_seq for (appID, userID).
func (m *MemoryStore) GetUserLatestInboxSeq(_ context.Context, appID int64, userID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.userSeq[appUserKey{appID: appID, userID: userID}], nil
}

// InsertInboxMessage appends a QoS 1 message into user_inbox.
func (m *MemoryStore) InsertInboxMessage(_ context.Context, msg InboxMessage) (InboxMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	msg.Payload = cloneBytes(msg.Payload)
	msg.FallbackDevices = slices.Clone(msg.FallbackDevices)
	k := appUserKey{appID: msg.AppID, userID: msg.UserID}
	m.inbox[k] = append(m.inbox[k], msg)
	return msg, nil
}

// SyncUserInbox returns non-revoked, non-expired messages after afterSeq visible to deviceID.
func (m *MemoryStore) SyncUserInbox(_ context.Context, appID int64, userID string, afterSeq int64, since time.Time, deviceID string, limit int) ([]InboxMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now().UTC()
	msgs := m.inbox[appUserKey{appID: appID, userID: userID}]
	var out []InboxMessage
	for _, msg := range msgs {
		if msg.InboxSeq <= afterSeq || msg.CreatedAt.Before(since) || msg.Revoked || !msg.ExpireAt.After(now) {
			continue
		}
		if msg.TargetDeviceID != "" && msg.TargetDeviceID != deviceID {
			continue
		}
		if slices.Contains(msg.FallbackDevices, deviceID) {
			continue
		}
		cp := msg
		cp.Payload = cloneBytes(msg.Payload)
		cp.FallbackDevices = slices.Clone(msg.FallbackDevices)
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b InboxMessage) int {
		if a.InboxSeq < b.InboxSeq {
			return -1
		}
		if a.InboxSeq > b.InboxSeq {
			return 1
		}
		return 0
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkInboxFallbackDevice records deviceID on the inbox message to suppress duplicate SYNC delivery.
func (m *MemoryStore) MarkInboxFallbackDevice(_ context.Context, appID, msgID int64, deviceID string, since time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, msgs := range m.inbox {
		if k.appID != appID {
			continue
		}
		for i := range msgs {
			if msgs[i].MsgID == msgID && !msgs[i].CreatedAt.Before(since) {
				if !slices.Contains(msgs[i].FallbackDevices, deviceID) {
					msgs[i].FallbackDevices = append(msgs[i].FallbackDevices, deviceID)
				}
			}
		}
		m.inbox[k] = msgs
	}
	return nil
}

// RevokeInboxMessage marks matching messages as revoked.
func (m *MemoryStore) RevokeInboxMessage(_ context.Context, appID, msgID int64, since time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, msgs := range m.inbox {
		if k.appID != appID {
			continue
		}
		for i := range msgs {
			if msgs[i].MsgID == msgID && !msgs[i].CreatedAt.Before(since) {
				msgs[i].Revoked = true
			}
		}
		m.inbox[k] = msgs
	}
	return nil
}

// SubscribeTopic subscribes userID to topic under appID.
func (m *MemoryStore) SubscribeTopic(_ context.Context, appID int64, topic, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tk := topicKey{appID: appID, topic: topic}
	if m.topics[tk] == nil {
		m.topics[tk] = make(map[string]struct{})
	}
	m.topics[tk][userID] = struct{}{}
	return nil
}

// UnsubscribeTopic removes userID from topic under appID.
func (m *MemoryStore) UnsubscribeTopic(_ context.Context, appID int64, topic, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tk := topicKey{appID: appID, topic: topic}
	delete(m.topics[tk], userID)
	return nil
}

// ListUserTopics returns all topics subscribed by userID under appID.
func (m *MemoryStore) ListUserTopics(_ context.Context, appID int64, userID string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []string
	for tk, users := range m.topics {
		if tk.appID == appID {
			if _, ok := users[userID]; ok {
				out = append(out, tk.topic)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// ListTopicUsers returns keyset-paginated userIDs subscribed to topic.
func (m *MemoryStore) ListTopicUsers(_ context.Context, appID int64, topic, lastUserID string, limit int) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	users := m.topics[topicKey{appID: appID, topic: topic}]
	var out []string
	for u := range users {
		if u > lastUserID {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// InsertDeliveryLog appends a delivery event record.
func (m *MemoryStore) InsertDeliveryLog(_ context.Context, log DeliveryLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.nextLogID++
	log.ID = m.nextLogID
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	m.logs = append(m.logs, log)
	return nil
}

// ListMessageTrace returns all delivery events for msgID since the given timestamp.
func (m *MemoryStore) ListMessageTrace(_ context.Context, appID, msgID int64, since time.Time) ([]DeliveryLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []DeliveryLog
	for _, l := range m.logs {
		if l.AppID == appID && l.MsgID == msgID && !l.CreatedAt.Before(since) {
			out = append(out, l)
		}
	}
	return out, nil
}

// AddTaskFunnelCount increments the task rollup counter for eventType.
func (m *MemoryStore) AddTaskFunnelCount(_ context.Context, appID, taskID int64, eventType string, delta int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := funnelKey{appID: appID, taskID: taskID, eventType: eventType}
	m.funnelCounts[k] += delta
	return nil
}

// GetTaskFunnelStats returns all funnel event counts for (appID, taskID).
func (m *MemoryStore) GetTaskFunnelStats(_ context.Context, appID, taskID int64) (map[string]int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make(map[string]int64)
	for k, total := range m.funnelCounts {
		if k.appID == appID && k.taskID == taskID {
			out[k.eventType] = total
		}
	}
	return out, nil
}

// EnsurePartitionsAhead is a no-op for MemoryStore.
func (m *MemoryStore) EnsurePartitionsAhead(_ context.Context, _ int) error { return nil }

// DropExpiredPartitions is a no-op for MemoryStore.
func (m *MemoryStore) DropExpiredPartitions(_ context.Context, _ int) (int, error) { return 0, nil }

// CheckDefaultPartitionsNonEmpty reports clean partition health for MemoryStore.
func (m *MemoryStore) CheckDefaultPartitionsNonEmpty(_ context.Context) (PartitionHealth, error) {
	return PartitionHealth{}, nil
}

func sortDevicesByID(devs []Device) {
	slices.SortFunc(devs, func(a, b Device) int {
		if a.DeviceID < b.DeviceID {
			return -1
		}
		if a.DeviceID > b.DeviceID {
			return 1
		}
		return 0
	})
}

func matchesTagFilter(tags []string, f TagFilter) bool {
	for _, req := range f.All {
		if !slices.Contains(tags, req) {
			return false
		}
	}
	if len(f.Any) > 0 {
		matchedAny := false
		for _, cand := range f.Any {
			if slices.Contains(tags, cand) {
				matchedAny = true
				break
			}
		}
		if !matchedAny {
			return false
		}
	}
	for _, excl := range f.Not {
		if slices.Contains(tags, excl) {
			return false
		}
	}
	return true
}
