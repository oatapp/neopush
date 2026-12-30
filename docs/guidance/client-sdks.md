# Client App Developer Guide (Web, iOS & Android SDKs)

NeoPush provides lightweight zero-dependency client SDKs under `sdk/`:

- Web JavaScript SDK (native ES module, no compiler/build step required) & Service Worker: [sdk/web/neopush.js](../../sdk/web/neopush.js), [sdk/web/sw.js](../../sdk/web/sw.js)
- iOS Swift SDK: [sdk/ios/NeoPushClient.swift](../../sdk/ios/NeoPushClient.swift)
- Android Kotlin protocol framing helper: [sdk/android/NeoPushClient.kt](../../sdk/android/NeoPushClient.kt)

## Web app integration (JavaScript SDK + Service Worker)

### End-to-end architecture

```text
Browser App (neopush.js + sw.js)
  ├── 1. POST /api/push/token      ──► Your Backend ──► POST /v1/auth/token (HMAC)
  ├── 2. WSS /ws (16B binary)      ◄──► NeoPush Gateway (auto-registers device + real-time QoS 1 + SYNC + RECEIPT)
  └── 3. (Optional, for offline Web Push / tags / DND):
         POST /api/push/register   ──► Your Backend ──► POST /v1/devices (web_push_sub)
         POST /api/push/receipt    ──► Your Backend ──► POST /v1/receipts (SW clicks)
```

### Step 1: Connect the real-time WebSocket client

Load [sdk/web/neopush.js](../../sdk/web/neopush.js) directly in any modern browser using `<script type="module">` — no TypeScript compiler or bundler required:

```js
import { NeoPushClient } from "./neopush.js";

function getOrCreateDeviceId() {
  const key = "neopush_device_id";
  let id = localStorage.getItem(key);
  if (!id) {
    id = `web-${crypto.randomUUID()}`;
    localStorage.setItem(key, id);
  }
  return id;
}

const deviceId = getOrCreateDeviceId();

const client = new NeoPushClient({
  wsUrl: "wss://push.example.com/ws",
  appId: "123456789012345678", // Always pass as a decimal string!
  deviceId,
  getToken: async () => {
    // Call YOUR backend, which calls NeoPush POST /v1/auth/token with HMAC auth.
    const res = await fetch("/api/push/token", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ device_id: deviceId }),
    });
    const { token } = await res.json();
    return token;
  },
  onMessage: (msg) => {
    console.log("Received push:", msg.title, msg.body, msg.extra);
    renderInAppBanner(msg);
    client.reportReceipt(msg.msg_id, msg.task_id, "displayed");
  },
  onRevoke: (msgId, reason) => {
    console.log("Message revoked:", msgId, reason);
    dismissInAppBanner(msgId);
  },
  onStatusChange: (connected) => {
    console.log("NeoPush WS connected:", connected);
  },
});

await client.connect();

// Optional: manage user topic subscriptions over the open socket
client.subscribe(["order-updates", "security-alerts"]);
// On logout:
// client.unsubscribe(["order-updates"]);
// client.disconnect();
```

When a user clicks an in-app notification, report the click receipt:

```js
client.reportReceipt(msg.msg_id, msg.task_id, "clicked");
```

### What the Web SDK handles automatically

- **Automatic device registration on `AUTH_REQ`:** Sends `device_id`, `platform: "web"`, browser `locale`, `timezone`, and optional `appVersion` during WebSocket handshake. NeoPush automatically creates or refreshes the device record in storage (visible in Tenant Portal & `GET /v1/devices`) without requiring a separate `POST /v1/devices` call, and without overwriting any existing `web_push_sub`, `tags`, or DND settings.
- **16-byte binary framing** (`Magic 0x9E`, JSON codec) over WebSocket `arraybuffer`.
- **Keepalive heartbeats:** Sends `PING` at the server-specified `heartbeat_sec` interval.
- **Full Jitter exponential backoff:** Reconnects automatically between `1s` and `30s` on unexpected disconnect.
- **Batched `PUSH_ACK`:** Flushes acks after 10 messages or 150 ms, advancing `max_inbox_seq`.
- **Incremental catch-up (`SYNC_REQ`):** On `AUTH_RESP`, if `latest_inbox_seq > lastInboxSeq`, automatically pages missed QoS 1 messages.
- **Deduplication:** Maintains a bounded `seenMsgIds` ring (`4,096` entries) so retransmits never fire `onMessage` twice. Combined with server-side `fallback_devices` marking, a message already sent via offline Web Push will not be re-displayed on reconnect.
- **Graceful server drain (`RECONNECT`) & single-device eviction (`KICK`).**

