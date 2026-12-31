-- NeoPush Full Database Schema (PostgreSQL 16+)
-- Schema Version: 6
--
-- Consolidated snapshot matching internal/storage/migrations/000001..000006.
-- NOTE: Runtime migrations are executed exclusively via `neopush migrate up`
-- (using embedded internal/storage/migrations/*.up.sql). Keep this file in sync
-- whenever adding or modifying a migration (enforced by TestSchemaSQLMatchesMigrations).
--
-- This file is also valid standalone DDL for initializing a fresh database or
-- inspecting the complete structure without replaying incremental migrations.

CREATE EXTENSION IF NOT EXISTS btree_gin;

-- ============================================================================
-- 0. Migration Version Tracking (created by migrate.go)
-- ============================================================================
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INT PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- 1. Tenants (1:N Tenant -> Apps) & Multi-Tenant Applications
-- ============================================================================
CREATE TABLE tenants (
    tenant_id      BIGINT PRIMARY KEY,
    slug           VARCHAR(64) NOT NULL UNIQUE,
    name           VARCHAR(128) NOT NULL,
    -- AES-256-GCM encrypted JSON for optional per-tenant OIDC SSO configuration.
    sso_config_enc BYTEA NOT NULL DEFAULT ''::BYTEA,
    status         SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:active 0:suspended
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Seed default tenant so existing or bootstrapped apps satisfy apps.tenant_id FK.
INSERT INTO tenants (tenant_id, slug, name, status)
VALUES (1, 'default', 'Default Tenant', 1)
ON CONFLICT (tenant_id) DO NOTHING;

CREATE TABLE apps (
    app_id                     BIGINT PRIMARY KEY,
    tenant_id                  BIGINT NOT NULL DEFAULT 1 REFERENCES tenants (tenant_id) ON DELETE RESTRICT,
    app_key                    VARCHAR(64) NOT NULL UNIQUE,
    -- AES-256-GCM encrypted AppSecret (version-prefixed), used for S2S HMAC-SHA256 & client JWT HS256.
    app_secret_enc             BYTEA NOT NULL,
    -- Previous AppSecret retained during zero-downtime dual-secret rotation grace window.
    app_secret_prev_enc        BYTEA,
    app_secret_prev_expires_at TIMESTAMPTZ,
    name                       VARCHAR(128) NOT NULL,
    -- AES-256-GCM encrypted JSON storing APNs (.p8), FCM, Web Push VAPID, HMS, and Xiaomi credentials.
    vendor_configs_enc         BYTEA NOT NULL DEFAULT ''::BYTEA,
    webhook_url                TEXT,
    webhook_secret_enc         BYTEA,
    qps_limit                  INT NOT NULL DEFAULT 5000 CHECK (qps_limit > 0),
    daily_user_cap             INT NOT NULL DEFAULT 20 CHECK (daily_user_cap >= 0),
    status                     SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:enabled 0:disabled
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_apps_tenant_id
    ON apps (tenant_id);

CREATE INDEX idx_apps_tenant_app_id
    ON apps (tenant_id, app_id ASC);

-- ============================================================================
-- 2. Isolated Platform Admin & Tenant Portal Identities + RBAC
-- ============================================================================
CREATE TABLE admin_users (
    admin_id        BIGINT PRIMARY KEY,
    username        VARCHAR(64) NOT NULL UNIQUE,
    email           VARCHAR(128) UNIQUE,
    password_hash   TEXT NOT NULL,
    totp_secret_enc BYTEA,
    status          SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:active 0:disabled
    last_login_at   TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE tenant_users (
    user_id     BIGINT PRIMARY KEY,
    idp_issuer  TEXT NOT NULL,
    idp_subject TEXT NOT NULL,
    email       VARCHAR(128) NOT NULL,
    name        VARCHAR(128) NOT NULL DEFAULT '',
    status      SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:active 0:disabled
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (idp_issuer, idp_subject)
);

CREATE TABLE tenant_memberships (
    tenant_id  BIGINT NOT NULL REFERENCES tenants (tenant_id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES tenant_users (user_id) ON DELETE CASCADE,
    role       VARCHAR(16) NOT NULL CHECK (role IN ('owner', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id)
);

CREATE INDEX idx_tenant_memberships_user
    ON tenant_memberships (user_id);

-- ============================================================================
-- 3. Devices, Push Tokens, Environment Telemetry & Tags
-- ============================================================================
CREATE TABLE devices (
    app_id          BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    device_id       VARCHAR(64) NOT NULL,
    user_id         VARCHAR(64), -- NULL for anonymous devices (device/tag/broadcast QoS 0 only)
    platform        VARCHAR(16) NOT NULL CHECK (platform IN ('web', 'ios', 'android')),
    -- Validated in application layer by Provider registry (none/webpush/apns/fcm/hms/xiaomi, etc.).
    vendor          VARCHAR(32) NOT NULL DEFAULT 'none' CHECK (vendor ~ '^[a-z0-9_-]+$'),
    push_token      TEXT,
    -- Web Push subscription object: {"endpoint": "...", "keys": {"p256dh": "...", "auth": "..."}}
    web_push_sub    JSONB,
    -- Indexed via (app_id, tags) btree_gin composite index for multi-tenant tag targeting.
    tags            TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    locale          VARCHAR(16) NOT NULL DEFAULT 'zh-CN',
    timezone        VARCHAR(64) NOT NULL DEFAULT 'UTC',
    app_version     VARCHAR(32),
    -- Structured client environment telemetry (migration 000003).
    os_name         VARCHAR(32) NOT NULL DEFAULT '',
    os_version      VARCHAR(32) NOT NULL DEFAULT '',
    browser_name    VARCHAR(32) NOT NULL DEFAULT '',
    browser_version VARCHAR(32) NOT NULL DEFAULT '',
    device_model    VARCHAR(64) NOT NULL DEFAULT '',
    sdk_version     VARCHAR(32) NOT NULL DEFAULT '',
    user_agent      TEXT NOT NULL DEFAULT '',
    env_meta        JSONB NOT NULL DEFAULT '{}'::JSONB,
    -- Do-Not-Disturb window in local minutes from midnight (0..1439); NULL disables DND.
    dnd_start_min   SMALLINT CHECK (dnd_start_min BETWEEN 0 AND 1439),
    dnd_end_min     SMALLINT CHECK (dnd_end_min BETWEEN 0 AND 1439),
    status          SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:active 0:invalid token
    last_active_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, device_id)
);

-- Hot path: fetch active devices for a user (single push & multi-device sync).
CREATE INDEX idx_devices_app_user_active
    ON devices (app_id, user_id)
    WHERE status = 1 AND user_id IS NOT NULL;

-- Partial unique index prevents duplicate active registrations of the same vendor token.
CREATE UNIQUE INDEX uidx_devices_app_vendor_token_active
    ON devices (app_id, vendor, push_token)
    WHERE status = 1 AND push_token IS NOT NULL AND push_token <> '';

-- Multi-tenant tag targeting composite GIN index.
CREATE INDEX idx_devices_tags_gin
    ON devices USING GIN (app_id, tags)
    WHERE status = 1;

-- Timezone-grouped scheduled delivery lookup.
CREATE INDEX idx_devices_app_timezone
    ON devices (app_id, timezone)
    WHERE status = 1;

-- Device environment analytics breakdown index.
CREATE INDEX idx_devices_app_env
    ON devices (app_id, platform, os_name, browser_name)
    WHERE status = 1;

-- Keyset pagination indexes for active device lists.
CREATE INDEX idx_devices_app_active_id
    ON devices (app_id, device_id ASC)
    WHERE status = 1;

CREATE INDEX idx_devices_app_platform_active_id
    ON devices (app_id, platform, device_id ASC)
    WHERE status = 1;

CREATE INDEX idx_devices_app_vendor_active_id
    ON devices (app_id, vendor, device_id ASC)
    WHERE status = 1;

-- ============================================================================
-- 4. Localized Message Templates
-- ============================================================================
CREATE TABLE templates (
    app_id        BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    template_code VARCHAR(64) NOT NULL,
    locale        VARCHAR(16) NOT NULL DEFAULT 'zh-CN',
    title_tpl     TEXT NOT NULL,
    body_tpl      TEXT NOT NULL,
    extra_tpl     JSONB NOT NULL DEFAULT '{}'::JSONB,
    version       INT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, template_code, locale)
);

-- ============================================================================
-- 5. Push Tasks & Per-Timezone Sub-Tasks (with Leases & Resumable Cursors)
-- ============================================================================
CREATE TABLE push_tasks (
    task_id          BIGINT PRIMARY KEY, -- Snowflake ID
    app_id           BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    biz_msg_id       VARCHAR(128),       -- Caller idempotency key
    target_type      VARCHAR(16) NOT NULL CHECK (target_type IN ('user', 'device', 'topic', 'tag', 'broadcast')),
    target_expr      JSONB NOT NULL,     -- ID array or tag filter {"all": [...], "any": [...], "not": [...]}
    template_code    VARCHAR(64),
    payload          JSONB NOT NULL,     -- title, body, rich media, deep_link, extra, vars
    -- Single/small batch defaults to QoS 1; topic/tag/broadcast default to QoS 0 + offline channels.
    qos              SMALLINT NOT NULL DEFAULT 1 CHECK (qos IN (0, 1)),
    collapse_key     VARCHAR(64),
    ttl_sec          INT NOT NULL DEFAULT 86400 CHECK (ttl_sec > 0),
    schedule_at      TIMESTAMPTZ,        -- NULL = immediate; PostgreSQL is authoritative schedule source
    respect_timezone BOOLEAN NOT NULL DEFAULT FALSE,
    rate_limit_qps   INT NOT NULL DEFAULT 0 CHECK (rate_limit_qps >= 0),
    -- 0:pending 1:running 2:completed 3:cancelled 4:failed
    status           SMALLINT NOT NULL DEFAULT 0 CHECK (status IN (0, 1, 2, 3, 4)),
    -- Distributed scheduler lease and resumable keyset cursor (migration 000002).
    claimed_by       VARCHAR(64),
    lease_until      TIMESTAMPTZ,
    cursor_last_id   VARCHAR(128) NOT NULL DEFAULT '',
    actor_id         BIGINT,
    -- 1:api 2:web 3:system (migrations 000005/000006).
    source           SMALLINT NOT NULL DEFAULT 1 CONSTRAINT chk_push_tasks_source CHECK (source IN (1, 2, 3)),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX uidx_push_tasks_app_biz_msg
    ON push_tasks (app_id, biz_msg_id)
    WHERE biz_msg_id IS NOT NULL;

CREATE INDEX idx_push_tasks_schedule_pending
    ON push_tasks (schedule_at)
    WHERE status = 0 AND schedule_at IS NOT NULL;

CREATE INDEX idx_push_tasks_running_lease
    ON push_tasks (lease_until)
    WHERE status = 1 AND lease_until IS NOT NULL;

CREATE INDEX idx_push_tasks_app_created
    ON push_tasks (app_id, created_at DESC);

CREATE INDEX idx_push_tasks_app_created_id
    ON push_tasks (app_id, created_at DESC, task_id DESC);

CREATE INDEX idx_push_tasks_app_status_created_id
    ON push_tasks (app_id, status, created_at DESC, task_id DESC);

CREATE INDEX idx_push_tasks_app_source_created_id
    ON push_tasks (app_id, source, created_at DESC, task_id DESC);

CREATE TABLE push_task_timezone_runs (
    task_id        BIGINT NOT NULL REFERENCES push_tasks (task_id) ON DELETE CASCADE,
    app_id         BIGINT NOT NULL,
    timezone       VARCHAR(64) NOT NULL,
    fire_at        TIMESTAMPTZ NOT NULL,
    -- 0:pending 1:running 2:completed 3:failed
    status         SMALLINT NOT NULL DEFAULT 0 CHECK (status IN (0, 1, 2, 3)),
    -- Distributed scheduler lease and resumable keyset cursor (migration 000002).
    claimed_by     VARCHAR(64),
    lease_until    TIMESTAMPTZ,
    cursor_last_id VARCHAR(128) NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (task_id, timezone)
);

CREATE INDEX idx_push_task_tz_runs_due
    ON push_task_timezone_runs (fire_at)
    WHERE status = 0;

CREATE INDEX idx_push_task_tz_runs_running_lease
    ON push_task_timezone_runs (lease_until)
    WHERE status = 1 AND lease_until IS NOT NULL;

-- ============================================================================
-- 6. Persistent Topic Subscriptions
-- ============================================================================
CREATE TABLE topic_subscriptions (
    app_id     BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    topic      VARCHAR(128) NOT NULL,
    user_id    VARCHAR(64) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, topic, user_id)
);

CREATE INDEX idx_topic_subscriptions_app_user
    ON topic_subscriptions (app_id, user_id);

-- ============================================================================
-- 7. Authoritative User Sequence & QoS 1 Inbox (Daily UTC Range Partitions)
-- ============================================================================
CREATE TABLE user_seq (
    app_id     BIGINT NOT NULL,
    user_id    VARCHAR(64) NOT NULL,
    last_seq   BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, user_id)
);

CREATE TABLE user_inbox (
    app_id           BIGINT NOT NULL,
    user_id          VARCHAR(64) NOT NULL,
    inbox_seq        BIGINT NOT NULL,    -- Monotonically allocated via user_seq for SYNC_REQ
    msg_id           BIGINT NOT NULL,    -- Snowflake ID
    task_id          BIGINT NOT NULL,
    target_device_id VARCHAR(64),        -- NULL = all devices of user; non-NULL = single target device
    collapse_key     VARCHAR(64),
    payload          BYTEA NOT NULL,     -- Serialized PushMessage protobuf
    -- Devices already notified via offline fallback; skipped during SYNC to avoid duplicates.
    fallback_devices TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    revoked          BOOLEAN NOT NULL DEFAULT FALSE,
    expire_at        TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, user_id, inbox_seq, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE user_inbox_default PARTITION OF user_inbox DEFAULT;

CREATE INDEX idx_user_inbox_app_msg
    ON user_inbox (app_id, msg_id, created_at);

-- ============================================================================
-- 8. Delivery Logs (Daily UTC Range Partitions) & Task Funnel Aggregates
-- ============================================================================
CREATE TABLE delivery_logs (
    id         BIGSERIAL,
    app_id     BIGINT NOT NULL,
    task_id    BIGINT NOT NULL,
    msg_id     BIGINT NOT NULL,
    user_id    VARCHAR(64),
    device_id  VARCHAR(64) NOT NULL,
    -- Validated in application layer (ws/tcp/webpush/apns/fcm/hms/xiaomi, etc.).
    channel    VARCHAR(32) NOT NULL CHECK (channel ~ '^[a-z0-9_-]+$'),
    -- Five-stage funnel (accepted -> dispatched -> delivered -> displayed -> clicked) + failed, revoked.
    event_type VARCHAR(16) NOT NULL
               CHECK (event_type IN ('accepted', 'dispatched', 'delivered', 'displayed', 'clicked', 'failed', 'revoked')),
    error_code VARCHAR(64),
    error_msg  TEXT,
    latency_ms INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE delivery_logs_default PARTITION OF delivery_logs DEFAULT;

CREATE INDEX idx_delivery_logs_app_msg
    ON delivery_logs (app_id, msg_id, created_at);

CREATE INDEX idx_delivery_logs_app_task_event
    ON delivery_logs (app_id, task_id, event_type, created_at);

CREATE TABLE task_funnel_stats (
    app_id     BIGINT NOT NULL,
    task_id    BIGINT NOT NULL,
    event_type VARCHAR(16) NOT NULL
               CHECK (event_type IN ('accepted', 'dispatched', 'delivered', 'displayed', 'clicked', 'failed', 'revoked')),
    total      BIGINT NOT NULL DEFAULT 0 CHECK (total >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, task_id, event_type)
);

-- ============================================================================
-- 9. Persisted Webhook Dead-Letter Queue
-- ============================================================================
CREATE TABLE webhook_dead_letters (
    id         BIGSERIAL PRIMARY KEY,
    app_id     BIGINT NOT NULL,
    task_id    BIGINT NOT NULL DEFAULT 0,
    msg_id     BIGINT NOT NULL DEFAULT 0,
    url        TEXT NOT NULL,
    payload    JSONB NOT NULL,
    last_error TEXT NOT NULL,
    failed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_webhook_dlq_app_failed
    ON webhook_dead_letters (app_id, failed_at DESC);

CREATE INDEX idx_webhook_dlq_failed_id
    ON webhook_dead_letters (failed_at DESC, id DESC);

CREATE INDEX idx_webhook_dlq_app_failed_id
    ON webhook_dead_letters (app_id, failed_at DESC, id DESC);

-- ============================================================================
-- 10. Audit Logs (Daily UTC Range Partitions)
-- ============================================================================
CREATE TABLE audit_logs (
    id         BIGSERIAL,
    actor_type VARCHAR(16) NOT NULL CHECK (actor_type IN ('admin', 'tenant_user')),
    actor_id   BIGINT NOT NULL,
    actor_ip   TEXT NOT NULL DEFAULT '',
    action     VARCHAR(64) NOT NULL,
    tenant_id  BIGINT NOT NULL DEFAULT 0,
    app_id     BIGINT NOT NULL DEFAULT 0,
    target     TEXT NOT NULL DEFAULT '',
    diff       JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE audit_logs_default PARTITION OF audit_logs DEFAULT;

CREATE INDEX idx_audit_logs_created
    ON audit_logs (created_at DESC);

CREATE INDEX idx_audit_logs_tenant_created
    ON audit_logs (tenant_id, created_at DESC);

CREATE INDEX idx_audit_logs_created_id
    ON audit_logs (created_at DESC, id DESC);

CREATE INDEX idx_audit_logs_tenant_created_id
    ON audit_logs (tenant_id, created_at DESC, id DESC);

-- ============================================================================
-- 11. Daily UTC Partition Management Functions
-- ============================================================================
CREATE OR REPLACE FUNCTION create_user_inbox_partition(target_date DATE)
RETURNS VOID AS $$
DECLARE
    part_name TEXT := format('user_inbox_%s', to_char(target_date, 'YYYYMMDD'));
    start_ts  TIMESTAMPTZ := (target_date::TIMESTAMP AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((target_date + 1)::TIMESTAMP AT TIME ZONE 'UTC');
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF user_inbox FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION create_delivery_logs_partition(target_date DATE)
RETURNS VOID AS $$
DECLARE
    part_name TEXT := format('delivery_logs_%s', to_char(target_date, 'YYYYMMDD'));
    start_ts  TIMESTAMPTZ := (target_date::TIMESTAMP AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((target_date + 1)::TIMESTAMP AT TIME ZONE 'UTC');
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF delivery_logs FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION create_audit_logs_partition(target_date DATE)
RETURNS VOID AS $$
DECLARE
    part_name TEXT := format('audit_logs_%s', to_char(target_date, 'YYYYMMDD'));
    start_ts  TIMESTAMPTZ := (target_date::TIMESTAMP AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((target_date + 1)::TIMESTAMP AT TIME ZONE 'UTC');
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_logs FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$ LANGUAGE plpgsql;

-- Pre-create today's and the next N days' UTC daily partitions for all partitioned tables.
CREATE OR REPLACE FUNCTION ensure_partitions_ahead(days_ahead INT DEFAULT 7)
RETURNS VOID AS $$
DECLARE
    base_date DATE := (NOW() AT TIME ZONE 'UTC')::DATE;
    d         INT;
BEGIN
    FOR d IN 0..days_ahead LOOP
        PERFORM create_user_inbox_partition(base_date + d);
        PERFORM create_delivery_logs_partition(base_date + d);
        PERFORM create_audit_logs_partition(base_date + d);
    END LOOP;
END;
$$ LANGUAGE plpgsql;

-- Drop expired YYYYMMDD daily partitions older than retain_days (preserves *_default partitions).
CREATE OR REPLACE FUNCTION drop_expired_partitions(parent_table TEXT, retain_days INT DEFAULT 30)
RETURNS INT AS $$
DECLARE
    child       RECORD;
    part_date   DATE;
    cutoff_date DATE := ((NOW() AT TIME ZONE 'UTC')::DATE - retain_days);
    dropped     INT := 0;
BEGIN
    FOR child IN
        SELECT c.relname
        FROM pg_inherits i
        JOIN pg_class p ON p.oid = i.inhparent
        JOIN pg_namespace pn ON pn.oid = p.relnamespace
        JOIN pg_class c ON c.oid = i.inhrelid
        JOIN pg_namespace cn ON cn.oid = c.relnamespace
        WHERE p.relname = parent_table
          AND pn.nspname = current_schema()
          AND cn.nspname = current_schema()
          AND c.relname ~ ('^' || parent_table || '_[0-9]{8}$')
    LOOP
        part_date := to_date(right(child.relname, 8), 'YYYYMMDD');
        IF part_date < cutoff_date THEN
            EXECUTE format('DROP TABLE IF EXISTS %I', child.relname);
            dropped := dropped + 1;
        END IF;
    END LOOP;
    RETURN dropped;
END;
$$ LANGUAGE plpgsql;

-- Initialize 7 days of daily partitions on a fresh database so writes avoid *_default.
SELECT ensure_partitions_ahead(7);
