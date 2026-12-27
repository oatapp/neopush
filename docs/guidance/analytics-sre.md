# Analytics, Observability & SRE Guide

## The 5-stage delivery funnel + terminal states

Every delivery event flows through `analytics.Sink` into `delivery_logs` (daily UTC partitioned, batched asynchronously) and rolls up into `task_funnel_stats`:

```text
accepted ──► dispatched ──► delivered ──► displayed ──► clicked
                 │
                 ├──► failed   (vendor fatal/exhausted retries or invalid token)
                 └──► revoked  (recalled via POST /v1/push/revoke)
```

| Event | When it is recorded |
| :--- | :--- |
| `accepted` | Push task accepts the message for a target device |
| `dispatched` | Handed off to the WebSocket gateway or accepted by a push vendor API |
| `delivered` | Client confirmed receipt with `PUSH_ACK` |
| `displayed` | Client reported `displayed` via WS `RECEIPT` or `POST /v1/receipts` |
| `clicked` | Client reported `clicked` via WS `RECEIPT` or `POST /v1/receipts` |
| `failed` | Delivery failed (error code, message, and vendor latency recorded) |
| `revoked` | Message was revoked via `/v1/push/revoke` |

## Querying funnels & message traces

| Need | S2S API (HMAC) | Tenant Portal API (Session + RBAC) |
| :--- | :--- | :--- |
| App summary funnel | — | `GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/overview` |
| Single task funnel | `GET /v1/tasks/{task_id}/stats` | `GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/tasks/{task_id}/stats` |
| Single message trace (last 30d) | `GET /v1/messages/{msg_id}/trace` | `GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/messages/{msg_id}/trace` |

The Portal UI also exposes these views under **Overview**, **Campaigns** (per-task funnel), and **Traces** (timeline by `msg_id`).

## Real-time analytics via signed webhooks

### Configure your webhook endpoint

In the Tenant Portal (**Settings → Webhook**) or via API (`operator` or `owner`):

```bash
curl -sS -b /tmp/portal.cookies -X PUT https://push.example.com/portal/v1/tenants/<tenant_id>/apps/<app_id>/webhook \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{
    "webhook_url": "https://analytics.example.com/hooks/neopush",
    "webhook_secret": "replace-with-random-signing-secret"
  }'
```

NeoPush enforces SSRF protections on webhooks: URLs must be **HTTPS**, private/loopback/link-local IP ranges are blocked, and redirects are not followed.

### Webhook payload format

Each `POST` sends a JSON-serialized `analytics.Event` ([internal/analytics/analytics.go](../../internal/analytics/analytics.go)):

```json
{
  "event_id": "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6",
  "app_id": 123456789012345678,
  "task_id": 123456789012345679,
  "msg_id": 123456789012345680,
  "user_id": "user-123",
  "device_id": "web-8f12c9a1",
  "channel": "ws",
  "event_type": "clicked",
  "latency_ms": 14,
  "created_at": "2026-12-26T13:15:00Z"
}
```

Use `event_id` to deduplicate replayed or retried deliveries on your consumer side.

> **JavaScript precision note:** Unlike REST API responses (which stringify Snowflake IDs), webhook event payloads currently serialize `app_id`, `task_id`, and `msg_id` as JSON integers (`int64`). In JavaScript/Node.js receivers, parse them with a bigint-aware JSON parser (e.g., `json-bigint`) or regex extraction on the raw body before `JSON.parse` if exact 64-bit IDs are required.

### Verifying `X-NeoPush-Signature`

NeoPush attaches two headers:
- `X-NeoPush-Timestamp`: Unix timestamp in seconds
- `X-NeoPush-Signature`: `sha256=<lowercase_hex_hmac_sha256>`

> **Different from S2S auth:** Webhook signatures use a **dot (`.`)** delimiter over `"<timestamp>.<raw_body>"` and prepend `sha256=` to the header value.

**Node.js verification example:**

```ts
import crypto from "node:crypto";

export function verifyNeoPushWebhook(
  secret: string,
  timestamp: string,
  signatureHeader: string,
  rawBody: Buffer,
  maxSkewSec = 300
): boolean {
  const ts = Number(timestamp);
  if (!Number.isFinite(ts) || Math.abs(Math.floor(Date.now() / 1000) - ts) > maxSkewSec) {
    return false;
  }
  const expected =
    "sha256=" +
    crypto
      .createHmac("sha256", secret)
      .update(`${timestamp}.`)
      .update(rawBody)
      .digest("hex");

  const a = Buffer.from(signatureHeader, "utf8");
  const b = Buffer.from(expected, "utf8");
  return a.length === b.length && crypto.timingSafeEqual(a, b);
}
```

