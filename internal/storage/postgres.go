package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store backed by PostgreSQL 16+ via pgxpool.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore connects to PostgreSQL using dsn with production pool defaults and verifies connectivity.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: parse pgxpool config: %w", err)
	}
	if cfg.MaxConns == 0 || cfg.MaxConns < 16 {
		cfg.MaxConns = 32
	}
	cfg.MinConns = min(cfg.MaxConns, 4)
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = make(map[string]string)
	}
	if _, ok := cfg.ConnConfig.RuntimeParams["statement_timeout"]; !ok {
		cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("storage: open pgxpool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping postgres: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

// Close releases all pooled database connections.
func (p *PostgresStore) Close() {
	if p.pool != nil {
		p.pool.Close()
	}
}

// Pool exposes the underlying pgxpool for integration setup and diagnostics.
func (p *PostgresStore) Pool() *pgxpool.Pool {
	return p.pool
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
	}
	return err
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

const appSelectCols = `
	app_id, tenant_id, app_key, app_secret_enc, app_secret_prev_enc, app_secret_prev_expires_at,
	name, vendor_configs_enc, COALESCE(webhook_url, ''), webhook_secret_enc,
	qps_limit, daily_user_cap, status, created_at, updated_at
`

func scanApp(row pgx.Row) (App, error) {
	var out App
	err := row.Scan(
		&out.AppID, &out.TenantID, &out.AppKey, &out.AppSecretEnc, &out.AppSecretPrevEnc, &out.AppSecretPrevExpiresAt,
		&out.Name, &out.VendorConfigsEnc, &out.WebhookURL, &out.WebhookSecretEnc,
		&out.QPSLimit, &out.DailyUserCap, &out.Status, &out.CreatedAt, &out.UpdatedAt,
	)
	return out, err
}

// CreateApp inserts a new tenant application.
func (p *PostgresStore) CreateApp(ctx context.Context, app App) (App, error) {
	if app.TenantID <= 0 {
		app.TenantID = 1
	}
	if app.QPSLimit <= 0 {
		app.QPSLimit = 5000
	}
	if app.VendorConfigsEnc == nil {
		app.VendorConfigsEnc = []byte{}
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO apps (
			app_id, tenant_id, app_key, app_secret_enc, name,
			vendor_configs_enc, webhook_url, webhook_secret_enc,
			qps_limit, daily_user_cap
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING `+appSelectCols,
		app.AppID, app.TenantID, app.AppKey, app.AppSecretEnc, app.Name,
		app.VendorConfigsEnc, nullString(app.WebhookURL), app.WebhookSecretEnc,
		app.QPSLimit, app.DailyUserCap)

	out, err := scanApp(row)
	if err != nil {
		return App{}, mapPGError(err)
	}
	return out, nil
}

// GetAppByKey returns an enabled app by appKey.
func (p *PostgresStore) GetAppByKey(ctx context.Context, appKey string) (App, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+appSelectCols+` FROM apps WHERE app_key = $1 AND status = 1 LIMIT 1`, appKey)
	out, err := scanApp(row)
	if err != nil {
		return App{}, mapPGError(err)
	}
	return out, nil
}

// GetAppByID returns an app by appID.
func (p *PostgresStore) GetAppByID(ctx context.Context, appID int64) (App, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+appSelectCols+` FROM apps WHERE app_id = $1 LIMIT 1`, appID)
	out, err := scanApp(row)
	if err != nil {
		return App{}, mapPGError(err)
	}
	return out, nil
}

// ListApps returns all apps ordered by app_id.
func (p *PostgresStore) ListApps(ctx context.Context) ([]App, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+appSelectCols+` FROM apps ORDER BY app_id ASC`)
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

// UpdateAppVendorConfigs updates encrypted vendor credentials.
func (p *PostgresStore) UpdateAppVendorConfigs(ctx context.Context, appID int64, enc []byte) error {
	_, err := p.pool.Exec(ctx, `UPDATE apps SET vendor_configs_enc = $2, updated_at = NOW() WHERE app_id = $1`, appID, enc)
	return mapPGError(err)
}

// UpdateAppSecret updates the encrypted AppSecret.
func (p *PostgresStore) UpdateAppSecret(ctx context.Context, appID int64, enc []byte) error {
	_, err := p.pool.Exec(ctx, `UPDATE apps SET app_secret_enc = $2, updated_at = NOW() WHERE app_id = $1`, appID, enc)
	return mapPGError(err)
}

// RegisterDevice transactionally deactivates duplicate tokens on other devices and upserts dev.
func (p *PostgresStore) RegisterDevice(ctx context.Context, dev Device) (Device, error) {
	if dev.Vendor == "" {
		dev.Vendor = "none"
	}
	if dev.Locale == "" {
		dev.Locale = "zh-CN"
	}
	if dev.Timezone == "" {
		dev.Timezone = "UTC"
	}
	tagsProvided := dev.Tags != nil
	if dev.Tags == nil {
		dev.Tags = []string{}
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Device{}, fmt.Errorf("storage: begin register device tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if dev.Vendor != "none" && dev.PushToken != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE devices
			SET status = 0, push_token = NULL, updated_at = NOW()
			WHERE app_id = $1 AND vendor = $2 AND push_token = $3 AND device_id <> $4 AND status = 1
		`, dev.AppID, dev.Vendor, dev.PushToken, dev.DeviceID); err != nil {
			return Device{}, mapPGError(err)
		}
	}

	dev.EnvMeta = normalizeEnvMetaJSON(dev.EnvMeta)
	row := tx.QueryRow(ctx, `
		INSERT INTO devices (
			app_id, device_id, user_id, platform, vendor,
			push_token, web_push_sub, tags, locale, timezone,
			app_version, os_name, os_version, browser_name, browser_version,
			device_model, sdk_version, user_agent, env_meta,
			dnd_start_min, dnd_end_min, status, last_active_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,1,NOW())
		ON CONFLICT (app_id, device_id) DO UPDATE SET
			user_id         = COALESCE(EXCLUDED.user_id, devices.user_id),
			platform        = EXCLUDED.platform,
			vendor          = EXCLUDED.vendor,
			push_token      = CASE WHEN EXCLUDED.vendor = 'none' THEN NULL ELSE COALESCE(EXCLUDED.push_token, devices.push_token) END,
			web_push_sub    = CASE WHEN EXCLUDED.vendor = 'none' THEN NULL ELSE COALESCE(EXCLUDED.web_push_sub, devices.web_push_sub) END,
			tags            = CASE WHEN $22 THEN EXCLUDED.tags ELSE devices.tags END,
			locale          = EXCLUDED.locale,
			timezone        = EXCLUDED.timezone,
			app_version     = COALESCE(EXCLUDED.app_version, devices.app_version),
			os_name         = CASE WHEN EXCLUDED.os_name <> '' THEN EXCLUDED.os_name ELSE devices.os_name END,
			os_version      = CASE WHEN EXCLUDED.os_version <> '' THEN EXCLUDED.os_version ELSE devices.os_version END,
			browser_name    = CASE WHEN EXCLUDED.browser_name <> '' THEN EXCLUDED.browser_name ELSE devices.browser_name END,
			browser_version = CASE WHEN EXCLUDED.browser_version <> '' THEN EXCLUDED.browser_version ELSE devices.browser_version END,
			device_model    = CASE WHEN EXCLUDED.device_model <> '' THEN EXCLUDED.device_model ELSE devices.device_model END,
			sdk_version     = CASE WHEN EXCLUDED.sdk_version <> '' THEN EXCLUDED.sdk_version ELSE devices.sdk_version END,
			user_agent      = CASE WHEN EXCLUDED.user_agent <> '' THEN EXCLUDED.user_agent ELSE devices.user_agent END,
			env_meta        = CASE WHEN EXCLUDED.env_meta <> '{}'::JSONB THEN devices.env_meta || EXCLUDED.env_meta ELSE devices.env_meta END,
			dnd_start_min   = EXCLUDED.dnd_start_min,
			dnd_end_min     = EXCLUDED.dnd_end_min,
			status          = 1,
			last_active_at  = NOW(),
			updated_at      = NOW()
		RETURNING `+deviceSelectCols+`
	`, dev.AppID, dev.DeviceID, nullString(dev.UserID), dev.Platform, dev.Vendor,
		nullString(dev.PushToken), nullableJSON(dev.WebPushSub), dev.Tags, dev.Locale, dev.Timezone,
		nullString(dev.AppVersion), dev.OSName, dev.OSVersion, dev.BrowserName, dev.BrowserVersion,
		dev.DeviceModel, dev.SDKVersion, dev.UserAgent, []byte(dev.EnvMeta),
		dev.DNDStartMin, dev.DNDEndMin, tagsProvided)

	out, err := scanDevice(row)
	if err != nil {
		return Device{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Device{}, fmt.Errorf("storage: commit register device tx: %w", err)
	}
	return out, nil
}

// UpsertConnectedDevice inserts a new active device on WebSocket connect or refreshes connection
// metadata on an existing device without overwriting vendor tokens, web_push_sub, tags, or DND settings.
func (p *PostgresStore) UpsertConnectedDevice(ctx context.Context, dev Device) (Device, error) {
	return p.UpdateConnectedDevice(ctx, ConnectedDeviceUpdate{Device: dev})
}

// UpdateConnectedDevice upserts device metadata from an authenticated WebSocket session,
// optionally updating or clearing offline push tokens (with duplicate deactivation) and DND.
func (p *PostgresStore) UpdateConnectedDevice(ctx context.Context, upd ConnectedDeviceUpdate) (Device, error) {
	norm, platformProvided, localeProvided, timezoneProvided := normalizeConnectedDevice(upd.Device)
	vendorProvided := !upd.ClearPushToken && norm.Vendor != "" && norm.Vendor != "none"
	insertVendor := "none"
	var insertToken string
	var insertWebPushSub json.RawMessage
	if vendorProvided {
		insertVendor = norm.Vendor
		insertToken = norm.PushToken
		insertWebPushSub = norm.WebPushSub
	}
	var insertDNDStart, insertDNDEnd *int16
	if upd.HasDND {
		insertDNDStart = norm.DNDStartMin
		insertDNDEnd = norm.DNDEndMin
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Device{}, fmt.Errorf("storage: begin update connected device tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if vendorProvided && norm.PushToken != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE devices
			SET status = 0, push_token = NULL, updated_at = NOW()
			WHERE app_id = $1 AND vendor = $2 AND push_token = $3 AND device_id <> $4 AND status = 1
		`, norm.AppID, norm.Vendor, norm.PushToken, norm.DeviceID); err != nil {
			return Device{}, mapPGError(err)
		}
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO devices (
			app_id, device_id, user_id, platform, vendor,
			push_token, web_push_sub, tags, locale, timezone, app_version,
			os_name, os_version, browser_name, browser_version,
			device_model, sdk_version, user_agent, env_meta,
			dnd_start_min, dnd_end_min, status, last_active_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,'{}'::TEXT[],$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,1,NOW())
		ON CONFLICT (app_id, device_id) DO UPDATE SET
			user_id         = COALESCE(EXCLUDED.user_id, devices.user_id),
			platform        = CASE WHEN $21 THEN EXCLUDED.platform ELSE devices.platform END,
			vendor          = CASE
			                      WHEN $22 THEN 'none'
			                      WHEN $23 THEN EXCLUDED.vendor
			                      WHEN devices.status = 0 THEN 'none'
			                      ELSE devices.vendor
			                  END,
			push_token      = CASE
			                      WHEN $22 THEN NULL
			                      WHEN $23 THEN EXCLUDED.push_token
			                      WHEN devices.status = 0 THEN NULL
			                      ELSE devices.push_token
			                  END,
			web_push_sub    = CASE
			                      WHEN $22 THEN NULL
			                      WHEN $23 THEN EXCLUDED.web_push_sub
			                      WHEN devices.status = 0 THEN NULL
			                      ELSE devices.web_push_sub
			                  END,
			locale          = CASE WHEN $24 THEN EXCLUDED.locale ELSE devices.locale END,
			timezone        = CASE WHEN $25 THEN EXCLUDED.timezone ELSE devices.timezone END,
			app_version     = COALESCE(EXCLUDED.app_version, devices.app_version),
			os_name         = CASE WHEN EXCLUDED.os_name <> '' THEN EXCLUDED.os_name ELSE devices.os_name END,
			os_version      = CASE WHEN EXCLUDED.os_version <> '' THEN EXCLUDED.os_version ELSE devices.os_version END,
			browser_name    = CASE WHEN EXCLUDED.browser_name <> '' THEN EXCLUDED.browser_name ELSE devices.browser_name END,
			browser_version = CASE WHEN EXCLUDED.browser_version <> '' THEN EXCLUDED.browser_version ELSE devices.browser_version END,
			device_model    = CASE WHEN EXCLUDED.device_model <> '' THEN EXCLUDED.device_model ELSE devices.device_model END,
			sdk_version     = CASE WHEN EXCLUDED.sdk_version <> '' THEN EXCLUDED.sdk_version ELSE devices.sdk_version END,
			user_agent      = CASE WHEN EXCLUDED.user_agent <> '' THEN EXCLUDED.user_agent ELSE devices.user_agent END,
			env_meta        = CASE WHEN EXCLUDED.env_meta <> '{}'::JSONB THEN devices.env_meta || EXCLUDED.env_meta ELSE devices.env_meta END,
			dnd_start_min   = CASE WHEN $26 THEN EXCLUDED.dnd_start_min ELSE devices.dnd_start_min END,
			dnd_end_min     = CASE WHEN $26 THEN EXCLUDED.dnd_end_min ELSE devices.dnd_end_min END,
			status          = 1,
			last_active_at  = NOW(),
			updated_at      = NOW()
		RETURNING `+deviceSelectCols+`
	`, norm.AppID, norm.DeviceID, nullString(norm.UserID), norm.Platform, insertVendor,
		nullString(insertToken), nullableJSON(insertWebPushSub), norm.Locale, norm.Timezone, nullString(norm.AppVersion),
		norm.OSName, norm.OSVersion, norm.BrowserName, norm.BrowserVersion,
		norm.DeviceModel, norm.SDKVersion, norm.UserAgent, []byte(norm.EnvMeta),
		insertDNDStart, insertDNDEnd,
		platformProvided, upd.ClearPushToken, vendorProvided, localeProvided, timezoneProvided, upd.HasDND)

	out, err := scanDevice(row)
	if err != nil {
		return Device{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Device{}, fmt.Errorf("storage: commit update connected device tx: %w", err)
	}
	return out, nil
}

// GetDeviceAnalytics aggregates active devices across environment and channel dimensions in a single-pass GROUPING SETS query.
func (p *PostgresStore) GetDeviceAnalytics(ctx context.Context, appID int64) (DeviceAnalytics, error) {
	rows, err := p.pool.Query(ctx, `
		WITH base AS (
			SELECT
				platform,
				vendor,
				os_name,
				CASE WHEN os_name <> '' THEN btrim(os_name || CASE WHEN os_version <> '' THEN ' ' || os_version ELSE '' END) ELSE '' END AS os_full,
				browser_name,
				COALESCE(app_version, '') AS app_version,
				sdk_version,
				locale,
				timezone
			FROM devices
			WHERE app_id = $1 AND status = 1
		),
		grouped AS (
			SELECT
				CASE
					WHEN GROUPING(platform, os_name, os_full, browser_name, vendor, app_version, sdk_version, locale, timezone) = 511 THEN 'total'
					WHEN GROUPING(platform) = 0 THEN 'platform'
					WHEN GROUPING(os_name) = 0 THEN 'os_name'
					WHEN GROUPING(os_full) = 0 THEN 'os'
					WHEN GROUPING(browser_name) = 0 THEN 'browser'
					WHEN GROUPING(vendor) = 0 THEN 'vendor'
					WHEN GROUPING(app_version) = 0 THEN 'app_version'
					WHEN GROUPING(sdk_version) = 0 THEN 'sdk_version'
					WHEN GROUPING(locale) = 0 THEN 'locale'
					WHEN GROUPING(timezone) = 0 THEN 'timezone'
				END AS dim,
				CASE
					WHEN GROUPING(platform) = 0 THEN platform
					WHEN GROUPING(os_name) = 0 THEN os_name
					WHEN GROUPING(os_full) = 0 THEN os_full
					WHEN GROUPING(browser_name) = 0 THEN browser_name
					WHEN GROUPING(vendor) = 0 THEN vendor
					WHEN GROUPING(app_version) = 0 THEN app_version
					WHEN GROUPING(sdk_version) = 0 THEN sdk_version
					WHEN GROUPING(locale) = 0 THEN locale
					WHEN GROUPING(timezone) = 0 THEN timezone
					ELSE ''
				END AS val,
				COUNT(*)::BIGINT AS cnt
			FROM base
			GROUP BY GROUPING SETS (
				(),
				(platform),
				(os_name),
				(os_full),
				(browser_name),
				(vendor),
				(app_version),
				(sdk_version),
				(locale),
				(timezone)
			)
		),
		filtered AS (
			SELECT dim, val, cnt
			FROM grouped
			WHERE dim = 'total' OR val <> ''
		),
		ranked AS (
			SELECT dim, val, cnt, ROW_NUMBER() OVER (PARTITION BY dim ORDER BY cnt DESC, val ASC) AS rn
			FROM filtered
		)
		SELECT dim, val, cnt FROM ranked WHERE rn <= 20 ORDER BY dim, rn
	`, appID)
	if err != nil {
		return DeviceAnalytics{}, mapPGError(err)
	}
	defer rows.Close()

	res := DeviceAnalytics{
		ByPlatform: []DimCount{},
		ByOSName:   []DimCount{},
		ByOS:       []DimCount{},
		ByBrowser:  []DimCount{},
		ByVendor:   []DimCount{},
		ByAppVer:   []DimCount{},
		BySDKVer:   []DimCount{},
		ByLocale:   []DimCount{},
		ByTimezone: []DimCount{},
	}
	for rows.Next() {
		var dim, val string
		var cnt int64
		if err := rows.Scan(&dim, &val, &cnt); err != nil {
			return DeviceAnalytics{}, mapPGError(err)
		}
		item := DimCount{Name: val, Count: cnt}
		switch dim {
		case "total":
			res.TotalActive = cnt
		case "platform":
			res.ByPlatform = append(res.ByPlatform, item)
		case "os_name":
			res.ByOSName = append(res.ByOSName, item)
		case "os":
			res.ByOS = append(res.ByOS, item)
		case "browser":
			res.ByBrowser = append(res.ByBrowser, item)
		case "vendor":
			res.ByVendor = append(res.ByVendor, item)
		case "app_version":
			res.ByAppVer = append(res.ByAppVer, item)
		case "sdk_version":
			res.BySDKVer = append(res.BySDKVer, item)
		case "locale":
			res.ByLocale = append(res.ByLocale, item)
		case "timezone":
			res.ByTimezone = append(res.ByTimezone, item)
		}
	}
	return res, rows.Err()
}

func nullableJSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func scanDevice(row pgx.Row) (Device, error) {
	var d Device
	err := row.Scan(
		&d.AppID, &d.DeviceID, &d.UserID, &d.Platform, &d.Vendor, &d.PushToken,
		&d.WebPushSub, &d.Tags, &d.Locale, &d.Timezone, &d.AppVersion,
		&d.OSName, &d.OSVersion, &d.BrowserName, &d.BrowserVersion,
		&d.DeviceModel, &d.SDKVersion, &d.UserAgent, &d.EnvMeta,
		&d.DNDStartMin, &d.DNDEndMin, &d.Status, &d.LastActiveAt, &d.CreatedAt, &d.UpdatedAt,
	)
	return d, err
}

func scanDevices(rows pgx.Rows) ([]Device, error) {
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const deviceSelectCols = `
	app_id, device_id, COALESCE(user_id,''), platform, vendor, COALESCE(push_token,''),
	web_push_sub, tags, locale, timezone, COALESCE(app_version,''),
	os_name, os_version, browser_name, browser_version,
	device_model, sdk_version, user_agent, env_meta,
	dnd_start_min, dnd_end_min, status, last_active_at, created_at, updated_at
`

// BindDeviceUser binds deviceID to userID.
func (p *PostgresStore) BindDeviceUser(ctx context.Context, appID int64, deviceID, userID string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE devices SET user_id = $3, last_active_at = NOW(), updated_at = NOW() WHERE app_id = $1 AND device_id = $2`, appID, deviceID, userID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UnbindDeviceUser clears user_id on deviceID.
func (p *PostgresStore) UnbindDeviceUser(ctx context.Context, appID int64, deviceID string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE devices SET user_id = NULL, updated_at = NOW() WHERE app_id = $1 AND device_id = $2`, appID, deviceID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearDevicePushToken clears vendor token metadata on deviceID.
func (p *PostgresStore) ClearDevicePushToken(ctx context.Context, appID int64, deviceID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE devices SET vendor = 'none', push_token = NULL, web_push_sub = NULL, updated_at = NOW() WHERE app_id = $1 AND device_id = $2`, appID, deviceID)
	return mapPGError(err)
}

// DeleteDevice deletes a device record.
func (p *PostgresStore) DeleteDevice(ctx context.Context, appID int64, deviceID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM devices WHERE app_id = $1 AND device_id = $2`, appID, deviceID)
	return mapPGError(err)
}

// DeleteUserData deletes all user devices, inbox messages, sequence cursor, and topic subscriptions.
func (p *PostgresStore) DeleteUserData(ctx context.Context, appID int64, userID string, since time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM devices WHERE app_id = $1 AND user_id = $2`, appID, userID); err != nil {
		return mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_inbox WHERE app_id = $1 AND user_id = $2 AND created_at >= $3`, appID, userID, since); err != nil {
		return mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_seq WHERE app_id = $1 AND user_id = $2`, appID, userID); err != nil {
		return mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM topic_subscriptions WHERE app_id = $1 AND user_id = $2`, appID, userID); err != nil {
		return mapPGError(err)
	}
	return tx.Commit(ctx)
}

// GetDevice returns a device by (appID, deviceID).
func (p *PostgresStore) GetDevice(ctx context.Context, appID int64, deviceID string) (Device, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deviceSelectCols+` FROM devices WHERE app_id = $1 AND device_id = $2 LIMIT 1`, appID, deviceID)
	d, err := scanDevice(row)
	return d, mapPGError(err)
}

// ListActiveDevicesByUser lists active devices bound to userID.
func (p *PostgresStore) ListActiveDevicesByUser(ctx context.Context, appID int64, userID string) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+deviceSelectCols+` FROM devices WHERE app_id = $1 AND user_id = $2 AND status = 1 ORDER BY device_id ASC`, appID, userID)
	if err != nil {
		return nil, mapPGError(err)
	}
	return scanDevices(rows)
}

// ListActiveDevicesByUsers lists active devices bound to any user in userIDs.
func (p *PostgresStore) ListActiveDevicesByUsers(ctx context.Context, appID int64, userIDs []string) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+deviceSelectCols+` FROM devices WHERE app_id = $1 AND user_id = ANY($2::TEXT[]) AND status = 1 ORDER BY device_id ASC`, appID, userIDs)
	if err != nil {
		return nil, mapPGError(err)
	}
	return scanDevices(rows)
}

