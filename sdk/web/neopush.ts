/**
 * NeoPush Web TypeScript SDK (v1)
 * Implements the 16-byte NeoPush binary frame protocol over WebSocket,
 * Full Jitter exponential backoff reconnect (1s–30s), msg_id deduplication,
 * batched PUSH_ACK, SYNC_REQ incremental catch-up, REVOKE, and RECEIPT reporting.
 */

export interface NeoPushOptions {
  wsUrl: string;
  /** 64-bit Snowflake App ID as a decimal string to avoid IEEE-754 precision loss. */
  appId: string;
  deviceId: string;
  getToken: () => Promise<string>;
  onMessage: (msg: PushMessage) => void;
  onRevoke?: (msgId: string, reason: string) => void;
  onStatusChange?: (connected: boolean) => void;
}

export interface PushMessage {
  msg_id: string;
  task_id: string;
  inbox_seq: number;
  title: string;
  body: string;
  collapse_key?: string;
  deep_link?: string;
  image_url?: string;
  extra?: Record<string, string>;
  created_at_ms: number;
  expire_at_ms: number;
}

const MAGIC = 0x9e;
const VER = 0x10;
const CODEC_JSON = 1;
const CMD = {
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
} as const;

export class NeoPushClient {
  private readonly opts: NeoPushOptions;
  private ws: WebSocket | null = null;
  private seq = 1;
  private lastInboxSeq = 0;
  private retryAttempt = 0;
  private closed = false;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private ackTimer: ReturnType<typeof setTimeout> | null = null;
  private pendingAckIds: string[] = [];
  private readonly seenMsgIds = new Set<string>();

  constructor(opts: NeoPushOptions) {
    this.opts = opts;
  }

  public async connect(): Promise<void> {
    this.closed = false;
    const token = await this.opts.getToken();
    const ws = new WebSocket(this.opts.wsUrl);
    ws.binaryType = "arraybuffer";
    this.ws = ws;

    ws.onopen = () => {
      this.retryAttempt = 0;
      this.sendFrame(CMD.AUTH_REQ, {
        app_id: this.opts.appId,
        token,
        device_id: this.opts.deviceId,
        platform: "web",
        last_inbox_seq: this.lastInboxSeq,
      });
    };

    ws.onmessage = (ev: MessageEvent<ArrayBuffer>) => {
      this.handleFrame(ev.data);
    };

    ws.onclose = () => {
      this.stopHeartbeat();
      this.opts.onStatusChange?.(false);
      if (!this.closed) {
        this.scheduleReconnect();
      }
    };
  }

  public disconnect(): void {
    this.closed = true;
    this.stopHeartbeat();
    this.ws?.close(1000, "client_disconnect");
    this.ws = null;
  }

  public subscribe(topics: string[]): void {
    this.sendFrame(CMD.SUB_REQ, { action: "subscribe", topics });
  }

  public unsubscribe(topics: string[]): void {
    this.sendFrame(CMD.SUB_REQ, { action: "unsubscribe", topics });
  }

  public reportReceipt(msgId: string, taskId: string, eventType: "displayed" | "clicked"): void {
    this.sendFrame(CMD.RECEIPT, {
      msg_id: String(msgId),
      task_id: String(taskId),
      event_type: eventType,
      timestamp_ms: Date.now(),
    });
  }