**Go verification example:**

```go
func VerifyWebhook(secret []byte, timestamp, sigHeader string, rawBody []byte) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(sigHeader), []byte(expected))
}
```

### Retry policy & Dead-Letter Queue (DLQ)

- Delivered asynchronously by **8 workers** with per-app concurrency capped at **2 in-flight** requests.
- Retries up to **5 attempts** with exponential backoff starting at **500 ms** scheduled via a non-blocking timer min-heap (slow/failing tenants never occupy worker goroutines or semaphore slots during backoff). SSRF-blocked errors fail immediately.
- Exhausted deliveries are persisted to PostgreSQL table `webhook_dead_letters`, counted in `neopush_webhooks_total{status="dead_letter"}`, surfaced as `recent_dlq_count` in `GET /admin/v1/overview`, and can be inspected and replayed via `GET /admin/v1/webhooks/dlq` and `POST /admin/v1/webhooks/dlq/{id}/replay`.

## Prometheus metrics & health probes

Scrape `GET http://<NEOPUSH_ADMIN_ADDR>/metrics` (Prometheus text format `0.0.4`):

| Metric | Type | Labels | Description |
| :--- | :--- | :--- | :--- |
| `neopush_active_connections` | gauge | — | Live WebSocket connections on this gateway |
| `neopush_events_total` | counter | `event` (`accepted`, `dispatched`, `delivered`, `displayed`, `clicked`, `failed`, `revoked`) | Total funnel & terminal events |
| `neopush_webhooks_total` | counter | `status` (`success`, `dead_letter`) | Webhook delivery outcomes |
| `neopush_webhook_queue_depth` | gauge | — | Queued webhook delivery and retry jobs |
| `neopush_analytics_dropped_total` | counter | — | Analytics events dropped after exhausting retries |
| `neopush_bus_backpressure_total` | counter | — | Bus publishes rejected by pending-lag backpressure |
| `neopush_bus_dlq_total` | counter | — | Bus records moved to a dead-letter queue/topic |
| `neopush_http_requests_total` | counter | `class` (`2xx`, `4xx`, `5xx`) | S2S HTTP response counts |
| `neopush_http_request_duration_ms_sum` / `_count` | counter | — | S2S HTTP request latency totals |
| `neopush_vendor_dispatch_total` | counter | `vendor`, `status` (`ok`, `failed`) | Per-vendor push outcomes |
| `neopush_vendor_dispatch_latency_ms` | histogram | `le` (`50`, `200`, `500`, `2000`, `+Inf`) | Vendor dispatch latency (ms) |
| `neopush_pg_pool_connections` | gauge | `state` (`acquired`, `idle`, `total`) | PostgreSQL pool utilization (when using PG) |

**Health probes** (available on both public and admin listeners):
- `GET /livez` — process liveness (`200 OK`).
- `GET /readyz` (alias `/healthz`) — checks PostgreSQL, Redis, and whether the gateway is draining (`503 Service Unavailable` when unhealthy or draining).

## Partition maintenance & load benchmarking

- **Daily UTC partitions:** The scheduler automatically calls `ensure_partitions_ahead(NEOPUSH_PARTITION_AHEAD_DAYS)` (default 7 days) and drops expired partitions older than `NEOPUSH_RETENTION_DAYS` (default 30 days) for `user_inbox` and `delivery_logs`. Monitor `partition_health` in `GET /admin/v1/overview` to ensure neither `*_default` partition accumulates rows.
- **Built-in load benchmark (`cmd/bench`):**
  ```bash
  make build-bench

  # Discover app_id automatically using admin token (or pass --app-id=<id> directly):
  ./bin/neopush-bench \
    --url=http://127.0.0.1:8080 \
    --admin-url=http://127.0.0.1:9090 \
    --admin-token="$NEOPUSH_ADMIN_TOKEN" \
    --app-key="demo_app_key" \
    --app-secret="demo_app_secret_change_me_32bytes" \
    --conns=100 \
    --pushes=200
  ```

---

← [Client App Developer Guide](client-sdks.md) | [Guidance Index](README.md) | Next: [Production Security Checklist](security-checklist.md) →
