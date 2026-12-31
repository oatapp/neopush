/**
 * NeoPush Web JavaScript SDK (v1.1)
 * Native ES module — zero dependencies, no build step required.
 *
 * Self-contained device lifecycle over a single authenticated WebSocket session:
 * - Auto-generates & persists deviceId in localStorage (optional override).
 * - Auto-collects OS, OS version, browser, browser version, model, locale, timezone, UA, and env_meta.
 * - Captures vapid_public_key from AUTH_RESP and syncs existing Web Push subscriptions automatically.
 * - Exposes enableWebPush(), disableWebPush(), and updateDevice() over CMD.DEVICE_UPDATE_REQ (0x10).
 * - Automatically bridges Service Worker receipts (live postMessage + IndexedDB flush on reconnect).
 * - Implements 16B binary framing, heartbeat PING, Full Jitter reconnect (1s–30s), SYNC_REQ, PUSH_ACK, REVOKE, RECEIPT.
 */

/**
 * @typedef {Object} PushMessage
 * @property {string} msg_id
 * @property {string} task_id
 * @property {number} inbox_seq
 * @property {string} title
 * @property {string} body
 * @property {string} [collapse_key]
 * @property {string} [deep_link]
 * @property {string} [image_url]
 * @property {Record<string, string>} [extra]
 * @property {number} created_at_ms
 * @property {number} expire_at_ms
 * @property {string} [source]
 */

/**
 * @typedef {Object} ClientEnvironment
 * @property {string} locale
 * @property {string} timezone
 * @property {string} os_name
 * @property {string} os_version
 * @property {string} browser_name
 * @property {string} browser_version
 * @property {string} device_model
 * @property {string} sdk_version
 * @property {string} user_agent
 * @property {Record<string, string>} env_meta
 */

/**
 * @typedef {Object} NeoPushOptions
 * @property {string} wsUrl
 * @property {string} appId 64-bit Snowflake App ID as a decimal string.
 * @property {string} [deviceId] Optional stable device ID (auto-generated and persisted if omitted).
 * @property {string} [locale] Optional BCP-47 locale (defaults to navigator.language).
 * @property {string} [timezone] Optional IANA timezone (defaults to browser timezone).
 * @property {string} [appVersion] Optional web app version string.
 * @property {Record<string, string>} [envMeta] Optional extra environment key-value pairs.
 * @property {boolean} [autoSyncWebPush=true] Automatically sync an existing granted PushSubscription on connect.
 * @property {string} [serviceWorkerPath="/sw.js"] Default Service Worker path for enableWebPush().
 * @property {(deviceId: string) => Promise<string>} getToken Fetches a short-lived client JWT from your backend.
 * @property {(msg: PushMessage) => void} onMessage
 * @property {(msgId: string, reason: string) => void} [onRevoke]
 * @property {(connected: boolean) => void} [onStatusChange]
 */

const MAGIC = 0x9e;
const VER = 0x10;
const CODEC_JSON = 1;
const SDK_VERSION = "web-1.1.0";
const REQUEST_TIMEOUT_MS = 10_000;

export const CMD = Object.freeze({
  AUTH_REQ: 0x01,
  AUTH_RESP: 0x02,
  PING: 0x03,
  PONG: 0x04,
  PUSH: 0x05,
  PUSH_ACK: 0x06,
  SYNC_REQ: 0x07,
  SYNC_RESP: 0x08,
  SUB_REQ: 0x09,
  SUB_RESP: 0x0a,
  RECONNECT: 0x0b,
  KICK: 0x0c,
  REVOKE: 0x0d,
  RECEIPT: 0x0e,
  ERROR: 0x0f,
  DEVICE_UPDATE_REQ: 0x10,
  DEVICE_UPDATE_RESP: 0x11,
});

