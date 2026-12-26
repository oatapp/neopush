# NeoPush User Guide

This guide explains how to deploy, operate, integrate, and monitor **NeoPush** from the perspective of every role that uses the service: platform administrators, tenant owners and operators, backend developers, client application developers (Web, iOS, Android), and analytics/SRE engineers.

For internal architecture diagrams, wire framing specs, and evolution plans, see [docs/ARCHITECTURE.md](../ARCHITECTURE.md) and [AGENTS.md](../../AGENTS.md).

## Guides by Role

| Role | Primary responsibilities | Guide |
| :--- | :--- | :--- |
| **Operators & Developers** | Run NeoPush locally or in production/distributed mode, review environment variables | [Quick Start & Deployment](quick-start.md) |
| **Platform Administrator** | Operate the cluster, create/suspend tenants, set app quotas, rotate master encryption keys, review global audit logs | [Platform Administrator Guide](platform-admin.md) |
| **Tenant Owner / Operator** | Sign in via SSO, create/manage multiple projects (apps), configure vendor credentials & templates, send/schedule/cancel campaigns, manage team RBAC | [Tenant Owner & Operator Guide](tenant-operator.md) |
| **Backend Developer** | Sign S2S `/v1/*` requests with HMAC-SHA256, mint short-lived client JWTs, register/bind/delete devices, send & revoke pushes | [Backend Developer Guide (S2S REST API)](backend-developer.md) |
| **Client App Developer** | Integrate the Web TypeScript SDK & Service Worker, iOS Swift SDK, or Android Kotlin SDK for real-time WebSocket + offline push | [Client App Developer Guide (SDKs)](client-sdks.md) |
| **Analytics / SRE Engineer** | Query delivery funnels and message traces, consume signed webhooks, handle DLQ, scrape Prometheus `/metrics`, run load benchmarks | [Analytics, Observability & SRE Guide](analytics-sre.md) |
| **Everyone (Pre-launch)** | Verify required security settings before going live | [Production Security Checklist](security-checklist.md) |

---

## Overview & Service Concepts

### Dual-channel delivery model

NeoPush delivers notifications over two coordinated channels for **Web, iOS, and Android**:

1. **Real-time WebSocket (`/ws`)**: A custom 16-byte binary frame protocol (`pkg/protocol`) carrying Proto3 or JSON payloads (optional LZ4/Zstd compression). Single-user and small-batch pushes default to **QoS 1** with authoritative PostgreSQL `user_seq` monotonic cursors, `user_inbox` persistence, batched `PUSH_ACK`, and incremental catch-up (`SYNC_REQ`) after reconnects.
2. **Offline vendor fallback (`internal/dispatcher`)**: When a device is offline or fails to acknowledge a QoS 1 message after retry (or during graceful gateway drain), NeoPush falls back to the device's registered vendor channel: **Web Push (VAPID + RFC 8291)**, **Apple APNs (HTTP/2 + `.p8`)**, **Firebase Cloud Messaging HTTP v1**, **Huawei HMS Push Kit**, or **Xiaomi MiPush**.

> **Broadcast write-amplification protection:** `topic`, `tag`, and `broadcast` pushes default to **QoS 0** plus offline vendor dispatch so large fan-outs never insert per-user `user_inbox` rows. Direct `user` and `device` pushes default to **QoS 1** (up to 1,000 IDs per request) and can also explicitly set `qos: 0`.

### Resource hierarchy

```text
Platform
└── Tenant (1:N, optional per-tenant OIDC SSO config)
    ├── Tenant Members (RBAC: owner | operator | viewer)
    └── Application / Project (unique app_key, encrypted secrets, quotas)
        ├── Vendor Credentials (webpush, apns, fcm, hms, xiaomi)
        ├── Webhook Endpoint & Signing Secret
        ├── Localized Templates (template_code + locale)
        ├── Push Tasks & Timezone Slices
        └── Devices (anonymous or bound to user_id) & Topic Subscriptions
```

- **Anonymous vs. bound devices:** A device with no `user_id` (for example, an unauthenticated Web Push visitor) supports `device` pushes, `tag` targeting, and `broadcast` pushes. User-level QoS 1 `user_inbox` catch-up and topic subscriptions require binding a `user_id`.
- **64-bit Snowflake IDs:** REST responses for `/v1/*`, `/portal/v1/*`, and `/admin/v1/*` encode Snowflake IDs (`tenant_id`, `app_id`, `task_id`, `msg_id`) as **JSON strings** to avoid IEEE-754 precision loss in JavaScript. See the note in [Analytics, Observability & SRE Guide](analytics-sre.md#real-time-analytics-via-signed-webhooks) regarding webhook payloads.

### Control planes & network listeners

NeoPush separates public traffic from privileged platform administration across two listeners:

| Listener | Env var (default) | Mounted paths |
| :--- | :--- | :--- |
| **Public listener** | `NEOPUSH_HTTP_ADDR` (`:8080`) | S2S API (`/v1/*`), WebSocket gateway (`/ws`), Tenant Portal (`/portal` & `/portal/v1/*`), health probes (`/livez`, `/readyz`, `/healthz`), and the embedded Dev Console (`/`, enabled only in non-production `--mode=all`) |
| **Internal admin listener** | `NEOPUSH_ADMIN_ADDR` (`127.0.0.1:9090`) | Admin Dashboard (`/admin` & `/admin/v1/*`), Prometheus metrics (`/metrics`), health probes (`/livez`, `/readyz`, `/healthz`), and optional interim bearer-token routes (`/v1/apps`, `/v1/console/overview` when `NEOPUSH_ADMIN_TOKEN` is set) |

All three web consoles (**Dev Console**, **Tenant Portal**, and **Admin Dashboard**) support **English** and **Simplified Chinese (`zh-CN`)** via the built-in language switcher (`web/shared/i18n.js`).

---

Next: [Quick Start & Deployment](quick-start.md) →
