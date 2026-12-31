# Platform Administrator Guide

Platform administrators manage the NeoPush cluster through the **Admin Dashboard** (`http://<NEOPUSH_ADMIN_ADDR>/admin/`) and the `/admin/v1/*` API, both served strictly on `NEOPUSH_ADMIN_ADDR`.

> **Network isolation:** Never expose `NEOPUSH_ADMIN_ADDR` to the public internet. Bind it to `127.0.0.1`, a private VPC interface, or protect it via VPN/internal bastion. To terminate TLS 1.2+ directly on the admin listener, set `NEOPUSH_ADMIN_TLS_CERT_FILE` and `NEOPUSH_ADMIN_TLS_KEY_FILE` (or `[server.admin_tls]` in TOML).

## Signing in & CSRF requirements

Admin authentication uses local username/password credentials (PBKDF2-SHA256) with timing-equalized verification for unknown/disabled accounts, brute-force throttling (**5 failures / 15 minutes** per trusted client IP and per username, returning `Retry-After: 60` on lockout), and isolated server-side sessions stored under the `admin` namespace (`np_admin_sid` HttpOnly cookie scoped to `/admin`, **30 min idle / 8 hr absolute TTL**).

When scripting against `/admin/v1/*`, save the session cookie and pass the returned `csrf_token` in the `X-CSRF-Token` header on every state-changing request (`POST`, `PUT`, `DELETE`):

```bash
# Sign in and store cookie + extract CSRF token
LOGIN_RESP=$(curl -sS -c /tmp/admin.cookies -X POST http://127.0.0.1:9090/admin/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"replace-with-strong-password"}')
echo "$LOGIN_RESP"
CSRF=$(echo "$LOGIN_RESP" | jq -r '.csrf_token')
```

Check your session with `GET /admin/v1/me` and sign out with `POST /admin/v1/auth/logout`.

## Managing administrator accounts

- **CLI (initial bootstrap or recovery):** `neopush admin create-user --username=... --password=... [--email=...]`
- **API / UI (`Administrators` tab):**
  - `GET /admin/v1/admins` — list admin accounts and last login timestamps.
  - `POST /admin/v1/admins` — create a new platform admin (`username`, `password`, optional `email`).

## Managing tenants (1:N organizations)

Every application belongs to a **Tenant** (tenant ID `1`, slug `default`, is seeded automatically by migration `000002`).

### Create a tenant (with optional dedicated OIDC SSO)

If `sso_config` is omitted, users of that tenant authenticate using the platform-default `NEOPUSH_PORTAL_OIDC_*` provider. Supplying `sso_config` validates `issuer_url` (HTTPS required outside unsafe dev overrides) and `client_id`, then encrypts it with AES-256-GCM so the tenant can use its own identity provider:

```bash
curl -sS -b /tmp/admin.cookies -X POST http://127.0.0.1:9090/admin/v1/tenants \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{
    "slug": "acme-corp",
    "name": "Acme Corporation",
    "sso_config": {
      "issuer_url": "https://login.acme.example.com",
      "client_id": "acme-neopush",
      "client_secret": "replace-with-idp-secret",
      "redirect_url": "https://push.example.com/portal/v1/auth/callback",
      "scopes": ["openid", "profile", "email"]
    }
  }'
```

### List, update, suspend, or reactivate a tenant

- `GET /admin/v1/tenants` — lists tenants (`has_sso_config` boolean; credentials are never returned).
- `PUT /admin/v1/tenants/{tenant_id}` — update `name`, rotate `sso_config`, or suspend/reactivate via `status` (`0` = suspended, `1` = active; other values are rejected). Suspended tenants are immediately blocked from Tenant Portal access.

```bash
curl -sS -b /tmp/admin.cookies -X PUT http://127.0.0.1:9090/admin/v1/tenants/<tenant_id> \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"status": 0}'
```

### Assign a tenant member or initial owner

