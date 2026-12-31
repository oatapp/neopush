# Client App Developer Guide (Web, iOS & Android SDKs)

NeoPush client SDKs are **self-contained**: your backend only needs **one** endpoint (`POST /api/push/token` → `POST /v1/auth/token`) to mint the initial short-lived client JWT. Once the SDK authenticates its WebSocket connection, the session is trusted for that `(app_id, user_id, device_id)` and the SDK handles device registration, offline push token / Web Push subscription sync, environment telemetry collection, VAPID public key discovery, DND updates, topic subscriptions, and Service Worker receipts automatically.

- Web JavaScript SDK (native ES module, zero build step) & Service Worker: [sdk/web/neopush.js](../../sdk/web/neopush.js), [sdk/web/sw.js](../../sdk/web/sw.js)
- iOS Swift SDK: [sdk/ios/NeoPushClient.swift](../../sdk/ios/NeoPushClient.swift)
- Android Kotlin SDK: [sdk/android/NeoPushClient.kt](../../sdk/android/NeoPushClient.kt)

## Web app integration (JavaScript SDK + Service Worker)

### Architecture

```text
Browser App (neopush.js + sw.js)
  ├── 1. POST /api/push/token      ──► Your Backend ──► POST /v1/auth/token (HMAC)
  ├── 2. WSS /ws (16B binary)      ◄──► NeoPush Gateway
  │      ├── AUTH_REQ (0x01): auto-registers device + OS/browser/UA/locale/tz/env_meta
  │      ├── AUTH_RESP (0x02): returns latest_inbox_seq, heartbeat_sec, vapid_public_key
  │      ├── DEVICE_UPDATE_REQ (0x10): self-syncs Web Push subscription, DND & env updates
  │      └── RECEIPT (0x0E): real-time + Service Worker queued displayed/clicked receipts
  └── 3. Service Worker (sw.js) ◄──► postMessage / IndexedDB queue bridged by neopush.js
```

### Quick integration

```js
import { NeoPushClient } from "./neopush.js";

const client = new NeoPushClient({
  wsUrl: "wss://push.example.com/ws",
  appId: "123456789012345678", // Decimal string to avoid IEEE-754 precision loss.
  // deviceId is optional — auto-generated & persisted in localStorage.
  appVersion: "2.4.0",
  getToken: async (deviceId) => {
    const res = await fetch("/api/push/token", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ device_id: deviceId }),
    });
    const { token } = await res.json();
    return token;
  },
  onMessage: (msg) => {
    renderInAppBanner(msg);
    client.reportReceipt(msg.msg_id, msg.task_id, "displayed");
  },
  onRevoke: (msgId, reason) => dismissInAppBanner(msgId, reason),
  onStatusChange: (connected) => console.log("Connected:", connected),
});

await client.connect();

// Optional: one-line offline Web Push (uses vapid_public_key from AUTH_RESP automatically).
await client.enableWebPush({ serviceWorkerPath: "/sw.js" });

// Optional: update device-local preferences directly over the validated WS session.
await client.updateDevice({ dnd_start_min: 1380, dnd_end_min: 420 });
await client.subscribe(["order-updates"]);

// Disable offline Web Push when requested by user:
// await client.disableWebPush();
```

### What the Web SDK handles automatically

- **Persistent `deviceId`:** Generates `web-<uuid>` and stores it in `localStorage` under `neopush:device_id:<appId>`.
- **Environment telemetry:** Uses `navigator.userAgentData` (when available) with `navigator.userAgent` fallback to collect `os_name`, `os_version`, `browser_name`, `browser_version`, `device_model`, `sdk_version`, `user_agent`, `locale`, `timezone`, and compact `env_meta` (`screen`, `dpr`, `notification_permission`, `sw_supported`).
- **Offline Web Push sync:** Discovers `vapid_public_key` from `AUTH_RESP`, syncs any existing granted `PushSubscription` automatically on connect, and sends updates over `DEVICE_UPDATE_REQ` (`0x10`) with no backend proxy needed.
- **Background receipt bridge:** [sdk/web/sw.js](../../sdk/web/sw.js) forwards `displayed` and `clicked` events directly to open tabs via `postMessage`. When all tabs are closed, receipts are queued in a bounded IndexedDB store (`neopush_sw.receipts`, max 200 items) and automatically flushed over the authenticated WebSocket on the next connect.
- **Reliable transport:** 16-byte binary framing, heartbeat `PING`, Full Jitter reconnect (`1s–30s`), batched `PUSH_ACK`, `SYNC_REQ` catch-up, bounded `seenMsgIds` deduplication (`4,096` entries), `RECONNECT` drain, and `KICK` handling.

