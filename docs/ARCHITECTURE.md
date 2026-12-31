# NeoPush 架构说明（Architecture）

NeoPush 是一个面向 **Web / iOS / Android** 的高并发推送服务。v1 采用 **Go 模块化单体 + 可拆分角色**（`all | gateway | logic | dispatcher | scheduler`），仅依赖 PostgreSQL 16 与 Redis 7（支持 Standalone / Sentinel / Cluster 与 TLS/ACL，可选 Kafka 作为内部消息总线，开发/测试模式支持全内存零外部依赖启动）；通过清晰的接口边界预留 v2 百万级演进路径（`gnet`/QUIC、ClickHouse）。

## 1. 分层与核心组件

1. **接入与管控 API（`internal/server` / `internal/portal` / `internal/admin`）**：统一采用 `/v1/...` 版本化路径；服务端 S2S 多租户鉴权（`X-App-Key` + `X-Timestamp` + `X-Nonce` + `X-Signature` HMAC-SHA256，校验 ±5 分钟窗口、`X-Nonce` 格式与 `maxNonceCacheSize` 上限、按可信代理 IP 的失败限流）；提供应用管理、`/v1/auth/token` 客户端短期 JWT 签发、设备注册与显式 `BindUser`/`UnbindUser`、GDPR 设备/用户数据删除、标签/Topic 管理、推送（含 `source` 来源标识与载荷边界/DeepLink/URL 校验）与撤回、回执上报、任务漏斗与消息链路排障。全站响应附加安全头（`X-Content-Type-Options`、`X-Frame-Options`、`Referrer-Policy`、`Permissions-Policy`、`Cache-Control: no-store` 与 TLS 下 HSTS），后台登录使用 `DummyVerifyPassword` 均衡耗时，会话 Cookie 按 `/admin`、`/portal` 路径隔离；TLS 默认在边缘 LB（Nginx/Envoy）终结，亦支持直接配置 `NEOPUSH_TLS_CERT_FILE`/`NEOPUSH_TLS_KEY_FILE` 及独立 `NEOPUSH_ADMIN_TLS_*`（均强制 TLS 1.2+ AEAD 套件）。
2. **长连接网关（`internal/gateway`）**：基于 `coder/websocket` 维持 WebSocket Binary 长连接；内置 64 分片内存连接索引（`conn_id` / `user_id` / `device_id` / `topic`，匿名设备重连同样按 `device_id` 踢除旧连接），负责 `AUTH` 鉴权（`NEOPUSH_WS_AUTH_TIMEOUT` 默认 5s、鉴权前收包上限 `16 KiB` 且拒绝压缩 `AUTH_REQ`、统一返回 `"unauthorized"` 防止 `app_id` 枚举）、Origin 白名单校验（`NEOPUSH_WS_ALLOWED_ORIGINS`，生产环境禁止 `"*"`）、`trusted_proxies` 感知的真实客户端 IP 解析、单 IP 建连限速（`ipUpgradeLimiter` 上限 50k）、单 IP 并发连接上限（覆盖命名与匿名及待鉴权连接）、单 IP 鉴权失败封禁（`ipAuthGuard`）、单连接帧速率限制、违规计数断开（`maxViolationsPerConn = 10`，触发 `StatusPolicyViolation`）、单用户与总连接数上限（生产环境默认 `100000` 且要求 `> 0`）、心跳超时回收、QoS 1 在途重试窗口与优雅停机。
   - **JWT 零 DB 验签**：客户端使用由业务端或 `/v1/auth/token` 以 `AppSecret` 签发的短期 HS256 JWT，客户端 SDK 永不持有 `AppSecret`。`gateway` 不引入或直连 PostgreSQL，通过 `Backend` 接口加载解密后的验签密钥并存入本地短 TTL `SecretCache`（支持调用 `InvalidateAppSecret` 主动失效，负缓存设容量上限）；验签严格校验 Token 长度（≤4096）、`typ`、`AppID > 0`、`nbf`/`iat` 时钟偏移（60s）、最大生命周期（7 天）与 `UserID`/`DeviceID` 控制字符。
   - **优雅停机（Graceful Drain）**：收到停机信号后下发带随机抖动的 `RECONNECT`，等待短暂窗口回收在途 `PUSH_ACK`，关闭连接后将剩余未确认的 QoS 1 消息经 `OnOfflineFallback` 降级至离线通道，并通过 CAS 清理在线路由。
