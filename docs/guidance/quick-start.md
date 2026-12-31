# Quick Start & Deployment Modes

## Local development (single binary, zero external dependencies)

```bash
make build
./bin/neopush --mode=all --http-addr=:8080
```

In non-production mode without `NEOPUSH_POSTGRES_HOST` (or `NEOPUSH_POSTGRES_DSN`) or `NEOPUSH_REDIS_ADDR`, NeoPush starts with in-memory storage, router, bus, nonce store, QPS limiter, and session store, with vendor DryRun enabled (`NEOPUSH_DRY_RUN_VENDORS=true`).

- **Bootstrapped demo application:**
  - `app_key`: `demo_app_key`
  - `app_secret`: `demo_app_secret_change_me_32bytes`
- **Dev Console:** Open `http://localhost:8080` to connect a live 16-byte binary WebSocket client, register devices, edit templates, send test pushes, inspect message traces, and view the live delivery funnel.

## Production & distributed deployment

NeoPush requires **PostgreSQL 16** and **Redis 7** in production.

### Step 1: Start PostgreSQL & Redis (or full distributed stack)

```bash
# Infrastructure only (uses deploy/docker-compose.yml -> deploy/compose/infra.yml)
make docker-up

# Or launch the full role-split Docker Compose topology (deploy/compose/distributed.yml)
make docker-up-distributed

# Build individual distroless non-root component images (or `docker buildx bake -f deploy/docker-bake.hcl`)
make docker-build
```

Per-component deployment assets are organized under:

- [deploy/docker/](../../deploy/docker/) & [deploy/docker-bake.hcl](../../deploy/docker-bake.hcl) — per-component distroless Dockerfiles (`gateway`, `logic`, `dispatcher`, `scheduler`, `admin`, `portal`, `migrate`; root [Dockerfile](../../Dockerfile) builds `all`)
- [deploy/config/](../../deploy/config/) — per-component TOML configs (`gateway.toml`, `logic.toml`, `dispatcher.toml`, `scheduler.toml`, `admin.toml`, `portal.toml`, `migrate.toml`)
- [deploy/compose/](../../deploy/compose/) — modular Compose files (`infra.yml`, `migrate.yml`, `gateway.yml`, `logic.yml`, `dispatcher.yml`, `scheduler.yml`, `admin.yml`, `portal.yml`, `distributed.yml`)
- [deploy/k8s/](../../deploy/k8s/) — Kustomize-ready hardened manifests (`base/`, `migrate/`, and per-component directories with PSS `restricted`, default-deny Ingress/Egress `NetworkPolicy`, dedicated Secrets, and inline ConfigMaps; apply `deploy/k8s/migrate` Job explicitly before rolling out workloads)

### Step 2: Apply database migrations

Production mode (`NEOPUSH_ENV=production`) does **not** auto-migrate on startup; it verifies the schema version and exits if migrations are pending.

```bash
export NEOPUSH_POSTGRES_HOST="127.0.0.1"
export NEOPUSH_POSTGRES_PORT=5432
export NEOPUSH_POSTGRES_USERNAME="neopush"
export NEOPUSH_POSTGRES_PASSWORD="neopush_dev_password"
export NEOPUSH_POSTGRES_DATABASE="neopush"
export NEOPUSH_POSTGRES_SSLMODE="disable"

./bin/neopush migrate up
./bin/neopush migrate status
```

### Step 3: Bootstrap the first platform administrator

```bash
NEOPUSH_POSTGRES_HOST="127.0.0.1" \
NEOPUSH_POSTGRES_PORT=5432 \
NEOPUSH_POSTGRES_USERNAME="neopush" \
NEOPUSH_POSTGRES_PASSWORD="neopush_dev_password" \
NEOPUSH_POSTGRES_DATABASE="neopush" \
NEOPUSH_POSTGRES_SSLMODE="disable" \
./bin/neopush admin create-user \
  --username=admin \
  --password="replace-with-strong-password" \
  --email="ops@example.com"
```

