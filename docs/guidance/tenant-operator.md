# Tenant Owner & Operator Guide

Tenant members manage their projects, vendor credentials, templates, devices, and campaigns through the **Tenant Portal** (`https://<public-host>/portal/`) and `/portal/v1/*` APIs.

## Signing in with OIDC PKCE SSO

1. Open `/portal/` in a browser.
   - To use your organization's dedicated IdP, enter your **Tenant Slug** (redirects to `GET /portal/v1/auth/login?tenant=<slug>`).
   - To use the platform default IdP, leave Tenant Slug blank (`GET /portal/v1/auth/login`).
2. NeoPush executes Authorization Code flow with **PKCE (S256)**, `state`, and `nonce`, then verifies the `RS256`/`ES256` ID token against the IdP's JWKS.
3. On success, NeoPush sets the isolated `np_portal_sid` HttpOnly cookie (**60 min idle / 12 hr absolute TTL**) and issues a `csrf_token`. All mutating `/portal/v1/*` calls require `X-CSRF-Token`.
4. Call `GET /portal/v1/me` to inspect your `user_id`, `csrf_token`, and assigned `tenants` with roles. Call `POST /portal/v1/auth/logout` to end the session.

## Tenant RBAC matrix

Every tenant endpoint enforces both role rank (`owner > operator > viewer`) and strict `tenant_id == app.tenant_id` ownership (preventing cross-tenant IDOR access):

| Capability | `viewer` | `operator` | `owner` |
| :--- | :---: | :---: | :---: |
| View apps, overview, devices, tasks, task funnels, message traces | ✅ | ✅ | ✅ |
| List team members & view tenant audit logs | ✅ | ✅ | ✅ |
| Configure vendor credentials (write-only) & webhook URL/secret | — | ✅ | ✅ |
| Create/update templates, register/delete devices, manage topic subscriptions | — | ✅ | ✅ |
| Submit pushes & cancel pending/running tasks | — | ✅ | ✅ |
| Create new apps/projects | — | — | ✅ |
| Rotate `AppSecret` (dual-secret grace period) | — | — | ✅ |
| Add/update/remove tenant members & roles | — | — | ✅ |

## Creating & managing multiple projects (Apps)

A single tenant owns **1:N applications**. Use separate apps to isolate environments (`acme-prod`, `acme-staging`) or distinct products (`acme-shop`, `acme-driver`): each app has its own `app_key`, `app_secret`, vendor credentials, webhook endpoint, device pool, templates, and quotas.

- **Switch active tenant/app:** Use the workspace selectors in the Tenant Portal sidebar.
- **Create a project (`owner` only):**
  ```bash
  curl -sS -b /tmp/portal.cookies -X POST https://push.example.com/portal/v1/tenants/<tenant_id>/apps \
    -H "Content-Type: application/json" \
    -H "X-CSRF-Token: $CSRF" \
    -d '{"app_key": "acme-shop-prod", "name": "Acme Shop Production"}'
  ```
  Save the returned `app_secret` immediately — it is encrypted at rest and **shown only once**.
- **List projects:** `GET /portal/v1/tenants/{tenant_id}/apps` (shows `has_vendor_cfg`, `webhook_url`, quotas, and status without exposing secrets).
- **Zero-downtime `AppSecret` rotation (`owner` only):**
  ```bash
  curl -sS -b /tmp/portal.cookies -X POST https://push.example.com/portal/v1/tenants/<tenant_id>/apps/<app_id>/secret/rotate \
    -H "Content-Type: application/json" \
    -H "X-CSRF-Token: $CSRF" \
    -d '{"grace_period_sec": 86400}'
  ```
  NeoPush generates a new `app_secret` (shown once), keeps the previous secret valid until `prev_expires_at` (default **24 hours**, max **7 days**), and invalidates cached gateway secrets across all nodes so both S2S HMAC requests and client JWTs transition without downtime. Update your backend services before `prev_expires_at`.
- **Manage team members (`owner` only):**
  - `GET /portal/v1/tenants/{tenant_id}/members`
  - `POST /portal/v1/tenants/{tenant_id}/members` with `{"user_id": "...", "role": "operator"}`
  - `DELETE /portal/v1/tenants/{tenant_id}/members/{user_id}`

## Configuring offline vendor credentials (write-only)

In the Portal (**Settings → Vendor Credentials**) or via `PUT /portal/v1/tenants/{tenant_id}/apps/{app_id}/vendor-configs`, upload credentials for any combination of the 5 supported providers. Credentials are write-only and encrypted with AES-256-GCM before storage.

Exact schema from [internal/dispatcher/provider.go](../../internal/dispatcher/provider.go):

```json
{
  "webpush": {
    "subject": "mailto:push@example.com",
    "vapid_public_key": "<base64url-uncompressed-p256-pubkey>",
    "vapid_private_key": "<base64url-raw-key-or-pem>"
  },
  "apns": {
    "key_id": "ABC123DEFG",
    "team_id": "TEAM123456",
    "bundle_id": "com.example.app",
    "private_key_pem": "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----",
    "sandbox": false
  },
  "fcm": {
    "project_id": "my-firebase-project",
    "service_account_json": "{\"type\":\"service_account\",\"project_id\":\"...\",\"client_email\":\"...\",\"private_key\":\"...\",\"token_uri\":\"https://oauth2.googleapis.com/token\"}"
  },
  "hms": {
    "app_id": "100000000",
    "client_id": "hms-oauth-client-id",
    "client_secret": "hms-oauth-client-secret"
  },
  "xiaomi": {
    "app_secret": "xiaomi-app-secret",
    "package_name": "com.example.app"
  }
}
```

