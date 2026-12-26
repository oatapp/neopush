(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const t = UI.t;
  const th = UI.th;
  const PAYLOAD_MAX_BYTES = 4096;

  UI.initLang(() => renderAll());

  const state = {
    authenticated: false,
    csrfToken: "",
    user: null,
    tenants: [],
    apps: [],
    tenantId: "",
    appId: "",
    activeView: "overview",

    overview: { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] },
    tasks: [],
    devices: [],
    members: [],
    auditLogs: [],
    segments: [
      { id: "seg_vip", name: t("portal.audiences.defaultSegVip"), all: ["vip"], any: [], not: ["muted"] },
      { id: "seg_beta", name: t("portal.audiences.defaultSegBeta"), all: [], any: ["beta"], not: [] },
    ],
    topics: ["order-updates", "security-alerts", "news"],
    templates: [],
    traceMsgId: "",
    traceEvents: [],

    overviewChart: "funnel",
    campaignSearch: "",
    campaignStatusFilter: "All",
    audienceTab: "segments",
    deviceSearch: "",
    devicePlatformFilter: "All",
    teamTab: "members",

    composerTab: "form",
    previewPlatform: "ios",
    previewExpanded: true,
    openSections: { payload: true, target: true, delivery: false, schedule: false },
    composer: {
      bizMsgId: "",
      templateCode: "",
      title: t("portal.compose.defaultTitle"),
      subtitle: t("portal.compose.defaultSubtitle"),
      body: t("portal.compose.defaultBody"),
      deepLink: "neopush://orders/4821",
      includeImage: false,
      imageUrl: UI.SAMPLE_BANNER_SVG,
      extraRows: [{ id: "e1", key: "orderId", value: "4821" }],
      targetType: "user",
      userIds: "user-1",
      deviceIds: "",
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
  };

  function roleLabel(role) {
    const k = "status." + String(role || "").toLowerCase();
    const res = t(k);
    return res === k ? String(role || "") : res;
  }
  function statusFilterLabel(st) {
    if (st === "All") return t("common.all");
    const k = "status." + String(st || "").toLowerCase();
    const res = t(k);
    return res === k ? st : res;
  }
  function currentTenant() {
    return state.tenants.find((tn) => String(tn.tenant_id) === String(state.tenantId)) || null;
  }
  function currentApp() {
    return state.apps.find((a) => String(a.app_id) === String(state.appId)) || null;
  }
  function currentRole() {
    return currentTenant()?.role || "viewer";
  }
  function canOperate() {
    const r = currentRole();
    return r === "owner" || r === "operator";
  }
  function isOwner() {
    return currentRole() === "owner";
  }
  function appBase() {
    return `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps/${encodeURIComponent(state.appId)}`;
  }
  function splitCSV(s) {
    return String(s || "").split(",").map((x) => x.trim()).filter(Boolean);
  }
  function restoreFocus(id, pos) {
    const el = document.getElementById(id);
    if (el) {
      el.focus();
      try { el.setSelectionRange(pos, pos); } catch (_) {}
    }
  }

  async function api(method, path, body) {
    const headers = { "Content-Type": "application/json" };
    if (state.csrfToken && method !== "GET") headers["X-CSRF-Token"] = state.csrfToken;
    const resp = await fetch(path, {
      method,
      credentials: "same-origin",
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
    return data;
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

  function matchTagFilter(dev, seg) {
    const tags = Array.isArray(dev.tags) ? dev.tags : [];
    return (!seg.all.length || seg.all.every((tg) => tags.includes(tg))) &&
      (!seg.any.length || seg.any.some((tg) => tags.includes(tg))) &&
      (!seg.not.length || seg.not.every((tg) => !tags.includes(tg)));
  }

  async function initSession() {
    try {
      const me = await api("GET", "/portal/v1/me");
      state.authenticated = true;
      state.csrfToken = me.csrf_token || "";
      state.user = me;
      state.tenants = me.tenants || [];
      state.tenantId = String(state.tenants[0]?.tenant_id || "");
      await loadApps();
    } catch (_) {
      state.authenticated = false;
      renderAll();
    }
  }

  async function loadApps() {
    if (!state.tenantId) {
      state.apps = [];
      state.appId = "";
      renderAll();
      return;
    }
    const [appRes, memRes, audRes] = await Promise.all([
      api("GET", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps`),
      api("GET", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members`).catch(() => ({ members: [] })),
      api("GET", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/audit-logs`).catch(() => ({ audit_logs: [] })),
    ]);
    state.apps = appRes.apps || [];
    state.members = memRes.members || [];
    state.auditLogs = audRes.audit_logs || [];
    if (!state.apps.some((a) => String(a.app_id) === String(state.appId))) {
      state.appId = String(state.apps[0]?.app_id || "");
    }
    await loadAppData();
  }

  async function loadAppData() {
    if (!state.tenantId || !state.appId) {
      state.overview = { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] };
      state.tasks = [];
      state.devices = [];
      renderAll();
      return;
    }
    const [ov, tRes, dRes] = await Promise.all([
      api("GET", `${appBase()}/overview`).catch(() => ({ device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] })),
      api("GET", `${appBase()}/tasks`).catch(() => ({ tasks: [] })),
      api("GET", `${appBase()}/devices`).catch(() => ({ devices: [] })),
    ]);
    state.overview = ov;
    state.tasks = tRes.tasks || [];
    state.devices = dRes.devices || [];
    renderAll();
  }

  // ---------- Auth View ----------
  function renderAuthView() {
    document.title = t("portal.docTitle");
    const themeLabel = UI.getTheme() === "dark" ? t("shell.themeDark") : t("shell.themeLight");
    document.getElementById("app").innerHTML =
      '<div class="auth-shell">' +
      '<div class="auth-theme-corner">' +
      `<button type="button" id="auth-lang-btn" class="shadcn-btn-outline btn-xs" aria-label="${esc(t("shell.switchLang"))}">${icon("globe", "ui-icon-xs")}<span class="lang-label">${esc(t("shell.langShort"))}</span></button>` +
      `<button type="button" id="auth-theme-btn" class="shadcn-btn-outline btn-xs">${icon("sun-moon", "ui-icon-xs")}<span class="theme-label">${esc(themeLabel)}</span></button>` +
      "</div>" +
      '<div class="shadcn-card auth-card">' +
      '<div class="auth-brand">' +
      `<div class="brand-mark">${icon("bell")}</div>` +
      `<div><div class="brand-title">NeoPush</div><div class="brand-sub">${esc(t("portal.authSubtitle"))}</div></div>` +
      "</div>" +
      `<h1 class="page-title mb-1">${esc(t("portal.authTitle"))}</h1>` +
      `<p class="text-xs text-muted mb-4">${esc(t("portal.authDesc"))}</p>` +
      '<form id="sso-form" class="stack-md">' +
      `<div><label class="field-label">${esc(t("portal.authTenantSlugLabel"))}</label>` +
      '<input id="sso-tenant" class="shadcn-input" placeholder="acme" /></div>' +
      `<button type="submit" class="shadcn-btn-primary w-full">${esc(t("portal.authSsoBtn"))}</button>` +
      "</form></div></div>";

    document.getElementById("auth-lang-btn").addEventListener("click", UI.toggleLang);
    document.getElementById("auth-theme-btn").addEventListener("click", UI.toggleTheme);
    document.getElementById("sso-form").addEventListener("submit", (e) => {
      e.preventDefault();
      const slug = document.getElementById("sso-tenant").value.trim();
      const q = slug ? `?tenant=${encodeURIComponent(slug)}` : "";
      location.href = `/portal/v1/auth/login${q}`;
    });
  }

  // ---------- Authenticated Views ----------
  function getNavItems() {
    return [
      { id: "overview", label: t("portal.nav.overview"), icon: "layout-grid" },
      { id: "campaigns", label: t("portal.nav.campaigns"), icon: "megaphone", match: ["compose"] },
      { id: "audiences", label: t("portal.nav.audiences"), icon: "users" },
      { id: "devices", label: t("portal.nav.devices"), icon: "smartphone" },
      { id: "templates", label: t("portal.nav.templates"), icon: "layout-template" },
      { id: "traces", label: t("portal.nav.traces"), icon: "receipt" },
      { id: "team", label: t("portal.nav.team"), icon: "shield" },
      { id: "settings", label: t("portal.nav.settings"), icon: "settings" },
    ];
  }

  function renderNoAppNotice() {
    return (
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("portal.noApp.title"))}</h2>` +
      `<p class="text-xs text-muted">${esc(t("portal.noApp.desc"))}</p>` +
      (isOwner() && state.tenantId
        ? `<button type="button" id="btn-empty-new-app" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.noApp.createBtn"))}</button>`
        : "") +
      "</div>"
    );
  }

  function renderOverview() {
    if (!state.appId) return renderNoAppNotice();
    const f = state.overview.funnel_totals || {};
    const accepted = Number(f.accepted || 0);
    const delivered = Number(f.delivered || 0);
    const displayed = Number(f.displayed || 0);
    const clicked = Number(f.clicked || 0);
    const failed = Number(f.failed || 0);
    const revoked = Number(f.revoked || 0);
    const rate = accepted > 0 ? ((delivered / accepted) * 100).toFixed(1) : "0.0";
    const ctr = displayed > 0 ? ((clicked / displayed) * 100).toFixed(1) : "0.0";
    const recent = (state.overview.recent_tasks || state.tasks).slice(0, 4);

    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.overview.title"))}</h1><p class="page-subtitle">${esc(t("portal.overview.subtitle"))}</p></div>` +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-ov-chart="funnel" data-active="${state.overviewChart === "funnel"}">${esc(t("portal.overview.tabFunnel"))}</button>` +
      `<button type="button" class="shadcn-tab" data-ov-chart="tasks" data-active="${state.overviewChart === "tasks"}">${esc(t("portal.overview.tabTasks"))}</button>` +
      "</div></div>" +
      '<div class="kpi-grid">' +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDelivered"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(delivered)}</span><span class="kpi-chip kpi-chip-emerald">${rate}%</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDeliveredFoot", { accepted: fmt(accepted), dispatched: fmt(f.dispatched || 0) }))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDisplayed"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(displayed)}</span><span class="kpi-chip kpi-chip-blue">${esc(t("portal.overview.kpiCtrChip", { ctr }))}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDisplayedFoot", { clicked: fmt(clicked) }))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiFailed"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(failed)}</span><span class="kpi-chip ${failed > 0 ? "kpi-chip-red" : ""}">${esc(t("portal.overview.kpiRevokedChip", { revoked: fmt(revoked) }))}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiFailedFoot"))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDevices"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(state.overview.device_count || state.devices.length)}</span><span class="kpi-chip">${esc(t("portal.overview.kpiTasksChip", { tasks: fmt(state.overview.task_count || state.tasks.length) }))}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDevicesFoot", { role: roleLabel(currentRole()) }))}</p></div>` +
      "</div>" +
      '<div class="overview-grid">' +
      '<div class="shadcn-card card-pad">' +
      `<div class="card-head"><div><h2 class="card-title">${esc(state.overviewChart === "funnel" ? t("portal.overview.chartFunnelTitle") : t("portal.overview.chartTasksTitle"))}</h2><p class="card-sub">${esc(t("portal.overview.chartSub"))}</p></div>` +
      `<button type="button" id="btn-refresh-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button></div>` +
      '<div class="chart-wrap"><canvas id="overview-chart" class="chart-canvas"></canvas></div>' +
      "</div>" +
      '<div class="shadcn-card card-pad flex-col-between">' +
      `<div><div class="card-head"><h2 class="card-title">${esc(t("portal.overview.recentTasks"))}</h2><button type="button" class="shadcn-btn-ghost btn-xs" data-jump="campaigns">${esc(t("common.viewAll"))}</button></div>` +
      '<div class="stack-sm">' +
      (recent.length
        ? recent.map((task) => {
            const p = UI.parseJSONSafe(task.payload, {});
            return (
              '<div class="issue-item">' +
              `<div class="row-between"><span class="font-medium truncate">${esc(p.title || task.template_code || t("portal.overview.taskDefault"))}</span>${UI.statusBadge(task.status)}</div>` +
              `<div class="row-between text-11 text-muted mono"><span>#${esc(task.task_id)}</span><span>${esc(task.target_type)} · QoS ${esc(task.qos)}</span></div></div>`
            );
          }).join("")
        : `<div class="issue-item text-muted">${esc(t("portal.overview.noTasks"))}</div>`) +
      "</div></div>" +
      (canOperate() ? `<button type="button" class="shadcn-btn-primary w-full" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("portal.overview.composeBtn"))}</button>` : "") +
      "</div></div>"
    );
  }

  function renderCampaigns() {
    if (!state.appId) return renderNoAppNotice();
    const q = state.campaignSearch.toLowerCase();
    const filtered = state.tasks.filter((task) => {
      const label = UI.taskStatusLabel(task.status);
      const p = UI.parseJSONSafe(task.payload, {});
      return (state.campaignStatusFilter === "All" || label === state.campaignStatusFilter) &&
        (!q || String(task.task_id).includes(q) || String(task.target_type).toLowerCase().includes(q) || String(p.title || "").toLowerCase().includes(q));
    });
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.campaigns.title"))}</h1><p class="page-subtitle">${th("portal.campaigns.subtitle", { appKey: `<code>${esc(currentApp()?.app_key || "")}</code>` })}</p></div>` +
      '<div class="page-actions">' +
      `<button type="button" id="btn-rf-tasks" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
      (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("portal.campaigns.newBtn"))}</button>` : "") +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-cmp-search" class="shadcn-input input-max-xs" value="${esc(state.campaignSearch)}" placeholder="${esc(t("portal.campaigns.searchPlaceholder"))}" />` +
      '<div class="shadcn-tabs-list">' +
      ["All", "Completed", "Pending", "Running", "Cancelled", "Failed"].map((st) =>
        `<button type="button" class="shadcn-tab" data-cmp-filter="${st}" data-active="${state.campaignStatusFilter === st}">${esc(statusFilterLabel(st))}</button>`
      ).join("") +
      "</div></div>" +
      '<div class="table-wrap"><table><thead><tr>' +
      `<th>${esc(t("portal.campaigns.colTask"))}</th><th>${esc(t("portal.campaigns.colTarget"))}</th><th>${esc(t("common.qos"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("common.created"))}</th><th class="text-right">${esc(t("common.actions"))}</th>` +
      "</tr></thead><tbody>" +
      (filtered.length
        ? filtered.map((task) => {
            const p = UI.parseJSONSafe(task.payload, {});
            const stLabel = UI.taskStatusLabel(task.status);
            return (
              "<tr>" +
              `<td><div class="font-medium">${esc(p.title || task.template_code || t("portal.campaigns.taskDefault"))}</div><div class="mono text-11 text-muted">${esc(task.task_id)}</div></td>` +
              `<td class="mono text-11 text-muted">${esc(task.target_type)}</td>` +
              `<td><span class="badge badge-outline">QoS ${esc(task.qos)}</span></td>` +
              `<td>${UI.statusBadge(task.status)}</td>` +
              `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(task.created_at))}</td>` +
              '<td class="text-right whitespace-nowrap">' +
              `<button type="button" class="shadcn-btn-ghost btn-xs" data-inspect-task="${esc(task.task_id)}">${esc(t("common.inspect"))}</button>` +
              (canOperate() ? `<button type="button" class="shadcn-btn-ghost btn-xs" data-dup-task="${esc(task.task_id)}">${esc(t("common.duplicate"))}</button>` : "") +
              (canOperate() && stLabel === "Pending" ? `<button type="button" class="shadcn-btn-danger btn-xs" data-cancel-task="${esc(task.task_id)}">${esc(t("common.cancel"))}</button>` : "") +
              "</td></tr>"
            );
          }).join("")
        : `<tr><td colspan="6" class="td-empty">${esc(t("portal.campaigns.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderAudiences() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.audiences.title"))}</h1><p class="page-subtitle">${esc(t("portal.audiences.subtitle"))}</p></div>` +
      '<div class="page-actions">' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-aud-tab="segments" data-active="${state.audienceTab === "segments"}">${esc(t("portal.audiences.tabSegments", { count: state.segments.length }))}</button>` +
      `<button type="button" class="shadcn-tab" data-aud-tab="topics" data-active="${state.audienceTab === "topics"}">${esc(t("portal.audiences.tabTopics", { count: state.topics.length }))}</button>` +
      "</div>" +
      (canOperate() ? `<button type="button" id="btn-new-aud" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(state.audienceTab === "segments" ? t("portal.audiences.newSegment") : t("portal.audiences.subscribeUser"))}</button>` : "") +
      "</div></div>" +
      (state.audienceTab === "segments"
        ? '<div class="card-grid-3">' +
          state.segments.map((seg) => {
            const count = state.devices.filter((d) => matchTagFilter(d, seg)).length;
            return (
              '<div class="shadcn-card card-pad flex-col-between"><div class="stack-sm">' +
              `<div class="text-sm font-semibold">${esc(seg.name)}</div>` +
              `<div class="inset-box mono text-11 text-muted break-all">${esc(JSON.stringify({ all: seg.all, any: seg.any, not: seg.not }))}</div>` +
              '</div><div class="row-between border-top">' +
              `<div><div class="kpi-value">${fmt(count)}</div><div class="text-11 text-muted">${esc(t("portal.audiences.matchingDevices"))}</div></div>` +
              (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-target-seg="${esc(seg.id)}">${esc(t("common.target"))}</button>` : "") +
              "</div></div>"
            );
          }).join("") +
          "</div>"
        : `<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>${esc(t("portal.audiences.colTopic"))}</th><th>${esc(t("portal.audiences.colScope"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody>` +
          state.topics.map((tp) => (
            `<tr><td class="mono font-medium">${esc(tp)}</td><td class="text-muted">${esc(t("portal.audiences.scopeDesc"))}</td><td class="text-right whitespace-nowrap">` +
            (canOperate()
              ? `<button type="button" class="shadcn-btn-outline btn-xs" data-send-topic="${esc(tp)}">${esc(t("common.sendPush"))}</button>` +
                `<button type="button" class="shadcn-btn-ghost btn-xs" data-unsub-topic="${esc(tp)}">${esc(t("common.unsubscribe"))}</button>`
              : `<span class="text-muted">${esc(t("common.readOnly"))}</span>`) +
            "</td></tr>"
          )).join("") +
          "</tbody></table></div></div>")
    );
  }

  function renderDevices() {
    if (!state.appId) return renderNoAppNotice();
    const q = state.deviceSearch.toLowerCase();
    const filtered = state.devices.filter((d) => {
      const mQ = !q || d.device_id.toLowerCase().includes(q) || (d.user_id || "").toLowerCase().includes(q) || (d.push_token || "").toLowerCase().includes(q);
      const mP = state.devicePlatformFilter === "All" || d.platform === state.devicePlatformFilter;
      return mQ && mP;
    });
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.devices.title"))}</h1><p class="page-subtitle">${esc(t("portal.devices.subtitle"))}</p></div>` +
      '<div class="page-actions">' +
      `<button type="button" id="btn-rf-devs" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
      (canOperate() ? `<button type="button" id="btn-reg-dev" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.devices.registerBtn"))}</button>` : "") +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-dev-search" class="shadcn-input input-max-xs mono" value="${esc(state.deviceSearch)}" placeholder="${esc(t("portal.devices.searchPlaceholder"))}" />` +
      '<select id="sel-dev-plat" class="shadcn-select shadcn-select-auto">' +
      ["All", "ios", "android", "web"].map((p) => `<option value="${p}" ${state.devicePlatformFilter === p ? "selected" : ""}>${esc(p === "All" ? t("common.allPlatforms") : p)}</option>`).join("") +
      "</select></div>" +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("portal.devices.colDeviceUser"))}</th><th>${esc(t("portal.devices.colPlatformVendor"))}</th><th>${esc(t("common.tags"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody>` +
      (filtered.length
        ? filtered.map((d) => (
            "<tr>" +
            `<td><div class="mono font-medium">${esc(d.device_id)}</div><div class="text-11 text-muted">${esc(d.user_id || t("common.anonymous"))}</div></td>` +
            `<td><div>${esc(d.platform)} · <span class="mono text-11">${esc(d.vendor || t("common.none"))}</span></div><div class="mono text-11 text-muted truncate max-cell-tok">${esc(d.push_token || t("common.wsOnly"))}</div></td>` +
            `<td><div class="row-wrap">${(d.tags || []).map((tg) => `<span class="badge badge-outline">${esc(tg)}</span>`).join("") || '<span class="text-muted">—</span>'}</div></td>` +
            `<td>${UI.statusBadge(d.status === 1 ? "Active" : "Disabled")}</td>` +
            '<td class="text-right whitespace-nowrap">' +
            (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-test-dev="${esc(d.device_id)}">${esc(t("common.test"))}</button>` : "") +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-copy-dev="${esc(d.device_id)}">${icon("copy", "ui-icon-xs")}</button>` +
            (canOperate() ? `<button type="button" class="shadcn-btn-danger btn-xs" data-del-dev="${esc(d.device_id)}">${icon("trash-2", "ui-icon-xs")}</button>` : "") +
            "</td></tr>"
          )).join("")
        : `<tr><td colspan="5" class="td-empty">${esc(t("portal.devices.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderTemplates() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.templates.title"))}</h1><p class="page-subtitle">${th("portal.templates.subtitle", { endpoint: "<code>POST .../templates</code>" })}</p></div>` +
      (canOperate() ? `<button type="button" id="btn-new-tpl" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.templates.upsertBtn"))}</button>` : "") +
      "</div>" +
      (state.templates.length
        ? '<div class="card-grid-2">' +
          state.templates.map((tpl) => (
            '<div class="shadcn-card card-pad flex-col-between"><div class="stack-sm">' +
            `<div class="row-start-between"><div><div class="mono text-sm font-semibold">${esc(tpl.template_code)}</div><div class="text-11 text-muted">${esc(tpl.locale)}</div></div><span class="badge badge-outline">v${esc(tpl.version || 1)}</span></div>` +
            `<div class="inset-box"><div class="text-xs font-semibold">${esc(tpl.title_tpl)}</div><div class="text-xs text-muted mt-1">${esc(tpl.body_tpl)}</div></div>` +
            `</div><div class="row-between border-top"><span class="text-11 text-muted">${esc(t("portal.templates.savedInApp"))}</span>` +
            (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-use-tpl="${esc(tpl.template_code)}">${esc(t("portal.templates.useBtn"))}</button>` : "") +
            "</div></div>"
          )).join("") +
          "</div>"
        : `<div class="shadcn-card card-pad text-xs text-muted">${th("portal.templates.empty", { btn: `<strong>${esc(t("portal.templates.upsertBtn"))}</strong>` })}</div>`)
    );
  }

  function renderTraces() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.traces.title"))}</h1><p class="page-subtitle">${th("portal.traces.subtitle", { endpoint: "<code>GET .../messages/{msg_id}/trace</code>" })}</p></div>` +
      "</div>" +
      '<div class="shadcn-card card-pad">' +
      '<div class="row-wrap mb-4">' +
      `<input id="inp-trace-id" class="shadcn-input mono input-max-sm" value="${esc(state.traceMsgId)}" placeholder="${esc(t("portal.traces.placeholder"))}" />` +
      `<button type="button" id="btn-trace-go" class="shadcn-btn-primary btn-xs">${esc(t("portal.traces.lookupBtn"))}</button>` +
      "</div>" +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.event"))}</th><th>${esc(t("common.channel"))}</th><th>${esc(t("common.device"))}</th><th>${esc(t("portal.traces.colError"))}</th><th>${esc(t("common.latency"))}</th><th>${esc(t("common.timestamp"))}</th><th class="text-right">${esc(t("common.json"))}</th></tr></thead><tbody>` +
      (state.traceEvents.length
        ? state.traceEvents.map((ev, i) => (
            "<tr>" +
            `<td>${UI.statusBadge(ev.event_type)}</td>` +
            `<td class="mono text-11">${esc(ev.channel || "—")}</td>` +
            `<td class="mono text-11">${esc(ev.device_id || "—")}</td>` +
            `<td class="mono text-11 text-red">${esc(ev.error_code || "—")}</td>` +
            `<td class="mono text-11">${esc(ev.latency_ms ? ev.latency_ms + "ms" : "—")}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(ev.created_at))}</td>` +
            `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-trace-json="${i}">${esc(t("common.json"))}</button></td></tr>`
          )).join("")
        : `<tr><td colspan="7" class="td-empty">${esc(t("portal.traces.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderTeamAndAudit() {
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.team.title"))}</h1><p class="page-subtitle">${th("portal.team.subtitle", { roles: "<code>owner / operator / viewer</code>" })}</p></div>` +
      '<div class="page-actions">' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-team-tab="members" data-active="${state.teamTab === "members"}">${esc(t("portal.team.tabMembers", { count: state.members.length }))}</button>` +
      `<button type="button" class="shadcn-tab" data-team-tab="audit" data-active="${state.teamTab === "audit"}">${esc(t("portal.team.tabAudit", { count: state.auditLogs.length }))}</button>` +
      "</div>" +
      (state.teamTab === "members" && isOwner()
        ? `<button type="button" id="btn-add-member" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.team.addMemberBtn"))}</button>`
        : "") +
      "</div></div>" +
      (state.teamTab === "members"
        ? `<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>${esc(t("portal.team.colUserId"))}</th><th>${esc(t("common.role"))}</th><th>${esc(t("portal.team.colAdded"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody>` +
          (state.members.length
            ? state.members.map((m) => (
                "<tr>" +
                `<td class="mono">${esc(m.user_id)}</td>` +
                `<td>${UI.statusBadge(m.role)}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(m.created_at))}</td>` +
                `<td class="text-right">${isOwner() ? `<button type="button" class="shadcn-btn-danger btn-xs" data-del-member="${esc(m.user_id)}">${esc(t("common.remove"))}</button>` : '<span class="text-muted">—</span>'}</td></tr>`
              )).join("")
            : `<tr><td colspan="4" class="td-empty">${esc(t("portal.team.emptyMembers"))}</td></tr>`) +
          "</tbody></table></div></div>"
        : `<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>${esc(t("portal.team.colAction"))}</th><th>${esc(t("portal.team.colActor"))}</th><th>${esc(t("portal.team.colTarget"))}</th><th>${esc(t("common.time"))}</th></tr></thead><tbody>` +
          (state.auditLogs.length
            ? state.auditLogs.map((l) => (
                "<tr>" +
                `<td class="mono font-medium">${esc(l.action)}</td>` +
                `<td class="mono text-11 text-muted">${esc(l.actor_type)}:${esc(l.actor_id)}</td>` +
                `<td class="mono text-11">${esc(l.target || "—")}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(l.created_at))}</td></tr>`
              )).join("")
            : `<tr><td colspan="4" class="td-empty">${esc(t("portal.team.emptyAudit"))}</td></tr>`) +
          "</tbody></table></div></div>")
    );
  }

  function renderSettings() {
    if (!state.appId) return renderNoAppNotice();
    const app = currentApp();
    const canEdit = canOperate();
    const vendorCards = [
      { id: "fcm", title: t("portal.settings.vendor.fcm.title"), sub: t("portal.settings.vendor.fcm.sub"), btn: t("portal.settings.vendor.fcm.btn") },
      { id: "apns", title: t("portal.settings.vendor.apns.title"), sub: t("portal.settings.vendor.apns.sub"), btn: t("portal.settings.vendor.apns.btn") },
      { id: "webpush", title: t("portal.settings.vendor.webpush.title"), sub: t("portal.settings.vendor.webpush.sub"), btn: t("portal.settings.vendor.webpush.btn") },
      { id: "hms", title: t("portal.settings.vendor.hms.title"), sub: t("portal.settings.vendor.hms.sub"), btn: t("portal.settings.vendor.hms.btn") },
      { id: "xiaomi", title: t("portal.settings.vendor.xiaomi.title"), sub: t("portal.settings.vendor.xiaomi.sub"), btn: t("portal.settings.vendor.xiaomi.btn") },
    ];
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.settings.title"))}</h1><p class="page-subtitle">${esc(t("portal.settings.subtitle"))}</p></div>` +
      (app?.has_vendor_cfg ? UI.statusBadge("Configured") : UI.statusBadge("Pending")) +
      "</div>" +
      '<div class="card-grid-3 mb-4">' +
      vendorCards.map((v) => (
        '<div class="shadcn-card card-pad flex-col-between">' +
        `<div><div class="text-sm font-semibold">${esc(v.title)}</div><p class="text-xs text-muted mt-1">${esc(v.sub)}</p></div>` +
        `<div class="row-between border-top"><span class="text-11 text-muted">${esc(t("portal.settings.writeOnly"))}</span>` +
        (canEdit ? `<button type="button" class="shadcn-btn-outline btn-xs" data-cfg-vendor="${v.id}">${esc(v.btn)}</button>` : `<span class="text-muted text-11">${esc(t("common.readOnly"))}</span>`) +
        "</div></div>"
      )).join("") +
      "</div>" +
      '<div class="card-grid-2">' +
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("portal.settings.webhookTitle"))}</h2>` +
      `<p class="text-xs text-muted">${esc(t("portal.settings.webhookDesc"))}</p>` +
      `<div><label class="field-label">${esc(t("portal.settings.webhookUrlLabel"))}</label><input id="wh-url" class="shadcn-input mono" value="${esc(app?.webhook_url || "")}" placeholder="https://api.example.com/neopush/webhook" /></div>` +
      `<div><label class="field-label">${esc(t("portal.settings.webhookSecretLabel"))}</label><input id="wh-secret" type="password" class="shadcn-input mono" placeholder="${esc(t("portal.settings.webhookSecretPlaceholder"))}" /></div>` +
      (canEdit ? `<button type="button" id="btn-save-wh" class="shadcn-btn-primary btn-xs">${esc(t("portal.settings.saveWebhookBtn"))}</button>` : "") +
      "</div>" +
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("portal.settings.rotationTitle"))}</h2>` +
      `<p class="text-xs text-muted">${esc(t("portal.settings.rotationDesc"))}</p>` +
      '<div class="inset-box stack-sm">' +
      `<div class="cred-kv"><span class="cred-kv-label">app_id</span><span>${esc(app?.app_id || "")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">app_key</span><span>${esc(app?.app_key || "")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">qps_limit</span><span>${fmt(app?.qps_limit || 0)}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">daily_user_cap</span><span>${fmt(app?.daily_user_cap || 0)}</span></div>` +
      "</div>" +
      (isOwner() ? `<button type="button" id="btn-rotate-secret" class="shadcn-btn-outline btn-xs">${icon("key", "ui-icon-xs")}${esc(t("portal.settings.rotateBtn"))}</button>` : `<p class="text-11 text-muted">${esc(t("portal.settings.ownerRequired"))}</p>`) +
      "</div></div>"
    );
  }

  function renderCompose() {
    if (!state.appId) return renderNoAppNotice();
    const c = state.composer;
    const bytes = new TextEncoder().encode(JSON.stringify(buildPushRequest())).length;
    const over = bytes > PAYLOAD_MAX_BYTES;
    const acc = (key, num, title, sub) => (
      `<button type="button" class="accordion-trigger" data-acc="${key}">` +
      `<div class="row min-w-0"><span class="accordion-step">${num}</span>` +
      `<div class="min-w-0"><div class="text-sm font-medium">${esc(title)}</div><div class="text-xs text-muted truncate">${esc(sub)}</div></div></div>` +
      icon(state.openSections[key] ? "chevron-up" : "chevron-down", "ui-icon-sm") +
      "</button>"
    );

    const formHtml =
      '<div class="stack-lg">' +
      '<div class="shadcn-card">' +
      acc("payload", "1", t("portal.compose.secPayload"), c.title || t("portal.compose.untitled")) +
      (state.openSections.payload
        ? '<div class="accordion-body">' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">${esc(t("common.title"))}</label><input id="c-title" class="shadcn-input" value="${esc(c.title)}" /></div>` +
          `<div><label class="field-label">${esc(t("portal.compose.subtitleLabel"))}</label><input id="c-subtitle" class="shadcn-input" value="${esc(c.subtitle)}" /></div>` +
          "</div>" +
          `<div><label class="field-label">${esc(t("common.body"))}</label><textarea id="c-body" class="shadcn-textarea" rows="2">${esc(c.body)}</textarea></div>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">${esc(t("portal.compose.deepLinkLabel"))}</label><input id="c-deeplink" class="shadcn-input mono" value="${esc(c.deepLink)}" /></div>` +
          `<div><label class="field-label">${esc(t("portal.compose.templateCodeLabel"))}</label><input id="c-tplcode" class="shadcn-input mono" value="${esc(c.templateCode)}" /></div>` +
          "</div>" +
          `<label class="shadcn-checkbox-row"><input id="c-chk-img" type="checkbox" ${c.includeImage ? "checked" : ""} /> ${esc(t("portal.compose.attachImage"))}</label>` +
          "</div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("target", "2", t("portal.compose.secTarget"), t("portal.compose.targetSub", { target: c.targetType })) +
      (state.openSections.target
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list tabs-grid-5">' +
          ["user", "device", "topic", "tag", "broadcast"].map((tt) =>
            `<button type="button" class="shadcn-tab" data-t-type="${tt}" data-active="${c.targetType === tt}">${tt}</button>`
          ).join("") +
          "</div>" +
          (c.targetType === "user"
            ? `<div><label class="field-label">${esc(t("portal.compose.userIdsLabel"))}</label><input id="c-users" class="shadcn-input mono" value="${esc(c.userIds)}" /></div>`
            : c.targetType === "device"
            ? `<div><label class="field-label">${esc(t("portal.compose.deviceIdsLabel"))}</label><input id="c-devices" class="shadcn-input mono" value="${esc(c.deviceIds)}" /></div>`
            : c.targetType === "topic"
            ? `<div><label class="field-label">${esc(t("common.topic"))}</label><input id="c-topic" class="shadcn-input mono" value="${esc(c.topic)}" /></div>`
            : c.targetType === "tag"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label">ALL</label><input id="c-tag-all" class="shadcn-input mono" value="${esc(c.tagAll)}" /></div>` +
              `<div><label class="field-label">ANY</label><input id="c-tag-any" class="shadcn-input mono" value="${esc(c.tagAny)}" /></div>` +
              `<div><label class="field-label">NOT</label><input id="c-tag-not" class="shadcn-input mono" value="${esc(c.tagNot)}" /></div></div>`
            : `<div class="inset-box text-xs text-muted">${esc(t("portal.compose.broadcastNote"))}</div>`) +
          "</div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("delivery", "3", t("portal.compose.secDelivery"), t("portal.compose.deliverySub", { qos: c.qos, ttl: c.ttlSec })) +
      (state.openSections.delivery
        ? '<div class="accordion-body"><div class="form-grid-2">' +
          `<div><label class="field-label">${esc(t("common.qos"))}</label><select id="c-qos" class="shadcn-select"><option value="1" ${Number(c.qos) === 1 ? "selected" : ""}>QoS 1</option><option value="0" ${Number(c.qos) === 0 ? "selected" : ""}>QoS 0</option></select></div>` +
          `<div><label class="field-label">${esc(t("portal.compose.ttlLabel"))}</label><input id="c-ttl" type="number" class="shadcn-input mono" value="${esc(c.ttlSec)}" /></div>` +
          `<div><label class="field-label">${esc(t("portal.compose.collapseKeyLabel"))}</label><input id="c-collapse" class="shadcn-input mono" value="${esc(c.collapseKey)}" /></div>` +
          `<div><label class="field-label">${esc(t("portal.compose.rateLimitLabel"))}</label><input id="c-qps" type="number" class="shadcn-input mono" value="${esc(c.rateLimitQps)}" /></div>` +
          "</div></div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("schedule", "4", t("portal.compose.secSchedule"), c.scheduleMode === "now" ? t("portal.compose.sendImmediately") : t("portal.compose.scheduledSub", { time: c.scheduleAt || t("portal.compose.pickTime") })) +
      (state.openSections.schedule
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list">' +
          `<button type="button" class="shadcn-tab" data-sched="now" data-active="${c.scheduleMode === "now"}">${esc(t("portal.compose.sendNow"))}</button>` +
          `<button type="button" class="shadcn-tab" data-sched="scheduled" data-active="${c.scheduleMode === "scheduled"}">${esc(t("portal.compose.scheduled"))}</button>` +
          "</div>" +
          (c.scheduleMode === "scheduled"
            ? `<div class="form-grid-2"><div><label class="field-label">${esc(t("portal.compose.fireAtLabel"))}</label><input id="c-sched-at" type="datetime-local" class="shadcn-input mono" value="${esc(c.scheduleAt)}" /></div><label class="shadcn-checkbox-row"><input id="c-respect-tz" type="checkbox" ${c.respectTimezone ? "checked" : ""} /> ${esc(t("portal.compose.respectTimezone"))}</label></div>`
            : "") +
          "</div>"
        : "") +
      "</div></div>";

    const jsonHtml =
      '<div class="shadcn-card card-pad stack-md">' +
      `<div class="row-between"><span class="text-sm font-medium">${esc(t("portal.compose.rawJsonTitle"))}</span><button type="button" id="btn-copy-json" class="shadcn-btn-outline btn-xs">${esc(t("common.copy"))}</button></div>` +
      `<textarea id="raw-json-ed" class="shadcn-textarea shadcn-textarea-code" rows="15">${esc(JSON.stringify(buildPushRequest(), null, 2))}</textarea>` +
      `<div class="row-between"><span class="text-xs text-muted">${esc(t("portal.compose.syncsWithForm"))}</span><button type="button" id="btn-apply-json" class="shadcn-btn-primary btn-xs">${esc(t("portal.compose.applyToForm"))}</button></div>` +
      "</div>";

    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("portal.compose.title"))}</h1><p class="page-subtitle">${th("portal.compose.subtitle", { appKey: `<code>${esc(currentApp()?.app_key || "")}</code>` })}</p></div>` +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-comp-tab="form" data-active="${state.composerTab === "form"}">${esc(t("portal.compose.tabForm"))}</button>` +
      `<button type="button" class="shadcn-tab" data-comp-tab="json" data-active="${state.composerTab === "json"}">${esc(t("portal.compose.tabJson"))}</button>` +
      "</div></div>" +
      '<div class="compose-grid"><div class="stack-lg">' +
      (state.composerTab === "form" ? formHtml : jsonHtml) +
      '<div class="shadcn-card compose-footer">' +
      `<div class="row"><span class="mono text-xs ${over ? "text-red font-semibold" : "text-muted"}">${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B</span>` +
      `<progress class="byte-meter ${over ? "over" : ""}" value="${Math.min(bytes, PAYLOAD_MAX_BYTES)}" max="${PAYLOAD_MAX_BYTES}"></progress></div>` +
      `<div class="row"><button type="button" class="shadcn-btn-outline btn-xs" data-jump="campaigns">${esc(t("common.cancel"))}</button>` +
      `<button type="button" id="btn-review-push" class="shadcn-btn-primary btn-xs" ${over || !canOperate() ? "disabled" : ""}>${esc(t("portal.compose.reviewPublish"))}</button></div>` +
      '</div></div><div class="compose-right stack-lg" id="compose-right-pane">' +
      UI.renderDevicePreview({
        title: c.title, subtitle: c.subtitle, body: c.body, deepLink: c.deepLink,
        imageUrl: c.imageUrl, includeImage: c.includeImage, badge: 1,
        platform: state.previewPlatform, expanded: state.previewExpanded,
      }) +
      "</div></div>"
    );
  }

  function openQuickTestModal(prefillDevice) {
    if (!state.appId || !canOperate()) return UI.toast(t("portal.quickTest.roleRequired"), t("portal.quickTest.roleRequiredDesc"), "error");
    UI.openModal({
      title: t("portal.quickTest.modalTitle"),
      bodyHtml:
        '<div class="form-grid-2">' +
        `<div><label class="field-label">${esc(t("common.targetType"))}</label><select id="qt-type" class="shadcn-select"><option value="device" ${prefillDevice ? "selected" : ""}>device</option><option value="user" ${!prefillDevice ? "selected" : ""}>user</option><option value="topic">topic</option></select></div>` +
        `<div><label class="field-label">${esc(t("common.target"))}</label><input id="qt-target" class="shadcn-input mono" value="${esc(prefillDevice || "user-1")}" /></div>` +
        "</div>" +
        `<div><label class="field-label">${esc(t("common.title"))}</label><input id="qt-title" class="shadcn-input" value="${esc(t("portal.quickTest.defaultTitle"))}" /></div>` +
        `<div><label class="field-label">${esc(t("common.body"))}</label><input id="qt-body" class="shadcn-input" value="${esc(t("portal.quickTest.defaultBody"))}" /></div>`,
      footerHtml: `<button type="button" id="qt-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="qt-s" class="shadcn-btn-primary btn-xs">${esc(t("portal.quickTest.sendBtn"))}</button>`,
      onMount: () => {
        document.getElementById("qt-c").addEventListener("click", UI.closeModal);
        document.getElementById("qt-s").addEventListener("click", async () => {
          const tt = document.getElementById("qt-type").value;
          const tg = document.getElementById("qt-target").value.trim();
          const body = { target_type: tt, payload: { title: document.getElementById("qt-title").value, body: document.getElementById("qt-body").value } };
          if (tt === "user") body.user_ids = [tg];
          if (tt === "device") body.device_ids = [tg];
          if (tt === "topic") body.topic = tg;
          try {
            const res = await api("POST", `${appBase()}/push`, body);
            UI.closeModal();
            UI.toast(t("portal.quickTest.sentToast"), `task_id=${res.task_id}`);
            await loadAppData();
          } catch (err) { UI.toast(t("portal.quickTest.failedToast"), err.message, "error"); }
        });
      },
    });
  }

  function openNewAppModal() {
    UI.openModal({
      title: t("portal.newApp.modalTitle"),
      bodyHtml:
        `<div><label class="field-label">${esc(t("common.appKey"))}</label><input id="na-key" class="shadcn-input mono" placeholder="acme_mobile_prod" /></div>` +
        `<div><label class="field-label">${esc(t("portal.newApp.displayNameLabel"))}</label><input id="na-name" class="shadcn-input" placeholder="Acme Mobile Prod" /></div>`,
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("portal.newApp.createBtn"))}</button>`,
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("m-s").addEventListener("click", async () => {
          try {
            const res = await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps`, {
              app_key: document.getElementById("na-key").value.trim(),
              name: document.getElementById("na-name").value.trim(),
            });
            UI.closeModal();
            showSecretOnceModal(t("portal.newApp.createdModalTitle"), res.app_secret, `app_id: ${res.app_id}\napp_key: ${res.app_key}`);
            state.appId = String(res.app_id);
            await loadApps();
          } catch (err) { UI.toast(t("portal.newApp.createFailed"), err.message, "error"); }
        });
      },
    });
  }

  function showSecretOnceModal(title, secret, meta) {
    UI.openModal({
      title,
      bodyHtml:
        `<p class="text-xs text-amber">${esc(t("portal.newApp.secretOnceWarning"))}</p>` +
        (meta ? `<pre class="code-block code-block-soft">${esc(meta)}</pre>` : "") +
        `<pre class="code-block">${esc(secret)}</pre>`,
      footerHtml: `<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">${esc(t("common.copySecret"))}</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.done"))}</button>`,
      onMount: () => {
        document.getElementById("m-cp").addEventListener("click", () => UI.copyText(secret, t("portal.newApp.secretCopied")));
        document.getElementById("m-ok").addEventListener("click", UI.closeModal);
      },
    });
  }

  function openVendorModal(vendor) {
    const sample = vendor === "fcm"
      ? { fcm: { project_id: "acme-prod", service_account_json: "{...}" } }
      : vendor === "apns"
      ? { apns: { key_id: "A1B2C3D4E5", team_id: "TEAMID1234", bundle_id: "com.acme.app", private_key_pem: "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----", sandbox: false } }
      : vendor === "webpush"
      ? { webpush: { subject: "mailto:ops@acme.app", vapid_public_key: "", vapid_private_key: "" } }
      : vendor === "hms"
      ? { hms: { app_id: "", client_id: "", client_secret: "" } }
      : { xiaomi: { app_secret: "", package_name: "com.acme.app" } };
    UI.openModal({
      title: t("portal.settings.vendorModalTitle", { vendor: vendor.toUpperCase() }),
      wide: true,
      bodyHtml:
        `<p class="text-xs text-muted">${esc(t("portal.settings.vendorModalDesc"))}</p>` +
        `<textarea id="vc-json" class="shadcn-textarea shadcn-textarea-code" rows="10">${esc(JSON.stringify(sample, null, 2))}</textarea>`,
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("portal.settings.saveEncryptedBtn"))}</button>`,
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("m-s").addEventListener("click", async () => {
          try {
            const parsed = JSON.parse(document.getElementById("vc-json").value);
            await api("PUT", `${appBase()}/vendor-configs`, parsed);
            UI.closeModal();
            UI.toast(t("portal.settings.vendorSavedToast"), t("portal.settings.vendorSavedDesc", { vendor: vendor.toUpperCase() }));
            await loadApps();
          } catch (err) { UI.toast(t("portal.settings.saveFailed"), err.message, "error"); }
        });
      },
    });
  }

  function bindView() {
    document.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => { state.activeView = b.getAttribute("data-jump"); renderAll(); })
    );
    const emptyNew = document.getElementById("btn-empty-new-app");
    if (emptyNew) emptyNew.addEventListener("click", openNewAppModal);

    // Selector sync across desktop sidebar & mobile drawer.
    document.querySelectorAll('[data-sel="tenant"]').forEach((sel) =>
      sel.addEventListener("change", async (e) => {
        state.tenantId = e.target.value;
        state.appId = "";
        await loadApps();
      })
    );
    document.querySelectorAll('[data-sel="app"]').forEach((sel) =>
      sel.addEventListener("change", async (e) => {
        state.appId = e.target.value;
        await loadAppData();
      })
    );
    document.querySelectorAll('[data-action="new-app"]').forEach((b) => b.addEventListener("click", openNewAppModal));
    document.querySelectorAll('[data-action="logout"]').forEach((b) =>
      b.addEventListener("click", async () => {
        await api("POST", "/portal/v1/auth/logout").catch(() => {});
        location.reload();
      })
    );

    if (state.activeView === "overview") {
      document.querySelectorAll("[data-ov-chart]").forEach((b) =>
        b.addEventListener("click", () => { state.overviewChart = b.getAttribute("data-ov-chart"); renderAll(); })
      );
      const rf = document.getElementById("btn-refresh-ov");
      if (rf) rf.addEventListener("click", loadAppData);
      const canvas = document.getElementById("overview-chart");
      if (canvas) {
        const isDark = UI.getTheme() === "dark";
        if (state.overviewChart === "funnel") {
          const f = state.overview.funnel_totals || {};
          UI.drawBarChart(canvas, {
            isDark,
            labels: [
              t("funnel.accepted"),
              t("funnel.dispatched"),
              t("funnel.delivered"),
              t("funnel.displayed"),
              t("funnel.clicked"),
              t("funnel.failed"),
              t("funnel.revoked"),
            ],
            values: [f.accepted, f.dispatched, f.delivered, f.displayed, f.clicked, f.failed, f.revoked].map((x) => Number(x || 0)),
            colors: [isDark ? "#fafafa" : "#18181b", "#3b82f6", "#10b981", "#14b8a6", "#6366f1", "#ef4444", "#f59e0b"],
          });
        } else {
          const map = new Map();
          state.tasks.slice().reverse().forEach((task) => {
            const d = String(task.created_at || "").slice(5, 10) || t("common.today");
            const cur = map.get(d) || { q1: 0, q0: 0 };
            if (Number(task.qos) === 1) cur.q1++; else cur.q0++;
            map.set(d, cur);
          });
          const labels = [...map.keys()];
          UI.drawLineAreaChart(canvas, {
            isDark,
            labels: labels.length ? labels : [t("common.today")],
            datasets: [
              { label: "QoS 1", data: labels.length ? labels.map((l) => map.get(l).q1) : [0], color: isDark ? "#fafafa" : "#18181b", fill: isDark ? "rgba(250,250,250,0.08)" : "rgba(24,24,27,0.08)" },
              { label: "QoS 0", data: labels.length ? labels.map((l) => map.get(l).q0) : [0], color: "#10b981", fill: "rgba(16,185,129,0.1)" },
            ],
          });
        }
      }
    }

    if (state.activeView === "campaigns") {
      const s = document.getElementById("inp-cmp-search");
      if (s) s.addEventListener("input", (e) => { state.campaignSearch = e.target.value; renderAll(); restoreFocus("inp-cmp-search", e.target.value.length); });
      document.querySelectorAll("[data-cmp-filter]").forEach((b) =>
        b.addEventListener("click", () => { state.campaignStatusFilter = b.getAttribute("data-cmp-filter"); renderAll(); })
      );
      const rf = document.getElementById("btn-rf-tasks");
      if (rf) rf.addEventListener("click", loadAppData);
      document.querySelectorAll("[data-inspect-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-inspect-task");
          const task = state.tasks.find((x) => String(x.task_id) === id);
          let funnel = {};
          try { funnel = (await api("GET", `${appBase()}/tasks/${encodeURIComponent(id)}/stats`)).funnel || {}; } catch (_) {}
          UI.openModal({
            title: t("portal.campaigns.inspectTitle", { id }),
            wide: true,
            bodyHtml:
              '<div class="kpi-grid">' +
              ["accepted", "dispatched", "delivered", "displayed"].map((k) =>
                `<div class="shadcn-card card-pad-sm"><div class="kpi-label">${esc(t("funnel." + k))}</div><div class="kpi-value">${fmt(funnel[k] || 0)}</div></div>`
              ).join("") +
              `</div><pre class="code-block code-block-soft">${esc(JSON.stringify(task || {}, null, 2))}</pre>`,
            footerHtml: `<button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.close"))}</button>`,
            onMount: () => document.getElementById("m-ok").addEventListener("click", UI.closeModal),
          });
        })
      );
      document.querySelectorAll("[data-dup-task]").forEach((b) =>
        b.addEventListener("click", () => {
          const task = state.tasks.find((x) => String(x.task_id) === b.getAttribute("data-dup-task"));
          if (!task) return;
          const p = UI.parseJSONSafe(task.payload, {});
          state.composer.title = p.title || "";
          state.composer.body = p.body || "";
          state.composer.targetType = task.target_type || "user";
          state.composer.qos = Number(task.qos || 0);
          state.activeView = "compose";
          renderAll();
        })
      );
      document.querySelectorAll("[data-cancel-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-cancel-task");
          try {
            const res = await api("POST", `${appBase()}/tasks/${encodeURIComponent(id)}/cancel`, {});
            UI.toast(res.cancelled ? t("portal.campaigns.cancelledToast") : t("portal.campaigns.cannotCancelToast"), id);
            await loadAppData();
          } catch (err) { UI.toast(t("portal.campaigns.cancelFailed"), err.message, "error"); }
        })
      );
    }

    if (state.activeView === "audiences") {
      document.querySelectorAll("[data-aud-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.audienceTab = b.getAttribute("data-aud-tab"); renderAll(); })
      );
      document.querySelectorAll("[data-target-seg]").forEach((b) =>
        b.addEventListener("click", () => {
          const seg = state.segments.find((x) => x.id === b.getAttribute("data-target-seg"));
          if (!seg) return;
          state.composer.targetType = "tag";
          state.composer.tagAll = seg.all.join(", ");
          state.composer.tagAny = seg.any.join(", ");
          state.composer.tagNot = seg.not.join(", ");
          state.activeView = "compose";
          renderAll();
        })
      );
      document.querySelectorAll("[data-send-topic]").forEach((b) =>
        b.addEventListener("click", () => { state.composer.targetType = "topic"; state.composer.topic = b.getAttribute("data-send-topic"); state.activeView = "compose"; renderAll(); })
      );
      document.querySelectorAll("[data-unsub-topic]").forEach((b) =>
        b.addEventListener("click", () => {
          const tp = b.getAttribute("data-unsub-topic");
          UI.openModal({
            title: t("portal.audiences.unsubTitle", { topic: tp }),
            bodyHtml: `<div><label class="field-label">${esc(t("common.user"))}</label><input id="u-id" class="shadcn-input mono" placeholder="user-1" /></div>`,
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.unsubscribe"))}</button>`,
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                try {
                  await api("POST", `${appBase()}/topics/unsubscribe`, { user_id: document.getElementById("u-id").value.trim(), topics: [tp] });
                  UI.closeModal();
                  UI.toast(t("portal.audiences.unsubSuccess"), tp);
                } catch (err) { UI.toast(t("portal.audiences.unsubFailed"), err.message, "error"); }
              });
            },
          });
        })
      );
      const na = document.getElementById("btn-new-aud");
      if (na) na.addEventListener("click", () => {
        if (state.audienceTab === "segments") {
          UI.openModal({
            title: t("portal.audiences.newSegTitle"),
            bodyHtml:
              `<div><label class="field-label">${esc(t("common.name"))}</label><input id="ns-name" class="shadcn-input" /></div>` +
              '<div><label class="field-label">ALL</label><input id="ns-all" class="shadcn-input mono" placeholder="vip" /></div>' +
              '<div><label class="field-label">ANY</label><input id="ns-any" class="shadcn-input mono" placeholder="beta, ios" /></div>' +
              '<div><label class="field-label">NOT</label><input id="ns-not" class="shadcn-input mono" placeholder="muted" /></div>',
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.save"))}</button>`,
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", () => {
                const name = document.getElementById("ns-name").value.trim();
                if (!name) return;
                state.segments.unshift({ id: "seg_" + Date.now(), name, all: splitCSV(document.getElementById("ns-all").value), any: splitCSV(document.getElementById("ns-any").value), not: splitCSV(document.getElementById("ns-not").value) });
                UI.closeModal(); renderAll();
              });
            },
          });
        } else {
          UI.openModal({
            title: t("portal.audiences.subModalTitle"),
            bodyHtml:
              `<div><label class="field-label">${esc(t("common.user"))}</label><input id="s-u" class="shadcn-input mono" placeholder="user-1" /></div>` +
              `<div><label class="field-label">${esc(t("portal.audiences.topicsPlaceholder"))}</label><input id="s-t" class="shadcn-input mono" placeholder="order-updates" /></div>`,
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.subscribe"))}</button>`,
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                const topics = splitCSV(document.getElementById("s-t").value);
                try {
                  await api("POST", `${appBase()}/topics/subscribe`, { user_id: document.getElementById("s-u").value.trim(), topics });
                  topics.forEach((tp) => { if (!state.topics.includes(tp)) state.topics.unshift(tp); });
                  UI.closeModal(); renderAll();
                  UI.toast(t("portal.audiences.subSuccess"), topics.join(", "));
                } catch (err) { UI.toast(t("portal.audiences.subFailed"), err.message, "error"); }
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
      const rf = document.getElementById("btn-rf-devs");
      if (rf) rf.addEventListener("click", loadAppData);
      const reg = document.getElementById("btn-reg-dev");
      if (reg) reg.addEventListener("click", () => {
        UI.openModal({
          title: t("portal.devices.regModalTitle"),
          bodyHtml:
            '<div class="form-grid-2">' +
            `<div><label class="field-label">${esc(t("common.device"))}</label><input id="rd-id" class="shadcn-input mono" /></div>` +
            `<div><label class="field-label">${esc(t("common.user"))}</label><input id="rd-u" class="shadcn-input mono" /></div>` +
            `<div><label class="field-label">${esc(t("common.platform"))}</label><select id="rd-p" class="shadcn-select"><option value="ios">ios</option><option value="android">android</option><option value="web">web</option></select></div>` +
            `<div><label class="field-label">${esc(t("common.vendor"))}</label><select id="rd-v" class="shadcn-select"><option value="apns">apns</option><option value="fcm">fcm</option><option value="webpush">webpush</option><option value="hms">hms</option><option value="xiaomi">xiaomi</option><option value="none">none</option></select></div>` +
            `</div><div><label class="field-label">${esc(t("common.pushToken"))}</label><input id="rd-tok" class="shadcn-input mono" /></div>` +
            `<div><label class="field-label">${esc(t("common.tags"))}</label><input id="rd-tags" class="shadcn-input mono" placeholder="vip, beta" /></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.register"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                await api("POST", `${appBase()}/devices`, {
                  device_id: document.getElementById("rd-id").value.trim(),
                  user_id: document.getElementById("rd-u").value.trim(),
                  platform: document.getElementById("rd-p").value,
                  vendor: document.getElementById("rd-v").value,
                  push_token: document.getElementById("rd-tok").value.trim(),
                  tags: splitCSV(document.getElementById("rd-tags").value),
                });
                UI.closeModal(); UI.toast(t("portal.devices.regSuccess"), t("portal.devices.regSuccessDesc")); await loadAppData();
              } catch (err) { UI.toast(t("portal.devices.regFailed"), err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-test-dev]").forEach((b) =>
        b.addEventListener("click", () => openQuickTestModal(b.getAttribute("data-test-dev")))
      );
      document.querySelectorAll("[data-copy-dev]").forEach((b) =>
        b.addEventListener("click", () => UI.copyText(b.getAttribute("data-copy-dev"), t("portal.devices.copiedToast")))
      );
      document.querySelectorAll("[data-del-dev]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-del-dev");
          try { await api("DELETE", `${appBase()}/devices/${encodeURIComponent(id)}`); UI.toast(t("portal.devices.deletedToast"), id); await loadAppData(); }
          catch (err) { UI.toast(t("portal.devices.deleteFailed"), err.message, "error"); }
        })
      );
    }

    if (state.activeView === "templates") {
      const nt = document.getElementById("btn-new-tpl");
      if (nt) nt.addEventListener("click", () => {
        UI.openModal({
          title: t("portal.templates.modalTitle"),
          bodyHtml:
            `<div class="form-grid-2"><div><label class="field-label">${esc(t("portal.templates.codeLabel"))}</label><input id="nt-code" class="shadcn-input mono" /></div><div><label class="field-label">${esc(t("common.locale"))}</label><input id="nt-loc" class="shadcn-input mono" value="en-US" /></div></div>` +
            `<div><label class="field-label">${esc(t("portal.templates.titleLabel"))}</label><input id="nt-title" class="shadcn-input" /></div>` +
            `<div><label class="field-label">${esc(t("portal.templates.bodyLabel"))}</label><textarea id="nt-body" class="shadcn-textarea" rows="2"></textarea></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.save"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              const payload = {
                template_code: document.getElementById("nt-code").value.trim(),
                locale: document.getElementById("nt-loc").value.trim() || "en-US",
                title_tpl: document.getElementById("nt-title").value,
                body_tpl: document.getElementById("nt-body").value,
              };
              try {
                const res = await api("POST", `${appBase()}/templates`, payload);
                state.templates = [Object.assign({}, payload, { version: res.version || 1 })].concat(state.templates.filter((x) => x.template_code !== payload.template_code));
                UI.closeModal(); renderAll(); UI.toast(t("portal.templates.savedToast"), payload.template_code);
              } catch (err) { UI.toast(t("portal.templates.saveFailed"), err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-use-tpl]").forEach((b) =>
        b.addEventListener("click", () => {
          const tpl = state.templates.find((x) => x.template_code === b.getAttribute("data-use-tpl"));
          if (!tpl) return;
          state.composer.templateCode = tpl.template_code;
          state.composer.title = tpl.title_tpl;
          state.composer.body = tpl.body_tpl;
          state.activeView = "compose";
          renderAll();
        })
      );
    }

    if (state.activeView === "traces") {
      const inp = document.getElementById("inp-trace-id");
      if (inp) inp.addEventListener("input", (e) => { state.traceMsgId = e.target.value; });
      const go = document.getElementById("btn-trace-go");
      if (go) go.addEventListener("click", async () => {
        const id = state.traceMsgId.trim();
        if (!id) return;
        try {
          const res = await api("GET", `${appBase()}/messages/${encodeURIComponent(id)}/trace`);
          state.traceEvents = res.events || [];
          renderAll();
        } catch (err) { UI.toast(t("portal.traces.failedToast"), err.message, "error"); }
      });
      document.querySelectorAll("[data-trace-json]").forEach((b) =>
        b.addEventListener("click", () => {
          const j = JSON.stringify(state.traceEvents[Number(b.getAttribute("data-trace-json"))], null, 2);
          UI.openModal({
            title: t("portal.traces.jsonTitle"),
            wide: true,
            bodyHtml: `<pre class="code-block code-block-soft">${esc(j)}</pre>`,
            footerHtml: `<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">${esc(t("common.copy"))}</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.close"))}</button>`,
            onMount: () => {
              document.getElementById("m-cp").addEventListener("click", () => UI.copyText(j));
              document.getElementById("m-ok").addEventListener("click", UI.closeModal);
            },
          });
        })
      );
    }

    if (state.activeView === "team") {
      document.querySelectorAll("[data-team-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.teamTab = b.getAttribute("data-team-tab"); renderAll(); })
      );
      const am = document.getElementById("btn-add-member");
      if (am) am.addEventListener("click", () => {
        UI.openModal({
          title: t("portal.team.modalTitle"),
          bodyHtml:
            `<div><label class="field-label">${esc(t("portal.team.colUserId"))}</label><input id="tm-u" class="shadcn-input mono" /></div>` +
            `<div><label class="field-label">${esc(t("common.role"))}</label><select id="tm-r" class="shadcn-select"><option value="viewer">${esc(roleLabel("viewer"))}</option><option value="operator">${esc(roleLabel("operator"))}</option><option value="owner">${esc(roleLabel("owner"))}</option></select></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("portal.team.saveMemberBtn"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members`, {
                  user_id: document.getElementById("tm-u").value.trim(),
                  role: document.getElementById("tm-r").value,
                });
                UI.closeModal(); UI.toast(t("portal.team.updatedToast"), t("portal.team.updatedDesc")); await loadApps();
              } catch (err) { UI.toast(t("portal.team.updateFailed"), err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-del-member]").forEach((b) =>
        b.addEventListener("click", async () => {
          const uid = b.getAttribute("data-del-member");
          try { await api("DELETE", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members/${encodeURIComponent(uid)}`); UI.toast(t("portal.team.removedToast"), uid); await loadApps(); }
          catch (err) { UI.toast(t("portal.team.removeFailed"), err.message, "error"); }
        })
      );
    }

    if (state.activeView === "settings") {
      document.querySelectorAll("[data-cfg-vendor]").forEach((b) =>
        b.addEventListener("click", () => openVendorModal(b.getAttribute("data-cfg-vendor")))
      );
      const sw = document.getElementById("btn-save-wh");
      if (sw) sw.addEventListener("click", async () => {
        try {
          await api("PUT", `${appBase()}/webhook`, {
            webhook_url: document.getElementById("wh-url").value.trim(),
            webhook_secret: document.getElementById("wh-secret").value,
          });
          document.getElementById("wh-secret").value = "";
          UI.toast(t("portal.settings.webhookUpdatedToast"), t("portal.settings.webhookUpdatedDesc"));
          await loadApps();
        } catch (err) { UI.toast(t("portal.settings.webhookFailedToast"), err.message, "error"); }
      });
      const rs = document.getElementById("btn-rotate-secret");
      if (rs) rs.addEventListener("click", async () => {
        try {
          const res = await api("POST", `${appBase()}/secret/rotate`, { grace_period_sec: 86400 });
          showSecretOnceModal(t("portal.settings.rotatedModalTitle"), res.app_secret, t("portal.settings.prevExpires", { time: UI.formatTime(res.prev_expires_at) }));
        } catch (err) { UI.toast(t("portal.settings.rotationFailed"), err.message, "error"); }
      });
    }

    if (state.activeView === "compose") {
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
      const cj = document.getElementById("btn-copy-json");
      if (cj) cj.addEventListener("click", () => UI.copyText(document.getElementById("raw-json-ed").value, t("portal.compose.jsonCopied")));
      const aj = document.getElementById("btn-apply-json");
      if (aj) aj.addEventListener("click", () => {
        try {
          const p = JSON.parse(document.getElementById("raw-json-ed").value);
          if (p.target_type) state.composer.targetType = p.target_type;
          if (p.payload?.title !== undefined) state.composer.title = p.payload.title;
          if (p.payload?.body !== undefined) state.composer.body = p.payload.body;
          state.composerTab = "form"; renderAll();
        } catch (err) { UI.toast(t("portal.compose.invalidJson"), err.message, "error"); }
      });
      const pub = document.getElementById("btn-review-push");
      if (pub) pub.addEventListener("click", () => {
        const req = buildPushRequest();
        UI.openModal({
          title: t("portal.compose.reviewModalTitle"),
          bodyHtml: `<pre class="code-block code-block-soft">${esc(JSON.stringify(req, null, 2))}</pre>`,
          footerHtml: `<button type="button" id="m-b" class="shadcn-btn-outline btn-xs">${esc(t("common.back"))}</button><button type="button" id="m-p" class="shadcn-btn-primary btn-xs">${esc(t("common.publish"))}</button>`,
          onMount: () => {
            document.getElementById("m-b").addEventListener("click", UI.closeModal);
            document.getElementById("m-p").addEventListener("click", async () => {
              try {
                const res = await api("POST", `${appBase()}/push`, req);
                UI.closeModal(); state.activeView = "campaigns";
                UI.toast(t("portal.compose.pushAccepted"), `task_id=${res.task_id}`);
                await loadAppData();
              } catch (err) { UI.toast(t("portal.compose.publishFailed"), err.message, "error"); }
            });
          },
        });
      });
      bindPreviewEvents();
    }
  }

  function bindPreviewEvents() {
    document.querySelectorAll("[data-preview-plat]").forEach((b) =>
      b.addEventListener("click", () => { state.previewPlatform = b.getAttribute("data-preview-plat"); updatePreviewLive(); })
    );
    const exp = document.getElementById("btn-toggle-expand");
    if (exp) exp.addEventListener("click", () => { state.previewExpanded = !state.previewExpanded; updatePreviewLive(); });
  }

  function updatePreviewLive() {
    const pane = document.getElementById("compose-right-pane");
    if (pane) {
      const c = state.composer;
      pane.innerHTML = UI.renderDevicePreview({
        title: c.title, subtitle: c.subtitle, body: c.body, deepLink: c.deepLink,
        imageUrl: c.imageUrl, includeImage: c.includeImage, badge: 1,
        platform: state.previewPlatform, expanded: state.previewExpanded,
      });
      bindPreviewEvents();
    }
  }

  function renderAll() {
    document.title = t("portal.docTitle");
    if (!state.authenticated) return renderAuthView();
    const labelMap = {
      overview: t("portal.nav.overview"),
      campaigns: t("portal.nav.campaigns"),
      compose: t("portal.bc.compose"),
      audiences: t("portal.nav.audiences"),
      devices: t("portal.nav.devices"),
      templates: t("portal.nav.templates"),
      traces: t("portal.nav.traces"),
      team: t("portal.nav.team"),
      settings: t("portal.nav.settings"),
    };
    const tSel =
      `<select class="shadcn-select text-xs" data-sel="tenant">` +
      (state.tenants.length
        ? state.tenants.map((tn) => `<option value="${esc(tn.tenant_id)}" ${String(tn.tenant_id) === String(state.tenantId) ? "selected" : ""}>${esc(tn.name)} [${esc(roleLabel(tn.role))}]</option>`).join("")
        : `<option value="">${esc(t("portal.noTenants"))}</option>`) +
      "</select>";
    const aSel =
      `<div class="row"><select class="shadcn-select text-xs flex-1" data-sel="app">` +
      (state.apps.length
        ? state.apps.map((a) => `<option value="${esc(a.app_id)}" ${String(a.app_id) === String(state.appId) ? "selected" : ""}>${esc(a.name)}</option>`).join("")
        : `<option value="">${esc(t("portal.noApps"))}</option>`) +
      "</select>" +
      (isOwner() ? `<button type="button" class="shadcn-btn-outline btn-icon" data-action="new-app" title="${esc(t("portal.newAppTitleAttr"))}">${icon("plus", "ui-icon-xs")}</button>` : "") +
      "</div>";

    document.getElementById("app").innerHTML = UI.renderShell({
      brandTitle: "NeoPush",
      brandSubtitle: t("portal.brandSubtitle"),
      brandIcon: "bell",
      navItems: getNavItems(),
      activeView: state.activeView,
      breadcrumb: [currentTenant()?.slug || "tenant", currentApp()?.app_key || "no-app", labelMap[state.activeView] || t("portal.nav.overview")],
      statusText: t("portal.statusRole", { role: roleLabel(currentRole()) }),
      statusTone: "ok",
      showTest: canOperate(),
      showNew: canOperate(),
      sidebarTopHtml: tSel + aSel,
      footerHtml:
        `<div class="text-11 text-muted truncate">${esc(state.user?.email || state.user?.name || "")}</div>` +
        `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-action="logout"><span class="row">${icon("log-out", "ui-icon-xs")}${esc(t("common.signOut"))}</span></button>`,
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
    else if (state.activeView === "traces") root.innerHTML = renderTraces();
    else if (state.activeView === "team") root.innerHTML = renderTeamAndAudit();
    else if (state.activeView === "settings") root.innerHTML = renderSettings();
    else if (state.activeView === "compose") root.innerHTML = renderCompose();
    bindView();
  }

  UI.initTheme(() => { if (state.authenticated && state.activeView === "overview") renderAll(); });
  initSession();
})();