3. **在线路由层（`internal/router`）**：基于 Redis Hash 维护 `np:route:{app:uid}` -> `device_id` -> `{gw_id, conn_id, platform, ts}`，断连使用 Lua CAS 校验 `conn_id` 防止旧连接误删新连接。因 Redis 7.4 前 Hash 字段不支持单独过期，查询路由时若发现 `np:gw:alive:{gw_id}` 已失效则立即以 Lua CAS 惰性摘除陈旧路由；设备级 ACK 游标 `np:ack:{app:uid}:{device_id}` 通过 Lua 脚本单调递增维护。
4. **调度与逻辑核心（`internal/logic`）**：实现幂等去重（`biz_msg_id`）、多语言模板渲染（`{{var}}` 替换 + 语言回退）、按用户/设备时区计算的日频控（缺省 UTC）、支持跨午夜窗口的免打扰（DND）、结构化标签圈人（`all`/`any`/`not` + Keyset 分页）、广播平滑限速与在线/离线双轨分流。
   - **大广播防写放大**：单推与小批量用户推默认走 **QoS 1**（写 `user_inbox`）；Topic、标签圈人与全量广播在 v1 默认走 **QoS 0 + 离线厂商通道**（不按用户逐行写 `user_inbox`），避免百万级广播压垮 PG；v2 可扩展共享 `broadcast_inbox`。
   - **匿名设备定位**：`user_id` 为空的匿名设备（如未登录 Web Push）支持 `device` 单推、标签圈人与广播（QoS 0 / Web Push）；用户级 QoS 1 收件箱与 Topic 订阅要求绑定 `user_id`。
5. **内部消息总线（`internal/bus`）**：提供 `MemoryBus`、`RedisStreamBus` 与 `KafkaBus`（基于 `franz-go`）三种实现，按 `realtime`（高优单推）、`batch`（批量/广播）与 `analytics`（投递遥测持久化）分级隔离。
   - **Redis Streams 安全裁剪与背压**：移除无条件 `MAXLEN` 截断，改用消费组安全 `XTRIM MINID`（同时检查各组 `LastDeliveredID` 与未确认 `XPending.Lower`）防止未消费消息被静默丢弃；当未消费积压达到 `NEOPUSH_BUS_MAX_PENDING_LAG` 时返回 `ErrBusBackpressure`；调度器定期回收已下线网关的 `np:bus:gw:*` 遗留流并将孤儿在线消息降级离线通道。
   - **Kafka 总线（`NEOPUSH_BUS_DRIVER=kafka`）**：使用 `AllISRAcks` 同步生产、`CooperativeStickyBalancer` 消费组与手动 offset 提交，支持 SASL（PLAIN / SCRAM-SHA-256 / SCRAM-SHA-512）、TLS 与压缩（zstd/lz4/snappy/gzip）；有毒消息经有界指数退避后投递 `.dlq` 主题并提交 offset 防止阻塞分区。
6. **厂商通道适配层（`internal/dispatcher`）**：统一 `Provider` 接口与动态注册表（厂商标识由应用层校验，不硬编码数据库 CHECK 约束），内置 Web Push（VAPID ES256 + RFC 8291 `aes128gcm`）、iOS APNs（HTTP/2 + `.p8` ES256 JWT）、Android FCM HTTP v1、华为 HMS 与小米 MiPush 适配器，支持无凭证 DryRun 联调、`Retry-After` 响应头遵循、单厂商熔断器、指数退避重试与 `InvalidToken` 自动置失效；并对 FCM `project_id`/HMS `app_id` 做格式校验与路径转义、定期清理过期 OAuth Token 缓存；离线推送载荷统一透传 `source`（如 `api` / `web`）。
7. **延时、定时、节点租约与分区维护调度（`internal/scheduler` / `internal/nodeid`）**：
   - **Snowflake 节点 ID 租约**：通过 Redis `SET NX PX` + Lua CAS 续约/释放唯一节点 ID（`NEOPUSH_NODE_ID=auto` 自动分配，或显式 ID 冲突检测），租约丢失时主动触发优雅停机并将 `/readyz` 置为不健康。
   - **单一事实源与原子延时队列**：PostgreSQL `push_tasks` 与 `push_task_timezone_runs` 为定时及按时区调度的权威源，多实例调度器通过 `FOR UPDATE SKIP LOCKED` + CAS 原子抢占，杜绝重复触发并支持记录“部分时区已完成”进度。Redis ZSet（Cluster 安全哈希标签 `np:delay:{shard}` / `np:delay:{shard}:inflight`）通过 Lua 原子 `ClaimDue` / `Ack` / `ReclaimExpired` 与唯一 `attempt_id` 实现至少一次延时重试。
   - **分区维护**：定时调用 `ensure_partitions_ahead(7)` 预建未来 7 天 UTC 日分区、调用 `drop_expired_partitions` 按保留期（默认 30 天）DROP 过期分区，并巡检 `user_inbox`、`delivery_logs` 与 `audit_logs` 的 `*_default` 分区非空告警。