Tenant user accounts (`tenant_users`) are created automatically on a user's **first OIDC login** to `/portal` (which returns their `user_id` or you can look it up in `tenant_users` / Portal `GET /portal/v1/me`). Grant them access to a tenant with:

```bash
curl -sS -b /tmp/admin.cookies -X POST http://127.0.0.1:9090/admin/v1/tenants/<tenant_id>/members \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"user_id": "<user_id>", "role": "owner"}'
```

Valid roles are `owner`, `operator`, and `viewer`. Once a tenant has an `owner`, that owner can manage additional apps and team members in the Tenant Portal.

## Managing applications & quotas

- `GET /admin/v1/apps` — list all applications across all tenants with their `tenant_id`, `qps_limit`, `daily_user_cap`, and `status`.
- `POST /admin/v1/apps` — create an app under a tenant (`tenant_id` defaults to `1`). If `app_secret` is omitted, NeoPush generates a random secret. **`app_secret` is returned only once** in the `201 Created` response and cannot be read again. Optional fields: `vendor_configs`, `webhook_url` (HTTPS only, SSRF-validated), `webhook_secret`, `qps_limit`, `daily_user_cap`.
- `PUT /admin/v1/apps/{app_id}` — update `status` (`1` active / `0` disabled), `qps_limit`, or `daily_user_cap`. Disabling an app publishes an invalidation message on Redis channel `np:secret:invalidate` so every gateway drops its cached app secret immediately.

```bash
curl -sS -b /tmp/admin.cookies -X PUT http://127.0.0.1:9090/admin/v1/apps/<app_id> \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"qps_limit": 2000, "daily_user_cap": 20, "status": 1}'
```

## Zero-downtime master encryption key rotation

NeoPush encrypts `app_secret_enc`, `vendor_configs_enc`, `webhook_secret_enc`, and `tenants.sso_config_enc` with AES-256-GCM. Each ciphertext stores a key-version prefix so you can rotate keys without downtime:

1. Generate a new 32-byte (64 hex char) key (e.g., `openssl rand -hex 32`).
2. Restart/roll out all instances with both old and new keys configured, pointing the active version to the new key:
   ```bash
   NEOPUSH_MASTER_KEYS="v1=<old-64-hex-key>,v2=<new-64-hex-key>"
   NEOPUSH_MASTER_KEY_VERSION=v2
   ```
3. In the Admin Dashboard (**Security & Keys**) or via API, re-encrypt all stored secrets to `v2`:
   ```bash
   curl -sS -b /tmp/admin.cookies -X POST http://127.0.0.1:9090/admin/v1/crypto/rotate \
     -H "X-CSRF-Token: $CSRF"
   ```
   Response: `{"active_version": "v2", "rotated_apps": 4}`.
4. Once all records are re-encrypted and verified, remove `v1` from `NEOPUSH_MASTER_KEYS` on the next rollout.

## Cluster overview, partition health & audit logs

- `GET /admin/v1/overview` returns `active_connections`, `tenant_count`, `app_count`, process-wide `funnel_totals`, `recent_dlq_count` (recent webhook dead letters), and `partition_health` (checks whether `user_inbox`, `delivery_logs`, or `audit_logs` DEFAULT catch-all partitions are non-empty, which indicates daily partitions are missing; the scheduler also emits alerts on non-empty `audit_logs` default partitions).
- `GET /admin/v1/audit-logs` returns the latest 100 audit records across platform admins and tenant users (actor, IP, action, tenant/app ID, target, diff).
- `GET /admin/v1/webhooks/dlq[?app_id=<id>&limit=50]` lists persisted dead-lettered webhook deliveries.
- `POST /admin/v1/webhooks/dlq/{id}/replay` executes a fresh signed POST for a dead-lettered webhook and deletes the DLQ row on 2xx success (recorded in audit logs as `webhook.dlq.replay`).

---

← [Quick Start & Deployment](quick-start.md) | [Guidance Index](README.md) | Next: [Tenant Owner & Operator Guide](tenant-operator.md) →
