package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

func containsCI(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(haystack), needle)
}

func extractPayloadTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	return obj.Title
}

func timeIDBefore(t1 time.Time, id1 int64, t2 time.Time, id2 int64) bool {
	u1, u2 := t1.UTC().UnixMicro(), t2.UTC().UnixMicro()
	if u1 != u2 {
		return u1 < u2
	}
	return id1 < id2
}

func timeIDAfter(t1 time.Time, id1 int64, t2 time.Time, id2 int64) bool {
	u1, u2 := t1.UTC().UnixMicro(), t2.UTC().UnixMicro()
	if u1 != u2 {
		return u1 > u2
	}
	return id1 > id2
}

func cmpTimeIDDesc(t1 time.Time, id1 int64, t2 time.Time, id2 int64) int {
	u1, u2 := t1.UTC().UnixMicro(), t2.UTC().UnixMicro()
	if u1 != u2 {
		if u1 > u2 {
			return -1
		}
		return 1
	}
	if id1 > id2 {
		return -1
	}
	if id1 < id2 {
		return 1
	}
	return 0
}

func cmpTimeIDAsc(t1 time.Time, id1 int64, t2 time.Time, id2 int64) int {
	return -cmpTimeIDDesc(t1, id1, t2, id2)
}

// CountTenants returns total tenant count.
func (m *MemoryStore) CountTenants(_ context.Context) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return int64(len(m.tenantsByID)), nil
}

// CountApps returns total app count.
func (m *MemoryStore) CountApps(_ context.Context) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return int64(len(m.appsByID)), nil
}

// CountActiveDevicesByApp returns the number of active devices in appID.
func (m *MemoryStore) CountActiveDevicesByApp(_ context.Context, appID int64) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var n int64
	for _, dev := range m.devices {
		if dev.AppID == appID && dev.Status == 1 {
			n++
		}
	}
	return n, nil
}

// CountPushTasksByApp returns total push task count for appID.
func (m *MemoryStore) CountPushTasksByApp(_ context.Context, appID int64) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var n int64
	for _, t := range m.tasks {
		if t.AppID == appID {
			n++
		}
	}
	return n, nil
}

// CountWebhookDeadLetters returns total dead-lettered webhook count (filtered by appID when > 0).
func (m *MemoryStore) CountWebhookDeadLetters(_ context.Context, appID int64) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if appID <= 0 {
		return int64(len(m.webhookDLQ)), nil
	}
	var n int64
	for _, dl := range m.webhookDLQ {
		if dl.AppID == appID {
			n++
		}
	}
	return n, nil
}

