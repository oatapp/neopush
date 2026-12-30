-- name: DeactivateOtherDevicesWithToken :exec
-- 注册/刷新 Token 前在同一事务中调用，将旧 device_id 上重复的活跃 Token 置失效，防止 App 重装导致重复推送
UPDATE devices
SET status = 0,
    push_token = NULL,
    updated_at = NOW()
WHERE app_id = $1
  AND vendor = $2
  AND push_token = $3
  AND device_id <> $4
  AND status = 1;

-- name: UpsertDevice :one
INSERT INTO devices (
    app_id, device_id, user_id, platform, vendor,
    push_token, web_push_sub, tags, locale, timezone,
    app_version, dnd_start_min, dnd_end_min, status, last_active_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, 1, NOW()
)
ON CONFLICT (app_id, device_id) DO UPDATE SET
    -- 账号绑定/解绑请显式调用 BindDeviceUser / UnbindDeviceUser，避免设备心跳或匿名注册误覆盖
    user_id        = COALESCE(EXCLUDED.user_id, devices.user_id),
    platform       = EXCLUDED.platform,
    vendor         = EXCLUDED.vendor,
    push_token     = CASE
                         WHEN EXCLUDED.vendor = 'none' THEN NULL
                         ELSE COALESCE(EXCLUDED.push_token, devices.push_token)
                     END,
    web_push_sub   = CASE
                         WHEN EXCLUDED.vendor = 'none' THEN NULL
                         ELSE COALESCE(EXCLUDED.web_push_sub, devices.web_push_sub)
                     END,
    locale         = EXCLUDED.locale,
    timezone       = EXCLUDED.timezone,
    app_version    = COALESCE(EXCLUDED.app_version, devices.app_version),
    dnd_start_min  = EXCLUDED.dnd_start_min,
    dnd_end_min    = EXCLUDED.dnd_end_min,
    status         = 1,
    last_active_at = NOW(),
    updated_at     = NOW()
RETURNING *;

-- name: UpsertConnectedDevice :one
INSERT INTO devices (
    app_id, device_id, user_id, platform, vendor,
    tags, locale, timezone, app_version, status, last_active_at
) VALUES (
    $1, $2, $3, $4, 'none',
    '{}'::TEXT[], $5, $6, $7, 1, NOW()
)
ON CONFLICT (app_id, device_id) DO UPDATE SET
    user_id        = COALESCE(EXCLUDED.user_id, devices.user_id),
    platform       = CASE WHEN sqlc.arg(platform_provided)::BOOLEAN THEN EXCLUDED.platform ELSE devices.platform END,
    vendor         = CASE WHEN devices.status = 0 THEN 'none' ELSE devices.vendor END,
    push_token     = CASE WHEN devices.status = 0 THEN NULL ELSE devices.push_token END,
    web_push_sub   = CASE WHEN devices.status = 0 THEN NULL ELSE devices.web_push_sub END,
    locale         = CASE WHEN sqlc.arg(locale_provided)::BOOLEAN THEN EXCLUDED.locale ELSE devices.locale END,
    timezone       = CASE WHEN sqlc.arg(timezone_provided)::BOOLEAN THEN EXCLUDED.timezone ELSE devices.timezone END,
    app_version    = COALESCE(EXCLUDED.app_version, devices.app_version),
    status         = 1,
    last_active_at = NOW(),
    updated_at     = NOW()
RETURNING *;

-- name: BindDeviceUser :exec
UPDATE devices
SET user_id = $3,
    last_active_at = NOW(),
    updated_at = NOW()
WHERE app_id = $1 AND device_id = $2;

-- name: UnbindDeviceUser :exec
-- 用户登出或切换账号前显式解绑，防止旧账号推送继续发往该设备
UPDATE devices
SET user_id = NULL,
    updated_at = NOW()
WHERE app_id = $1 AND device_id = $2;

-- name: ClearDevicePushToken :exec
UPDATE devices
SET vendor = 'none',
    push_token = NULL,
    web_push_sub = NULL,
    updated_at = NOW()
WHERE app_id = $1 AND device_id = $2;

-- name: DeleteDevice :exec
-- GDPR / 设备注销删除
DELETE FROM devices
WHERE app_id = $1 AND device_id = $2;

-- name: DeleteUserDevices :exec
-- GDPR / 用户账号注销清理
DELETE FROM devices
WHERE app_id = $1 AND user_id = $2;

-- name: ListActiveDevicesByUser :many
SELECT * FROM devices
WHERE app_id = $1 AND user_id = $2 AND status = 1;

-- name: ListActiveDevicesByUsers :many
SELECT * FROM devices
WHERE app_id = $1 AND user_id = ANY($2::TEXT[]) AND status = 1;

-- name: GetDevice :one
SELECT * FROM devices
WHERE app_id = $1 AND device_id = $2
LIMIT 1;

-- name: MarkDeviceTokenInvalid :exec
UPDATE devices
SET status = 0,
    updated_at = NOW()
WHERE app_id = $1 AND vendor = $2 AND push_token = $3 AND status = 1;

-- name: UpdateDeviceTags :exec
UPDATE devices
SET tags = $3,
    updated_at = NOW()
WHERE app_id = $1 AND device_id = $2;

-- name: ListActiveDevicesByAllTags :many
-- Keyset 分页（避免 LIMIT/OFFSET 深度翻页 O(n^2) 退化），首次传 last_device_id = ''
SELECT * FROM devices
WHERE app_id = $1
  AND status = 1
  AND tags @> $2::TEXT[]
  AND device_id > $3
ORDER BY device_id ASC
LIMIT $4;

-- name: ListActiveDevicesByAnyTags :many
SELECT * FROM devices
WHERE app_id = $1
  AND status = 1
  AND tags && $2::TEXT[]
  AND device_id > $3
ORDER BY device_id ASC
LIMIT $4;

-- name: ListActiveDevicesByTagFilter :many
-- 结构化标签圈人（同时支持 AND / OR / NOT），空数组表示忽略该条件
SELECT * FROM devices
WHERE app_id = $1
  AND status = 1
  AND (cardinality($2::TEXT[]) = 0 OR tags @> $2::TEXT[])
  AND (cardinality($3::TEXT[]) = 0 OR tags && $3::TEXT[])
  AND (cardinality($4::TEXT[]) = 0 OR NOT (tags && $4::TEXT[]))
  AND device_id > $5
ORDER BY device_id ASC
LIMIT $6;

-- name: ListActiveDevicesByTimezone :many
SELECT * FROM devices
WHERE app_id = $1
  AND status = 1
  AND timezone = $2
  AND device_id > $3
ORDER BY device_id ASC
LIMIT $4;

-- name: ListDistinctActiveTimezones :many
SELECT DISTINCT timezone FROM devices
WHERE app_id = $1 AND status = 1
ORDER BY timezone ASC;