  private handleFrame(buf: ArrayBuffer): void {
    const view = new DataView(buf);
    if (view.byteLength < 16 || view.getUint8(0) !== MAGIC) return;
    const extLen = (view.getUint8(1) & 0x0f) * 4;
    const cmd = view.getUint8(3);
    const bodyLen = view.getUint32(4, false);
    const bodyBytes = new Uint8Array(buf, 16 + extLen, bodyLen);
    const body = bodyLen > 0 ? JSON.parse(new TextDecoder().decode(bodyBytes)) : null;

    switch (cmd) {
      case CMD.AUTH_RESP:
        if (body?.ok) {
          this.opts.onStatusChange?.(true);
          this.startHeartbeat((body.heartbeat_sec || 30) * 1000);
          if (body.latest_inbox_seq > this.lastInboxSeq) {
            this.sendFrame(CMD.SYNC_REQ, { last_inbox_seq: this.lastInboxSeq, limit: 50 });
          }
        }
        break;

      case CMD.PUSH:
        if (body) this.deliverOnce(body as PushMessage);
        break;

      case CMD.SYNC_RESP:
        if (Array.isArray(body?.messages)) {
          for (const m of body.messages as PushMessage[]) {
            this.deliverOnce(m);
          }
          if (body.has_more) {
            this.sendFrame(CMD.SYNC_REQ, { last_inbox_seq: this.lastInboxSeq, limit: 50 });
          }
        }
        break;

      case CMD.REVOKE:
        if (body?.msg_id) this.opts.onRevoke?.(String(body.msg_id), body.reason || "");
        break;

      case CMD.RECONNECT:
        this.ws?.close(1000, "server_reconnect");
        setTimeout(() => void this.connect(), body?.delay_ms || 1000);
        break;

      case CMD.KICK:
        this.disconnect();
        break;
    }
  }

  private deliverOnce(msg: PushMessage): void {
    const msgId = String(msg.msg_id);
    if (msg.inbox_seq > this.lastInboxSeq) {
      this.lastInboxSeq = msg.inbox_seq;
    }
    this.queueAck(msgId);
    if (this.seenMsgIds.has(msgId)) return;
    this.seenMsgIds.add(msgId);
    if (this.seenMsgIds.size > 4096) {
      const oldest = this.seenMsgIds.values().next().value;
      if (oldest !== undefined) this.seenMsgIds.delete(oldest);
    }
    this.opts.onMessage({ ...msg, msg_id: msgId, task_id: String(msg.task_id) });
  }

  private queueAck(msgId: string): void {
    this.pendingAckIds.push(msgId);
    if (this.pendingAckIds.length >= 10) {
      this.flushAck();
      return;
    }
    if (!this.ackTimer) {
      this.ackTimer = setTimeout(() => this.flushAck(), 150);
    }
  }

  private flushAck(): void {
    if (this.ackTimer) {
      clearTimeout(this.ackTimer);
      this.ackTimer = null;
    }
    if (this.pendingAckIds.length === 0) return;
    const ids = this.pendingAckIds.splice(0);
    this.sendFrame(CMD.PUSH_ACK, { msg_ids: ids, max_inbox_seq: this.lastInboxSeq });
  }

  private sendFrame(cmd: number, payload?: unknown): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    const body = payload ? new TextEncoder().encode(JSON.stringify(payload)) : new Uint8Array(0);
    const buf = new ArrayBuffer(16 + body.length);
    const view = new DataView(buf);
    view.setUint8(0, MAGIC);
    view.setUint8(1, VER);
    view.setUint8(2, CODEC_JSON);
    view.setUint8(3, cmd);
    view.setUint32(4, body.length, false);
    view.setBigUint64(8, BigInt(this.seq++), false);
    new Uint8Array(buf, 16).set(body);
    this.ws.send(buf);
  }

  private startHeartbeat(intervalMs: number): void {
    this.stopHeartbeat();
    this.heartbeatTimer = setInterval(() => this.sendFrame(CMD.PING), intervalMs);
  }

  private stopHeartbeat(): void {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
  }

  // Full Jitter exponential backoff clamped to [1s, 30s].
  private scheduleReconnect(): void {
    const cap = Math.min(30_000, 1_000 * Math.pow(2, this.retryAttempt++));
    const delay = Math.max(1_000, Math.floor(Math.random() * cap));
    setTimeout(() => {
      if (!this.closed) void this.connect();
    }, delay);
  }
}
