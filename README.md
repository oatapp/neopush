# NeoPush

NeoPush is a modular Go multi-platform push notification service supporting **Web, iOS, and Android** with a custom 16-byte binary WebSocket protocol, QoS 1 reliable delivery & catch-up sync, multi-vendor offline dispatchers, and operational governance.

## Key Features

- **16-Byte Binary Framing (`pkg/protocol`)**: Zero-network-dependency framing with Proto3 & JSON codecs, LZ4/Zstd compression (`64 KiB` raw / `256 KiB` decompressed zip-bomb protection), `AUTH`, `PING/PONG`, `PUSH/PUSH_ACK`, `SYNC`, `SUB`, `RECONNECT`, `KICK`, `REVOKE`, `RECEIPT`, `ERROR`, and session-validated `DEVICE_UPDATE_REQ/RESP`.
- **Self-Contained Client SDKs (`sdk/web|ios|android`)**: Only a single backend token-mint endpoint (`POST /v1/auth/token`) is required. After WebSocket authentication, SDKs automatically persist `device_id`, collect OS/browser/model/User-Agent/locale/timezone telemetry, discover `vapid_public_key`, sync offline push tokens / Web Push subscriptions, update DND preferences, and bridge background Service Worker receipts over the validated socket.
- **Device Environment Analytics (`internal/deviceenv`, `GET /v1/devices/analytics`)**: Zero-dependency UA enrichment & bounded `env_meta` JSONB storage with multi-dimensional breakdowns (`platform`, `os`, `browser`, `vendor`, `app_version`, `sdk_version`, `locale`, `timezone`) surfaced in the Tenant Portal and Dev Console.
- **Stateless WebSocket Gateway (`internal/gateway`)**: 64-shard in-memory connection manager (`conn_id` / `user_id` / `topic`), zero-DB HS256 JWT verification with cached app keys, origin allow-list & connection/upgrade limits, QoS 1 inflight retry & offline fallback, and graceful `RECONNECT` drain.
- **Pluggable Message Bus (`internal/bus`)**: Priority-isolated `realtime`, `batch`, and `analytics` lanes backed by **Memory**, **Redis Streams** (consumer-group-safe `XTRIM MINID`, lag backpressure, dead gateway lane reaping), or **Apache Kafka** (`franz-go` with SASL/TLS, all-ISR acks, DLQ).
- **Distributed Node ID Leasing (`internal/nodeid`)**: Redis `SET NX PX` + Lua CAS renewal/release prevents Snowflake ID collisions across autoscaled replicas (`NEOPUSH_NODE_ID=auto`).
- **CAS Online Router (`internal/router`)**: Redis Hash routing with Lua CAS cleanup (`conn_id` check), lazy stale-route purging on gateway expiry, and monotonic per-device ACK cursors.
- **QoS 1 & Broadcast Safety (`internal/logic`)**: Authoritative PostgreSQL `user_seq` monotonic cursors, partition-pruned `SYNC_REQ` with `target_device_id` and `fallback_devices` deduplication, QoS 0 broadcast write-amplification protection, localized templates, overnight DND, user-timezone daily caps, and structured `all`/`any`/`not` tag filters.
- **Offline Vendor Dispatchers (`internal/dispatcher`)**: Unified `Provider` interface for **Web Push (VAPID + RFC 8291)**, **iOS APNs (HTTP/2 + `.p8`)**, **Android FCM HTTP v1**, **Huawei HMS**, and **Xiaomi MiPush** with DryRun fallback, exponential backoff retry, and automatic invalid-token deactivation.
- **Scheduler, Analytics & Console (`internal/scheduler`, `internal/analytics`, `web/`)**: `FOR UPDATE SKIP LOCKED` + CAS scheduled & per-timezone delivery, automated daily UTC partition creation/retention, five-stage funnel + `failed`/`revoked` counters, HMAC-signed async webhooks with DLQ, Prometheus `/metrics`, and an embedded zero-build Web Console.

## Quick Start (Single Binary, Zero External Dependencies)

```bash
# Build server
make build

# Run in all-in-one mode with in-memory storage/router and built-in demo app
./bin/neopush --mode=all --http-addr=:8080

# Or configure via a TOML file (overridden by NEOPUSH_* env vars and CLI flags)
./bin/neopush --config=deploy/neopush.example.toml
```

Open **http://localhost:8080** to use the embedded Web Console (connect a live 16B binary WebSocket client, send test pushes, and watch the live funnel).

## Production & Distributed Mode (PostgreSQL 16 + Redis 7)

```bash
# 1. Start PostgreSQL + Redis (or run the full distributed stack via --profile distributed)
make docker-up

# 2. Apply embedded SQL migrations (required in production)
NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
./bin/neopush migrate up

# 3. Bootstrap an initial platform administrator for Admin Dashboard (http://127.0.0.1:9090/admin)
NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
./bin/neopush admin create-user --username=admin --password="change-this-strong-password"

# 4. Run in production mode (strict startup checks; admin & /metrics isolated on NEOPUSH_ADMIN_ADDR)
NEOPUSH_ENV=production \
NEOPUSH_NODE_ID=1 \
NEOPUSH_GATEWAY_ID=gw-prod-1 \
NEOPUSH_DRY_RUN_VENDORS=false \
NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
NEOPUSH_REDIS_ADDR="127.0.0.1:6379" \
NEOPUSH_MASTER_KEY="<64-hex-char-32-byte-aes-256-key>" \
./bin/neopush --mode=all --http-addr=:8080 --admin-addr=127.0.0.1:9090
```

Split services horizontally via `--mode=logic|gateway|dispatcher|scheduler|admin|portal`, or launch the full multi-container topology with:

```bash
docker compose -f deploy/docker-compose.yml --profile distributed up --build
```

Kubernetes base manifests are provided in [deploy/k8s/neopush.yaml](deploy/k8s/neopush.yaml), and a multi-stage `Dockerfile` is included at the repository root.

- **Admin Dashboard** (internal listener `NEOPUSH_ADMIN_ADDR`, `/admin` & `/admin/v1/*`): local username/password login (PBKDF2-SHA256 + login throttling), tenant/app/quota management, master-key rotation, audit logs, and Prometheus `/metrics`.
- **Tenant Portal** (public listener, `/portal` & `/portal/v1/*`): OIDC PKCE SSO (platform default or per-tenant IdP), 1:N tenant-to-apps RBAC (`owner`/`operator`/`viewer`), write-only vendor credentials, dual-secret rotation with grace period, push composer/cancel, and task funnel analytics.
- **Health Probes**: `/livez` (process liveness) and `/readyz` (storage/Redis connectivity + gateway draining state).

## Testing & Benchmarking

```bash
make test              # Unit tests with -race -shuffle=on
make vet               # Static checks
make test-integration  # Integration tests against real PG/Redis (set NEOPUSH_TEST_POSTGRES_DSN & NEOPUSH_TEST_REDIS_ADDR)

# Build and run built-in load benchmark against a running server
make build-bench
./bin/neopush-bench --url=http://127.0.0.1:8080 --conns=100 --pushes=200
```

## Documentation

- [docs/README.md](docs/README.md) — Documentation index
- [docs/guidance/README.md](docs/guidance/README.md) — Role-based user, operator, SDK, and SRE guides
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — System architecture, 16B binary protocol, QoS 1 loop, storage split, and v2 roadmap
- [AGENTS.md](AGENTS.md) — Module boundaries, coding standards, and repository index
