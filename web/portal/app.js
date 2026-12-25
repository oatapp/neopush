(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const PAYLOAD_MAX_BYTES = 4096;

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
      { id: "seg_vip", name: "VIP Users", all: ["vip"], any: [], not: ["muted"] },
      { id: "seg_beta", name: "Beta Cohort", all: [], any: ["beta"], not: [] },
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
      title: "Your order #4821 has shipped",
      subtitle: "Express Courier · Arriving Tomorrow",
      body: "Tap to track your package and view delivery instructions.",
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

  function currentTenant() {
    return state.tenants.find((t) => String(t.tenant_id) === String(state.tenantId)) || null;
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
    return (!seg.all.length || seg.all.every((t) => tags.includes(t))) &&
      (!seg.any.length || seg.any.some((t) => tags.includes(t))) &&
      (!seg.not.length || seg.not.every((t) => !tags.includes(t)));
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
    const label = UI.getTheme() === "dark" ? "Dark" : "Light";
    document.getElementById("app").innerHTML =
      '<div class="auth-shell">' +
      '<div class="auth-theme-corner">' +
      `<button type="button" id="auth-theme-btn" class="shadcn-btn-outline btn-xs">${icon("sun-moon", "ui-icon-xs")}<span class="theme-label">${label}</span></button>` +
      "</div>" +
      '<div class="shadcn-card auth-card">' +
      '<div class="auth-brand">' +
      `<div class="brand-mark">${icon("bell")}</div>` +
      '<div><div class="brand-title">NeoPush</div><div class="brand-sub">Tenant Portal · OIDC SSO</div></div>' +
      "</div>" +
      '<h1 class="page-title mb-1">Sign in with SSO</h1>' +
      '<p class="text-xs text-muted mb-4">Authenticate via your organization identity provider to manage apps, vendor credentials, and push campaigns.</p>' +
      '<form id="sso-form" class="stack-md">' +
      '<div><label class="field-label">Tenant Slug (optional for default IdP)</label>' +
      '<input id="sso-tenant" class="shadcn-input" placeholder="acme" /></div>' +
      '<button type="submit" class="shadcn-btn-primary w-full">Continue with OIDC SSO</button>' +
      "</form></div></div>";

    document.getElementById("auth-theme-btn").addEventListener("click", UI.toggleTheme);
    document.getElementById("sso-form").addEventListener("submit", (e) => {
      e.preventDefault();
      const slug = document.getElementById("sso-tenant").value.trim();
      const q = slug ? `?tenant=${encodeURIComponent(slug)}` : "";
      location.href = `/portal/v1/auth/login${q}`;
    });
  }

  // ---------- Authenticated Views ----------
  const NAV_ITEMS = [
    { id: "overview", label: "Overview", icon: "layout-grid" },
    { id: "campaigns", label: "Campaigns", icon: "megaphone", match: ["compose"] },
    { id: "audiences", label: "Audiences", icon: "users" },
    { id: "devices", label: "Devices", icon: "smartphone" },
    { id: "templates", label: "Templates", icon: "layout-template" },
    { id: "traces", label: "Traces", icon: "receipt" },
    { id: "team", label: "Team & Audit", icon: "shield" },
    { id: "settings", label: "Settings", icon: "settings" },
  ];

  function renderNoAppNotice() {
    return (
      '<div class="shadcn-card card-pad stack-md">' +
      '<h2 class="card-title">No application selected</h2>' +
      '<p class="text-xs text-muted">Select an application from the sidebar or create a new application (requires tenant owner role).</p>' +
      (isOwner() && state.tenantId
        ? '<button type="button" id="btn-empty-new-app" class="shadcn-btn-primary btn-xs">' + icon("plus", "ui-icon-xs") + "Create Application</button>"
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
      '<div><h1 class="page-title">Overview</h1><p class="page-subtitle">Tenant-isolated delivery telemetry for the selected application.</p></div>' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-ov-chart="funnel" data-active="${state.overviewChart === "funnel"}">5-Stage Funnel</button>` +
      `<button type="button" class="shadcn-tab" data-ov-chart="tasks" data-active="${state.overviewChart === "tasks"}">Task Activity</button>` +
      "</div></div>" +
      '<div class="kpi-grid">' +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Delivered</div><div class="kpi-value-row"><span class="kpi-value">${fmt(delivered)}</span><span class="kpi-chip kpi-chip-emerald">${rate}%</span></div><p class="kpi-foot">${fmt(accepted)} accepted · ${fmt(f.dispatched || 0)} dispatched</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Displayed / Clicked</div><div class="kpi-value-row"><span class="kpi-value">${fmt(displayed)}</span><span class="kpi-chip kpi-chip-blue">${ctr}% CTR</span></div><p class="kpi-foot">${fmt(clicked)} clicks recorded</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Failed / Revoked</div><div class="kpi-value-row"><span class="kpi-value">${fmt(failed)}</span><span class="kpi-chip ${failed > 0 ? "kpi-chip-red" : ""}">${fmt(revoked)} revoked</span></div><p class="kpi-foot">Across recent 20 tasks</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">Active Devices</div><div class="kpi-value-row"><span class="kpi-value">${fmt(state.overview.device_count || state.devices.length)}</span><span class="kpi-chip">${fmt(state.overview.task_count || state.tasks.length)} tasks</span></div><p class="kpi-foot">Role: ${esc(currentRole())}</p></div>` +
      "</div>" +
      '<div class="overview-grid">' +
      '<div class="shadcn-card card-pad">' +
      `<div class="card-head"><div><h2 class="card-title">${state.overviewChart === "funnel" ? "Conversion Funnel" : "Recent Task Volume"}</h2><p class="card-sub">Aggregated across recent tasks</p></div>` +
      `<button type="button" id="btn-refresh-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button></div>` +
      '<div class="chart-wrap"><canvas id="overview-chart" class="chart-canvas"></canvas></div>' +
      "</div>" +
      '<div class="shadcn-card card-pad flex-col-between">' +
      '<div><div class="card-head"><h2 class="card-title">Recent Push Tasks</h2><button type="button" class="shadcn-btn-ghost btn-xs" data-jump="campaigns">View all</button></div>' +
      '<div class="stack-sm">' +
      (recent.length
        ? recent.map((t) => {
            const p = UI.parseJSONSafe(t.payload, {});
            return (
              '<div class="issue-item">' +
              `<div class="row-between"><span class="font-medium truncate">${esc(p.title || t.template_code || "Task")}</span>${UI.statusBadge(t.status)}</div>` +
              `<div class="row-between text-11 text-muted mono"><span>#${esc(t.task_id)}</span><span>${esc(t.target_type)} · QoS ${esc(t.qos)}</span></div></div>`
            );
          }).join("")
        : '<div class="issue-item text-muted">No tasks yet.</div>') +
      "</div></div>" +
      (canOperate() ? `<button type="button" class="shadcn-btn-primary w-full" data-jump="compose">${icon("plus", "ui-icon-xs")}Compose New Push</button>` : "") +
      "</div></div>"
    );
  }

  function renderCampaigns() {
    if (!state.appId) return renderNoAppNotice();
    const q = state.campaignSearch.toLowerCase();
    const filtered = state.tasks.filter((t) => {
      const label = UI.taskStatusLabel(t.status);
      const p = UI.parseJSONSafe(t.payload, {});
      return (state.campaignStatusFilter === "All" || label === state.campaignStatusFilter) &&
        (!q || String(t.task_id).includes(q) || String(t.target_type).toLowerCase().includes(q) || String(p.title || "").toLowerCase().includes(q));
    });
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Campaigns</h1><p class="page-subtitle">Scheduled and dispatched push tasks for <code>' + esc(currentApp()?.app_key || "") + "</code>.</p></div>" +
      '<div class="page-actions">' +
      `<button type="button" id="btn-rf-tasks" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button>` +
      (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-jump="compose">${icon("plus", "ui-icon-xs")}New Campaign</button>` : "") +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-cmp-search" class="shadcn-input input-max-xs" value="${esc(state.campaignSearch)}" placeholder="Search tasks..." />` +
      '<div class="shadcn-tabs-list">' +
      ["All", "Completed", "Pending", "Running", "Cancelled", "Failed"].map((st) =>
        `<button type="button" class="shadcn-tab" data-cmp-filter="${st}" data-active="${state.campaignStatusFilter === st}">${st}</button>`
      ).join("") +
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
              (canOperate() ? `<button type="button" class="shadcn-btn-ghost btn-xs" data-dup-task="${esc(t.task_id)}">Duplicate</button>` : "") +
              (canOperate() && stLabel === "Pending" ? `<button type="button" class="shadcn-btn-danger btn-xs" data-cancel-task="${esc(t.task_id)}">Cancel</button>` : "") +
              "</td></tr>"
            );
          }).join("")
        : '<tr><td colspan="6" class="td-empty">No push tasks found.</td></tr>') +
      "</tbody></table></div></div>"
    );
  }

  function renderAudiences() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Audiences</h1><p class="page-subtitle">TagFilter segments and topic subscriptions scoped to this application.</p></div>' +
      '<div class="page-actions">' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-aud-tab="segments" data-active="${state.audienceTab === "segments"}">Segments (${state.segments.length})</button>` +
      `<button type="button" class="shadcn-tab" data-aud-tab="topics" data-active="${state.audienceTab === "topics"}">Topics (${state.topics.length})</button>` +
      "</div>" +
      (canOperate() ? `<button type="button" id="btn-new-aud" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${state.audienceTab === "segments" ? "New Segment" : "Subscribe User"}</button>` : "") +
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
              `<div><div class="kpi-value">${fmt(count)}</div><div class="text-11 text-muted">Matching devices</div></div>` +
              (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-target-seg="${esc(seg.id)}">Target</button>` : "") +
              "</div></div>"
            );
          }).join("") +
          "</div>"
        : '<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>Topic</th><th>Scope</th><th class="text-right">Actions</th></tr></thead><tbody>' +
          state.topics.map((tp) => (
            `<tr><td class="mono font-medium">${esc(tp)}</td><td class="text-muted">App topic channel</td><td class="text-right whitespace-nowrap">` +
            (canOperate()
              ? `<button type="button" class="shadcn-btn-outline btn-xs" data-send-topic="${esc(tp)}">Send Push</button>` +
                `<button type="button" class="shadcn-btn-ghost btn-xs" data-unsub-topic="${esc(tp)}">Unsubscribe</button>`
              : '<span class="text-muted">read-only</span>') +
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
      '<div><h1 class="page-title">Devices</h1><p class="page-subtitle">Registered endpoints for the selected application.</p></div>' +
      '<div class="page-actions">' +
      `<button type="button" id="btn-rf-devs" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}Refresh</button>` +
      (canOperate() ? `<button type="button" id="btn-reg-dev" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}Register Device</button>` : "") +
      "</div></div>" +
      '<div class="shadcn-card">' +
      '<div class="table-toolbar">' +
      `<input id="inp-dev-search" class="shadcn-input input-max-xs mono" value="${esc(state.deviceSearch)}" placeholder="Search device, user, token..." />` +
      '<select id="sel-dev-plat" class="shadcn-select shadcn-select-auto">' +
      ["All", "ios", "android", "web"].map((p) => `<option value="${p}" ${state.devicePlatformFilter === p ? "selected" : ""}>${p === "All" ? "All Platforms" : p}</option>`).join("") +
      "</select></div>" +
      '<div class="table-wrap"><table><thead><tr><th>Device / User</th><th>Platform &amp; Vendor</th><th>Tags</th><th>Status</th><th class="text-right">Actions</th></tr></thead><tbody>' +
      (filtered.length
        ? filtered.map((d) => (
            "<tr>" +
            `<td><div class="mono font-medium">${esc(d.device_id)}</div><div class="text-11 text-muted">${esc(d.user_id || "anonymous")}</div></td>` +
            `<td><div>${esc(d.platform)} · <span class="mono text-11">${esc(d.vendor || "none")}</span></div><div class="mono text-11 text-muted truncate max-cell-tok">${esc(d.push_token || "WS-only")}</div></td>` +
            `<td><div class="row-wrap">${(d.tags || []).map((t) => `<span class="badge badge-outline">${esc(t)}</span>`).join("") || '<span class="text-muted">—</span>'}</div></td>` +
            `<td>${UI.statusBadge(d.status === 1 ? "Active" : "Disabled")}</td>` +
            '<td class="text-right whitespace-nowrap">' +
            (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-test-dev="${esc(d.device_id)}">Test</button>` : "") +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-copy-dev="${esc(d.device_id)}">${icon("copy", "ui-icon-xs")}</button>` +
            (canOperate() ? `<button type="button" class="shadcn-btn-danger btn-xs" data-del-dev="${esc(d.device_id)}">${icon("trash-2", "ui-icon-xs")}</button>` : "") +
            "</td></tr>"
          )).join("")
        : '<tr><td colspan="5" class="td-empty">No devices registered.</td></tr>') +
      "</tbody></table></div></div>"
    );
  }

  function renderTemplates() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Templates</h1><p class="page-subtitle">Upsert localized push templates via <code>POST .../templates</code>.</p></div>' +
      (canOperate() ? `<button type="button" id="btn-new-tpl" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}Upsert Template</button>` : "") +
      "</div>" +
      (state.templates.length
        ? '<div class="card-grid-2">' +
          state.templates.map((t) => (
            '<div class="shadcn-card card-pad flex-col-between"><div class="stack-sm">' +
            `<div class="row-start-between"><div><div class="mono text-sm font-semibold">${esc(t.template_code)}</div><div class="text-11 text-muted">${esc(t.locale)}</div></div><span class="badge badge-outline">v${esc(t.version || 1)}</span></div>` +
            `<div class="inset-box"><div class="text-xs font-semibold">${esc(t.title_tpl)}</div><div class="text-xs text-muted mt-1">${esc(t.body_tpl)}</div></div>` +
            '</div><div class="row-between border-top"><span class="text-11 text-muted">Saved in app</span>' +
            (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-use-tpl="${esc(t.template_code)}">Use in Composer</button>` : "") +
            "</div></div>"
          )).join("") +
          "</div>"
        : '<div class="shadcn-card card-pad text-xs text-muted">No templates created in this session yet. Click <strong>Upsert Template</strong> to persist one to the server.</div>')
    );
  }

  function renderTraces() {
    if (!state.appId) return renderNoAppNotice();
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Message Traces</h1><p class="page-subtitle">Inspect chronological delivery events via <code>GET .../messages/{msg_id}/trace</code>.</p></div>' +
      "</div>" +
      '<div class="shadcn-card card-pad">' +
      '<div class="row-wrap mb-4">' +
      `<input id="inp-trace-id" class="shadcn-input mono input-max-sm" value="${esc(state.traceMsgId)}" placeholder="64-bit msg_id" />` +
      '<button type="button" id="btn-trace-go" class="shadcn-btn-primary btn-xs">Lookup Trace</button>' +
      "</div>" +
      '<div class="table-wrap"><table><thead><tr><th>Event</th><th>Channel</th><th>Device</th><th>Error</th><th>Latency</th><th>Timestamp</th><th class="text-right">JSON</th></tr></thead><tbody>' +
      (state.traceEvents.length
        ? state.traceEvents.map((ev, i) => (
            "<tr>" +
            `<td>${UI.statusBadge(ev.event_type)}</td>` +
            `<td class="mono text-11">${esc(ev.channel || "—")}</td>` +
            `<td class="mono text-11">${esc(ev.device_id || "—")}</td>` +
            `<td class="mono text-11 text-red">${esc(ev.error_code || "—")}</td>` +
            `<td class="mono text-11">${esc(ev.latency_ms ? ev.latency_ms + "ms" : "—")}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(ev.created_at))}</td>` +
            `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-trace-json="${i}">JSON</button></td></tr>`
          )).join("")
        : '<tr><td colspan="7" class="td-empty">Enter a msg_id to inspect its lifecycle trace.</td></tr>') +
      "</tbody></table></div></div>"
    );
  }

  function renderTeamAndAudit() {
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Team &amp; Audit</h1><p class="page-subtitle">Manage tenant RBAC memberships (<code>owner / operator / viewer</code>) and inspect audit logs.</p></div>' +
      '<div class="page-actions">' +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-team-tab="members" data-active="${state.teamTab === "members"}">Members (${state.members.length})</button>` +
      `<button type="button" class="shadcn-tab" data-team-tab="audit" data-active="${state.teamTab === "audit"}">Audit Logs (${state.auditLogs.length})</button>` +
      "</div>" +
      (state.teamTab === "members" && isOwner()
        ? `<button type="button" id="btn-add-member" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}Add Member</button>`
        : "") +
      "</div></div>" +
      (state.teamTab === "members"
        ? '<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>User ID</th><th>Role</th><th>Added</th><th class="text-right">Action</th></tr></thead><tbody>' +
          (state.members.length
            ? state.members.map((m) => (
                "<tr>" +
                `<td class="mono">${esc(m.user_id)}</td>` +
                `<td>${UI.statusBadge(m.role)}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(m.created_at))}</td>` +
                `<td class="text-right">${isOwner() ? `<button type="button" class="shadcn-btn-danger btn-xs" data-del-member="${esc(m.user_id)}">Remove</button>` : '<span class="text-muted">—</span>'}</td></tr>`
              )).join("")
            : '<tr><td colspan="4" class="td-empty">No members found.</td></tr>') +
          "</tbody></table></div></div>"
        : '<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>Action</th><th>Actor</th><th>Target</th><th>Time</th></tr></thead><tbody>' +
          (state.auditLogs.length
            ? state.auditLogs.map((l) => (
                "<tr>" +
                `<td class="mono font-medium">${esc(l.action)}</td>` +
                `<td class="mono text-11 text-muted">${esc(l.actor_type)}:${esc(l.actor_id)}</td>` +
                `<td class="mono text-11">${esc(l.target || "—")}</td>` +
                `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(l.created_at))}</td></tr>`
              )).join("")
            : '<tr><td colspan="4" class="td-empty">No audit logs recorded.</td></tr>') +
          "</tbody></table></div></div>")
    );
  }

  function renderSettings() {
    if (!state.appId) return renderNoAppNotice();
    const app = currentApp();
    const canEdit = canOperate();
    const vendorCards = [
      { id: "fcm", title: "Android · FCM HTTP v1", sub: "Google Service Account JSON (encrypted at rest)", btn: "Configure FCM" },
      { id: "apns", title: "iOS · Apple APNs (.p8)", sub: "Token-based auth key, Team ID, Bundle ID", btn: "Configure APNs" },
      { id: "webpush", title: "Web Push · VAPID", sub: "ECDSA P-256 subject and key pair", btn: "Configure VAPID" },
      { id: "hms", title: "Huawei · HMS Push Kit", sub: "App ID, Client ID & Client Secret", btn: "Configure HMS" },
      { id: "xiaomi", title: "Xiaomi · MiPush", sub: "App Secret & package name", btn: "Configure MiPush" },
    ];
    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Settings &amp; Credentials</h1><p class="page-subtitle">Write-only encrypted vendor credentials, signed webhooks, and dual-secret rotation.</p></div>' +
      (app?.has_vendor_cfg ? UI.statusBadge("Configured") : UI.statusBadge("Pending")) +
      "</div>" +
      '<div class="card-grid-3 mb-4">' +
      vendorCards.map((v) => (
        '<div class="shadcn-card card-pad flex-col-between">' +
        `<div><div class="text-sm font-semibold">${v.title}</div><p class="text-xs text-muted mt-1">${v.sub}</p></div>` +
        `<div class="row-between border-top"><span class="text-11 text-muted">Write-only</span>` +
        (canEdit ? `<button type="button" class="shadcn-btn-outline btn-xs" data-cfg-vendor="${v.id}">${v.btn}</button>` : '<span class="text-muted text-11">read-only</span>') +
        "</div></div>"
      )).join("") +
      "</div>" +
      '<div class="card-grid-2">' +
      '<div class="shadcn-card card-pad stack-md">' +
      '<h2 class="card-title">Signed Webhook Callback</h2>' +
      '<p class="text-xs text-muted">Receives HMAC-SHA256 signed delivery funnel events with retries and dead-letter logging.</p>' +
      `<div><label class="field-label">Webhook HTTPS URL</label><input id="wh-url" class="shadcn-input mono" value="${esc(app?.webhook_url || "")}" placeholder="https://api.example.com/neopush/webhook" /></div>` +
      '<div><label class="field-label">Webhook Secret (write-only)</label><input id="wh-secret" type="password" class="shadcn-input mono" placeholder="Leave blank to keep existing" /></div>' +
      (canEdit ? '<button type="button" id="btn-save-wh" class="shadcn-btn-primary btn-xs">Save Webhook</button>' : "") +
      "</div>" +
      '<div class="shadcn-card card-pad stack-md">' +
      '<h2 class="card-title">App Secret Rotation</h2>' +
      '<p class="text-xs text-muted">Issues a new HMAC app secret while keeping the previous secret valid during a 24-hour grace window.</p>' +
      '<div class="inset-box stack-sm">' +
      `<div class="cred-kv"><span class="cred-kv-label">app_id</span><span>${esc(app?.app_id || "")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">app_key</span><span>${esc(app?.app_key || "")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">qps_limit</span><span>${fmt(app?.qps_limit || 0)}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">daily_user_cap</span><span>${fmt(app?.daily_user_cap || 0)}</span></div>` +
      "</div>" +
      (isOwner() ? '<button type="button" id="btn-rotate-secret" class="shadcn-btn-outline btn-xs">' + icon("key", "ui-icon-xs") + "Rotate App Secret (24h Grace)</button>" : '<p class="text-11 text-muted">Requires tenant owner role.</p>') +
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
      `<div class="min-w-0"><div class="text-sm font-medium">${title}</div><div class="text-xs text-muted truncate">${esc(sub)}</div></div></div>` +
      icon(state.openSections[key] ? "chevron-up" : "chevron-down", "ui-icon-sm") +
      "</button>"
    );

    const formHtml =
      '<div class="stack-lg">' +
      '<div class="shadcn-card">' +
      acc("payload", "1", "Message & Payload", c.title || "Untitled") +
      (state.openSections.payload
        ? '<div class="accordion-body">' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">Title</label><input id="c-title" class="shadcn-input" value="${esc(c.title)}" /></div>` +
          `<div><label class="field-label">Subtitle (iOS preview)</label><input id="c-subtitle" class="shadcn-input" value="${esc(c.subtitle)}" /></div>` +
          "</div>" +
          `<div><label class="field-label">Body</label><textarea id="c-body" class="shadcn-textarea" rows="2">${esc(c.body)}</textarea></div>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label">Deep Link</label><input id="c-deeplink" class="shadcn-input mono" value="${esc(c.deepLink)}" /></div>` +
          `<div><label class="field-label">Template Code</label><input id="c-tplcode" class="shadcn-input mono" value="${esc(c.templateCode)}" /></div>` +
          "</div>" +
          `<label class="shadcn-checkbox-row"><input id="c-chk-img" type="checkbox" ${c.includeImage ? "checked" : ""} /> Attach rich image preview</label>` +
          "</div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("target", "2", "Target Audience", `Target: ${c.targetType}`) +
      (state.openSections.target
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list tabs-grid-5">' +
          ["user", "device", "topic", "tag", "broadcast"].map((tt) =>
            `<button type="button" class="shadcn-tab" data-t-type="${tt}" data-active="${c.targetType === tt}">${tt}</button>`
          ).join("") +
          "</div>" +
          (c.targetType === "user"
            ? `<div><label class="field-label">User IDs (comma-separated)</label><input id="c-users" class="shadcn-input mono" value="${esc(c.userIds)}" /></div>`
            : c.targetType === "device"
            ? `<div><label class="field-label">Device IDs (comma-separated)</label><input id="c-devices" class="shadcn-input mono" value="${esc(c.deviceIds)}" /></div>`
            : c.targetType === "topic"
            ? `<div><label class="field-label">Topic</label><input id="c-topic" class="shadcn-input mono" value="${esc(c.topic)}" /></div>`
            : c.targetType === "tag"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label">ALL</label><input id="c-tag-all" class="shadcn-input mono" value="${esc(c.tagAll)}" /></div>` +
              `<div><label class="field-label">ANY</label><input id="c-tag-any" class="shadcn-input mono" value="${esc(c.tagAny)}" /></div>` +
              `<div><label class="field-label">NOT</label><input id="c-tag-not" class="shadcn-input mono" value="${esc(c.tagNot)}" /></div></div>`
            : '<div class="inset-box text-xs text-muted">Broadcast targets all active devices (defaults to QoS 0).</div>') +
          "</div>"
        : "") +
      "</div>" +
      '<div class="shadcn-card">' +
      acc("delivery", "3", "Delivery & QoS", `QoS ${c.qos} · TTL ${c.ttlSec}s`) +
      (state.openSections.delivery
        ? '<div class="accordion-body"><div class="form-grid-2">' +
          `<div><label class="field-label">QoS</label><select id="c-qos" class="shadcn-select"><option value="1" ${Number(c.qos) === 1 ? "selected" : ""}>QoS 1</option><option value="0" ${Number(c.qos) === 0 ? "selected" : ""}>QoS 0</option></select></div>` +
          `<div><label class="field-label">TTL (sec)</label><input id="c-ttl" type="number" class="shadcn-input mono" value="${esc(c.ttlSec)}" /></div>` +
          `<div><label class="field-label">Collapse Key</label><input id="c-collapse" class="shadcn-input mono" value="${esc(c.collapseKey)}" /></div>` +
          `<div><label class="field-label">Rate Limit QPS</label><input id="c-qps" type="number" class="shadcn-input mono" value="${esc(c.rateLimitQps)}" /></div>` +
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
            ? `<div class="form-grid-2"><div><label class="field-label">Fire At</label><input id="c-sched-at" type="datetime-local" class="shadcn-input mono" value="${esc(c.scheduleAt)}" /></div><label class="shadcn-checkbox-row"><input id="c-respect-tz" type="checkbox" ${c.respectTimezone ? "checked" : ""} /> Respect timezone</label></div>`
            : "") +
          "</div>"
        : "") +
      "</div></div>";

    const jsonHtml =
      '<div class="shadcn-card card-pad stack-md">' +
      '<div class="row-between"><span class="text-sm font-medium">Raw JSON</span><button type="button" id="btn-copy-json" class="shadcn-btn-outline btn-xs">Copy</button></div>' +
      `<textarea id="raw-json-ed" class="shadcn-textarea shadcn-textarea-code" rows="15">${esc(JSON.stringify(buildPushRequest(), null, 2))}</textarea>` +
      '<div class="row-between"><span class="text-xs text-muted">Syncs with Visual Form</span><button type="button" id="btn-apply-json" class="shadcn-btn-primary btn-xs">Apply to Form</button></div>' +
      "</div>";

    return (
      '<div class="page-header">' +
      '<div><h1 class="page-title">Compose Push</h1><p class="page-subtitle">Dispatch or schedule notifications for <code>' + esc(currentApp()?.app_key || "") + "</code>.</p></div>" +
      '<div class="shadcn-tabs-list">' +
      `<button type="button" class="shadcn-tab" data-comp-tab="form" data-active="${state.composerTab === "form"}">Visual Form</button>` +
      `<button type="button" class="shadcn-tab" data-comp-tab="json" data-active="${state.composerTab === "json"}">Raw JSON</button>` +
      "</div></div>" +
      '<div class="compose-grid"><div class="stack-lg">' +
      (state.composerTab === "form" ? formHtml : jsonHtml) +
      '<div class="shadcn-card compose-footer">' +
      `<div class="row"><span class="mono text-xs ${over ? "text-red font-semibold" : "text-muted"}">${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B</span>` +
      `<progress class="byte-meter ${over ? "over" : ""}" value="${Math.min(bytes, PAYLOAD_MAX_BYTES)}" max="${PAYLOAD_MAX_BYTES}"></progress></div>` +
      '<div class="row"><button type="button" class="shadcn-btn-outline btn-xs" data-jump="campaigns">Cancel</button>' +
      `<button type="button" id="btn-review-push" class="shadcn-btn-primary btn-xs" ${over || !canOperate() ? "disabled" : ""}>Review &amp; Publish</button></div>` +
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
    if (!state.appId || !canOperate()) return UI.toast("Operator role required", "Select an app where you can send pushes.", "error");
    UI.openModal({
      title: "Quick Test Push",
      bodyHtml:
        '<div class="form-grid-2">' +
        `<div><label class="field-label">Target Type</label><select id="qt-type" class="shadcn-select"><option value="device" ${prefillDevice ? "selected" : ""}>device</option><option value="user" ${!prefillDevice ? "selected" : ""}>user</option><option value="topic">topic</option></select></div>` +
        `<div><label class="field-label">Target</label><input id="qt-target" class="shadcn-input mono" value="${esc(prefillDevice || "user-1")}" /></div>` +
        "</div>" +
        '<div><label class="field-label">Title</label><input id="qt-title" class="shadcn-input" value="Portal Test Push" /></div>' +
        '<div><label class="field-label">Body</label><input id="qt-body" class="shadcn-input" value="Sent from NeoPush Tenant Portal." /></div>',
      footerHtml: '<button type="button" id="qt-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="qt-s" class="shadcn-btn-primary btn-xs">Send Test</button>',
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
            UI.toast("Test push sent", `task_id=${res.task_id}`);
            await loadAppData();
          } catch (err) { UI.toast("Send failed", err.message, "error"); }
        });
      },
    });
  }

  function openNewAppModal() {
    UI.openModal({
      title: "Create Application",
      bodyHtml:
        '<div><label class="field-label">App Key</label><input id="na-key" class="shadcn-input mono" placeholder="acme_mobile_prod" /></div>' +
        '<div><label class="field-label">Display Name</label><input id="na-name" class="shadcn-input" placeholder="Acme Mobile Prod" /></div>',
      footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Create App</button>',
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("m-s").addEventListener("click", async () => {
          try {
            const res = await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps`, {
              app_key: document.getElementById("na-key").value.trim(),
              name: document.getElementById("na-name").value.trim(),
            });
            UI.closeModal();
            showSecretOnceModal("Application Created — Copy Secret Now", res.app_secret, `app_id: ${res.app_id}\napp_key: ${res.app_key}`);
            state.appId = String(res.app_id);
            await loadApps();
          } catch (err) { UI.toast("Create app failed", err.message, "error"); }
        });
      },
    });
  }

  function showSecretOnceModal(title, secret, meta) {
    UI.openModal({
      title,
      bodyHtml:
        '<p class="text-xs text-amber">This secret is shown only once. Store it securely in your backend secret manager.</p>' +
        (meta ? `<pre class="code-block code-block-soft">${esc(meta)}</pre>` : "") +
        `<pre class="code-block">${esc(secret)}</pre>`,
      footerHtml: '<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">Copy Secret</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">Done</button>',
      onMount: () => {
        document.getElementById("m-cp").addEventListener("click", () => UI.copyText(secret, "App secret copied"));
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
      title: `Configure ${vendor.toUpperCase()} Credentials`,
      wide: true,
      bodyHtml:
        '<p class="text-xs text-muted">Submitted JSON is encrypted with AES-256-GCM before storage and is write-only.</p>' +
        `<textarea id="vc-json" class="shadcn-textarea shadcn-textarea-code" rows="10">${esc(JSON.stringify(sample, null, 2))}</textarea>`,
      footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save Encrypted</button>',
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("m-s").addEventListener("click", async () => {
          try {
            const parsed = JSON.parse(document.getElementById("vc-json").value);
            await api("PUT", `${appBase()}/vendor-configs`, parsed);
            UI.closeModal();
            UI.toast("Vendor config saved", `${vendor.toUpperCase()} credentials encrypted.`);
            await loadApps();
          } catch (err) { UI.toast("Save failed", err.message, "error"); }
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
            labels: ["Accepted", "Dispatched", "Delivered", "Displayed", "Clicked", "Failed", "Revoked"],
            values: [f.accepted, f.dispatched, f.delivered, f.displayed, f.clicked, f.failed, f.revoked].map((x) => Number(x || 0)),
            colors: [isDark ? "#fafafa" : "#18181b", "#3b82f6", "#10b981", "#14b8a6", "#6366f1", "#ef4444", "#f59e0b"],
          });
        } else {
          const map = new Map();
          state.tasks.slice().reverse().forEach((t) => {
            const d = String(t.created_at || "").slice(5, 10) || "Today";
            const cur = map.get(d) || { q1: 0, q0: 0 };
            if (Number(t.qos) === 1) cur.q1++; else cur.q0++;
            map.set(d, cur);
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
    }

    if (state.activeView === "campaigns") {
      const s = document.getElementById("inp-cmp-search");
      if (s) s.addEventListener("input", (e) => { state.campaignSearch = e.target.value; renderAll(); });
      document.querySelectorAll("[data-cmp-filter]").forEach((b) =>
        b.addEventListener("click", () => { state.campaignStatusFilter = b.getAttribute("data-cmp-filter"); renderAll(); })
      );
      const rf = document.getElementById("btn-rf-tasks");
      if (rf) rf.addEventListener("click", loadAppData);
      document.querySelectorAll("[data-inspect-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-inspect-task");
          const t = state.tasks.find((x) => String(x.task_id) === id);
          let funnel = {};
          try { funnel = (await api("GET", `${appBase()}/tasks/${encodeURIComponent(id)}/stats`)).funnel || {}; } catch (_) {}
          UI.openModal({
            title: `Task #${id}`,
            wide: true,
            bodyHtml:
              '<div class="kpi-grid">' +
              ["accepted", "dispatched", "delivered", "displayed"].map((k) =>
                `<div class="shadcn-card card-pad-sm"><div class="kpi-label">${k}</div><div class="kpi-value">${fmt(funnel[k] || 0)}</div></div>`
              ).join("") +
              `</div><pre class="code-block code-block-soft">${esc(JSON.stringify(t || {}, null, 2))}</pre>`,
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
          state.composer.targetType = t.target_type || "user";
          state.composer.qos = Number(t.qos || 0);
          state.activeView = "compose";
          renderAll();
        })
      );
      document.querySelectorAll("[data-cancel-task]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-cancel-task");
          try {
            const res = await api("POST", `${appBase()}/tasks/${encodeURIComponent(id)}/cancel`, {});
            UI.toast(res.cancelled ? "Task cancelled" : "Unable to cancel", id);
            await loadAppData();
          } catch (err) { UI.toast("Cancel failed", err.message, "error"); }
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
            title: `Unsubscribe from ${tp}`,
            bodyHtml: '<div><label class="field-label">User ID</label><input id="u-id" class="shadcn-input mono" placeholder="user-1" /></div>',
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Unsubscribe</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                try {
                  await api("POST", `${appBase()}/topics/unsubscribe`, { user_id: document.getElementById("u-id").value.trim(), topics: [tp] });
                  UI.closeModal();
                  UI.toast("Unsubscribed", tp);
                } catch (err) { UI.toast("Unsubscribe failed", err.message, "error"); }
              });
            },
          });
        })
      );
      const na = document.getElementById("btn-new-aud");
      if (na) na.addEventListener("click", () => {
        if (state.audienceTab === "segments") {
          UI.openModal({
            title: "New Tag Segment",
            bodyHtml:
              '<div><label class="field-label">Name</label><input id="ns-name" class="shadcn-input" /></div>' +
              '<div><label class="field-label">ALL</label><input id="ns-all" class="shadcn-input mono" placeholder="vip" /></div>' +
              '<div><label class="field-label">ANY</label><input id="ns-any" class="shadcn-input mono" placeholder="beta, ios" /></div>' +
              '<div><label class="field-label">NOT</label><input id="ns-not" class="shadcn-input mono" placeholder="muted" /></div>',
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save</button>',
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
            title: "Subscribe User to Topics",
            bodyHtml:
              '<div><label class="field-label">User ID</label><input id="s-u" class="shadcn-input mono" placeholder="user-1" /></div>' +
              '<div><label class="field-label">Topics (comma-separated)</label><input id="s-t" class="shadcn-input mono" placeholder="order-updates" /></div>',
            footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Subscribe</button>',
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                const topics = splitCSV(document.getElementById("s-t").value);
                try {
                  await api("POST", `${appBase()}/topics/subscribe`, { user_id: document.getElementById("s-u").value.trim(), topics });
                  topics.forEach((tp) => { if (!state.topics.includes(tp)) state.topics.unshift(tp); });
                  UI.closeModal(); renderAll();
                  UI.toast("Subscribed", topics.join(", "));
                } catch (err) { UI.toast("Subscribe failed", err.message, "error"); }
              });
            },
          });
        }
      });
    }

    if (state.activeView === "devices") {
      const ds = document.getElementById("inp-dev-search");
      if (ds) ds.addEventListener("input", (e) => { state.deviceSearch = e.target.value; renderAll(); });
      const sp = document.getElementById("sel-dev-plat");
      if (sp) sp.addEventListener("change", (e) => { state.devicePlatformFilter = e.target.value; renderAll(); });
      const rf = document.getElementById("btn-rf-devs");
      if (rf) rf.addEventListener("click", loadAppData);
      const reg = document.getElementById("btn-reg-dev");
      if (reg) reg.addEventListener("click", () => {
        UI.openModal({
          title: "Register Device",
          bodyHtml:
            '<div class="form-grid-2">' +
            '<div><label class="field-label">Device ID</label><input id="rd-id" class="shadcn-input mono" /></div>' +
            '<div><label class="field-label">User ID</label><input id="rd-u" class="shadcn-input mono" /></div>' +
            '<div><label class="field-label">Platform</label><select id="rd-p" class="shadcn-select"><option value="ios">ios</option><option value="android">android</option><option value="web">web</option></select></div>' +
            '<div><label class="field-label">Vendor</label><select id="rd-v" class="shadcn-select"><option value="apns">apns</option><option value="fcm">fcm</option><option value="webpush">webpush</option><option value="hms">hms</option><option value="xiaomi">xiaomi</option><option value="none">none</option></select></div>' +
            '</div><div><label class="field-label">Push Token</label><input id="rd-tok" class="shadcn-input mono" /></div>' +
            '<div><label class="field-label">Tags</label><input id="rd-tags" class="shadcn-input mono" placeholder="vip, beta" /></div>',
          footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Register</button>',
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
                UI.closeModal(); UI.toast("Device registered", "Saved."); await loadAppData();
              } catch (err) { UI.toast("Register failed", err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-test-dev]").forEach((b) =>
        b.addEventListener("click", () => openQuickTestModal(b.getAttribute("data-test-dev")))
      );
      document.querySelectorAll("[data-copy-dev]").forEach((b) =>
        b.addEventListener("click", () => UI.copyText(b.getAttribute("data-copy-dev"), "Device ID copied"))
      );
      document.querySelectorAll("[data-del-dev]").forEach((b) =>
        b.addEventListener("click", async () => {
          const id = b.getAttribute("data-del-dev");
          try { await api("DELETE", `${appBase()}/devices/${encodeURIComponent(id)}`); UI.toast("Device deleted", id); await loadAppData(); }
          catch (err) { UI.toast("Delete failed", err.message, "error"); }
        })
      );
    }

    if (state.activeView === "templates") {
      const nt = document.getElementById("btn-new-tpl");
      if (nt) nt.addEventListener("click", () => {
        UI.openModal({
          title: "Upsert Template",
          bodyHtml:
            '<div class="form-grid-2"><div><label class="field-label">Template Code</label><input id="nt-code" class="shadcn-input mono" /></div><div><label class="field-label">Locale</label><input id="nt-loc" class="shadcn-input mono" value="en-US" /></div></div>' +
            '<div><label class="field-label">Title Template</label><input id="nt-title" class="shadcn-input" /></div>' +
            '<div><label class="field-label">Body Template</label><textarea id="nt-body" class="shadcn-textarea" rows="2"></textarea></div>',
          footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save</button>',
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
                UI.closeModal(); renderAll(); UI.toast("Template saved", payload.template_code);
              } catch (err) { UI.toast("Save failed", err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-use-tpl]").forEach((b) =>
        b.addEventListener("click", () => {
          const t = state.templates.find((x) => x.template_code === b.getAttribute("data-use-tpl"));
          if (!t) return;
          state.composer.templateCode = t.template_code;
          state.composer.title = t.title_tpl;
          state.composer.body = t.body_tpl;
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
        } catch (err) { UI.toast("Trace failed", err.message, "error"); }
      });
      document.querySelectorAll("[data-trace-json]").forEach((b) =>
        b.addEventListener("click", () => {
          const j = JSON.stringify(state.traceEvents[Number(b.getAttribute("data-trace-json"))], null, 2);
          UI.openModal({
            title: "Trace Event JSON",
            wide: true,
            bodyHtml: `<pre class="code-block code-block-soft">${esc(j)}</pre>`,
            footerHtml: '<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">Copy</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">Close</button>',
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
          title: "Add / Update Tenant Member",
          bodyHtml:
            '<div><label class="field-label">User ID</label><input id="tm-u" class="shadcn-input mono" /></div>' +
            '<div><label class="field-label">Role</label><select id="tm-r" class="shadcn-select"><option value="viewer">viewer</option><option value="operator">operator</option><option value="owner">owner</option></select></div>',
          footerHtml: '<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">Cancel</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">Save Member</button>',
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members`, {
                  user_id: document.getElementById("tm-u").value.trim(),
                  role: document.getElementById("tm-r").value,
                });
                UI.closeModal(); UI.toast("Member updated", "RBAC synced."); await loadApps();
              } catch (err) { UI.toast("Member update failed", err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-del-member]").forEach((b) =>
        b.addEventListener("click", async () => {
          const uid = b.getAttribute("data-del-member");
          try { await api("DELETE", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members/${encodeURIComponent(uid)}`); UI.toast("Member removed", uid); await loadApps(); }
          catch (err) { UI.toast("Remove failed", err.message, "error"); }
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
          UI.toast("Webhook updated", "Signed delivery callback saved.");
          await loadApps();
        } catch (err) { UI.toast("Webhook failed", err.message, "error"); }
      });
      const rs = document.getElementById("btn-rotate-secret");
      if (rs) rs.addEventListener("click", async () => {
        try {
          const res = await api("POST", `${appBase()}/secret/rotate`, { grace_period_sec: 86400 });
          showSecretOnceModal("App Secret Rotated (24h Grace)", res.app_secret, `Previous secret expires: ${UI.formatTime(res.prev_expires_at)}`);
        } catch (err) { UI.toast("Rotation failed", err.message, "error"); }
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
      if (cj) cj.addEventListener("click", () => UI.copyText(document.getElementById("raw-json-ed").value, "JSON copied"));
      const aj = document.getElementById("btn-apply-json");
      if (aj) aj.addEventListener("click", () => {
        try {
          const p = JSON.parse(document.getElementById("raw-json-ed").value);
          if (p.target_type) state.composer.targetType = p.target_type;
          if (p.payload?.title !== undefined) state.composer.title = p.payload.title;
          if (p.payload?.body !== undefined) state.composer.body = p.payload.body;
          state.composerTab = "form"; renderAll();
        } catch (err) { UI.toast("Invalid JSON", err.message, "error"); }
      });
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
                const res = await api("POST", `${appBase()}/push`, req);
                UI.closeModal(); state.activeView = "campaigns";
                UI.toast("Push accepted", `task_id=${res.task_id}`);
                await loadAppData();
              } catch (err) { UI.toast("Publish failed", err.message, "error"); }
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
    if (!state.authenticated) return renderAuthView();
    const labelMap = {
      overview: "Overview", campaigns: "Campaigns", compose: "Campaigns / Compose",
      audiences: "Audiences", devices: "Devices", templates: "Templates",
      traces: "Traces", team: "Team & Audit", settings: "Settings",
    };
    const tSel =
      `<select class="shadcn-select text-xs" data-sel="tenant">` +
      (state.tenants.length
        ? state.tenants.map((t) => `<option value="${esc(t.tenant_id)}" ${String(t.tenant_id) === String(state.tenantId) ? "selected" : ""}>${esc(t.name)} [${esc(t.role)}]</option>`).join("")
        : '<option value="">No tenants</option>') +
      "</select>";
    const aSel =
      `<div class="row"><select class="shadcn-select text-xs flex-1" data-sel="app">` +
      (state.apps.length
        ? state.apps.map((a) => `<option value="${esc(a.app_id)}" ${String(a.app_id) === String(state.appId) ? "selected" : ""}>${esc(a.name)}</option>`).join("")
        : '<option value="">No apps</option>') +
      "</select>" +
      (isOwner() ? `<button type="button" class="shadcn-btn-outline btn-icon" data-action="new-app" title="New app">${icon("plus", "ui-icon-xs")}</button>` : "") +
      "</div>";

    document.getElementById("app").innerHTML = UI.renderShell({
      brandTitle: "NeoPush",
      brandSubtitle: "Tenant Portal",
      brandIcon: "bell",
      navItems: NAV_ITEMS,
      activeView: state.activeView,
      breadcrumb: [currentTenant()?.slug || "tenant", currentApp()?.app_key || "no-app", labelMap[state.activeView] || "Overview"],
      statusText: `Role: ${currentRole()}`,
      statusTone: "ok",
      showTest: canOperate(),
      showNew: canOperate(),
      sidebarTopHtml: tSel + aSel,
      footerHtml:
        `<div class="text-11 text-muted truncate">${esc(state.user?.email || state.user?.name || "")}</div>` +
        `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-action="logout"><span class="row">${icon("log-out", "ui-icon-xs")}Sign Out</span></button>`,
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
