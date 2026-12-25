(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;

  const MAGIC = 0x9e;
  const VER = 0x10;
  const CODEC_JSON = 1;
  const CMD = {
    AUTH_REQ: 0x01, AUTH_RESP: 0x02, PING: 0x03, PONG: 0x04,
    PUSH: 0x05, PUSH_ACK: 0x06, SYNC_REQ: 0x07, SYNC_RESP: 0x08,
    SUB_REQ: 0x09, SUB_RESP: 0x0a, RECONNECT: 0x0b, KICK: 0x0c,
    REVOKE: 0x0d, RECEIPT: 0x0e, ERROR: 0x0f,
  };
  const PAYLOAD_MAX_BYTES = 4096;
  const DEFAULT_CFG = {
    appKey: "demo_app_key",
    appSecret: "demo_app_secret_change_me_32bytes",
    appId: "",
    wsUser: "user-1",
    wsDevice: "web-console-1",
  };
  const CFG_KEY = "neopush-dev-cfg";
  const SEG_KEY = "neopush-dev-segments";
  const TPL_KEY = "neopush-dev-templates";
  const TOPIC_KEY = "neopush-dev-topics";

  function loadJson(key, fallback) {
    try {
      const raw = localStorage.getItem(key);
      return raw ? JSON.parse(raw) : fallback;
    } catch (_) {
      return fallback;
    }
  }
  function saveJson(key, val) {
    try { localStorage.setItem(key, JSON.stringify(val)); } catch (_) {}
  }

  let ws = null;
  let wsSeq = 1;
  let lastInboxSeq = 0;

  const state = {
    activeView: "overview",
    healthOk: false,
    activeConns: 0,
    cfg: Object.assign({}, DEFAULT_CFG, loadJson(CFG_KEY, {})),

    tasks: [],
    devices: [],
    segments: loadJson(SEG_KEY, [
      { id: "seg_vip", name: "VIP iOS Users", all: ["vip"], any: [], not: ["muted"] },
      { id: "seg_beta", name: "Beta Testers", all: [], any: ["beta", "internal"], not: [] },
    ]),
    topics: loadJson(TOPIC_KEY, ["order-updates", "news", "security-alerts"]),
    templates: loadJson(TPL_KEY, [
      {
        template_code: "order_shipped",
        locale: "en-US",
        title_tpl: "Your order #{{orderId}} has shipped",
        body_tpl: "Tap to track your package and delivery instructions.",
        extra_tpl: { deep_link: "neopush://orders/{{orderId}}" },
      },
      {
        template_code: "security_login",
        locale: "en-US",
        title_tpl: "New sign-in from {{location}}",
        body_tpl: "A new {{device}} accessed your account. Tap if this was not you.",
        extra_tpl: { event: "new_login" },
      },
    ]),
    capturedEvents: [],
    traceMsgId: "",
    traceEvents: [],
    wsState: "disconnected",
    wsLogs: ["Ready. Configure credentials or click Connect /ws."],
    wsTopicDraft: "order-updates",

    overviewChart: "funnel",
    campaignSearch: "",
    campaignStatusFilter: "All",
    audienceTab: "segments",
    deviceSearch: "",
    devicePlatformFilter: "All",
    deviceVendorFilter: "All",
    templateSearch: "",
    receiptsTab: "trace",

    composerTab: "form",
    previewPlatform: "ios",
    previewExpanded: true,
    openSections: { payload: true, target: true, delivery: false, schedule: false },
    composer: {
      bizMsgId: "",
      templateCode: "",
      title: "Your order #4821 has shipped",
      subtitle: "Express Courier · Arriving Tomorrow",
      body: "Tap to view live tracking and delivery instructions for your package.",
      deepLink: "neopush://orders/4821",
      includeImage: false,
      imageUrl: UI.SAMPLE_BANNER_SVG,
      extraRows: [
        { id: "e1", key: "orderId", value: "4821" },
      ],
      targetType: "user",
      userIds: "user-1",
      deviceIds: "web-console-1",
      topic: "order-updates",
      tagAll: "",
      tagAny: "",
      tagNot: "",
      qos: 1,
      ttlSec: 86400,
      collapseKey: "",
      rateLimitQps: 0,
      scheduleMode: "now",
      scheduleAt: "",
      respectTimezone: false,
    },
    quickTest: {
      targetType: "user",
      target: "user-1",
      title: "Hello from NeoPush",
      body: "Delivered over 16B binary WebSocket framing!",
      lastResult: null,
    },
  };

  // ---------- Crypto & Signed API ----------
  async function sha256Hex(str) {
    const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(str));
    return [...new Uint8Array(hash)].map((b) => b.toString(16).padStart(2, "0")).join("");
  }
  async function hmacHex(secret, message) {
    const key = await crypto.subtle.importKey(
      "raw",
      new TextEncoder().encode(secret),
      { name: "HMAC", hash: "SHA-256" },
      false,
      ["sign"]
    );
    const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(message));
    return [...new Uint8Array(sig)].map((b) => b.toString(16).padStart(2, "0")).join("");
  }
  async function signedFetch(method, path, bodyObj) {
    const rawBody = bodyObj !== undefined && bodyObj !== null ? JSON.stringify(bodyObj) : "";
    const ts = String(Math.floor(Date.now() / 1000));
    const nonce = `${ts}-${Math.random().toString(36).slice(2, 10)}`;
    const bodyHash = await sha256Hex(rawBody);
    const canonical = `${method}\n${path}\n${ts}\n${nonce}\n${bodyHash}`;
    const sig = await hmacHex(state.cfg.appSecret, canonical);
    const resp = await fetch(path, {
      method,
      headers: {
        "Content-Type": "application/json",
        "X-App-Key": state.cfg.appKey,
        "X-Timestamp": ts,
        "X-Nonce": nonce,
        "X-Signature": sig,
      },
      body: rawBody || undefined,
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
    return data;
  }

  // ---------- 16B Binary Framing ----------
  function encodeFrame(cmd, payloadObj, qos) {
    const body = payloadObj ? new TextEncoder().encode(JSON.stringify(payloadObj)) : new Uint8Array(0);
    const buf = new ArrayBuffer(16 + body.length);
    const view = new DataView(buf);
    view.setUint8(0, MAGIC);
    view.setUint8(1, VER);
    view.setUint8(2, (((qos || 0) & 0x03) << 4) | CODEC_JSON);
    view.setUint8(3, cmd);
    view.setUint32(4, body.length, false);
    view.setBigUint64(8, BigInt(wsSeq++), false);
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
  function pushWsLog(line) {
    const ts = new Date().toISOString().slice(11, 23);
    state.wsLogs.unshift(`[${ts}] ${line}`);
    if (state.wsLogs.length > 80) state.wsLogs.length = 80;
    const el = document.getElementById("ws-log-box");
    if (el) el.textContent = state.wsLogs.join("\n");
  }

  async function connectWS() {
    try {
      const userId = state.cfg.wsUser.trim();
      const deviceId = state.cfg.wsDevice.trim();
      if (!deviceId) throw new Error("Device ID is required");
      await signedFetch("POST", "/v1/devices", {
        device_id: deviceId,
        user_id: userId,
        platform: "web",
        vendor: "none",
      });
      const tokRes = await signedFetch("POST", "/v1/auth/token", { user_id: userId, device_id: deviceId });
      if (!tokRes.token) throw new Error("Token mint returned empty token");
      if (tokRes.app_id) {
        state.cfg.appId = String(tokRes.app_id);
        saveJson(CFG_KEY, state.cfg);
      }
      const proto = location.protocol === "https:" ? "wss" : "ws";
      if (ws) ws.close();
      state.wsState = "connecting";
      ws = new WebSocket(`${proto}://${location.host}/ws`);
      ws.binaryType = "arraybuffer";
      ws.onopen = () => {
        state.wsState = "online";
        pushWsLog(`WS connected; sending AUTH_REQ (app_id=${state.cfg.appId || "auto"})`);
        ws.send(encodeFrame(CMD.AUTH_REQ, {
          app_id: String(state.cfg.appId || ""),
          token: tokRes.token,
          device_id: deviceId,
          platform: "web",
          last_inbox_seq: lastInboxSeq,
        }));
        renderAll();
      };
      ws.onmessage = (ev) => {
        const f = decodeFrame(ev.data);
        pushWsLog(`RECV cmd=0x${f.cmd.toString(16)} ${JSON.stringify(f.body)}`);
        if (f.cmd === CMD.PUSH && f.body) {
          const msgId = String(f.body.msg_id || "");
          const taskId = String(f.body.task_id || "");
          if (f.body.inbox_seq > lastInboxSeq) lastInboxSeq = f.body.inbox_seq;
          ws.send(encodeFrame(CMD.PUSH_ACK, { msg_ids: [msgId], max_inbox_seq: lastInboxSeq }));
          ws.send(encodeFrame(CMD.RECEIPT, {
            msg_id: msgId,
            task_id: taskId,
            event_type: "displayed",
            timestamp_ms: Date.now(),
          }));
          state.capturedEvents.unshift({
            timestamp: new Date().toISOString(),
            msg_id: msgId,
            task_id: taskId,
            event_type: "delivered+displayed",
            channel: "ws",
            device_id: deviceId,
            payload: f.body,
          });
          if (state.capturedEvents.length > 50) state.capturedEvents.length = 50;
          UI.toast("WS PUSH received", f.body.title || `msg_id=${msgId}`);
          refreshData();
        }
      };
      ws.onclose = () => {
        state.wsState = "disconnected";
        pushWsLog("WS closed.");
        renderAll();
      };
      ws.onerror = () => {
        state.wsState = "error";
        pushWsLog("WS transport error.");
      };
    } catch (err) {
      state.wsState = "error";
      pushWsLog(`Connect failed: ${err.message}`);
      UI.toast("WS connect failed", err.message, "error");
      renderAll();
    }
  }

  function disconnectWS() {
    if (ws) { ws.close(); ws = null; }
    state.wsState = "disconnected";
    renderAll();
  }

  // ---------- Data Loading ----------
  async function refreshHealth() {
    try {
      const resp = await fetch("/healthz");
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      const d = await resp.json();
      state.healthOk = true;
      state.activeConns = Number(d.active_connections || 0);
    } catch (_) {
      state.healthOk = false;
    }
  }

  async function refreshData() {
    await refreshHealth();
    try {
      const [taskRes, devRes] = await Promise.all([
        signedFetch("GET", "/v1/tasks"),
        signedFetch("GET", "/v1/devices"),
      ]);
      state.tasks = taskRes.tasks || [];
      state.devices = devRes.devices || [];
    } catch (_) {
      // Keep existing state if credentials are temporarily invalid.
    }
    if (!isTypingInInput()) renderAll();
  }

  function isTypingInInput() {
    const a = document.activeElement;
    return a && (a.tagName === "INPUT" || a.tagName === "TEXTAREA" || a.tagName === "SELECT");
  }

  function computeFunnelTotals() {
    const totals = { accepted: 0, dispatched: 0, delivered: 0, displayed: 0, clicked: 0, failed: 0, revoked: 0 };
    state.capturedEvents.forEach((ev) => {
      if (ev.event_type === "delivered+displayed") {
        totals.delivered++;
        totals.displayed++;
      } else if (totals[ev.event_type] !== undefined) {
        totals[ev.event_type]++;
      }
    });
    return totals;
  }

  async function loadAggregateFunnel() {
    const totals = { accepted: 0, dispatched: 0, delivered: 0, displayed: 0, clicked: 0, failed: 0, revoked: 0 };
    const sample = state.tasks.slice(0, 12);
    await Promise.all(sample.map(async (t) => {
      try {
        const res = await signedFetch("GET", `/v1/tasks/${encodeURIComponent(t.task_id)}/stats`);
        const f = res.funnel || {};
        Object.keys(totals).forEach((k) => { totals[k] += Number(f[k] || 0); });
      } catch (_) {}
    }));
    state.funnelTotals = totals;
  }

  // ---------- Composer Helpers ----------
  function splitCSV(s) {
    return String(s || "").split(",").map((x) => x.trim()).filter(Boolean);
  }
  function buildPushRequest() {
    const c = state.composer;
    const extra = {};
    c.extraRows.forEach((r) => {
      if (r.key.trim()) extra[r.key.trim()] = r.value;
    });
    const req = {
      target_type: c.targetType,
      payload: {
        title: c.title,
        body: c.body,
      },
      qos: Number(c.qos),
      ttl_sec: Number(c.ttlSec) || 0,
    };
    if (c.bizMsgId.trim()) req.biz_msg_id = c.bizMsgId.trim();
    if (c.templateCode.trim()) req.template_code = c.templateCode.trim();
    if (c.deepLink.trim()) req.payload.deep_link = c.deepLink.trim();
    if (c.includeImage && c.imageUrl.trim() && !c.imageUrl.startsWith("data:")) {
      req.payload.image_url = c.imageUrl.trim();
    }
    if (Object.keys(extra).length) req.payload.extra = extra;
    if (c.collapseKey.trim()) req.collapse_key = c.collapseKey.trim();
    if (Number(c.rateLimitQps) > 0) req.rate_limit_qps = Number(c.rateLimitQps);
    if (c.targetType === "user") req.user_ids = splitCSV(c.userIds);
    else if (c.targetType === "device") req.device_ids = splitCSV(c.deviceIds);
    else if (c.targetType === "topic") req.topic = c.topic.trim();
    else if (c.targetType === "tag") {
      req.tag_filter = {};
      const all = splitCSV(c.tagAll);
      const any = splitCSV(c.tagAny);
      const not = splitCSV(c.tagNot);
      if (all.length) req.tag_filter.all = all;
      if (any.length) req.tag_filter.any = any;
      if (not.length) req.tag_filter.not = not;
    }
    if (c.scheduleMode === "scheduled" && c.scheduleAt) {
      const dt = new Date(c.scheduleAt);
      if (!Number.isNaN(dt.getTime())) req.schedule_at = dt.toISOString();
      req.respect_timezone = Boolean(c.respectTimezone);
    }
    return req;
  }
  function getPayloadBytes() {
    return new TextEncoder().encode(JSON.stringify(buildPushRequest())).length;
  }
  function generateCurlSnippet() {
    const req = buildPushRequest();
    const raw = JSON.stringify(req, null, 2);
    return (
      `# Sign canonical: POST\\n/v1/push\\n<unix_ts>\\n<nonce>\\n<sha256_hex(body)>\n` +
      `curl -X POST ${location.origin}/v1/push \\\n` +
      `  -H "Content-Type: application/json" \\\n` +
      `  -H "X-App-Key: ${state.cfg.appKey}" \\\n` +
      `  -H "X-Timestamp: $(date +%s)" \\\n` +
      `  -H "X-Nonce: $(uuidgen)" \\\n` +
      `  -H "X-Signature: <hmac_sha256_hex>" \\\n` +
      `  -d '${raw}'`
    );
  }
  function matchTagFilter(dev, seg) {
    const tags = Array.isArray(dev.tags) ? dev.tags : [];
    const hasAll = !seg.all.length || seg.all.every((t) => tags.includes(t));
    const hasAny = !seg.any.length || seg.any.some((t) => tags.includes(t));
    const hasNot = !seg.not.length || seg.not.every((t) => !tags.includes(t));
    return hasAll && hasAny && hasNot;
  }

  // ---------- Views ----------
  const NAV_ITEMS = [
    { id: "overview", label: "Overview", icon: "layout-grid" },
    { id: "campaigns", label: "Campaigns", icon: "megaphone", match: ["compose"] },
    { id: "audiences", label: "Audiences", icon: "users" },
    { id: "devices", label: "Devices", icon: "smartphone" },
    { id: "templates", label: "Templates", icon: "layout-template" },
    {
      id: "receipts",
      label: "Receipts & WS",
      icon: "receipt",
      badge: () => (state.wsState === "online" ? "WS" : ""),
      badgeOk: true,
    },
    { id: "settings", label: "Settings", icon: "settings" },
  ];

  function renderOverview() {
    const f = state.funnelTotals || computeFunnelTotals();
    const deliveryRate = f.accepted > 0 ? ((f.delivered / f.accepted) * 100).toFixed(1) : "0.0";
    const clickRate = f.displayed > 0 ? ((f.clicked / f.displayed) * 100).toFixed(1) : "0.0";
    const recent = state.tasks.slice(0, 4);

    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Overview</h1>' +
      '<p class="page-subtitle">Real-time delivery telemetry across WebSocket 16B binary gateway and offline push vendors.</p></div>' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-ov-chart="funnel" data-active="${state.overviewChart === "funnel"}">5-Stage Funnel</button>` +
      `<button type="button" class="shadcn-tab" data-ov-chart="tasks" data-active="${state.overviewChart === "tasks"}">Task Activity</button>` +
      "</div></div>" +
      '<div class="kpi-grid">' +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Delivered (ACK)</div><div class="kpi-value-row"><span class="kpi-value">${fmt(f.delivered)}</span><span class="kpi-chip kpi-chip-emerald">${deliveryRate}%</span></div><p class="kpi-foot">${fmt(f.accepted)} accepted · ${fmt(f.dispatched)} dispatched</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Displayed / Clicked</div><div class="kpi-value-row"><span class="kpi-value">${fmt(f.displayed)}</span><span class="kpi-chip kpi-chip-blue">${clickRate}% CTR</span></div><p class="kpi-foot">${fmt(f.clicked)} clicks reported</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Failed / Revoked</div><div class="kpi-value-row"><span class="kpi-value">${fmt(f.failed)}</span><span class="kpi-chip ${f.failed > 0 ? "kpi-chip-red" : ""}">${fmt(f.revoked)} revoked</span></div><p class="kpi-foot">Terminal exception states</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Active Devices / WS</div><div class="kpi-value-row"><span class="kpi-value">${fmt(state.devices.length)}</span><span class="kpi-chip kpi-chip-emerald">${fmt(state.activeConns)} ws</span></div><p class="kpi-foot">${fmt(state.tasks.length)} recent task(s)</p></div>` +
      "</div>" +
      '<div class="overview-grid">' +
      '<div class="shadcn-card card-pad">' +
      '<div class="card-head"><div>' +
      `<h2 class="card-title">${state.overviewChart === "funnel" ? "Delivery Conversion Funnel" : "Recent Tasks by QoS & Volume"}</h2>` +
      '<p class="card-sub">Aggregated from /v1/tasks/{task_id}/stats</p></div>' +
      `<button type="button" id="btn-refresh-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button></div>` +
      '<div class="chart-wrap"><canvas id="overview-chart" class="chart-canvas"></canvas></div>' +
      "</div>" +
      '<div class="shadcn-card card-pad flex-col-between">' +
      '<div><div class="card-head"><h2 class="card-title">Recent Push Tasks</h2>' +
      '<button type="button" class="shadcn-btn-ghost btn-xs" data-jump="campaigns">View all</button></div>' +
      '<div class="stack-sm">' +
      (recent.length
        ? recent.map((t) => {
            const p = UI.parseJSONSafe(t.payload, {});
            return (
              '<div class="issue-item">' +
              `<div class="row-between"><span class="font-medium truncate">${esc(p.title || t.template_code || "Task")}</span>${UI.statusBadge(t.status)}</div>` +
              `<div class="row-between text-11 text-muted mono"><span>#${esc(t.task_id)}</span><span>${esc(t.target_type)} · QoS ${esc(t.qos)}</span></div>` +
              "</div>"
            );
          }).join("")
        : '<div class="issue-item text-muted">No tasks yet. Send a test push or compose a campaign.</div>') +
      "</div></div>" +
      `<button type="button" class="shadcn-btn-primary w-full" data-jump="compose">${icon("plus", "ui-icon-xs")}Compose New Push</button>` +
      "</div></div>"
    );
  }

  function renderCampaigns() {
    const q = state.campaignSearch.toLowerCase();
    const filtered = state.tasks.filter((t) => {
      const label = UI.taskStatusLabel(t.status);
      const matchSt = state.campaignStatusFilter === "All" || label === state.campaignStatusFilter;
      const p = UI.parseJSONSafe(t.payload, {});
      const matchQ = !q || String(t.task_id).includes(q) || String(t.target_type).toLowerCase().includes(q) || String(p.title || "").toLowerCase().includes(q);
      return matchSt && matchQ;
    });
    const tabs = ["All", "Completed", "Pending", "Running", "Cancelled", "Failed"];
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Campaigns</h1><p class="page-subtitle">Real push tasks from <code>GET /v1/tasks</code> with funnel inspection and cancellation.</p></div>' +
      '<div class="page-actions">' +
      `<button type="button" id="btn-refresh-tasks" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button>` +
      `<button type="button" class="shadcn-btn-primary btn-xs" data-jump="compose">${icon("plus", "ui-icon-xs")}New Campaign</button>` +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-cmp-search" class="shadcn-input input-max-xs" value="${esc(state.campaignSearch)}" placeholder="Search task ID, title, target..." />` +
      '<div class="shadcn-tabs-list">' +
      tabs.map((st) => `<button type="button" class="shadcn-tab" data-cmp-filter="${st}" data-active="${state.campaignStatusFilter === st}">${st}</button>`).join("") +
      "</div></div>" +
      '<div class="table-wrap"><table><thead><tr>' +
      "<th>Task</th><th>Target</th><th>QoS</th><th>Status</th><th>Created</th><th class=\"text-right\">Actions</th>" +
      "</tr></thead><tbody>" +
      (filtered.length
        ? filtered.map((t) => {
            const p = UI.parseJSONSafe(t.payload, {});
            const stLabel = UI.taskStatusLabel(t.status);
            return (
              "<tr>" +
              `<td><div class="font-medium">${esc(p.title || t.template_code || "Push Task")}</div><div class="mono text-11 text-muted">${esc(t.task_id)}</div></td>` +
              `<td class="mono text-11 text-muted">${esc(t.target_type)}</td>` +
              `<td><span class="badge badge-outline">QoS ${esc(t.qos)}</span></td>` +
              `<td>${UI.statusBadge(t.status)}</td>` +
              `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(t.created_at))}</td>` +
              '<td class="text-right whitespace-nowrap">' +
              `<button type="button" class="shadcn-btn-ghost btn-xs" data-inspect-task="${esc(t.task_id)}">Inspect</button>` +
              `<button type="button" class="shadcn-btn-ghost btn-xs" data-dup-task="${esc(t.task_id)}">Duplicate</button>` +
              (stLabel === "Pending" ? `<button type="button" class="shadcn-btn-danger btn-xs" data-cancel-task="${esc(t.task_id)}">Cancel</button>` : "") +
              "</td></tr>"
            );
          }).join("")
        : '<tr><td colspan="6" class="td-empty">No push tasks found.</td></tr>') +
      "</tbody></table></div></div>"
    );
  }

  function renderAudiences() {
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Audiences</h1><p class="page-subtitle">Build structured TagFilter segments (<code>all / any / not</code>) and manage user topic subscriptions.</p></div>' +
      '<div class="page-actions">' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-aud-tab="segments" data-active="${state.audienceTab === "segments"}">Tag Segments (${state.segments.length})</button>` +
      `<button type="button" class="shadcn-tab" data-aud-tab="topics" data-active="${state.audienceTab === "topics"}">Topics (${state.topics.length})</button>` +
      "</div>" +
      `<button type="button" id="btn-new-aud" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${state.audienceTab === "segments" ? "New Segment" : "Subscribe User"}</button>` +
      "</div></div>" +
      (state.audienceTab === "segments"
        ? '<div class="card-grid-3">' +
          state.segments.map((seg) => {
            const count = state.devices.filter((d) => matchTagFilter(d, seg)).length;
            const expr = JSON.stringify({ all: seg.all, any: seg.any, not: seg.not });
            return (
              '<div class="shadcn-card card-pad flex-col-between">' +
              '<div class="stack-sm">' +
              `<div class="row-start-between"><div class="text-sm font-semibold">${esc(seg.name)}</div><button type="button" class="shadcn-btn-danger btn-xs" data-del-seg="${esc(seg.id)}" title="Delete">${icon("trash-2", "ui-icon-xs")}</button></div>` +
              `<div class="inset-box mono text-11 text-muted break-all">${esc(expr)}</div>` +
              "</div>" +
              '<div class="row-between border-top">' +
              `<div><div class="kpi-value">${fmt(count)}</div><div class="text-11 text-muted">Matching loaded devices</div></div>` +
              `<button type="button" class="shadcn-btn-outline btn-xs" data-target-seg="${esc(seg.id)}">Target</button>` +
              "</div></div>"
            );
          }).join("") +
          "</div>"
        : '<div class="shadcn-card">' +
          '<div class="table-wrap"><table><thead><tr>' +
          "<th>Topic</th><th>Management</th><th class=\"text-right\">Actions</th>" +
          "</tr></thead><tbody>" +
          state.topics.map((tp) => (
            "<tr>" +
            `<td class="mono font-medium">${esc(tp)}</td>` +
            '<td class="text-muted">Subscribed via <code>POST /v1/topics/subscribe</code></td>' +
            '<td class="text-right whitespace-nowrap">' +
            `<button type="button" class="shadcn-btn-outline btn-xs" data-send-topic="${esc(tp)}">Send Push</button>` +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-unsub-topic="${esc(tp)}">Unsubscribe User</button>` +
            "</td></tr>"
          )).join("") +
          "</tbody></table></div></div>")
    );
  }

  function renderDevices() {
    const q = state.deviceSearch.toLowerCase();
    const filtered = state.devices.filter((d) => {
      const mQ = !q || d.device_id.toLowerCase().includes(q) || (d.user_id || "").toLowerCase().includes(q) || (d.push_token || "").toLowerCase().includes(q);
      const mP = state.devicePlatformFilter === "All" || d.platform === state.devicePlatformFilter;
      const mV = state.deviceVendorFilter === "All" || d.vendor === state.deviceVendorFilter;
      return mQ && mP && mV;
    });
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Devices</h1><p class="page-subtitle">Registered endpoints from <code>GET /v1/devices</code> with tag management and quick targeting.</p></div>' +
      '<div class="page-actions">' +
      `<button type="button" id="btn-refresh-devs" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button>` +
      `<button type="button" id="btn-reg-dev" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}Register Device</button>` +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-dev-search" class="shadcn-input input-max-xs mono" value="${esc(state.deviceSearch)}" placeholder="Search device, user, token..." />` +
      '<div class="row">' +
      '<select id="sel-dev-plat" class="shadcn-select shadcn-select-auto">' +
      ["All", "ios", "android", "web"].map((p) => `<option value="${p}" ${state.devicePlatformFilter === p ? "selected" : ""}>${p === "All" ? "All Platforms" : p}</option>`).join("") +
      "</select>" +
      '<select id="sel-dev-vendor" class="shadcn-select shadcn-select-auto">' +
      ["All", "none", "apns", "fcm", "webpush", "hms", "xiaomi"].map((v) => `<option value="${v}" ${state.deviceVendorFilter === v ? "selected" : ""}>${v === "All" ? "All Vendors" : v}</option>`).join("") +
      "</select></div></div>" +
      '<div class="table-wrap"><table><thead><tr>' +
      "<th>Device / User</th><th>Platform &amp; Vendor</th><th>Tags</th><th>Status</th><th>Last Active</th><th class=\"text-right\">Actions</th>" +
      "</tr></thead><tbody>" +
      (filtered.length
        ? filtered.map((d) => (
            "<tr>" +
            `<td><div class="mono font-medium">${esc(d.device_id)}</div><div class="text-11 text-muted">${esc(d.user_id || "anonymous")}</div></td>` +
            `<td><div>${esc(d.platform)} · <span class="mono text-11">${esc(d.vendor || "none")}</span></div><div class="mono text-11 text-muted truncate max-cell-tok">${esc(d.push_token || "WS-only")}</div></td>` +
            `<td><div class="row-wrap">${(d.tags || []).length ? d.tags.map((t) => `<span class="badge badge-outline">${esc(t)}</span>`).join("") : '<span class="text-muted">—</span>'}</div></td>` +
            `<td>${UI.statusBadge(d.status === 1 ? "Active" : "Disabled")}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(d.last_active_at))}</td>` +
            '<td class="text-right whitespace-nowrap">' +
            `<button type="button" class="shadcn-btn-outline btn-xs" data-test-dev="${esc(d.device_id)}">Test</button>` +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-tags-dev="${esc(d.device_id)}">Tags</button>` +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-copy-dev="${esc(d.device_id)}" title="Copy ID">${icon("copy", "ui-icon-xs")}</button>` +
            `<button type="button" class="shadcn-btn-danger btn-xs" data-del-dev="${esc(d.device_id)}" title="Delete">${icon("trash-2", "ui-icon-xs")}</button>` +
            "</td></tr>"
          )).join("")
        : '<tr><td colspan="6" class="td-empty">No devices registered.</td></tr>') +
      "</tbody></table></div></div>"
    );
  }

  function renderTemplates() {
    const q = state.templateSearch.toLowerCase();
    const filtered = state.templates.filter((t) =>
      !q || t.template_code.toLowerCase().includes(q) || (t.title_tpl || "").toLowerCase().includes(q)
    );
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Templates</h1><p class="page-subtitle">Localized message templates synced to <code>POST /v1/templates</code>.</p></div>' +
      `<button type="button" id="btn-new-tpl" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}New Template</button>` +
      "</div>" +
      `<div class="mb-4"><input id="inp-tpl-search" class="shadcn-input input-max-sm" value="${esc(state.templateSearch)}" placeholder="Search template code or title..." /></div>` +
      '<div class="card-grid-2">' +
      filtered.map((t) => (
        '<div class="shadcn-card card-pad flex-col-between">' +
        '<div class="stack-sm">' +
        `<div class="row-start-between"><div><div class="mono text-sm font-semibold">${esc(t.template_code)}</div><div class="text-11 text-muted">locale: ${esc(t.locale || "en-US")}</div></div><span class="badge badge-outline">v${esc(t.version || 1)}</span></div>` +
        `<div class="inset-box"><div class="text-xs font-semibold">${esc(t.title_tpl)}</div><div class="text-xs text-muted mt-1">${esc(t.body_tpl)}</div></div>` +
        "</div>" +
        '<div class="row-between border-top">' +
        `<button type="button" class="shadcn-btn-danger btn-xs" data-del-tpl="${esc(t.template_code)}">Remove</button>` +
        `<button type="button" class="shadcn-btn-primary btn-xs" data-use-tpl="${esc(t.template_code)}">Use in Composer</button>` +
        "</div></div>"
      )).join("") +
      "</div>"
    );
  }

  function renderReceiptsAndWS() {
    const wsBadge = state.wsState === "online" ? UI.statusBadge("Online") : UI.statusBadge("Disconnected");
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Receipts &amp; Live WS</h1><p class="page-subtitle">Trace message lifecycle events, send receipts/revokes, and test 16-byte binary WebSocket framing.</p></div>' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-rcpt-tab="trace" data-active="${state.receiptsTab === "trace"}">Message Trace &amp; Receipts</button>` +
      `<button type="button" class="shadcn-tab" data-rcpt-tab="ws" data-active="${state.receiptsTab === "ws"}">Live WebSocket 16B</button>` +
      "</div></div>" +
      (state.receiptsTab === "trace"
        ? '<div class="stack-lg">' +
          '<div class="shadcn-card card-pad">' +
          '<div class="card-head"><h2 class="card-title">Lookup Message Trace</h2><span class="text-xs text-muted mono">GET /v1/messages/{msg_id}/trace</span></div>' +
          '<div class="row-wrap">' +
          `<input id="inp-trace-id" class="shadcn-input mono input-max-sm" value="${esc(state.traceMsgId)}" placeholder="64-bit msg_id" />` +
          `<button type="button" id="btn-trace-go" class="shadcn-btn-primary btn-xs">Trace</button>` +
          `<button type="button" id="btn-report-displayed" class="shadcn-btn-outline btn-xs">Report Displayed</button>` +
          `<button type="button" id="btn-report-clicked" class="shadcn-btn-outline btn-xs">Report Clicked</button>` +
          `<button type="button" id="btn-revoke-msg" class="shadcn-btn-danger btn-xs">Revoke Message</button>` +
          "</div>" +
          (state.traceEvents.length
            ? '<div class="table-wrap mt-4"><table><thead><tr><th>Event</th><th>Channel</th><th>Device</th><th>Latency</th><th>Time</th><th class="text-right">JSON</th></tr></thead><tbody>' +
              state.traceEvents.map((ev, i) => (
                "<tr>" +
                `<td>${UI.statusBadge(ev.event_type)}</td>` +
                `<td class="mono text-11">${esc(ev.channel || "—")}</td>` +
                `<td class="mono text-11">${esc(ev.device_id || "—")}</td>` +
                `<td class="mono text-11">${esc(ev.latency_ms ? ev.latency_ms + "ms" : "—")}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(ev.created_at))}</td>` +
                `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-trace-json="${i}">JSON</button></td></tr>`
              )).join("") +
              "</tbody></table></div>"
            : '<p class="text-xs text-muted mt-3">Enter a msg_id from a delivery receipt or WS frame to inspect chronological funnel events.</p>') +
          "</div>" +
          '<div class="shadcn-card">' +
          '<div class="table-toolbar"><span class="text-sm font-semibold">Captured Live WS Receipts</span>' +
          `<button type="button" id="btn-clear-captured" class="shadcn-btn-ghost btn-xs">Clear</button></div>` +
          '<div class="table-wrap"><table><thead><tr><th>Msg ID</th><th>Task ID</th><th>Event</th><th>Device</th><th>Time</th><th class="text-right">Inspect</th></tr></thead><tbody>' +
          (state.capturedEvents.length
            ? state.capturedEvents.map((ev, i) => (
                "<tr>" +
                `<td class="mono text-11">${esc(ev.msg_id)}</td>` +
                `<td class="mono text-11">${esc(ev.task_id)}</td>` +
                `<td>${UI.statusBadge("delivered")}</td>` +
                `<td class="mono text-11">${esc(ev.device_id)}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(ev.timestamp))}</td>` +
                `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-cap-json="${i}">JSON</button></td></tr>`
              )).join("")
            : '<tr><td colspan="6" class="td-empty">No live WebSocket frames captured yet.</td></tr>') +
          "</tbody></table></div></div></div>"
        : '<div class="card-grid-2">' +
          '<div class="shadcn-card card-pad stack-md">' +
          `<div class="row-between"><h2 class="card-title">Binary WebSocket Client</h2>${wsBadge}</div>` +
          '<p class="card-sub">Connects to <code>/ws</code> with 16-byte header, auto-registers device, mints JWT, and ACKs incoming QoS 1 pushes.</p>' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">User ID</label><input id="ws-user-inp" class="shadcn-input mono" value="${esc(state.cfg.wsUser)}" /></div>` +
          `<div><label class="field-label">Device ID</label><input id="ws-dev-inp" class="shadcn-input mono" value="${esc(state.cfg.wsDevice)}" /></div>` +
          "</div>" +
          `<div class="row-wrap">` +
          `<button type="button" id="btn-ws-connect" class="shadcn-btn-primary btn-xs">${state.wsState === "online" ? "Reconnect /ws" : "Connect /ws"}</button>` +
          `<button type="button" id="btn-ws-disconnect" class="shadcn-btn-outline btn-xs" ${state.wsState !== "online" ? "disabled" : ""}>Disconnect</button>` +
          `<button type="button" id="btn-ws-sync" class="shadcn-btn-outline btn-xs">Send SYNC_REQ</button>` +
          "</div>" +
          '<div class="border-top stack-sm">' +
          '<label class="field-label">Subscribe Topic (SUB_REQ)</label>' +
          `<div class="row"><input id="ws-topic-inp" class="shadcn-input mono" value="${esc(state.wsTopicDraft)}" /><button type="button" id="btn-ws-sub" class="shadcn-btn-outline btn-xs">Subscribe</button></div>` +
          "</div></div>" +
          '<div class="shadcn-card card-pad stack-sm">' +
          `<div class="row-between"><h2 class="card-title">Frame Log</h2><span class="mono text-11 text-muted">last_inbox_seq: ${lastInboxSeq}</span></div>` +
          `<pre id="ws-log-box" class="code-block log-box">${esc(state.wsLogs.join("\n"))}</pre>` +
          "</div></div>")
    );
  }

  function renderSettings() {
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Settings &amp; Credentials</h1><p class="page-subtitle">Configure local HMAC-SHA256 API credentials for the Dev Console. Stored only in browser <code>localStorage</code>.</p></div>' +
      '<a class="shadcn-btn-outline btn-xs" href="/portal/">' + icon("external-link", "ui-icon-xs") + "Open Tenant Portal</a>" +
      "</div>" +
      '<div class="card-grid-2">' +
      '<div class="shadcn-card card-pad stack-md">' +
      '<h2 class="card-title">S2S HMAC Credentials</h2>' +
      `<div><label class="field-label">App Key</label><input id="cfg-key" class="shadcn-input mono" value="${esc(state.cfg.appKey)}" /></div>` +
      `<div><label class="field-label">App Secret</label><input id="cfg-secret" type="password" class="shadcn-input mono" value="${esc(state.cfg.appSecret)}" /></div>` +
      `<div><label class="field-label">App ID (auto-filled on WS connect)</label><input id="cfg-appid" class="shadcn-input mono" value="${esc(state.cfg.appId)}" placeholder="Auto-discovered from /v1/auth/token" /></div>` +
      '<div class="row-wrap">' +
      '<button type="button" id="btn-cfg-save" class="shadcn-btn-primary btn-xs">Save &amp; Verify</button>' +
      '<button type="button" id="btn-cfg-reset" class="shadcn-btn-outline btn-xs">Reset Dev Defaults</button>' +
      "</div></div>" +
      '<div class="shadcn-card card-pad stack-md">' +
      '<h2 class="card-title">Default WebSocket Client</h2>' +
      `<div><label class="field-label">User ID</label><input id="cfg-ws-user" class="shadcn-input mono" value="${esc(state.cfg.wsUser)}" /></div>` +
      `<div><label class="field-label">Device ID</label><input id="cfg-ws-dev" class="shadcn-input mono" value="${esc(state.cfg.wsDevice)}" /></div>` +
      '<div class="inset-box text-xs text-muted">For multi-tenant production management, OIDC SSO, and encrypted vendor keys (.p8 / FCM v1 / VAPID / HMS / Xiaomi), open the <strong>Tenant Portal</strong> or internal <strong>Admin Dashboard</strong>.</div>' +
      "</div></div>"
    );
  }

  function renderCompose() {
    const c = state.composer;
    const bytes = getPayloadBytes();
    const over = bytes > PAYLOAD_MAX_BYTES;
    const acc = (key, num, title, sub) => (
      `<button type="button" class="accordion-trigger" data-acc="${key}">` +
      `<div class="row min-w-0"><span class="accordion-step">${num}</span>` +
      `<div class="min-w-0"><div class="text-sm font-medium">${title}</div><div class="text-xs text-muted truncate">${esc(sub)}</div></div></div>` +
      icon(state.openSections[key] ? "chevron-up" : "chevron-down", "ui-icon-sm") +
      "</button>"
    );
    const targetSummary =
      c.targetType === "user" ? `Users: ${c.userIds || "—"}` :
      c.targetType === "device" ? `Devices: ${c.deviceIds || "—"}` :
      c.targetType === "topic" ? `Topic: ${c.topic || "—"}` :
      c.targetType === "tag" ? `TagFilter (${c.tagAll || c.tagAny || c.tagNot || "all"})` :
      "Broadcast (all active devices)";

    const formHtml =
      '<div class="stack-lg">' +
      '<div class="shadcn-card">' +
      acc("payload", "1", "Message & Payload", c.title || c.templateCode || "Untitled") +
      (state.openSections.payload
        ? '<div class="accordion-body">' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">Title</label><input id="c-title" class="shadcn-input" value="${esc(c.title)}" /></div>` +
          `<div><label class="field-label">Subtitle (iOS preview)</label><input id="c-subtitle" class="shadcn-input" value="${esc(c.subtitle)}" /></div>` +
          "</div>" +
          `<div><label class="field-label">Body</label><textarea id="c-body" class="shadcn-textarea" rows="2">${esc(c.body)}</textarea></div>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">Deep Link</label><input id="c-deeplink" class="shadcn-input mono" value="${esc(c.deepLink)}" /></div>` +
          `<div><label class="field-label">Template Code (optional)</label><input id="c-tplcode" class="shadcn-input mono" value="${esc(c.templateCode)}" /></div>` +
          "</div>" +
          `<label class="shadcn-checkbox-row"><input id="c-chk-img" type="checkbox" ${c.includeImage ? "checked" : ""} /> Attach rich image preview</label>` +
          '<div><div class="row-between mb-1"><span class="field-label">Custom Extra Data</span><button type="button" id="btn-add-extra" class="shadcn-btn-ghost btn-xs">+ Add</button></div>' +
          '<div class="stack-sm">' +
          c.extraRows.map((r) => (
            '<div class="kv-row">' +
            `<input class="shadcn-input mono" data-ekey="${esc(r.id)}" value="${esc(r.key)}" placeholder="key" />` +
            `<input class="shadcn-input mono" data-eval="${esc(r.id)}" value="${esc(r.value)}" placeholder="value" />` +
            `<button type="button" class="shadcn-btn-ghost btn-icon" data-edel="${esc(r.id)}">${icon("trash-2", "ui-icon-xs")}</button>` +
            "</div>"
          )).join("") +
          "</div></div></div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("target", "2", "Target Audience", targetSummary) +
      (state.openSections.target
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list tabs-grid-5">' +
          ["user", "device", "topic", "tag", "broadcast"].map((tt) => (
            `<button type="button" class="shadcn-tab" data-t-type="${tt}" data-active="${c.targetType === tt}">${tt}</button>`
          )).join("") +
          "</div>" +
          (c.targetType === "user"
            ? `<div><label class="field-label">User IDs (comma-separated)</label><input id="c-users" class="shadcn-input mono" value="${esc(c.userIds)}" placeholder="user-1, user-2" /></div>`
            : c.targetType === "device"
            ? `<div><label class="field-label">Device IDs (comma-separated)</label><input id="c-devices" class="shadcn-input mono" value="${esc(c.deviceIds)}" placeholder="dev-1, dev-2" /></div>`
            : c.targetType === "topic"
            ? `<div><label class="field-label">Topic</label><input id="c-topic" class="shadcn-input mono" value="${esc(c.topic)}" placeholder="order-updates" /></div>`
            : c.targetType === "tag"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label">ALL (AND)</label><input id="c-tag-all" class="shadcn-input mono" value="${esc(c.tagAll)}" placeholder="vip, pro" /></div>` +
              `<div><label class="field-label">ANY (OR)</label><input id="c-tag-any" class="shadcn-input mono" value="${esc(c.tagAny)}" placeholder="beta, ios" /></div>` +
              `<div><label class="field-label">NOT</label><input id="c-tag-not" class="shadcn-input mono" value="${esc(c.tagNot)}" placeholder="muted" /></div>` +
              "</div>"
            : '<div class="inset-box text-xs text-muted">Broadcast defaults to QoS 0 to protect against write amplification.</div>') +
          "</div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("delivery", "3", "Delivery & QoS", `QoS ${c.qos} · TTL ${c.ttlSec}s · Collapse: ${c.collapseKey || "none"}`) +
      (state.openSections.delivery
        ? '<div class="accordion-body"><div class="form-grid-2">' +
          `<div><label class="field-label">QoS Level</label><select id="c-qos" class="shadcn-select"><option value="1" ${Number(c.qos) === 1 ? "selected" : ""}>QoS 1 (at-least-once)</option><option value="0" ${Number(c.qos) === 0 ? "selected" : ""}>QoS 0 (best-effort)</option></select></div>` +
          `<div><label class="field-label">TTL (seconds)</label><input id="c-ttl" type="number" min="0" max="2419200" class="shadcn-input mono" value="${esc(c.ttlSec)}" /></div>` +
          `<div><label class="field-label">Collapse Key</label><input id="c-collapse" class="shadcn-input mono" value="${esc(c.collapseKey)}" /></div>` +
          `<div><label class="field-label">Rate Limit QPS</label><input id="c-qps" type="number" min="0" class="shadcn-input mono" value="${esc(c.rateLimitQps)}" /></div>` +
          `<div><label class="field-label">Biz Msg ID (idempotency)</label><input id="c-bizid" class="shadcn-input mono" value="${esc(c.bizMsgId)}" /></div>` +
          "</div></div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("schedule", "4", "Scheduling", c.scheduleMode === "now" ? "Send immediately" : `Scheduled: ${c.scheduleAt || "pick time"}`) +
      (state.openSections.schedule
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list">' +
          `<button type="button" class="shadcn-tab" data-sched="now" data-active="${c.scheduleMode === "now"}">Send Now</button>` +
          `<button type="button" class="shadcn-tab" data-sched="scheduled" data-active="${c.scheduleMode === "scheduled"}">Scheduled</button>` +
          "</div>" +
          (c.scheduleMode === "scheduled"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label">Fire At (local time)</label><input id="c-sched-at" type="datetime-local" class="shadcn-input mono" value="${esc(c.scheduleAt)}" /></div>` +
              `<label class="shadcn-checkbox-row"><input id="c-respect-tz" type="checkbox" ${c.respectTimezone ? "checked" : ""} /> Respect device timezone</label>` +
              "</div>"
            : "") +
          "</div>"
        : "") +
      "</div></div>";

    const jsonHtml =
      '<div class="shadcn-card card-pad stack-md">' +
      '<div class="row-between"><span class="text-sm font-medium">Raw PushRequest JSON</span><button type="button" id="btn-copy-json" class="shadcn-btn-outline btn-xs">Copy</button></div>' +
      `<textarea id="raw-json-ed" class="shadcn-textarea shadcn-textarea-code" rows="16">${esc(JSON.stringify(buildPushRequest(), null, 2))}</textarea>` +
      '<div class="row-between"><span class="text-xs text-muted">Syncs payload, target, and delivery settings</span><button type="button" id="btn-apply-json" class="shadcn-btn-primary btn-xs">Apply to Form</button></div>' +
      "</div>";

    const curlHtml =
      '<div class="shadcn-card card-pad stack-md">' +
      '<div class="row-between"><span class="text-sm font-medium">cURL / HMAC-SHA256</span><button type="button" id="btn-copy-curl" class="shadcn-btn-outline btn-xs">Copy</button></div>' +
      `<pre class="code-block">${esc(generateCurlSnippet())}</pre>` +
      "</div>";

    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Compose Push</h1><p class="page-subtitle">Visual Form ↔ Raw JSON ↔ cURL composer with live device preview.</p></div>' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-comp-tab="form" data-active="${state.composerTab === "form"}">Visual Form</button>` +
      `<button type="button" class="shadcn-tab" data-comp-tab="json" data-active="${state.composerTab === "json"}">Raw JSON</button>` +
      `<button type="button" class="shadcn-tab" data-comp-tab="curl" data-active="${state.composerTab === "curl"}">cURL / HMAC</button>` +
      "</div></div>" +
      '<div class="compose-grid">' +
      '<div class="stack-lg">' +
      (state.composerTab === "form" ? formHtml : state.composerTab === "json" ? jsonHtml : curlHtml) +
      '<div class="shadcn-card compose-footer">' +
      `<div class="row"><span class="mono text-xs tabular-nums ${over ? "text-red font-semibold" : "text-muted"}">${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B</span>` +
      `<progress class="byte-meter ${over ? "over" : ""}" value="${Math.min(bytes, PAYLOAD_MAX_BYTES)}" max="${PAYLOAD_MAX_BYTES}"></progress></div>` +
      '<div class="row">' +
      '<button type="button" class="shadcn-btn-outline btn-xs" data-jump="campaigns">Cancel</button>' +
      `<button type="button" id="btn-review-push" class="shadcn-btn-primary btn-xs" ${over ? "disabled" : ""}>Review &amp; Publish</button>` +
      "</div></div></div>" +
      '<div class="compose-right stack-lg" id="compose-right-pane">' +
      renderPreviewAndQuickSend() +
      "</div></div>"
    );
  }

  function renderPreviewAndQuickSend() {
    const c = state.composer;
    return (
      UI.renderDevicePreview({
        title: c.title,
        subtitle: c.subtitle,
        body: c.body,
        deepLink: c.deepLink,
        imageUrl: c.imageUrl,
        includeImage: c.includeImage,
        badge: 1,
        platform: state.previewPlatform,
        expanded: state.previewExpanded,
      }) +
      '<div class="shadcn-card card-pad stack-sm">' +
      `<div class="row-between"><span class="text-sm font-medium">Live WebSocket &amp; Quick Test</span>${UI.statusBadge(state.wsState === "online" ? "Online" : "Disconnected")}</div>` +
      `<p class="text-xs text-muted">Active connections: <strong class="mono">${fmt(state.activeConns)}</strong> · last_inbox_seq: <strong class="mono">${lastInboxSeq}</strong></p>` +
      '<div class="row">' +
      `<button type="button" id="btn-side-ws" class="shadcn-btn-outline btn-xs">${state.wsState === "online" ? "Open WS Log" : "Connect /ws"}</button>` +
      '<button type="button" id="btn-side-test" class="shadcn-btn-primary btn-xs">Quick Test Push</button>' +
      "</div></div>"
    );
  }

  // ---------- Modals ----------
  function openQuickTestModal(prefillTarget, prefillType) {
    if (prefillTarget) state.quickTest.target = prefillTarget;
    if (prefillType) state.quickTest.targetType = prefillType;
    UI.openModal({
      title: "Quick Test Push",
      bodyHtml:
        '<div class="form-grid-2">' +
        `<div><label class="field-label">Target Type</label><select id="qt-type" class="shadcn-select"><option value="user" ${state.quickTest.targetType === "user" ? "selected" : ""}>user (QoS 1)</option><option value="device" ${state.quickTest.targetType === "device" ? "selected" : ""}>device (QoS 1)</option><option value="topic" ${state.quickTest.targetType === "topic" ? "selected" : ""}>topic (QoS 0)</option><option value="broadcast" ${state.quickTest.targetType === "broadcast" ? "selected" : ""}>broadcast (QoS 0)</option></select></div>` +
        `<div><label class="field-label">Target ID / Topic</label><input id="qt-target" class="shadcn-input mono" value="${esc(state.quickTest.target)}" /></div>` +
        "</div>" +
        `<div><label class="field-label">Title</label><input id="qt-title" class="shadcn-input" value="${esc(state.quickTest.title)}" /></div>` +
        `<div><label class="field-label">Body</label><input id="qt-body" class="shadcn-input" value="${esc(state.quickTest.body)}" /></div>` +
        (state.quickTest.lastResult ? `<pre class="code-block code-block-soft">${esc(JSON.stringify(state.quickTest.lastResult, null, 2))}</pre>` : ""),
      footerHtml:
        '<button type="button" id="qt-cancel" class="shadcn-btn-outline btn-xs">Close</button>' +
        '<button type="button" id="qt-send" class="shadcn-btn-primary btn-xs">Send Test</button>',
      onMount: () => {
        document.getElementById("qt-cancel").addEventListener("click", UI.closeModal);
        document.getElementById("qt-send").addEventListener("click", async () => {
          const tt = document.getElementById("qt-type").value;
          const tg = document.getElementById("qt-target").value.trim();
          const title = document.getElementById("qt-title").value;
          const body = document.getElementById("qt-body").value;
          state.quickTest = { targetType: tt, target: tg, title, body, lastResult: null };
          const req = { target_type: tt, payload: { title, body } };
          if (tt === "user") req.user_ids = [tg];
          if (tt === "device") req.device_ids = [tg];
          if (tt === "topic") req.topic = tg;
          try {
            const res = await signedFetch("POST", "/v1/push", req);
            state.quickTest.lastResult = res;
            UI.closeModal();
            UI.toast("Test push accepted", `task_id=${res.task_id} online=${res.online_sent} offline=${res.offline_sent}`);
            await refreshData();
          } catch (err) {
            UI.toast("Test push failed", err.message, "error");
          }
        });
      },
    });
  }

  // ---------- Event Binding ----------
  function bindView() {
    document.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => { state.activeView = b.getAttribute("data-jump"); renderAll(); })
    );

    if (state.activeView === "overview") {
      document.querySelectorAll("[data-ov-chart]").forEach((b) =>
        b.addEventListener("click", () => { state.overviewChart = b.getAttribute("data-ov-chart"); renderAll(); })
      );
      const rf = document.getElementById("btn-refresh-ov");
      if (rf) rf.addEventListener("click", async () => { await refreshData(); await loadAggregateFunnel(); renderAll(); });
      drawOverviewChart();
    }

    if (state.activeView === "campaigns") {
      const s = document.getElementById("inp-cmp-search");
      if (s) s.addEventListener("input", (e) => { state.campaignSearch = e.target.value; renderAll(); restoreFocus("inp-cmp-search", e.target.value.length); });
      document.querySelectorAll("[data-cmp-filter]").forEach((b) =>
        b.addEventListener("click", () => { state.campaignStatusFilter = b.getAttribute("data-cmp-filter"); renderAll(); })
      );
      const rf = document.getElementById("btn-refresh-tasks");
      if (rf) rf.addEventListener("click", () => refreshData());
      document.querySelectorAll("[data-inspect-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-inspect-task");
          const task = state.tasks.find((x) => String(x.task_id) === id);
          let funnel = {};
          try { funnel = (await signedFetch("GET", `/v1/tasks/${encodeURIComponent(id)}/stats`)).funnel || {}; } catch (_) {}
          UI.openModal({
            title: `Task #${id}`,
            wide: true,
            bodyHtml:
              '<div class="kpi-grid">' +
              ["accepted", "dispatched", "delivered", "displayed"].map((k) =>
                `<div class="shadcn-card card-pad-sm"><div class="kpi-label">${k}</div><div class="kpi-value">${fmt(funnel[k] || 0)}</div></div>`
              ).join("") +
              "</div>" +
              `<div class="text-xs text-muted">clicked: ${fmt(funnel.clicked || 0)} · failed: ${fmt(funnel.failed || 0)} · revoked: ${fmt(funnel.revoked || 0)}</div>` +
              `<pre class="code-block code-block-soft">${esc(JSON.stringify(task || {}, null, 2))}</pre>`,
            footerHtml: '<button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">Close</button>',
            onMount: () => document.getElementById("m-ok").addEventListener("click", UI.closeModal),
          });
        })
      );
      document.querySelectorAll("[data-dup-task]").forEach((b) =>
        b.addEventListener("click", () => {
          const t = state.tasks.find((x) => String(x.task_id) === b.getAttribute("data-dup-task"));
          if (!t) return;
          const p = UI.parseJSONSafe(t.payload, {});
          state.composer.title = p.title || "";
          state.composer.body = p.body || "";
          state.composer.deepLink = p.deep_link || "";
          state.composer.targetType = t.target_type || "user";
          state.composer.qos = Number(t.qos || 0);
          state.activeView = "compose";
          renderAll();
          UI.toast("Task duplicated", "Loaded into Composer.");
        })
      );
      document.querySelectorAll("[data-cancel-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-cancel-task");
          try {
            const res = await signedFetch("POST", `/v1/tasks/${encodeURIComponent(id)}/cancel`, {});
            UI.toast(res.cancelled ? "Task cancelled" : "Task already completed", `task_id=${id}`);
            await refreshData();
          } catch (err) { UI.toast("Cancel failed", err.message, "error"); }
        })
      );
    }

    if (state.activeView === "audiences") {
      document.querySelectorAll("[data-aud-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.audienceTab = b.getAttribute("data-aud-tab"); renderAll(); })
      );
      document.querySelectorAll("[data-del-seg]").forEach((b) =>
        b.addEventListener("click", () => {
          state.segments = state.segments.filter((s) => s.id !== b.getAttribute("data-del-seg"));
          saveJson(SEG_KEY, state.segments);
          renderAll();
        })
      );
      document.querySelectorAll("[data-target-seg]").forEach((b) =>
        b.addEventListener("click", () => {
          const s = state.segments.find((x) => x.id === b.getAttribute("data-target-seg"));
          if (!s) return;
          state.composer.targetType = "tag";
          state.composer.tagAll = s.all.join(", ");
          state.composer.tagAny = s.any.join(", ");
          state.composer.tagNot = s.not.join(", ");
          state.activeView = "compose";
          renderAll();
        })
      );
      document.querySelectorAll("[data-send-topic]").forEach((b) =>
        b.addEventListener("click", () => {
          state.composer.targetType = "topic";
          state.composer.topic = b.getAttribute("data-send-topic");
          state.activeView = "compose";
          renderAll();
        })
      );
      document.querySelectorAll("[data-unsub-topic]").forEach((b) =>
        b.addEventListener("click", () => {
          const tp = b.getAttribute("data-unsub-topic");
          UI.openModal({
            title: `Unsubscribe from ${tp}`,
            bodyHtml: `<div><label class="field-label">User ID</label><input id="unsub-u" class="shadcn-input mono" value="${esc(state.cfg.wsUser)}" /></div>`,
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-go" class="shadcn-btn-primary btn-xs">Unsubscribe</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-go").addEventListener("click", async () => {
                try {
                  await signedFetch("POST", "/v1/topics/unsubscribe", { user_id: document.getElementById("unsub-u").value.trim(), topics: [tp] });
                  UI.closeModal();
                  UI.toast("Unsubscribed", `Removed user from ${tp}`);
                } catch (err) { UI.toast("Unsubscribe failed", err.message, "error"); }
              });
            },
          });
        })
      );
      const newAud = document.getElementById("btn-new-aud");
      if (newAud) newAud.addEventListener("click", () => {
        if (state.audienceTab === "segments") {
          UI.openModal({
            title: "Create Tag Segment",
            bodyHtml:
              '<div><label class="field-label">Segment Name</label><input id="ns-name" class="shadcn-input" placeholder="US VIP Users" /></div>' +
              '<div><label class="field-label">ALL (AND, comma-separated)</label><input id="ns-all" class="shadcn-input mono" placeholder="vip, pro" /></div>' +
              '<div><label class="field-label">ANY (OR)</label><input id="ns-any" class="shadcn-input mono" placeholder="ios, android" /></div>' +
              '<div><label class="field-label">NOT</label><input id="ns-not" class="shadcn-input mono" placeholder="muted" /></div>',
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save Segment</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", () => {
                const name = document.getElementById("ns-name").value.trim();
                if (!name) return;
                state.segments.unshift({
                  id: "seg_" + Date.now(),
                  name,
                  all: splitCSV(document.getElementById("ns-all").value),
                  any: splitCSV(document.getElementById("ns-any").value),
                  not: splitCSV(document.getElementById("ns-not").value),
                });
                saveJson(SEG_KEY, state.segments);
                UI.closeModal();
                renderAll();
                UI.toast("Segment saved", name);
              });
            },
          });
        } else {
          UI.openModal({
            title: "Subscribe User to Topic",
            bodyHtml:
              `<div><label class="field-label">User ID</label><input id="sub-u" class="shadcn-input mono" value="${esc(state.cfg.wsUser)}" /></div>` +
              '<div><label class="field-label">Topics (comma-separated)</label><input id="sub-t" class="shadcn-input mono" placeholder="order-updates, alerts" /></div>',
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Subscribe</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                const userId = document.getElementById("sub-u").value.trim();
                const topics = splitCSV(document.getElementById("sub-t").value);
                if (!userId || !topics.length) return;
                try {
                  await signedFetch("POST", "/v1/topics/subscribe", { user_id: userId, topics });
                  topics.forEach((tp) => { if (!state.topics.includes(tp)) state.topics.unshift(tp); });
                  saveJson(TOPIC_KEY, state.topics);
                  UI.closeModal();
                  renderAll();
                  UI.toast("Subscribed", `${userId} → ${topics.join(", ")}`);
                } catch (err) { UI.toast("Subscribe failed", err.message, "error"); }
              });
            },
          });
        }
      });
    }

    if (state.activeView === "devices") {
      const ds = document.getElementById("inp-dev-search");
      if (ds) ds.addEventListener("input", (e) => { state.deviceSearch = e.target.value; renderAll(); restoreFocus("inp-dev-search", e.target.value.length); });
      const sp = document.getElementById("sel-dev-plat");
      if (sp) sp.addEventListener("change", (e) => { state.devicePlatformFilter = e.target.value; renderAll(); });
      const sv = document.getElementById("sel-dev-vendor");
      if (sv) sv.addEventListener("change", (e) => { state.deviceVendorFilter = e.target.value; renderAll(); });
      const rf = document.getElementById("btn-refresh-devs");
      if (rf) rf.addEventListener("click", () => refreshData());
      const reg = document.getElementById("btn-reg-dev");
      if (reg) reg.addEventListener("click", () => {
        UI.openModal({
          title: "Register Device",
          bodyHtml:
            '<div class="form-grid-2">' +
            '<div><label class="field-label">Device ID</label><input id="rd-id" class="shadcn-input mono" placeholder="dev-ios-1" /></div>' +
            '<div><label class="field-label">User ID</label><input id="rd-user" class="shadcn-input mono" placeholder="user-1" /></div>' +
            '<div><label class="field-label">Platform</label><select id="rd-plat" class="shadcn-select"><option value="ios">ios</option><option value="android">android</option><option value="web">web</option></select></div>' +
            '<div><label class="field-label">Vendor</label><select id="rd-vendor" class="shadcn-select"><option value="none">none</option><option value="apns">apns</option><option value="fcm">fcm</option><option value="webpush">webpush</option><option value="hms">hms</option><option value="xiaomi">xiaomi</option></select></div>' +
            "</div>" +
            '<div><label class="field-label">Push Token (optional)</label><input id="rd-tok" class="shadcn-input mono" /></div>' +
            '<div><label class="field-label">Tags (comma-separated)</label><input id="rd-tags" class="shadcn-input mono" placeholder="vip, beta" /></div>',
          footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Register</button>',
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                await signedFetch("POST", "/v1/devices", {
                  device_id: document.getElementById("rd-id").value.trim(),
                  user_id: document.getElementById("rd-user").value.trim(),
                  platform: document.getElementById("rd-plat").value,
                  vendor: document.getElementById("rd-vendor").value,
                  push_token: document.getElementById("rd-tok").value.trim(),
                  tags: splitCSV(document.getElementById("rd-tags").value),
                });
                UI.closeModal();
                UI.toast("Device registered", "Synced with /v1/devices.");
                await refreshData();
              } catch (err) { UI.toast("Register failed", err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-test-dev]").forEach((b) =>
        b.addEventListener("click", () => openQuickTestModal(b.getAttribute("data-test-dev"), "device"))
      );
      document.querySelectorAll("[data-copy-dev]").forEach((b) =>
        b.addEventListener("click", () => UI.copyText(b.getAttribute("data-copy-dev"), "Device ID copied"))
      );
      document.querySelectorAll("[data-tags-dev]").forEach((b) =>
        b.addEventListener("click", () => {
          const id = b.getAttribute("data-tags-dev");
          const d = state.devices.find((x) => x.device_id === id);
          UI.openModal({
            title: `Edit Tags · ${id}`,
            bodyHtml: `<div><label class="field-label">Tags (comma-separated)</label><input id="et-tags" class="shadcn-input mono" value="${esc((d?.tags || []).join(", "))}" /></div>`,
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save Tags</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                try {
                  await signedFetch("PUT", `/v1/devices/${encodeURIComponent(id)}/tags`, { tags: splitCSV(document.getElementById("et-tags").value) });
                  UI.closeModal();
                  UI.toast("Tags updated", id);
                  await refreshData();
                } catch (err) { UI.toast("Update tags failed", err.message, "error"); }
              });
            },
          });
        })
      );
      document.querySelectorAll("[data-del-dev]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-del-dev");
          try {
            await signedFetch("DELETE", `/v1/devices/${encodeURIComponent(id)}`);
            UI.toast("Device deleted", id);
            await refreshData();
          } catch (err) { UI.toast("Delete failed", err.message, "error"); }
        })
      );
    }

    if (state.activeView === "templates") {
      const s = document.getElementById("inp-tpl-search");
      if (s) s.addEventListener("input", (e) => { state.templateSearch = e.target.value; renderAll(); restoreFocus("inp-tpl-search", e.target.value.length); });
      document.querySelectorAll("[data-use-tpl]").forEach((b) =>
        b.addEventListener("click", () => {
          const t = state.templates.find((x) => x.template_code === b.getAttribute("data-use-tpl"));
          if (!t) return;
          state.composer.templateCode = t.template_code;
          state.composer.title = t.title_tpl;
          state.composer.body = t.body_tpl;
          state.activeView = "compose";
          renderAll();
          UI.toast("Template loaded", t.template_code);
        })
      );
      document.querySelectorAll("[data-del-tpl]").forEach((b) =>
        b.addEventListener("click", () => {
          state.templates = state.templates.filter((x) => x.template_code !== b.getAttribute("data-del-tpl"));
          saveJson(TPL_KEY, state.templates);
          renderAll();
        })
      );
      const nt = document.getElementById("btn-new-tpl");
      if (nt) nt.addEventListener("click", () => {
        UI.openModal({
          title: "New Template",
          bodyHtml:
            '<div class="form-grid-2">' +
            '<div><label class="field-label">Template Code</label><input id="nt-code" class="shadcn-input mono" placeholder="promo_drop" /></div>' +
            '<div><label class="field-label">Locale</label><input id="nt-loc" class="shadcn-input mono" value="en-US" /></div>' +
            "</div>" +
            '<div><label class="field-label">Title Template</label><input id="nt-title" class="shadcn-input" placeholder="Hello {{name}}" /></div>' +
            '<div><label class="field-label">Body Template</label><textarea id="nt-body" class="shadcn-textarea" rows="2"></textarea></div>',
          footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Upsert Template</button>',
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              const body = {
                template_code: document.getElementById("nt-code").value.trim(),
                locale: document.getElementById("nt-loc").value.trim() || "en-US",
                title_tpl: document.getElementById("nt-title").value,
                body_tpl: document.getElementById("nt-body").value,
              };
              try {
                const res = await signedFetch("POST", "/v1/templates", body);
                state.templates = [Object.assign({}, body, { version: res.version || 1 })].concat(
                  state.templates.filter((x) => x.template_code !== body.template_code)
                );
                saveJson(TPL_KEY, state.templates);
                UI.closeModal();
                renderAll();
                UI.toast("Template saved", `${body.template_code} v${res.version || 1}`);
              } catch (err) { UI.toast("Template error", err.message, "error"); }
            });
          },
        });
      });
    }

    if (state.activeView === "receipts") {
      document.querySelectorAll("[data-rcpt-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.receiptsTab = b.getAttribute("data-rcpt-tab"); renderAll(); })
      );
      const tid = document.getElementById("inp-trace-id");
      if (tid) tid.addEventListener("input", (e) => { state.traceMsgId = e.target.value; });
      const go = document.getElementById("btn-trace-go");
      if (go) go.addEventListener("click", async () => {
        const id = state.traceMsgId.trim();
        if (!id) return;
        try {
          const res = await signedFetch("GET", `/v1/messages/${encodeURIComponent(id)}/trace`);
          state.traceEvents = res.events || [];
          renderAll();
          UI.toast("Trace loaded", `${state.traceEvents.length} event(s)`);
        } catch (err) { UI.toast("Trace failed", err.message, "error"); }
      });
      const sendRcpt = async (eventType) => {
        const id = state.traceMsgId.trim();
        if (!id) return UI.toast("msg_id required", "Enter a msg_id first.", "error");
        try {
          await signedFetch("POST", "/v1/receipts", { msg_id: id, device_id: state.cfg.wsDevice, event_type: eventType });
          UI.toast("Receipt recorded", `${eventType} for ${id}`);
        } catch (err) { UI.toast("Receipt failed", err.message, "error"); }
      };
      const bd = document.getElementById("btn-report-displayed");
      if (bd) bd.addEventListener("click", () => sendRcpt("displayed"));
      const bc = document.getElementById("btn-report-clicked");
      if (bc) bc.addEventListener("click", () => sendRcpt("clicked"));
      const rv = document.getElementById("btn-revoke-msg");
      if (rv) rv.addEventListener("click", async () => {
        const id = state.traceMsgId.trim();
        if (!id) return;
        try {
          await signedFetch("POST", "/v1/push/revoke", { msg_id: id, reason: "console_revoke" });
          UI.toast("Message revoked", id);
        } catch (err) { UI.toast("Revoke failed", err.message, "error"); }
      });
      const cc = document.getElementById("btn-clear-captured");
      if (cc) cc.addEventListener("click", () => { state.capturedEvents = []; renderAll(); });
      document.querySelectorAll("[data-trace-json]").forEach((b) =>
        b.addEventListener("click", () => {
          const j = JSON.stringify(state.traceEvents[Number(b.getAttribute("data-trace-json"))], null, 2);
          showJsonModal("Trace Event", j);
        })
      );
      document.querySelectorAll("[data-cap-json]").forEach((b) =>
        b.addEventListener("click", () => {
          const j = JSON.stringify(state.capturedEvents[Number(b.getAttribute("data-cap-json"))], null, 2);
          showJsonModal("Captured Frame", j);
        })
      );

      const wc = document.getElementById("btn-ws-connect");
      if (wc) wc.addEventListener("click", () => {
        state.cfg.wsUser = document.getElementById("ws-user-inp").value.trim() || "user-1";
        state.cfg.wsDevice = document.getElementById("ws-dev-inp").value.trim() || "web-console-1";
        saveJson(CFG_KEY, state.cfg);
        connectWS();
      });
      const wd = document.getElementById("btn-ws-disconnect");
      if (wd) wd.addEventListener("click", disconnectWS);
      const wsSync = document.getElementById("btn-ws-sync");
      if (wsSync) wsSync.addEventListener("click", () => {
        if (!ws || ws.readyState !== WebSocket.OPEN) return pushWsLog("Not connected.");
        ws.send(encodeFrame(CMD.SYNC_REQ, { last_inbox_seq: lastInboxSeq, limit: 50 }));
        pushWsLog(`SEND SYNC_REQ last_inbox_seq=${lastInboxSeq}`);
      });
      const wsSub = document.getElementById("btn-ws-sub");
      if (wsSub) wsSub.addEventListener("click", () => {
        const tp = document.getElementById("ws-topic-inp").value.trim();
        state.wsTopicDraft = tp;
        if (!ws || ws.readyState !== WebSocket.OPEN) return pushWsLog("Not connected.");
        ws.send(encodeFrame(CMD.SUB_REQ, { topics: [tp] }));
        pushWsLog(`SEND SUB_REQ topic=${tp}`);
      });
    }

    if (state.activeView === "settings") {
      const save = document.getElementById("btn-cfg-save");
      if (save) save.addEventListener("click", async () => {
        state.cfg.appKey = document.getElementById("cfg-key").value.trim();
        state.cfg.appSecret = document.getElementById("cfg-secret").value;
        state.cfg.appId = document.getElementById("cfg-appid").value.trim();
        state.cfg.wsUser = document.getElementById("cfg-ws-user").value.trim() || "user-1";
        state.cfg.wsDevice = document.getElementById("cfg-ws-dev").value.trim() || "web-console-1";
        saveJson(CFG_KEY, state.cfg);
        try {
          await signedFetch("GET", "/v1/tasks");
          UI.toast("Credentials verified", "HMAC authentication succeeded.");
          await refreshData();
        } catch (err) { UI.toast("Verification failed", err.message, "error"); }
      });
      const rst = document.getElementById("btn-cfg-reset");
      if (rst) rst.addEventListener("click", () => {
        state.cfg = Object.assign({}, DEFAULT_CFG);
        saveJson(CFG_KEY, state.cfg);
        renderAll();
        UI.toast("Defaults restored", "Dev bootstrap credentials loaded.");
      });
    }

    if (state.activeView === "compose") bindCompose();
  }

  function bindCompose() {
    document.querySelectorAll("[data-comp-tab]").forEach((b) =>
      b.addEventListener("click", () => { state.composerTab = b.getAttribute("data-comp-tab"); renderAll(); })
    );
    document.querySelectorAll("[data-acc]").forEach((b) =>
      b.addEventListener("click", () => { const k = b.getAttribute("data-acc"); state.openSections[k] = !state.openSections[k]; renderAll(); })
    );
    const bindIn = (id, fn) => {
      const el = document.getElementById(id);
      if (el) el.addEventListener("input", (e) => { fn(e.target.value); updatePreviewLive(); });
    };
    bindIn("c-title", (v) => { state.composer.title = v; });
    bindIn("c-subtitle", (v) => { state.composer.subtitle = v; });
    bindIn("c-body", (v) => { state.composer.body = v; });
    bindIn("c-deeplink", (v) => { state.composer.deepLink = v; });
    bindIn("c-tplcode", (v) => { state.composer.templateCode = v; });
    bindIn("c-users", (v) => { state.composer.userIds = v; });
    bindIn("c-devices", (v) => { state.composer.deviceIds = v; });
    bindIn("c-topic", (v) => { state.composer.topic = v; });
    bindIn("c-tag-all", (v) => { state.composer.tagAll = v; });
    bindIn("c-tag-any", (v) => { state.composer.tagAny = v; });
    bindIn("c-tag-not", (v) => { state.composer.tagNot = v; });
    bindIn("c-ttl", (v) => { state.composer.ttlSec = Number(v) || 0; });
    bindIn("c-collapse", (v) => { state.composer.collapseKey = v; });
    bindIn("c-qps", (v) => { state.composer.rateLimitQps = Number(v) || 0; });
    bindIn("c-bizid", (v) => { state.composer.bizMsgId = v; });

    const img = document.getElementById("c-chk-img");
    if (img) img.addEventListener("change", (e) => { state.composer.includeImage = e.target.checked; updatePreviewLive(); });
    const qos = document.getElementById("c-qos");
    if (qos) qos.addEventListener("change", (e) => { state.composer.qos = Number(e.target.value); renderAll(); });
    const sa = document.getElementById("c-sched-at");
    if (sa) sa.addEventListener("change", (e) => { state.composer.scheduleAt = e.target.value; });
    const rtz = document.getElementById("c-respect-tz");
    if (rtz) rtz.addEventListener("change", (e) => { state.composer.respectTimezone = e.target.checked; });

    document.querySelectorAll("[data-t-type]").forEach((b) =>
      b.addEventListener("click", () => {
        state.composer.targetType = b.getAttribute("data-t-type");
        if (state.composer.targetType === "broadcast" || state.composer.targetType === "topic") state.composer.qos = 0;
        renderAll();
      })
    );
    document.querySelectorAll("[data-sched]").forEach((b) =>
      b.addEventListener("click", () => { state.composer.scheduleMode = b.getAttribute("data-sched"); renderAll(); })
    );
    const addEx = document.getElementById("btn-add-extra");
    if (addEx) addEx.addEventListener("click", () => { state.composer.extraRows.push({ id: "e" + Date.now(), key: "", value: "" }); renderAll(); });
    document.querySelectorAll("[data-ekey]").forEach((el) =>
      el.addEventListener("input", (e) => { const r = state.composer.extraRows.find((x) => x.id === el.getAttribute("data-ekey")); if (r) r.key = e.target.value; })
    );
    document.querySelectorAll("[data-eval]").forEach((el) =>
      el.addEventListener("input", (e) => { const r = state.composer.extraRows.find((x) => x.id === el.getAttribute("data-eval")); if (r) r.value = e.target.value; })
    );
    document.querySelectorAll("[data-edel]").forEach((b) =>
      b.addEventListener("click", () => { state.composer.extraRows = state.composer.extraRows.filter((x) => x.id !== b.getAttribute("data-edel")); renderAll(); })
    );
    const cj = document.getElementById("btn-copy-json");
    if (cj) cj.addEventListener("click", () => UI.copyText(document.getElementById("raw-json-ed").value, "JSON copied"));
    const aj = document.getElementById("btn-apply-json");
    if (aj) aj.addEventListener("click", () => {
      try {
        const p = JSON.parse(document.getElementById("raw-json-ed").value);
        if (p.target_type) state.composer.targetType = p.target_type;
        if (p.payload) {
          if (typeof p.payload.title === "string") state.composer.title = p.payload.title;
          if (typeof p.payload.body === "string") state.composer.body = p.payload.body;
          if (typeof p.payload.deep_link === "string") state.composer.deepLink = p.payload.deep_link;
        }
        if (p.qos !== undefined) state.composer.qos = Number(p.qos);
        state.composerTab = "form";
        renderAll();
        UI.toast("JSON applied", "Form and preview updated.");
      } catch (err) { UI.toast("Invalid JSON", err.message, "error"); }
    });
    const cc = document.getElementById("btn-copy-curl");
    if (cc) cc.addEventListener("click", () => UI.copyText(generateCurlSnippet(), "cURL copied"));
    const pub = document.getElementById("btn-review-push");
    if (pub) pub.addEventListener("click", () => {
      const req = buildPushRequest();
      UI.openModal({
        title: "Review & Publish Push",
        bodyHtml: `<pre class="code-block code-block-soft">${esc(JSON.stringify(req, null, 2))}</pre>`,
        footerHtml: '<button type="button" id="m-b" class="shadcn-btn-outline btn-xs">Back</button><button type="button" id="m-p" class="shadcn-btn-primary btn-xs">Publish</button>',
        onMount: () => {
          document.getElementById("m-b").addEventListener("click", UI.closeModal);
          document.getElementById("m-p").addEventListener("click", async () => {
            try {
              const res = await signedFetch("POST", "/v1/push", req);
              UI.closeModal();
              state.activeView = "campaigns";
              UI.toast("Push dispatched", `task_id=${res.task_id} online=${res.online_sent} offline=${res.offline_sent}`);
              await refreshData();
              await loadAggregateFunnel();
              renderAll();
            } catch (err) { UI.toast("Publish failed", err.message, "error"); }
          });
        },
      });
    });
    bindPreviewEvents();
  }

  function bindPreviewEvents() {
    document.querySelectorAll("[data-preview-plat]").forEach((b) =>
      b.addEventListener("click", () => { state.previewPlatform = b.getAttribute("data-preview-plat"); updatePreviewLive(); })
    );
    const exp = document.getElementById("btn-toggle-expand");
    if (exp) exp.addEventListener("click", () => { state.previewExpanded = !state.previewExpanded; updatePreviewLive(); });
    const sw = document.getElementById("btn-side-ws");
    if (sw) sw.addEventListener("click", () => {
      if (state.wsState === "online") { state.activeView = "receipts"; state.receiptsTab = "ws"; renderAll(); }
      else connectWS();
    });
    const st = document.getElementById("btn-side-test");
    if (st) st.addEventListener("click", () => openQuickTestModal());
  }

  function updatePreviewLive() {
    const pane = document.getElementById("compose-right-pane");
    if (pane) {
      pane.innerHTML = renderPreviewAndQuickSend();
      bindPreviewEvents();
    }
  }

  function showJsonModal(title, jsonStr) {
    UI.openModal({
      title,
      wide: true,
      bodyHtml: `<pre class="code-block code-block-soft">${esc(jsonStr)}</pre>`,
      footerHtml: '<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">Copy JSON</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">Close</button>',
      onMount: () => {
        document.getElementById("m-cp").addEventListener("click", () => UI.copyText(jsonStr, "JSON copied"));
        document.getElementById("m-ok").addEventListener("click", UI.closeModal);
      },
    });
  }

  function restoreFocus(id, pos) {
    const el = document.getElementById(id);
    if (el) {
      el.focus();
      try { el.setSelectionRange(pos, pos); } catch (_) {}
    }
  }

  function drawOverviewChart() {
    const canvas = document.getElementById("overview-chart");
    if (!canvas) return;
    const isDark = UI.getTheme() === "dark";
    if (state.overviewChart === "funnel") {
      const f = state.funnelTotals || computeFunnelTotals();
      UI.drawBarChart(canvas, {
        isDark,
        labels: ["Accepted", "Dispatched", "Delivered", "Displayed", "Clicked", "Failed", "Revoked"],
        values: [f.accepted, f.dispatched, f.delivered, f.displayed, f.clicked, f.failed, f.revoked],
        colors: [
          isDark ? "#fafafa" : "#18181b",
          "#3b82f6",
          "#10b981",
          "#14b8a6",
          "#6366f1",
          "#ef4444",
          "#f59e0b",
        ],
      });
    } else {
      const map = new Map();
      state.tasks.slice().reverse().forEach((t) => {
        const day = String(t.created_at || "").slice(5, 10) || "Today";
        const cur = map.get(day) || { q1: 0, q0: 0 };
        if (Number(t.qos) === 1) cur.q1++;
        else cur.q0++;
        map.set(day, cur);
      });
      const labels = [...map.keys()];
      UI.drawLineAreaChart(canvas, {
        isDark,
        labels: labels.length ? labels : ["Today"],
        datasets: [
          { label: "QoS 1", data: labels.length ? labels.map((l) => map.get(l).q1) : [0], color: isDark ? "#fafafa" : "#18181b", fill: isDark ? "rgba(250,250,250,0.08)" : "rgba(24,24,27,0.08)" },
          { label: "QoS 0", data: labels.length ? labels.map((l) => map.get(l).q0) : [0], color: "#10b981", fill: "rgba(16,185,129,0.1)" },
        ],
      });
    }
  }

  function renderAll() {
    const labelMap = {
      overview: "Overview",
      campaigns: "Campaigns",
      compose: "Campaigns / Compose",
      audiences: "Audiences",
      devices: "Devices",
      templates: "Templates",
      receipts: "Receipts & WS",
      settings: "Settings",
    };
    const appEl = document.getElementById("app");
    appEl.innerHTML = UI.renderShell({
      brandTitle: "NeoPush",
      brandSubtitle: "Dev Push Console",
      brandIcon: "bell",
      navItems: NAV_ITEMS,
      activeView: state.activeView,
      breadcrumb: ["dev", state.cfg.appKey || "local", labelMap[state.activeView] || "Overview"],
      statusText: state.healthOk ? `Online · ${state.activeConns} WS · WS/APNs/FCM` : "Server unreachable",
      statusTone: state.healthOk ? "ok" : "err",
      sidebarTopHtml:
        '<div class="inset-box text-11"><div class="text-muted">Active App Key</div>' +
        `<div class="mono truncate font-medium mt-1">${esc(state.cfg.appKey)}</div></div>`,
      footerHtml:
        '<a class="shadcn-btn-ghost btn-justify-between btn-xs" href="/portal/">' +
        `<span class="row">${icon("external-link", "ui-icon-xs")}Tenant Portal</span></a>` +
        '<p class="sidebar-note">Local dev console — HMAC signed /v1 + 16B binary /ws.</p>',
    });
    UI.bindShellEvents({
      onNav: (id) => { state.activeView = id; renderAll(); },
      onTest: () => openQuickTestModal(),
      onNew: () => { state.activeView = "compose"; renderAll(); },
    });
    const root = document.getElementById("view-root");
    if (state.activeView === "overview") root.innerHTML = renderOverview();
    else if (state.activeView === "campaigns") root.innerHTML = renderCampaigns();
    else if (state.activeView === "audiences") root.innerHTML = renderAudiences();
    else if (state.activeView === "devices") root.innerHTML = renderDevices();
    else if (state.activeView === "templates") root.innerHTML = renderTemplates();
    else if (state.activeView === "receipts") root.innerHTML = renderReceiptsAndWS();
    else if (state.activeView === "settings") root.innerHTML = renderSettings();
    else if (state.activeView === "compose") root.innerHTML = renderCompose();
    bindView();
  }

  UI.initTheme(() => { if (state.activeView === "overview") drawOverviewChart(); });
  renderAll();
  refreshData().then(() => loadAggregateFunnel()).then(() => { if (!isTypingInInput()) renderAll(); });
  setInterval(() => { refreshHealth().then(() => { if (state.activeView === "overview" && !isTypingInInput()) renderAll(); }); }, 5000);
})();
