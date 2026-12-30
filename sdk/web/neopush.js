/**
 * NeoPush Web JavaScript SDK (v1)
 * Native ES module — runs directly in modern browsers with no compiler or build step.
 * Implements the 16-byte NeoPush binary frame protocol over WebSocket,
 * Full Jitter exponential backoff reconnect (1s–30s), msg_id deduplication,
 * batched PUSH_ACK, SYNC_REQ incremental catch-up, REVOKE, and RECEIPT reporting.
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
 */

/**
 * @typedef {Object} NeoPushOptions
 * @property {string} wsUrl
 * @property {string} appId 64-bit Snowflake App ID as a decimal string to avoid IEEE-754 precision loss.
 * @property {string} deviceId
 * @property {string} [locale] Optional BCP-47 locale (defaults to navigator.language).
 * @property {string} [timezone] Optional IANA timezone (defaults to browser timezone).
 * @property {string} [appVersion] Optional web app version string.
 * @property {() => Promise<string>} getToken
 * @property {(msg: PushMessage) => void} onMessage
 * @property {(msgId: string, reason: string) => void} [onRevoke]
 * @property {(connected: boolean) => void} [onStatusChange]
 */

const MAGIC = 0x9e;
const VER = 0x10;
const CODEC_JSON = 1;
const CMD = Object.freeze({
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
});

export class NeoPushClient {
  /**
   * @param {NeoPushOptions} opts
   */
  constructor(opts) {
    /** @type {NeoPushOptions} */
    this._opts = opts;
    /** @type {WebSocket | null} */
    this._ws = null;
    this._seq = 1;
    this._lastInboxSeq = 0;
    this._retryAttempt = 0;
    this._closed = false;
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
    this._decoder = new TextDecoder();
    this._encoder = new TextEncoder();
  }

  /**
   * Fetch a fresh client token and open the binary WebSocket connection.
   * @returns {Promise<void>}
   */
  async connect() {
    this._closed = false;
    this._clearReconnectTimer();

    const token = await this._opts.getToken();
    if (this._closed) return;

    const ws = new WebSocket(this._opts.wsUrl);
    ws.binaryType = "arraybuffer";
    this._ws = ws;

    ws.onopen = () => {
      if (this._ws !== ws) return;
      this._retryAttempt = 0;
      const locale =
        this._opts.locale ??
        (typeof navigator !== "undefined" && navigator.language ? navigator.language : "");
      let timezone = this._opts.timezone ?? "";
      if (!timezone && typeof Intl !== "undefined" && Intl.DateTimeFormat) {
        try {
          timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
        } catch {
          timezone = "";
        }
      }
      this._sendFrame(CMD.AUTH_REQ, {
        app_id: this._opts.appId,
        token,
        device_id: this._opts.deviceId,
        platform: "web",
        last_inbox_seq: this._lastInboxSeq,
        locale,
        timezone,
        app_version: this._opts.appVersion || "",
      });
    };

    ws.onmessage = (ev) => {
      if (this._ws !== ws) return;
      this._handleFrame(ev.data);
    };

    ws.onclose = () => {
      if (this._ws !== ws) return;
      this._ws = null;
      this._stopHeartbeat();
      this._opts.onStatusChange?.(false);
      if (!this._closed) {
        this._scheduleReconnect();
      }
    };
  }

  /**
   * Close the connection and stop all timers (heartbeat, ack batching, reconnect).
   */
  disconnect() {
    this._closed = true;
    this._stopHeartbeat();
    this._clearAckTimer();
    this._clearReconnectTimer();
    const ws = this._ws;
    this._ws = null;
    if (ws) {
      ws.onclose = null;
      ws.close(1000, "client_disconnect");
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
    const headerLen = 16 + extLen;
    if (headerLen + bodyLen > view.byteLength) return;

    const bodyBytes = new Uint8Array(buf, headerLen, bodyLen);
    const body = bodyLen > 0 ? JSON.parse(this._decoder.decode(bodyBytes)) : null;

    switch (cmd) {
      case CMD.AUTH_RESP:
        if (body?.ok) {
          this._opts.onStatusChange?.(true);
          this._startHeartbeat((body.heartbeat_sec || 30) * 1000);
          if (body.latest_inbox_seq > this._lastInboxSeq) {
            this._sendFrame(CMD.SYNC_REQ, {
              last_inbox_seq: this._lastInboxSeq,
              limit: 50,
            });
          }
        }
        break;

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
        this._stopHeartbeat();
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
   * @param {unknown} [payload]
   */
  _sendFrame(cmd, payload) {
    if (!this._ws || this._ws.readyState !== WebSocket.OPEN) return;
    const body = payload ? this._encoder.encode(JSON.stringify(payload)) : new Uint8Array(0);
    const buf = new ArrayBuffer(16 + body.length);
    const view = new DataView(buf);
    view.setUint8(0, MAGIC);
    view.setUint8(1, VER);
    view.setUint8(2, CODEC_JSON);
    view.setUint8(3, cmd);
    view.setUint32(4, body.length, false);
    view.setBigUint64(8, BigInt(this._seq++), false);
    new Uint8Array(buf, 16).set(body);
    this._ws.send(buf);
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
