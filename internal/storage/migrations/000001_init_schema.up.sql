-- NeoPush v1 Core Schema (PostgreSQL 16+)
-- 设计要点：
-- 1. apps / devices / templates / push_tasks / push_task_timezone_runs / topic_subscriptions / user_seq / task_funnel_stats 为核心元数据与状态表
-- 2. user_inbox 与 delivery_logs 采用按天范围分区（UTC），避免海量过期数据 DELETE 导致 VACUUM 膨胀
-- 3. 迁移时自动预建未来 7 天分区，配合定时维护任务预建新分区与清理过期分区，并监控 DEFAULT 分区非空告警

CREATE EXTENSION IF NOT EXISTS btree_gin;

-- ============================================================================
-- 1. 多租户应用与通道凭证表
-- ============================================================================
CREATE TABLE apps (
    app_id             BIGINT PRIMARY KEY,
    app_key            VARCHAR(64) NOT NULL UNIQUE,
    -- AES-GCM 加密后的 AppSecret（带版本前缀），用于服务端 S2S HMAC-SHA256 验签与客户端短期 JWT 签发/验签
    app_secret_enc     BYTEA NOT NULL,
    name               VARCHAR(128) NOT NULL,
    -- AES-GCM 加密后的 JSON，保存 APNs(.p8)、FCM、VAPID 及国内厂商密钥
    vendor_configs_enc BYTEA NOT NULL DEFAULT ''::BYTEA,
    webhook_url        TEXT,
    webhook_secret_enc BYTEA,
    qps_limit          INT NOT NULL DEFAULT 5000 CHECK (qps_limit > 0),
    daily_user_cap     INT NOT NULL DEFAULT 20 CHECK (daily_user_cap >= 0),
    status             SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:启用 0:禁用
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- 2. 设备注册、多平台 Token 与标签表
-- ============================================================================
CREATE TABLE devices (
    app_id             BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    device_id          VARCHAR(64) NOT NULL,
    user_id            VARCHAR(64), -- 可为空（匿名设备仅支持 device 单推/标签/广播 QoS 0，绑定 user_id 后支持 QoS 1 与 Topic）
    platform           VARCHAR(16) NOT NULL CHECK (platform IN ('web', 'ios', 'android')),
    -- 厂商标识由应用层 Provider 注册表校验（如 none/webpush/apns/fcm/hms/xiaomi 等），避免扩展新厂商时频繁迁移 Schema
    vendor             VARCHAR(32) NOT NULL DEFAULT 'none' CHECK (vendor ~ '^[a-z0-9_-]+$'),
    push_token         TEXT,
    -- Web Push 专用订阅对象: {"endpoint": "...", "keys": {"p256dh": "...", "auth": "..."}}
    web_push_sub       JSONB,
    -- v1 使用 (app_id, tags) btree_gin 复合索引支撑多租户标签圈人，v2 可升级为 RoaringBitmap
    tags               TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    locale             VARCHAR(16) NOT NULL DEFAULT 'zh-CN',
    timezone           VARCHAR(64) NOT NULL DEFAULT 'UTC',
    app_version        VARCHAR(32),
    -- 免打扰时段（距用户当地 00:00 的分钟数，0..1439；为空表示不开启免打扰）
    dnd_start_min      SMALLINT CHECK (dnd_start_min BETWEEN 0 AND 1439),
    dnd_end_min        SMALLINT CHECK (dnd_end_min BETWEEN 0 AND 1439),
    status             SMALLINT NOT NULL DEFAULT 1 CHECK (status IN (0, 1)), -- 1:有效 0:Token失效
    last_active_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, device_id)
);

-- 按用户查所有有效在线/离线设备（单推与多端同步最热路径）
CREATE INDEX idx_devices_app_user_active
    ON devices (app_id, user_id)
    WHERE status = 1 AND user_id IS NOT NULL;

-- 有效厂商 Token 部分唯一索引：防止 App 重装导致同一 Token 对应多个活跃 device_id，并加速失效 Token 清理
CREATE UNIQUE INDEX uidx_devices_app_vendor_token_active
    ON devices (app_id, vendor, push_token)
    WHERE status = 1 AND push_token IS NOT NULL AND push_token <> '';