function randomId() {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

function getOrCreateDeviceId(appId) {
  const key = `neopush:device_id:${appId}`;
  try {
    if (typeof localStorage !== "undefined") {
      const existing = localStorage.getItem(key);
      if (existing) return existing;
      const created = `web-${randomId()}`;
      localStorage.setItem(key, created);
      return created;
    }
  } catch {
    // Ignore storage access errors (private mode / non-browser environments).
  }
  return `web-${randomId()}`;
}

function urlBase64ToUint8Array(base64Url) {
  const padding = "=".repeat((4 - (base64Url.length % 4)) % 4);
  const base64 = (base64Url + padding).replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(base64);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

/**
 * Parse a browser User-Agent string into normalized OS, browser, and device model fields.
 * @param {string} ua
 */
export function parseUserAgent(ua) {
  const out = { os_name: "", os_version: "", browser_name: "", browser_version: "", device_model: "" };
  if (!ua) return out;

  if (/iPad/.test(ua)) {
    out.os_name = "iPadOS";
    out.os_version = (ua.match(/iPad.*?(?:CPU OS|OS)\s+([0-9_]+)/)?.[1] || "").replaceAll("_", ".");
    out.device_model = "iPad";
  } else if (/iPhone|iPod/.test(ua)) {
    out.os_name = "iOS";
    out.os_version = (ua.match(/(?:iPhone|iPod).*?(?:CPU iPhone OS|CPU OS|OS)\s+([0-9_]+)/)?.[1] || "").replaceAll("_", ".");
    out.device_model = /iPhone/.test(ua) ? "iPhone" : "iPod";
  } else if (/Android/.test(ua)) {
    out.os_name = "Android";
    out.os_version = ua.match(/Android\s+([0-9][0-9.]*)/)?.[1] || "";
    const model = ua.match(/Android\s+[0-9][0-9.]*;\s*(?:[a-z]{2}(?:[-_][A-Za-z]{2})?;\s*)?([^;)]+?)(?:\s+Build\/[^;)]+)?(?:\)|;)/)?.[1]?.trim() || "";
    if (model && model !== "K" && model.toLowerCase() !== "wv") {
      out.device_model = model;
    }
  } else if (/CrOS/.test(ua)) {
    out.os_name = "ChromeOS";
    out.os_version = ua.match(/CrOS\s+\S+\s+([0-9.]+)/)?.[1] || "";
  } else if (/Mac OS X/.test(ua)) {
    out.os_name = "macOS";
    out.os_version = (ua.match(/Mac OS X\s+([0-9_]+)/)?.[1] || "").replaceAll("_", ".");
  } else if (/Windows NT/.test(ua)) {
    out.os_name = "Windows";
    const nt = ua.match(/Windows NT\s+([0-9.]+)/)?.[1] || "";
    out.os_version = nt === "10.0" ? "10/11" : nt === "6.3" ? "8.1" : nt === "6.2" ? "8" : nt === "6.1" ? "7" : nt;
  } else if (/Linux/.test(ua)) {
    out.os_name = "Linux";
  }

  const browsers = [
    ["Edge", /(?:Edg|EdgiOS|EdgA)\/([0-9.]+)/],
    ["Opera", /(?:OPR|Opera)\/([0-9.]+)/],
    ["Samsung Internet", /SamsungBrowser\/([0-9.]+)/],
    ["Firefox", /(?:Firefox|FxiOS)\/([0-9.]+)/],
    ["Chrome", /(?:Chrome|CriOS)\/([0-9.]+)/],
    ["Safari", /Version\/([0-9.]+).*Safari\//],
  ];
  for (const [name, re] of browsers) {
    const m = ua.match(re);
    if (m) {
      out.browser_name = name;
      out.browser_version = m[1];
      break;
    }
  }
  return out;
}

/**
 * Automatically collect browser and OS environment telemetry (with UA-CH high-entropy hints when available).
 * @param {{ locale?: string, timezone?: string, envMeta?: Record<string, string> }} [overrides]
 * @returns {Promise<ClientEnvironment>}
 */
