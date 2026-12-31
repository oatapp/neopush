-- name: CreatePushTask :one
INSERT INTO push_tasks (
    task_id, app_id, biz_msg_id, target_type, target_expr, source,
    template_code, payload, qos, collapse_key, ttl_sec,
    schedule_at, respect_timezone, rate_limit_qps, status
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15
)
RETURNING *;

-- name: GetPushTask :one
SELECT * FROM push_tasks
WHERE app_id = $1 AND task_id = $2
LIMIT 1;

-- name: ClaimDueScheduledTasks :many
-- 多实例安全抢占到期定时任务（FOR UPDATE SKIP LOCKED 原子将 status 0 -> 1，杜绝重复触发）
UPDATE push_tasks
SET status = 1,
    updated_at = NOW()
WHERE task_id IN (
    SELECT task_id
    FROM push_tasks
    WHERE status = 0
      AND respect_timezone = FALSE
      AND schedule_at IS NOT NULL
      AND schedule_at <= $1
    ORDER BY schedule_at ASC
    LIMIT $2
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: UpdatePushTaskStatusCAS :execrows
-- CAS 状态迁移，防止并发或过期状态覆写终态
UPDATE push_tasks
SET status = $3,
    updated_at = NOW()
WHERE task_id = $1 AND status = $2;

-- name: CreateTaskTimezoneRun :exec
INSERT INTO push_task_timezone_runs (
    task_id, app_id, timezone, fire_at, status
) VALUES (
    $1, $2, $3, $4, 0
)
ON CONFLICT (task_id, timezone) DO NOTHING;

-- name: ClaimDueTimezoneRuns :many
-- 多实例安全抢占到期按时区子任务（FOR UPDATE SKIP LOCKED 原子将 status 0 -> 1）
UPDATE push_task_timezone_runs
SET status = 1,
    updated_at = NOW()
WHERE (task_id, timezone) IN (
    SELECT task_id, timezone
    FROM push_task_timezone_runs
    WHERE status = 0
      AND fire_at <= $1
    ORDER BY fire_at ASC
    LIMIT $2
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: UpdateTaskTimezoneRunStatusCAS :execrows
UPDATE push_task_timezone_runs
SET status = $4,
    updated_at = NOW()
WHERE task_id = $1 AND timezone = $2 AND status = $3;

-- name: CountRemainingTimezoneRuns :one
SELECT COUNT(*)::BIGINT AS remaining
FROM push_task_timezone_runs
WHERE task_id = $1 AND status IN (0, 1);

-- name: UpsertTemplate :one
INSERT INTO templates (
    app_id, template_code, locale, title_tpl, body_tpl, extra_tpl
) VALUES (
    $1, $2, $3, $4, $5, $6
)
ON CONFLICT (app_id, template_code, locale) DO UPDATE SET
    title_tpl  = EXCLUDED.title_tpl,
    body_tpl   = EXCLUDED.body_tpl,
    extra_tpl  = EXCLUDED.extra_tpl,
    version    = templates.version + 1,
    updated_at = NOW()
RETURNING *;

-- name: GetTemplate :one
SELECT * FROM templates
WHERE app_id = $1 AND template_code = $2 AND locale = $3
LIMIT 1;

-- name: CountPushTasksByApp :one
SELECT COUNT(*)::BIGINT FROM push_tasks WHERE app_id = $1;
