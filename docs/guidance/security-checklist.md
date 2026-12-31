# Production Security Checklist

Review this checklist before exposing a NeoPush deployment to production traffic:

- [ ] Set `NEOPUSH_ENV=production`, `NEOPUSH_NODE_ID=auto` (Redis-leased unique Snowflake IDs), explicit `NEOPUSH_GATEWAY_ID`, and `NEOPUSH_DRY_RUN_VENDORS=false`.
- [ ] Leave `NEOPUSH_ADMIN_TOKEN` unset (forbidden in production; use `/admin` session auth).
- [ ] Run `neopush migrate up` (or the `deploy/k8s/migrate` Job) explicitly before rolling out new binaries.
- [ ] Use TLS for PostgreSQL (`NEOPUSH_POSTGRES_SSLMODE=verify-full` or `NEOPUSH_POSTGRES_TLS_ENABLED=true`, optionally with `NEOPUSH_POSTGRES_TLS_CA_FILE`), Redis (`NEOPUSH_REDIS_TLS_ENABLED=true` + ACLs), and Kafka (`NEOPUSH_KAFKA_TLS_ENABLED=true` + SASL when enabled).
- [ ] Configure `NEOPUSH_TRUSTED_PROXIES` strictly to your edge load balancer/Ingress CIDRs so `X-Forwarded-For` / `X-Real-IP` cannot be spoofed by untrusted peers.
- [ ] Configure `NEOPUSH_WS_ALLOWED_ORIGINS` without wildcard `*` in production, keep `NEOPUSH_WS_MAX_CONNECTIONS > 0`, and tune `NEOPUSH_WS_MAX_CONNS_PER_IP`, `NEOPUSH_WS_UPGRADE_RPS_PER_IP`, `NEOPUSH_WS_MAX_AUTH_FAILURES_PER_IP`, `NEOPUSH_WS_AUTH_BLOCK_DURATION`, and `NEOPUSH_WS_MAX_FRAMES_PER_SEC` for expected traffic.
- [ ] Inject a random 32-byte hex `NEOPUSH_MASTER_KEY` (or versioned `NEOPUSH_MASTER_KEYS`) from your secret manager and never use the development fallback.
- [ ] Isolate `NEOPUSH_ADMIN_ADDR` on a private network, optionally enable `NEOPUSH_ADMIN_TLS_CERT_FILE` / `NEOPUSH_ADMIN_TLS_KEY_FILE`, and never expose `/admin` or `/metrics` publicly.
- [ ] Run component containers as non-root distroless (`65532:65532`) with read-only root filesystems, Kubernetes PSS `restricted`, default-deny Ingress/Egress `NetworkPolicy`, `automountServiceAccountToken: false`, and dedicated per-component Secrets (see [deploy/k8s/](../../deploy/k8s/)).
- [ ] Terminate TLS 1.2+ at Nginx/edge load balancer/Ingress so cookies carry `Secure` (scoped to `/admin` and `/portal`), HSTS is enabled, and WebSockets use `wss://`. Direct TLS certificates on `gateway` (`NEOPUSH_TLS_CERT_FILE` / `NEOPUSH_TLS_KEY_FILE`) are optional and only needed when exposing `gateway` directly to public traffic; behind Nginx/Ingress/LB, keep `gateway` on plain HTTP internally and configure `NEOPUSH_TRUSTED_PROXIES`.
- [ ] Enforce strong `app_secret` (>= 16 bytes) and valid `app_key` / `X-Nonce` values; push task `source` is strictly server-assigned as an internal enum (`1` = API, `2` = Web, `3` = System) and cannot be set by callers.
- [ ] Never embed `AppSecret` in browser or mobile client code; mint short-lived HS256 JWTs on your backend via `/v1/auth/token`.
- [ ] Rotate `AppSecret` with the dual-secret grace period when team members leave or on a scheduled cadence.
- [ ] Configure `NEOPUSH_PORTAL_OIDC_*` (and/or per-tenant `sso_config`) for Tenant Portal SSO, and enforce least-privilege roles (`viewer` vs. `operator` vs. `owner`).
- [ ] Verify `X-NeoPush-Timestamp` and `X-NeoPush-Signature` on all webhook consumers using constant-time comparison.
- [ ] Wire account/device deletion flows to `DELETE /v1/devices/{device_id}` and `DELETE /v1/users/{user_id}` for GDPR compliance.

---

← [Analytics, Observability & SRE Guide](analytics-sre.md) | [Guidance Index](README.md)
