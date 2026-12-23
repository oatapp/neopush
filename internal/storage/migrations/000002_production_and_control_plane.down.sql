-- Rollback NeoPush v2 schema additions.
DROP FUNCTION IF EXISTS create_audit_logs_partition(DATE);
DROP TABLE IF EXISTS audit_logs CASCADE;
DROP TABLE IF EXISTS tenant_memberships;
DROP TABLE IF EXISTS tenant_users;
DROP TABLE IF EXISTS admin_users;
DROP TABLE IF EXISTS webhook_dead_letters;

DROP INDEX IF EXISTS idx_push_task_tz_runs_running_lease;
ALTER TABLE push_task_timezone_runs
    DROP COLUMN IF EXISTS cursor_last_id,
    DROP COLUMN IF EXISTS lease_until,
    DROP COLUMN IF EXISTS claimed_by;

DROP INDEX IF EXISTS idx_push_tasks_running_lease;
ALTER TABLE push_tasks
    DROP COLUMN IF EXISTS actor_id,
    DROP COLUMN IF EXISTS cursor_last_id,
    DROP COLUMN IF EXISTS lease_until,
    DROP COLUMN IF EXISTS claimed_by;

DROP INDEX IF EXISTS idx_apps_tenant_id;
ALTER TABLE apps
    DROP COLUMN IF EXISTS app_secret_prev_expires_at,
    DROP COLUMN IF EXISTS app_secret_prev_enc,
    DROP COLUMN IF EXISTS tenant_id;

DROP TABLE IF EXISTS tenants;