// ListActiveDevicesByApp lists keyset-paginated active devices in appID.
func (p *PostgresStore) ListActiveDevicesByApp(ctx context.Context, appID int64, lastDeviceID string, limit int) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+deviceSelectCols+` FROM devices WHERE app_id = $1 AND status = 1 AND device_id > $2 ORDER BY device_id ASC LIMIT $3`, appID, lastDeviceID, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	return scanDevices(rows)
}

// MarkDeviceTokenInvalid marks devices matching (appID, vendor, token) invalid.
func (p *PostgresStore) MarkDeviceTokenInvalid(ctx context.Context, appID int64, vendor, token string) error {
	_, err := p.pool.Exec(ctx, `UPDATE devices SET status = 0, updated_at = NOW() WHERE app_id = $1 AND vendor = $2 AND push_token = $3 AND status = 1`, appID, vendor, token)
	return mapPGError(err)
}

// UpdateDeviceTags replaces tags on a device.
func (p *PostgresStore) UpdateDeviceTags(ctx context.Context, appID int64, deviceID string, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	tag, err := p.pool.Exec(ctx, `UPDATE devices SET tags = $3, updated_at = NOW() WHERE app_id = $1 AND device_id = $2`, appID, deviceID, tags)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListActiveDevicesByTagFilter queries active devices matching all/any/not tag conditions with keyset pagination.
func (p *PostgresStore) ListActiveDevicesByTagFilter(ctx context.Context, appID int64, filter TagFilter, lastDeviceID string, limit int) ([]Device, error) {
	allTags := filter.All
	if allTags == nil {
		allTags = []string{}
	}
	anyTags := filter.Any
	if anyTags == nil {
		anyTags = []string{}
	}
	notTags := filter.Not
	if notTags == nil {
		notTags = []string{}
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+deviceSelectCols+`
		FROM devices
		WHERE app_id = $1
		  AND status = 1
		  AND (cardinality($2::TEXT[]) = 0 OR tags @> $2::TEXT[])
		  AND (cardinality($3::TEXT[]) = 0 OR tags && $3::TEXT[])
		  AND (cardinality($4::TEXT[]) = 0 OR NOT (tags && $4::TEXT[]))
		  AND device_id > $5
		ORDER BY device_id ASC
		LIMIT $6
	`, appID, allTags, anyTags, notTags, lastDeviceID, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	return scanDevices(rows)
}

// ListActiveDevicesByTimezone returns keyset-paginated active devices in timezone.
func (p *PostgresStore) ListActiveDevicesByTimezone(ctx context.Context, appID int64, timezone, lastDeviceID string, limit int) ([]Device, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+deviceSelectCols+`
		FROM devices
		WHERE app_id = $1 AND status = 1 AND timezone = $2 AND device_id > $3
		ORDER BY device_id ASC LIMIT $4
	`, appID, timezone, lastDeviceID, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	return scanDevices(rows)
}

// ListDistinctActiveTimezones returns sorted distinct timezones for active devices in appID.
func (p *PostgresStore) ListDistinctActiveTimezones(ctx context.Context, appID int64) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT timezone FROM devices WHERE app_id = $1 AND status = 1 ORDER BY timezone ASC`, appID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var tz string
		if err := rows.Scan(&tz); err != nil {
			return nil, err
		}
		out = append(out, tz)
	}
	return out, rows.Err()
}

// UpsertTemplate creates or updates a localized template.
func (p *PostgresStore) UpsertTemplate(ctx context.Context, tpl Template) (Template, error) {
	if len(tpl.ExtraTpl) == 0 {
		tpl.ExtraTpl = []byte(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO templates (app_id, template_code, locale, title_tpl, body_tpl, extra_tpl)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (app_id, template_code, locale) DO UPDATE SET
			title_tpl = EXCLUDED.title_tpl,
			body_tpl  = EXCLUDED.body_tpl,
			extra_tpl = EXCLUDED.extra_tpl,
			version   = templates.version + 1,
			updated_at = NOW()
		RETURNING app_id, template_code, locale, title_tpl, body_tpl, extra_tpl, version, created_at, updated_at
	`, tpl.AppID, tpl.TemplateCode, tpl.Locale, tpl.TitleTpl, tpl.BodyTpl, tpl.ExtraTpl)

	var out Template
	err := row.Scan(&out.AppID, &out.TemplateCode, &out.Locale, &out.TitleTpl, &out.BodyTpl, &out.ExtraTpl, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

// GetTemplate fetches a localized template.
func (p *PostgresStore) GetTemplate(ctx context.Context, appID int64, code, locale string) (Template, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT app_id, template_code, locale, title_tpl, body_tpl, extra_tpl, version, created_at, updated_at
		FROM templates WHERE app_id = $1 AND template_code = $2 AND locale = $3 LIMIT 1
	`, appID, code, locale)
	var out Template
	err := row.Scan(&out.AppID, &out.TemplateCode, &out.Locale, &out.TitleTpl, &out.BodyTpl, &out.ExtraTpl, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	return out, mapPGError(err)
}

const taskSelectCols = `
	task_id, app_id, COALESCE(biz_msg_id,''), target_type, target_expr, source,
	COALESCE(template_code,''), payload, qos, COALESCE(collapse_key,''), ttl_sec,
	schedule_at, respect_timezone, rate_limit_qps, status,
	COALESCE(claimed_by,''), lease_until, COALESCE(cursor_last_id,''), COALESCE(actor_id,0),
	created_at, updated_at
`

func scanTask(row pgx.Row) (PushTask, error) {
	var t PushTask
	err := row.Scan(
		&t.TaskID, &t.AppID, &t.BizMsgID, &t.TargetType, &t.TargetExpr, &t.Source,
		&t.TemplateCode, &t.Payload, &t.QoS, &t.CollapseKey, &t.TTLSec,
		&t.ScheduleAt, &t.RespectTimezone, &t.RateLimitQPS, &t.Status,
		&t.ClaimedBy, &t.LeaseUntil, &t.CursorLastID, &t.ActorID,
		&t.CreatedAt, &t.UpdatedAt,
	)
	return t, err
}

// CreatePushTask inserts a push task.
func (p *PostgresStore) CreatePushTask(ctx context.Context, task PushTask) (PushTask, error) {
	if task.TTLSec <= 0 {
		task.TTLSec = 86400
	}
	if task.Source == 0 {
		task.Source = TaskSourceAPI
	}
	var actorID any
	if task.ActorID > 0 {
		actorID = task.ActorID
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO push_tasks (
			task_id, app_id, biz_msg_id, target_type, target_expr, source,
			template_code, payload, qos, collapse_key, ttl_sec,
			schedule_at, respect_timezone, rate_limit_qps, status, actor_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		RETURNING `+taskSelectCols,
		task.TaskID, task.AppID, nullString(task.BizMsgID), task.TargetType, task.TargetExpr, int16(task.Source),
		nullString(task.TemplateCode), task.Payload, task.QoS, nullString(task.CollapseKey), task.TTLSec,
		task.ScheduleAt, task.RespectTimezone, task.RateLimitQPS, int16(task.Status), actorID,
	)
	out, err := scanTask(row)
	return out, mapPGError(err)
}

// GetPushTask fetches a push task by (appID, taskID).
func (p *PostgresStore) GetPushTask(ctx context.Context, appID, taskID int64) (PushTask, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+taskSelectCols+` FROM push_tasks WHERE app_id = $1 AND task_id = $2 LIMIT 1`, appID, taskID)
	out, err := scanTask(row)
	return out, mapPGError(err)
}