- **FCM & HMS OAuth2 refresh:** Supplying `service_account_json` (or `client_email` + `private_key_pem`) for FCM and `client_id` + `client_secret` for HMS enables automatic OAuth2 token minting and refresh (`access_token` is also supported for testing).
- **Automatic invalid-token cleanup:** When a vendor reports a permanently invalid token or expired subscription (e.g., APNs `Unregistered`, FCM `UNREGISTERED`, MiPush `20301`, HTTP `404`/`410` on Web Push), NeoPush automatically clears only that device's vendor push token so it retains live WebSocket QoS 1 delivery without wasting retries.

## Managing localized message templates

Templates support `{{var}}` interpolation in `title_tpl`, `body_tpl`, and `extra_tpl`. At send time, NeoPush resolves locales in order: **exact locale** (e.g., `fr-CA`) → **language prefix** (`fr`) → **`en-US`** → **`zh-CN`**.

```bash
curl -sS -b /tmp/portal.cookies -X POST https://push.example.com/portal/v1/tenants/<tenant_id>/apps/<app_id>/templates \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{
    "template_code": "order_shipped",
    "locale": "en-US",
    "title_tpl": "Order #{{orderId}} has shipped",
    "body_tpl": "Track your package via {{carrier}}.",
    "extra_tpl": {"order_id": "{{orderId}}"}
  }'
```

## Sending & managing push campaigns

Use **Campaigns → Compose** in the Portal UI (with live iOS/Android/Web notification preview and payload size check) or call `POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/push`.

### All 5 targeting modes (`target_type`)

**1. Target specific users (`user`, default QoS 1, max 1,000 IDs)**

```json
{
  "biz_msg_id": "order-4821-shipped",
  "target_type": "user",
  "user_ids": ["user-1", "user-2"],
  "template_code": "order_shipped",
  "payload": {
    "title": "Fallback title",
    "body": "Fallback body",
    "deep_link": "neopush://orders/4821",
    "vars": {"orderId": "4821", "carrier": "Express"}
  },
  "qos": 1,
  "ttl_sec": 86400,
  "collapse_key": "order-4821"
}
```

**2. Target specific devices (`device`, default QoS 1, supports anonymous devices, max 1,000 IDs)**

```json
{
  "target_type": "device",
  "device_ids": ["web-anon-abc123"],
  "payload": {"title": "Browser Alert", "body": "Your session is expiring soon."}
}
```

**3. Target a topic (`topic`, QoS 0 + offline fan-out, async queued)**

```json
{
  "target_type": "topic",
  "topic": "order-updates",
  "payload": {"title": "System Notice", "body": "Scheduled maintenance tonight at 02:00 UTC."},
  "rate_limit_qps": 500
}
```

**4. Target by structured tags (`tag`, AND/OR/NOT, QoS 0 + offline fan-out)**

```json
{
  "target_type": "tag",
  "tag_filter": {
    "all": ["vip", "ios"],
    "any": ["beta", "early-access"],
    "not": ["muted"]
  },
  "payload": {"title": "VIP Early Access", "body": "New feature is live for you."}
}
```

**5. Full app broadcast (`broadcast`, QoS 0 + offline fan-out)**

```json
{
  "target_type": "broadcast",
  "payload": {"title": "New Release 2.0", "body": "Check out what is new."},
  "rate_limit_qps": 1000
}
```

### Delivery controls & governance

- **Source (`source`):** Server-assigned internal enum (`1` = API call request, `2` = Web backend, `3` = System). Callers cannot set or override `source`: S2S `POST /v1/push` always records `1`, and Portal submissions always record `2`. Filter tasks in the Portal UI or via `?source=1|2|3` (or `api|web|system`).
- **Idempotency (`biz_msg_id`):** Deduplicates repeated submissions for the same app.
- **TTL (`ttl_sec`):** Defaults to `86400` (24 hours), max `2592000` (30 days).
- **Collapse key (`collapse_key`):** Maps to APNs `apns-collapse-id`, Web Push `Topic`, etc. to replace superseded notifications.
- **Broadcast pacing (`rate_limit_qps`):** Smoothly throttles large fan-outs (`0` = unlimited).
- **Scheduled & per-timezone delivery:** Set `schedule_at` to a future RFC 3339 timestamp (e.g., `"2026-12-31T09:00:00Z"`). Add `"respect_timezone": true` to deliver at that local wall-clock time across each user/device timezone (tracked via `push_task_timezone_runs` with `FOR UPDATE SKIP LOCKED` leasing).
- **Quiet hours (DND) & daily frequency cap:** Evaluated in each device's IANA `timezone` (default `UTC`). DND supports both daytime and overnight windows (e.g., `dnd_start_min: 1320`, `dnd_end_min: 480` for **22:00–08:00**). Daily user caps are enforced via the app's `daily_user_cap` (`np:freq:{app:uid}:YYYYMMDD`).

### Other Portal management endpoints

- **Devices:** `GET .../devices[?user_id=...&after=...]`, `POST .../devices`, `DELETE .../devices/{device_id}`
- **Topic subscriptions:** `POST .../topics/subscribe`, `POST .../topics/unsubscribe` (body: `{"user_id": "...", "topics": ["..."]}`)
- **Tasks:** `GET .../tasks[?source=1|2|3&status=...&q=...]`, `POST .../tasks/{task_id}/cancel` (cancels pending or running tasks)
- **Audit logs:** `GET /portal/v1/tenants/{tenant_id}/audit-logs`

---

← [Platform Administrator Guide](platform-admin.md) | [Guidance Index](README.md) | Next: [Backend Developer Guide](backend-developer.md) →
