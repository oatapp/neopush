# Backend Developer Guide (S2S REST API)

## Security model

**Never embed `AppSecret` in browsers, mobile apps, or public repositories.** Your backend service signs requests to NeoPush `/v1/*` using HMAC-SHA256, manages device registration/binding, sends pushes, and mints short-lived HS256 client JWTs for WebSocket connections.

- Request bodies are capped at **1 MiB** (`413` if exceeded).
- Per-app QPS limits return **`429 Too Many Requests`** with `Retry-After: 1`, and repeated HMAC authentication failures are throttled per trusted client IP.
- `app_key` format is validated on creation, and `app_secret` (when caller-supplied) must be at least **16 bytes**.
- During an `AppSecret` rotation grace window, NeoPush accepts signatures made with either the active secret or the unexpired previous secret.

## S2S HMAC-SHA256 authentication

Every `/v1/*` call requires four headers:

| Header | Description |
| :--- | :--- |
| `X-App-Key` | Your application's `app_key` |
| `X-Timestamp` | Unix timestamp in seconds (validated within **±5 minutes**) |
| `X-Nonce` | Unique random string per request matching `^[A-Za-z0-9._-]{1,128}$` (replay-protected via Redis `SET NX EX` in distributed mode; bounded in-memory cache in dev) |
| `X-Signature` | 64-char lowercase hex HMAC-SHA256 using `app_secret` over the canonical string below |

**Canonical string** (newline-separated `\n`):

```text
<HTTP_METHOD>
<REQUEST_URI_INCLUDING_QUERY>
<X-Timestamp>
<X-Nonce>
<lowercase_hex_sha256_of_raw_body>
```

> Include the query string in `<REQUEST_URI_INCLUDING_QUERY>` (for example, `/v1/devices?user_id=u1`). For requests with no body (such as `GET` or `DELETE`), hash the empty byte slice `""`.

### Go signing helper

```go
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"time"
)

func SignRequest(req *http.Request, appKey string, secret []byte, body []byte) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	nonce := hex.EncodeToString(nb[:])

	bodySum := sha256.Sum256(body)
	canonical := req.Method + "\n" +
		req.URL.RequestURI() + "\n" +
		ts + "\n" +
		nonce + "\n" +
		hex.EncodeToString(bodySum[:])

	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(canonical))

	req.Header.Set("X-App-Key", appKey)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
}
```

*(Or import `server.ComputeHMACSignature` directly inside Go repos sharing this module; see [internal/server/auth.go](../../internal/server/auth.go).)*

### Node.js / TypeScript signing helper

```ts
import crypto from "node:crypto";

export async function neopushFetch(
  baseUrl: string,
  appKey: string,
  appSecret: string,
  method: string,
  pathWithQuery: string,
  bodyObj?: unknown
) {
  const rawBody = bodyObj !== undefined ? JSON.stringify(bodyObj) : "";
  const ts = Math.floor(Date.now() / 1000).toString();
  const nonce = crypto.randomBytes(12).toString("hex");
  const bodyHash = crypto.createHash("sha256").update(rawBody).digest("hex");
  const canonical = `${method}\n${pathWithQuery}\n${ts}\n${nonce}\n${bodyHash}`;
  const signature = crypto
    .createHmac("sha256", appSecret)
    .update(canonical)
    .digest("hex");

  const res = await fetch(`${baseUrl}${pathWithQuery}`, {
    method,
    headers: {
      ...(rawBody ? { "Content-Type": "application/json" } : {}),
      "X-App-Key": appKey,
      "X-Timestamp": ts,
      "X-Nonce": nonce,
      "X-Signature": signature,
    },
    body: rawBody || undefined,
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}
```

## Minting short-lived client WebSocket JWTs

Expose an authenticated endpoint on your own backend that calls `POST /v1/auth/token`:

```json
// POST /v1/auth/token
{
  "user_id": "user-123",
  "device_id": "web-8f12c9a1",
  "ttl_sec": 3600
}
```

Response:

```json
{
  "app_id": "123456789012345678",
  "token": "eyJhbGciOiJIUzI1NiIs...",
  "expires_at": 1766758383
}
```

- `device_id` is required; `user_id` may be empty for anonymous devices.
- `ttl_sec` defaults to `3600` (1 hour) and is capped at `86400` (24 hours).

## Device, user, topic & GDPR endpoints