-- 多租户标签分群圈人复合 GIN 索引
CREATE INDEX idx_devices_tags_gin
    ON devices USING GIN (app_id, tags)
    WHERE status = 1;

-- 按时区推送分组查询
CREATE INDEX idx_devices_app_timezone
    ON devices (app_id, timezone)
    WHERE status = 1;

-- ============================================================================
-- 3. 多语言消息模板表
-- ============================================================================
CREATE TABLE templates (
    app_id             BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    template_code      VARCHAR(64) NOT NULL,
    locale             VARCHAR(16) NOT NULL DEFAULT 'zh-CN',
    title_tpl          TEXT NOT NULL,
    body_tpl           TEXT NOT NULL,
    extra_tpl          JSONB NOT NULL DEFAULT '{}'::JSONB,
    version            INT NOT NULL DEFAULT 1,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, template_code, locale)
);

-- ============================================================================
-- 4. 推送任务元数据表与按时区子任务表
-- ============================================================================
CREATE TABLE push_tasks (
    task_id            BIGINT PRIMARY KEY, -- Snowflake ID
    app_id             BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    biz_msg_id         VARCHAR(128),       -- 业务方幂等去重键
    target_type        VARCHAR(16) NOT NULL CHECK (target_type IN ('user', 'device', 'topic', 'tag', 'broadcast')),
    target_expr        JSONB NOT NULL,     -- 目标 ID 数组或结构化标签条件 {"all": [...], "any": [...], "not": [...]}
    template_code      VARCHAR(64),
    payload            JSONB NOT NULL,     -- 标题、正文、富媒体、DeepLink、透传参数等
    -- 单推/小批量默认 QoS 1；大广播（topic/tag/broadcast）v1 默认 QoS 0 + 厂商通道，避免收件箱写放大
    qos                SMALLINT NOT NULL DEFAULT 1 CHECK (qos IN (0, 1)),
    collapse_key       VARCHAR(64),
    ttl_sec            INT NOT NULL DEFAULT 86400 CHECK (ttl_sec > 0),
    schedule_at        TIMESTAMPTZ,        -- NULL 表示立即执行；PostgreSQL 为定时调度单一事实源
    respect_timezone   BOOLEAN NOT NULL DEFAULT FALSE,
    rate_limit_qps     INT NOT NULL DEFAULT 0 CHECK (rate_limit_qps >= 0),
    -- 0:待调度 1:执行中 2:已完成 3:已取消 4:失败
    status             SMALLINT NOT NULL DEFAULT 0 CHECK (status IN (0, 1, 2, 3, 4)),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 业务幂等唯一约束（仅当 biz_msg_id 非空时生效）
CREATE UNIQUE INDEX uidx_push_tasks_app_biz_msg
    ON push_tasks (app_id, biz_msg_id)
    WHERE biz_msg_id IS NOT NULL;

-- 定时任务扫描索引（配合 FOR UPDATE SKIP LOCKED 防止多实例重复触发）
CREATE INDEX idx_push_tasks_schedule_pending
    ON push_tasks (schedule_at)
    WHERE status = 0 AND schedule_at IS NOT NULL;

-- 控制台按应用分页查看任务历史
CREATE INDEX idx_push_tasks_app_created
    ON push_tasks (app_id, created_at DESC);

-- 按时区推送子任务进度表（表达“部分时区已发送、部分时区待触发”）
CREATE TABLE push_task_timezone_runs (
    task_id            BIGINT NOT NULL REFERENCES push_tasks (task_id) ON DELETE CASCADE,
    app_id             BIGINT NOT NULL,
    timezone           VARCHAR(64) NOT NULL,
    fire_at            TIMESTAMPTZ NOT NULL,
    -- 0:待触发 1:执行中 2:已完成 3:失败
    status             SMALLINT NOT NULL DEFAULT 0 CHECK (status IN (0, 1, 2, 3)),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (task_id, timezone)
);

CREATE INDEX idx_push_task_tz_runs_due
    ON push_task_timezone_runs (fire_at)
    WHERE status = 0;

-- ============================================================================
-- 5. Topic 持久化订阅关系表
-- ============================================================================
CREATE TABLE topic_subscriptions (
    app_id             BIGINT NOT NULL REFERENCES apps (app_id) ON DELETE CASCADE,
    topic              VARCHAR(128) NOT NULL,
    user_id            VARCHAR(64) NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, topic, user_id)
);