// ListPushTasks lists recent push tasks for appID.
func (p *PostgresStore) ListPushTasks(ctx context.Context, appID int64, limit int) ([]PushTask, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+taskSelectCols+` FROM push_tasks WHERE app_id = $1 ORDER BY created_at DESC LIMIT $2`, appID, limit)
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

// ClaimDueScheduledTasks atomically claims due non-timezone scheduled tasks using FOR UPDATE SKIP LOCKED.
func (p *PostgresStore) ClaimDueScheduledTasks(ctx context.Context, now time.Time, limit int) ([]PushTask, error) {
	rows, err := p.pool.Query(ctx, `
		UPDATE push_tasks
		SET status = 1, updated_at = NOW()
		WHERE task_id IN (
			SELECT task_id FROM push_tasks
			WHERE status = 0 AND respect_timezone = FALSE AND schedule_at IS NOT NULL AND schedule_at <= $1
			ORDER BY schedule_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING `+taskSelectCols, now, limit)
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

// UpdatePushTaskStatusCAS performs a compare-and-swap status update on push_tasks.
func (p *PostgresStore) UpdatePushTaskStatusCAS(ctx context.Context, taskID int64, expected, next TaskStatus) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE push_tasks SET status = $3, updated_at = NOW() WHERE task_id = $1 AND status = $2`, taskID, int16(expected), int16(next))
	if err != nil {
		return false, mapPGError(err)
	}
	return tag.RowsAffected() > 0, nil
}

// CreateTaskTimezoneRun inserts a per-timezone schedule slice.
func (p *PostgresStore) CreateTaskTimezoneRun(ctx context.Context, run TaskTimezoneRun) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO push_task_timezone_runs (task_id, app_id, timezone, fire_at, status)
		VALUES ($1, $2, $3, $4, 0)
		ON CONFLICT (task_id, timezone) DO NOTHING
	`, run.TaskID, run.AppID, run.Timezone, run.FireAt)
	return mapPGError(err)
}

