-- Add structured client environment telemetry columns and analytics index on devices.
ALTER TABLE devices
    ADD COLUMN IF NOT EXISTS os_name         VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS os_version      VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS browser_name    VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS browser_version VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS device_model    VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS sdk_version     VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS user_agent      TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS env_meta        JSONB       NOT NULL DEFAULT '{}'::JSONB;

CREATE INDEX IF NOT EXISTS idx_devices_app_env
    ON devices (app_id, platform, os_name, browser_name)
    WHERE status = 1;