> **Note:** Clients that authenticate over WebSocket (`/ws`) are **automatically registered** (or refreshed) in the `devices` table using the JWT's `app_id`, `user_id`, and `device_id` plus client `platform`/`locale`/`timezone`/`app_version`, without overwriting existing vendor tokens, `web_push_sub`, tags, or DND settings. Call `POST /v1/devices` only when registering offline push tokens (`web_push_sub`, APNs, FCM/HMS/MiPush), server-managed `tags`, or DND windows.

| Method & Path | Purpose | Key request fields |
| :--- | :--- | :--- |
| `POST /v1/devices` | Register or update a device | `device_id`, `platform` (`web`\|`ios`\|`android`), optional `user_id`, `vendor`, `push_token`, `web_push_sub`, `tags`, `locale`, `timezone`, `app_version`, `dnd_start_min` (0–1439), `dnd_end_min` (0–1439) |
| `GET /v1/devices` | List active devices | Keyset pagination `?cursor=<device_id>` (alias `?after=`), `?limit=50` (max 200), optional `?user_id=`, `?platform=`, `?vendor=`, `?q=` (returns `next_cursor`, `has_more`, `limit`) |
| `POST /v1/devices/{device_id}/bind` | Bind device to user on login | `{"user_id": "user-123"}` |
| `POST /v1/devices/{device_id}/unbind` | Detach user on logout | _(empty body)_ |
| `PUT /v1/devices/{device_id}/tags` | Replace device tags | `{"tags": ["vip", "beta"]}` |
| `DELETE /v1/devices/{device_id}` | GDPR delete a single device | _(empty body)_ |
| `DELETE /v1/users/{user_id}` | GDPR delete user devices, inbox & logs (last 90d) | _(empty body)_ |
| `POST /v1/topics/subscribe` | Subscribe user to topics | `{"user_id": "u1", "topics": ["news", "orders"]}` |
| `POST /v1/topics/unsubscribe` | Unsubscribe user from topics | `{"user_id": "u1", "topics": ["news"]}` |

## Push, revoke, templates, tasks & receipts

| Method & Path | Purpose | Key request fields |
| :--- | :--- | :--- |
| `POST /v1/templates` | Create/update localized template | `template_code`, `locale`, `title_tpl`, `body_tpl`, optional `extra_tpl` |
| `POST /v1/push` | Submit immediate/scheduled push | Same payload as [Tenant Owner & Operator Guide](tenant-operator.md#sending--managing-push-campaigns); `source` is server-assigned (`1` = API, client-supplied values ignored); payload bounds and safe `deep_link`/`image_url` schemes are enforced; returns `202 Accepted` with `task_id`, `scheduled`, `effective_qos`, `status` (`completed`\|`queued`\|`scheduled`) |
| `POST /v1/push/revoke` | Revoke a sent message (marks inbox revoked + pushes `REVOKE` online) | `msg_id` (string or int), optional `user_id`, `reason` |
| `GET /v1/overview` | App overview summary | Returns `device_count`, `task_count`, batched `funnel_totals` (last 20 tasks), and `recent_tasks` |
| `GET /v1/tasks` | List push tasks | Keyset pagination `?cursor=<unix_micro:task_id>`, `?limit=50` (max 200), optional `?status=` (`0..4` or name), `?source=` (`1\|2\|3` or `api\|web\|system`), `?q=` (returns numeric `source`: `1` = API, `2` = Web, `3` = System; plus `next_cursor`, `has_more`, `limit`) |
| `POST /v1/tasks/{task_id}/cancel` | Cancel pending/running task | — |
| `POST /v1/receipts` | Report system-notification receipts (e.g., from Service Worker or app extension) | `msg_id`, `task_id`, `device_id`, `event_type` (`displayed`\|`clicked`), optional `user_id` |
| `GET /v1/tasks/{task_id}/stats` | Query 5-stage funnel + `failed`/`revoked` | — |
| `GET /v1/messages/{msg_id}/trace` | Chronological delivery events (last 30d) | Keyset pagination `?cursor=<unix_micro:id>`, `?limit=100` (max 500); returns `next_cursor`, `has_more`, `limit` |

---

← [Tenant Owner & Operator Guide](tenant-operator.md) | [Guidance Index](README.md) | Next: [Client App Developer Guide](client-sdks.md) →