-- 用户建连时快速拉取其全部已订阅 Topic 并加载到网关内存
CREATE INDEX idx_topic_subscriptions_app_user
    ON topic_subscriptions (app_id, user_id);

-- ============================================================================
-- 6. 用户收件箱权威游标表与 QoS 1 收件箱（按天范围分区）
-- ============================================================================
-- 权威单调序列源：通过行级原子 UPSERT 保证 (app_id, user_id, inbox_seq) 严格唯一递增，彻底规避 Redis 故障回退与并发冲突
CREATE TABLE user_seq (
    app_id             BIGINT NOT NULL,
    user_id            VARCHAR(64) NOT NULL,
    last_seq           BIGINT NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, user_id)
);

CREATE TABLE user_inbox (
    app_id             BIGINT NOT NULL,
    user_id            VARCHAR(64) NOT NULL,
    inbox_seq          BIGINT NOT NULL,    -- 由 user_seq 原子分配，支撑 SYNC_REQ 增量补拉
    msg_id             BIGINT NOT NULL,    -- Snowflake ID
    task_id            BIGINT NOT NULL,
    target_device_id   VARCHAR(64),        -- NULL 表示发往该用户全部设备；非空表示仅特定设备在 SYNC 时可见
    collapse_key       VARCHAR(64),
    payload            BYTEA NOT NULL,     -- 序列化后的 PushMessage Protobuf
    -- 已通过厂商离线通道降级送达的 device_id 列表；该设备重连 SYNC 时自动跳过，避免系统通知与应用内消息重复展示
    fallback_devices   TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    revoked            BOOLEAN NOT NULL DEFAULT FALSE,
    expire_at          TIMESTAMPTZ NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, user_id, inbox_seq, created_at)
) PARTITION BY RANGE (created_at);

-- 默认分区兜底（仅作应急防写入失败；监控告警若非空需迁移并补建分区）
CREATE TABLE user_inbox_default PARTITION OF user_inbox DEFAULT;

-- 按 msg_id 快速定位消息（用于撤回、降级标记与排障）
CREATE INDEX idx_user_inbox_app_msg
    ON user_inbox (app_id, msg_id, created_at);

