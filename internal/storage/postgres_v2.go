package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Ping verifies PostgreSQL connectivity.
func (p *PostgresStore) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// CreateTenant inserts a new tenant organization.
func (p *PostgresStore) CreateTenant(ctx context.Context, tenant Tenant) (Tenant, error) {
	if tenant.SSOConfigEnc == nil {
		tenant.SSOConfigEnc = []byte{}
	}
	if tenant.Status == 0 {
		tenant.Status = 1
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO tenants (tenant_id, slug, name, sso_config_enc, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING tenant_id, slug, name, sso_config_enc, status, created_at, updated_at
	`, tenant.TenantID, tenant.Slug, tenant.Name, tenant.SSOConfigEnc, tenant.Status)
	var out Tenant
	err := row.Scan(&out.TenantID, &out.Slug, &out.Name, &out.SSOConfigEnc, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetTenant returns a tenant by ID.
func (p *PostgresStore) GetTenant(ctx context.Context, tenantID int64) (Tenant, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, slug, name, sso_config_enc, status, created_at, updated_at
		FROM tenants WHERE tenant_id = $1 LIMIT 1
	`, tenantID)
	var out Tenant
	err := row.Scan(&out.TenantID, &out.Slug, &out.Name, &out.SSOConfigEnc, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetTenantBySlug returns a tenant by slug.
func (p *PostgresStore) GetTenantBySlug(ctx context.Context, slug string) (Tenant, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, slug, name, sso_config_enc, status, created_at, updated_at
		FROM tenants WHERE slug = $1 LIMIT 1
	`, slug)
	var out Tenant
	err := row.Scan(&out.TenantID, &out.Slug, &out.Name, &out.SSOConfigEnc, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// ListTenants returns all tenants ordered by tenant_id.
func (p *PostgresStore) ListTenants(ctx context.Context) ([]Tenant, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT tenant_id, slug, name, sso_config_enc, status, created_at, updated_at
		FROM tenants ORDER BY tenant_id ASC
	`)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []Tenant
	for rows.Next() {
		var t Tenant
		if err := rows.Scan(&t.TenantID, &t.Slug, &t.Name, &t.SSOConfigEnc, &t.Status, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTenant updates tenant metadata, status, and optional SSO config.
func (p *PostgresStore) UpdateTenant(ctx context.Context, tenant Tenant) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE tenants
		SET name = COALESCE(NULLIF($2, ''), name),
		    sso_config_enc = COALESCE($3, sso_config_enc),
		    status = $4,
		    updated_at = NOW()
		WHERE tenant_id = $1
	`, tenant.TenantID, tenant.Name, tenant.SSOConfigEnc, tenant.Status)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAppsByTenant returns all apps owned by tenantID ordered by app_id.
func (p *PostgresStore) ListAppsByTenant(ctx context.Context, tenantID int64) ([]App, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+appSelectCols+` FROM apps WHERE tenant_id = $1 ORDER BY app_id ASC`, tenantID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RotateAppSecret sets a new encrypted AppSecret while retaining prevEnc until prevExpiresAt.
func (p *PostgresStore) RotateAppSecret(ctx context.Context, appID int64, newEnc, prevEnc []byte, prevExpiresAt time.Time) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE apps
		SET app_secret_enc = $2,
		    app_secret_prev_enc = $3,
		    app_secret_prev_expires_at = $4,
		    updated_at = NOW()
		WHERE app_id = $1
	`, appID, newEnc, prevEnc, prevExpiresAt.UTC())
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateAppStatus enables or suspends an app.
func (p *PostgresStore) UpdateAppStatus(ctx context.Context, appID int64, status int16) error {
	tag, err := p.pool.Exec(ctx, `UPDATE apps SET status = $2, updated_at = NOW() WHERE app_id = $1`, appID, status)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateAppQuotas updates an app's QPS limit and daily per-user cap.
func (p *PostgresStore) UpdateAppQuotas(ctx context.Context, appID int64, qpsLimit, dailyUserCap int) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE apps
		SET qps_limit = CASE WHEN $2 > 0 THEN $2 ELSE qps_limit END,
		    daily_user_cap = CASE WHEN $3 >= 0 THEN $3 ELSE daily_user_cap END,
		    updated_at = NOW()
		WHERE app_id = $1
	`, appID, qpsLimit, dailyUserCap)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateAppWebhook updates an app's webhook URL and optional encrypted signing secret.
func (p *PostgresStore) UpdateAppWebhook(ctx context.Context, appID int64, webhookURL string, webhookSecretEnc []byte) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE apps
		SET webhook_url = $2,
		    webhook_secret_enc = COALESCE($3, webhook_secret_enc),
		    updated_at = NOW()
		WHERE app_id = $1
	`, appID, nullString(webhookURL), webhookSecretEnc)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimDueScheduledTasksWithLease atomically claims due tasks with an owner lease.
func (p *PostgresStore) ClaimDueScheduledTasksWithLease(ctx context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]PushTask, error) {
	if lease <= 0 {
		lease = 5 * time.Minute
	}
	leaseUntil := now.Add(lease)
	rows, err := p.pool.Query(ctx, `
		UPDATE push_tasks
		SET status = 1, claimed_by = $3, lease_until = $4, updated_at = NOW()
		WHERE task_id IN (
			SELECT task_id FROM push_tasks
			WHERE status = 0 AND respect_timezone = FALSE AND schedule_at IS NOT NULL AND schedule_at <= $1
			ORDER BY schedule_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING `+taskSelectCols, now, limit, claimedBy, leaseUntil)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []PushTask
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ReapExpiredTaskLeases resets running tasks and timezone runs whose leases expired back to pending.
func (p *PostgresStore) ReapExpiredTaskLeases(ctx context.Context, now time.Time) (int, error) {
	t1, err := p.pool.Exec(ctx, `
		UPDATE push_tasks
		SET status = 0, claimed_by = NULL, lease_until = NULL, updated_at = NOW()
		WHERE status = 1 AND lease_until IS NOT NULL AND lease_until <= $1
	`, now)
	if err != nil {
		return 0, mapPGError(err)
	}
	t2, err := p.pool.Exec(ctx, `
		UPDATE push_task_timezone_runs
		SET status = 0, claimed_by = NULL, lease_until = NULL, updated_at = NOW()
		WHERE status = 1 AND lease_until IS NOT NULL AND lease_until <= $1
	`, now)
	if err != nil {
		return int(t1.RowsAffected()), mapPGError(err)
	}
	return int(t1.RowsAffected() + t2.RowsAffected()), nil
}

// UpdateTaskCursor persists resumable pagination progress and extends the task lease.
func (p *PostgresStore) UpdateTaskCursor(ctx context.Context, taskID int64, cursor string, leaseUntil time.Time) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE push_tasks
		SET cursor_last_id = $2, lease_until = $3, updated_at = NOW()
		WHERE task_id = $1 AND status = 1
	`, taskID, cursor, leaseUntil.UTC())
	return mapPGError(err)
}

// CancelPushTask transitions a pending or running push task to TaskCancelled.
func (p *PostgresStore) CancelPushTask(ctx context.Context, appID, taskID int64) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE push_tasks
		SET status = 3, lease_until = NULL, updated_at = NOW()
		WHERE app_id = $1 AND task_id = $2 AND status IN (0, 1)
	`, appID, taskID)
	if err != nil {
		return false, mapPGError(err)
	}
	return tag.RowsAffected() > 0, nil
}

// ClaimDueTimezoneRunsWithLease atomically claims due timezone slices with an owner lease.
func (p *PostgresStore) ClaimDueTimezoneRunsWithLease(ctx context.Context, now time.Time, claimedBy string, lease time.Duration, limit int) ([]TaskTimezoneRun, error) {
	if lease <= 0 {
		lease = 5 * time.Minute
	}
	leaseUntil := now.Add(lease)
	rows, err := p.pool.Query(ctx, `
		UPDATE push_task_timezone_runs
		SET status = 1, claimed_by = $3, lease_until = $4, updated_at = NOW()
		WHERE (task_id, timezone) IN (
			SELECT task_id, timezone FROM push_task_timezone_runs
			WHERE status = 0 AND fire_at <= $1
			ORDER BY fire_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING task_id, app_id, timezone, fire_at, status,
		          COALESCE(claimed_by,''), lease_until, COALESCE(cursor_last_id,''), created_at, updated_at
	`, now, limit, claimedBy, leaseUntil)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []TaskTimezoneRun
	for rows.Next() {
		var r TaskTimezoneRun
		if err := rows.Scan(&r.TaskID, &r.AppID, &r.Timezone, &r.FireAt, &r.Status,
			&r.ClaimedBy, &r.LeaseUntil, &r.CursorLastID, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateTimezoneRunCursor persists resumable pagination progress and extends the slice lease.
func (p *PostgresStore) UpdateTimezoneRunCursor(ctx context.Context, taskID int64, tz, cursor string, leaseUntil time.Time) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE push_task_timezone_runs
		SET cursor_last_id = $3, lease_until = $4, updated_at = NOW()
		WHERE task_id = $1 AND timezone = $2 AND status = 1
	`, taskID, tz, cursor, leaseUntil.UTC())
	return mapPGError(err)
}

// BatchInsertDeliveryLogs efficiently bulk-inserts delivery logs using pgx.CopyFrom.
func (p *PostgresStore) BatchInsertDeliveryLogs(ctx context.Context, logs []DeliveryLog) error {
	if len(logs) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(logs))
	for _, l := range logs {
		ts := l.CreatedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		rows = append(rows, []any{
			l.AppID, l.TaskID, l.MsgID, nullString(l.UserID), l.DeviceID,
			l.Channel, l.EventType, nullString(l.ErrorCode), nullString(l.ErrorMsg), l.LatencyMS, ts,
		})
	}
	_, err := p.pool.CopyFrom(
		ctx,
		pgx.Identifier{"delivery_logs"},
		[]string{"app_id", "task_id", "msg_id", "user_id", "device_id", "channel", "event_type", "error_code", "error_msg", "latency_ms", "created_at"},
		pgx.CopyFromRows(rows),
	)
	return mapPGError(err)
}

// InsertWebhookDeadLetter persists a failed webhook delivery into webhook_dead_letters.
func (p *PostgresStore) InsertWebhookDeadLetter(ctx context.Context, dl WebhookDeadLetter) error {
	if len(dl.Payload) == 0 {
		dl.Payload = []byte(`{}`)
	}
	ts := dl.FailedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO webhook_dead_letters (app_id, task_id, msg_id, url, payload, last_error, failed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, dl.AppID, dl.TaskID, dl.MsgID, dl.URL, dl.Payload, dl.LastError, ts)
	return mapPGError(err)
}

// ListWebhookDeadLetters returns recent dead-lettered webhooks (filtered by appID when > 0).
func (p *PostgresStore) ListWebhookDeadLetters(ctx context.Context, appID int64, limit int) ([]WebhookDeadLetter, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows pgx.Rows
		err  error
	)
	if appID > 0 {
		rows, err = p.pool.Query(ctx, `
			SELECT id, app_id, task_id, msg_id, url, payload, last_error, failed_at
			FROM webhook_dead_letters WHERE app_id = $1 ORDER BY failed_at DESC LIMIT $2
		`, appID, limit)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT id, app_id, task_id, msg_id, url, payload, last_error, failed_at
			FROM webhook_dead_letters ORDER BY failed_at DESC LIMIT $1
		`, limit)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []WebhookDeadLetter
	for rows.Next() {
		var dl WebhookDeadLetter
		if err := rows.Scan(&dl.ID, &dl.AppID, &dl.TaskID, &dl.MsgID, &dl.URL, &dl.Payload, &dl.LastError, &dl.FailedAt); err != nil {
			return nil, err
		}
		out = append(out, dl)
	}
	return out, rows.Err()
}

// GetWebhookDeadLetter retrieves a single webhook dead letter by ID.
func (p *PostgresStore) GetWebhookDeadLetter(ctx context.Context, id int64) (WebhookDeadLetter, error) {
	var dl WebhookDeadLetter
	err := p.pool.QueryRow(ctx, `
		SELECT id, app_id, task_id, msg_id, url, payload, last_error, failed_at
		FROM webhook_dead_letters WHERE id = $1
	`, id).Scan(&dl.ID, &dl.AppID, &dl.TaskID, &dl.MsgID, &dl.URL, &dl.Payload, &dl.LastError, &dl.FailedAt)
	if err != nil {
		return WebhookDeadLetter{}, mapPGError(err)
	}
	return dl, nil
}

// DeleteWebhookDeadLetter deletes a webhook dead letter by ID.
func (p *PostgresStore) DeleteWebhookDeadLetter(ctx context.Context, id int64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM webhook_dead_letters WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateAdminUser inserts a new platform admin account.
func (p *PostgresStore) CreateAdminUser(ctx context.Context, u AdminUser) (AdminUser, error) {
	if u.Status == 0 {
		u.Status = 1
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO admin_users (admin_id, username, email, password_hash, totp_secret_enc, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING admin_id, username, COALESCE(email,''), password_hash, totp_secret_enc, status, last_login_at, created_at, updated_at
	`, u.AdminID, u.Username, nullString(u.Email), u.PasswordHash, u.TOTPSecretEnc, u.Status)
	var out AdminUser
	err := row.Scan(&out.AdminID, &out.Username, &out.Email, &out.PasswordHash, &out.TOTPSecretEnc, &out.Status, &out.LastLoginAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetAdminUserByUsername fetches a platform admin by username.
func (p *PostgresStore) GetAdminUserByUsername(ctx context.Context, username string) (AdminUser, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT admin_id, username, COALESCE(email,''), password_hash, totp_secret_enc, status, last_login_at, created_at, updated_at
		FROM admin_users WHERE username = $1 LIMIT 1
	`, username)
	var out AdminUser
	err := row.Scan(&out.AdminID, &out.Username, &out.Email, &out.PasswordHash, &out.TOTPSecretEnc, &out.Status, &out.LastLoginAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetAdminUserByID fetches a platform admin by ID.
func (p *PostgresStore) GetAdminUserByID(ctx context.Context, adminID int64) (AdminUser, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT admin_id, username, COALESCE(email,''), password_hash, totp_secret_enc, status, last_login_at, created_at, updated_at
		FROM admin_users WHERE admin_id = $1 LIMIT 1
	`, adminID)
	var out AdminUser
	err := row.Scan(&out.AdminID, &out.Username, &out.Email, &out.PasswordHash, &out.TOTPSecretEnc, &out.Status, &out.LastLoginAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// ListAdminUsers returns all platform administrators ordered by admin_id.
func (p *PostgresStore) ListAdminUsers(ctx context.Context) ([]AdminUser, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT admin_id, username, COALESCE(email,''), password_hash, totp_secret_enc, status, last_login_at, created_at, updated_at
		FROM admin_users ORDER BY admin_id ASC
	`)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []AdminUser
	for rows.Next() {
		var u AdminUser
		if err := rows.Scan(&u.AdminID, &u.Username, &u.Email, &u.PasswordHash, &u.TOTPSecretEnc, &u.Status, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdateAdminLastLogin updates last_login_at for adminID.
func (p *PostgresStore) UpdateAdminLastLogin(ctx context.Context, adminID int64, at time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE admin_users SET last_login_at = $2, updated_at = NOW() WHERE admin_id = $1`, adminID, at.UTC())
	return mapPGError(err)
}

// UpsertTenantUser creates or updates an OIDC tenant user by (idp_issuer, idp_subject).
func (p *PostgresStore) UpsertTenantUser(ctx context.Context, u TenantUser) (TenantUser, error) {
	if u.Status == 0 {
		u.Status = 1
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO tenant_users (user_id, idp_issuer, idp_subject, email, name, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (idp_issuer, idp_subject) DO UPDATE SET
			email = EXCLUDED.email,
			name = EXCLUDED.name,
			updated_at = NOW()
		RETURNING user_id, idp_issuer, idp_subject, email, name, status, created_at, updated_at
	`, u.UserID, u.IdPIssuer, u.IdPSubject, u.Email, u.Name, u.Status)
	var out TenantUser
	err := row.Scan(&out.UserID, &out.IdPIssuer, &out.IdPSubject, &out.Email, &out.Name, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetTenantUserByID fetches a tenant user by ID.
func (p *PostgresStore) GetTenantUserByID(ctx context.Context, userID int64) (TenantUser, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT user_id, idp_issuer, idp_subject, email, name, status, created_at, updated_at
		FROM tenant_users WHERE user_id = $1 LIMIT 1
	`, userID)
	var out TenantUser
	err := row.Scan(&out.UserID, &out.IdPIssuer, &out.IdPSubject, &out.Email, &out.Name, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// UpsertTenantMembership creates or updates a user's role within a tenant.
func (p *PostgresStore) UpsertTenantMembership(ctx context.Context, m TenantMembership) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO tenant_memberships (tenant_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET role = EXCLUDED.role
	`, m.TenantID, m.UserID, m.Role)
	return mapPGError(err)
}

// ListUserMemberships returns all tenant memberships for userID.
func (p *PostgresStore) ListUserMemberships(ctx context.Context, userID int64) ([]TenantMembership, error) {
	rows, err := p.pool.Query(ctx, `SELECT tenant_id, user_id, role, created_at FROM tenant_memberships WHERE user_id = $1 ORDER BY tenant_id ASC`, userID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []TenantMembership
	for rows.Next() {
		var m TenantMembership
		if err := rows.Scan(&m.TenantID, &m.UserID, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListTenantMembers returns all members of tenantID.
func (p *PostgresStore) ListTenantMembers(ctx context.Context, tenantID int64) ([]TenantMembership, error) {
	rows, err := p.pool.Query(ctx, `SELECT tenant_id, user_id, role, created_at FROM tenant_memberships WHERE tenant_id = $1 ORDER BY user_id ASC`, tenantID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []TenantMembership
	for rows.Next() {
		var m TenantMembership
		if err := rows.Scan(&m.TenantID, &m.UserID, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteTenantMembership removes userID from tenantID.
func (p *PostgresStore) DeleteTenantMembership(ctx context.Context, tenantID, userID int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM tenant_memberships WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID)
	return mapPGError(err)
}

// InsertAuditLog inserts a control-plane audit log record.
func (p *PostgresStore) InsertAuditLog(ctx context.Context, log AuditLog) error {
	if len(log.Diff) == 0 {
		log.Diff = []byte(`{}`)
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_type, actor_id, actor_ip, action, tenant_id, app_id, target, diff)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, log.ActorType, log.ActorID, log.ActorIP, log.Action, log.TenantID, log.AppID, log.Target, log.Diff)
	return mapPGError(err)
}

// ListAuditLogs returns recent audit events (filtered by tenantID when > 0).
func (p *PostgresStore) ListAuditLogs(ctx context.Context, tenantID int64, limit int) ([]AuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	var (
		rows pgx.Rows
		err  error
	)
	if tenantID > 0 {
		rows, err = p.pool.Query(ctx, `
			SELECT id, actor_type, actor_id, actor_ip, action, tenant_id, app_id, target, diff, created_at
			FROM audit_logs WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2
		`, tenantID, limit)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT id, actor_type, actor_id, actor_ip, action, tenant_id, app_id, target, diff, created_at
			FROM audit_logs ORDER BY created_at DESC LIMIT $1
		`, limit)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.ActorType, &a.ActorID, &a.ActorIP, &a.Action, &a.TenantID, &a.AppID, &a.Target, &a.Diff, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
