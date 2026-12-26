# Production Security Checklist

Review this checklist before exposing a NeoPush deployment to production traffic:

- [ ] Set `NEOPUSH_ENV=production`, explicit `NEOPUSH_NODE_ID`, explicit `NEOPUSH_GATEWAY_ID`, and `NEOPUSH_DRY_RUN_VENDORS=false`.
- [ ] Run `neopush migrate up` explicitly before rolling out new binaries.
- [ ] Inject a random 32-byte hex `NEOPUSH_MASTER_KEY` (or versioned `NEOPUSH_MASTER_KEYS`) from your secret manager and never use the development fallback.
- [ ] Isolate `NEOPUSH_ADMIN_ADDR` on a private network; never expose `/admin` or `/metrics` publicly.
- [ ] Terminate TLS at your edge load balancer/Ingress (or configure `NEOPUSH_TLS_CERT_FILE` / `NEOPUSH_TLS_KEY_FILE`) so cookies carry `Secure` and WebSockets use `wss://`.
- [ ] Never embed `AppSecret` in browser or mobile client code; mint short-lived HS256 JWTs on your backend via `/v1/auth/token`.
- [ ] Rotate `AppSecret` with the dual-secret grace period when team members leave or on a scheduled cadence.
- [ ] Configure `NEOPUSH_PORTAL_OIDC_*` (and/or per-tenant `sso_config`) for Tenant Portal SSO, and enforce least-privilege roles (`viewer` vs. `operator` vs. `owner`).
- [ ] Verify `X-NeoPush-Timestamp` and `X-NeoPush-Signature` on all webhook consumers using constant-time comparison.
- [ ] Wire account/device deletion flows to `DELETE /v1/devices/{device_id}` and `DELETE /v1/users/{user_id}` for GDPR compliance.

---

← [Analytics, Observability & SRE Guide](analytics-sre.md) | [Guidance Index](README.md)
