# NeoPush 路线图（Roadmap）

## 已完成：v1（M1–M6 全量交付）

| 里程碑 | 核心交付 | 状态 |
| :--- | :--- | :--- |
| **M1 工程底座与协议层** | `pkg/protocol` 16B 二进制帧（Proto3/JSON、LZ4/Zstd、`64 KiB`/`256 KiB` 双上限、`REVOKE`/`RECEIPT`/`ERROR`）、`pkg/snowflake`、`internal/config` AES-256-GCM 密钥轮换、PostgreSQL 16 分区迁移（`user_seq`/`push_task_timezone_runs`/`task_funnel_stats`）与 `MemoryStore`/`PostgresStore` | 已完成 |
| **M2 长连接网关与路由** | 64 分片 `ConnManager`、Redis Lua CAS 在线路由与陈旧路由惰性清理、HS256 JWT 缓存验签、WebSocket Binary 网关、心跳淘汰与优雅停机 `RECONNECT` 排空 | 已完成 |
| **M3 核心引擎与 QoS 1** | `realtime`/`batch` 分级消息总线（Memory + Redis Streams）、`/v1` HMAC-SHA256 防重放 API、单推/批量/Topic/广播路由（大广播 QoS 0 防写放大）、`user_seq` 权威递增、设备级 ACK、`target_device_id` 过滤与 `fallback_devices` 防重降级 | 已完成 |
| **M4 多平台厂商通道** | 统一 `Provider` 接口与错误分类；Web Push（VAPID ES256 + RFC 8291 `aes128gcm`）、iOS APNs（HTTP/2 + `.p8` JWT）、Android FCM HTTP v1、华为 HMS、小米 MiPush 适配器、DryRun 与 `InvalidToken` 自动清理 | 已完成 |
| **M5 调度、治理与观测** | PG `FOR UPDATE SKIP LOCKED` + CAS 定时与按时区子任务调度、日分区预建/清理/DEFAULT 告警、结构化标签圈人（`all`/`any`/`not` Keyset 分页）、多语言模板、用户时区日频控、跨午夜 DND、消息撤回、五级漏斗 + 2 类终态汇总、HMAC 签名 Webhook 重试与 DLQ、Prometheus `/metrics` | 已完成 |
| **M6 SDK、管控台与压测** | Web TypeScript SDK + Service Worker、iOS Swift SDK、Android Kotlin SDK、单二进制 `//go:embed` Web 管控台、`cmd/neopush` 全角色入口与 `cmd/bench` 压测工具 | 已完成 |

---

## 已完成：v1.x 生产加固（Phase 1–3）

- **安全与生产启动守卫**：`NEOPUSH_ENV=production` 强制校验主密钥、PostgreSQL/Redis 连接、唯一 `NODE_ID`/`GATEWAY_ID`、禁止默认 DryRun 与 Demo 密钥；SSRF 防护（`internal/netguard` 拦截内网/元数据 IP 与重定向）；HMAC 覆盖 Query String、Redis 跨节点防重放与 `413` 请求体上限；WS `device_id` Claim 强校验与 `QPSLimit` 限流。
- **分布式角色拆分与高可靠总线**：支持 `--mode=all|gateway|logic|dispatcher|scheduler|admin|portal` 独立部署；`RedisStreamBus` 支持 `XAUTOCLAIM` 崩溃恢复与 DLQ 死信流；`logic` 经 `router` + 按网关分流 `bus.GatewayLane(gw_id)` 实现跨网关在线推送与撤回；Redis Pub/Sub 广播 `AppSecret` 轮换失效事件。
- **异步租约调度与厂商凭证刷新**：大广播/Topic/标签推送异步落库并由带租约与断点续传游标（`cursor_last_id`）的多 Worker 调度器执行，支持任务取消与崩溃自动重收；内置 FCM Service Account RS256 OAuth2 与华为 HMS OAuth2 自动签发/刷新；Web Push `410/404` 设备级 Token 清理与 RFC 8188 长度校验；64 位 Snowflake ID 在 JSON API/WS/SDK 中统一字符串序列化防 JS 精度丢失；Zstd 解码器池化与有序优雅停机。
- **高吞吐统计与分离管控面**：`analytics` 支持异步 `pgx.CopyFrom` 批量写入、内存漏斗聚合、多 Worker 按租户隔离 Webhook 投递与持久化 DLQ；新增内置嵌入式迁移命令（`neopush migrate up|status`）、`/livez` + `/readyz` 探针、`Dockerfile`、分布式 `docker-compose` 与 Kubernetes 清单；独立 Admin Dashboard（内网端口 + 本地密码登录 + 审计日志）与 Tenant Portal（OIDC PKCE SSO + 1:N `tenants`→`apps` 多应用 RBAC + 双密钥无缝轮换）。

---

## 远期演进：v2 百万级架构

- **网络层升级**：基于零依赖 `pkg/protocol` 接入 `gnet`/`netpoll`（epoll/kqueue）与 QUIC/HTTP3，实现单机百万长连接与内核参数调优。
- **基础设施平滑替换**：通过既有接口将 `bus.Queue` 由 Redis Streams 切换至 Kafka，将 `analytics.Sink` 由 PostgreSQL 切换至 ClickHouse 实时 OLAP。
- **超大规模推送与存储**：引入共享 `broadcast_inbox` + Topic 级游标支撑可补拉大广播；标签圈人升级至 RoaringBitmap；`user_inbox` 迁往 ScyllaDB 并支持跨机房多活。
- **智能运营能力**：A/B Test 自动流量分配、发送时间智能预测（STO）与多角色企业级 RBAC。