-- 辅助函数：按日期（UTC）创建 user_inbox 日分区（如 user_inbox_20261220）
CREATE OR REPLACE FUNCTION create_user_inbox_partition(target_date DATE)
RETURNS VOID AS $$
DECLARE
    part_name TEXT := format('user_inbox_%s', to_char(target_date, 'YYYYMMDD'));
    start_ts  TIMESTAMPTZ := (target_date::TIMESTAMP AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((target_date + 1)::TIMESTAMP AT TIME ZONE 'UTC');
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF user_inbox FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$ LANGUAGE plpgsql;

-- ============================================================================
-- 7. 推送全链路回执流水表与任务漏斗汇总表（v1 按天分区，v2 可平滑迁移至 ClickHouse）
-- ============================================================================
CREATE TABLE delivery_logs (
    id                 BIGSERIAL,
    app_id             BIGINT NOT NULL,
    task_id            BIGINT NOT NULL,
    msg_id             BIGINT NOT NULL,
    user_id            VARCHAR(64),
    device_id          VARCHAR(64) NOT NULL,
    -- 通道标识由应用层校验（如 ws/tcp/webpush/apns/fcm/hms/xiaomi 等），避免扩展通道时迁移 Schema
    channel            VARCHAR(32) NOT NULL CHECK (channel ~ '^[a-z0-9_-]+$'),
    -- 五级主转化漏斗：accepted -> dispatched -> delivered -> displayed -> clicked；另含 2 类终态/异常：failed、revoked
    event_type         VARCHAR(16) NOT NULL
                       CHECK (event_type IN ('accepted', 'dispatched', 'delivered', 'displayed', 'clicked', 'failed', 'revoked')),
    error_code         VARCHAR(64),
    error_msg          TEXT,
    latency_ms         INT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE delivery_logs_default PARTITION OF delivery_logs DEFAULT;

-- 单条消息全链路排障查询
CREATE INDEX idx_delivery_logs_app_msg
    ON delivery_logs (app_id, msg_id, created_at);

-- 按任务聚合统计（兜底对账用；实时大盘优先读取 Redis 计数与 task_funnel_stats 汇总表）
CREATE INDEX idx_delivery_logs_app_task_event
    ON delivery_logs (app_id, task_id, event_type, created_at);

-- 任务级漏斗计数汇总表（由 Redis 计数定期刷盘或事件流增量累加，避免实时扫描 delivery_logs 大表）
CREATE TABLE task_funnel_stats (
    app_id             BIGINT NOT NULL,
    task_id            BIGINT NOT NULL,
    event_type         VARCHAR(16) NOT NULL
                       CHECK (event_type IN ('accepted', 'dispatched', 'delivered', 'displayed', 'clicked', 'failed', 'revoked')),
    total              BIGINT NOT NULL DEFAULT 0 CHECK (total >= 0),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (app_id, task_id, event_type)
);

-- 辅助函数：按日期（UTC）创建 delivery_logs 日分区
CREATE OR REPLACE FUNCTION create_delivery_logs_partition(target_date DATE)
RETURNS VOID AS $$
DECLARE
    part_name TEXT := format('delivery_logs_%s', to_char(target_date, 'YYYYMMDD'));
    start_ts  TIMESTAMPTZ := (target_date::TIMESTAMP AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((target_date + 1)::TIMESTAMP AT TIME ZONE 'UTC');
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF delivery_logs FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$ LANGUAGE plpgsql;

-- 辅助函数：一次性预建今日及未来 N 天的日分区（UTC）
CREATE OR REPLACE FUNCTION ensure_partitions_ahead(days_ahead INT DEFAULT 7)
RETURNS VOID AS $$
DECLARE
    base_date DATE := (NOW() AT TIME ZONE 'UTC')::DATE;
    d         INT;
BEGIN
    FOR d IN 0..days_ahead LOOP
        PERFORM create_user_inbox_partition(base_date + d);
        PERFORM create_delivery_logs_partition(base_date + d);
    END LOOP;
END;
$$ LANGUAGE plpgsql;

-- 辅助函数：按保留天数清理过期日分区（仅删除 YYYYMMDD 后缀分区，跳过 default 分区）
CREATE OR REPLACE FUNCTION drop_expired_partitions(parent_table TEXT, retain_days INT DEFAULT 30)
RETURNS INT AS $$
DECLARE
    child       RECORD;
    part_date   DATE;
    cutoff_date DATE := ((NOW() AT TIME ZONE 'UTC')::DATE - retain_days);
    dropped     INT := 0;
BEGIN
    FOR child IN
        SELECT c.relname
        FROM pg_inherits i
        JOIN pg_class p ON p.oid = i.inhparent
        JOIN pg_namespace pn ON pn.oid = p.relnamespace
        JOIN pg_class c ON c.oid = i.inhrelid
        JOIN pg_namespace cn ON cn.oid = c.relnamespace
        WHERE p.relname = parent_table
          AND pn.nspname = current_schema()
          AND cn.nspname = current_schema()
          AND c.relname ~ ('^' || parent_table || '_[0-9]{8}$')
    LOOP
        part_date := to_date(right(child.relname, 8), 'YYYYMMDD');
        IF part_date < cutoff_date THEN
            EXECUTE format('DROP TABLE IF EXISTS %I', child.relname);
            dropped := dropped + 1;
        END IF;
    END LOOP;
    RETURN dropped;
END;
$$ LANGUAGE plpgsql;

-- 初始化时立即预建未来 7 天日分区，防止首日写入落入 *_default 分区
SELECT ensure_partitions_ahead(7);
