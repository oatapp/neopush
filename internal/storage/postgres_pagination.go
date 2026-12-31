package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func likePattern(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	return "%" + escapeLike(trimmed) + "%"
}

// CountTenants returns total tenant count.
func (p *PostgresStore) CountTenants(ctx context.Context) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM tenants`).Scan(&n)
	return n, mapPGError(err)
}

// CountApps returns total app count.
func (p *PostgresStore) CountApps(ctx context.Context) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM apps`).Scan(&n)
	return n, mapPGError(err)
}

// CountActiveDevicesByApp returns the count of active devices in appID.
func (p *PostgresStore) CountActiveDevicesByApp(ctx context.Context, appID int64) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM devices WHERE app_id = $1 AND status = 1`, appID).Scan(&n)
	return n, mapPGError(err)
}

// CountPushTasksByApp returns total push task count for appID.
func (p *PostgresStore) CountPushTasksByApp(ctx context.Context, appID int64) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM push_tasks WHERE app_id = $1`, appID).Scan(&n)
	return n, mapPGError(err)
}

// CountWebhookDeadLetters returns dead-lettered webhook count (filtered by appID when > 0).
func (p *PostgresStore) CountWebhookDeadLetters(ctx context.Context, appID int64) (int64, error) {
	var n int64
	var err error
	if appID > 0 {
		err = p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM webhook_dead_letters WHERE app_id = $1`, appID).Scan(&n)
	} else {
		err = p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM webhook_dead_letters`).Scan(&n)
	}
	return n, mapPGError(err)
}

// GetTasksFunnelStats sums rollup funnel counts across taskIDs in a single query.
func (p *PostgresStore) GetTasksFunnelStats(ctx context.Context, appID int64, taskIDs []int64) (map[string]int64, error) {
	out := make(map[string]int64)
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `
		SELECT event_type, COALESCE(SUM(total), 0)::BIGINT
		FROM task_funnel_stats
		WHERE app_id = $1 AND task_id = ANY($2::BIGINT[])
		GROUP BY event_type
	`, appID, taskIDs)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var ev string
		var total int64
		if err := rows.Scan(&ev, &total); err != nil {
			return nil, err
		}
		out[ev] = total
	}
	return out, rows.Err()
}

// ListDevicesPage returns keyset-paginated active devices ordered by device_id ASC.
func (p *PostgresStore) ListDevicesPage(ctx context.Context, appID int64, filter DeviceListFilter, cursor string, limit int) (DevicePage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	conds := []string{"app_id = $1", "status = 1"}
	args := []any{appID}

	if filter.UserID != "" {
		args = append(args, filter.UserID)
		conds = append(conds, fmt.Sprintf("user_id = $%d", len(args)))
	}
	if filter.Platform != "" {
		args = append(args, filter.Platform)
		conds = append(conds, fmt.Sprintf("platform = $%d", len(args)))
	}
	if filter.Vendor != "" {
		args = append(args, filter.Vendor)
		conds = append(conds, fmt.Sprintf("vendor = $%d", len(args)))
	}
	if pat := likePattern(filter.Search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			device_id ILIKE $%d ESCAPE '\' OR
			COALESCE(user_id,'') ILIKE $%d ESCAPE '\' OR
			COALESCE(push_token,'') ILIKE $%d ESCAPE '\' OR
			os_name ILIKE $%d ESCAPE '\' OR
			os_version ILIKE $%d ESCAPE '\' OR
			browser_name ILIKE $%d ESCAPE '\' OR
			device_model ILIKE $%d ESCAPE '\' OR
			COALESCE(app_version,'') ILIKE $%d ESCAPE '\' OR
			sdk_version ILIKE $%d ESCAPE '\' OR
			user_agent ILIKE $%d ESCAPE '\'
		)`, n, n, n, n, n, n, n, n, n, n))
	}
	if cursor != "" {
		args = append(args, cursor)
		conds = append(conds, fmt.Sprintf("device_id > $%d", len(args)))
	}

	args = append(args, limit+1)
	query := `SELECT ` + deviceSelectCols + ` FROM devices WHERE ` + strings.Join(conds, " AND ") +
		fmt.Sprintf(` ORDER BY device_id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return DevicePage{}, mapPGError(err)
	}
	items, err := scanDevices(rows)
	if err != nil {
		return DevicePage{}, mapPGError(err)
	}

	var page DevicePage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = items[len(items)-1].DeviceID
	}
	page.Items = items
	return page, nil
}