8. **统计与回执（`internal/analytics`）**：记录 **五级转化漏斗**（`accepted -> dispatched -> delivered -> displayed -> clicked`）及 **2 类异常/终态**（`failed`、`revoked`），写入追加流水表 `delivery_logs`（批量写入失败自动重试并回退逐条插入，避免整批丢失）并增量更新 `task_funnel_stats` 汇总表，支持通过 `bus.LaneAnalytics` 持久化遥测流水（Kafka 默认开启），同时暴露零依赖 Prometheus `/metrics` 指标；异步 Webhook 携带全局唯一 `event_id`、`X-NeoPush-Timestamp` 与 `X-NeoPush-Signature: sha256=<HMAC>` 签名头，采用非阻塞最小堆定时器调度指数退避重试（慢租户不阻塞工作协程），失败记录落库 `webhook_dead_letters` 并支持通过管理端 `/admin/v1/webhooks/dlq` 查询与重放。

## 2. 自建长连接二进制协议（`pkg/protocol`）

采用 **16 字节定长帧头（大端序）+ 可选扩展头 + 变长载荷**，兼容 WebSocket Binary Frame、TCP 与 QUIC：

| 偏移 | 长度 | 字段 | 说明 |
| :--- | :--- | :--- | :--- |
| `0` | 1 B | `Magic` | 固定 `0x9E` |
| `1` | 1 B | `VerExt` | 高 4 位版本（`0x1`），低 4 位扩展头长度 `ExtLen`（以 4B 计，默认 `0`；紧随 16B 帧头，未知扩展按长度跳过） |
| `2` | 1 B | `Flags` | `Bit7` 保留（必须为 `0`）、`Bit6` IsDup、`Bit5..4` QoS(0/1)、`Bit3..2` Compress(0无/1LZ4/2Zstd)、`Bit1..0` Codec(0Proto/1JSON)；非法取值直接拒收 |
| `3` | 1 B | `Cmd` | `0x01/02` AUTH_REQ/RESP、`0x03/04` PING/PONG、`0x05/06` PUSH/PUSH_ACK、`0x07/08` SYNC_REQ/RESP、`0x09/0A` SUB_REQ/RESP（载荷内区分 subscribe/unsubscribe）、`0x0B` RECONNECT、`0x0C` KICK、`0x0D` REVOKE、`0x0E` RECEIPT、`0x0F` ERROR、`0x10/11` DEVICE_UPDATE_REQ/RESP |
| `4..7` | 4 B | `BodyLen` | 载荷字节数（不含 16B 帧头与扩展头，上限 `64 KiB`；解压后上限 `256 KiB` 防压缩炸弹；总帧长 `16 + ExtLen*4 + BodyLen`） |
| `8..15` | 8 B | `SeqID` | 连接内单调递增序列号 |

- **`AUTH_REQ`（`0x01`）鉴权与环境采集自动注册**：除 `app_id` / `token` / `device_id` / `platform` / `last_inbox_seq` 外，支持携带 `locale`、`timezone`、`app_version`、`os_name`、`os_version`、`browser_name`、`browser_version`、`device_model`、`sdk_version`、`user_agent`、`env_meta` 以及可选的缓存离线通道信息（`vendor` / `push_token` / `web_push_sub`）。服务端通过 `internal/deviceenv` 对 UA 进行零依赖解析与长度/体积裁剪（未传 `user_agent` 时回退至 HTTP 握手头），非破坏性地写入/刷新 `devices`（保留既有标签与免打扰配置），并在 `AUTH_RESP` 中下发 `vapid_public_key`（如已配置 Web Push，私钥永不出服务端）。
- **`DEVICE_UPDATE_REQ / RESP`（`0x10` / `0x11`）会话内自注册更新**：长连接鉴权建立后，当前会话即被视为已验证，SDK 可直接上报离线厂商 Token、`web_push_sub`、`clear_push_token`、环境信息及设备级 DND（`dnd_start_min` / `dnd_end_min` / `clear_dnd`），无需额外鉴权或业务端代理接口；`app_id` / `user_id` / `device_id` 严格取自已验签 JWT，`tags` 与 `user_id` 绑定/解绑仍保持服务端权威。若上报的活跃离线 Token 已绑定在旧 `device_id` 上，会在同一事务内自动置失效防重复推送。
- **设备环境分析**：`GET /v1/devices/analytics`（S2S HMAC）与 `GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices/analytics` 返回活跃设备在 `platform`、`os_name`、`os`、`browser`、`vendor`、`app_version`、`sdk_version`、`locale`、`timezone` 维度的 Top-20 分布统计。
- **`PUSH`（`0x05`）消息载荷与来源标识（`source`）**：`PushMessage` Protobuf 字段 `12` 与 JSON `source` 字段透传消息来源（`^[a-z0-9][a-z0-9_.-]{0,31}$`，S2S `POST /v1/push` 默认 `"api"`，Tenant Portal 强制 `"web"`，Dev Console 发送 `"web"`），并同步携带于离线厂商载荷中。
- **`PUSH_ACK`（`0x06`）批量确认载荷**：携带 `msg_ids[]`（单帧上限 `256` 条）与设备当前已确认的 `max_inbox_seq`；网关按 `msg_ids[]` 清理在途重试条目并单调推进设备级 ACK 游标。
- **`REVOKE`（`0x0D`） / `RECEIPT`（`0x0E`） / `ERROR`（`0x0F`）**：分别用于服务端在线撤回（按 `msg_id`）、客户端上报 `displayed`/`clicked`（系统通知场景辅以 REST `/v1/receipts`）及统一协议错误/NACK 响应（携带 `code` 与 `ref_seq_id`）。

