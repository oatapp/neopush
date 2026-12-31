# NeoPush

NeoPush is a modular Go multi-platform push notification service supporting **Web, iOS, and Android** with a custom 16-byte binary WebSocket protocol, QoS 1 reliable delivery & catch-up sync, multi-vendor offline dispatchers, and operational governance.

## Key Features

- **16-Byte Binary Framing (`pkg/protocol`)**: Zero-network-dependency framing with Proto3 & JSON codecs, LZ4/Zstd compression (`64 KiB` raw / `256 KiB` decompressed zip-bomb protection), `AUTH`, `PING/PONG`, `PUSH/PUSH_ACK`, `SYNC`, `SUB`, `RECONNECT`, `KICK`, `REVOKE`, `RECEIPT`, `ERROR`, and session-validated `DEVICE_UPDATE_REQ/RESP`.
- **Self-Contained Client SDKs (`sdk/web|ios|android`)**: Only a single backend token-mint endpoint (`POST /v1/auth/token`) is required. After WebSocket authentication, SDKs automatically persist `device_id`, collect OS/browser/model/User-Agent/locale/timezone telemetry, discover `vapid_public_key`, sync offline push tokens / Web Push subscriptions, update DND preferences, and bridge background Service Worker receipts over the validated socket.
- **Device Environment Analytics (`internal/deviceenv`, `GET /v1/devices/analytics`)**: Zero-dependency UA enrichment & bounded `env_meta` JSONB storage with multi-dimensional breakdowns (`platform`, `os`, `browser`, `vendor`, `app_version`, `sdk_version`, `locale`, `timezone`) surfaced in the Tenant Portal and Dev Console.
- **Stateless WebSocket Gateway (`internal/gateway`)**: 64-shard in-memory connection manager (`conn_id` / `user_id` / `device_id` / `topic`), zero-DB HS256 JWT verification with cached app keys and strict claim bounds, origin allow-list (no wildcard `*` in production), `trusted_proxies`-aware client IP resolution, per-IP concurrent connection / upgrade / auth-failure lockout / frame-rate limits, pre-auth compression blocking, violation-strike disconnects, QoS 1 inflight retry & offline fallback, and graceful `RECONNECT` drain.
- **Pluggable Message Bus (`internal/bus`)**: Priority-isolated `realtime`, `batch`, and `analytics` lanes backed by **Memory**, **Redis Streams** (consumer-group-safe `XTRIM MINID`, lag backpressure, dead gateway lane reaping), or **Apache Kafka** (`franz-go` with SASL/TLS, all-ISR acks, DLQ).
- **Distributed Node ID Leasing (`internal/nodeid`)**: Redis `SET NX PX` + Lua CAS renewal/release prevents Snowflake ID collisions across autoscaled replicas (`NEOPUSH_NODE_ID=auto`).
- **CAS Online Router (`internal/router`)**: Redis Hash routing with Lua CAS cleanup (`conn_id` check), lazy stale-route purging on gateway expiry, and monotonic per-device ACK cursors.
- **QoS 1 & Broadcast Safety (`internal/logic`)**: Authoritative PostgreSQL `user_seq` monotonic cursors, partition-pruned `SYNC_REQ` with `target_device_id` and `fallback_devices` deduplication, QoS 0 broadcast write-amplification protection, localized templates, overnight DND, user-timezone daily caps, and structured `all`/`any`/`not` tag filters.
- **Offline Vendor Dispatchers (`internal/dispatcher`)**: Unified `Provider` interface for **Web Push (VAPID + RFC 8291)**, **iOS APNs (HTTP/2 + `.p8`)**, **Android FCM HTTP v1**, **Huawei HMS**, and **Xiaomi MiPush** with DryRun fallback, exponential backoff retry, and automatic invalid-token deactivation.
- **End-to-End Push Source Tracking (`source`)**: Every push task and delivered message carries a validated `source` field (`api` default on S2S `POST /v1/push`, `web` unconditionally enforced on Tenant Portal and sent by Dev Console), persisted in `push_tasks.source`, propagated over the 16B binary protocol (`PushMessage` field `12`) and offline vendor payloads, filterable via `?source=`, and surfaced across Web UIs and SDKs.
- **Scheduler, Analytics & Console (`internal/scheduler`, `internal/analytics`, `web/`)**: `FOR UPDATE SKIP LOCKED` + CAS scheduled & per-timezone delivery, automated daily UTC partition creation/retention (including `audit_logs` default-partition alerting), five-stage funnel + `failed`/`revoked` counters, HMAC-signed async webhooks with DLQ, Prometheus `/metrics`, and an embedded zero-build Web Console.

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
NEOPUSH_POSTGRES_HOST="127.0.0.1" \
NEOPUSH_POSTGRES_PORT=5432 \
NEOPUSH_POSTGRES_USERNAME="neopush" \
NEOPUSH_POSTGRES_PASSWORD="neopush_dev_password" \
NEOPUSH_POSTGRES_DATABASE="neopush" \
NEOPUSH_POSTGRES_SSLMODE="disable" \
./bin/neopush migrate up

