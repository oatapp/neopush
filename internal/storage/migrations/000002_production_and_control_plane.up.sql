-- NeoPush v2 Schema: Task Leases & Resumable Cursors, Persisted Webhook DLQ,
-- Multi-App Tenants (1:N), Dual-Secret App Rotation, and Isolated Admin/Portal Control Planes.

-- ============================================================================
-- 1. Tenants (1:N Tenant -> Apps) & App Rotation / Tenant Ownership
-- ============================================================================
CREATE TABLE IF NOT EXISTS tenants (
    tenant_id      BIGINT PRIMARY KEY,
    slug           VARCHAR(64) NOT NULL UNIQUE,
    name           VARCHAR(128) NOT NULL,
    -- AES-GCM encrypted JSON for optional per-tenant OIDC SSO configuration.
    sso_config_enc BYTEA NOT NULL DEFAULT ''::BYTEA,
    status         SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Seed a default tenant so pre-existing apps cleanly satisfy apps.tenant_id FK.
INSERT INTO tenants (tenant_id, slug, name, status)
VALUES (1, 'default', 'Default Tenant', 1)
ON CONFLICT (tenant_id) DO NOTHING;

ALTER TABLE apps
    ADD COLUMN IF NOT EXISTS tenant_id BIGINT NOT NULL DEFAULT 1 REFERENCES tenants (tenant_id) ON DELETE RESTRICT,
    ADD COLUMN IF NOT EXISTS app_secret_prev_enc BYTEA,
    ADD COLUMN IF NOT EXISTS app_secret_prev_expires_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_apps_tenant_id ON apps (tenant_id);

-- ============================================================================
-- 2. Push Task & Timezone Run Leases + Resumable Keyset Cursors
-- ============================================================================
ALTER TABLE push_tasks
    ADD COLUMN IF NOT EXISTS claimed_by VARCHAR(64),
    ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cursor_last_id VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS actor_id BIGINT;

CREATE INDEX IF NOT EXISTS idx_push_tasks_running_lease
    ON push_tasks (lease_until)
    WHERE status = 1 AND lease_until IS NOT NULL;

ALTER TABLE push_task_timezone_runs
    ADD COLUMN IF NOT EXISTS claimed_by VARCHAR(64),
    ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cursor_last_id VARCHAR(128) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_push_task_tz_runs_running_lease
    ON push_task_timezone_runs (lease_until)
    WHERE status = 1 AND lease_until IS NOT NULL;

-- ============================================================================
-- 3. Persisted Webhook Dead-Letter Queue
-- ============================================================================
CREATE TABLE IF NOT EXISTS webhook_dead_letters (
    id         BIGSERIAL PRIMARY KEY,
    app_id     BIGINT NOT NULL,
    task_id    BIGINT NOT NULL DEFAULT 0,
    msg_id     BIGINT NOT NULL DEFAULT 0,
    url        TEXT NOT NULL,
    payload    JSONB NOT NULL,
    last_error TEXT NOT NULL,
    failed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_dlq_app_failed
    ON webhook_dead_letters (app_id, failed_at DESC);

-- ============================================================================
-- 4. Isolated Platform Admin & Tenant Portal Identities + RBAC + Audit Logs
-- ============================================================================
CREATE TABLE IF NOT EXISTS admin_users (
    admin_id        BIGINT PRIMARY KEY,
    username        VARCHAR(64) NOT NULL UNIQUE,
    email           VARCHAR(128) UNIQUE,
    password_hash   TEXT NOT NULL,
    totp_secret_enc BYTEA,
    status          SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    last_login_at   TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS tenant_users (
    user_id     BIGINT PRIMARY KEY,
    idp_issuer  TEXT NOT NULL,
    idp_subject TEXT NOT NULL,
    email       VARCHAR(128) NOT NULL,
    name        VARCHAR(128) NOT NULL DEFAULT '',
    status      SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (idp_issuer, idp_subject)
);

CREATE TABLE IF NOT EXISTS tenant_memberships (
    tenant_id  BIGINT NOT NULL REFERENCES tenants (tenant_id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES tenant_users (user_id) ON DELETE CASCADE,
    role       VARCHAR(16) NOT NULL CHECK (role IN ('owner', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_tenant_memberships_user
    ON tenant_memberships (user_id);

CREATE TABLE IF NOT EXISTS audit_logs (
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

CREATE TABLE IF NOT EXISTS audit_logs_default PARTITION OF audit_logs DEFAULT;

CREATE INDEX IF NOT EXISTS idx_audit_logs_created
    ON audit_logs (created_at DESC);

CREATE INDEX IF NOT EXISTS idx_audit_logs_tenant_created
    ON audit_logs (tenant_id, created_at DESC);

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

SELECT ensure_partitions_ahead(7);