## 3. 可靠投递与断线重连闭环

- **心跳与退避**：客户端定时发送 16B `PING`，断连后按指数退避 + Full Jitter（1–30s）重连；网关定时扫描并回收超时僵尸连接。
- **权威 `inbox_seq`**：单推/小批量 QoS 1 消息通过 PostgreSQL `user_seq` 原子行锁 UPSERT 分配严格唯一且单调递增的 `inbox_seq`，写入 `user_inbox` 后再推网关；`AUTH_RESP` 直接读取 `user_seq`（O(1) 主键查询）返回 `latest_inbox_seq`，规避缓存丢失导致的序列回退。
- **设备级 ACK 与防重复降级**：`user_inbox` 不存用户级 `acked` 列（避免多端互串与分区表 UPDATE MVCC 膨胀），每台设备的 ACK 游标保存在 Redis `np:ack:{app:uid}:{device_id}` 与客户端本地。网关维护在途窗口，超时无 `PUSH_ACK` 重发 1 次（`IsDup=1`），仍失败则降级厂商离线通道，并将当前 `device_id` 记入 `user_inbox.fallback_devices`，避免重连 SYNC 时造成“系统通知 + 应用内”重复展示。
- **重连补拉（带分区裁剪）**：`AUTH_REQ` 携带 `last_inbox_seq`，存在差值时客户端发起 `SYNC_REQ` 分页拉取；查询强制携带 `created_at >= NOW() - max_ttl` 触发分区裁剪，并过滤 `(target_device_id IS NULL OR target_device_id = device_id)` 与 `NOT (device_id = ANY(fallback_devices))`，客户端本地再按 `msg_id` 幂等去重。

## 4. 存储分工

- **PostgreSQL**：`apps`（`app_secret_enc` / `vendor_configs_enc` / `webhook_secret_enc` 均经 AES-256-GCM 加密）、`devices`（`(app_id, vendor, push_token)` 活跃部分唯一索引与 `(app_id, tags)` `btree_gin` 复合索引）、`templates`、`push_tasks`（含 `000005`/`000006` 迁移定义的 `source SMALLINT NOT NULL DEFAULT 1`，`1:api 2:web 3:system`）、`push_task_timezone_runs`、`topic_subscriptions`、`user_seq`、`task_funnel_stats`，以及按 UTC 天范围分区的 `user_inbox`、`delivery_logs` 与 `audit_logs`。
- **Redis**：在线路由 `np:route:{app:uid}`、网关存活 `np:gw:alive:{gw_id}`、设备 ACK 游标 `np:ack:{app:uid}:{device_id}`、用户时区日频控 `np:freq:{app:uid}:YYYYMMDD`、内部消息总线流 `np:bus:{lane}`、厂商重试延时队列 `np:delay:{shard}`。

## 5. v2 演进边界与路线图

### 架构演进边界

1. `gateway` 不直连 PostgreSQL，保持无状态水平扩展。
2. `pkg/protocol` 零网络库依赖，可无痛切换 `gnet`/`netpoll`/QUIC。
3. 跨模块投递统一经 `bus.Queue`，已同时支持 Memory、Redis Streams 与 Kafka，业务层零改动。
4. 回执异步经 `analytics.Sink`，PostgreSQL → ClickHouse 零业务改动。

### 远期演进（v2 百万级架构）

- **网络层升级**：基于零依赖 `pkg/protocol` 接入 `gnet`/`netpoll`（epoll/kqueue）与 QUIC/HTTP3，实现单机百万长连接与内核参数调优。
- **基础设施平滑替换**：通过既有接口将 `analytics.Sink` 由 PostgreSQL 切换至 ClickHouse 实时 OLAP（消息总线已支持 Kafka）。
- **超大规模推送与存储**：引入共享 `broadcast_inbox` + Topic 级游标支撑可补拉大广播；标签圈人升级至 RoaringBitmap；`user_inbox` 迁往 ScyllaDB 并支持跨机房多活。
- **智能运营能力**：A/B Test 自动流量分配、发送时间智能预测（STO）与多角色企业级 RBAC。