export async function collectEnvironment(overrides = {}) {
  const nav = typeof navigator !== "undefined" ? navigator : null;
  const ua = nav?.userAgent || "";
  const parsed = parseUserAgent(ua);

  let locale = overrides.locale ?? (nav?.language || "");
  let timezone = overrides.timezone ?? "";
  if (!timezone && typeof Intl !== "undefined" && Intl.DateTimeFormat) {
    try {
      timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
    } catch {
      timezone = "";
    }
  }

  // Prefer User-Agent Client Hints when supported (e.g. Chrome/Edge on Windows 11 & macOS).
  if (nav?.userAgentData) {
    try {
      const uad = nav.userAgentData;
      if (typeof uad.getHighEntropyValues === "function") {
        const he = await Promise.race([
          uad.getHighEntropyValues(["platform", "platformVersion", "model", "fullVersionList"]),
          new Promise((resolve) => setTimeout(() => resolve(null), 150)),
        ]);
        if (he) {
          if (he.platform) parsed.os_name = String(he.platform);
          if (he.platformVersion) parsed.os_version = String(he.platformVersion);
          if (he.model) parsed.device_model = String(he.model);
          if (Array.isArray(he.fullVersionList)) {
            const preferred =
              he.fullVersionList.find((b) => /Edge|Opera|Samsung|Chrome/i.test(b.brand)) ||
              he.fullVersionList.find((b) => !/Not.?A.?Brand|Chromium/i.test(b.brand));
            if (preferred?.brand && preferred?.version) {
              parsed.browser_name = preferred.brand.replace(/^Google\s+/i, "").replace(/^Microsoft\s+/i, "");
              parsed.browser_version = String(preferred.version);
            }
          }
        }
      } else if (uad.platform && !parsed.os_name) {
        parsed.os_name = String(uad.platform);
      }
    } catch {
      // Fall back silently to UA parsing.
    }
  }

  /** @type {Record<string, string>} */
  const envMeta = {};
  if (typeof screen !== "undefined" && screen.width && screen.height) {
    envMeta.screen = `${screen.width}x${screen.height}`;
  }
  if (typeof window !== "undefined" && window.devicePixelRatio) {
    envMeta.dpr = String(window.devicePixelRatio);
  }
  if (typeof Notification !== "undefined" && Notification.permission) {
    envMeta.notification_permission = String(Notification.permission);
  }
  if (nav) {
    envMeta.sw_supported = String("serviceWorker" in nav);
    if (Array.isArray(nav.languages) && nav.languages.length > 0) {
      envMeta.language_count = String(nav.languages.length);
    }
  }
  if (overrides.envMeta && typeof overrides.envMeta === "object") {
    for (const [k, v] of Object.entries(overrides.envMeta)) {
      if (k && v !== undefined && v !== null) envMeta[k] = String(v);
    }
  }

  return {
    locale,
    timezone,
    os_name: parsed.os_name,
    os_version: parsed.os_version,
    browser_name: parsed.browser_name,
    browser_version: parsed.browser_version,
    device_model: parsed.device_model,
    sdk_version: SDK_VERSION,
    user_agent: ua,
    env_meta: envMeta,
  };
}

export class NeoPushClient {
  /**
   * @param {NeoPushOptions} opts
   */
  constructor(opts) {
    /** @type {NeoPushOptions} */
    this._opts = opts;
    /** @type {string} */
    this._deviceId = opts.deviceId || getOrCreateDeviceId(opts.appId);
    /** @type {string} */
    this._vapidPublicKey = "";
    /** @type {WebSocket | null} */
    this._ws = null;
    this._seq = 1;
    this._lastInboxSeq = 0;
    this._retryAttempt = 0;
    this._closed = false;
    this._authenticated = false;
    /** @type {ReturnType<typeof setInterval> | null} */
    this._heartbeatTimer = null;
    /** @type {ReturnType<typeof setTimeout> | null} */
    this._ackTimer = null;
    /** @type {ReturnType<typeof setTimeout> | null} */
    this._reconnectTimer = null;
    /** @type {string[]} */
    this._pendingAckIds = [];
    /** @type {Set<string>} */
    this._seenMsgIds = new Set();
    /** @type {Map<string, { resolve: (val: any) => void, reject: (err: Error) => void, timer: ReturnType<typeof setTimeout> }>} */
    this._pendingRequests = new Map();
    /** @type {((ev: MessageEvent) => void) | null} */
    this._swMessageListener = null;
    this._decoder = new TextDecoder();
    this._encoder = new TextEncoder();
  }