// ListPushTasksPage returns keyset-paginated push tasks ordered by (created_at DESC, task_id DESC).
func (p *PostgresStore) ListPushTasksPage(ctx context.Context, appID int64, filter TaskListFilter, cursor string, limit int) (TaskPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return TaskPage{}, err
	}

	conds := []string{"app_id = $1"}
	args := []any{appID}

	if filter.Status != nil {
		args = append(args, int16(*filter.Status))
		conds = append(conds, fmt.Sprintf("status = $%d", len(args)))
	}
	if filter.Source != nil {
		args = append(args, int16(*filter.Source))
		conds = append(conds, fmt.Sprintf("source = $%d", len(args)))
	}
	if pat := likePattern(filter.Search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			task_id::TEXT ILIKE $%d ESCAPE '\' OR
			target_type ILIKE $%d ESCAPE '\' OR
			(CASE source WHEN 1 THEN 'api' WHEN 2 THEN 'web' WHEN 3 THEN 'system' ELSE '' END) ILIKE $%d ESCAPE '\' OR
			COALESCE(biz_msg_id,'') ILIKE $%d ESCAPE '\' OR
			COALESCE(template_code,'') ILIKE $%d ESCAPE '\' OR
			COALESCE(payload->>'title','') ILIKE $%d ESCAPE '\'
		)`, n, n, n, n, n, n))
	}
	if cursor != "" {
		args = append(args, cur.Time, cur.ID)
		conds = append(conds, fmt.Sprintf("(created_at, task_id) < ($%d, $%d)", len(args)-1, len(args)))
	}

	args = append(args, limit+1)
	query := `SELECT ` + taskSelectCols + ` FROM push_tasks WHERE ` + strings.Join(conds, " AND ") +
		fmt.Sprintf(` ORDER BY created_at DESC, task_id DESC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return TaskPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []PushTask
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return TaskPage{}, err
		}
		items = append(items, t)
	}
	if err := rows.Err(); err != nil {
		return TaskPage{}, mapPGError(err)
	}

	var page TaskPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.TaskID)
	}
	page.Items = items
	return page, nil
}

