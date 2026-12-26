# Quick Start & Deployment Modes

## Local development (single binary, zero external dependencies)

```bash
make build
./bin/neopush --mode=all --http-addr=:8080
```

In non-production mode without `NEOPUSH_POSTGRES_DSN` or `NEOPUSH_REDIS_ADDR`, NeoPush starts with in-memory storage, router, bus, nonce store, QPS limiter, and session store, with vendor DryRun enabled (`NEOPUSH_DRY_RUN_VENDORS=true`).

- **Bootstrapped demo application:**
  - `app_key`: `demo_app_key`
  - `app_secret`: `demo_app_secret_change_me_32bytes`
- **Dev Console:** Open `http://localhost:8080` to connect a live 16-byte binary WebSocket client, register devices, edit templates, send test pushes, inspect message traces, and view the live delivery funnel.

## Production & distributed deployment

NeoPush requires **PostgreSQL 16** and **Redis 7** in production.

### Step 1: Start PostgreSQL & Redis (or full distributed stack)

```bash
# Infrastructure only
make docker-up

# Or launch the full role-split Docker Compose topology
docker compose -f deploy/docker-compose.yml --profile distributed up --build
```

Kubernetes base manifests are available in [deploy/k8s/neopush.yaml](../../deploy/k8s/neopush.yaml), and the multi-stage container build is defined in [Dockerfile](../../Dockerfile).

### Step 2: Apply database migrations

Production mode (`NEOPUSH_ENV=production`) does **not** auto-migrate on startup; it verifies the schema version and exits if migrations are pending.

```bash
export NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable"

./bin/neopush migrate up
./bin/neopush migrate status
```

### Step 3: Bootstrap the first platform administrator

```bash
NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
./bin/neopush admin create-user \
  --username=admin \
  --password="replace-with-strong-password" \
  --email="ops@example.com"
```

Passwords must be at least 10 characters and are hashed with PBKDF2-SHA256.

### Step 4: Start the server in production mode

```bash
NEOPUSH_ENV=production \
NEOPUSH_NODE_ID=1 \
NEOPUSH_GATEWAY_ID=gw-prod-1 \
NEOPUSH_DRY_RUN_VENDORS=false \
NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
NEOPUSH_REDIS_ADDR="127.0.0.1:6379" \
NEOPUSH_MASTER_KEY="<64-hex-char-32-byte-aes-256-key>" \
NEOPUSH_PORTAL_OIDC_ISSUER="https://idp.example.com" \
NEOPUSH_PORTAL_OIDC_CLIENT_ID="neopush-portal" \
NEOPUSH_PORTAL_OIDC_CLIENT_SECRET="<oidc-client-secret>" \
NEOPUSH_PORTAL_OIDC_REDIRECT_URL="https://push.example.com/portal/v1/auth/callback" \
./bin/neopush --mode=all --http-addr=:8080 --admin-addr=127.0.0.1:9090
```

### Horizontal role splitting (`--mode`)

You can run NeoPush as a single process or scale individual roles independently:

| `--mode` | Runs |
| :--- | :--- |
| `all` | All roles in one binary (admin & `/metrics` remain isolated on `NEOPUSH_ADMIN_ADDR`) |
| `logic` | S2S `/v1/*` REST API and push engine (enqueues bulk tasks and vendor jobs to bus) |
| `gateway` | WebSocket `/ws` long-connection gateway, bus consumer, and Redis secret-invalidation subscriber |
| `dispatcher` | Offline vendor dispatcher bus workers |
| `scheduler` | Leased scheduled/timezone task execution (`FOR UPDATE SKIP LOCKED`) and UTC daily partition maintenance |
| `admin` | Isolated Admin Dashboard (`/admin`, `/admin/v1/*`) and `/metrics` on `NEOPUSH_ADMIN_ADDR` |
| `portal` | Public Tenant Portal (`/portal`, `/portal/v1/*`) on `NEOPUSH_HTTP_ADDR` |

## Key environment variables

Parsed and validated in [internal/config/config.go](../../internal/config/config.go):

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `NEOPUSH_ENV` | `development` | `development` \| `staging` \| `production` |
| `NEOPUSH_LOG_FORMAT` | `text` (`json` in prod) | `text` or `json` |
| `NEOPUSH_MODE` | `all` | Also settable via `--mode` flag |
| `NEOPUSH_NODE_ID` | `1` (**required** in prod) | Unique Snowflake node ID in `[0, 1023]` |
| `NEOPUSH_GATEWAY_ID` | `gw-1` (**required** in prod) | Unique gateway/owner identifier for Redis routing and leases |
| `NEOPUSH_HTTP_ADDR` | `:8080` | Public listener (also `--http-addr`) |
| `NEOPUSH_ADMIN_ADDR` | `127.0.0.1:9090` | Internal admin & `/metrics` listener (also `--admin-addr`) |
| `NEOPUSH_ADMIN_TOKEN` | _(empty)_ | Enables interim `Bearer` routes (`GET/POST /v1/apps`, `GET /v1/console/overview`) on `NEOPUSH_ADMIN_ADDR` |
| `NEOPUSH_POSTGRES_DSN` | _(empty)_ | **Required** in prod |
| `NEOPUSH_REDIS_ADDR` | _(empty)_ | **Required** in prod (`host:port`) |
| `NEOPUSH_REDIS_PASSWORD` | _(empty)_ | Optional Redis AUTH password |
| `NEOPUSH_REDIS_DB` | `0` | Redis DB index |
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
| `NEOPUSH_TLS_CERT_FILE` / `NEOPUSH_TLS_KEY_FILE` | _(empty)_ | Must be set together if terminating TLS directly (otherwise terminate TLS at your LB/Ingress) |

---

← [Guidance Index](README.md) | Next: [Platform Administrator Guide](platform-admin.md) →
