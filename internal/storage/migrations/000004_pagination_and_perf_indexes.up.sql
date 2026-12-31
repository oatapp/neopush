-- Pagination keyset indexes and overview/filter covering indexes for high-volume lists.

CREATE INDEX IF NOT EXISTS idx_devices_app_active_id
    ON devices (app_id, device_id ASC)
    WHERE status = 1;

CREATE INDEX IF NOT EXISTS idx_devices_app_platform_active_id
    ON devices (app_id, platform, device_id ASC)
    WHERE status = 1;

CREATE INDEX IF NOT EXISTS idx_devices_app_vendor_active_id
    ON devices (app_id, vendor, device_id ASC)
    WHERE status = 1;

CREATE INDEX IF NOT EXISTS idx_push_tasks_app_created_id
    ON push_tasks (app_id, created_at DESC, task_id DESC);

CREATE INDEX IF NOT EXISTS idx_push_tasks_app_status_created_id
    ON push_tasks (app_id, status, created_at DESC, task_id DESC);

CREATE INDEX IF NOT EXISTS idx_apps_tenant_app_id
    ON apps (tenant_id, app_id ASC);

CREATE INDEX IF NOT EXISTS idx_webhook_dlq_failed_id
    ON webhook_dead_letters (failed_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_webhook_dlq_app_failed_id
    ON webhook_dead_letters (app_id, failed_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_id
    ON audit_logs (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_audit_logs_tenant_created_id
    ON audit_logs (tenant_id, created_at DESC, id DESC);