// ListTenantsPage returns keyset-paginated tenants ordered by tenant_id ASC.
func (p *PostgresStore) ListTenantsPage(ctx context.Context, filter TenantListFilter, cursor string, limit int) (TenantPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return TenantPage{}, err
	}

	conds := []string{"1=1"}
	args := []any{}

	if cursor != "" {
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("tenant_id > $%d", len(args)))
	}
	if pat := likePattern(filter.Search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(slug ILIKE $%d ESCAPE '\' OR name ILIKE $%d ESCAPE '\' OR tenant_id::TEXT ILIKE $%d ESCAPE '\')`, n, n, n))
	}

	args = append(args, limit+1)
	query := `SELECT tenant_id, slug, name, sso_config_enc, status, created_at, updated_at FROM tenants WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY tenant_id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return TenantPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []Tenant
	for rows.Next() {
		var t Tenant
		if err := rows.Scan(&t.TenantID, &t.Slug, &t.Name, &t.SSOConfigEnc, &t.Status, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return TenantPage{}, err
		}
		items = append(items, t)
	}
	if err := rows.Err(); err != nil {
		return TenantPage{}, mapPGError(err)
	}

	var page TenantPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = fmt.Sprintf("%d", items[len(items)-1].TenantID)
	}
	page.Items = items
	return page, nil
}

// ListAppsPage returns keyset-paginated applications ordered by app_id ASC.
func (p *PostgresStore) ListAppsPage(ctx context.Context, filter AppListFilter, cursor string, limit int) (AppPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return AppPage{}, err
	}

	conds := []string{"1=1"}
	args := []any{}

	if filter.TenantID > 0 {
		args = append(args, filter.TenantID)
		conds = append(conds, fmt.Sprintf("tenant_id = $%d", len(args)))
	}
	if cursor != "" {
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("app_id > $%d", len(args)))
	}
	if pat := likePattern(filter.Search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(app_key ILIKE $%d ESCAPE '\' OR name ILIKE $%d ESCAPE '\' OR app_id::TEXT ILIKE $%d ESCAPE '\')`, n, n, n))
	}

	args = append(args, limit+1)
	query := `SELECT ` + appSelectCols + ` FROM apps WHERE ` + strings.Join(conds, " AND ") +
		fmt.Sprintf(` ORDER BY app_id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return AppPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return AppPage{}, err
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return AppPage{}, mapPGError(err)
	}

	var page AppPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = fmt.Sprintf("%d", items[len(items)-1].AppID)
	}
	page.Items = items
	return page, nil
}

// ListAdminUsersPage returns keyset-paginated platform admin accounts ordered by admin_id ASC.
func (p *PostgresStore) ListAdminUsersPage(ctx context.Context, search string, cursor string, limit int) (AdminUserPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return AdminUserPage{}, err
	}

	conds := []string{"1=1"}
	args := []any{}

	if cursor != "" {
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("admin_id > $%d", len(args)))
	}
	if pat := likePattern(search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(username ILIKE $%d ESCAPE '\' OR COALESCE(email,'') ILIKE $%d ESCAPE '\' OR admin_id::TEXT ILIKE $%d ESCAPE '\')`, n, n, n))
	}

	args = append(args, limit+1)
	query := `SELECT admin_id, username, COALESCE(email,''), password_hash, totp_secret_enc, status, last_login_at, created_at, updated_at FROM admin_users WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY admin_id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return AdminUserPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []AdminUser
	for rows.Next() {
		var u AdminUser
		if err := rows.Scan(&u.AdminID, &u.Username, &u.Email, &u.PasswordHash, &u.TOTPSecretEnc, &u.Status, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return AdminUserPage{}, err
		}
		items = append(items, u)
	}
	if err := rows.Err(); err != nil {
		return AdminUserPage{}, mapPGError(err)
	}

	var page AdminUserPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = fmt.Sprintf("%d", items[len(items)-1].AdminID)
	}
	page.Items = items
	return page, nil
}

// ListTenantMembersPage returns keyset-paginated tenant memberships ordered by user_id ASC.
func (p *PostgresStore) ListTenantMembersPage(ctx context.Context, tenantID int64, cursor string, limit int) (TenantMemberPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	curID, err := DecodeInt64Cursor(cursor)
	if err != nil {
		return TenantMemberPage{}, err
	}

	conds := []string{"tenant_id = $1"}
	args := []any{tenantID}
	if cursor != "" {
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("user_id > $%d", len(args)))
	}
	args = append(args, limit+1)
	query := `SELECT tenant_id, user_id, role, created_at FROM tenant_memberships WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY user_id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return TenantMemberPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []TenantMembership
	for rows.Next() {
		var m TenantMembership
		if err := rows.Scan(&m.TenantID, &m.UserID, &m.Role, &m.CreatedAt); err != nil {
			return TenantMemberPage{}, err
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return TenantMemberPage{}, mapPGError(err)
	}

	var page TenantMemberPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = fmt.Sprintf("%d", items[len(items)-1].UserID)
	}
	page.Items = items
	return page, nil
}

