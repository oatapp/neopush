# NeoPush Documentation

Welcome to the NeoPush documentation hub.

## Role-Based Guides (`guidance/`)

Start with the [Guidance Overview](guidance/README.md) or jump straight to the guide for your role:

| Document | Audience | Contents |
| :--- | :--- | :--- |
| [guidance/README.md](guidance/README.md) | Everyone | Dual-channel model, resource hierarchy, control planes, and role navigation |
| [guidance/quick-start.md](guidance/quick-start.md) | Operators & Developers | Zero-dependency local start, production/distributed deployment, `--mode` roles, environment variables |
| [guidance/platform-admin.md](guidance/platform-admin.md) | Platform Administrators | `/admin` login & CSRF, admin users, tenants & OIDC SSO, apps & quotas, master key rotation, audit logs |
| [guidance/tenant-operator.md](guidance/tenant-operator.md) | Tenant Owners & Operators | `/portal` SSO, RBAC matrix, multi-project (1:N) apps, dual-secret rotation, vendor configs, templates, campaigns |
| [guidance/backend-developer.md](guidance/backend-developer.md) | Backend Developers | S2S HMAC-SHA256 signing (Go/TS), client JWT minting, devices/GDPR, push/revoke/receipts APIs |
| [guidance/client-sdks.md](guidance/client-sdks.md) | Web, iOS & Android Developers | JavaScript SDK + Service Worker, Swift SDK + APNs, Kotlin SDK + FCM/HMS/MiPush |
| [guidance/analytics-sre.md](guidance/analytics-sre.md) | Analytics & SRE Engineers | 5-stage funnel, traces, signed webhooks & DLQ, Prometheus `/metrics`, health probes, partitions, `neopush-bench` |
| [guidance/security-checklist.md](guidance/security-checklist.md) | Everyone | Pre-launch production security checklist |

## Technical References

- [ARCHITECTURE.md](ARCHITECTURE.md) — System architecture, 16-byte binary protocol specification, QoS 1 reliable delivery loop, PostgreSQL/Redis storage split, and v2 roadmap
- [../AGENTS.md](../AGENTS.md) — Module boundaries, coding standards, and repository layout
