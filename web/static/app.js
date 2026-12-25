const MAGIC = 0x9e;
const VER = 0x10;
const CODEC_JSON = 1;
const CMD = {
  AUTH_REQ: 0x01, AUTH_RESP: 0x02, PING: 0x03, PONG: 0x04,
  PUSH: 0x05, PUSH_ACK: 0x06, SYNC_REQ: 0x07, SYNC_RESP: 0x08,
  SUB_REQ: 0x09, SUB_RESP: 0x0a, RECONNECT: 0x0b, KICK: 0x0c,
  REVOKE: 0x0d, RECEIPT: 0x0e, ERROR: 0x0f,
};

let ws = null;
let seq = 1;
let lastInboxSeq = 0;
let firstAppId = "";

function initTheme() {
  const saved = localStorage.getItem("neopush-theme");
  const prefersDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  const theme = saved || (prefersDark ? "dark" : "light");
  document.documentElement.dataset.theme = theme;
  const btn = document.getElementById("btn-theme");
  if (btn) {
    btn.addEventListener("click", () => {
      const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
      document.documentElement.dataset.theme = next;
      localStorage.setItem("neopush-theme", next);
    });
  }
}

function setStatusBadge(online) {
  const badge = document.getElementById("status-badge");
  badge.className = `badge ${online ? "badge-success" : "badge-destructive"}`;
  const dot = document.createElement("span");
  dot.className = "status-dot";
  const text = document.createTextNode(online ? "Online" : "Disconnected");
  badge.replaceChildren(dot, text);
}

function logTo(id, msg) {
  const el = document.getElementById(id);
  const ts = new Date().toISOString().slice(11, 23);
  el.textContent = `[${ts}] ${msg}\n` + el.textContent;
}

function encodeFrame(cmd, payloadObj, qos = 0) {
  const body = payloadObj ? new TextEncoder().encode(JSON.stringify(payloadObj)) : new Uint8Array(0);
  const buf = new ArrayBuffer(16 + body.length);
  const view = new DataView(buf);
  view.setUint8(0, MAGIC);
  view.setUint8(1, VER);
  view.setUint8(2, ((qos & 0x03) << 4) | CODEC_JSON);
  view.setUint8(3, cmd);
  view.setUint32(4, body.length, false);
  view.setBigUint64(8, BigInt(seq++), false);
  new Uint8Array(buf, 16).set(body);
  return buf;
}

function decodeFrame(buf) {
  const view = new DataView(buf);
  const extLen = (view.getUint8(1) & 0x0f) * 4;
  const cmd = view.getUint8(3);
  const bodyLen = view.getUint32(4, false);
  const bodyBytes = new Uint8Array(buf, 16 + extLen, bodyLen);
  const body = bodyLen > 0 ? JSON.parse(new TextDecoder().decode(bodyBytes)) : null;
  return { cmd, body };
}

async function sha256Hex(str) {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(str));
  return [...new Uint8Array(hash)].map(b => b.toString(16).padStart(2, "0")).join("");
}

async function hmacHex(secret, message) {
  const key = await crypto.subtle.importKey(
    "raw", new TextEncoder().encode(secret),
    { name: "HMAC", hash: "SHA-256" }, false, ["sign"]
  );
  const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(message));
  return [...new Uint8Array(sig)].map(b => b.toString(16).padStart(2, "0")).join("");
}

async function signedFetch(method, path, bodyObj) {
  const appKey = document.getElementById("app-key").value.trim();
  const secret = document.getElementById("app-secret").value.trim();
  const rawBody = bodyObj ? JSON.stringify(bodyObj) : "";
  const ts = String(Math.floor(Date.now() / 1000));
  const nonce = `${ts}-${Math.random().toString(36).slice(2, 10)}`;
  const bodyHash = await sha256Hex(rawBody);
  const canonical = `${method}\n${path}\n${ts}\n${nonce}\n${bodyHash}`;
  const sig = await hmacHex(secret, canonical);
  const resp = await fetch(path, {
    method,
    headers: {
      "Content-Type": "application/json",
      "X-App-Key": appKey,
      "X-Timestamp": ts,
      "X-Nonce": nonce,
      "X-Signature": sig,
    },
    body: bodyObj ? rawBody : undefined,
  });
  return resp.json();
}

