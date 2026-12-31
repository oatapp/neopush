DROP INDEX IF EXISTS idx_devices_app_env;

ALTER TABLE devices
    DROP COLUMN IF EXISTS env_meta,
    DROP COLUMN IF EXISTS user_agent,
    DROP COLUMN IF EXISTS sdk_version,
    DROP COLUMN IF EXISTS device_model,
    DROP COLUMN IF EXISTS browser_version,
    DROP COLUMN IF EXISTS browser_name,
    DROP COLUMN IF EXISTS os_version,
    DROP COLUMN IF EXISTS os_name;