// GetTasksFunnelStats sums funnel counts across the provided taskIDs in one call.
func (m *MemoryStore) GetTasksFunnelStats(_ context.Context, appID int64, taskIDs []int64) (map[string]int64, error) {
	out := make(map[string]int64)
	if len(taskIDs) == 0 {
		return out, nil
	}
	wanted := make(map[int64]struct{}, len(taskIDs))
	for _, id := range taskIDs {
		wanted[id] = struct{}{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for k, total := range m.funnelCounts {
		if k.appID != appID {
			continue
		}
		if _, ok := wanted[k.taskID]; ok {
			out[k.eventType] += total
		}
	}
	return out, nil
}

// ListDevicesPage returns keyset-paginated active devices ordered by device_id ASC.
func (m *MemoryStore) ListDevicesPage(_ context.Context, appID int64, filter DeviceListFilter, cursor string, limit int) (DevicePage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	q := strings.ToLower(strings.TrimSpace(filter.Search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []Device
	for _, d := range m.devices {
		if d.AppID != appID || d.Status != 1 {
			continue
		}
		if filter.UserID != "" && d.UserID != filter.UserID {
			continue
		}
		if filter.Platform != "" && d.Platform != filter.Platform {
			continue
		}
		if filter.Vendor != "" && d.Vendor != filter.Vendor {
			continue
		}
		if q != "" && !(containsCI(d.DeviceID, q) ||
			containsCI(d.UserID, q) ||
			containsCI(d.PushToken, q) ||
			containsCI(d.OSName, q) ||
			containsCI(d.OSVersion, q) ||
			containsCI(d.BrowserName, q) ||
			containsCI(d.DeviceModel, q) ||
			containsCI(d.AppVersion, q) ||
			containsCI(d.SDKVersion, q) ||
			containsCI(d.UserAgent, q)) {
			continue
		}
		if cursor != "" && d.DeviceID <= cursor {
			continue
		}
		matched = append(matched, cloneDevice(d))
	}
	sortDevicesByID(matched)

	var page DevicePage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		page.NextCursor = matched[len(matched)-1].DeviceID
	}
	page.Items = matched
	return page, nil
}

// ListPushTasksPage returns keyset-paginated push tasks ordered by (created_at DESC, task_id DESC).
func (m *MemoryStore) ListPushTasksPage(_ context.Context, appID int64, filter TaskListFilter, cursor string, limit int) (TaskPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return TaskPage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(filter.Search))
	srcFilter := strings.ToLower(strings.TrimSpace(filter.Source))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []PushTask
	for _, t := range m.tasks {
		if t.AppID != appID {
			continue
		}
		if filter.Status != nil && t.Status != *filter.Status {
			continue
		}
		if srcFilter != "" && strings.ToLower(t.Source) != srcFilter {
			continue
		}
		if q != "" && !(containsCI(strconv.FormatInt(t.TaskID, 10), q) ||
			containsCI(t.TargetType, q) ||
			containsCI(t.Source, q) ||
			containsCI(t.BizMsgID, q) ||
			containsCI(t.TemplateCode, q) ||
			containsCI(extractPayloadTitle(t.Payload), q)) {
			continue
		}
		if cursor != "" && !timeIDBefore(t.CreatedAt, t.TaskID, cur.Time, cur.ID) {
			continue
		}
		matched = append(matched, cloneTask(t))
	}
	slices.SortFunc(matched, func(a, b PushTask) int {
		return cmpTimeIDDesc(a.CreatedAt, a.TaskID, b.CreatedAt, b.TaskID)
	})

	var page TaskPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		last := matched[len(matched)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.TaskID)
	}
	page.Items = matched
	return page, nil
}

// ListTenantsPage returns keyset-paginated tenants ordered by tenant_id ASC.
func (m *MemoryStore) ListTenantsPage(_ context.Context, filter TenantListFilter, cursor string, limit int) (TenantPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return TenantPage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(filter.Search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []Tenant
	for _, t := range m.tenantsByID {
		if cursor != "" && t.TenantID <= curID {
			continue
		}
		if q != "" && !(containsCI(t.Slug, q) || containsCI(t.Name, q) || containsCI(strconv.FormatInt(t.TenantID, 10), q)) {
			continue
		}
		matched = append(matched, cloneTenant(t))
	}
	slices.SortFunc(matched, func(a, b Tenant) int {
		if a.TenantID < b.TenantID {
			return -1
		}
		if a.TenantID > b.TenantID {
			return 1
		}
		return 0
	})

	var page TenantPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		page.NextCursor = strconv.FormatInt(matched[len(matched)-1].TenantID, 10)
	}
	page.Items = matched
	return page, nil
}

// ListAppsPage returns keyset-paginated applications ordered by app_id ASC.
func (m *MemoryStore) ListAppsPage(_ context.Context, filter AppListFilter, cursor string, limit int) (AppPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return AppPage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(filter.Search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []App
	for _, a := range m.appsByID {
		if filter.TenantID > 0 && a.TenantID != filter.TenantID {
			continue
		}
		if cursor != "" && a.AppID <= curID {
			continue
		}
		if q != "" && !(containsCI(a.AppKey, q) || containsCI(a.Name, q) || containsCI(strconv.FormatInt(a.AppID, 10), q)) {
			continue
		}
		matched = append(matched, cloneApp(a))
	}
	slices.SortFunc(matched, func(a, b App) int {
		if a.AppID < b.AppID {
			return -1
		}
		if a.AppID > b.AppID {
			return 1
		}
		return 0
	})

	var page AppPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		page.NextCursor = strconv.FormatInt(matched[len(matched)-1].AppID, 10)
	}
	page.Items = matched
	return page, nil
}

// ListAdminUsersPage returns keyset-paginated platform admin users ordered by admin_id ASC.
func (m *MemoryStore) ListAdminUsersPage(_ context.Context, search string, cursor string, limit int) (AdminUserPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return AdminUserPage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []AdminUser
	for _, u := range m.adminsByID {
		if cursor != "" && u.AdminID <= curID {
			continue
		}
		if q != "" && !(containsCI(u.Username, q) || containsCI(u.Email, q) || containsCI(strconv.FormatInt(u.AdminID, 10), q)) {
			continue
		}
		matched = append(matched, cloneAdminUser(u))
	}
	slices.SortFunc(matched, func(a, b AdminUser) int {
		if a.AdminID < b.AdminID {
			return -1
		}
		if a.AdminID > b.AdminID {
			return 1
		}
		return 0
	})

	var page AdminUserPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		page.NextCursor = strconv.FormatInt(matched[len(matched)-1].AdminID, 10)
	}
	page.Items = matched
	return page, nil
}