Passwords must be at least 10 characters and are hashed with PBKDF2-SHA256.

### Step 4: Start the server in production mode

```bash
NEOPUSH_ENV=production \
NEOPUSH_NODE_ID=auto \
NEOPUSH_GATEWAY_ID=gw-prod-1 \
NEOPUSH_DRY_RUN_VENDORS=false \
NEOPUSH_POSTGRES_HOST="pg.internal" \
NEOPUSH_POSTGRES_PORT=5432 \
NEOPUSH_POSTGRES_USERNAME="neopush" \
NEOPUSH_POSTGRES_PASSWORD="<password>" \
NEOPUSH_POSTGRES_DATABASE="neopush" \
NEOPUSH_POSTGRES_SSLMODE="verify-full" \
NEOPUSH_REDIS_ADDR="redis.internal:6379" \
NEOPUSH_REDIS_TLS_ENABLED=true \
NEOPUSH_MASTER_KEY="<64-hex-char-32-byte-aes-256-key>" \
NEOPUSH_WS_ALLOWED_ORIGINS="https://app.example.com" \
NEOPUSH_PORTAL_OIDC_ISSUER="https://idp.example.com" \
NEOPUSH_PORTAL_OIDC_CLIENT_ID="neopush-portal" \
NEOPUSH_PORTAL_OIDC_CLIENT_SECRET="<oidc-client-secret>" \
NEOPUSH_PORTAL_OIDC_REDIRECT_URL="https://push.example.com/portal/v1/auth/callback" \
./bin/neopush --mode=all --http-addr=:8080 --admin-addr=127.0.0.1:9090
```

### Horizontal role splitting (dedicated binaries & `--mode`)

You can run NeoPush as a single process (`bin/neopush --mode=...`) or build dedicated stripped per-component binaries (`make build-all`, or individual targets like `make build-gateway`) to minimize linked dependencies, embedded assets, and attack surface:

| Binary | `--mode` | Runs |
| :--- | :--- | :--- |
| `bin/neopush` | `all` | All roles in one binary (admin & `/metrics` remain isolated on `NEOPUSH_ADMIN_ADDR`) |
| `bin/logic` | `logic` | S2S `/v1/*` REST API and push engine (enqueues bulk tasks and vendor jobs to bus) |
| `bin/gateway` | `gateway` | WebSocket `/ws` long-connection gateway, bus consumer, and Redis secret-invalidation subscriber |
| `bin/dispatcher` | `dispatcher` | Offline vendor dispatcher bus workers |
| `bin/scheduler` | `scheduler` | Leased scheduled/timezone task execution (`FOR UPDATE SKIP LOCKED`) and UTC daily partition maintenance |
| `bin/admin` | `admin` | Isolated Admin Dashboard (`/admin`, `/admin/v1/*`), `/metrics`, and `create-user` subcommand |
| `bin/portal` | `portal` | Public Tenant Portal (`/portal`, `/portal/v1/*`) on `NEOPUSH_HTTP_ADDR` |
| `bin/migrate` | — | Minimal schema migration CLI (`up` / `status`; zero Redis/Kafka/WS/web dependencies) |

## Configuration via TOML file

NeoPush supports loading configuration from a TOML file in addition to `NEOPUSH_*` environment variables and CLI flags. See [deploy/neopush.example.toml](../../deploy/neopush.example.toml) for a fully commented example covering every section and option.

```bash
# Pass the config file via --config
./bin/neopush --config=/etc/neopush/config.toml

# Or via NEOPUSH_CONFIG (--config takes precedence if both are set)
NEOPUSH_CONFIG=/etc/neopush/config.toml ./bin/neopush

# Operational subcommands also accept --config (before or after the action for migrate)
./bin/neopush migrate --config=/etc/neopush/config.toml up
./bin/neopush migrate status --config=/etc/neopush/config.toml
./bin/neopush admin create-user --config=/etc/neopush/config.toml \
  --username=admin --password="replace-with-strong-password"
```

