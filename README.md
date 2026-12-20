# NeoPush

NeoPush is a modular Go multi-platform push notification service supporting **Web, iOS, and Android** with a custom 16-byte binary WebSocket protocol, QoS 1 reliable delivery & catch-up sync, multi-vendor offline dispatchers, and operational governance.

## Key Features

- **16-Byte Binary Framing (`pkg/protocol`)**: Zero-network-dependency framing with Proto3 & JSON codecs, LZ4/Zstd compression (`64 KiB` raw / `256 KiB` decompressed zip-bomb protection), `AUTH`, `PING/PONG`, `PUSH/PUSH_ACK`, `SYNC`, `SUB`, `RECONNECT`, `KICK`, `REVOKE`, `RECEIPT`, and `ERROR`.
- **Stateless WebSocket Gateway (`internal/gateway`)**: 64-shard in-memory connection manager (`conn_id` / `user_id` / `topic`), zero-DB HS256 JWT verification with cached app keys, QoS 1 inflight retry & offline fallback, and graceful `RECONNECT` drain.
- **CAS Online Router (`internal/router`)**: Redis Hash routing with Lua CAS cleanup (`conn_id` check), lazy stale-route purging on gateway expiry, and monotonic per-device ACK cursors.
- **QoS 1 & Broadcast Safety (`internal/logic`)**: Authoritative PostgreSQL `user_seq` monotonic cursors, partition-pruned `SYNC_REQ` with `target_device_id` and `fallback_devices` deduplication, QoS 0 broadcast write-amplification protection, localized templates, overnight DND, user-timezone daily caps, and structured `all`/`any`/`not` tag filters.
- **Offline Vendor Dispatchers (`internal/dispatcher`)**: Unified `Provider` interface for **Web Push (VAPID + RFC 8291)**, **iOS APNs (HTTP/2 + `.p8`)**, **Android FCM HTTP v1**, **Huawei HMS**, and **Xiaomi MiPush** with DryRun fallback, exponential backoff retry, and automatic invalid-token deactivation.
- **Scheduler, Analytics & Console (`internal/scheduler`, `internal/analytics`, `web/`)**: `FOR UPDATE SKIP LOCKED` + CAS scheduled & per-timezone delivery, automated daily UTC partition creation/retention, five-stage funnel + `failed`/`revoked` counters, HMAC-signed async webhooks with DLQ, Prometheus `/metrics`, and an embedded zero-build Web Console.

## Quick Start (Single Binary, Zero External Dependencies)

```bash
# Build server and benchmark CLI
make build

# Run in all-in-one mode with in-memory storage/router and built-in demo app
./bin/neopush --mode=all --http-addr=:8080
```

Open **http://localhost:8080** to use the embedded Web Console (connect a live 16B binary WebSocket client, send test pushes, and watch the live funnel).

## Production Mode (PostgreSQL 16 + Redis 7)

```bash
make docker-up

NEOPUSH_POSTGRES_DSN="postgres://neopush:neopush_dev_password@127.0.0.1:5432/neopush?sslmode=disable" \
NEOPUSH_REDIS_ADDR="127.0.0.1:6379" \
NEOPUSH_MASTER_KEY="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" \
./bin/neopush --mode=all
```

Split roles via `--mode=gateway|logic|dispatcher|scheduler`.

## Testing & Benchmarking

```bash
make test              # Unit tests with -race -shuffle=on
make vet               # Static checks
make test-integration  # Integration tests against real PG/Redis (set NEOPUSH_TEST_POSTGRES_DSN & NEOPUSH_TEST_REDIS_ADDR)

# Run built-in load benchmark against a running server
./bin/neopush-bench --url=http://127.0.0.1:8080 --conns=100 --pushes=200
```

## Documentation

- [ARCHITECTURE.md](ARCHITECTURE.md) — System architecture, 16B binary protocol, QoS 1 loop, and storage split
- [ROADMAP.md](ROADMAP.md) — Delivered v1 summary, v1.x production hardening, and v2 evolution
- [AGENTS.md](AGENTS.md) — Module boundaries, coding standards, and repository index