// ListAuditLogsPage returns keyset-paginated audit logs ordered by (created_at DESC, id DESC).
func (p *PostgresStore) ListAuditLogsPage(ctx context.Context, filter AuditLogFilter, cursor string, limit int) (AuditLogPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return AuditLogPage{}, err
	}

	conds := []string{"1=1"}
	args := []any{}

	if filter.TenantID > 0 {
		args = append(args, filter.TenantID)
		conds = append(conds, fmt.Sprintf("tenant_id = $%d", len(args)))
	}
	if pat := likePattern(filter.Search); pat != "" {
		args = append(args, pat)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(action ILIKE $%d ESCAPE '\' OR target ILIKE $%d ESCAPE '\' OR actor_id::TEXT ILIKE $%d ESCAPE '\' OR actor_ip ILIKE $%d ESCAPE '\')`, n, n, n, n))
	}
	if cursor != "" {
		args = append(args, cur.Time, cur.ID)
		conds = append(conds, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}

	args = append(args, limit+1)
	query := `SELECT id, actor_type, actor_id, actor_ip, action, tenant_id, app_id, target, diff, created_at FROM audit_logs WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return AuditLogPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.ActorType, &a.ActorID, &a.ActorIP, &a.Action, &a.TenantID, &a.AppID, &a.Target, &a.Diff, &a.CreatedAt); err != nil {
			return AuditLogPage{}, err
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return AuditLogPage{}, mapPGError(err)
	}

	var page AuditLogPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.ID)
	}
	page.Items = items
	return page, nil
}

// ListWebhookDeadLettersPage returns keyset-paginated webhook dead letters ordered by (failed_at DESC, id DESC).
func (p *PostgresStore) ListWebhookDeadLettersPage(ctx context.Context, appID int64, cursor string, limit int) (WebhookDLQPage, error) {
	limit = ClampPageLimit(limit, 50, 200)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return WebhookDLQPage{}, err
	}

	conds := []string{"1=1"}
	args := []any{}

	if appID > 0 {
		args = append(args, appID)
		conds = append(conds, fmt.Sprintf("app_id = $%d", len(args)))
	}
	if cursor != "" {
		args = append(args, cur.Time, cur.ID)
		conds = append(conds, fmt.Sprintf("(failed_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}

	args = append(args, limit+1)
	query := `SELECT id, app_id, task_id, msg_id, url, payload, last_error, failed_at FROM webhook_dead_letters WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY failed_at DESC, id DESC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return WebhookDLQPage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []WebhookDeadLetter
	for rows.Next() {
		var dl WebhookDeadLetter
		if err := rows.Scan(&dl.ID, &dl.AppID, &dl.TaskID, &dl.MsgID, &dl.URL, &dl.Payload, &dl.LastError, &dl.FailedAt); err != nil {
			return WebhookDLQPage{}, err
		}
		items = append(items, dl)
	}
	if err := rows.Err(); err != nil {
		return WebhookDLQPage{}, mapPGError(err)
	}

	var page WebhookDLQPage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		page.NextCursor = EncodeTimeIDCursor(last.FailedAt, last.ID)
	}
	page.Items = items
	return page, nil
}

// ListMessageTracePage returns keyset-paginated delivery logs ordered by (created_at ASC, id ASC).
func (p *PostgresStore) ListMessageTracePage(ctx context.Context, appID, msgID int64, since time.Time, cursor string, limit int) (MessageTracePage, error) {
	limit = ClampPageLimit(limit, 100, 500)
	cur, err := DecodeTimeIDCursor(cursor)
	if err != nil {
		return MessageTracePage{}, err
	}

	conds := []string{"app_id = $1", "msg_id = $2", "created_at >= $3"}
	args := []any{appID, msgID, since}
	if cursor != "" {
		args = append(args, cur.Time, cur.ID)
		conds = append(conds, fmt.Sprintf("(created_at, id) > ($%d, $%d)", len(args)-1, len(args)))
	}
	args = append(args, limit+1)
	query := `SELECT id, app_id, task_id, msg_id, COALESCE(user_id,''), device_id,
		channel, event_type, COALESCE(error_code,''), COALESCE(error_msg,''), COALESCE(latency_ms,0), created_at
		FROM delivery_logs WHERE ` + strings.Join(conds, " AND ") +
		fmt.Sprintf(` ORDER BY created_at ASC, id ASC LIMIT $%d`, len(args))

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return MessageTracePage{}, mapPGError(err)
	}
	defer rows.Close()

	var items []DeliveryLog
	for rows.Next() {
		var l DeliveryLog
		if err := rows.Scan(&l.ID, &l.AppID, &l.TaskID, &l.MsgID, &l.UserID, &l.DeviceID,
			&l.Channel, &l.EventType, &l.ErrorCode, &l.ErrorMsg, &l.LatencyMS, &l.CreatedAt); err != nil {
			return MessageTracePage{}, err
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		return MessageTracePage{}, mapPGError(err)
	}

	var page MessageTracePage
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		page.NextCursor = EncodeTimeIDCursor(last.CreatedAt, last.ID)
	}
	page.Items = items
	return page, nil
}