// ClaimDueTimezoneRuns atomically claims due timezone runs using FOR UPDATE SKIP LOCKED.
func (p *PostgresStore) ClaimDueTimezoneRuns(ctx context.Context, now time.Time, limit int) ([]TaskTimezoneRun, error) {
	rows, err := p.pool.Query(ctx, `
		UPDATE push_task_timezone_runs
		SET status = 1, updated_at = NOW()
		WHERE (task_id, timezone) IN (
			SELECT task_id, timezone FROM push_task_timezone_runs
			WHERE status = 0 AND fire_at <= $1
			ORDER BY fire_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING task_id, app_id, timezone, fire_at, status, created_at, updated_at
	`, now, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []TaskTimezoneRun
	for rows.Next() {
		var r TaskTimezoneRun
		if err := rows.Scan(&r.TaskID, &r.AppID, &r.Timezone, &r.FireAt, &r.Status, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateTaskTimezoneRunStatusCAS performs a CAS status update on a timezone run.
func (p *PostgresStore) UpdateTaskTimezoneRunStatusCAS(ctx context.Context, taskID int64, tz string, expected, next TimezoneRunStatus) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE push_task_timezone_runs
		SET status = $4, updated_at = NOW()
		WHERE task_id = $1 AND timezone = $2 AND status = $3
	`, taskID, tz, int16(expected), int16(next))
	if err != nil {
		return false, mapPGError(err)
	}
	return tag.RowsAffected() > 0, nil
}

// CountRemainingTimezoneRuns counts pending or running timezone runs for taskID.
func (p *PostgresStore) CountRemainingTimezoneRuns(ctx context.Context, taskID int64) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*)::BIGINT FROM push_task_timezone_runs WHERE task_id = $1 AND status IN (0, 1)`, taskID).Scan(&n)
	return n, mapPGError(err)
}

// NextUserInboxSeq atomically allocates the next monotonic inbox_seq via user_seq.
func (p *PostgresStore) NextUserInboxSeq(ctx context.Context, appID int64, userID string) (int64, error) {
	var seq int64
	err := p.pool.QueryRow(ctx, `
		INSERT INTO user_seq (app_id, user_id, last_seq, updated_at)
		VALUES ($1, $2, 1, NOW())
		ON CONFLICT (app_id, user_id) DO UPDATE SET
			last_seq = user_seq.last_seq + 1,
			updated_at = NOW()
		RETURNING last_seq
	`, appID, userID).Scan(&seq)
	return seq, mapPGError(err)
}

// GetUserLatestInboxSeq returns the O(1) latest inbox_seq from user_seq.
func (p *PostgresStore) GetUserLatestInboxSeq(ctx context.Context, appID int64, userID string) (int64, error) {
	var seq int64
	err := p.pool.QueryRow(ctx, `SELECT COALESCE((SELECT last_seq FROM user_seq WHERE app_id = $1 AND user_id = $2), 0)::BIGINT`, appID, userID).Scan(&seq)
	return seq, mapPGError(err)
}

// InsertInboxMessage inserts a QoS 1 message into partitioned user_inbox.
func (p *PostgresStore) InsertInboxMessage(ctx context.Context, msg InboxMessage) (InboxMessage, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO user_inbox (
			app_id, user_id, inbox_seq, msg_id, task_id,
			target_device_id, collapse_key, payload, expire_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING app_id, user_id, inbox_seq, msg_id, task_id, COALESCE(target_device_id,''),
		          COALESCE(collapse_key,''), payload, fallback_devices, revoked, expire_at, created_at
	`, msg.AppID, msg.UserID, msg.InboxSeq, msg.MsgID, msg.TaskID,
		nullString(msg.TargetDeviceID), nullString(msg.CollapseKey), msg.Payload, msg.ExpireAt)

	var out InboxMessage
	err := row.Scan(&out.AppID, &out.UserID, &out.InboxSeq, &out.MsgID, &out.TaskID, &out.TargetDeviceID,
		&out.CollapseKey, &out.Payload, &out.FallbackDevices, &out.Revoked, &out.ExpireAt, &out.CreatedAt)
	return out, mapPGError(err)
}

// SyncUserInbox reads missed QoS 1 messages with partition pruning, target_device_id filter, and fallback_devices exclusion.
func (p *PostgresStore) SyncUserInbox(ctx context.Context, appID int64, userID string, afterSeq int64, since time.Time, deviceID string, limit int) ([]InboxMessage, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT app_id, user_id, inbox_seq, msg_id, task_id, COALESCE(target_device_id,''),
		       COALESCE(collapse_key,''), payload, fallback_devices, revoked, expire_at, created_at
		FROM user_inbox
		WHERE app_id = $1
		  AND user_id = $2
		  AND inbox_seq > $3
		  AND created_at >= $4
		  AND (target_device_id IS NULL OR target_device_id = $5::TEXT)
		  AND NOT ($5::TEXT = ANY(fallback_devices))
		  AND revoked = FALSE
		  AND expire_at > NOW()
		ORDER BY inbox_seq ASC
		LIMIT $6
	`, appID, userID, afterSeq, since, deviceID, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []InboxMessage
	for rows.Next() {
		var m InboxMessage
		if err := rows.Scan(&m.AppID, &m.UserID, &m.InboxSeq, &m.MsgID, &m.TaskID, &m.TargetDeviceID,
			&m.CollapseKey, &m.Payload, &m.FallbackDevices, &m.Revoked, &m.ExpireAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MarkInboxFallbackDevice records deviceID in fallback_devices with partition pruning.
func (p *PostgresStore) MarkInboxFallbackDevice(ctx context.Context, appID, msgID int64, deviceID string, since time.Time) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE user_inbox
		SET fallback_devices = array_append(fallback_devices, $3::TEXT)
		WHERE app_id = $1 AND msg_id = $2 AND created_at >= $4 AND NOT ($3::TEXT = ANY(fallback_devices))
	`, appID, msgID, deviceID, since)
	return mapPGError(err)
}

// RevokeInboxMessage marks matching inbox messages as revoked with partition pruning.
func (p *PostgresStore) RevokeInboxMessage(ctx context.Context, appID, msgID int64, since time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE user_inbox SET revoked = TRUE WHERE app_id = $1 AND msg_id = $2 AND created_at >= $3`, appID, msgID, since)
	return mapPGError(err)
}

// SubscribeTopic persists a user's topic subscription.
func (p *PostgresStore) SubscribeTopic(ctx context.Context, appID int64, topic, userID string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO topic_subscriptions (app_id, topic, user_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, appID, topic, userID)
	return mapPGError(err)
}

// UnsubscribeTopic deletes a user's topic subscription.
func (p *PostgresStore) UnsubscribeTopic(ctx context.Context, appID int64, topic, userID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM topic_subscriptions WHERE app_id = $1 AND topic = $2 AND user_id = $3`, appID, topic, userID)
	return mapPGError(err)
}

// ListUserTopics returns all topics subscribed by userID.
func (p *PostgresStore) ListUserTopics(ctx context.Context, appID int64, userID string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT topic FROM topic_subscriptions WHERE app_id = $1 AND user_id = $2 ORDER BY topic ASC`, appID, userID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListTopicUsers returns keyset-paginated user IDs subscribed to topic.
func (p *PostgresStore) ListTopicUsers(ctx context.Context, appID int64, topic, lastUserID string, limit int) ([]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT user_id FROM topic_subscriptions
		WHERE app_id = $1 AND topic = $2 AND user_id > $3
		ORDER BY user_id ASC LIMIT $4
	`, appID, topic, lastUserID, limit)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// InsertDeliveryLog appends a delivery trace event.
func (p *PostgresStore) InsertDeliveryLog(ctx context.Context, log DeliveryLog) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO delivery_logs (
			app_id, task_id, msg_id, user_id, device_id,
			channel, event_type, error_code, error_msg, latency_ms
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, log.AppID, log.TaskID, log.MsgID, nullString(log.UserID), log.DeviceID,
		log.Channel, log.EventType, nullString(log.ErrorCode), nullString(log.ErrorMsg), log.LatencyMS)
	return mapPGError(err)
}

// ListMessageTrace returns delivery logs for msgID since the partition-pruning threshold.
func (p *PostgresStore) ListMessageTrace(ctx context.Context, appID, msgID int64, since time.Time) ([]DeliveryLog, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, app_id, task_id, msg_id, COALESCE(user_id,''), device_id,
		       channel, event_type, COALESCE(error_code,''), COALESCE(error_msg,''), COALESCE(latency_ms,0), created_at
		FROM delivery_logs
		WHERE app_id = $1 AND msg_id = $2 AND created_at >= $3
		ORDER BY created_at ASC
	`, appID, msgID, since)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []DeliveryLog
	for rows.Next() {
		var l DeliveryLog
		if err := rows.Scan(&l.ID, &l.AppID, &l.TaskID, &l.MsgID, &l.UserID, &l.DeviceID,
			&l.Channel, &l.EventType, &l.ErrorCode, &l.ErrorMsg, &l.LatencyMS, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AddTaskFunnelCount increments the task_funnel_stats rollup counter.
func (p *PostgresStore) AddTaskFunnelCount(ctx context.Context, appID, taskID int64, eventType string, delta int64) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO task_funnel_stats (app_id, task_id, event_type, total, updated_at)
		VALUES ($1,$2,$3,$4,NOW())
		ON CONFLICT (app_id, task_id, event_type) DO UPDATE SET
			total = task_funnel_stats.total + EXCLUDED.total,
			updated_at = NOW()
	`, appID, taskID, eventType, delta)
	return mapPGError(err)
}

// GetTaskFunnelStats reads rollup counts from task_funnel_stats.
func (p *PostgresStore) GetTaskFunnelStats(ctx context.Context, appID, taskID int64) (map[string]int64, error) {
	rows, err := p.pool.Query(ctx, `SELECT event_type, total FROM task_funnel_stats WHERE app_id = $1 AND task_id = $2`, appID, taskID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make(map[string]int64)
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

// EnsurePartitionsAhead creates daily partitions for user_inbox and delivery_logs up to daysAhead.
func (p *PostgresStore) EnsurePartitionsAhead(ctx context.Context, daysAhead int) error {
	_, err := p.pool.Exec(ctx, `SELECT ensure_partitions_ahead($1)`, daysAhead)
	return mapPGError(err)
}

// DropExpiredPartitions drops daily partitions older than retainDays across all partitioned tables.
// Audit logs are retained for at least 90 days.
func (p *PostgresStore) DropExpiredPartitions(ctx context.Context, retainDays int) (int, error) {
	var d1, d2, d3 int
	if err := p.pool.QueryRow(ctx, `SELECT drop_expired_partitions('user_inbox', $1)`, retainDays).Scan(&d1); err != nil {
		return 0, mapPGError(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT drop_expired_partitions('delivery_logs', $1)`, retainDays).Scan(&d2); err != nil {
		return d1, mapPGError(err)
	}
	auditRetain := max(retainDays, 90)
	if err := p.pool.QueryRow(ctx, `SELECT drop_expired_partitions('audit_logs', $1)`, auditRetain).Scan(&d3); err != nil {
		return d1 + d2, mapPGError(err)
	}
	return d1 + d2 + d3, nil
}

// CheckDefaultPartitionsNonEmpty checks whether any DEFAULT partition contains rows.
func (p *PostgresStore) CheckDefaultPartitionsNonEmpty(ctx context.Context) (PartitionHealth, error) {
	var h PartitionHealth
	err := p.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM user_inbox_default LIMIT 1),
		       EXISTS (SELECT 1 FROM delivery_logs_default LIMIT 1),
		       EXISTS (SELECT 1 FROM audit_logs_default LIMIT 1)
	`).Scan(&h.InboxDefaultNonEmpty, &h.LogsDefaultNonEmpty, &h.AuditLogsDefaultNonEmpty)
	return h, mapPGError(err)
}