async function refreshOverview() {
  try {
    const resp = await fetch("/healthz");
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
    const data = await resp.json();
    setStatusBadge(true);
    document.getElementById("m-conns").textContent = data.active_connections ?? 0;

    const tbody = document.getElementById("apps-body");
    tbody.replaceChildren();
    const apps = data.apps || [];
    if (apps.length === 0) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 4;
      td.className = "empty-cell";
      td.textContent = "No applications reported.";
      tr.appendChild(td);
      tbody.appendChild(tr);
      return;
    }
    for (const a of apps) {
      const appIdStr = String(a.app_id ?? "");
      if (!firstAppId && appIdStr) firstAppId = appIdStr;
      const tr = document.createElement("tr");
      const cols = [
        { val: appIdStr, mono: true },
        { val: String(a.app_key ?? ""), mono: true },
        { val: String(a.name ?? ""), mono: false },
        { val: String(a.device_count ?? 0), mono: false },
      ];
      for (const col of cols) {
        const td = document.createElement("td");
        if (col.mono) td.className = "mono";
        td.textContent = col.val;
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
    }
  } catch (err) {
    setStatusBadge(false);
  }
}

document.getElementById("btn-connect").addEventListener("click", async () => {
  try {
    const userId = document.getElementById("ws-user").value.trim();
    const deviceId = document.getElementById("ws-device").value.trim();
    await signedFetch("POST", "/v1/devices", { device_id: deviceId, user_id: userId, platform: "web", vendor: "none" });
    const tokRes = await signedFetch("POST", "/v1/auth/token", { user_id: userId, device_id: deviceId });
    if (!tokRes.token) {
      logTo("ws-log", `Token mint failed: ${JSON.stringify(tokRes)}`);
      return;
    }
    const proto = location.protocol === "https:" ? "wss" : "ws";
    if (ws) ws.close();
    ws = new WebSocket(`${proto}://${location.host}/ws`);
    ws.binaryType = "arraybuffer";
    ws.onopen = () => {
      const appId = document.getElementById("app-id").value.trim() || firstAppId;
      logTo("ws-log", "WS opened, sending AUTH_REQ...");
      ws.send(encodeFrame(CMD.AUTH_REQ, {
        app_id: String(appId),
        token: tokRes.token,
        device_id: deviceId,
        platform: "web",
        last_inbox_seq: lastInboxSeq,
      }));
    };
    ws.onmessage = (ev) => {
      const f = decodeFrame(ev.data);
      logTo("ws-log", `RECV cmd=0x${f.cmd.toString(16)} ${JSON.stringify(f.body)}`);
      if (f.cmd === CMD.PUSH && f.body) {
        if (f.body.inbox_seq > lastInboxSeq) lastInboxSeq = f.body.inbox_seq;
        ws.send(encodeFrame(CMD.PUSH_ACK, { msg_ids: [String(f.body.msg_id)], max_inbox_seq: lastInboxSeq }));
        ws.send(encodeFrame(CMD.RECEIPT, { msg_id: String(f.body.msg_id), task_id: String(f.body.task_id), event_type: "displayed", timestamp_ms: Date.now() }));
        refreshOverview();
      }
    };
    ws.onclose = () => logTo("ws-log", "WS closed.");
  } catch (err) {
    logTo("ws-log", `Error: ${err.message}`);
  }
});

document.getElementById("btn-sync").addEventListener("click", () => {
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    logTo("ws-log", "Not connected.");
    return;
  }
  ws.send(encodeFrame(CMD.SYNC_REQ, { last_inbox_seq: lastInboxSeq, limit: 50 }));
});

document.getElementById("btn-send").addEventListener("click", async () => {
  try {
    const targetType = document.getElementById("push-target-type").value;
    const target = document.getElementById("push-target").value.trim();
    const payload = {
      title: document.getElementById("push-title").value,
      body: document.getElementById("push-body").value,
    };
    const body = { target_type: targetType, payload };
    if (targetType === "user") body.user_ids = [target];
    if (targetType === "topic") body.topic = target;
    const res = await signedFetch("POST", "/v1/push", body);
    logTo("api-log", JSON.stringify(res));
    refreshOverview();
  } catch (err) {
    logTo("api-log", `Error: ${err.message}`);
  }
});

initTheme();
refreshOverview();
setInterval(refreshOverview, 3000);