// ListTenantMembersPage returns keyset-paginated memberships for tenantID ordered by user_id ASC.
func (m *MemoryStore) ListTenantMembersPage(_ context.Context, tenantID int64, cursor string, limit int) (TenantMemberPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return TenantMemberPage{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []TenantMembership
	for _, mem := range m.tenantMembers {
		if mem.TenantID != tenantID {
			continue
		}
		if cursor != "" && mem.UserID <= curID {
			continue
		}
		matched = append(matched, mem)
	}
	slices.SortFunc(matched, func(a, b TenantMembership) int {
		if a.UserID < b.UserID {
			return -1
		}
		if a.UserID > b.UserID {
			return 1
		}
		return 0
	})

	var page TenantMemberPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		page.NextCursor = strconv.FormatInt(matched[len(matched)-1].UserID, 10)
	}
	page.Items = matched
	return page, nil
}

// ListAuditLogsPage returns keyset-paginated audit logs ordered by (created_at DESC, id DESC).
func (m *MemoryStore) ListAuditLogsPage(_ context.Context, filter AuditLogFilter, cursor string, limit int) (AuditLogPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return AuditLogPage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(filter.Search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []AuditLog
	for _, a := range m.auditLogs {
		if filter.TenantID > 0 && a.TenantID != filter.TenantID {
			continue
		}
		if q != "" && !(containsCI(a.Action, q) ||
			containsCI(a.Target, q) ||
			containsCI(strconv.FormatInt(a.ActorID, 10), q) ||
			containsCI(a.ActorIP, q)) {
			continue
		}
		if cursor != "" && !timeIDBefore(a.CreatedAt, a.ID, cur.Time, cur.ID) {
			continue
		}
		cp := a
		cp.Diff = cloneBytes(a.Diff)
		matched = append(matched, cp)
	}
	slices.SortFunc(matched, func(a, b AuditLog) int {
		return cmpTimeIDDesc(a.CreatedAt, a.ID, b.CreatedAt, b.ID)
	})

	var page AuditLogPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		last := matched[len(matched)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.ID)
	}
	page.Items = matched
	return page, nil
}

// ListWebhookDeadLettersPage returns keyset-paginated webhook dead letters ordered by (failed_at DESC, id DESC).
func (m *MemoryStore) ListWebhookDeadLettersPage(_ context.Context, appID int64, cursor string, limit int) (WebhookDLQPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return WebhookDLQPage{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []WebhookDeadLetter
	for _, dl := range m.webhookDLQ {
		if appID > 0 && dl.AppID != appID {
			continue
		}
		if cursor != "" && !timeIDBefore(dl.FailedAt, dl.ID, cur.Time, cur.ID) {
			continue
		}
		cp := dl
		cp.Payload = cloneBytes(dl.Payload)
		matched = append(matched, cp)
	}
	slices.SortFunc(matched, func(a, b WebhookDeadLetter) int {
		return cmpTimeIDDesc(a.FailedAt, a.ID, b.FailedAt, b.ID)
	})

	var page WebhookDLQPage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		last := matched[len(matched)-1]
		page.NextCursor = EncodeTimeIDCursor(last.FailedAt, last.ID)
	}
	page.Items = matched
	return page, nil
}

// ListMessageTracePage returns keyset-paginated delivery trace events ordered by (created_at ASC, id ASC).
func (m *MemoryStore) ListMessageTracePage(_ context.Context, appID, msgID int64, since time.Time, cursor string, limit int) (MessageTracePage, error) {
	limit = ClampPageLimit(limit, 100, 500)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return MessageTracePage{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []DeliveryLog
	for _, l := range m.logs {
		if l.AppID != appID || l.MsgID != msgID || l.CreatedAt.Before(since) {
			continue
		}
		if cursor != "" && !timeIDAfter(l.CreatedAt, l.ID, cur.Time, cur.ID) {
			continue
		}
		matched = append(matched, l)
	}
	slices.SortFunc(matched, func(a, b DeliveryLog) int {
		return cmpTimeIDAsc(a.CreatedAt, a.ID, b.CreatedAt, b.ID)
	})

	var page MessageTracePage
	if len(matched) > limit {
		page.HasMore = true
		matched = matched[:limit]
		last := matched[len(matched)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.ID)
	}
	page.Items = matched
	return page, nil
}
