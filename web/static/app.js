(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const t = UI.t;
  const th = UI.th;

  UI.initLang(() => renderAll());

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
  const VALID_VIEWS = ["overview", "campaigns", "compose", "audiences", "devices", "templates", "receipts", "settings"];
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
  function statusFilterLabel(st) {
    if (st === "All") return t("common.all");
    const k = "status." + String(st || "").toLowerCase();
    const res = t(k);
    return res === k ? st : res;
  }

  let ws = null;
  let wsSeq = 1;
  let lastInboxSeq = 0;
  let shellLang = "";

  const state = {
    activeView: UI.readViewFromUrl(VALID_VIEWS, "overview"),
    healthOk: false,
    activeConns: 0,
    loadError: "",
    cfg: Object.assign({}, DEFAULT_CFG, loadJson(CFG_KEY, {})),

    overview: { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] },
    tasksPage: UI.createPageState(20),
    devicesPage: UI.createPageState(20),
    deviceAnalytics: null,
    deviceAnalyticsDim: "os",
    segments: loadJson(SEG_KEY, [
      { id: "seg_vip", name: t("static.audiences.defaultSegVip"), all: ["vip"], any: [], not: ["muted"] },
      { id: "seg_beta", name: t("static.audiences.defaultSegBeta"), all: [], any: ["beta", "internal"], not: [] },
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
    wsLogs: [t("static.ws.readyLog")],
    wsTopicDraft: "order-updates",

    overviewChart: "funnel",
    campaignSearch: "",
    campaignStatusFilter: "All",
    campaignSourceFilter: "All",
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
      title: t("static.compose.defaultTitle"),
      subtitle: t("static.compose.defaultSubtitle"),
      body: t("static.compose.defaultBody"),
      deepLink: "neopush://orders/4821",
      includeImage: false,
      imageUrl: UI.SAMPLE_BANNER_SVG,
      extraRows: [{ id: "e1", key: "orderId", value: "4821" }],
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
      title: t("static.quickTest.defaultTitle"),
      body: t("static.quickTest.defaultBody"),
      lastResult: null,
    },
  };

  const viewLoader = UI.createViewLoader(() => {
    if (!isTypingInInput()) renderViewContent();
  });

  function setView(view, replace) {
    state.activeView = VALID_VIEWS.includes(view) ? view : "overview";
    UI.syncViewToUrl(state.activeView, replace);
    syncShell();
    renderViewContent();
    loadActiveView();
  }

  window.addEventListener("popstate", () => {
    const next = UI.readViewFromUrl(VALID_VIEWS, "overview");
    if (next !== state.activeView) {
      state.activeView = next;
      syncShell();
      renderViewContent();
      loadActiveView();
    }
  });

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

  function detectBrowserEnv() {
    const ua = navigator.userAgent || "";
    const out = { os_name: "", os_version: "", browser_name: "", browser_version: "", device_model: "", sdk_version: "web-console-1.1.0", user_agent: ua };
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
    } else if (/Mac OS X/.test(ua)) {
      out.os_name = "macOS";
      out.os_version = (ua.match(/Mac OS X\s+([0-9_]+)/)?.[1] || "").replaceAll("_", ".");
    } else if (/Windows NT/.test(ua)) {
      out.os_name = "Windows";
      const nt = ua.match(/Windows NT\s+([0-9.]+)/)?.[1] || "";
      out.os_version = nt === "10.0" ? "10/11" : nt;
    } else if (/Linux/.test(ua)) {
      out.os_name = "Linux";
    }
    const browsers = [
      ["Edge", /(?:Edg|EdgiOS|EdgA)\/([0-9.]+)/],
      ["Opera", /(?:OPR|Opera)\/([0-9.]+)/],
      ["Firefox", /(?:Firefox|FxiOS)\/([0-9.]+)/],
      ["Chrome", /(?:Chrome|CriOS)\/([0-9.]+)/],
      ["Safari", /Version\/([0-9.]+).*Safari\//],
    ];
    for (const [name, re] of browsers) {
      const m = ua.match(re);
      if (m) { out.browser_name = name; out.browser_version = m[1]; break; }
    }
    const env_meta = {};
    if (typeof screen !== "undefined" && screen.width && screen.height) env_meta.screen = `${screen.width}x${screen.height}`;
    if (typeof window !== "undefined" && window.devicePixelRatio) env_meta.dpr = String(window.devicePixelRatio);
    if (typeof Notification !== "undefined" && Notification.permission) env_meta.notification_permission = String(Notification.permission);
    out.env_meta = env_meta;
    return out;
  }

  async function connectWS() {
    try {
      const userId = state.cfg.wsUser.trim();
      const deviceId = state.cfg.wsDevice.trim();
      if (!deviceId) throw new Error(t("static.ws.deviceRequired"));
      const tokRes = await signedFetch("POST", "/v1/auth/token", { user_id: userId, device_id: deviceId });
      if (!tokRes.token) throw new Error(t("static.ws.emptyToken"));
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
        const env = detectBrowserEnv();
        state.wsState = "online";
        pushWsLog(`WS connected; sending AUTH_REQ (app_id=${state.cfg.appId || "auto"})`);
        ws.send(encodeFrame(CMD.AUTH_REQ, {
          app_id: String(state.cfg.appId || ""),
          token: tokRes.token,
          device_id: deviceId,
          platform: "web",
          last_inbox_seq: lastInboxSeq,
          locale: navigator.language || "",
          timezone: (Intl.DateTimeFormat && Intl.DateTimeFormat().resolvedOptions().timeZone) || "",
          os_name: env.os_name,
          os_version: env.os_version,
          browser_name: env.browser_name,
          browser_version: env.browser_version,
          device_model: env.device_model,
          sdk_version: env.sdk_version,
          user_agent: env.user_agent,
          env_meta: env.env_meta,
        }));
        syncShell();
        renderViewContent();
      };
      ws.onmessage = (ev) => {
        const f = decodeFrame(ev.data);
        pushWsLog(`RECV cmd=0x${f.cmd.toString(16)} ${JSON.stringify(f.body)}`);
        if (f.cmd === CMD.AUTH_RESP && f.body?.ok) refreshData();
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
          UI.toast(t("static.ws.receivedToast"), f.body.title || `msg_id=${msgId}`);
          refreshData();
        }
      };
      ws.onclose = () => {
        state.wsState = "disconnected";
        pushWsLog("WS closed.");
        syncShell();
        if (state.activeView === "receipts" || state.activeView === "compose") renderViewContent();
      };
      ws.onerror = () => {
        state.wsState = "error";
        pushWsLog("WS transport error.");
      };
    } catch (err) {
      state.wsState = "error";
      pushWsLog(`Connect failed: ${err.message}`);
      UI.toast(t("static.ws.connectFailed"), err.message, "error");
      syncShell();
      renderViewContent();
    }
  }

  function disconnectWS() {
    if (ws) { ws.close(); ws = null; }
    state.wsState = "disconnected";
    syncShell();
    renderViewContent();
  }

  // ---------- Data Loading ----------
  function updateStatusPillInPlace() {
    UI.updateShell({
      statusText: state.healthOk ? t("static.statusOnline", { count: state.activeConns }) : t("static.statusUnreachable"),
      statusTone: state.healthOk ? "ok" : "err",
    });
    const wsFoot = document.getElementById("ov-devices-foot");
    if (wsFoot) {
      wsFoot.textContent = t("static.overview.kpiDevicesFoot", { count: fmt(state.activeConns), tasks: fmt(state.overview.task_count || 0) });
    }
  }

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
    updateStatusPillInPlace();
  }

  async function loadListPage(ps, url, key, onDone) {
    const seq = ++ps.reqSeq;
    ps.loading = true;
    try {
      const res = await signedFetch("GET", url);
      if (seq !== ps.reqSeq) return;
      ps.items = res[key] || [];
      ps.nextCursor = res.next_cursor || "";
      ps.hasMore = Boolean(res.has_more);
      state.loadError = "";
      if (onDone) onDone();
    } catch (err) {
      if (seq !== ps.reqSeq) return;
      state.loadError = err.message || t("common.loadFailedDesc");
    } finally {
      if (seq === ps.reqSeq) {
        ps.loading = false;
        if (onDone) onDone();
      }
    }
  }

  async function loadOverview() {
    const ov = await signedFetch("GET", "/v1/overview");
    state.overview = ov || { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] };
    state.loadError = "";
  }

  async function loadTasksPage(partial) {
    const extra = { q: state.campaignSearch };
    if (state.campaignStatusFilter && state.campaignStatusFilter !== "All") {
      extra.status = state.campaignStatusFilter.toLowerCase();
    }
    if (state.campaignSourceFilter && state.campaignSourceFilter !== "All") {
      extra.source = state.campaignSourceFilter;
    }
    const q = UI.buildPageQuery(state.tasksPage, extra);
    await loadListPage(state.tasksPage, `/v1/tasks?${q}`, "tasks", () => {
      if (state.activeView === "campaigns") {
        if (partial && document.getElementById("campaigns-tbody")) updateCampaignsTable();
        else if (!isTypingInInput()) renderViewContent();
      }
    });
  }

  async function loadDevicesPage(partial) {
    const extra = { q: state.deviceSearch };
    if (state.devicePlatformFilter && state.devicePlatformFilter !== "All") extra.platform = state.devicePlatformFilter;
    if (state.deviceVendorFilter && state.deviceVendorFilter !== "All") extra.vendor = state.deviceVendorFilter;
    const q = UI.buildPageQuery(state.devicesPage, extra);
    await loadListPage(state.devicesPage, `/v1/devices?${q}`, "devices", () => {
      if (state.activeView === "devices") {
        if (partial && document.getElementById("devices-tbody")) updateDevicesTable();
        else if (!isTypingInInput()) renderViewContent();
      }
    });
  }

  async function loadDeviceAnalytics() {
    state.deviceAnalytics = await signedFetch("GET", "/v1/devices/analytics").catch(() => null);
  }

  async function loadActiveView() {
    await refreshHealth();
    try {
      await viewLoader.run(async () => {
        if (state.activeView === "overview") await loadOverview();
        else if (state.activeView === "campaigns") await loadTasksPage(false);
        else if (state.activeView === "devices") await Promise.all([loadDevicesPage(false), loadDeviceAnalytics()]);
        else if (state.activeView === "audiences" && state.devicesPage.items.length === 0) await loadDevicesPage(false);
      });
    } catch (err) {
      state.loadError = err.message || t("common.loadFailedDesc");
    }
    if (!isTypingInInput()) renderViewContent();
  }

  const refreshData = loadActiveView;

  const debouncedCampaignSearch = UI.debounce(() => {
    UI.resetPageState(state.tasksPage);
    loadTasksPage(true);
  }, 250);

  const debouncedDeviceSearch = UI.debounce(() => {
    UI.resetPageState(state.devicesPage);
    loadDevicesPage(true);
  }, 250);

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
    await loadOverview().catch(() => {});
  }

  // ---------- Helpers ----------
  function splitCSV(s) {
    return String(s || "").split(",").map((x) => x.trim()).filter(Boolean);
  }
  function buildPushRequest() {
    const c = state.composer;
    const extra = {};
    c.extraRows.forEach((r) => { if (r.key.trim()) extra[r.key.trim()] = r.value; });
    const req = {
      target_type: c.targetType,
      payload: { title: c.title, body: c.body },
      qos: Number(c.qos),
      ttl_sec: Number(c.ttlSec) || 0,
    };
    if (c.bizMsgId.trim()) req.biz_msg_id = c.bizMsgId.trim();
    if (c.templateCode.trim()) req.template_code = c.templateCode.trim();
    if (c.deepLink.trim()) req.payload.deep_link = c.deepLink.trim();
    if (c.includeImage && c.imageUrl.trim() && !c.imageUrl.startsWith("data:")) req.payload.image_url = c.imageUrl.trim();
    if (Object.keys(extra).length) req.payload.extra = extra;
    if (c.collapseKey.trim()) req.collapse_key = c.collapseKey.trim();
    if (Number(c.rateLimitQps) > 0) req.rate_limit_qps = Number(c.rateLimitQps);
    if (c.targetType === "user") req.user_ids = splitCSV(c.userIds);
    else if (c.targetType === "device") req.device_ids = splitCSV(c.deviceIds);
    else if (c.targetType === "topic") req.topic = c.topic.trim();
    else if (c.targetType === "tag") {
      req.tag_filter = {};
      const all = splitCSV(c.tagAll), any = splitCSV(c.tagAny), not = splitCSV(c.tagNot);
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
    return (!seg.all.length || seg.all.every((tg) => tags.includes(tg))) &&
      (!seg.any.length || seg.any.some((tg) => tags.includes(tg))) &&
      (!seg.not.length || seg.not.every((tg) => !tags.includes(tg)));
  }

  function renderErrorIfAny() {
    return state.loadError ? UI.renderErrorBanner({ message: state.loadError, retryId: "btn-retry-load" }) : "";
  }

  function resetBtnHtml(id, visible) {
    return `<button type="button" id="${id}" class="btn btn-ghost btn-sm ${visible ? "" : "hidden"}">${icon("x", "ui-icon-xs")}${esc(t("common.reset"))}</button>`;
  }

  function bindResetBtn(id, fn) {
    const el = document.getElementById(id);
    if (el) el.addEventListener("click", fn);
  }

  // ---------- Persistent Grouped Shell ----------
  function getNavItems() {
    return [
      { id: "overview", group: t("nav.group.console"), label: t("static.nav.overview"), icon: "layout-grid" },
      { id: "campaigns", group: t("nav.group.console"), label: t("static.nav.campaigns"), icon: "megaphone", match: ["compose"] },
      { id: "audiences", group: t("nav.group.console"), label: t("static.nav.audiences"), icon: "users" },
      { id: "devices", group: t("nav.group.console"), label: t("static.nav.devices"), icon: "smartphone" },
      { id: "templates", group: t("nav.group.console"), label: t("static.nav.templates"), icon: "layout-template" },
      {
        id: "receipts",
        group: t("nav.group.diagnostics"),
        label: t("static.nav.receipts"),
        icon: "receipt",
        badge: () => (state.wsState === "online" ? "WS" : ""),
        badgeOk: true,
      },
      { id: "settings", group: t("nav.group.configuration"), label: t("static.nav.settings"), icon: "settings" },
    ];
  }

  function shellContext() {
    if (state.activeView === "compose") {
      return [t("static.contextLabel"), t("static.nav.campaigns"), t("static.bc.compose")];
    }
    return [t("static.contextLabel"), state.cfg.appKey].filter(Boolean);
  }

  function shellConfig() {
    return {
      brandTitle: "NeoPush",
      brandSubtitle: t("static.brandSubtitle"),
      brandIcon: "bell",
      navItems: getNavItems(),
      activeView: state.activeView,
      context: shellContext(),
      statusText: state.healthOk ? t("static.statusOnline", { count: state.activeConns }) : t("static.statusUnreachable"),
      statusTone: state.healthOk ? "ok" : "err",
      showTest: true,
      sidebarTopHtml:
        `<div class="sidebar-context-pill"><div class="text-2xs text-muted">${esc(t("static.activeAppKey"))}</div>` +
        `<div class="mono text-xs truncate font-medium mt-1">${esc(state.cfg.appKey)}</div></div>`,
      footerHtml:
        '<a class="btn btn-ghost btn-sm btn-justify-between" href="/portal/">' +
        `<span class="row">${icon("external-link", "ui-icon-xs")}${esc(t("static.tenantPortalLink"))}</span></a>`,
    };
  }

  function syncShell() {
    if (shellLang !== UI.getLang() || !UI.updateShell(shellConfig())) {
      shellLang = UI.getLang();
      UI.mountShell(document.getElementById("app"), shellConfig(), {
        onNav: (id) => setView(id),
        onTest: () => openQuickTestModal(),
      });
    }
  }

  // ---------- Views ----------
  function renderOverview() {
    const f = state.overview.funnel_totals || computeFunnelTotals();
    const deliveryRate = f.accepted > 0 ? ((f.delivered / f.accepted) * 100).toFixed(1) : "0.0";
    const clickRate = f.displayed > 0 ? ((f.clicked / f.displayed) * 100).toFixed(1) : "0.0";
    const recent = (state.overview.recent_tasks || []).slice(0, 5);

    return (
      UI.pageHeader(
        t("static.overview.title"),
        esc(t("static.overview.subtitle")),
        '<div class="tabs" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.overviewChart === "funnel"}" class="tab" data-ov-chart="funnel" data-active="${state.overviewChart === "funnel"}">${esc(t("static.overview.tabFunnel"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.overviewChart === "tasks"}" class="tab" data-ov-chart="tasks" data-active="${state.overviewChart === "tasks"}">${esc(t("static.overview.tabTasks"))}</button>` +
          "</div>" +
          `<button type="button" class="btn btn-primary" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("static.overview.composeBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (viewLoader.isShowing()
        ? UI.renderSkeleton("skeleton-h-kpi") + UI.renderSkeleton("skeleton-h-chart")
        : '<div class="stat-grid">' +
          `<div class="card stat-card"><div class="stat-label">${esc(t("static.overview.kpiDelivered"))}</div><div class="stat-value-row"><span class="stat-value">${fmt(f.delivered)}</span></div><p class="stat-foot">${esc(t("static.overview.kpiDeliveredFoot", { accepted: fmt(f.accepted), rate: deliveryRate }))}</p></div>` +
          `<div class="card stat-card"><div class="stat-label">${esc(t("static.overview.kpiDisplayed"))}</div><div class="stat-value-row"><span class="stat-value">${fmt(f.displayed)}</span></div><p class="stat-foot">${esc(t("static.overview.kpiDisplayedFoot", { clicked: fmt(f.clicked), ctr: clickRate }))}</p></div>` +
          `<div class="card stat-card"><div class="stat-label">${esc(t("static.overview.kpiFailed"))}</div><div class="stat-value-row"><span class="stat-value">${fmt(f.failed)}</span>${f.failed > 0 ? `<span class="stat-chip stat-chip-red">${esc(t("status.failed"))}</span>` : ""}</div><p class="stat-foot">${esc(t("static.overview.kpiFailedFoot", { revoked: fmt(f.revoked) }))}</p></div>` +
          `<div class="card stat-card"><div class="stat-label">${esc(t("static.overview.kpiDevices"))}</div><div class="stat-value-row"><span class="stat-value">${fmt(state.overview.device_count || 0)}</span></div><p id="ov-devices-foot" class="stat-foot">${esc(t("static.overview.kpiDevicesFoot", { count: fmt(state.activeConns), tasks: fmt(state.overview.task_count || 0) }))}</p></div>` +
          "</div>" +
          '<div class="overview-grid">' +
          '<div class="card card-pad">' +
          '<div class="card-head"><div>' +
          `<h2 class="card-title">${esc(state.overviewChart === "funnel" ? t("static.overview.chartFunnelTitle") : t("static.overview.chartTasksTitle"))}</h2>` +
          `<p class="card-sub">${esc(t("static.overview.chartSub"))}</p></div>` +
          `<button type="button" id="btn-refresh-ov" class="btn btn-outline btn-sm">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button></div>` +
          '<div class="chart-wrap"><canvas id="overview-chart" class="chart-canvas"></canvas></div>' +
          "</div>" +
          '<div class="card card-pad">' +
          `<div class="card-head"><h2 class="card-title">${esc(t("static.overview.recentTasks"))}</h2>` +
          `<button type="button" class="btn btn-ghost btn-sm" data-jump="campaigns">${esc(t("common.viewAll"))}</button></div>` +
          (recent.length
            ? '<div class="list-group">' +
              recent.map((task) => {
                const p = UI.parseJSONSafe(task.payload, {});
                return (
                  `<button type="button" class="list-row" data-inspect-task="${esc(task.task_id)}">` +
                  `<div class="row-between w-full"><span class="text-xs font-medium truncate">${esc(p.title || task.template_code || t("static.overview.taskDefault"))}</span>${UI.statusBadge(task.status)}</div>` +
                  `<div class="row-between w-full text-2xs text-muted mono"><span>#${esc(task.task_id)}</span><span>${esc(task.target_type)} · ${esc(UI.taskSourceLabel(task.source))} · QoS ${esc(task.qos)}</span></div>` +
                  "</button>"
                );
              }).join("") +
              "</div>"
            : `<p class="text-xs text-muted">${esc(t("static.overview.noTasks"))}</p>`) +
          "</div></div>")
    );
  }

  function hasCampaignFilters() {
    return Boolean(state.campaignSearch.trim()) || state.campaignStatusFilter !== "All" || state.campaignSourceFilter !== "All";
  }

  function renderCampaignRows() {
    const filtered = state.tasksPage.items;
    if (!filtered.length) {
      if (hasCampaignFilters()) {
        return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-cmp-filters",
        })}</td></tr>`;
      }
      return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
        title: t("static.campaigns.empty"),
        description: t("static.campaigns.emptyDesc"),
        actionLabel: t("static.campaigns.newBtn"),
        actionAttr: 'data-jump="compose"',
      })}</td></tr>`;
    }
    return filtered.map((task) => {
      const p = UI.parseJSONSafe(task.payload, {});
      const stLabel = UI.taskStatusLabel(task.status);
      return (
        `<tr class="row-clickable" tabindex="0" data-inspect-task="${esc(task.task_id)}">` +
        `<td><div class="font-medium">${esc(p.title || task.template_code || t("static.campaigns.taskDefault"))}</div><div class="mono text-2xs text-muted tabular-nums">${esc(task.task_id)}</div></td>` +
        `<td class="mono text-xs text-muted">${esc(task.target_type)}</td>` +
        `<td>${UI.taskSourceCell(task.source)}</td>` +
        `<td class="tabular-nums text-muted">QoS ${esc(task.qos)}</td>` +
        `<td>${UI.statusBadge(task.status)}</td>` +
        `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(task.created_at))}</td>` +
        '<td class="text-right"><div class="action-group">' +
        `<button type="button" class="btn btn-ghost btn-sm" data-inspect-task="${esc(task.task_id)}">${esc(t("common.inspect"))}</button>` +
        `<button type="button" class="btn btn-ghost btn-sm" data-dup-task="${esc(task.task_id)}">${esc(t("common.duplicate"))}</button>` +
        (stLabel === "Pending" ? `<button type="button" class="btn btn-danger btn-sm" data-cancel-task="${esc(task.task_id)}">${esc(t("common.cancel"))}</button>` : "") +
        "</div></td></tr>"
      );
    }).join("");
  }

  function renderCampaignsPagination() {
    const ps = state.tasksPage;
    return UI.renderPagination({ id: "campaigns", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderCampaigns() {
    const tabs = ["All", "Completed", "Pending", "Running", "Cancelled", "Failed"];
    return (
      UI.pageHeader(
        t("static.campaigns.title"),
        esc(t("static.campaigns.subtitle")),
        `<button type="button" id="btn-refresh-tasks" class="btn btn-outline">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
          `<button type="button" class="btn btn-primary" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("static.campaigns.newBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (viewLoader.isShowing()
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="card table-card">' +
          '<div class="toolbar">' +
          `<div class="toolbar-left">${UI.searchBox({ id: "inp-cmp-search", value: state.campaignSearch, placeholder: t("static.campaigns.searchPlaceholder") })}` +
          `<select id="sel-cmp-source" class="select select-auto" aria-label="${esc(t("common.source"))}">` +
          [["All", t("common.allSources")], ["1", t("source.api")], ["2", t("source.web")], ["3", t("source.system")]].map(([val, label]) =>
            `<option value="${val}" ${state.campaignSourceFilter === val ? "selected" : ""}>${esc(label)}</option>`
          ).join("") +
          "</select>" +
          resetBtnHtml("btn-reset-cmp", hasCampaignFilters()) +
          "</div>" +
          '<div class="toolbar-right"><div class="tabs" role="tablist">' +
          tabs.map((st) => `<button type="button" role="tab" aria-selected="${state.campaignStatusFilter === st}" class="tab" data-cmp-filter="${st}" data-active="${state.campaignStatusFilter === st}">${esc(statusFilterLabel(st))}</button>`).join("") +
          "</div></div></div>" +
          '<div class="table-wrap"><table><thead><tr>' +
          `<th>${esc(t("static.campaigns.colTask"))}</th><th>${esc(t("static.campaigns.colTarget"))}</th><th>${esc(t("common.source"))}</th><th>${esc(t("common.qos"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("common.created"))}</th><th class="text-right">${esc(t("common.actions"))}</th>` +
          `</tr></thead><tbody id="campaigns-tbody">${renderCampaignRows()}</tbody></table></div>` +
          `<div id="campaigns-pg">${renderCampaignsPagination()}</div></div>`)
    );
  }

  function renderAudiences() {
    return (
      UI.pageHeader(
        t("static.audiences.title"),
        esc(t("static.audiences.subtitle")),
        '<div class="tabs" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.audienceTab === "segments"}" class="tab" data-aud-tab="segments" data-active="${state.audienceTab === "segments"}">${esc(t("static.audiences.tabSegments", { count: state.segments.length }))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.audienceTab === "topics"}" class="tab" data-aud-tab="topics" data-active="${state.audienceTab === "topics"}">${esc(t("static.audiences.tabTopics", { count: state.topics.length }))}</button>` +
          "</div>" +
          `<button type="button" id="btn-new-aud" class="btn btn-primary">${icon("plus", "ui-icon-xs")}${esc(state.audienceTab === "segments" ? t("static.audiences.newSegment") : t("static.audiences.subscribeUser"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.audienceTab === "segments"
        ? '<div class="card-grid-3">' +
          state.segments.map((seg) => {
            const count = state.devicesPage.items.filter((d) => matchTagFilter(d, seg)).length;
            const expr = JSON.stringify({ all: seg.all, any: seg.any, not: seg.not });
            return (
              '<div class="card card-pad flex-col-between">' +
              '<div class="stack-sm">' +
              `<div class="row-start-between"><div class="card-title">${esc(seg.name)}</div><button type="button" class="btn btn-danger btn-icon-sm" data-del-seg="${esc(seg.id)}" aria-label="${esc(t("common.delete"))}">${icon("trash-2", "ui-icon-xs")}</button></div>` +
              `<div class="inset-box mono text-xs text-muted break-all">${esc(expr)}</div>` +
              "</div>" +
              '<div class="row-between border-top">' +
              `<div><div class="stat-value">${fmt(count)}</div><div class="text-xs text-muted">${esc(t("static.audiences.matchingDevices"))}</div></div>` +
              `<button type="button" class="btn btn-outline btn-sm" data-target-seg="${esc(seg.id)}">${esc(t("common.target"))}</button>` +
              "</div></div>"
            );
          }).join("") +
          "</div>"
        : '<div class="card table-card">' +
          '<div class="table-wrap"><table><thead><tr>' +
          `<th>${esc(t("static.audiences.colTopic"))}</th><th>${esc(t("static.audiences.colManagement"))}</th><th class="text-right">${esc(t("common.actions"))}</th>` +
          "</tr></thead><tbody>" +
          state.topics.map((tp) => (
            "<tr>" +
            `<td class="mono font-medium">${esc(tp)}</td>` +
            `<td class="text-muted">${th("static.audiences.mgmtDesc", { endpoint: "<code>POST /v1/topics/subscribe</code>" })}</td>` +
            '<td class="text-right"><div class="action-group">' +
            `<button type="button" class="btn btn-outline btn-sm" data-send-topic="${esc(tp)}">${esc(t("common.sendPush"))}</button>` +
            `<button type="button" class="btn btn-ghost btn-sm" data-unsub-topic="${esc(tp)}">${esc(t("static.audiences.unsubUserBtn"))}</button>` +
            "</div></td></tr>"
          )).join("") +
          "</tbody></table></div></div>")
    );
  }

  function hasDeviceFilters() {
    return Boolean(state.deviceSearch.trim()) || state.devicePlatformFilter !== "All" || state.deviceVendorFilter !== "All";
  }

  function renderDeviceRows() {
    const filtered = state.devicesPage.items;
    if (!filtered.length) {
      if (hasDeviceFilters()) {
        return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-dev-filters",
        })}</td></tr>`;
      }
      return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
        title: t("static.devices.empty"),
        description: t("static.devices.emptyDesc"),
        actionLabel: t("static.devices.registerBtn"),
        actionAttr: 'data-open-reg-dev="1"',
      })}</td></tr>`;
    }
    return filtered.map((d) => {
      const env = UI.formatDeviceEnv(d);
      return (
        `<tr class="row-clickable" tabindex="0" data-inspect-dev="${esc(d.device_id)}">` +
        `<td><div class="mono font-medium">${esc(d.device_id)}</div><div class="text-xs text-muted">${esc(d.user_id || t("common.anonymous"))}</div></td>` +
        `<td><div>${esc(d.platform)} · <span class="mono text-xs">${esc(d.vendor || t("common.none"))}</span></div><div class="mono text-2xs text-muted truncate max-cell-tok">${esc(d.push_token || t("common.wsOnly"))}</div></td>` +
        `<td><div>${esc(env.primary)}</div><div class="text-2xs text-muted mono truncate max-cell-tok">${esc(env.sub || "—")}</div></td>` +
        `<td>${UI.renderTagsCell(d.tags, 2)}</td>` +
        `<td>${UI.statusBadge(d.status === 1 ? "Active" : "Disabled")}</td>` +
        `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(d.last_active_at))}</td>` +
        '<td class="text-right"><div class="action-group">' +
        `<button type="button" class="btn btn-outline btn-sm" data-test-dev="${esc(d.device_id)}">${esc(t("common.test"))}</button>` +
        `<button type="button" class="btn btn-ghost btn-sm" data-tags-dev="${esc(d.device_id)}">${esc(t("common.tags"))}</button>` +
        `<button type="button" class="btn btn-ghost btn-icon-sm" data-copy-dev="${esc(d.device_id)}" aria-label="${esc(t("static.devices.copyIdTitle"))}">${icon("copy", "ui-icon-xs")}</button>` +
        `<button type="button" class="btn btn-danger btn-icon-sm" data-del-dev="${esc(d.device_id)}" aria-label="${esc(t("common.delete"))}">${icon("trash-2", "ui-icon-xs")}</button>` +
        "</div></td></tr>"
      );
    }).join("");
  }

  function renderDevicesPagination() {
    const ps = state.devicesPage;
    return UI.renderPagination({ id: "devices", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderDevices() {
    return (
      UI.pageHeader(
        t("static.devices.title"),
        esc(t("static.devices.subtitle")),
        `<button type="button" id="btn-refresh-devs" class="btn btn-outline">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
          `<button type="button" id="btn-reg-dev" class="btn btn-primary">${icon("plus", "ui-icon-xs")}${esc(t("static.devices.registerBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (viewLoader.isShowing()
        ? UI.renderSkeleton("skeleton-h-table")
        : UI.renderDeviceAnalyticsCard(state.deviceAnalytics, state.deviceAnalyticsDim, state.devicesPage.items.length) +
          '<div class="card table-card">' +
          '<div class="toolbar">' +
          `<div class="toolbar-left">${UI.searchBox({ id: "inp-dev-search", value: state.deviceSearch, placeholder: t("static.devices.searchPlaceholder"), mono: true })}` +
          `<select id="sel-dev-plat" class="select select-auto" aria-label="${esc(t("common.platform"))}">` +
          ["All", "ios", "android", "web"].map((p) => `<option value="${p}" ${state.devicePlatformFilter === p ? "selected" : ""}>${esc(p === "All" ? t("common.allPlatforms") : p)}</option>`).join("") +
          "</select>" +
          `<select id="sel-dev-vendor" class="select select-auto" aria-label="${esc(t("common.vendor"))}">` +
          ["All", "none", "apns", "fcm", "webpush", "hms", "xiaomi"].map((v) => `<option value="${v}" ${state.deviceVendorFilter === v ? "selected" : ""}>${esc(v === "All" ? t("common.allVendors") : v)}</option>`).join("") +
          "</select>" +
          resetBtnHtml("btn-reset-dev", hasDeviceFilters()) +
          "</div></div>" +
          '<div class="table-wrap"><table><thead><tr>' +
          `<th>${esc(t("static.devices.colDeviceUser"))}</th><th>${esc(t("static.devices.colPlatformVendor"))}</th><th>${esc(t("devices.colEnv"))}</th><th>${esc(t("common.tags"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("static.devices.colLastActive"))}</th><th class="text-right">${esc(t("common.actions"))}</th>` +
          `</tr></thead><tbody id="devices-tbody">${renderDeviceRows()}</tbody></table></div>` +
          `<div id="devices-pg">${renderDevicesPagination()}</div></div>`)
    );
  }

  function renderTemplateCards() {
    const q = state.templateSearch.toLowerCase();
    const filtered = state.templates.filter((tpl) =>
      !q || tpl.template_code.toLowerCase().includes(q) || (tpl.title_tpl || "").toLowerCase().includes(q)
    );
    if (!filtered.length) {
      return (
        `<div class="card">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: q ? t("common.clearFilters") : "",
          actionId: "btn-clear-tpl-search",
        })}</div>`
      );
    }
    return (
      '<div class="card-grid-2">' +
      filtered.map((tpl) => (
        '<div class="card card-pad flex-col-between">' +
        '<div class="stack-sm">' +
        `<div class="row-start-between"><div><div class="mono text-sm font-semibold">${esc(tpl.template_code)}</div><div class="text-xs text-muted">${esc(t("static.templates.localeLine", { locale: tpl.locale || "en-US" }))}</div></div><span class="badge badge-outline tabular-nums">v${esc(tpl.version || 1)}</span></div>` +
        `<div class="inset-box"><div class="text-xs font-semibold">${esc(tpl.title_tpl)}</div><div class="text-xs text-muted mt-1">${esc(tpl.body_tpl)}</div></div>` +
        "</div>" +
        '<div class="row-between border-top">' +
        `<button type="button" class="btn btn-danger btn-sm" data-del-tpl="${esc(tpl.template_code)}">${esc(t("common.remove"))}</button>` +
        `<button type="button" class="btn btn-outline btn-sm" data-use-tpl="${esc(tpl.template_code)}">${esc(t("static.templates.useBtn"))}</button>` +
        "</div></div>"
      )).join("") +
      "</div>"
    );
  }

  function renderTemplates() {
    return (
      UI.pageHeader(
        t("static.templates.title"),
        esc(t("static.templates.subtitle")),
        UI.searchBox({ id: "inp-tpl-search", value: state.templateSearch, placeholder: t("static.templates.searchPlaceholder") }) +
          `<button type="button" id="btn-new-tpl" class="btn btn-primary">${icon("plus", "ui-icon-xs")}${esc(t("static.templates.newBtn"))}</button>`
      ) +
      `<div id="templates-grid">${renderTemplateCards()}</div>`
    );
  }

  function renderReceiptsAndWS() {
    const wsBadge = state.wsState === "online" ? UI.statusBadge("Online") : UI.statusBadge("Disconnected");
    return (
      UI.pageHeader(
        t("static.receipts.title"),
        esc(t("static.receipts.subtitle")),
        '<div class="tabs" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.receiptsTab === "trace"}" class="tab" data-rcpt-tab="trace" data-active="${state.receiptsTab === "trace"}">${esc(t("static.receipts.tabTrace"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.receiptsTab === "ws"}" class="tab" data-rcpt-tab="ws" data-active="${state.receiptsTab === "ws"}">${esc(t("static.receipts.tabWs"))}</button>` +
          "</div>"
      ) +
      (state.receiptsTab === "trace"
        ? '<div class="stack-lg">' +
          '<div class="card table-card">' +
          '<form id="trace-form" class="toolbar">' +
          `<div class="toolbar-left">${UI.searchBox({ id: "inp-trace-id", value: state.traceMsgId, placeholder: t("static.receipts.msgIdPlaceholder"), mono: true, wide: true })}` +
          `<button type="submit" id="btn-trace-go" class="btn btn-primary"><span class="btn-label">${esc(t("static.receipts.traceBtn"))}</span></button></div>` +
          '<div class="toolbar-right">' +
          `<button type="button" id="btn-report-displayed" class="btn btn-outline btn-sm">${esc(t("static.receipts.reportDisplayed"))}</button>` +
          `<button type="button" id="btn-report-clicked" class="btn btn-outline btn-sm">${esc(t("static.receipts.reportClicked"))}</button>` +
          `<button type="button" id="btn-revoke-msg" class="btn btn-danger btn-sm">${esc(t("static.receipts.revokeBtn"))}</button>` +
          "</div></form>" +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.event"))}</th><th>${esc(t("common.channel"))}</th><th>${esc(t("common.device"))}</th><th class="text-right">${esc(t("common.latency"))}</th><th>${esc(t("common.time"))}</th><th class="text-right">${esc(t("common.json"))}</th></tr></thead><tbody>` +
          (state.traceEvents.length
            ? state.traceEvents.map((ev, i) => (
                `<tr class="row-clickable" tabindex="0" data-trace-json="${i}">` +
                `<td>${UI.statusBadge(ev.event_type)}</td>` +
                `<td class="mono text-xs">${esc(ev.channel || "—")}</td>` +
                `<td class="mono text-xs">${esc(ev.device_id || "—")}</td>` +
                `<td class="text-right mono text-xs tabular-nums">${esc(ev.latency_ms ? ev.latency_ms + "ms" : "—")}</td>` +
                `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(ev.created_at))}</td>` +
                `<td class="text-right"><div class="action-group"><button type="button" class="btn btn-ghost btn-sm" data-trace-json="${i}">${esc(t("common.json"))}</button></div></td></tr>`
              )).join("")
            : `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({ title: t("static.receipts.emptyTrace") })}</td></tr>`) +
          "</tbody></table></div></div>" +
          '<div class="card table-card">' +
          `<div class="toolbar"><span class="card-title">${esc(t("static.receipts.capturedTitle"))}</span>` +
          (state.capturedEvents.length ? `<button type="button" id="btn-clear-captured" class="btn btn-ghost btn-sm">${esc(t("common.clear"))}</button>` : "") +
          "</div>" +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("static.receipts.colMsgId"))}</th><th>${esc(t("static.receipts.colTaskId"))}</th><th>${esc(t("common.event"))}</th><th>${esc(t("common.source"))}</th><th>${esc(t("common.device"))}</th><th>${esc(t("common.time"))}</th><th class="text-right">${esc(t("common.inspect"))}</th></tr></thead><tbody>` +
          (state.capturedEvents.length
            ? state.capturedEvents.map((ev, i) => (
                `<tr class="row-clickable" tabindex="0" data-cap-json="${i}">` +
                `<td class="mono text-xs">${esc(ev.msg_id)}</td>` +
                `<td class="mono text-xs">${esc(ev.task_id)}</td>` +
                `<td>${UI.statusBadge("delivered")}</td>` +
                `<td>${ev.payload?.source ? UI.taskSourceCell(ev.payload.source) : '<span class="text-muted">—</span>'}</td>` +
                `<td class="mono text-xs">${esc(ev.device_id)}</td>` +
                `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(ev.timestamp))}</td>` +
                `<td class="text-right"><div class="action-group"><button type="button" class="btn btn-ghost btn-sm" data-cap-json="${i}">${esc(t("common.json"))}</button></div></td></tr>`
              )).join("")
            : `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({ title: t("static.receipts.emptyCaptured") })}</td></tr>`) +
          "</tbody></table></div></div></div>"
        : '<div class="card-grid-2">' +
          '<div class="card card-pad stack-md">' +
          `<div class="row-between"><h2 class="card-title">${esc(t("static.receipts.wsClientTitle"))}</h2>${wsBadge}</div>` +
          `<p class="card-sub">${th("static.receipts.wsClientDesc", { endpoint: "<code>/ws</code>" })}</p>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label" for="ws-user-inp">${esc(t("common.user"))}</label><input id="ws-user-inp" class="input mono" value="${esc(state.cfg.wsUser)}" /></div>` +
          `<div><label class="field-label" for="ws-dev-inp">${esc(t("common.device"))}</label><input id="ws-dev-inp" class="input mono" value="${esc(state.cfg.wsDevice)}" /></div>` +
          "</div>" +
          '<div class="row-wrap">' +
          `<button type="button" id="btn-ws-connect" class="btn btn-primary btn-sm">${esc(state.wsState === "online" ? t("static.receipts.wsReconnect") : t("static.receipts.wsConnect"))}</button>` +
          `<button type="button" id="btn-ws-disconnect" class="btn btn-outline btn-sm" ${state.wsState !== "online" ? "disabled" : ""}>${esc(t("static.receipts.wsDisconnect"))}</button>` +
          `<button type="button" id="btn-ws-sync" class="btn btn-outline btn-sm">${esc(t("static.receipts.wsSync"))}</button>` +
          "</div>" +
          '<div class="border-top stack-sm">' +
          `<label class="field-label" for="ws-topic-inp">${esc(t("static.receipts.wsSubLabel"))}</label>` +
          `<div class="row"><input id="ws-topic-inp" class="input mono" value="${esc(state.wsTopicDraft)}" /><button type="button" id="btn-ws-sub" class="btn btn-outline">${esc(t("common.subscribe"))}</button></div>` +
          "</div></div>" +
          '<div class="card card-pad stack-sm">' +
          `<div class="row-between"><h2 class="card-title">${esc(t("static.receipts.wsFrameLogTitle"))}</h2><span class="mono text-xs text-muted tabular-nums">last_inbox_seq: ${lastInboxSeq}</span></div>` +
          `<pre id="ws-log-box" class="code-block log-box">${esc(state.wsLogs.join("\n"))}</pre>` +
          "</div></div>")
    );
  }

  function renderSettings() {
    return (
      UI.pageHeader(
        t("static.settings.title"),
        th("static.settings.subtitle", { storage: "<code>localStorage</code>" }),
        `<a class="btn btn-outline" href="/portal/">${icon("external-link", "ui-icon-xs")}${esc(t("static.settings.openPortal"))}</a>`
      ) +
      '<div class="card-grid-2">' +
      '<form id="cfg-form" class="card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("static.settings.hmacTitle"))}</h2>` +
      `<div><label class="field-label" for="cfg-key">${esc(t("common.appKey"))}</label><input id="cfg-key" class="input mono" value="${esc(state.cfg.appKey)}" /></div>` +
      `<div><label class="field-label" for="cfg-secret">${esc(t("static.settings.appSecretLabel"))}</label><input id="cfg-secret" type="password" class="input mono" value="${esc(state.cfg.appSecret)}" /></div>` +
      `<div><label class="field-label" for="cfg-appid">${esc(t("static.settings.appIdLabel"))}</label><input id="cfg-appid" class="input mono" value="${esc(state.cfg.appId)}" placeholder="${esc(t("static.settings.appIdPlaceholder"))}" /></div>` +
      '<div class="row-wrap">' +
      `<button type="submit" id="btn-cfg-save" class="btn btn-primary"><span class="btn-label">${esc(t("static.settings.saveVerify"))}</span></button>` +
      `<button type="button" id="btn-cfg-reset" class="btn btn-outline">${esc(t("static.settings.resetDefaults"))}</button>` +
      "</div></form>" +
      '<div class="card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("static.settings.defaultWsTitle"))}</h2>` +
      `<div><label class="field-label" for="cfg-ws-user">${esc(t("common.user"))}</label><input id="cfg-ws-user" class="input mono" value="${esc(state.cfg.wsUser)}" /></div>` +
      `<div><label class="field-label" for="cfg-ws-dev">${esc(t("common.device"))}</label><input id="cfg-ws-dev" class="input mono" value="${esc(state.cfg.wsDevice)}" /></div>` +
      `<div class="inset-box text-xs text-muted">${th("static.settings.prodNote", {
        portal: `<strong>${esc(t("static.settings.prodNotePortal"))}</strong>`,
        admin: `<strong>${esc(t("static.settings.prodNoteAdmin"))}</strong>`,
      })}</div>` +
      "</div></div>"
    );
  }

  function renderCompose() {
    const c = state.composer;
    const bytes = getPayloadBytes();
    const over = bytes > PAYLOAD_MAX_BYTES;
    const acc = (key, title, sub) => (
      `<button type="button" class="accordion-trigger" data-acc="${key}" aria-expanded="${Boolean(state.openSections[key])}">` +
      `<div class="min-w-0"><div class="text-sm font-medium">${esc(title)}</div><div class="text-xs text-muted truncate">${esc(sub)}</div></div>` +
      icon(state.openSections[key] ? "chevron-up" : "chevron-down", "ui-icon-sm") +
      "</button>"
    );
    const targetSummary =
      c.targetType === "user" ? t("static.compose.targetUsers", { val: c.userIds || "—" }) :
      c.targetType === "device" ? t("static.compose.targetDevices", { val: c.deviceIds || "—" }) :
      c.targetType === "topic" ? t("static.compose.targetTopic", { val: c.topic || "—" }) :
      c.targetType === "tag" ? t("static.compose.targetTag", { val: c.tagAll || c.tagAny || c.tagNot || "all" }) :
      t("static.compose.targetBroadcast");

    const formHtml =
      '<div class="card accordion-group">' +
      '<div class="accordion-section">' +
      acc("payload", t("static.compose.secPayload"), c.title || c.templateCode || t("static.compose.untitled")) +
      (state.openSections.payload
        ? '<div class="accordion-body">' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label" for="c-title">${esc(t("common.title"))}</label><input id="c-title" class="input" value="${esc(c.title)}" /></div>` +
          `<div><label class="field-label" for="c-subtitle">${esc(t("static.compose.subtitleLabel"))}</label><input id="c-subtitle" class="input" value="${esc(c.subtitle)}" /></div>` +
          "</div>" +
          `<div><label class="field-label" for="c-body">${esc(t("common.body"))}</label><textarea id="c-body" class="textarea" rows="2">${esc(c.body)}</textarea></div>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label" for="c-deeplink">${esc(t("static.compose.deepLinkLabel"))}</label><input id="c-deeplink" class="input mono" value="${esc(c.deepLink)}" /></div>` +
          `<div><label class="field-label" for="c-tplcode">${esc(t("static.compose.templateCodeOpt"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="c-tplcode" class="input mono" value="${esc(c.templateCode)}" /></div>` +
          "</div>" +
          `<label class="checkbox-row"><input id="c-chk-img" type="checkbox" ${c.includeImage ? "checked" : ""} /> ${esc(t("static.compose.attachImage"))}</label>` +
          `<div><div class="row-between mb-1"><span class="field-label">${esc(t("static.compose.customExtra"))}</span><button type="button" id="btn-add-extra" class="btn btn-ghost btn-sm">${esc(t("common.add"))}</button></div>` +
          '<div class="stack-sm">' +
          c.extraRows.map((r) => (
            '<div class="kv-editor-row">' +
            `<input class="input mono" data-ekey="${esc(r.id)}" aria-label="${esc(t("common.key"))}" value="${esc(r.key)}" placeholder="${esc(t("common.key"))}" />` +
            `<input class="input mono" data-eval="${esc(r.id)}" aria-label="${esc(t("common.value"))}" value="${esc(r.value)}" placeholder="${esc(t("common.value"))}" />` +
            `<button type="button" class="btn btn-ghost btn-icon" data-edel="${esc(r.id)}" aria-label="${esc(t("common.remove"))}">${icon("trash-2", "ui-icon-xs")}</button>` +
            "</div>"
          )).join("") +
          "</div></div></div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("target", t("static.compose.secTarget"), targetSummary) +
      (state.openSections.target
        ? '<div class="accordion-body">' +
          '<div class="tabs tabs-grid-5" role="tablist">' +
          ["user", "device", "topic", "tag", "broadcast"].map((tt) => (
            `<button type="button" role="tab" aria-selected="${c.targetType === tt}" class="tab" data-t-type="${tt}" data-active="${c.targetType === tt}">${tt}</button>`
          )).join("") +
          "</div>" +
          (c.targetType === "user"
            ? `<div><label class="field-label" for="c-users">${esc(t("static.compose.userIdsLabel"))}</label><input id="c-users" class="input mono" value="${esc(c.userIds)}" placeholder="user-1, user-2" /></div>`
            : c.targetType === "device"
            ? `<div><label class="field-label" for="c-devices">${esc(t("static.compose.deviceIdsLabel"))}</label><input id="c-devices" class="input mono" value="${esc(c.deviceIds)}" placeholder="dev-1, dev-2" /></div>`
            : c.targetType === "topic"
            ? `<div><label class="field-label" for="c-topic">${esc(t("common.topic"))}</label><input id="c-topic" class="input mono" value="${esc(c.topic)}" placeholder="order-updates" /></div>`
            : c.targetType === "tag"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label" for="c-tag-all">ALL (AND)</label><input id="c-tag-all" class="input mono" value="${esc(c.tagAll)}" placeholder="vip, pro" /></div>` +
              `<div><label class="field-label" for="c-tag-any">ANY (OR)</label><input id="c-tag-any" class="input mono" value="${esc(c.tagAny)}" placeholder="beta, ios" /></div>` +
              `<div><label class="field-label" for="c-tag-not">NOT</label><input id="c-tag-not" class="input mono" value="${esc(c.tagNot)}" placeholder="muted" /></div>` +
              "</div>"
            : `<p class="text-xs text-muted">${esc(t("static.compose.broadcastNote"))}</p>`) +
          "</div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("delivery", t("static.compose.secDelivery"), t("static.compose.deliverySub", { qos: c.qos, ttl: c.ttlSec })) +
      (state.openSections.delivery
        ? '<div class="accordion-body"><div class="form-grid-2">' +
          `<div><label class="field-label" for="c-qos">${esc(t("static.compose.qosLevelLabel"))}</label><select id="c-qos" class="select"><option value="1" ${Number(c.qos) === 1 ? "selected" : ""}>${esc(t("static.compose.qos1Opt"))}</option><option value="0" ${Number(c.qos) === 0 ? "selected" : ""}>${esc(t("static.compose.qos0Opt"))}</option></select></div>` +
          `<div><label class="field-label" for="c-ttl">${esc(t("static.compose.ttlLabel"))}</label><input id="c-ttl" type="number" min="0" max="2419200" class="input mono tabular-nums" value="${esc(c.ttlSec)}" /></div>` +
          `<div><label class="field-label" for="c-collapse">${esc(t("static.compose.collapseKeyLabel"))}</label><input id="c-collapse" class="input mono" value="${esc(c.collapseKey)}" /></div>` +
          `<div><label class="field-label" for="c-qps">${esc(t("static.compose.rateLimitLabel"))}</label><input id="c-qps" type="number" min="0" class="input mono tabular-nums" value="${esc(c.rateLimitQps)}" /></div>` +
          `<div><label class="field-label" for="c-bizid">${esc(t("static.compose.bizMsgIdLabel"))}</label><input id="c-bizid" class="input mono" value="${esc(c.bizMsgId)}" /></div>` +
          "</div></div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("schedule", t("static.compose.secSchedule"), c.scheduleMode === "now" ? t("static.compose.sendImmediately") : t("static.compose.scheduledSub", { time: c.scheduleAt || t("static.compose.pickTime") })) +
      (state.openSections.schedule
        ? '<div class="accordion-body">' +
          '<div class="tabs" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${c.scheduleMode === "now"}" class="tab" data-sched="now" data-active="${c.scheduleMode === "now"}">${esc(t("static.compose.sendNow"))}</button>` +
          `<button type="button" role="tab" aria-selected="${c.scheduleMode === "scheduled"}" class="tab" data-sched="scheduled" data-active="${c.scheduleMode === "scheduled"}">${esc(t("static.compose.scheduled"))}</button>` +
          "</div>" +
          (c.scheduleMode === "scheduled"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label" for="c-sched-at">${esc(t("static.compose.fireAtLabel"))}</label><input id="c-sched-at" type="datetime-local" class="input mono" value="${esc(c.scheduleAt)}" /></div>` +
              `<label class="checkbox-row"><input id="c-respect-tz" type="checkbox" ${c.respectTimezone ? "checked" : ""} /> ${esc(t("static.compose.respectTimezone"))}</label>` +
              "</div>"
            : "") +
          "</div>"
        : "") +
      "</div></div>";

    const jsonHtml =
      '<div class="card card-pad stack-md">' +
      `<div class="row-between"><label class="text-sm font-medium" for="raw-json-ed">${esc(t("static.compose.rawJsonTitle"))}</label><button type="button" id="btn-copy-json" class="btn btn-outline btn-sm">${esc(t("common.copy"))}</button></div>` +
      `<textarea id="raw-json-ed" class="textarea textarea-code" rows="16">${esc(JSON.stringify(buildPushRequest(), null, 2))}</textarea>` +
      `<div class="row-between"><span class="text-xs text-muted">${esc(t("static.compose.syncsDesc"))}</span><button type="button" id="btn-apply-json" class="btn btn-primary btn-sm">${esc(t("static.compose.applyToForm"))}</button></div>` +
      "</div>";

    const curlHtml =
      '<div class="card card-pad stack-md">' +
      `<div class="row-between"><span class="text-sm font-medium">cURL / HMAC-SHA256</span><button type="button" id="btn-copy-curl" class="btn btn-outline btn-sm">${esc(t("common.copy"))}</button></div>` +
      `<pre class="code-block">${esc(generateCurlSnippet())}</pre>` +
      "</div>";

    return (
      UI.pageHeader(
        t("static.compose.title"),
        esc(t("static.compose.subtitle")),
        '<div class="tabs" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.composerTab === "form"}" class="tab" data-comp-tab="form" data-active="${state.composerTab === "form"}">${esc(t("static.compose.tabForm"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.composerTab === "json"}" class="tab" data-comp-tab="json" data-active="${state.composerTab === "json"}">${esc(t("static.compose.tabJson"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.composerTab === "curl"}" class="tab" data-comp-tab="curl" data-active="${state.composerTab === "curl"}">${esc(t("static.compose.tabCurl"))}</button>` +
          "</div>"
      ) +
      '<div class="compose-grid">' +
      '<div class="stack-lg">' +
      (state.composerTab === "form" ? formHtml : state.composerTab === "json" ? jsonHtml : curlHtml) +
      '<div class="card compose-footer">' +
      `<div class="row"><span id="compose-byte-count" class="mono text-xs tabular-nums ${over ? "text-red font-semibold" : "text-muted"}">${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B</span>` +
      `<progress id="compose-byte-meter" class="byte-meter ${over ? "over" : ""}" value="${Math.min(bytes, PAYLOAD_MAX_BYTES)}" max="${PAYLOAD_MAX_BYTES}"></progress></div>` +
      '<div class="row">' +
      `<button type="button" class="btn btn-outline btn-sm" data-jump="campaigns">${esc(t("common.cancel"))}</button>` +
      `<button type="button" id="btn-review-push" class="btn btn-primary btn-sm" ${over ? "disabled" : ""}>${esc(t("static.compose.reviewPublish"))}</button>` +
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
        title: c.title, subtitle: c.subtitle, body: c.body, deepLink: c.deepLink,
        imageUrl: c.imageUrl, includeImage: c.includeImage, badge: 1,
        platform: state.previewPlatform, expanded: state.previewExpanded,
      }) +
      '<div class="card card-pad stack-sm">' +
      `<div class="row-between"><span class="text-sm font-medium">${esc(t("static.compose.sideWsTitle"))}</span>${UI.statusBadge(state.wsState === "online" ? "Online" : "Disconnected")}</div>` +
      `<p class="text-xs text-muted tabular-nums">${esc(t("static.compose.sideWsShort", { conns: fmt(state.activeConns), seq: lastInboxSeq }))}</p>` +
      '<div class="row">' +
      `<button type="button" id="btn-side-ws" class="btn btn-outline btn-sm">${esc(state.wsState === "online" ? t("static.compose.openWsLog") : t("static.compose.connectWs"))}</button>` +
      `<button type="button" id="btn-side-test" class="btn btn-outline btn-sm">${esc(t("static.compose.quickTestBtn"))}</button>` +
      "</div></div>"
    );
  }

  // ---------- Sheets & Modals ----------
  async function openInspectTaskSheet(taskId) {
    const task = state.tasksPage.items.find((x) => String(x.task_id) === String(taskId))
      || (state.overview.recent_tasks || []).find((x) => String(x.task_id) === String(taskId));
    let funnel = {};
    try { funnel = (await signedFetch("GET", `/v1/tasks/${encodeURIComponent(taskId)}/stats`)).funnel || {}; } catch (_) {}
    const summary = t("static.campaigns.inspectSummary", { clicked: fmt(funnel.clicked || 0), failed: fmt(funnel.failed || 0), revoked: fmt(funnel.revoked || 0) });
    UI.openTaskInspectSheet(t("static.campaigns.inspectTitle", { id: taskId }), task, funnel, summary);
  }

  function openQuickTestModal(prefillTarget, prefillType) {
    if (prefillTarget) state.quickTest.target = prefillTarget;
    if (prefillType) state.quickTest.targetType = prefillType;
    UI.openModal({
      title: t("static.quickTest.modalTitle"),
      bodyHtml:
        '<form id="qt-form" class="stack-md">' +
        '<div class="form-grid-2">' +
        `<div><label class="field-label" for="qt-type">${esc(t("common.targetType"))}</label><select id="qt-type" class="select"><option value="user" ${state.quickTest.targetType === "user" ? "selected" : ""}>${esc(t("static.quickTest.optUser"))}</option><option value="device" ${state.quickTest.targetType === "device" ? "selected" : ""}>${esc(t("static.quickTest.optDevice"))}</option><option value="topic" ${state.quickTest.targetType === "topic" ? "selected" : ""}>${esc(t("static.quickTest.optTopic"))}</option><option value="broadcast" ${state.quickTest.targetType === "broadcast" ? "selected" : ""}>${esc(t("static.quickTest.optBroadcast"))}</option></select></div>` +
        `<div><label class="field-label" for="qt-target">${esc(t("static.quickTest.targetLabel"))}</label><input id="qt-target" class="input mono" value="${esc(state.quickTest.target)}" /></div>` +
        "</div>" +
        `<div><label class="field-label" for="qt-title">${esc(t("common.title"))}</label><input id="qt-title" class="input" value="${esc(state.quickTest.title)}" /></div>` +
        `<div><label class="field-label" for="qt-body">${esc(t("common.body"))}</label><input id="qt-body" class="input" value="${esc(state.quickTest.body)}" /></div>` +
        "</form>" +
        (state.quickTest.lastResult ? `<pre class="code-block code-block-soft">${esc(JSON.stringify(state.quickTest.lastResult, null, 2))}</pre>` : ""),
      footerHtml:
        `<button type="button" id="qt-cancel" class="btn btn-outline btn-sm">${esc(t("common.close"))}</button>` +
        `<button type="submit" form="qt-form" id="qt-send" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("static.quickTest.sendBtn"))}</span></button>`,
      onMount: () => {
        document.getElementById("qt-cancel").addEventListener("click", UI.closeOverlay);
        document.getElementById("qt-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          const tt = document.getElementById("qt-type").value;
          const tg = document.getElementById("qt-target").value.trim();
          const title = document.getElementById("qt-title").value;
          const body = document.getElementById("qt-body").value;
          state.quickTest = { targetType: tt, target: tg, title, body, lastResult: null };
          const req = { target_type: tt, payload: { title, body } };
          if (tt === "user") req.user_ids = [tg];
          if (tt === "device") req.device_ids = [tg];
          if (tt === "topic") req.topic = tg;
          const btn = document.getElementById("qt-send");
          UI.setButtonLoading(btn, true);
          try {
            const res = await signedFetch("POST", "/v1/push", req);
            state.quickTest.lastResult = res;
            UI.closeOverlay();
            UI.toast(t("static.quickTest.acceptedToast"), `task_id=${res.task_id} online=${res.online_sent} offline=${res.offline_sent}`);
            await refreshData();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("static.quickTest.failedToast"), err.message, "error");
          }
        });
      },
    });
  }

  function openRegisterDeviceModal() {
    UI.openModal({
      title: t("static.devices.regTitle"),
      bodyHtml:
        '<form id="rd-form" class="stack-md" novalidate>' +
        '<div class="form-grid-2">' +
        `<div><label class="field-label" for="rd-id">${esc(t("common.device"))}</label><input id="rd-id" class="input mono" placeholder="dev-ios-1" required /></div>` +
        `<div><label class="field-label" for="rd-user">${esc(t("common.user"))}</label><input id="rd-user" class="input mono" placeholder="user-1" /></div>` +
        `<div><label class="field-label" for="rd-plat">${esc(t("common.platform"))}</label><select id="rd-plat" class="select"><option value="ios">ios</option><option value="android">android</option><option value="web">web</option></select></div>` +
        `<div><label class="field-label" for="rd-vendor">${esc(t("common.vendor"))}</label><select id="rd-vendor" class="select"><option value="none">none</option><option value="apns">apns</option><option value="fcm">fcm</option><option value="webpush">webpush</option><option value="hms">hms</option><option value="xiaomi">xiaomi</option></select></div>` +
        "</div>" +
        `<div><label class="field-label" for="rd-tok">${esc(t("static.devices.pushTokenOpt"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="rd-tok" class="input mono" /></div>` +
        `<div><label class="field-label" for="rd-tags">${esc(t("static.devices.tagsComma"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="rd-tags" class="input mono" placeholder="vip, beta" /></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="rd-form" id="m-s" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("common.register"))}</span></button>`,
      onMount: () => {
        const idEl = document.getElementById("rd-id");
        const checkId = UI.validateField(idEl, (v) => v.trim().length > 0, t("common.requiredField"));
        document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
        document.getElementById("rd-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkId()) return idEl.focus();
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            await signedFetch("POST", "/v1/devices", {
              device_id: idEl.value.trim(),
              user_id: document.getElementById("rd-user").value.trim(),
              platform: document.getElementById("rd-plat").value,
              vendor: document.getElementById("rd-vendor").value,
              push_token: document.getElementById("rd-tok").value.trim(),
              tags: splitCSV(document.getElementById("rd-tags").value),
            });
            UI.closeOverlay();
            UI.toast(t("static.devices.regToast"), t("static.devices.regDesc"));
            await refreshData();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("static.devices.regFailed"), err.message, "error");
          }
        });
      },
    });
  }

  // ---------- Row Actions & Partial Updates ----------
  function bindCampaignRowActions() {
    document.querySelectorAll('#campaigns-tbody [data-jump="compose"]').forEach((b) =>
      b.addEventListener("click", () => setView("compose"))
    );
    bindResetBtn("btn-clear-cmp-filters", () => {
      state.campaignSearch = "";
      state.campaignStatusFilter = "All";
      state.campaignSourceFilter = "All";
      UI.resetPageState(state.tasksPage);
      loadTasksPage(false);
    });
    UI.bindClickableRows(document, "tr[data-inspect-task]", (row) => openInspectTaskSheet(row.getAttribute("data-inspect-task")));
    document.querySelectorAll("button[data-inspect-task]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        openInspectTaskSheet(b.getAttribute("data-inspect-task"));
      })
    );
    document.querySelectorAll("[data-dup-task]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        const task = state.tasksPage.items.find((x) => String(x.task_id) === b.getAttribute("data-dup-task"));
        if (!task) return;
        const p = UI.parseJSONSafe(task.payload, {});
        state.composer.title = p.title || "";
        state.composer.body = p.body || "";
        state.composer.deepLink = p.deep_link || "";
        state.composer.targetType = task.target_type || "user";
        state.composer.qos = Number(task.qos || 0);
        setView("compose");
        UI.toast(t("static.campaigns.dupToast"), t("static.campaigns.dupDesc"));
      })
    );
    document.querySelectorAll("[data-cancel-task]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        const id = b.getAttribute("data-cancel-task");
        UI.confirm({
          title: t("confirm.cancelTaskTitle", { id }),
          description: t("confirm.cancelTaskDesc"),
          confirmLabel: t("common.cancel"),
          danger: true,
          onConfirm: async () => {
            try {
              const res = await signedFetch("POST", `/v1/tasks/${encodeURIComponent(id)}/cancel`, {});
              UI.toast(res.cancelled ? t("static.campaigns.cancelledToast") : t("static.campaigns.alreadyCompletedToast"), `task_id=${id}`);
              await refreshData();
            } catch (err) {
              UI.toast(t("static.campaigns.cancelFailed"), err.message, "error");
              throw err;
            }
          },
        });
      })
    );
  }

  function updateCampaignsTable() {
    const tbody = document.getElementById("campaigns-tbody");
    if (tbody) tbody.innerHTML = renderCampaignRows();
    const pg = document.getElementById("campaigns-pg");
    if (pg) pg.innerHTML = renderCampaignsPagination();
    const rb = document.getElementById("btn-reset-cmp");
    if (rb) rb.classList.toggle("hidden", !hasCampaignFilters());
    bindCampaignRowActions();
    UI.bindPageControls("campaigns-pg", state.tasksPage, loadTasksPage);
  }

  function bindDeviceRowActions() {
    document.querySelectorAll("[data-open-reg-dev]").forEach((b) =>
      b.addEventListener("click", openRegisterDeviceModal)
    );
    bindResetBtn("btn-clear-dev-filters", () => {
      state.deviceSearch = "";
      state.devicePlatformFilter = "All";
      state.deviceVendorFilter = "All";
      UI.resetPageState(state.devicesPage);
      loadDevicesPage(false);
    });
    UI.bindClickableRows(document, "tr[data-inspect-dev]", (row) => {
      const d = state.devicesPage.items.find((x) => x.device_id === row.getAttribute("data-inspect-dev"));
      UI.openDeviceDetailsSheet(d);
    });
    document.querySelectorAll("[data-test-dev]").forEach((b) =>
      b.addEventListener("click", (e) => { e.stopPropagation(); openQuickTestModal(b.getAttribute("data-test-dev"), "device"); })
    );
    document.querySelectorAll("[data-copy-dev]").forEach((b) =>
      b.addEventListener("click", (e) => { e.stopPropagation(); UI.copyText(b.getAttribute("data-copy-dev"), t("static.devices.copiedToast")); })
    );
    document.querySelectorAll("[data-tags-dev]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        const id = b.getAttribute("data-tags-dev");
        const d = state.devicesPage.items.find((x) => x.device_id === id);
        UI.openModal({
          title: t("static.devices.editTagsTitle", { id }),
          bodyHtml: `<form id="et-form"><label class="field-label" for="et-tags">${esc(t("static.devices.tagsComma"))}</label><input id="et-tags" class="input mono" value="${esc((d?.tags || []).join(", "))}" /></form>`,
          footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="et-form" id="m-s" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("static.devices.saveTagsBtn"))}</span></button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
            document.getElementById("et-form").addEventListener("submit", async (e) => {
              e.preventDefault();
              const btn = document.getElementById("m-s");
              UI.setButtonLoading(btn, true);
              try {
                await signedFetch("PUT", `/v1/devices/${encodeURIComponent(id)}/tags`, { tags: splitCSV(document.getElementById("et-tags").value) });
                UI.closeOverlay();
                UI.toast(t("static.devices.tagsUpdatedToast"), id);
                await refreshData();
              } catch (err) {
                UI.setButtonLoading(btn, false);
                UI.toast(t("static.devices.tagsFailed"), err.message, "error");
              }
            });
          },
        });
      })
    );
    document.querySelectorAll("[data-del-dev]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        const id = b.getAttribute("data-del-dev");
        UI.confirm({
          title: t("confirm.deleteDeviceTitle", { id }),
          description: t("confirm.deleteDeviceDesc"),
          confirmLabel: t("common.delete"),
          danger: true,
          onConfirm: async () => {
            try {
              await signedFetch("DELETE", `/v1/devices/${encodeURIComponent(id)}`);
              UI.toast(t("static.devices.deletedToast"), id);
              await refreshData();
            } catch (err) {
              UI.toast(t("static.devices.deleteFailed"), err.message, "error");
              throw err;
            }
          },
        });
      })
    );
  }

  function updateDevicesTable() {
    const tbody = document.getElementById("devices-tbody");
    if (tbody) tbody.innerHTML = renderDeviceRows();
    const pg = document.getElementById("devices-pg");
    if (pg) pg.innerHTML = renderDevicesPagination();
    const rb = document.getElementById("btn-reset-dev");
    if (rb) rb.classList.toggle("hidden", !hasDeviceFilters());
    bindDeviceRowActions();
    UI.bindPageControls("devices-pg", state.devicesPage, loadDevicesPage);
  }

  function bindTemplateCardActions() {
    bindResetBtn("btn-clear-tpl-search", () => {
      state.templateSearch = "";
      const inp = document.getElementById("inp-tpl-search");
      if (inp) { inp.value = ""; inp.focus(); }
      updateTemplatesGrid();
    });
    document.querySelectorAll("[data-use-tpl]").forEach((b) =>
      b.addEventListener("click", () => {
        const tpl = state.templates.find((x) => x.template_code === b.getAttribute("data-use-tpl"));
        if (!tpl) return;
        state.composer.templateCode = tpl.template_code;
        state.composer.title = tpl.title_tpl;
        state.composer.body = tpl.body_tpl;
        setView("compose");
        UI.toast(t("static.templates.loadedToast"), tpl.template_code);
      })
    );
    document.querySelectorAll("[data-del-tpl]").forEach((b) =>
      b.addEventListener("click", () => {
        const code = b.getAttribute("data-del-tpl");
        const idx = state.templates.findIndex((x) => x.template_code === code);
        if (idx < 0) return;
        const removed = state.templates[idx];
        state.templates = state.templates.filter((x) => x.template_code !== code);
        saveJson(TPL_KEY, state.templates);
        updateTemplatesGrid();
        UI.toast(t("common.deletedUndo"), code, {
          action: {
            label: t("common.undo"),
            onClick: () => {
              state.templates.splice(idx, 0, removed);
              saveJson(TPL_KEY, state.templates);
              if (state.activeView === "templates") updateTemplatesGrid();
            },
          },
        });
      })
    );
  }

  function updateTemplatesGrid() {
    const grid = document.getElementById("templates-grid");
    if (!grid) return;
    grid.innerHTML = renderTemplateCards();
    bindTemplateCardActions();
  }

  function drawOverviewChart() {
    const canvas = document.getElementById("overview-chart");
    if (!canvas) return;
    if (state.overviewChart === "funnel") {
      UI.drawFunnelChart(canvas, state.overview.funnel_totals || computeFunnelTotals());
    } else {
      UI.drawActivityChart(canvas, state.overview.recent_tasks);
    }
  }

  // ---------- Event Binding ----------
  function bindView() {
    const root = document.getElementById("view-root");
    UI.bindTabKeyboard(root);

    const retryBtn = document.getElementById("btn-retry-load");
    if (retryBtn) retryBtn.addEventListener("click", async () => { await refreshData(); await loadAggregateFunnel(); renderViewContent(); });

    root.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => setView(b.getAttribute("data-jump")))
    );

    if (state.activeView === "overview") {
      document.querySelectorAll("[data-ov-chart]").forEach((b) =>
        b.addEventListener("click", () => { state.overviewChart = b.getAttribute("data-ov-chart"); renderViewContent(); })
      );
      document.querySelectorAll("button.list-row[data-inspect-task]").forEach((b) =>
        b.addEventListener("click", () => openInspectTaskSheet(b.getAttribute("data-inspect-task")))
      );
      const rf = document.getElementById("btn-refresh-ov");
      if (rf) rf.addEventListener("click", async () => { await refreshData(); await loadAggregateFunnel(); renderViewContent(); });
      drawOverviewChart();
    }

    if (state.activeView === "campaigns") {
      const s = document.getElementById("inp-cmp-search");
      if (s) s.addEventListener("input", (e) => {
        state.campaignSearch = e.target.value;
        const rb = document.getElementById("btn-reset-cmp");
        if (rb) rb.classList.toggle("hidden", !hasCampaignFilters());
        debouncedCampaignSearch();
      });
      const srcSel = document.getElementById("sel-cmp-source");
      if (srcSel) srcSel.addEventListener("change", (e) => {
        state.campaignSourceFilter = e.target.value;
        UI.resetPageState(state.tasksPage);
        loadTasksPage(false);
      });
      bindResetBtn("btn-reset-cmp", () => {
        state.campaignSearch = "";
        state.campaignStatusFilter = "All";
        state.campaignSourceFilter = "All";
        UI.resetPageState(state.tasksPage);
        loadTasksPage(false);
      });
      document.querySelectorAll("[data-cmp-filter]").forEach((b) =>
        b.addEventListener("click", () => {
          state.campaignStatusFilter = b.getAttribute("data-cmp-filter");
          UI.resetPageState(state.tasksPage);
          loadTasksPage(false);
        })
      );
      const rf = document.getElementById("btn-refresh-tasks");
      if (rf) rf.addEventListener("click", () => loadTasksPage(false));
      bindCampaignRowActions();
      UI.bindPageControls("campaigns-pg", state.tasksPage, loadTasksPage);
    }

    if (state.activeView === "audiences") {
      document.querySelectorAll("[data-aud-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.audienceTab = b.getAttribute("data-aud-tab"); renderViewContent(); })
      );
      document.querySelectorAll("[data-del-seg]").forEach((b) =>
        b.addEventListener("click", () => {
          const id = b.getAttribute("data-del-seg");
          const idx = state.segments.findIndex((s) => s.id === id);
          if (idx < 0) return;
          const removed = state.segments[idx];
          state.segments = state.segments.filter((s) => s.id !== id);
          saveJson(SEG_KEY, state.segments);
          renderViewContent();
          UI.toast(t("common.deletedUndo"), removed.name, {
            action: {
              label: t("common.undo"),
              onClick: () => {
                state.segments.splice(idx, 0, removed);
                saveJson(SEG_KEY, state.segments);
                if (state.activeView === "audiences") renderViewContent();
              },
            },
          });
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
          setView("compose");
        })
      );
      document.querySelectorAll("[data-send-topic]").forEach((b) =>
        b.addEventListener("click", () => {
          state.composer.targetType = "topic";
          state.composer.topic = b.getAttribute("data-send-topic");
          setView("compose");
        })
      );
      document.querySelectorAll("[data-unsub-topic]").forEach((b) =>
        b.addEventListener("click", () => {
          const tp = b.getAttribute("data-unsub-topic");
          UI.openModal({
            title: t("static.audiences.unsubTitle", { topic: tp }),
            bodyHtml: `<form id="unsub-form"><label class="field-label" for="unsub-u">${esc(t("common.user"))}</label><input id="unsub-u" class="input mono" value="${esc(state.cfg.wsUser)}" required /></form>`,
            footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="unsub-form" id="m-go" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("common.unsubscribe"))}</span></button>`,
            onMount: () => {
              const uEl = document.getElementById("unsub-u");
              const checkU = UI.validateField(uEl, (v) => v.trim().length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
              document.getElementById("unsub-form").addEventListener("submit", async (e) => {
                e.preventDefault();
                if (!checkU()) return uEl.focus();
                const btn = document.getElementById("m-go");
                UI.setButtonLoading(btn, true);
                try {
                  await signedFetch("POST", "/v1/topics/unsubscribe", { user_id: uEl.value.trim(), topics: [tp] });
                  UI.closeOverlay();
                  UI.toast(t("static.audiences.unsubToast"), t("static.audiences.unsubDesc", { topic: tp }));
                } catch (err) {
                  UI.setButtonLoading(btn, false);
                  UI.toast(t("static.audiences.unsubFailed"), err.message, "error");
                }
              });
            },
          });
        })
      );
      const newAud = document.getElementById("btn-new-aud");
      if (newAud) newAud.addEventListener("click", () => {
        if (state.audienceTab === "segments") {
          UI.openModal({
            title: t("static.audiences.createSegTitle"),
            bodyHtml:
              '<form id="ns-form" class="stack-md" novalidate>' +
              `<div><label class="field-label" for="ns-name">${esc(t("static.audiences.segNameLabel"))}</label><input id="ns-name" class="input" placeholder="${esc(t("static.audiences.segNamePlaceholder"))}" required /></div>` +
              `<div><label class="field-label" for="ns-all">${esc(t("static.audiences.segAllLabel"))}</label><input id="ns-all" class="input mono" placeholder="vip, pro" /></div>` +
              `<div><label class="field-label" for="ns-any">${esc(t("static.audiences.segAnyLabel"))}</label><input id="ns-any" class="input mono" placeholder="ios, android" /></div>` +
              `<div><label class="field-label" for="ns-not">${esc(t("static.audiences.segNotLabel"))}</label><input id="ns-not" class="input mono" placeholder="muted" /></div>` +
              "</form>",
            footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="ns-form" id="m-s" class="btn btn-primary btn-sm">${esc(t("static.audiences.saveSegBtn"))}</button>`,
            onMount: () => {
              const nameEl = document.getElementById("ns-name");
              const checkName = UI.validateField(nameEl, (v) => v.trim().length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
              document.getElementById("ns-form").addEventListener("submit", (e) => {
                e.preventDefault();
                if (!checkName()) return nameEl.focus();
                const name = nameEl.value.trim();
                state.segments.unshift({
                  id: "seg_" + Date.now(), name,
                  all: splitCSV(document.getElementById("ns-all").value),
                  any: splitCSV(document.getElementById("ns-any").value),
                  not: splitCSV(document.getElementById("ns-not").value),
                });
                saveJson(SEG_KEY, state.segments);
                UI.closeOverlay();
                renderViewContent();
                UI.toast(t("static.audiences.segSavedToast"), name);
              });
            },
          });
        } else {
          UI.openModal({
            title: t("static.audiences.subTitle"),
            bodyHtml:
              '<form id="sub-form" class="stack-md" novalidate>' +
              `<div><label class="field-label" for="sub-u">${esc(t("common.user"))}</label><input id="sub-u" class="input mono" value="${esc(state.cfg.wsUser)}" required /></div>` +
              `<div><label class="field-label" for="sub-t">${esc(t("static.audiences.topicsLabel"))}</label><input id="sub-t" class="input mono" placeholder="order-updates, alerts" required /></div>` +
              "</form>",
            footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="sub-form" id="m-s" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("common.subscribe"))}</span></button>`,
            onMount: () => {
              const uEl = document.getElementById("sub-u");
              const tEl = document.getElementById("sub-t");
              const checkU = UI.validateField(uEl, (v) => v.trim().length > 0, t("common.requiredField"));
              const checkT = UI.validateField(tEl, (v) => splitCSV(v).length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
              document.getElementById("sub-form").addEventListener("submit", async (e) => {
                e.preventDefault();
                if (!checkU()) return uEl.focus();
                if (!checkT()) return tEl.focus();
                const userId = uEl.value.trim();
                const topics = splitCSV(tEl.value);
                const btn = document.getElementById("m-s");
                UI.setButtonLoading(btn, true);
                try {
                  await signedFetch("POST", "/v1/topics/subscribe", { user_id: userId, topics });
                  topics.forEach((tp) => { if (!state.topics.includes(tp)) state.topics.unshift(tp); });
                  saveJson(TOPIC_KEY, state.topics);
                  UI.closeOverlay();
                  renderViewContent();
                  UI.toast(t("static.audiences.subToast"), `${userId} → ${topics.join(", ")}`);
                } catch (err) {
                  UI.setButtonLoading(btn, false);
                  UI.toast(t("static.audiences.subFailed"), err.message, "error");
                }
              });
            },
          });
        }
      });
    }

    if (state.activeView === "devices") {
      document.querySelectorAll("[data-dev-dim]").forEach((b) =>
        b.addEventListener("click", () => {
          state.deviceAnalyticsDim = b.getAttribute("data-dev-dim");
          renderViewContent();
        })
      );
      const ds = document.getElementById("inp-dev-search");
      if (ds) ds.addEventListener("input", (e) => {
        state.deviceSearch = e.target.value;
        const rb = document.getElementById("btn-reset-dev");
        if (rb) rb.classList.toggle("hidden", !hasDeviceFilters());
        debouncedDeviceSearch();
      });
      const sp = document.getElementById("sel-dev-plat");
      if (sp) sp.addEventListener("change", (e) => {
        state.devicePlatformFilter = e.target.value;
        UI.resetPageState(state.devicesPage);
        loadDevicesPage(true);
      });
      const sv = document.getElementById("sel-dev-vendor");
      if (sv) sv.addEventListener("change", (e) => {
        state.deviceVendorFilter = e.target.value;
        UI.resetPageState(state.devicesPage);
        loadDevicesPage(true);
      });
      bindResetBtn("btn-reset-dev", () => {
        state.deviceSearch = "";
        state.devicePlatformFilter = "All";
        state.deviceVendorFilter = "All";
        UI.resetPageState(state.devicesPage);
        loadDevicesPage(false);
      });
      const rf = document.getElementById("btn-refresh-devs");
      if (rf) rf.addEventListener("click", () => Promise.all([loadDevicesPage(false), loadDeviceAnalytics()]));
      const reg = document.getElementById("btn-reg-dev");
      if (reg) reg.addEventListener("click", openRegisterDeviceModal);
      bindDeviceRowActions();
      UI.bindPageControls("devices-pg", state.devicesPage, loadDevicesPage);
    }

    if (state.activeView === "templates") {
      const s = document.getElementById("inp-tpl-search");
      if (s) s.addEventListener("input", (e) => {
        state.templateSearch = e.target.value;
        updateTemplatesGrid();
      });
      bindTemplateCardActions();
      const nt = document.getElementById("btn-new-tpl");
      if (nt) nt.addEventListener("click", () => {
        UI.openModal({
          title: t("static.templates.modalTitle"),
          bodyHtml:
            '<form id="nt-form" class="stack-md" novalidate>' +
            '<div class="form-grid-2">' +
            `<div><label class="field-label" for="nt-code">${esc(t("static.templates.codeLabel"))}</label><input id="nt-code" class="input mono" placeholder="promo_drop" required /></div>` +
            `<div><label class="field-label" for="nt-loc">${esc(t("common.locale"))}</label><input id="nt-loc" class="input mono" value="en-US" /></div>` +
            "</div>" +
            `<div><label class="field-label" for="nt-title">${esc(t("static.templates.titleLabel"))}</label><input id="nt-title" class="input" placeholder="Hello {{name}}" required /></div>` +
            `<div><label class="field-label" for="nt-body">${esc(t("static.templates.bodyLabel"))}</label><textarea id="nt-body" class="textarea" rows="2"></textarea></div>` +
            "</form>",
          footerHtml: `<button type="button" id="m-c" class="btn btn-outline btn-sm">${esc(t("common.cancel"))}</button><button type="submit" form="nt-form" id="m-s" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("static.templates.upsertBtn"))}</span></button>`,
          onMount: () => {
            const codeEl = document.getElementById("nt-code");
            const titleEl = document.getElementById("nt-title");
            const checkCode = UI.validateField(codeEl, (v) => v.trim().length > 0, t("common.requiredField"));
            const checkTitle = UI.validateField(titleEl, (v) => v.trim().length > 0, t("common.requiredField"));
            document.getElementById("m-c").addEventListener("click", UI.closeOverlay);
            document.getElementById("nt-form").addEventListener("submit", async (e) => {
              e.preventDefault();
              if (!checkCode()) return codeEl.focus();
              if (!checkTitle()) return titleEl.focus();
              const body = {
                template_code: codeEl.value.trim(),
                locale: document.getElementById("nt-loc").value.trim() || "en-US",
                title_tpl: titleEl.value,
                body_tpl: document.getElementById("nt-body").value,
              };
              const btn = document.getElementById("m-s");
              UI.setButtonLoading(btn, true);
              try {
                const res = await signedFetch("POST", "/v1/templates", body);
                state.templates = [Object.assign({}, body, { version: res.version || 1 })].concat(
                  state.templates.filter((x) => x.template_code !== body.template_code)
                );
                saveJson(TPL_KEY, state.templates);
                UI.closeOverlay();
                renderViewContent();
                UI.toast(t("static.templates.savedToast"), `${body.template_code} v${res.version || 1}`);
              } catch (err) {
                UI.setButtonLoading(btn, false);
                UI.toast(t("static.templates.errorToast"), err.message, "error");
              }
            });
          },
        });
      });
    }

    if (state.activeView === "receipts") {
      document.querySelectorAll("[data-rcpt-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.receiptsTab = b.getAttribute("data-rcpt-tab"); renderViewContent(); })
      );
      const tid = document.getElementById("inp-trace-id");
      if (tid) tid.addEventListener("input", (e) => { state.traceMsgId = e.target.value; });
      const traceForm = document.getElementById("trace-form");
      if (traceForm) traceForm.addEventListener("submit", async (e) => {
        e.preventDefault();
        const id = state.traceMsgId.trim();
        if (!id) return tid && tid.focus();
        const btn = document.getElementById("btn-trace-go");
        UI.setButtonLoading(btn, true);
        try {
          const res = await signedFetch("GET", `/v1/messages/${encodeURIComponent(id)}/trace`);
          state.traceEvents = res.events || [];
          renderViewContent();
          UI.toast(t("static.receipts.traceLoaded"), t("static.receipts.traceLoadedDesc", { count: state.traceEvents.length }));
        } catch (err) {
          UI.setButtonLoading(btn, false);
          UI.toast(t("static.receipts.traceFailed"), err.message, "error");
        }
      });
      const sendRcpt = async (eventType) => {
        const id = state.traceMsgId.trim();
        if (!id) return UI.toast(t("static.receipts.msgIdRequired"), t("static.receipts.msgIdRequiredDesc"), "error");
        try {
          await signedFetch("POST", "/v1/receipts", { msg_id: id, device_id: state.cfg.wsDevice, event_type: eventType });
          UI.toast(t("static.receipts.receiptRecorded"), t("static.receipts.receiptRecordedDesc", { eventType, id }));
        } catch (err) { UI.toast(t("static.receipts.receiptFailed"), err.message, "error"); }
      };
      const bd = document.getElementById("btn-report-displayed");
      if (bd) bd.addEventListener("click", () => sendRcpt("displayed"));
      const bc = document.getElementById("btn-report-clicked");
      if (bc) bc.addEventListener("click", () => sendRcpt("clicked"));
      const rv = document.getElementById("btn-revoke-msg");
      if (rv) rv.addEventListener("click", () => {
        const id = state.traceMsgId.trim();
        if (!id) return UI.toast(t("static.receipts.msgIdRequired"), t("static.receipts.msgIdRequiredDesc"), "error");
        UI.confirm({
          title: t("confirm.revokeMsgTitle", { id }),
          description: t("confirm.revokeMsgDesc"),
          confirmLabel: t("static.receipts.revokeBtn"),
          danger: true,
          onConfirm: async () => {
            try {
              await signedFetch("POST", "/v1/push/revoke", { msg_id: id, reason: "console_revoke" });
              UI.toast(t("static.receipts.revokedToast"), id);
            } catch (err) {
              UI.toast(t("static.receipts.revokeFailed"), err.message, "error");
              throw err;
            }
          },
        });
      });
      const cc = document.getElementById("btn-clear-captured");
      if (cc) cc.addEventListener("click", () => { state.capturedEvents = []; renderViewContent(); });

      UI.bindClickableRows(document, "tr[data-trace-json]", (row) => {
        UI.openJsonSheet(t("static.receipts.traceEventTitle"), state.traceEvents[Number(row.getAttribute("data-trace-json"))]);
      });
      document.querySelectorAll("button[data-trace-json]").forEach((b) =>
        b.addEventListener("click", (e) => {
          e.stopPropagation();
          UI.openJsonSheet(t("static.receipts.traceEventTitle"), state.traceEvents[Number(b.getAttribute("data-trace-json"))]);
        })
      );
      UI.bindClickableRows(document, "tr[data-cap-json]", (row) => {
        UI.openJsonSheet(t("static.receipts.capturedFrameTitle"), state.capturedEvents[Number(row.getAttribute("data-cap-json"))]);
      });
      document.querySelectorAll("button[data-cap-json]").forEach((b) =>
        b.addEventListener("click", (e) => {
          e.stopPropagation();
          UI.openJsonSheet(t("static.receipts.capturedFrameTitle"), state.capturedEvents[Number(b.getAttribute("data-cap-json"))]);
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
        if (!ws || ws.readyState !== WebSocket.OPEN) return pushWsLog(t("static.ws.notConnected"));
        ws.send(encodeFrame(CMD.SYNC_REQ, { last_inbox_seq: lastInboxSeq, limit: 50 }));
        pushWsLog(`SEND SYNC_REQ last_inbox_seq=${lastInboxSeq}`);
      });
      const wsSub = document.getElementById("btn-ws-sub");
      if (wsSub) wsSub.addEventListener("click", () => {
        const tp = document.getElementById("ws-topic-inp").value.trim();
        state.wsTopicDraft = tp;
        if (!ws || ws.readyState !== WebSocket.OPEN) return pushWsLog(t("static.ws.notConnected"));
        ws.send(encodeFrame(CMD.SUB_REQ, { topics: [tp] }));
        pushWsLog(`SEND SUB_REQ topic=${tp}`);
      });
    }

    if (state.activeView === "settings") {
      const cfgForm = document.getElementById("cfg-form");
      if (cfgForm) cfgForm.addEventListener("submit", async (e) => {
        e.preventDefault();
        state.cfg.appKey = document.getElementById("cfg-key").value.trim();
        state.cfg.appSecret = document.getElementById("cfg-secret").value;
        state.cfg.appId = document.getElementById("cfg-appid").value.trim();
        state.cfg.wsUser = document.getElementById("cfg-ws-user").value.trim() || "user-1";
        state.cfg.wsDevice = document.getElementById("cfg-ws-dev").value.trim() || "web-console-1";
        saveJson(CFG_KEY, state.cfg);
        const btn = document.getElementById("btn-cfg-save");
        UI.setButtonLoading(btn, true);
        try {
          await signedFetch("GET", "/v1/tasks");
          UI.toast(t("static.settings.verifiedToast"), t("static.settings.verifiedDesc"));
          syncShell();
          await refreshData();
        } catch (err) {
          UI.toast(t("static.settings.verifyFailed"), err.message, "error");
        } finally {
          UI.setButtonLoading(btn, false);
        }
      });
      const rst = document.getElementById("btn-cfg-reset");
      if (rst) rst.addEventListener("click", () => {
        state.cfg = Object.assign({}, DEFAULT_CFG);
        saveJson(CFG_KEY, state.cfg);
        shellLang = "";
        renderAll();
        UI.toast(t("static.settings.resetToast"), t("static.settings.resetDesc"));
      });
    }

    if (state.activeView === "compose") bindCompose();
  }

  function bindCompose() {
    document.querySelectorAll("[data-comp-tab]").forEach((b) =>
      b.addEventListener("click", () => { state.composerTab = b.getAttribute("data-comp-tab"); renderViewContent(); })
    );
    document.querySelectorAll("[data-acc]").forEach((b) =>
      b.addEventListener("click", () => { const k = b.getAttribute("data-acc"); state.openSections[k] = !state.openSections[k]; renderViewContent(); })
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
    if (qos) qos.addEventListener("change", (e) => { state.composer.qos = Number(e.target.value); renderViewContent(); });
    const sa = document.getElementById("c-sched-at");
    if (sa) sa.addEventListener("change", (e) => { state.composer.scheduleAt = e.target.value; });
    const rtz = document.getElementById("c-respect-tz");
    if (rtz) rtz.addEventListener("change", (e) => { state.composer.respectTimezone = e.target.checked; });

    document.querySelectorAll("[data-t-type]").forEach((b) =>
      b.addEventListener("click", () => {
        state.composer.targetType = b.getAttribute("data-t-type");
        if (state.composer.targetType === "broadcast" || state.composer.targetType === "topic") state.composer.qos = 0;
        renderViewContent();
      })
    );
    document.querySelectorAll("[data-sched]").forEach((b) =>
      b.addEventListener("click", () => { state.composer.scheduleMode = b.getAttribute("data-sched"); renderViewContent(); })
    );
    const addEx = document.getElementById("btn-add-extra");
    if (addEx) addEx.addEventListener("click", () => { state.composer.extraRows.push({ id: "e" + Date.now(), key: "", value: "" }); renderViewContent(); });
    document.querySelectorAll("[data-ekey]").forEach((el) =>
      el.addEventListener("input", (e) => { const r = state.composer.extraRows.find((x) => x.id === el.getAttribute("data-ekey")); if (r) r.key = e.target.value; updatePreviewLive(); })
    );
    document.querySelectorAll("[data-eval]").forEach((el) =>
      el.addEventListener("input", (e) => { const r = state.composer.extraRows.find((x) => x.id === el.getAttribute("data-eval")); if (r) r.value = e.target.value; updatePreviewLive(); })
    );
    document.querySelectorAll("[data-edel]").forEach((b) =>
      b.addEventListener("click", () => { state.composer.extraRows = state.composer.extraRows.filter((x) => x.id !== b.getAttribute("data-edel")); renderViewContent(); })
    );
    const cj = document.getElementById("btn-copy-json");
    if (cj) cj.addEventListener("click", () => UI.copyText(document.getElementById("raw-json-ed").value, t("static.compose.jsonCopied")));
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
        renderViewContent();
        UI.toast(t("static.compose.jsonApplied"), t("static.compose.jsonAppliedDesc"));
      } catch (err) { UI.toast(t("static.compose.invalidJson"), err.message, "error"); }
    });
    const cc = document.getElementById("btn-copy-curl");
    if (cc) cc.addEventListener("click", () => UI.copyText(generateCurlSnippet(), t("static.compose.curlCopied")));
    const pub = document.getElementById("btn-review-push");
    if (pub) pub.addEventListener("click", () => {
      const req = buildPushRequest();
      UI.openModal({
        title: t("static.compose.reviewModalTitle"),
        bodyHtml: `<pre class="code-block code-block-soft">${esc(JSON.stringify(req, null, 2))}</pre>`,
        footerHtml: `<button type="button" id="m-b" class="btn btn-outline btn-sm">${esc(t("common.back"))}</button><button type="button" id="m-p" class="btn btn-primary btn-sm"><span class="btn-label">${esc(t("common.publish"))}</span></button>`,
        onMount: () => {
          document.getElementById("m-b").addEventListener("click", UI.closeOverlay);
          document.getElementById("m-p").addEventListener("click", async () => {
            const btn = document.getElementById("m-p");
            UI.setButtonLoading(btn, true);
            try {
              const res = await signedFetch("POST", "/v1/push", req);
              UI.closeOverlay();
              UI.toast(t("static.compose.dispatchedToast"), `task_id=${res.task_id} online=${res.online_sent} offline=${res.offline_sent}`);
              setView("campaigns");
            } catch (err) {
              UI.setButtonLoading(btn, false);
              UI.toast(t("static.compose.publishFailed"), err.message, "error");
            }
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
      if (state.wsState === "online") { state.receiptsTab = "ws"; setView("receipts"); }
      else connectWS();
    });
    const st = document.getElementById("btn-side-test");
    if (st) st.addEventListener("click", () => openQuickTestModal());
    UI.bindTabKeyboard(document.getElementById("compose-right-pane"));
  }

  function updatePreviewLive() {
    const pane = document.getElementById("compose-right-pane");
    if (pane) {
      pane.innerHTML = renderPreviewAndQuickSend();
      bindPreviewEvents();
    }
    const bytes = getPayloadBytes();
    const over = bytes > PAYLOAD_MAX_BYTES;
    const countEl = document.getElementById("compose-byte-count");
    if (countEl) {
      countEl.textContent = `${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B`;
      countEl.className = `mono text-xs tabular-nums ${over ? "text-red font-semibold" : "text-muted"}`;
    }
    const meterEl = document.getElementById("compose-byte-meter");
    if (meterEl) {
      meterEl.value = Math.min(bytes, PAYLOAD_MAX_BYTES);
      meterEl.classList.toggle("over", over);
    }
    const pubBtn = document.getElementById("btn-review-push");
    if (pubBtn) pubBtn.disabled = over;
  }

  function renderViewContent() {
    const root = document.getElementById("view-root");
    if (!root) return;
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

  function renderAll() {
    document.title = t("static.docTitle");
    syncShell();
    renderViewContent();
  }

  UI.initTheme(() => {
    if (state.activeView === "overview") drawOverviewChart();
  });
  UI.syncViewToUrl(state.activeView, true);
  renderAll();
  loadActiveView();
  setInterval(refreshHealth, 5000);
})();