  /**
   * Return the resolved persistent device ID for this client instance.
   * @returns {string}
   */
  get deviceId() {
    return this._deviceId;
  }

  /**
   * Return the VAPID public key discovered from the server during AUTH_RESP (if Web Push is configured).
   * @returns {string}
   */
  get vapidPublicKey() {
    return this._vapidPublicKey;
  }

  /**
   * Fetch a fresh client token, collect environment metadata, and open the binary WebSocket connection.
   * @returns {Promise<void>}
   */
  async connect() {
    this._closed = false;
    this._authenticated = false;
    this._clearReconnectTimer();
    this._attachSWBridge();

    const [token, env] = await Promise.all([
      this._opts.getToken(this._deviceId),
      collectEnvironment({
        locale: this._opts.locale,
        timezone: this._opts.timezone,
        envMeta: this._opts.envMeta,
      }),
    ]);
    if (this._closed) return;

    const ws = new WebSocket(this._opts.wsUrl);
    ws.binaryType = "arraybuffer";
    this._ws = ws;

    ws.onopen = () => {
      if (this._ws !== ws) return;
      this._retryAttempt = 0;
      this._sendFrame(CMD.AUTH_REQ, {
        app_id: String(this._opts.appId),
        token,
        device_id: this._deviceId,
        platform: "web",
        last_inbox_seq: this._lastInboxSeq,
        locale: env.locale,
        timezone: env.timezone,
        app_version: this._opts.appVersion || "",
        os_name: env.os_name,
        os_version: env.os_version,
        browser_name: env.browser_name,
        browser_version: env.browser_version,
        device_model: env.device_model,
        sdk_version: env.sdk_version,
        user_agent: env.user_agent,
        env_meta: env.env_meta,
      });
    };

    ws.onmessage = (ev) => {
      if (this._ws !== ws) return;
      this._handleFrame(ev.data);
    };

    ws.onclose = () => {
      if (this._ws !== ws) return;
      this._ws = null;
      this._authenticated = false;
      this._stopHeartbeat();
      this._rejectPendingRequests(new Error("neopush: connection closed"));
      this._opts.onStatusChange?.(false);
      if (!this._closed) {
        this._scheduleReconnect();
      }
    };
  }

  /**
   * Close the connection and stop all timers and Service Worker listeners.
   */
  disconnect() {
    this._closed = true;
    this._authenticated = false;
    this._stopHeartbeat();
    this._clearAckTimer();
    this._clearReconnectTimer();
    this._detachSWBridge();
    this._rejectPendingRequests(new Error("neopush: client disconnected"));
    const ws = this._ws;
    this._ws = null;
    if (ws) {
      ws.onclose = null;
      ws.close(1000, "client_disconnect");
    }
  }

  /**
   * Update device metadata, push channel, or DND preferences over the authenticated WebSocket session.
   * No additional authentication or backend proxy is required.
   * @param {Record<string, any>} patch
   * @returns {Promise<{ ok: boolean, error?: string }>}
   */
  async updateDevice(patch) {
    if (!this._ws || this._ws.readyState !== WebSocket.OPEN || !this._authenticated) {
      throw new Error("neopush: cannot update device while disconnected");
    }
    const resp = await this._sendRequest(CMD.DEVICE_UPDATE_REQ, patch);
    if (!resp?.ok) {
      throw new Error(resp?.error || "neopush: device update rejected");
    }
    return resp;
  }

