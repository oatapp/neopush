# AGENTS.md

NeoPush 是 Go 实现的多平台 Push 服务（Web / iOS / Android）。本文档供 AI 编程代理与开发者快速定位规范、模块边界与工程约束。

## 核心约束

- **语言与风格**：Go 1.25+（当前 `go.mod` 为 `go 1.26.0`），遵循 `gofmt -s` / `go vet`，优先使用标准库，避免重型框架（仅引入轻量必要依赖：`pgx/v5`、`go-redis/v9`、`coder/websocket`、`franz-go`、`protobuf`、`lz4`、`zstd`、`BurntSushi/toml`）。
- **日志与错误**：使用全局 `log/slog`（禁止将 `*slog.Logger` 作为字段或参数传递）；错误统一以 `fmt.Errorf("...: %w", err)` 包装并用 `errors.Is` / `errors.AsType` 判断，仅在边界处理一次。
- **并发与生命周期**：所有 I/O 函数首个参数为 `ctx context.Context`（不存入 struct）；所有后台 goroutine 必须受 `ctx.Done()` 与 `sync.WaitGroup` 管控，确保优雅退出零泄漏。
- **模块化边界**：
  - `pkg/protocol`：纯编解码包，**禁止**引入 `net/http`、WebSocket 或存储依赖。
  - `internal/gateway`：**禁止**直接操作 PostgreSQL 或引入 `internal/storage`，仅与 `router` 及 `Backend` 接口交互。
  - `internal/dispatcher`：所有厂商实现统一实现 `Provider` 接口，返回标准化错误类型（`ErrKindRetryable` / `ErrKindInvalidToken` / `ErrKindFatal`）。
  - `internal/bus` / `internal/analytics`：通过接口隔离实现，确保 v1（内存/Redis/PG）可平滑替换 v2（Kafka/ClickHouse）。
- **安全与防 OOM**：
  - Redis 在线路由清理**必须**使用 Lua CAS 校验 `conn_id`，禁止无条件 `HDEL`。
  - 帧头 `BodyLen` 必须校验上限（`64 KiB`），解压后载荷同样校验上限（`256 KiB`），防止压缩炸弹与 OOM。
  - `app_secret`、厂商密钥与 Webhook Secret 落库前必须经 AES-256-GCM 加密（主密钥通过环境变量注入，密文带版本前缀以支持轮换）。

## 目录速查

- `cmd/neopush/`：全量一体化主入口（`--mode=all|gateway|logic|dispatcher|scheduler|admin|portal`，含 `healthcheck` 子命令）
- `cmd/{gateway,logic,dispatcher,scheduler,admin,portal,migrate}/`：按组件拆分的独立精简二进制入口（缩小攻击面与二进制体积，由 CI `go list -deps` 校验依赖隔离）
- `cmd/bench/`：内置 WebSocket 与推送延迟压测工具
- `internal/runtime/`：分层运行时公共包（`cli`、`migratecmd`、`admincmd`、`probe`、`base`）
- `pkg/protocol/`：16B 二进制帧编解码、压缩与 Proto3/JSON 消息载荷编解码
- `pkg/snowflake/`：单调 64 位全局唯一 ID 生成器
- `api/proto/v1/`：Protobuf 协议定义
- `internal/netguard/`：SSRF 防护安全 HTTP 客户端、`trusted_proxies` 感知的客户端 IP 解析与 URL/DeepLink 校验
- `internal/config/`：TOML 文件与环境变量配置加载、优先级合并、TLS 1.2+ 配置与 AES-256-GCM `KeyRing` 密钥轮换
- `internal/storage/`：`Store` 接口、`MemoryStore`、`PostgresStore`，含完整数据库结构快照 `neopush.sql` 与 `migrations/` 迁移脚本
- `internal/router/`：在线路由（内存 + Redis Lua CAS）与设备级单调 ACK 游标
- `internal/gateway/`：64 分片连接管理器、HS256 JWT 缓存验签、WebSocket 二进制网关与优雅排空
- `internal/nodeid/`：基于 Redis `SET NX PX` + Lua CAS 续约/释放的 Snowflake 节点 ID 分布式租约
- `internal/bus/`：分级消息总线（`realtime` / `batch` / `analytics`，Memory + Redis Streams 安全裁剪/背压 + Kafka `franz-go`）
- `internal/logic/`：推送引擎、QoS 1 `user_seq`/`user_inbox` 闭环、模板渲染、DND、日频控与限速
- `internal/dispatcher/`：Web Push（VAPID + RFC 8291）、APNs（`.p8`）、FCM v1、华为 HMS、小米 MiPush 适配器与 DryRun
- `internal/scheduler/`：PG `FOR UPDATE SKIP LOCKED` 定时/按时区调度、日分区维护与 Redis ZSet 重试队列
- `internal/analytics/`：五级转化漏斗 + `failed`/`revoked` 统计、Prometheus `/metrics` 与 HMAC 签名异步 Webhook
- `internal/server/`：`/v1` REST API、HMAC-SHA256 防重放鉴权中间件与 `/ws` / 管控台挂载
- `web/`：`//go:embed` 零构建静态管控台（拆分为 `web/shared`、`web/admin`、`web/portal`、`web/static` 四个独立子包，避免交叉打包静态资源）
- `sdk/web|ios|android/`：三端轻量客户端 SDK 与 Service Worker 示例
- `deploy/`：基础设施 Compose（`docker-compose.yml`）、拆分构建 Dockerfile（`docker/` + `docker-bake.hcl`）、分组件配置模板（`config/`）、模块化 Compose（`compose/`）与 Kustomize K8s 加固清单（`k8s/`）

## 常用命令

```bash
make hooks-install     # 启用仓库内置 Git Hooks（.githooks/pre-commit & pre-push）
make fmt               # 格式化全部 Go 文件（gofmt -s -w .）
make lint              # 本地静态检查（go mod verify、gofmt -s、边界隔离、web JS 语法、go vet、golangci-lint）
make lint-fix          # 自动修复格式化与可自动修复的 lint 问题
make check             # 本地完整 CI 预检（lint + 单元测试 + integration 编译检查）
make test              # 运行全部单元测试（-race -shuffle=on）
make test-integration  # 在真实 PostgreSQL/Redis 上运行 integration 测试
make vet               # 静态检查
make build             # 编译一体化 bin/neopush
make build-all         # 编译一体化与全部拆分组件二进制（bin/{gateway,logic,dispatcher,scheduler,admin,portal,migrate}）
make build-bench       # 编译 bin/neopush-bench
make docker-up         # 启动本地 PostgreSQL + Redis
```

## 变更要求

- 新增或修改模块需附带对应 `*_test.go` 单元测试并确保 `make check`（含 `gofmt -s`、边界检查、`go vet`、`golangci-lint`、`go test -race -shuffle=on ./...` 与 integration 编译校验）全部通过。
- 涉及 Lua CAS、PostgreSQL 分区、`FOR UPDATE SKIP LOCKED` 与 SQL 约束的变更，需同步维护 `//go:build integration` 集成测试。
- 新增或修改 `internal/storage/migrations/` 迁移脚本时，同步更新 `internal/storage/neopush.sql`（含 `-- Schema Version: <N>`），由 `TestSchemaSQLMatchesMigrations` 校验一致性。
- 修改架构边界、协议帧格式或对外 API 时，同步更新 `docs/ARCHITECTURE.md`、`README.md` 与相关 `docs/guidance/` 文档。
