-- name: InsertDeliveryLog :exec
INSERT INTO delivery_logs (
    app_id, task_id, msg_id, user_id, device_id,
    channel, event_type, error_code, error_msg, latency_ms
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10
);

-- name: ListMessageTrace :many
-- 带 created_at 分区裁剪的单条消息全链路排障查询
SELECT * FROM delivery_logs
WHERE app_id = $1
  AND msg_id = $2
  AND created_at >= $3
ORDER BY created_at ASC;

-- name: UpsertTaskFunnelCount :exec
-- 将 Redis 聚合或事件流计数增量刷入任务漏斗汇总表，避免实时 COUNT 扫描流水大表
INSERT INTO task_funnel_stats (
    app_id, task_id, event_type, total, updated_at
) VALUES (
    $1, $2, $3, $4, NOW()
)
ON CONFLICT (app_id, task_id, event_type) DO UPDATE SET
    total      = task_funnel_stats.total + EXCLUDED.total,
    updated_at = NOW();

-- name: GetTaskFunnelStats :many
-- 控制台直接读汇总表，O(1) 返回五级漏斗与异常终态统计
SELECT event_type, total
FROM task_funnel_stats
WHERE app_id = $1 AND task_id = $2;

-- name: GetTasksFunnelStats :many
-- 批量汇总多个任务的五级漏斗与异常终态统计，避免概览页 N+1 查询
SELECT event_type, COALESCE(SUM(total), 0)::BIGINT AS total
FROM task_funnel_stats
WHERE app_id = $1 AND task_id = ANY($2::BIGINT[])
GROUP BY event_type;

-- name: ReconcileTaskFunnelStats :many
-- 兜底对账查询（带 created_at 分区裁剪，仅限离线校准使用）
SELECT event_type, COUNT(*)::BIGINT AS total
FROM delivery_logs
WHERE app_id = $1
  AND task_id = $2
  AND created_at >= $3
GROUP BY event_type;

-- name: CheckDefaultPartitionsNonEmpty :one
-- 分区维护健康检查：任一 DEFAULT 分区非空即触发告警
SELECT
    EXISTS (SELECT 1 FROM user_inbox_default LIMIT 1)    AS inbox_default_non_empty,
    EXISTS (SELECT 1 FROM delivery_logs_default LIMIT 1) AS logs_default_non_empty,
    EXISTS (SELECT 1 FROM audit_logs_default LIMIT 1)    AS audit_logs_default_non_empty;