  /**
   * Register Service Worker, request notification permission, subscribe to Web Push
   * using the VAPID public key from AUTH_RESP (or explicit override), and register
   * the subscription over the authenticated WebSocket session.
   * @param {{ serviceWorkerPath?: string, vapidPublicKey?: string }} [options]
   * @returns {Promise<PushSubscription | null>}
   */
  async enableWebPush(options = {}) {
    if (typeof navigator === "undefined" || !("serviceWorker" in navigator) || typeof Notification === "undefined") {
      return null;
    }
    const swPath = options.serviceWorkerPath || this._opts.serviceWorkerPath || "/sw.js";
    const key = options.vapidPublicKey || this._vapidPublicKey;
    if (!key) {
      throw new Error("neopush: vapid_public_key is not configured on the server");
    }
    const reg = await navigator.serviceWorker.register(swPath);
    const permission = await Notification.requestPermission();
    if (permission !== "granted") {
      await this.updateDevice({ env_meta: { notification_permission: permission } }).catch(() => {});
      return null;
    }
    const sub =
      (await reg.pushManager.getSubscription()) ??
      (await reg.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: urlBase64ToUint8Array(key),
      }));
    await this.updateDevice({
      vendor: "webpush",
      web_push_sub: sub.toJSON(),
      env_meta: { notification_permission: "granted" },
    });
    return sub;
  }

  /**
   * Unsubscribe from offline Web Push and clear the server-side push subscription over WS.
   * @returns {Promise<void>}
   */
  async disableWebPush() {
    if (typeof navigator !== "undefined" && "serviceWorker" in navigator) {
      const reg = await navigator.serviceWorker.getRegistration();
      const sub = await reg?.pushManager?.getSubscription();
      if (sub) await sub.unsubscribe().catch(() => {});
    }
    if (this._authenticated) {
      await this.updateDevice({ clear_push_token: true });
    }
  }

  /**
   * Subscribe the authenticated user to one or more topics.
   * @param {string[]} topics
   */
  subscribe(topics) {
    this._sendFrame(CMD.SUB_REQ, { action: "subscribe", topics });
  }

  /**
   * Unsubscribe the authenticated user from one or more topics.
   * @param {string[]} topics
   */
  unsubscribe(topics) {
    this._sendFrame(CMD.SUB_REQ, { action: "unsubscribe", topics });
  }

  /**
   * Report a displayed or clicked receipt for a delivered message.
   * @param {string} msgId
   * @param {string} taskId
   * @param {"displayed" | "clicked"} eventType
   */
  reportReceipt(msgId, taskId, eventType) {
    this._sendFrame(CMD.RECEIPT, {
      msg_id: String(msgId),
      task_id: String(taskId),
      event_type: eventType,
      timestamp_ms: Date.now(),
    });
  }

  /**
   * @param {ArrayBuffer} buf
   */
  _handleFrame(buf) {
    if (!(buf instanceof ArrayBuffer) || buf.byteLength < 16) return;
    const view = new DataView(buf);
    if (view.getUint8(0) !== MAGIC) return;
    const extLen = (view.getUint8(1) & 0x0f) * 4;
    const cmd = view.getUint8(3);
    const bodyLen = view.getUint32(4, false);
    const seqId = view.getBigUint64(8, false).toString();
    const headerLen = 16 + extLen;
    if (headerLen + bodyLen > view.byteLength) return;

    const bodyBytes = new Uint8Array(buf, headerLen, bodyLen);
    const body = bodyLen > 0 ? JSON.parse(this._decoder.decode(bodyBytes)) : null;

    switch (cmd) {
      case CMD.AUTH_RESP:
        if (body?.ok) {
          this._authenticated = true;
          this._vapidPublicKey = body.vapid_public_key || "";
          this._opts.onStatusChange?.(true);
          this._startHeartbeat((body.heartbeat_sec || 30) * 1000);
          if (body.latest_inbox_seq > this._lastInboxSeq) {
            this._sendFrame(CMD.SYNC_REQ, {
              last_inbox_seq: this._lastInboxSeq,
              limit: 50,
            });
          }
          if (this._opts.autoSyncWebPush !== false) {
            void this._syncExistingWebPush();
          }
          this._requestSWFlush();
        }
        break;

      case CMD.DEVICE_UPDATE_RESP: {
        const pending = this._pendingRequests.get(seqId);
        if (pending) {
          clearTimeout(pending.timer);
          this._pendingRequests.delete(seqId);
          pending.resolve(body || { ok: false, error: "empty response" });
        }
        break;
      }

      case CMD.PUSH:
        if (body) this._deliverOnce(body);
        break;

      case CMD.SYNC_RESP:
        if (Array.isArray(body?.messages)) {
          for (const m of body.messages) {
            this._deliverOnce(m);
          }
          if (body.has_more) {
            this._sendFrame(CMD.SYNC_REQ, {
              last_inbox_seq: this._lastInboxSeq,
              limit: 50,
            });
          }
        }
        break;

      case CMD.REVOKE:
        if (body?.msg_id) {
          this._opts.onRevoke?.(String(body.msg_id), body.reason || "");
        }
        break;

      case CMD.RECONNECT: {
        const ws = this._ws;
        this._ws = null;
        this._authenticated = false;
        this._stopHeartbeat();
        this._rejectPendingRequests(new Error("neopush: server requested reconnect"));
        if (ws) {
          ws.onclose = null;
          ws.close(1000, "server_reconnect");
        }
        this._opts.onStatusChange?.(false);
        this._clearReconnectTimer();
        const delayMs = Math.max(0, Number(body?.delay_ms) || 1000);
        this._reconnectTimer = setTimeout(() => {
          this._reconnectTimer = null;
          if (!this._closed) void this.connect();
        }, delayMs);
        break;
      }

      case CMD.KICK:
        this.disconnect();
        break;
    }
  }

  async _syncExistingWebPush() {
    if (
      typeof navigator === "undefined" ||
      !("serviceWorker" in navigator) ||
      typeof Notification === "undefined" ||
      Notification.permission !== "granted"
    ) {
      return;
    }
    try {
      const reg = await navigator.serviceWorker.getRegistration();
      const sub = await reg?.pushManager?.getSubscription();
      if (sub && this._authenticated) {
        await this.updateDevice({
          vendor: "webpush",
          web_push_sub: sub.toJSON(),
          env_meta: { notification_permission: "granted" },
        });
      }
    } catch {
      // Non-fatal; user can retry via enableWebPush().
    }
  }

  _attachSWBridge() {
    if (this._swMessageListener || typeof navigator === "undefined" || !("serviceWorker" in navigator)) {
      return;
    }
    this._swMessageListener = (ev) => {
      const data = ev.data;
      if (!data || !this._authenticated) return;
      if (data.type === "neopush:receipt" && data.msg_id) {
        this.reportReceipt(String(data.msg_id), String(data.task_id || "0"), data.event_type);
      } else if (data.type === "neopush:receipts" && Array.isArray(data.items)) {
        for (const item of data.items) {
          if (item?.msg_id && (item.event_type === "displayed" || item.event_type === "clicked")) {
            this.reportReceipt(String(item.msg_id), String(item.task_id || "0"), item.event_type);
          }
        }
      }
    };
    navigator.serviceWorker.addEventListener("message", this._swMessageListener);
  }

  _detachSWBridge() {
    if (this._swMessageListener && typeof navigator !== "undefined" && "serviceWorker" in navigator) {
      navigator.serviceWorker.removeEventListener("message", this._swMessageListener);
    }
    this._swMessageListener = null;
  }

  _requestSWFlush() {
    if (typeof navigator === "undefined" || !("serviceWorker" in navigator)) return;
    navigator.serviceWorker.getRegistration?.()
      .then((reg) => reg?.active?.postMessage({ type: "neopush:flush_receipts" }))
      .catch(() => {});
  }

  /**
   * @param {PushMessage} msg
   */
  _deliverOnce(msg) {
    const msgId = String(msg.msg_id);
    if (msg.inbox_seq > this._lastInboxSeq) {
      this._lastInboxSeq = msg.inbox_seq;
    }
    this._queueAck(msgId);
    if (this._seenMsgIds.has(msgId)) return;
    this._seenMsgIds.add(msgId);
    if (this._seenMsgIds.size > 4096) {
      const oldest = this._seenMsgIds.values().next().value;
      if (oldest !== undefined) this._seenMsgIds.delete(oldest);
    }
    this._opts.onMessage({ ...msg, msg_id: msgId, task_id: String(msg.task_id) });
  }

  /**
   * @param {string} msgId
   */
  _queueAck(msgId) {
    this._pendingAckIds.push(msgId);
    if (this._pendingAckIds.length >= 10) {
      this._flushAck();
      return;
    }
    if (!this._ackTimer) {
      this._ackTimer = setTimeout(() => this._flushAck(), 150);
    }
  }

  _flushAck() {
    this._clearAckTimer();
    if (this._pendingAckIds.length === 0) return;
    const ids = this._pendingAckIds.splice(0);
    this._sendFrame(CMD.PUSH_ACK, {
      msg_ids: ids,
      max_inbox_seq: this._lastInboxSeq,
    });
  }

  /**
   * @param {number} cmd
   * @param {unknown} payload
   * @returns {Promise<any>}
   */
  _sendRequest(cmd, payload) {
    return new Promise((resolve, reject) => {
      const seqId = this._sendFrame(cmd, payload);
      if (seqId === null) {
        reject(new Error("neopush: socket not open"));
        return;
      }
      const key = seqId.toString();
      const timer = setTimeout(() => {
        this._pendingRequests.delete(key);
        reject(new Error("neopush: request timed out"));
      }, REQUEST_TIMEOUT_MS);
      this._pendingRequests.set(key, { resolve, reject, timer });
    });
  }

  /**
   * @param {Error} err
   */
  _rejectPendingRequests(err) {
    for (const pending of this._pendingRequests.values()) {
      clearTimeout(pending.timer);
      pending.reject(err);
    }
    this._pendingRequests.clear();
  }

  /**
   * @param {number} cmd
   * @param {unknown} [payload]
   * @returns {bigint | null}
   */
  _sendFrame(cmd, payload) {
    if (!this._ws || this._ws.readyState !== WebSocket.OPEN) return null;
    const seqId = BigInt(this._seq++);
    const body = payload ? this._encoder.encode(JSON.stringify(payload)) : new Uint8Array(0);
    const buf = new ArrayBuffer(16 + body.length);
    const view = new DataView(buf);
    view.setUint8(0, MAGIC);
    view.setUint8(1, VER);
    view.setUint8(2, CODEC_JSON);
    view.setUint8(3, cmd);
    view.setUint32(4, body.length, false);
    view.setBigUint64(8, seqId, false);
    new Uint8Array(buf, 16).set(body);
    this._ws.send(buf);
    return seqId;
  }

  /**
   * @param {number} intervalMs
   */
  _startHeartbeat(intervalMs) {
    this._stopHeartbeat();
    this._heartbeatTimer = setInterval(() => this._sendFrame(CMD.PING), intervalMs);
  }

  _stopHeartbeat() {
    if (this._heartbeatTimer) {
      clearInterval(this._heartbeatTimer);
      this._heartbeatTimer = null;
    }
  }

  _clearAckTimer() {
    if (this._ackTimer) {
      clearTimeout(this._ackTimer);
      this._ackTimer = null;
    }
  }

  _clearReconnectTimer() {
    if (this._reconnectTimer) {
      clearTimeout(this._reconnectTimer);
      this._reconnectTimer = null;
    }
  }

  // Full Jitter exponential backoff clamped to [1s, 30s].
  _scheduleReconnect() {
    this._clearReconnectTimer();
    const cap = Math.min(30_000, 1_000 * Math.pow(2, this._retryAttempt++));
    const delay = Math.max(1_000, Math.floor(Math.random() * cap));
    this._reconnectTimer = setTimeout(() => {
      this._reconnectTimer = null;
      if (!this._closed) void this.connect();
    }, delay);
  }
}

export default NeoPushClient;