### Step 2 (Optional): Register offline Web Push (Service Worker + VAPID/RFC 8291)

Only needed if you want background browser notifications when all tabs are closed (otherwise Step 1's WebSocket connection already registers the device and handles real-time delivery + receipts). Serve [sdk/web/sw.js](../../sdk/web/sw.js) at your site root (`/sw.js`):

```js
function urlBase64ToUint8Array(base64Url) {
  const padding = "=".repeat((4 - (base64Url.length % 4)) % 4);
  const base64 = (base64Url + padding).replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(base64);
  return Uint8Array.from([...raw].map((c) => c.charCodeAt(0)));
}

async function enableWebPush(vapidPublicKey, deviceId) {
  if (!("serviceWorker" in navigator) || !("PushManager" in window)) return;

  const reg = await navigator.serviceWorker.register("/sw.js");
  const permission = await Notification.requestPermission();
  if (permission !== "granted") return;

  const sub =
    (await reg.pushManager.getSubscription()) ??
    (await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(vapidPublicKey),
    }));

  // Forward subscription to your backend, which calls NeoPush POST /v1/devices.
  await fetch("/api/push/register", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      device_id: deviceId,
      platform: "web",
      vendor: "webpush",
      web_push_sub: sub.toJSON(),
      locale: navigator.language,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    }),
  });
}
```

Your backend's `/api/push/register` simply adds the authenticated `user_id` (if logged in) and calls `POST /v1/devices`.

To track `displayed` and `clicked` metrics for **background Service Worker notifications**, post the notification's `data.msg_id` and `data.task_id` from `sw.js` to your backend endpoint, which forwards them to `POST /v1/receipts`.

## iOS integration (Swift SDK + APNs)

Use [sdk/ios/NeoPushClient.swift](../../sdk/ios/NeoPushClient.swift) for the foreground WebSocket connection and register the APNs hex device token with your backend (`POST /v1/devices` with `platform: "ios"`, `vendor: "apns"`, `push_token: "<hex>"`):

```swift
import Foundation

let client = NeoPushClient(
    wsURL: URL(string: "wss://push.example.com/ws")!,
    appID: "123456789012345678",
    deviceID: deviceID,
    tokenProvider: {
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
```

## Android integration (Kotlin SDK + FCM / HMS / MiPush)

Use `NeoPushProtocol` in [sdk/android/NeoPushClient.kt](../../sdk/android/NeoPushClient.kt) with your preferred WebSocket client (e.g., OkHttp `WebSocket`) to encode/decode 16-byte binary frames, and register the device's offline token via your backend (`POST /v1/devices` with `platform: "android"` and `vendor: "fcm" | "hms" | "xiaomi"`):

```kotlin
import dev.neopush.sdk.NeoPushProtocol
import okio.ByteString.Companion.toByteString

val authJson = """
  {"app_id":"123456789012345678","token":"$jwt","device_id":"$deviceId","platform":"android","last_inbox_seq":$lastSeq}
""".trimIndent()
val frame = NeoPushProtocol.encode(NeoPushProtocol.CMD_AUTH_REQ, authJson)
webSocket.send(frame.toByteString())

// On incoming binary ByteString:
val decoded = NeoPushProtocol.decode(bytes.toByteArray())
if (decoded?.cmd == NeoPushProtocol.CMD_PUSH) {
    val payload = decoded.body.toString(Charsets.UTF_8)
    // Parse msg_id/task_id/inbox_seq, send CMD_PUSH_ACK, and display notification.
}
```

## Custom protocol implementations

The complete 16-byte binary frame header, command codes (`0x01`–`0x0F`), compression flags (`None`, `LZ4`, `Zstd`), and payload limits (`64 KiB` raw / `256 KiB` decompressed) are documented in [docs/ARCHITECTURE.md](../ARCHITECTURE.md#2-自建长连接二进制协议pkgprotocol) and implemented in [pkg/protocol/](../../pkg/protocol/).

---

← [Backend Developer Guide](backend-developer.md) | [Guidance Index](README.md) | Next: [Analytics, Observability & SRE Guide](analytics-sre.md) →