# 3. Bootstrap an initial platform administrator for Admin Dashboard (http://127.0.0.1:9090/admin)
NEOPUSH_POSTGRES_HOST="127.0.0.1" \
NEOPUSH_POSTGRES_PORT=5432 \
NEOPUSH_POSTGRES_USERNAME="neopush" \
NEOPUSH_POSTGRES_PASSWORD="neopush_dev_password" \
NEOPUSH_POSTGRES_DATABASE="neopush" \
NEOPUSH_POSTGRES_SSLMODE="disable" \
./bin/neopush admin create-user --username=admin --password="change-this-strong-password"

# 4. Run in production mode (strict startup checks; admin & /metrics isolated on NEOPUSH_ADMIN_ADDR)
NEOPUSH_ENV=production \
NEOPUSH_NODE_ID=1 \
NEOPUSH_GATEWAY_ID=gw-prod-1 \
NEOPUSH_DRY_RUN_VENDORS=false \
NEOPUSH_POSTGRES_HOST="127.0.0.1" \
NEOPUSH_POSTGRES_PORT=5432 \
NEOPUSH_POSTGRES_USERNAME="neopush" \
NEOPUSH_POSTGRES_PASSWORD="neopush_dev_password" \
NEOPUSH_POSTGRES_DATABASE="neopush" \
NEOPUSH_POSTGRES_SSLMODE="disable" \
NEOPUSH_REDIS_ADDR="127.0.0.1:6379" \
NEOPUSH_MASTER_KEY="<64-hex-char-32-byte-aes-256-key>" \
./bin/neopush --mode=all --http-addr=:8080 --admin-addr=127.0.0.1:9090
```

Run the all-in-one binary with `--mode=logic|gateway|dispatcher|scheduler|admin|portal`, build dedicated stripped per-component binaries (`bin/{gateway,logic,dispatcher,scheduler,admin,portal,migrate}`) for minimal attack surface and smaller binary size, or launch the full multi-container topology:

```bash
# Build all-in-one + split per-component binaries (or individual `make build-gateway`, etc.)
make build-all

# Modular distributed Docker Compose stack (uses deploy/compose/*.yml & deploy/docker/*.Dockerfile)
make docker-up-distributed

# Build per-component distroless images (or use `docker buildx bake -f deploy/docker-bake.hcl`)
make docker-build
```

Per-component assets live under:

- [deploy/docker/](deploy/docker/) & [deploy/docker-bake.hcl](deploy/docker-bake.hcl) — distroless non-root (`65532:65532`) component Dockerfiles (`gateway`, `logic`, `dispatcher`, `scheduler`, `admin`, `portal`, `migrate`)
- [deploy/config/](deploy/config/) — dedicated TOML configuration files per component
- [deploy/compose/](deploy/compose/) — modular Compose definitions (`infra.yml`, `distributed.yml`, and one file per component)
- [deploy/k8s/](deploy/k8s/) — Kustomize-ready manifests enforcing PSS `restricted`, default-deny `NetworkPolicy`, dedicated Secrets, and inline ConfigMaps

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
