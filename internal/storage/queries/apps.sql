-- name: CreateApp :one
INSERT INTO apps (
    app_id, app_key, app_secret_enc, name,
    vendor_configs_enc, webhook_url, webhook_secret_enc,
    qps_limit, daily_user_cap
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7,
    $8, $9
)
RETURNING *;

-- name: GetAppByKey :one
SELECT * FROM apps
WHERE app_key = $1 AND status = 1
LIMIT 1;

-- name: GetAppByID :one
SELECT * FROM apps
WHERE app_id = $1
LIMIT 1;

-- name: UpdateAppVendorConfigs :exec
UPDATE apps
SET vendor_configs_enc = $2,
    updated_at = NOW()
WHERE app_id = $1;

-- name: UpdateAppSecret :exec
UPDATE apps
SET app_secret_enc = $2,
    updated_at = NOW()
WHERE app_id = $1;

-- name: CountApps :one
SELECT COUNT(*)::BIGINT FROM apps;