- **Precedence (highest to lowest):** CLI flags (`--mode`, `--http-addr`, `--admin-addr`) → `NEOPUSH_*` environment variables → TOML file → built-in defaults.
- **Strict validation:** Unknown/misspelled TOML keys are rejected at startup. Durations must be quoted strings (e.g. `"30s"`, `"5m"`), not bare integers. All production safety checks apply identically whether values come from TOML or environment variables.
- **Mutual exclusion:** Specify either `redis.addr` or `redis.addrs` (not both), and either `crypto.master_key` or `[crypto.master_keys]` (not both).
- **Subcommands (`migrate` / `admin create-user`):** Resolve PostgreSQL connection settings from `NEOPUSH_POSTGRES_*` env vars (or legacy `NEOPUSH_POSTGRES_DSN`), falling back to `[postgres]` in the TOML file.

## Key environment variables

Parsed and validated in [internal/config/config.go](../../internal/config/config.go):

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `NEOPUSH_ENV` | `development` | `development` \| `staging` \| `production` |
| `NEOPUSH_LOG_FORMAT` | `text` (`json` in prod) | `text` or `json` |
| `NEOPUSH_MODE` | `all` | Also settable via `--mode` flag |
| `NEOPUSH_NODE_ID` | `1` (**required** in prod) | Snowflake node ID in `[0, 1023]` or `auto` (leased uniquely via Redis `SET NX PX` + Lua CAS) |
| `NEOPUSH_GATEWAY_ID` | `gw-1` (**required** in prod) | Unique gateway/owner identifier for Redis routing and leases |
| `NEOPUSH_HTTP_ADDR` | `:8080` | Public listener (also `--http-addr`) |
| `NEOPUSH_ADMIN_ADDR` | `127.0.0.1:9090` | Internal admin & `/metrics` listener (also `--admin-addr`) |
| `NEOPUSH_ADMIN_TOKEN` | _(empty)_ | Interim `Bearer` routes in non-production only; **forbidden** in prod |
| `NEOPUSH_TRUSTED_PROXIES` | _(empty)_ | Comma-separated proxy IPs/CIDRs trusted for `X-Forwarded-For` / `X-Real-IP` (`[server] trusted_proxies`) |
| `NEOPUSH_POSTGRES_HOST` | _(empty)_ | **Required** in prod (host, IP, or Unix socket path starting with `/`) |
| `NEOPUSH_POSTGRES_PORT` | `5432` | PostgreSQL port (`1–65535`) |
| `NEOPUSH_POSTGRES_USERNAME` | _(empty)_ | Optional PostgreSQL username |
| `NEOPUSH_POSTGRES_PASSWORD` | _(empty)_ | Optional PostgreSQL password (preserves whitespace) |
| `NEOPUSH_POSTGRES_DATABASE` | _(empty)_ | **Required** when `NEOPUSH_POSTGRES_HOST` is set |
| `NEOPUSH_POSTGRES_SSLMODE` | _(empty)_ | `disable` \| `allow` \| `prefer` \| `require` \| `verify-ca` \| `verify-full` (use `verify-full` in prod) |
| `NEOPUSH_POSTGRES_TLS_ENABLED` | `false` | Defaults `sslmode` to `verify-full` when `NEOPUSH_POSTGRES_SSLMODE` is empty |
| `NEOPUSH_POSTGRES_TLS_CA_FILE` | _(empty)_ | Optional custom CA PEM file (`sslrootcert`); defaults `sslmode` to `verify-full` if unset |
| `NEOPUSH_POSTGRES_TLS_INSECURE_SKIP_VERIFY` | `false` | **Forbidden** (`true`) in prod |
| `NEOPUSH_POSTGRES_DSN` | _(empty)_ | Optional legacy single-URI alternative (mutually exclusive with split `NEOPUSH_POSTGRES_*` vars) |
| `NEOPUSH_REDIS_ADDR` | _(empty)_ | **Required** in prod; comma-separated for Sentinel or Cluster |
| `NEOPUSH_REDIS_MASTER_NAME` | _(empty)_ | Redis Sentinel master name (enables Sentinel failover) |
| `NEOPUSH_REDIS_USERNAME` | _(empty)_ | Optional Redis ACL username |
| `NEOPUSH_REDIS_PASSWORD` | _(empty)_ | Optional Redis AUTH password |
| `NEOPUSH_REDIS_SENTINEL_PASSWORD` | _(empty)_ | Optional Redis Sentinel password |
| `NEOPUSH_REDIS_DB` | `0` | Redis DB index (standalone/Sentinel) |
| `NEOPUSH_REDIS_TLS_ENABLED` | `false` | Enables TLS 1.2+ for Redis connections |
| `NEOPUSH_REDIS_TLS_CA_FILE` | _(empty)_ | Optional custom CA PEM file for Redis TLS |
| `NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY` | `false` | **Forbidden** (`true`) in prod |
| `NEOPUSH_BUS_DRIVER` | `auto` | `auto` \| `memory` \| `redis` \| `kafka` (`memory` **forbidden** in prod) |
| `NEOPUSH_BUS_MAX_PENDING_LAG` | `200000` | Redis Streams backpressure ceiling before returning `ErrBusBackpressure` |
| `NEOPUSH_ANALYTICS_VIA_BUS` | `true` for Kafka, else `false` | Publishes analytics events via `bus.LaneAnalytics` for durable ingestion |
| `NEOPUSH_KAFKA_BROKERS` | _(empty)_ | Comma-separated Kafka bootstrap brokers (`host:port,...`) |
| `NEOPUSH_KAFKA_TOPIC_PREFIX` | `neopush` | Kafka topic prefix (`<prefix>.realtime`, `.batch`, `.analytics`, `.gw.<id>`) |
| `NEOPUSH_KAFKA_SASL_MECHANISM` | _(empty)_ | `plain` \| `scram-sha-256` \| `scram-sha-512` |
| `NEOPUSH_KAFKA_SASL_USERNAME` / `NEOPUSH_KAFKA_SASL_PASSWORD` | _(empty)_ | Required when SASL mechanism is set |
| `NEOPUSH_KAFKA_TLS_ENABLED` / `NEOPUSH_KAFKA_TLS_CA_FILE` | `false` / _(empty)_ | Enables TLS 1.2+ and optional custom CA PEM for Kafka |
| `NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY` | `false` | **Forbidden** (`true`) in prod |
| `NEOPUSH_KAFKA_COMPRESSION` | `zstd` | `none` \| `zstd` \| `lz4` \| `snappy` \| `gzip` |
| `NEOPUSH_KAFKA_AUTO_CREATE_TOPICS` | `true` (`false` in prod) | Allow automatic topic creation on brokers |
| `NEOPUSH_WS_ALLOWED_ORIGINS` | _(empty)_ | Comma-separated allowed browser WebSocket origins (wildcard `*` **forbidden** in prod; empty allows same-origin + native clients) |
| `NEOPUSH_WS_AUTH_TIMEOUT` | `5s` | Deadline for initial binary `AUTH_REQ` frame |
| `NEOPUSH_WS_MAX_CONNECTIONS` | `0` (`100000` in prod) | Per-gateway active connection cap (must be `> 0` in prod for `all`/`gateway`) |
| `NEOPUSH_WS_MAX_CONNS_PER_USER` | `16` | Max concurrent device connections per `(app, user)` |
| `NEOPUSH_WS_MAX_CONNS_PER_IP` | `256` | Max concurrent active & pending connections per client IP |
| `NEOPUSH_WS_MAX_PENDING_AUTH` | `2048` | Cap on unauthenticated in-flight WebSocket handshakes |
| `NEOPUSH_WS_UPGRADE_RPS_PER_IP` | `20` | Per-IP WebSocket upgrade rate limit (requests/sec) |
| `NEOPUSH_WS_MAX_AUTH_FAILURES_PER_IP` | `20` | Auth failures per IP before temporary lockout |
| `NEOPUSH_WS_AUTH_BLOCK_DURATION` | `5m` | Duration an IP remains blocked after exceeding auth failure limit |
| `NEOPUSH_WS_MAX_FRAMES_PER_SEC` | `60` | Sustained per-connection inbound WebSocket frame rate limit |
| `NEOPUSH_MASTER_KEY` | dev fallback (**forbidden** in prod) | Single 32-byte hex key for AES-256-GCM encryption |
| `NEOPUSH_MASTER_KEYS` | _(empty)_ | Multi-version keyring: `v1=<hex>,v2=<hex>` (takes precedence over `NEOPUSH_MASTER_KEY`) |
| `NEOPUSH_MASTER_KEY_VERSION` | `v1` | Active key version used for new encryptions and key rotation |
| `NEOPUSH_DRY_RUN_VENDORS` | `true` (`false` in prod) | Must be `false` in prod |
| `NEOPUSH_ALLOW_CUSTOM_VENDOR_ENDPOINTS` | `false` | Allows custom vendor/test endpoints; **forbidden** (`true`) in prod |
| `NEOPUSH_HEARTBEAT_INTERVAL` | `30s` | WebSocket heartbeat interval |
| `NEOPUSH_HEARTBEAT_TIMEOUT` | `90s` | Must exceed `NEOPUSH_HEARTBEAT_INTERVAL` |
| `NEOPUSH_INFLIGHT_TIMEOUT` | `5s` | QoS 1 `PUSH_ACK` retry window before offline fallback |
| `NEOPUSH_DRAIN_TIMEOUT` | `10s` | Graceful shutdown and gateway drain deadline |
| `NEOPUSH_PARTITION_AHEAD_DAYS` | `7` | Future UTC daily partitions pre-created by scheduler |
| `NEOPUSH_RETENTION_DAYS` | `30` | Retention window before expired daily partitions are dropped |
| `NEOPUSH_DISPATCHER_CONCURRENCY` | `32` | Number of dispatcher bus workers |
| `NEOPUSH_SCHEDULER_WORKERS` | `4` | Concurrent leased scheduler workers |
| `NEOPUSH_BOOTSTRAP_APP_KEY` / `NEOPUSH_BOOTSTRAP_APP_SECRET` | demo values (**forbidden** in prod) | Must be empty in prod |
| `NEOPUSH_PORTAL_OIDC_ISSUER` | _(empty)_ | Platform-default OIDC issuer URL (HTTPS) |
| `NEOPUSH_PORTAL_OIDC_CLIENT_ID` | _(empty)_ | Platform-default OIDC client ID |
| `NEOPUSH_PORTAL_OIDC_CLIENT_SECRET` | _(empty)_ | Platform-default OIDC client secret |
| `NEOPUSH_PORTAL_OIDC_REDIRECT_URL` | _(empty)_ | Callback URL ending in `/portal/v1/auth/callback` |
| `NEOPUSH_TLS_CERT_FILE` / `NEOPUSH_TLS_KEY_FILE` | _(empty)_ | Optional (must be set together). Not required when running behind Nginx/LB/Ingress; only needed when exposing the gateway/server directly to public traffic |
| `NEOPUSH_ADMIN_TLS_CERT_FILE` / `NEOPUSH_ADMIN_TLS_KEY_FILE` | _(empty)_ | Must be set together to terminate TLS 1.2+ directly on `NEOPUSH_ADMIN_ADDR` (`[server.admin_tls]`) |

---

← [Guidance Index](README.md) | Next: [Platform Administrator Guide](platform-admin.md) →
