// Package storage defines persistence models and repository implementations (in-memory and PostgreSQL).
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	// ErrNotFound indicates the requested entity does not exist.
	ErrNotFound = errors.New("storage: not found")
	// ErrConflict indicates a unique constraint violation (e.g., duplicate app_key or biz_msg_id).
	ErrConflict = errors.New("storage: conflict")
)

// Tenant represents an organization that owns one or more push Applications (1:N).
type Tenant struct {
	TenantID     int64
	Slug         string
	Name         string
	SSOConfigEnc []byte
	Status       int16 // 1: active, 0: suspended
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// App represents a multi-tenant push application and its encrypted credentials.
type App struct {
	AppID                  int64
	TenantID               int64
	AppKey                 string
	AppSecretEnc           []byte
	AppSecretPrevEnc       []byte
	AppSecretPrevExpiresAt *time.Time
	Name                   string
	VendorConfigsEnc       []byte
	WebhookURL             string
	WebhookSecretEnc       []byte
	QPSLimit               int
	DailyUserCap           int
	Status                 int16
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// Device represents a registered client endpoint on Web, iOS, or Android.
type Device struct {
	AppID          int64
	DeviceID       string
	UserID         string // Empty string represents SQL NULL (anonymous device).
	Platform       string // web | ios | android
	Vendor         string // none | webpush | apns | fcm | hms | xiaomi | ...
	PushToken      string
	WebPushSub     json.RawMessage
	Tags           []string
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
	EnvMeta        json.RawMessage
	DNDStartMin    *int16
	DNDEndMin      *int16
	Status         int16 // 1: active, 0: invalid token
	LastActiveAt   time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ConnectedDeviceUpdate describes an authenticated WebSocket device upsert/update.
// Empty optional fields preserve existing stored values.
type ConnectedDeviceUpdate struct {
	Device         Device
	ClearPushToken bool
	HasDND         bool
}

// DimCount holds a single dimension value and count in DeviceAnalytics.
type DimCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// DeviceAnalytics aggregates active device breakdowns across environment and channel dimensions.
type DeviceAnalytics struct {
	TotalActive int64      `json:"total_active"`
	ByPlatform  []DimCount `json:"by_platform"`
	ByOSName    []DimCount `json:"by_os_name"`
	ByOS        []DimCount `json:"by_os"`
	ByBrowser   []DimCount `json:"by_browser"`
	ByVendor    []DimCount `json:"by_vendor"`
	ByAppVer    []DimCount `json:"by_app_version"`
	BySDKVer    []DimCount `json:"by_sdk_version"`
	ByLocale    []DimCount `json:"by_locale"`
	ByTimezone  []DimCount `json:"by_timezone"`
}

// TagFilter expresses structured tag targeting (AND / OR / NOT).
type TagFilter struct {
	All []string `json:"all,omitempty"`
	Any []string `json:"any,omitempty"`
	Not []string `json:"not,omitempty"`
}

// Template represents a localized message template.
type Template struct {
	AppID        int64
	TemplateCode string
	Locale       string
	TitleTpl     string
	BodyTpl      string
	ExtraTpl     json.RawMessage
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// TaskStatus represents push_tasks.status values.
type TaskStatus int16

const (
	TaskPending   TaskStatus = 0
	TaskRunning   TaskStatus = 1
	TaskCompleted TaskStatus = 2
	TaskCancelled TaskStatus = 3
	TaskFailed    TaskStatus = 4
)

// TaskSource represents the server-assigned origin scenario of a push task (push_tasks.source).
type TaskSource int16

const (
	TaskSourceAPI    TaskSource = 1 // S2S REST API call request
	TaskSourceWeb    TaskSource = 2 // Web management backend (Portal / Console)
	TaskSourceSystem TaskSource = 3 // System-generated push task
)

// Valid reports whether s is a defined TaskSource value.
func (s TaskSource) Valid() bool {
	return s == TaskSourceAPI || s == TaskSourceWeb || s == TaskSourceSystem
}

// String returns the readable label for s ("api", "web", "system"), or "" if unknown.
func (s TaskSource) String() string {
	switch s {
	case TaskSourceAPI:
		return "api"
	case TaskSourceWeb:
		return "web"
	case TaskSourceSystem:
		return "system"
	default:
		return ""
	}
}

// PushTask represents a push job metadata record.
type PushTask struct {
	TaskID          int64
	AppID           int64
	BizMsgID        string
	TargetType      string // user | device | topic | tag | broadcast
	TargetExpr      json.RawMessage
	Source          TaskSource // 1:api 2:web 3:system
	TemplateCode    string
	Payload         json.RawMessage
	QoS             int16
	CollapseKey     string
	TTLSec          int
	ScheduleAt      *time.Time
	RespectTimezone bool
	RateLimitQPS    int
	Status          TaskStatus
	ClaimedBy       string
	LeaseUntil      *time.Time
	CursorLastID    string
	ActorID         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// TimezoneRunStatus represents push_task_timezone_runs.status values.
type TimezoneRunStatus int16

const (
	TZRunPending   TimezoneRunStatus = 0
	TZRunRunning   TimezoneRunStatus = 1
	TZRunCompleted TimezoneRunStatus = 2
	TZRunFailed    TimezoneRunStatus = 3
)

// TaskTimezoneRun tracks a single timezone slice for a respect_timezone scheduled task.
type TaskTimezoneRun struct {
	TaskID       int64
	AppID        int64
	Timezone     string
	FireAt       time.Time
	Status       TimezoneRunStatus
	ClaimedBy    string
	LeaseUntil   *time.Time
	CursorLastID string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// InboxMessage represents a persisted QoS 1 message in user_inbox.
type InboxMessage struct {
	AppID           int64
	UserID          string
	InboxSeq        int64
	MsgID           int64
	TaskID          int64
	TargetDeviceID  string // Empty string represents all user devices.
	CollapseKey     string
	Payload         []byte // Encoded protocol.PushMessage bytes.
	FallbackDevices []string
	Revoked         bool
	ExpireAt        time.Time
	CreatedAt       time.Time
}

// DeliveryLog represents a single delivery funnel or diagnostic event in delivery_logs.
type DeliveryLog struct {
	ID        int64
	AppID     int64
	TaskID    int64
	MsgID     int64
	UserID    string
	DeviceID  string
	Channel   string
	EventType string // accepted | dispatched | delivered | displayed | clicked | failed | revoked
	ErrorCode string
	ErrorMsg  string
	LatencyMS int
	CreatedAt time.Time
}

// WebhookDeadLetter represents a persisted failed webhook delivery after retries are exhausted.
type WebhookDeadLetter struct {
	ID        int64
	AppID     int64
	TaskID    int64
	MsgID     int64
	URL       string
	Payload   json.RawMessage
	LastError string
	FailedAt  time.Time
}

// AdminUser represents an isolated platform administrator identity for Admin Dashboard login.
type AdminUser struct {
	AdminID       int64
	Username      string
	Email         string
	PasswordHash  string
	TOTPSecretEnc []byte
	Status        int16
	LastLoginAt   *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// TenantUser represents a human user signing into the Tenant Portal via OIDC SSO.
type TenantUser struct {
	UserID     int64
	IdPIssuer  string
	IdPSubject string
	Email      string
	Name       string
	Status     int16
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TenantMembership binds a TenantUser to a Tenant with a role (owner | operator | viewer).
type TenantMembership struct {
	TenantID  int64
	UserID    int64
	Role      string
	CreatedAt time.Time
}

// AuditLog records control-plane administrative and tenant-portal mutations.
type AuditLog struct {
	ID        int64
	ActorType string // admin | tenant_user
	ActorID   int64
	ActorIP   string
	Action    string
	TenantID  int64
	AppID     int64
	Target    string
	Diff      json.RawMessage
	CreatedAt time.Time
}

// PartitionHealth reports whether any partitioned table has rows in its DEFAULT partition.
type PartitionHealth struct {
	InboxDefaultNonEmpty     bool `json:"inbox_default_non_empty"`
	LogsDefaultNonEmpty      bool `json:"logs_default_non_empty"`
	AuditLogsDefaultNonEmpty bool `json:"audit_logs_default_non_empty,omitempty"`
}

// Store defines the persistence contract shared by MemoryStore and PostgresStore.
type Store interface {
	// Health
	Ping(ctx context.Context) error

	// Tenants
	CreateTenant(ctx context.Context, tenant Tenant) (Tenant, error)
	GetTenant(ctx context.Context, tenantID int64) (Tenant, error)
	GetTenantBySlug(ctx context.Context, slug string) (Tenant, error)
	ListTenants(ctx context.Context) ([]Tenant, error)
	ListTenantsPage(ctx context.Context, filter TenantListFilter, cursor string, limit int) (TenantPage, error)
	CountTenants(ctx context.Context) (int64, error)
	UpdateTenant(ctx context.Context, tenant Tenant) error

	// Apps
	CreateApp(ctx context.Context, app App) (App, error)
	GetAppByKey(ctx context.Context, appKey string) (App, error)
	GetAppByID(ctx context.Context, appID int64) (App, error)
	ListApps(ctx context.Context) ([]App, error)
	ListAppsByTenant(ctx context.Context, tenantID int64) ([]App, error)
	ListAppsPage(ctx context.Context, filter AppListFilter, cursor string, limit int) (AppPage, error)
	CountApps(ctx context.Context) (int64, error)
	UpdateAppVendorConfigs(ctx context.Context, appID int64, enc []byte) error
	UpdateAppSecret(ctx context.Context, appID int64, enc []byte) error
	RotateAppSecret(ctx context.Context, appID int64, newEnc, prevEnc []byte, prevExpiresAt time.Time) error
	UpdateAppStatus(ctx context.Context, appID int64, status int16) error
	UpdateAppQuotas(ctx context.Context, appID int64, qpsLimit, dailyUserCap int) error
	UpdateAppWebhook(ctx context.Context, appID int64, webhookURL string, webhookSecretEnc []byte) error

	// Devices
	RegisterDevice(ctx context.Context, dev Device) (Device, error)
	UpsertConnectedDevice(ctx context.Context, dev Device) (Device, error)
	UpdateConnectedDevice(ctx context.Context, upd ConnectedDeviceUpdate) (Device, error)
	GetDeviceAnalytics(ctx context.Context, appID int64) (DeviceAnalytics, error)
	BindDeviceUser(ctx context.Context, appID int64, deviceID, userID string) error
	UnbindDeviceUser(ctx context.Context, appID int64, deviceID string) error
	ClearDevicePushToken(ctx context.Context, appID int64, deviceID string) error
	DeleteDevice(ctx context.Context, appID int64, deviceID string) error
	DeleteUserData(ctx context.Context, appID int64, userID string, since time.Time) error
	GetDevice(ctx context.Context, appID int64, deviceID string) (Device, error)
	ListActiveDevicesByUser(ctx context.Context, appID int64, userID string) ([]Device, error)
	ListActiveDevicesByUsers(ctx context.Context, appID int64, userIDs []string) ([]Device, error)
	ListActiveDevicesByApp(ctx context.Context, appID int64, lastDeviceID string, limit int) ([]Device, error)
	ListDevicesPage(ctx context.Context, appID int64, filter DeviceListFilter, cursor string, limit int) (DevicePage, error)
	CountActiveDevicesByApp(ctx context.Context, appID int64) (int64, error)
	MarkDeviceTokenInvalid(ctx context.Context, appID int64, vendor, token string) error
	UpdateDeviceTags(ctx context.Context, appID int64, deviceID string, tags []string) error
	ListActiveDevicesByTagFilter(ctx context.Context, appID int64, filter TagFilter, lastDeviceID string, limit int) ([]Device, error)
	ListActiveDevicesByTimezone(ctx context.Context, appID int64, timezone, lastDeviceID string, limit int) ([]Device, error)
	ListDistinctActiveTimezones(ctx context.Context, appID int64) ([]string, error)

	// Templates
	UpsertTemplate(ctx context.Context, tpl Template) (Template, error)
	GetTemplate(ctx context.Context, appID int64, code, locale string) (Template, error)

	// Push tasks & timezone runs
	CreatePushTask(ctx context.Context, task PushTask) (PushTask, error)
	GetPushTask(ctx context.Context, appID, taskID int64) (PushTask, error)
	ListPushTasks(ctx context.Context, appID int64, limit int) ([]PushTask, error)
	ListPushTasksPage(ctx context.Context, appID int64, filter TaskListFilter, cursor string, limit int) (TaskPage, error)
	CountPushTasksByApp(ctx context.Context, appID int64) (int64, error)
	ClaimDueScheduledTasks(ctx context.Context, now time.Time, limit int) ([]PushTask, error)
	ClaimDueScheduledTasksWithLease(ctx context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]PushTask, error)
	ReapExpiredTaskLeases(ctx context.Context, now time.Time) (int, error)
	UpdateTaskCursor(ctx context.Context, taskID int64, cursor string, leaseUntil time.Time) error
	CancelPushTask(ctx context.Context, appID, taskID int64) (bool, error)
	UpdatePushTaskStatusCAS(ctx context.Context, taskID int64, expected, next TaskStatus) (bool, error)
	CreateTaskTimezoneRun(ctx context.Context, run TaskTimezoneRun) error
	ClaimDueTimezoneRuns(ctx context.Context, now time.Time, limit int) ([]TaskTimezoneRun, error)
	ClaimDueTimezoneRunsWithLease(ctx context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]TaskTimezoneRun, error)
	UpdateTimezoneRunCursor(ctx context.Context, taskID int64, tz, cursor string, leaseUntil time.Time) error
	UpdateTaskTimezoneRunStatusCAS(ctx context.Context, taskID int64, tz string, expected, next TimezoneRunStatus) (bool, error)
	CountRemainingTimezoneRuns(ctx context.Context, taskID int64) (int64, error)

	// User sequence, inbox & topics
	NextUserInboxSeq(ctx context.Context, appID int64, userID string) (int64, error)
	GetUserLatestInboxSeq(ctx context.Context, appID int64, userID string) (int64, error)
	InsertInboxMessage(ctx context.Context, msg InboxMessage) (InboxMessage, error)
	SyncUserInbox(ctx context.Context, appID int64, userID string, afterSeq int64, since time.Time, deviceID string, limit int) ([]InboxMessage, error)
	MarkInboxFallbackDevice(ctx context.Context, appID, msgID int64, deviceID string, since time.Time) error
	RevokeInboxMessage(ctx context.Context, appID, msgID int64, since time.Time) error
	SubscribeTopic(ctx context.Context, appID int64, topic, userID string) error
	UnsubscribeTopic(ctx context.Context, appID int64, topic, userID string) error
	ListUserTopics(ctx context.Context, appID int64, userID string) ([]string, error)
	ListTopicUsers(ctx context.Context, appID int64, topic, lastUserID string, limit int) ([]string, error)

	// Analytics, DLQ & partition maintenance
	InsertDeliveryLog(ctx context.Context, log DeliveryLog) error
	BatchInsertDeliveryLogs(ctx context.Context, logs []DeliveryLog) error
	ListMessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]DeliveryLog, error)
	ListMessageTracePage(ctx context.Context, appID, msgID int64, since time.Time, cursor string, limit int) (MessageTracePage, error)
	AddTaskFunnelCount(ctx context.Context, appID, taskID int64, eventType string, delta int64) error
	GetTaskFunnelStats(ctx context.Context, appID, taskID int64) (map[string]int64, error)
	GetTasksFunnelStats(ctx context.Context, appID int64, taskIDs []int64) (map[string]int64, error)
	InsertWebhookDeadLetter(ctx context.Context, dl WebhookDeadLetter) error
	ListWebhookDeadLetters(ctx context.Context, appID int64, limit int) ([]WebhookDeadLetter, error)
	ListWebhookDeadLettersPage(ctx context.Context, appID int64, cursor string, limit int) (WebhookDLQPage, error)
	CountWebhookDeadLetters(ctx context.Context, appID int64) (int64, error)
	GetWebhookDeadLetter(ctx context.Context, id int64) (WebhookDeadLetter, error)
	DeleteWebhookDeadLetter(ctx context.Context, id int64) error
	EnsurePartitionsAhead(ctx context.Context, daysAhead int) error
	DropExpiredPartitions(ctx context.Context, retainDays int) (int, error)
	CheckDefaultPartitionsNonEmpty(ctx context.Context) (PartitionHealth, error)

	// Control plane identities, RBAC & audit logs
	CreateAdminUser(ctx context.Context, u AdminUser) (AdminUser, error)
	GetAdminUserByUsername(ctx context.Context, username string) (AdminUser, error)
	GetAdminUserByID(ctx context.Context, adminID int64) (AdminUser, error)
	ListAdminUsers(ctx context.Context) ([]AdminUser, error)
	ListAdminUsersPage(ctx context.Context, search string, cursor string, limit int) (AdminUserPage, error)
	UpdateAdminLastLogin(ctx context.Context, adminID int64, at time.Time) error
	UpsertTenantUser(ctx context.Context, u TenantUser) (TenantUser, error)
	GetTenantUserByID(ctx context.Context, userID int64) (TenantUser, error)
	UpsertTenantMembership(ctx context.Context, m TenantMembership) error
	ListUserMemberships(ctx context.Context, userID int64) ([]TenantMembership, error)
	ListTenantMembers(ctx context.Context, tenantID int64) ([]TenantMembership, error)
	ListTenantMembersPage(ctx context.Context, tenantID int64, cursor string, limit int) (TenantMemberPage, error)
	DeleteTenantMembership(ctx context.Context, tenantID, userID int64) error
	InsertAuditLog(ctx context.Context, log AuditLog) error
	ListAuditLogs(ctx context.Context, tenantID int64, limit int) ([]AuditLog, error)
	ListAuditLogsPage(ctx context.Context, filter AuditLogFilter, cursor string, limit int) (AuditLogPage, error)
}
