package storage

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidCursor indicates a malformed or out-of-range keyset pagination cursor.
var ErrInvalidCursor = errors.New("storage: invalid cursor")

// ClampPageLimit normalizes limit into [1, maxLimit], defaulting when limit <= 0.
func ClampPageLimit(limit, defaultLimit, maxLimit int) int {
	if defaultLimit <= 0 {
		defaultLimit = 50
	}
	if maxLimit < defaultLimit {
		maxLimit = defaultLimit
	}
	if limit <= 0 {
		return defaultLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// TimeIDCursor represents a composite keyset cursor ordered by (timestamp, id) with microsecond precision
// matching PostgreSQL TIMESTAMPTZ resolution.
type TimeIDCursor struct {
	Time time.Time
	ID   int64
}

// EncodeTimeIDCursor encodes (ts, id) into "<unix_micro>:<id>".
func EncodeTimeIDCursor(ts time.Time, id int64) string {
	return fmt.Sprintf("%d:%d", ts.UTC().UnixMicro(), id)
}

// DecodeTimeIDCursor parses a cursor produced by EncodeTimeIDCursor.
func DecodeTimeIDCursor(raw string) (TimeIDCursor, error) {
	if raw == "" {
		return TimeIDCursor{}, nil
	}
	tsStr, idStr, ok := strings.Cut(raw, ":")
	if !ok || tsStr == "" || idStr == "" {
		return TimeIDCursor{}, fmt.Errorf("%w: expected <unix_micro>:<id>", ErrInvalidCursor)
	}
	micro, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return TimeIDCursor{}, fmt.Errorf("%w: parse timestamp: %v", ErrInvalidCursor, err)
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id < 0 {
		return TimeIDCursor{}, fmt.Errorf("%w: parse id", ErrInvalidCursor)
	}
	return TimeIDCursor{
		Time: time.UnixMicro(micro).UTC(),
		ID:   id,
	}, nil
}

// DecodeInt64Cursor parses a non-negative int64 keyset cursor (empty string returns 0, nil).
func DecodeInt64Cursor(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: expected non-negative integer", ErrInvalidCursor)
	}
	return id, nil
}

// DeviceListFilter filters paginated active device queries.
type DeviceListFilter struct {
	UserID   string
	Platform string
	Vendor   string
	Search   string
}

// DevicePage holds a keyset-paginated slice of devices.
type DevicePage struct {
	Items      []Device
	NextCursor string
	HasMore    bool
}

// ParseTaskSource parses a query parameter into a TaskSource filter (empty or "all" returns nil).
func ParseTaskSource(raw string) (*TaskSource, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "all" {
		return nil, nil
	}
	var src TaskSource
	switch s {
	case "1", "api":
		src = TaskSourceAPI
	case "2", "web":
		src = TaskSourceWeb
	case "3", "system":
		src = TaskSourceSystem
	default:
		return nil, fmt.Errorf("invalid source parameter (expected 1|2|3 or api|web|system)")
	}
	return &src, nil
}

// TaskListFilter filters paginated push task queries.
type TaskListFilter struct {
	Status *TaskStatus
	Source *TaskSource
	Search string
}

// TaskPage holds a keyset-paginated slice of push tasks.
type TaskPage struct {
	Items      []PushTask
	NextCursor string
	HasMore    bool
}

// TenantListFilter filters paginated tenant queries.
type TenantListFilter struct {
	Search string
}

// TenantPage holds a keyset-paginated slice of tenants.
type TenantPage struct {
	Items      []Tenant
	NextCursor string
	HasMore    bool
}

// AppListFilter filters paginated application queries.
type AppListFilter struct {
	TenantID int64
	Search   string
}

// AppPage holds a keyset-paginated slice of applications.
type AppPage struct {
	Items      []App
	NextCursor string
	HasMore    bool
}

// AdminUserPage holds a keyset-paginated slice of platform admin users.
type AdminUserPage struct {
	Items      []AdminUser
	NextCursor string
	HasMore    bool
}

// TenantMemberPage holds a keyset-paginated slice of tenant memberships.
type TenantMemberPage struct {
	Items      []TenantMembership
	NextCursor string
	HasMore    bool
}

// AuditLogFilter filters paginated audit log queries.
type AuditLogFilter struct {
	TenantID int64
	Search   string
}

// AuditLogPage holds a keyset-paginated slice of audit log entries.
type AuditLogPage struct {
	Items      []AuditLog
	NextCursor string
	HasMore    bool
}

// WebhookDLQPage holds a keyset-paginated slice of webhook dead-letter entries.
type WebhookDLQPage struct {
	Items      []WebhookDeadLetter
	NextCursor string
	HasMore    bool
}

// MessageTracePage holds a keyset-paginated slice of message delivery trace events.
type MessageTracePage struct {
	Items      []DeliveryLog
	NextCursor string
	HasMore    bool
}