## iOS integration (Swift SDK + APNs)

```swift
import Foundation

let client = NeoPushClient(
    wsURL: URL(string: "wss://push.example.com/ws")!,
    appID: "123456789012345678",
    // deviceID is optional — auto-generated & persisted in UserDefaults.
    tokenProvider: { deviceID in
        try await fetchTokenFromYourBackend(deviceID: deviceID)
    }
)

client.onMessage = { msg in
    print("Push:", msg.title, msg.body)
    Task {
        try? await client.sendReceipt(msgID: msg.msg_id, taskID: msg.task_id, eventType: "displayed")
    }
}

try await client.connect()

// Inside AppDelegate.didRegisterForRemoteNotificationsWithDeviceToken:
try await client.registerAPNsDeviceToken(deviceToken)

// Optional DND / metadata update over the validated socket:
try await client.updateDevice(["dnd_start_min": 1380, "dnd_end_min": 420])
```

`NeoPushEnvironment.collect()` automatically reports OS name (`iOS`/`iPadOS`/`macOS`), OS version, hardware model (`utsname.machine`), app version (`CFBundleShortVersionString`), `sdk_version`, locale, timezone, and User-Agent.

## Android integration (Kotlin SDK + FCM / HMS / MiPush)

```kotlin
import dev.neopush.sdk.NeoPushClient

val client = NeoPushClient(
    context = applicationContext,
    wsUrl = "wss://push.example.com/ws",
    appId = "123456789012345678",
    transportFactory = okHttpTransportFactory, // implements NeoPushTransportFactory
    tokenProvider = { deviceId -> fetchTokenFromYourBackend(deviceId) },
)

client.onMessage = { msg ->
    showNotification(msg)
    client.reportReceipt(msg.optString("msg_id"), msg.optString("task_id"), "displayed")
}

client.connect()

// Whenever FCM / HMS / MiPush issues or rotates a token:
client.registerPushToken(vendor = "fcm", pushToken = fcmToken)
```

`NeoPushEnvironment.collect(context)` automatically gathers Android version, manufacturer/model, app version, `sdk_int`, `brand`, locale, timezone, `sdk_version`, and User-Agent. Low-level framing helpers remain available on `NeoPushProtocol` (including `CMD_DEVICE_UPDATE_REQ = 0x10` and `CMD_DEVICE_UPDATE_RESP = 0x11`).

## Device analytics API

Inspect aggregated environment breakdowns for an app via:

- **S2S HMAC API:** `GET /v1/devices/analytics`
- **Tenant Portal API:** `GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices/analytics`

Returns `total_active` plus top-20 distributions for `by_platform`, `by_os_name`, `by_os`, `by_browser`, `by_vendor`, `by_app_version`, `by_sdk_version`, `by_locale`, and `by_timezone`.

## Security boundaries

- `source`: Origin label of the push (`"api"`, `"web"`, or `"system"`), derived from the server-assigned task source enum and propagated on `PushMessage` (proto field `12` / JSON `source`) across the Web SDK (`msg.source` and `sw.js` `options.data.source`), iOS Swift SDK (`Message.source`), Android Kotlin SDK (`JSONObject.optString("source")`), and offline vendor payloads (Web Push JSON `"source"`, APNs `"source"`, FCM `data.source`, HMS `message.data` JSON string, Xiaomi `extra.source`).
- `app_id`, `user_id`, and `device_id` remain strictly derived from the verified JWT — clients cannot spoof another device or bind/unbind `user_id` over WebSocket.
- `tags` remain server-authoritative (managed via S2S `/v1/devices/{id}/tags`) so clients cannot self-assign privileged targeting tags.
- Reporting an active offline `push_token` already bound to an older `device_id` transactionally deactivates the older record to avoid duplicate pushes after app reinstalls.

---

← [Backend Developer Guide](backend-developer.md) | [Guidance Index](README.md) | Next: [Analytics, Observability & SRE Guide](analytics-sre.md) →
