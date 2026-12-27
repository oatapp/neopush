package storage

import (
	"context"
	"slices"
	"time"
)

type tenantUserIssuerKey struct {
	issuer  string
	subject string
}

type tenantMemberKey struct {
	tenantID int64
	userID   int64
}

func cloneTenant(t Tenant) Tenant {
	t.SSOConfigEnc = cloneBytes(t.SSOConfigEnc)
	return t
}

func cloneAdminUser(u AdminUser) AdminUser {
	u.TOTPSecretEnc = cloneBytes(u.TOTPSecretEnc)
	if u.LastLoginAt != nil {
		ts := *u.LastLoginAt
		u.LastLoginAt = &ts
	}
	return u
}

// Ping verifies store availability (always nil for MemoryStore).
func (m *MemoryStore) Ping(_ context.Context) error { return nil }

// CreateTenant inserts a new tenant organization.
func (m *MemoryStore) CreateTenant(_ context.Context, tenant Tenant) (Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.tenantsBySlug[tenant.Slug]; exists {
		return Tenant{}, ErrConflict
	}
	if _, exists := m.tenantsByID[tenant.TenantID]; exists {
		return Tenant{}, ErrConflict
	}
	now := time.Now().UTC()
	if tenant.Status == 0 {
		tenant.Status = 1
	}
	tenant.CreatedAt = now
	tenant.UpdatedAt = now
	stored := cloneTenant(tenant)
	m.tenantsByID[stored.TenantID] = stored
	m.tenantsBySlug[stored.Slug] = stored.TenantID
	return cloneTenant(stored), nil
}

// GetTenant returns a tenant by ID.
func (m *MemoryStore) GetTenant(_ context.Context, tenantID int64) (Tenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tenantsByID[tenantID]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return cloneTenant(t), nil
}

// GetTenantBySlug returns a tenant by unique slug.
func (m *MemoryStore) GetTenantBySlug(_ context.Context, slug string) (Tenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.tenantsBySlug[slug]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return cloneTenant(m.tenantsByID[id]), nil
}

// ListTenants returns all tenants ordered by tenant_id.
func (m *MemoryStore) ListTenants(_ context.Context) ([]Tenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Tenant, 0, len(m.tenantsByID))
	for _, t := range m.tenantsByID {
		out = append(out, cloneTenant(t))
	}
	slices.SortFunc(out, func(a, b Tenant) int {
		if a.TenantID < b.TenantID {
			return -1
		}
		if a.TenantID > b.TenantID {
			return 1
		}
		return 0
	})
	return out, nil
}

// UpdateTenant updates tenant metadata, status, and encrypted SSO configuration.
func (m *MemoryStore) UpdateTenant(_ context.Context, tenant Tenant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev, ok := m.tenantsByID[tenant.TenantID]
	if !ok {
		return ErrNotFound
	}
	if tenant.Name != "" {
		prev.Name = tenant.Name
	}
	if tenant.SSOConfigEnc != nil {
		prev.SSOConfigEnc = cloneBytes(tenant.SSOConfigEnc)
	}
	prev.Status = tenant.Status
	prev.UpdatedAt = time.Now().UTC()
	m.tenantsByID[tenant.TenantID] = prev
	return nil
}

