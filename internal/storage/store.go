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

// App represents a multi-tenant push application and its encrypted credentials.
type App struct {
	AppID            int64
	AppKey           string
	AppSecretEnc     []byte
	Name             string
	VendorConfigsEnc []byte
	WebhookURL       string
	WebhookSecretEnc []byte
	QPSLimit         int
	DailyUserCap     int
	Status           int16
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Device represents a registered client endpoint on Web, iOS, or Android.
type Device struct {
	AppID        int64
	DeviceID     string
	UserID       string // Empty string represents SQL NULL (anonymous device).
	Platform     string // web | ios | android
	Vendor       string // none | webpush | apns | fcm | hms | xiaomi | ...
	PushToken    string
	WebPushSub   json.RawMessage
	Tags         []string
	Locale       string
	Timezone     string
	AppVersion   string
	DNDStartMin  *int16
	DNDEndMin    *int16
	Status       int16 // 1: active, 0: invalid token
	LastActiveAt time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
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

// PushTask represents a push job metadata record.
type PushTask struct {
	TaskID          int64
	AppID           int64
	BizMsgID        string
	TargetType      string // user | device | topic | tag | broadcast
	TargetExpr      json.RawMessage
	TemplateCode    string
	Payload         json.RawMessage
	QoS             int16
	CollapseKey     string
	TTLSec          int
	ScheduleAt      *time.Time
	RespectTimezone bool
	RateLimitQPS    int
	Status          TaskStatus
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
	TaskID    int64
	AppID     int64
	Timezone  string
	FireAt    time.Time
	Status    TimezoneRunStatus
	CreatedAt time.Time
	UpdatedAt time.Time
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

// PartitionHealth reports whether either partitioned table has rows in its DEFAULT partition.
type PartitionHealth struct {
	InboxDefaultNonEmpty bool
	LogsDefaultNonEmpty  bool
}

// Store defines the persistence contract shared by MemoryStore and PostgresStore.
type Store interface {
	// Apps
	CreateApp(ctx context.Context, app App) (App, error)
	GetAppByKey(ctx context.Context, appKey string) (App, error)
	GetAppByID(ctx context.Context, appID int64) (App, error)
	ListApps(ctx context.Context) ([]App, error)
	UpdateAppVendorConfigs(ctx context.Context, appID int64, enc []byte) error
	UpdateAppSecret(ctx context.Context, appID int64, enc []byte) error

	// Devices
	RegisterDevice(ctx context.Context, dev Device) (Device, error)
	BindDeviceUser(ctx context.Context, appID int64, deviceID, userID string) error
	UnbindDeviceUser(ctx context.Context, appID int64, deviceID string) error
	ClearDevicePushToken(ctx context.Context, appID int64, deviceID string) error
	DeleteDevice(ctx context.Context, appID int64, deviceID string) error
	DeleteUserData(ctx context.Context, appID int64, userID string, since time.Time) error
	GetDevice(ctx context.Context, appID int64, deviceID string) (Device, error)
	ListActiveDevicesByUser(ctx context.Context, appID int64, userID string) ([]Device, error)
	ListActiveDevicesByUsers(ctx context.Context, appID int64, userIDs []string) ([]Device, error)
	ListActiveDevicesByApp(ctx context.Context, appID int64, lastDeviceID string, limit int) ([]Device, error)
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
	ClaimDueScheduledTasks(ctx context.Context, now time.Time, limit int) ([]PushTask, error)
	UpdatePushTaskStatusCAS(ctx context.Context, taskID int64, expected, next TaskStatus) (bool, error)
	CreateTaskTimezoneRun(ctx context.Context, run TaskTimezoneRun) error
	ClaimDueTimezoneRuns(ctx context.Context, now time.Time, limit int) ([]TaskTimezoneRun, error)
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

	// Analytics & partition maintenance
	InsertDeliveryLog(ctx context.Context, log DeliveryLog) error
	ListMessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]DeliveryLog, error)
	AddTaskFunnelCount(ctx context.Context, appID, taskID int64, eventType string, delta int64) error
	GetTaskFunnelStats(ctx context.Context, appID, taskID int64) (map[string]int64, error)
	EnsurePartitionsAhead(ctx context.Context, daysAhead int) error
	DropExpiredPartitions(ctx context.Context, retainDays int) (int, error)
	CheckDefaultPartitionsNonEmpty(ctx context.Context) (PartitionHealth, error)
}
