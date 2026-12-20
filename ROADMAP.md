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

## 下一阶段：v1.x 生产加固

- **多节点总线闭环**：完善 `gateway` 与 `logic` 独立部署模式下经 Redis Streams 跨节点转发在线推送及通过 Redis Pub/Sub 广播 `AppSecret` 轮换失效事件。
- **统计高频写缓冲**：在 `analytics.Service` 中引入 Redis `HINCRBY` 聚合缓冲层并定时批量刷入 `task_funnel_stats`，进一步降低超高 QPS 下的 PostgreSQL 写入压力。
- **厂商凭证自动刷新**：为 FCM Service Account OAuth2 与华为 HMS OAuth2 Token 增加内置自动签发与过期刷新，并扩展 OPPO / vivo / 荣耀等国内通道 `Provider`。
- **管控台安全与运维**：为管理接口增加独立管理员鉴权/RBAC、Webhook 死信持久化重放接口，以及在 CI 中接入真实 PostgreSQL/Redis 容器自动执行 `make test-integration` 与大规模压测基线验证（目标：单节点 4C8G ≥ 50,000 连接、≤ 12 KiB/连接，5,000 msg/s 下 p99 < 200ms）。

---

## 远期演进：v2 百万级架构

- **网络层升级**：基于零依赖 `pkg/protocol` 接入 `gnet`/`netpoll`（epoll/kqueue）与 QUIC/HTTP3，实现单机百万长连接与内核参数调优。
- **基础设施平滑替换**：通过既有接口将 `bus.Queue` 由 Redis Streams 切换至 Kafka，将 `analytics.Sink` 由 PostgreSQL 切换至 ClickHouse 实时 OLAP。
- **超大规模推送与存储**：引入共享 `broadcast_inbox` + Topic 级游标支撑可补拉大广播；标签圈人升级至 RoaringBitmap；`user_inbox` 迁往 ScyllaDB 并支持跨机房多活。
- **智能运营能力**：A/B Test 自动流量分配、发送时间智能预测（STO）与多角色企业级 RBAC。
