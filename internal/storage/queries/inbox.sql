-- name: NextUserInboxSeq :one
-- 行级原子递增，保证 (app_id, user_id, inbox_seq) 在多实例并发及 Redis 故障下严格唯一单调
INSERT INTO user_seq (app_id, user_id, last_seq, updated_at)
VALUES ($1, $2, 1, NOW())
ON CONFLICT (app_id, user_id) DO UPDATE SET
    last_seq   = user_seq.last_seq + 1,
    updated_at = NOW()
RETURNING last_seq;

-- name: GetUserLatestInboxSeq :one
-- O(1) 查询用户最新收件箱游标，无需扫描 user_inbox 分区
SELECT COALESCE(
    (SELECT last_seq FROM user_seq WHERE app_id = $1 AND user_id = $2),
    0
)::BIGINT AS latest_seq;

-- name: InsertInboxMessage :one
INSERT INTO user_inbox (
    app_id, user_id, inbox_seq, msg_id, task_id,
    target_device_id, collapse_key, payload, expire_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9
)
RETURNING *;

-- name: SyncUserInbox :many
-- 带 created_at 分区裁剪、按 target_device_id 过滤定向消息、跳过已通过厂商离线降级送达当前设备的消息
SELECT * FROM user_inbox
WHERE app_id = $1
  AND user_id = $2
  AND inbox_seq > $3
  AND created_at >= $4
  AND (target_device_id IS NULL OR target_device_id = $5::TEXT)
  AND NOT ($5::TEXT = ANY(fallback_devices))
  AND revoked = FALSE
  AND expire_at > NOW()
ORDER BY inbox_seq ASC
LIMIT $6;

-- name: MarkInboxFallbackDevice :exec
-- QoS 1 超时降级厂商通道成功后调用，避免该设备重连 SYNC 时再次拉取造成“系统通知 + 应用内”重复展示
UPDATE user_inbox
SET fallback_devices = array_append(fallback_devices, $3::TEXT)
WHERE app_id = $1
  AND msg_id = $2
  AND created_at >= $4
  AND NOT ($3::TEXT = ANY(fallback_devices));

-- name: RevokeInboxMessage :exec
-- 带 created_at 分区裁剪的消息撤回
UPDATE user_inbox
SET revoked = TRUE
WHERE app_id = $1
  AND msg_id = $2
  AND created_at >= $3;

-- name: DeleteUserInboxData :exec
-- GDPR / 用户账号注销清理
DELETE FROM user_inbox
WHERE app_id = $1
  AND user_id = $2
  AND created_at >= $3;

-- name: DeleteUserSeq :exec
DELETE FROM user_seq
WHERE app_id = $1 AND user_id = $2;

-- name: SubscribeTopic :exec
INSERT INTO topic_subscriptions (app_id, topic, user_id)
VALUES ($1, $2, $3)
ON CONFLICT (app_id, topic, user_id) DO NOTHING;

-- name: UnsubscribeTopic :exec
DELETE FROM topic_subscriptions
WHERE app_id = $1 AND topic = $2 AND user_id = $3;

-- name: DeleteUserTopics :exec
DELETE FROM topic_subscriptions
WHERE app_id = $1 AND user_id = $2;

-- name: ListUserTopics :many
SELECT topic FROM topic_subscriptions
WHERE app_id = $1 AND user_id = $2;

-- name: ListTopicUsers :many
-- Keyset 分页，首次传 last_user_id = ''
SELECT user_id FROM topic_subscriptions
WHERE app_id = $1
  AND topic = $2
  AND user_id > $3
ORDER BY user_id ASC
LIMIT $4;