// ListAppsByTenant returns all apps owned by tenantID ordered by app_id.
func (m *MemoryStore) ListAppsByTenant(_ context.Context, tenantID int64) ([]App, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []App
	for _, a := range m.appsByID {
		if a.TenantID == tenantID {
			out = append(out, cloneApp(a))
		}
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

// RotateAppSecret sets a new encrypted AppSecret while retaining prevEnc until prevExpiresAt.
func (m *MemoryStore) RotateAppSecret(_ context.Context, appID int64, newEnc, prevEnc []byte, prevExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	app.AppSecretEnc = cloneBytes(newEnc)
	app.AppSecretPrevEnc = cloneBytes(prevEnc)
	exp := prevExpiresAt.UTC()
	app.AppSecretPrevExpiresAt = &exp
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// UpdateAppStatus updates an app's enabled/disabled status.
func (m *MemoryStore) UpdateAppStatus(_ context.Context, appID int64, status int16) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	app.Status = status
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// UpdateAppQuotas updates an app's QPS limit and daily per-user cap.
func (m *MemoryStore) UpdateAppQuotas(_ context.Context, appID int64, qpsLimit, dailyUserCap int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	if qpsLimit > 0 {
		app.QPSLimit = qpsLimit
	}
	if dailyUserCap >= 0 {
		app.DailyUserCap = dailyUserCap
	}
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// UpdateAppWebhook updates an app's webhook URL and encrypted signing secret.
func (m *MemoryStore) UpdateAppWebhook(_ context.Context, appID int64, webhookURL string, webhookSecretEnc []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.appsByID[appID]
	if !ok {
		return ErrNotFound
	}
	app.WebhookURL = webhookURL
	if webhookSecretEnc != nil {
		app.WebhookSecretEnc = cloneBytes(webhookSecretEnc)
	}
	app.UpdatedAt = time.Now().UTC()
	m.appsByID[appID] = app
	return nil
}

// ClaimDueScheduledTasksWithLease atomically claims due non-timezone tasks with an expiration lease.
func (m *MemoryStore) ClaimDueScheduledTasksWithLease(_ context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]PushTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if lease <= 0 {
		lease = 5 * time.Minute
	}
	var candidates []PushTask
	for _, t := range m.tasks {
		if t.Status == TaskPending && !t.RespectTimezone && t.ScheduleAt != nil && !t.ScheduleAt.After(now) {
			candidates = append(candidates, t)
		}
	}
	slices.SortFunc(candidates, func(a, b PushTask) int {
		if a.ScheduleAt.Before(*b.ScheduleAt) {
			return -1
		}
		if a.ScheduleAt.After(*b.ScheduleAt) {
			return 1
		}
		return 0
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	leaseUntil := now.Add(lease)
	out := make([]PushTask, 0, len(candidates))
	for _, c := range candidates {
		t := m.tasks[c.TaskID]
		t.Status = TaskRunning
		t.ClaimedBy = claimedBy
		lu := leaseUntil
		t.LeaseUntil = &lu
		t.UpdatedAt = time.Now().UTC()
		m.tasks[c.TaskID] = t
		out = append(out, cloneTask(t))
	}
	return out, nil
}

// ReapExpiredTaskLeases returns running tasks and timezone runs whose leases expired back to pending.
func (m *MemoryStore) ReapExpiredTaskLeases(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	reaped := 0
	for id, t := range m.tasks {
		if t.Status == TaskRunning && t.LeaseUntil != nil && !t.LeaseUntil.After(now) {
			t.Status = TaskPending
			t.ClaimedBy = ""
			t.LeaseUntil = nil
			t.UpdatedAt = now
			m.tasks[id] = t
			reaped++
		}
	}
	for k, r := range m.tzRuns {
		if r.Status == TZRunRunning && r.LeaseUntil != nil && !r.LeaseUntil.After(now) {
			r.Status = TZRunPending
			r.ClaimedBy = ""
			r.LeaseUntil = nil
			r.UpdatedAt = now
			m.tzRuns[k] = r
			reaped++
		}
	}
	return reaped, nil
}

// UpdateTaskCursor persists resumable pagination progress and extends the task lease.
func (m *MemoryStore) UpdateTaskCursor(_ context.Context, taskID int64, cursor string, leaseUntil time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return ErrNotFound
	}
	t.CursorLastID = cursor
	lu := leaseUntil.UTC()
	t.LeaseUntil = &lu
	t.UpdatedAt = time.Now().UTC()
	m.tasks[taskID] = t
	return nil
}

// CancelPushTask transitions a pending or running push task to TaskCancelled.
func (m *MemoryStore) CancelPushTask(_ context.Context, appID, taskID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.AppID != appID {
		return false, ErrNotFound
	}
	if t.Status != TaskPending && t.Status != TaskRunning {
		return false, nil
	}
	t.Status = TaskCancelled
	t.LeaseUntil = nil
	t.UpdatedAt = time.Now().UTC()
	m.tasks[taskID] = t
	return true, nil
}

// ClaimDueTimezoneRunsWithLease atomically claims due timezone slices with an expiration lease.
func (m *MemoryStore) ClaimDueTimezoneRunsWithLease(_ context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]TaskTimezoneRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if lease <= 0 {
		lease = 5 * time.Minute
	}
	var candidates []TaskTimezoneRun
	for _, r := range m.tzRuns {
		if r.Status == TZRunPending && !r.FireAt.After(now) {
			candidates = append(candidates, r)
		}
	}
	slices.SortFunc(candidates, func(a, b TaskTimezoneRun) int {
		if a.FireAt.Before(b.FireAt) {
			return -1
		}
		if a.FireAt.After(b.FireAt) {
			return 1
		}
		return 0
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	leaseUntil := now.Add(lease)
	out := make([]TaskTimezoneRun, 0, len(candidates))
	for _, c := range candidates {
		k := tzRunKey{taskID: c.TaskID, timezone: c.Timezone}
		r := m.tzRuns[k]
		r.Status = TZRunRunning
		r.ClaimedBy = claimedBy
		lu := leaseUntil
		r.LeaseUntil = &lu
		r.UpdatedAt = time.Now().UTC()
		m.tzRuns[k] = r
		out = append(out, r)
	}
	return out, nil
}

// UpdateTimezoneRunCursor persists resumable pagination progress and extends the slice lease.
func (m *MemoryStore) UpdateTimezoneRunCursor(_ context.Context, taskID int64, tz, cursor string, leaseUntil time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tzRunKey{taskID: taskID, timezone: tz}
	r, ok := m.tzRuns[k]
	if !ok {
		return ErrNotFound
	}
	r.CursorLastID = cursor
	lu := leaseUntil.UTC()
	r.LeaseUntil = &lu
	r.UpdatedAt = time.Now().UTC()
	m.tzRuns[k] = r
	return nil
}

// BatchInsertDeliveryLogs appends a batch of delivery trace events.
func (m *MemoryStore) BatchInsertDeliveryLogs(ctx context.Context, logs []DeliveryLog) error {
	for _, l := range logs {
		if err := m.InsertDeliveryLog(ctx, l); err != nil {
			return err
		}
	}
	return nil
}

// InsertWebhookDeadLetter stores a failed webhook event in the dead-letter log.
func (m *MemoryStore) InsertWebhookDeadLetter(_ context.Context, dl WebhookDeadLetter) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextDLQID++
	dl.ID = m.nextDLQID
	if dl.FailedAt.IsZero() {
		dl.FailedAt = time.Now().UTC()
	}
	dl.Payload = cloneBytes(dl.Payload)
	m.webhookDLQ = append(m.webhookDLQ, dl)
	return nil
}

// ListWebhookDeadLetters returns recent dead-lettered webhooks (filtered by appID when > 0).
func (m *MemoryStore) ListWebhookDeadLetters(_ context.Context, appID int64, limit int) ([]WebhookDeadLetter, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	var out []WebhookDeadLetter
	for i := len(m.webhookDLQ) - 1; i >= 0 && len(out) < limit; i-- {
		dl := m.webhookDLQ[i]
		if appID > 0 && dl.AppID != appID {
			continue
		}
		dl.Payload = cloneBytes(dl.Payload)
		out = append(out, dl)
	}
	return out, nil
}

// GetWebhookDeadLetter retrieves a single webhook dead letter by ID.
func (m *MemoryStore) GetWebhookDeadLetter(_ context.Context, id int64) (WebhookDeadLetter, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, dl := range m.webhookDLQ {
		if dl.ID == id {
			dl.Payload = cloneBytes(dl.Payload)
			return dl, nil
		}
	}
	return WebhookDeadLetter{}, ErrNotFound
}

// DeleteWebhookDeadLetter removes a webhook dead letter by ID.
func (m *MemoryStore) DeleteWebhookDeadLetter(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, dl := range m.webhookDLQ {
		if dl.ID == id {
			m.webhookDLQ = append(m.webhookDLQ[:i], m.webhookDLQ[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

// CreateAdminUser inserts a new platform administrator.
func (m *MemoryStore) CreateAdminUser(_ context.Context, u AdminUser) (AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.adminsByUsername[u.Username]; exists {
		return AdminUser{}, ErrConflict
	}
	now := time.Now().UTC()
	if u.Status == 0 {
		u.Status = 1
	}
	u.CreatedAt = now
	u.UpdatedAt = now
	stored := cloneAdminUser(u)
	m.adminsByID[stored.AdminID] = stored
	m.adminsByUsername[stored.Username] = stored.AdminID
	return cloneAdminUser(stored), nil
}

// GetAdminUserByUsername fetches a platform admin by username.
func (m *MemoryStore) GetAdminUserByUsername(_ context.Context, username string) (AdminUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.adminsByUsername[username]
	if !ok {
		return AdminUser{}, ErrNotFound
	}
	return cloneAdminUser(m.adminsByID[id]), nil
}

// GetAdminUserByID fetches a platform admin by ID.
func (m *MemoryStore) GetAdminUserByID(_ context.Context, adminID int64) (AdminUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.adminsByID[adminID]
	if !ok {
		return AdminUser{}, ErrNotFound
	}
	return cloneAdminUser(u), nil
}

// ListAdminUsers returns all platform administrators ordered by admin_id.
func (m *MemoryStore) ListAdminUsers(_ context.Context) ([]AdminUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]AdminUser, 0, len(m.adminsByID))
	for _, u := range m.adminsByID {
		out = append(out, cloneAdminUser(u))
	}
	slices.SortFunc(out, func(a, b AdminUser) int {
		if a.AdminID < b.AdminID {
			return -1
		}
		if a.AdminID > b.AdminID {
			return 1
		}
		return 0
	})
	return out, nil
}

// UpdateAdminLastLogin records the latest successful login timestamp for adminID.
func (m *MemoryStore) UpdateAdminLastLogin(_ context.Context, adminID int64, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.adminsByID[adminID]
	if !ok {
		return ErrNotFound
	}
	ts := at.UTC()
	u.LastLoginAt = &ts
	u.UpdatedAt = ts
	m.adminsByID[adminID] = u
	return nil
}

// UpsertTenantUser creates or updates an OIDC tenant user by (idp_issuer, idp_subject).
func (m *MemoryStore) UpsertTenantUser(_ context.Context, u TenantUser) (TenantUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	k := tenantUserIssuerKey{issuer: u.IdPIssuer, subject: u.IdPSubject}
	if existingID, ok := m.tenantUsersBySub[k]; ok {
		prev := m.tenantUsersByID[existingID]
		prev.Email = u.Email
		prev.Name = u.Name
		prev.UpdatedAt = now
		m.tenantUsersByID[existingID] = prev
		return prev, nil
	}
	if u.Status == 0 {
		u.Status = 1
	}
	u.CreatedAt = now
	u.UpdatedAt = now
	m.tenantUsersByID[u.UserID] = u
	m.tenantUsersBySub[k] = u.UserID
	return u, nil
}

// GetTenantUserByID returns a tenant portal user by ID.
func (m *MemoryStore) GetTenantUserByID(_ context.Context, userID int64) (TenantUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.tenantUsersByID[userID]
	if !ok {
		return TenantUser{}, ErrNotFound
	}
	return u, nil
}

// UpsertTenantMembership creates or updates a user's role in a tenant.
func (m *MemoryStore) UpsertTenantMembership(_ context.Context, mem TenantMembership) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mem.CreatedAt.IsZero() {
		mem.CreatedAt = time.Now().UTC()
	}
	m.tenantMembers[tenantMemberKey{tenantID: mem.TenantID, userID: mem.UserID}] = mem
	return nil
}

// ListUserMemberships returns all tenant memberships for userID.
func (m *MemoryStore) ListUserMemberships(_ context.Context, userID int64) ([]TenantMembership, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TenantMembership
	for _, mem := range m.tenantMembers {
		if mem.UserID == userID {
			out = append(out, mem)
		}
	}
	return out, nil
}

// ListTenantMembers returns all memberships belonging to tenantID.
func (m *MemoryStore) ListTenantMembers(_ context.Context, tenantID int64) ([]TenantMembership, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TenantMembership
	for _, mem := range m.tenantMembers {
		if mem.TenantID == tenantID {
			out = append(out, mem)
		}
	}
	return out, nil
}

// DeleteTenantMembership removes userID from tenantID.
func (m *MemoryStore) DeleteTenantMembership(_ context.Context, tenantID, userID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tenantMembers, tenantMemberKey{tenantID: tenantID, userID: userID})
	return nil
}

// InsertAuditLog records a control-plane audit event.
func (m *MemoryStore) InsertAuditLog(_ context.Context, log AuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextAuditID++
	log.ID = m.nextAuditID
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	log.Diff = cloneBytes(log.Diff)
	m.auditLogs = append(m.auditLogs, log)
	return nil
}

// ListAuditLogs returns recent audit events (filtered by tenantID when > 0).
func (m *MemoryStore) ListAuditLogs(_ context.Context, tenantID int64, limit int) ([]AuditLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	var out []AuditLog
	for i := len(m.auditLogs) - 1; i >= 0 && len(out) < limit; i-- {
		a := m.auditLogs[i]
		if tenantID > 0 && a.TenantID != tenantID {
			continue
		}
		a.Diff = cloneBytes(a.Diff)
		out = append(out, a)
	}
	return out, nil
}
