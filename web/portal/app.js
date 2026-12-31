(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const t = UI.t;
  const th = UI.th;
  const PAYLOAD_MAX_BYTES = 4096;
  const VALID_VIEWS = ["overview", "campaigns", "compose", "audiences", "devices", "templates", "traces", "team", "settings"];

  UI.initLang(() => renderAll());

  const state = {
    authenticated: false,
    csrfToken: "",
    user: null,
    tenants: [],
    apps: [],
    tenantId: "",
    appId: "",
    activeView: UI.readViewFromUrl(VALID_VIEWS, "overview"),
    loading: false,
    showSkeleton: false,
    loadError: "",

    overview: { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] },
    tasksPage: UI.createPageState(20),
    devicesPage: UI.createPageState(20),
    deviceAnalytics: null,
    deviceAnalyticsDim: "os",
    membersPage: UI.createPageState(20),
    auditPage: UI.createPageState(20),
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
    campaignSourceFilter: "All",
    audienceTab: "segments",
    deviceSearch: "",
    devicePlatformFilter: "All",
    auditSearch: "",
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

  let skeletonTimer = null;

  function setView(view, replace) {
    state.activeView = VALID_VIEWS.includes(view) ? view : "overview";
    UI.syncViewToUrl(state.activeView, replace);
    renderAll();
    if (state.authenticated) loadActiveView();
  }

  window.addEventListener("popstate", () => {
    const next = UI.readViewFromUrl(VALID_VIEWS, "overview");
    if (next !== state.activeView) {
      state.activeView = next;
      renderAll();
      if (state.authenticated) loadActiveView();
    }
  });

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

  function buildPageQuery(ps, extra) {
    const params = new URLSearchParams();
    params.set("limit", String(ps.limit));
    const cur = ps.cursors[ps.page - 1] || "";
    if (cur) params.set("cursor", cur);
    if (extra) {
      Object.entries(extra).forEach(([k, v]) => {
        if (v !== undefined && v !== null && String(v).trim() !== "") params.set(k, String(v).trim());
      });
    }
    return params.toString();
  }

  async function loadListPage(ps, url, key, onDone) {
    const seq = ++ps.reqSeq;
    ps.loading = true;
    ps.error = "";
    try {
      const res = await api("GET", url);
      if (seq !== ps.reqSeq) return;
      ps.items = res[key] || [];
      ps.nextCursor = res.next_cursor || "";
      ps.hasMore = Boolean(res.has_more);
      if (onDone) onDone();
    } catch (err) {
      if (seq !== ps.reqSeq) return;
      ps.error = err.message || t("common.loadFailedDesc");
      state.loadError = ps.error;
    } finally {
      if (seq === ps.reqSeq) {
        ps.loading = false;
        if (onDone) onDone();
      }
    }
  }

  async function loadOverview() {
    if (!state.appId) return;
    const ov = await api("GET", `${appBase()}/overview`);
    state.overview = ov || { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] };
  }

  async function loadTasksPage(partial) {
    if (!state.appId) return;
    const extra = { q: state.campaignSearch };
    if (state.campaignStatusFilter && state.campaignStatusFilter !== "All") {
      extra.status = state.campaignStatusFilter.toLowerCase();
    }
    if (state.campaignSourceFilter && state.campaignSourceFilter !== "All") {
      extra.source = state.campaignSourceFilter;
    }
    const q = buildPageQuery(state.tasksPage, extra);
    await loadListPage(state.tasksPage, `${appBase()}/tasks?${q}`, "tasks", () => {
      if (state.activeView === "campaigns") {
        if (partial && document.getElementById("campaigns-tbody")) updateCampaignsTable();
        else renderViewContent();
      }
    });
  }

  async function loadDevicesPage(partial) {
    if (!state.appId) return;
    const extra = { q: state.deviceSearch };
    if (state.devicePlatformFilter && state.devicePlatformFilter !== "All") {
      extra.platform = state.devicePlatformFilter;
    }
    const q = buildPageQuery(state.devicesPage, extra);
    await loadListPage(state.devicesPage, `${appBase()}/devices?${q}`, "devices", () => {
      if (state.activeView === "devices") {
        if (partial && document.getElementById("devices-tbody")) updateDevicesTable();
        else renderViewContent();
      }
    });
  }

  async function loadDeviceAnalytics() {
    if (!state.appId) return;
    state.deviceAnalytics = await api("GET", `${appBase()}/devices/analytics`).catch(() => null);
  }

  async function loadMembersPage(partial) {
    if (!state.tenantId) return;
    const q = buildPageQuery(state.membersPage);
    await loadListPage(state.membersPage, `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members?${q}`, "members", () => {
      if (state.activeView === "team" && state.teamTab === "members") {
        if (partial && document.getElementById("members-tbody")) updateMembersTable();
        else renderViewContent();
      }
    });
  }

  async function loadAuditPage(partial) {
    if (!state.tenantId) return;
    const q = buildPageQuery(state.auditPage, { q: state.auditSearch });
    await loadListPage(state.auditPage, `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/audit-logs?${q}`, "audit_logs", () => {
      if (state.activeView === "team" && state.teamTab === "audit") {
        if (partial && document.getElementById("audit-tbody")) updateAuditTable();
        else renderViewContent();
      }
    });
  }

  function resetAllPages() {
    UI.resetPageState(state.tasksPage);
    UI.resetPageState(state.devicesPage);
    UI.resetPageState(state.membersPage);
    UI.resetPageState(state.auditPage);
  }

  async function loadApps() {
    if (!state.tenantId) {
      state.apps = [];
      state.appId = "";
      renderAll();
      return;
    }
    state.loadError = "";
    try {
      const appRes = await api("GET", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps?limit=200`);
      state.apps = appRes.apps || [];
      if (!state.apps.some((a) => String(a.app_id) === String(state.appId))) {
        state.appId = String(state.apps[0]?.app_id || "");
      }
      resetAllPages();
      await loadActiveView();
    } catch (err) {
      state.loadError = err.message || t("common.loadFailedDesc");
      renderAll();
    }
  }

  async function loadActiveView() {
    if (!state.tenantId) {
      renderAll();
      return;
    }
    if (!state.appId && state.activeView !== "team") {
      state.overview = { device_count: 0, task_count: 0, funnel_totals: {}, recent_tasks: [] };
      state.tasksPage.items = [];
      state.devicesPage.items = [];
      renderAll();
      return;
    }
    state.loadError = "";
    let shownAt = 0;
    if (skeletonTimer) clearTimeout(skeletonTimer);
    state.loading = true;
    skeletonTimer = setTimeout(() => {
      if (state.loading) {
        state.showSkeleton = true;
        shownAt = Date.now();
        renderViewContent();
      }
    }, 180);

    try {
      if (state.activeView === "overview") {
        await loadOverview();
      } else if (state.activeView === "campaigns") {
        await loadTasksPage(false);
      } else if (state.activeView === "devices") {
        await Promise.all([loadDevicesPage(false), loadDeviceAnalytics()]);
      } else if (state.activeView === "team") {
        if (state.teamTab === "members") await loadMembersPage(false);
        else await loadAuditPage(false);
      } else if (state.activeView === "audiences") {
        if (state.devicesPage.items.length === 0) await loadDevicesPage(false);
      }
    } catch (err) {
      state.loadError = err.message || t("common.loadFailedDesc");
    } finally {
      if (skeletonTimer) clearTimeout(skeletonTimer);
      const wait = shownAt ? Math.max(0, 300 - (Date.now() - shownAt)) : 0;
      state.loading = false;
      if (wait > 0) {
        setTimeout(() => {
          state.showSkeleton = false;
          renderAll();
        }, wait);
      } else {
        state.showSkeleton = false;
        renderAll();
      }
    }
  }

  const loadAppData = loadActiveView;

  const debouncedCampaignSearch = UI.debounce(() => {
    UI.resetPageState(state.tasksPage);
    loadTasksPage(true);
  }, 250);

  const debouncedDeviceSearch = UI.debounce(() => {
    UI.resetPageState(state.devicesPage);
    loadDevicesPage(true);
  }, 250);

  const debouncedAuditSearch = UI.debounce(() => {
    UI.resetPageState(state.auditPage);
    loadAuditPage(true);
  }, 250);

  function pageHeaderHtml(title, subtitle, actionHtml) {
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(title)}</h1>${subtitle ? `<p class="page-subtitle">${subtitle}</p>` : ""}</div>` +
      (actionHtml ? `<div class="page-actions">${actionHtml}</div>` : "") +
      "</div>"
    );
  }

  function renderErrorIfAny() {
    return state.loadError ? UI.renderErrorBanner({ message: state.loadError, retryId: "btn-retry-load" }) : "";
  }

  // ---------- Auth View ----------
  function renderAuthView() {
    document.title = t("portal.docTitle");
    const themeLabel = UI.getTheme() === "dark" ? t("shell.themeDark") : t("shell.themeLight");
    document.getElementById("app").innerHTML =
      '<div class="auth-shell">' +
      '<div class="auth-theme-corner">' +
      `<button type="button" id="auth-lang-btn" class="shadcn-btn-ghost btn-xs" aria-label="${esc(t("shell.switchLang"))}">${icon("globe", "ui-icon-xs")}<span class="lang-label">${esc(t("shell.langShort"))}</span></button>` +
      `<button type="button" id="auth-theme-btn" class="shadcn-btn-ghost btn-xs">${icon("sun-moon", "ui-icon-xs")}<span class="theme-label">${esc(themeLabel)}</span></button>` +
      "</div>" +
      '<div class="shadcn-card auth-card">' +
      '<div class="auth-brand">' +
      `<div class="brand-mark">${icon("bell")}</div>` +
      `<div><div class="brand-title">NeoPush</div><div class="brand-sub">${esc(t("portal.authSubtitle"))}</div></div>` +
      "</div>" +
      `<h1 class="page-title mb-1">${esc(t("portal.authTitle"))}</h1>` +
      `<p class="text-xs text-muted mb-4">${esc(t("portal.authDesc"))}</p>` +
      '<form id="sso-form" class="stack-md">' +
      `<div><label class="field-label" for="sso-tenant">${esc(t("portal.authTenantSlugLabel"))} <span class="text-muted">${esc(t("common.optional"))}</span></label>` +
      '<input id="sso-tenant" class="shadcn-input" placeholder="acme" autocomplete="organization" /></div>' +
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
      '<div class="shadcn-card">' +
      UI.renderEmptyState({
        title: t("portal.noApp.title"),
        description: t("portal.noApp.desc"),
        actionLabel: isOwner() && state.tenantId ? t("portal.noApp.createBtn") : "",
        actionId: "btn-empty-new-app",
      }) +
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
    const recent = (state.overview.recent_tasks || []).slice(0, 5);

    return (
      pageHeaderHtml(
        t("portal.overview.title"),
        esc(t("portal.overview.subtitle")),
        '<div class="shadcn-tabs-list" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.overviewChart === "funnel"}" class="shadcn-tab" data-ov-chart="funnel" data-active="${state.overviewChart === "funnel"}">${esc(t("portal.overview.tabFunnel"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.overviewChart === "tasks"}" class="shadcn-tab" data-ov-chart="tasks" data-active="${state.overviewChart === "tasks"}">${esc(t("portal.overview.tabTasks"))}</button>` +
          "</div>" +
          (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("portal.overview.composeBtn"))}</button>` : "")
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-kpi") + UI.renderSkeleton("skeleton-h-chart")
        : '<div class="kpi-grid">' +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDelivered"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(delivered)}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDeliveredFoot", { accepted: fmt(accepted), rate }))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDisplayed"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(displayed)}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDisplayedFoot", { clicked: fmt(clicked), ctr }))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiFailed"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(failed)}</span>${failed > 0 ? `<span class="kpi-chip kpi-chip-red">${esc(t("status.failed"))}</span>` : ""}</div><p class="kpi-foot">${esc(t("portal.overview.kpiFailedFoot", { revoked: fmt(revoked) }))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("portal.overview.kpiDevices"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(state.overview.device_count || 0)}</span></div><p class="kpi-foot">${esc(t("portal.overview.kpiDevicesFoot", { tasks: fmt(state.overview.task_count || 0) }))}</p></div>` +
          "</div>" +
          '<div class="overview-grid">' +
          '<div class="shadcn-card card-pad">' +
          `<div class="card-head"><div><h2 class="card-title">${esc(state.overviewChart === "funnel" ? t("portal.overview.chartFunnelTitle") : t("portal.overview.chartTasksTitle"))}</h2><p class="card-sub">${esc(t("portal.overview.chartSub"))}</p></div>` +
          `<button type="button" id="btn-refresh-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button></div>` +
          '<div class="chart-wrap"><canvas id="overview-chart" class="chart-canvas"></canvas></div>' +
          "</div>" +
          '<div class="shadcn-card card-pad">' +
          `<div class="card-head"><h2 class="card-title">${esc(t("portal.overview.recentTasks"))}</h2><button type="button" class="shadcn-btn-ghost btn-xs" data-jump="campaigns">${esc(t("common.viewAll"))}</button></div>` +
          (recent.length
            ? '<div class="list-group">' +
              recent.map((task) => {
                const p = UI.parseJSONSafe(task.payload, {});
                return (
                  `<button type="button" class="list-row" data-inspect-task="${esc(task.task_id)}">` +
                  `<div class="row-between w-full"><span class="text-xs font-medium truncate">${esc(p.title || task.template_code || t("portal.overview.taskDefault"))}</span>${UI.statusBadge(task.status)}</div>` +
                  `<div class="row-between w-full text-11 text-muted mono"><span>#${esc(task.task_id)}</span><span>${esc(task.target_type)} · ${esc(UI.taskSourceLabel(task.source))} · QoS ${esc(task.qos)}</span></div></button>`
                );
              }).join("") +
              "</div>"
            : `<p class="text-xs text-muted">${esc(t("portal.overview.noTasks"))}</p>`) +
          "</div></div>")
    );
  }

  function renderCampaignRows() {
    const q = state.campaignSearch.trim();
    const hasFilter = Boolean(q) || state.campaignStatusFilter !== "All" || state.campaignSourceFilter !== "All";
    const filtered = state.tasksPage.items;
    if (!filtered.length) {
      if (hasFilter) {
        return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-cmp-filters",
        })}</td></tr>`;
      }
      return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
        title: t("portal.campaigns.empty"),
        description: t("portal.campaigns.emptyDesc"),
        actionLabel: canOperate() ? t("portal.campaigns.newBtn") : "",
        actionAttr: 'data-jump="compose"',
      })}</td></tr>`;
    }
    return filtered.map((task) => {
      const p = UI.parseJSONSafe(task.payload, {});
      const stLabel = UI.taskStatusLabel(task.status);
      return (
        `<tr class="row-clickable" tabindex="0" data-inspect-task="${esc(task.task_id)}">` +
        `<td><div class="font-medium">${esc(p.title || task.template_code || t("portal.campaigns.taskDefault"))}</div><div class="mono text-11 text-muted tabular-nums">${esc(task.task_id)}</div></td>` +
        `<td class="mono text-11 text-muted">${esc(task.target_type)}</td>` +
        `<td>${UI.taskSourceBadge(task.source)}</td>` +
        `<td class="tabular-nums text-muted">QoS ${esc(task.qos)}</td>` +
        `<td>${UI.statusBadge(task.status)}</td>` +
        `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(task.created_at))}</td>` +
        '<td class="text-right whitespace-nowrap">' +
        `<button type="button" class="shadcn-btn-ghost btn-xs" data-inspect-task="${esc(task.task_id)}">${esc(t("common.inspect"))}</button>` +
        (canOperate() ? `<button type="button" class="shadcn-btn-ghost btn-xs" data-dup-task="${esc(task.task_id)}">${esc(t("common.duplicate"))}</button>` : "") +
        (canOperate() && stLabel === "Pending" ? `<button type="button" class="shadcn-btn-danger btn-xs" data-cancel-task="${esc(task.task_id)}">${esc(t("common.cancel"))}</button>` : "") +
        "</td></tr>"
      );
    }).join("");
  }

  function renderCampaignsPagination() {
    const ps = state.tasksPage;
    return UI.renderPagination({ id: "campaigns", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderCampaigns() {
    if (!state.appId) return renderNoAppNotice();
    return (
      pageHeaderHtml(
        t("portal.campaigns.title"),
        `<code>${esc(currentApp()?.app_key || "")}</code>`,
        `<button type="button" id="btn-rf-tasks" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
          (canOperate() ? `<button type="button" class="shadcn-btn-primary btn-xs" data-jump="compose">${icon("plus", "ui-icon-xs")}${esc(t("portal.campaigns.newBtn"))}</button>` : "")
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="shadcn-card">' +
          '<div class="table-toolbar">' +
          `<input id="inp-cmp-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("portal.campaigns.searchPlaceholder"))}" value="${esc(state.campaignSearch)}" placeholder="${esc(t("portal.campaigns.searchPlaceholder"))}" />` +
          '<div class="row-wrap">' +
          `<select id="sel-cmp-source" class="shadcn-select shadcn-select-auto" aria-label="${esc(t("common.source"))}">` +
          [["All", t("common.allSources")], ["1", t("source.api")], ["2", t("source.web")], ["3", t("source.system")]].map(([val, label]) =>
            `<option value="${val}" ${state.campaignSourceFilter === val ? "selected" : ""}>${esc(label)}</option>`
          ).join("") +
          "</select>" +
          '<div class="shadcn-tabs-list" role="tablist">' +
          ["All", "Completed", "Pending", "Running", "Cancelled", "Failed"].map((st) =>
            `<button type="button" role="tab" aria-selected="${state.campaignStatusFilter === st}" class="shadcn-tab" data-cmp-filter="${st}" data-active="${state.campaignStatusFilter === st}">${esc(statusFilterLabel(st))}</button>`
          ).join("") +
          "</div></div></div>" +
          '<div class="table-wrap"><table><thead><tr>' +
          `<th>${esc(t("portal.campaigns.colTask"))}</th><th>${esc(t("portal.campaigns.colTarget"))}</th><th>${esc(t("common.source"))}</th><th>${esc(t("common.qos"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("common.created"))}</th><th class="text-right">${esc(t("common.actions"))}</th>` +
          `</tr></thead><tbody id="campaigns-tbody">${renderCampaignRows()}</tbody></table></div>` +
          `<div id="campaigns-pg">${renderCampaignsPagination()}</div></div>`)
    );
  }

  function renderAudiences() {
    if (!state.appId) return renderNoAppNotice();
    return (
      pageHeaderHtml(
        t("portal.audiences.title"),
        esc(t("portal.audiences.subtitle")),
        '<div class="shadcn-tabs-list" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.audienceTab === "segments"}" class="shadcn-tab" data-aud-tab="segments" data-active="${state.audienceTab === "segments"}">${esc(t("portal.audiences.tabSegments", { count: state.segments.length }))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.audienceTab === "topics"}" class="shadcn-tab" data-aud-tab="topics" data-active="${state.audienceTab === "topics"}">${esc(t("portal.audiences.tabTopics", { count: state.topics.length }))}</button>` +
          "</div>" +
          (canOperate() ? `<button type="button" id="btn-new-aud" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(state.audienceTab === "segments" ? t("portal.audiences.newSegment") : t("portal.audiences.subscribeUser"))}</button>` : "")
      ) +
      renderErrorIfAny() +
      (state.audienceTab === "segments"
        ? '<div class="card-grid-3">' +
          state.segments.map((seg) => {
            const count = state.devicesPage.items.filter((d) => matchTagFilter(d, seg)).length;
            return (
              '<div class="shadcn-card card-pad flex-col-between"><div class="stack-sm">' +
              `<div class="card-title">${esc(seg.name)}</div>` +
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
              ? `<button type="button" class="shadcn-btn-outline btn-xs" data-send-topic="${esc(tp)}">${esc(t("common.sendPush"))}</button> ` +
                `<button type="button" class="shadcn-btn-ghost btn-xs" data-unsub-topic="${esc(tp)}">${esc(t("common.unsubscribe"))}</button>`
              : `<span class="text-muted">${esc(t("common.readOnly"))}</span>`) +
            "</td></tr>"
          )).join("") +
          "</tbody></table></div></div>")
    );
  }

  function formatDeviceEnvPrimary(d) {
    const os = [d.os_name, d.os_version].filter(Boolean).join(" ");
    const br = [d.browser_name, d.browser_version].filter(Boolean).join(" ");
    if (os && br) return `${os} · ${d.browser_name}`;
    if (os) return os;
    if (d.device_model) return d.device_model;
    return br || "—";
  }

  function formatDeviceEnvSub(d) {
    const parts = [];
    if (d.device_model && d.os_name) parts.push(d.device_model);
    if (d.app_version) parts.push(`v${d.app_version}`);
    if (d.sdk_version) parts.push(d.sdk_version);
    return parts.join(" · ");
  }

  function renderDeviceAnalyticsCard() {
    const stats = state.deviceAnalytics;
    const total = Number(stats?.total_active || state.devicesPage.items.length || 0);
    const dims = [
      { id: "os", label: t("devices.dimOs"), key: "by_os" },
      { id: "browser", label: t("devices.dimBrowser"), key: "by_browser" },
      { id: "platform", label: t("devices.dimPlatform"), key: "by_platform" },
      { id: "vendor", label: t("devices.dimVendor"), key: "by_vendor" },
      { id: "app_version", label: t("devices.dimAppVersion"), key: "by_app_version" },
    ];
    const activeDim = dims.find((x) => x.id === state.deviceAnalyticsDim) || dims[0];
    const rows = (stats && Array.isArray(stats[activeDim.key]) ? stats[activeDim.key] : []).slice(0, 6);
    const maxCount = rows.reduce((m, r) => Math.max(m, Number(r.count || 0)), 0);

    return (
      '<div class="shadcn-card card-pad mb-4">' +
      '<div class="card-head">' +
      `<div><h2 class="card-title">${esc(t("devices.envTitle"))}</h2><p class="card-sub">${esc(t("devices.envSub", { dim: activeDim.label }))}</p></div>` +
      '<div class="shadcn-tabs-list" role="tablist">' +
      dims.map((d) =>
        `<button type="button" role="tab" aria-selected="${activeDim.id === d.id}" class="shadcn-tab" data-dev-dim="${d.id}" data-active="${activeDim.id === d.id}">${esc(d.label)}</button>`
      ).join("") +
      "</div></div>" +
      (rows.length
        ? '<div class="env-breakdown-list">' +
          rows.map((r) => {
            const cnt = Number(r.count || 0);
            const pct = total > 0 ? (cnt / total) * 100 : 0;
            return (
              '<div class="env-bar-row">' +
              `<span class="env-bar-label" title="${esc(r.name)}">${esc(r.name)}</span>` +
              `<progress class="env-bar-progress" value="${cnt}" max="${maxCount || 1}"></progress>` +
              `<span class="env-bar-val">${fmt(cnt)} · ${pct.toFixed(1)}%</span>` +
              "</div>"
            );
          }).join("") +
          "</div>"
        : `<p class="text-xs text-muted">${esc(t("devices.envEmpty"))}</p>`) +
      "</div>"
    );
  }

  function openDeviceDetailsModal(deviceId) {
    const d = state.devicesPage.items.find((x) => x.device_id === deviceId);
    if (!d) return;
    const os = [d.os_name, d.os_version].filter(Boolean).join(" ") || "—";
    const br = [d.browser_name, d.browser_version].filter(Boolean).join(" ") || "—";
    const meta = d.env_meta && Object.keys(d.env_meta).length ? JSON.stringify(d.env_meta, null, 2) : "";
    UI.openModal({
      title: t("devices.detailTitle"),
      wide: true,
      bodyHtml:
        '<div class="inset-box kv-list">' +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("common.device"))}</span><span class="mono">${esc(d.device_id)}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("common.user"))}</span><span class="mono">${esc(d.user_id || t("common.anonymous"))}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("common.platform"))}</span><span>${esc(d.platform)} · <span class="mono">${esc(d.vendor || "none")}</span></span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailOs"))}</span><span>${esc(os)}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailBrowser"))}</span><span>${esc(br)}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailModel"))}</span><span>${esc(d.device_model || "—")}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailAppVer"))}</span><span class="mono">${esc(d.app_version || "—")}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailSdkVer"))}</span><span class="mono">${esc(d.sdk_version || "—")}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("common.locale"))}</span><span class="mono">${esc(d.locale || "—")}</span></div>` +
        `<div class="cred-kv"><span class="cred-kv-label">${esc(t("devices.detailTimezone"))}</span><span class="mono">${esc(d.timezone || "—")}</span></div>` +
        "</div>" +
        (d.user_agent
          ? `<div class="mt-3"><div class="row-between mb-1"><span class="field-label">${esc(t("devices.detailUserAgent"))}</span><button type="button" id="m-cp-ua" class="shadcn-btn-ghost btn-xs">${esc(t("common.copy"))}</button></div><pre class="code-block code-block-soft">${esc(d.user_agent)}</pre></div>`
          : "") +
        (meta
          ? `<div class="mt-3"><span class="field-label">${esc(t("devices.detailEnvMeta"))}</span><pre class="code-block code-block-soft">${esc(meta)}</pre></div>`
          : ""),
      footerHtml: `<button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.close"))}</button>`,
      onMount: () => {
        const cp = document.getElementById("m-cp-ua");
        if (cp) cp.addEventListener("click", () => UI.copyText(d.user_agent, t("devices.uaCopied")));
        document.getElementById("m-ok").addEventListener("click", UI.closeModal);
      },
    });
  }

  function renderDeviceRows() {
    const q = state.deviceSearch.trim();
    const hasFilter = Boolean(q) || state.devicePlatformFilter !== "All";
    const filtered = state.devicesPage.items;
    if (!filtered.length) {
      if (hasFilter) {
        return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-dev-filters",
        })}</td></tr>`;
      }
      return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
        title: t("portal.devices.empty"),
        description: t("portal.devices.emptyDesc"),
        actionLabel: canOperate() ? t("portal.devices.registerBtn") : "",
        actionAttr: 'data-open-reg-dev="1"',
      })}</td></tr>`;
    }
    return filtered.map((d) => (
      `<tr class="row-clickable" tabindex="0" data-inspect-dev="${esc(d.device_id)}">` +
      `<td><div class="mono font-medium">${esc(d.device_id)}</div><div class="text-11 text-muted">${esc(d.user_id || t("common.anonymous"))}</div></td>` +
      `<td><div>${esc(d.platform)} · <span class="mono text-11">${esc(d.vendor || t("common.none"))}</span></div><div class="mono text-11 text-muted truncate max-cell-tok">${esc(d.push_token || t("common.wsOnly"))}</div></td>` +
      `<td><div>${esc(formatDeviceEnvPrimary(d))}</div><div class="text-11 text-muted mono truncate max-cell-tok">${esc(formatDeviceEnvSub(d) || "—")}</div></td>` +
      `<td><div class="row-wrap">${(d.tags || []).map((tg) => `<span class="badge badge-outline">${esc(tg)}</span>`).join("") || '<span class="text-muted">—</span>'}</div></td>` +
      `<td>${UI.statusBadge(d.status === 1 ? "Active" : "Disabled")}</td>` +
      '<td class="text-right whitespace-nowrap">' +
      (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-test-dev="${esc(d.device_id)}">${esc(t("common.test"))}</button>` : "") +
      `<button type="button" class="shadcn-btn-ghost btn-icon" data-copy-dev="${esc(d.device_id)}" aria-label="${esc(t("common.copy"))}">${icon("copy", "ui-icon-xs")}</button>` +
      (canOperate() ? `<button type="button" class="shadcn-btn-danger btn-icon" data-del-dev="${esc(d.device_id)}" aria-label="${esc(t("common.delete"))}">${icon("trash-2", "ui-icon-xs")}</button>` : "") +
      "</td></tr>"
    )).join("");
  }

  function renderDevicesPagination() {
    const ps = state.devicesPage;
    return UI.renderPagination({ id: "devices", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderDevices() {
    if (!state.appId) return renderNoAppNotice();
    return (
      pageHeaderHtml(
        t("portal.devices.title"),
        esc(t("portal.devices.subtitle")),
        `<button type="button" id="btn-rf-devs" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
          (canOperate() ? `<button type="button" id="btn-reg-dev" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.devices.registerBtn"))}</button>` : "")
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : renderDeviceAnalyticsCard() +
          '<div class="shadcn-card">' +
          '<div class="table-toolbar">' +
          `<input id="inp-dev-search" type="search" class="shadcn-input input-max-xs mono" aria-label="${esc(t("portal.devices.searchPlaceholder"))}" value="${esc(state.deviceSearch)}" placeholder="${esc(t("portal.devices.searchPlaceholder"))}" />` +
          `<select id="sel-dev-plat" class="shadcn-select shadcn-select-auto" aria-label="${esc(t("common.platform"))}">` +
          ["All", "ios", "android", "web"].map((p) => `<option value="${p}" ${state.devicePlatformFilter === p ? "selected" : ""}>${esc(p === "All" ? t("common.allPlatforms") : p)}</option>`).join("") +
          "</select></div>" +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("portal.devices.colDeviceUser"))}</th><th>${esc(t("portal.devices.colPlatformVendor"))}</th><th>${esc(t("devices.colEnv"))}</th><th>${esc(t("common.tags"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody id="devices-tbody">${renderDeviceRows()}</tbody></table></div>` +
          `<div id="devices-pg">${renderDevicesPagination()}</div></div>`)
    );
  }

  function renderTemplates() {
    if (!state.appId) return renderNoAppNotice();
    return (
      pageHeaderHtml(
        t("portal.templates.title"),
        esc(t("portal.templates.subtitle")),
        canOperate() ? `<button type="button" id="btn-new-tpl" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.templates.upsertBtn"))}</button>` : ""
      ) +
      (state.templates.length
        ? '<div class="card-grid-2">' +
          state.templates.map((tpl) => (
            '<div class="shadcn-card card-pad flex-col-between"><div class="stack-sm">' +
            `<div class="row-start-between"><div><div class="mono text-sm font-semibold">${esc(tpl.template_code)}</div><div class="text-11 text-muted">${esc(tpl.locale)}</div></div><span class="badge badge-outline tabular-nums">v${esc(tpl.version || 1)}</span></div>` +
            `<div class="inset-box"><div class="text-xs font-semibold">${esc(tpl.title_tpl)}</div><div class="text-xs text-muted mt-1">${esc(tpl.body_tpl)}</div></div>` +
            `</div><div class="row-between border-top"><span class="text-11 text-muted">${esc(t("portal.templates.savedInApp"))}</span>` +
            (canOperate() ? `<button type="button" class="shadcn-btn-outline btn-xs" data-use-tpl="${esc(tpl.template_code)}">${esc(t("portal.templates.useBtn"))}</button>` : "") +
            "</div></div>"
          )).join("") +
          "</div>"
        : `<div class="shadcn-card">${UI.renderEmptyState({
            title: t("portal.templates.empty"),
            description: t("portal.templates.emptyDesc"),
            actionLabel: canOperate() ? t("portal.templates.upsertBtn") : "",
            actionAttr: 'data-open-new-tpl="1"',
          })}</div>`)
    );
  }

  function renderTraces() {
    if (!state.appId) return renderNoAppNotice();
    return (
      pageHeaderHtml(t("portal.traces.title"), esc(t("portal.traces.subtitle"))) +
      '<div class="shadcn-card card-pad">' +
      '<form id="trace-form" class="row-wrap mb-4">' +
      `<input id="inp-trace-id" class="shadcn-input mono input-max-sm" aria-label="${esc(t("portal.traces.placeholder"))}" value="${esc(state.traceMsgId)}" placeholder="${esc(t("portal.traces.placeholder"))}" />` +
      `<button type="submit" id="btn-trace-go" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.traces.lookupBtn"))}</span></button>` +
      "</form>" +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.event"))}</th><th>${esc(t("common.channel"))}</th><th>${esc(t("common.device"))}</th><th>${esc(t("portal.traces.colError"))}</th><th class="text-right">${esc(t("common.latency"))}</th><th>${esc(t("common.timestamp"))}</th><th class="text-right">${esc(t("common.json"))}</th></tr></thead><tbody>` +
      (state.traceEvents.length
        ? state.traceEvents.map((ev, i) => (
            `<tr class="row-clickable" tabindex="0" data-trace-json="${i}">` +
            `<td>${UI.statusBadge(ev.event_type)}</td>` +
            `<td class="mono text-11">${esc(ev.channel || "—")}</td>` +
            `<td class="mono text-11">${esc(ev.device_id || "—")}</td>` +
            `<td class="mono text-11 text-red">${esc(ev.error_code || "—")}</td>` +
            `<td class="text-right mono text-11 tabular-nums">${esc(ev.latency_ms ? ev.latency_ms + "ms" : "—")}</td>` +
            `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(ev.created_at))}</td>` +
            `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-trace-json="${i}">${esc(t("common.json"))}</button></td></tr>`
          )).join("")
        : `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({ title: t("portal.traces.empty") })}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderMemberRows() {
    const items = state.membersPage.items;
    if (!items.length) {
      return `<tr><td colspan="4" class="td-empty">${UI.renderEmptyState({
        title: t("portal.team.emptyMembers"),
        description: t("portal.team.emptyMembersDesc"),
      })}</td></tr>`;
    }
    return items.map((m) => (
      "<tr>" +
      `<td class="mono">${esc(m.user_id)}</td>` +
      `<td>${UI.statusBadge(m.role)}</td>` +
      `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(m.created_at))}</td>` +
      `<td class="text-right">${isOwner() ? `<button type="button" class="shadcn-btn-danger btn-xs" data-del-member="${esc(m.user_id)}">${esc(t("common.remove"))}</button>` : '<span class="text-muted">—</span>'}</td></tr>`
    )).join("");
  }

  function renderMembersPagination() {
    const ps = state.membersPage;
    return UI.renderPagination({ id: "members", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderAuditRows() {
    const items = state.auditPage.items;
    if (!items.length) {
      if (state.auditSearch.trim()) {
        return `<tr><td colspan="4" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-aud-search",
        })}</td></tr>`;
      }
      return `<tr><td colspan="4" class="td-empty">${UI.renderEmptyState({ title: t("portal.team.emptyAudit") })}</td></tr>`;
    }
    return items.map((l) => (
      "<tr>" +
      `<td class="mono font-medium">${esc(l.action)}</td>` +
      `<td class="mono text-11 text-muted">${esc(l.actor_type)}:${esc(l.actor_id)}</td>` +
      `<td class="mono text-11">${esc(l.target || "—")}</td>` +
      `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(l.created_at))}</td></tr>`
    )).join("");
  }

  function renderAuditPagination() {
    const ps = state.auditPage;
    return UI.renderPagination({ id: "audit", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderTeamAndAudit() {
    return (
      pageHeaderHtml(
        t("portal.team.title"),
        esc(t("portal.team.subtitle")),
        '<div class="shadcn-tabs-list" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.teamTab === "members"}" class="shadcn-tab" data-team-tab="members" data-active="${state.teamTab === "members"}">${esc(t("portal.team.tabMembers", { count: state.membersPage.items.length }))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.teamTab === "audit"}" class="shadcn-tab" data-team-tab="audit" data-active="${state.teamTab === "audit"}">${esc(t("portal.team.tabAudit", { count: state.auditPage.items.length }))}</button>` +
          "</div>" +
          (state.teamTab === "members" && isOwner()
            ? `<button type="button" id="btn-add-member" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("portal.team.addMemberBtn"))}</button>`
            : "")
      ) +
      (state.teamTab === "members"
        ? `<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>${esc(t("portal.team.colUserId"))}</th><th>${esc(t("common.role"))}</th><th>${esc(t("portal.team.colAdded"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody id="members-tbody">${renderMemberRows()}</tbody></table></div><div id="members-pg">${renderMembersPagination()}</div></div>`
        : '<div class="shadcn-card">' +
          `<div class="table-toolbar"><input id="inp-aud-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("common.search"))}" value="${esc(state.auditSearch)}" placeholder="${esc(t("common.search"))}" /></div>` +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("portal.team.colAction"))}</th><th>${esc(t("portal.team.colActor"))}</th><th>${esc(t("portal.team.colTarget"))}</th><th>${esc(t("common.time"))}</th></tr></thead><tbody id="audit-tbody">${renderAuditRows()}</tbody></table></div><div id="audit-pg">${renderAuditPagination()}</div></div>`)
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
      pageHeaderHtml(
        t("portal.settings.title"),
        esc(t("portal.settings.subtitle")),
        app?.has_vendor_cfg
          ? `<span class="status-plain">${esc(t("status.configured"))}</span>`
          : `<span class="badge badge-amber">${esc(t("status.pending"))}</span>`
      ) +
      '<div class="card-grid-3 mb-4">' +
      vendorCards.map((v) => (
        '<div class="shadcn-card card-pad flex-col-between">' +
        `<div><div class="card-title">${esc(v.title)}</div><p class="card-sub">${esc(v.sub)}</p></div>` +
        `<div class="row-between border-top"><span class="text-11 text-muted">${esc(t("portal.settings.writeOnly"))}</span>` +
        (canEdit ? `<button type="button" class="shadcn-btn-outline btn-xs" data-cfg-vendor="${v.id}">${esc(v.btn)}</button>` : `<span class="text-muted text-11">${esc(t("common.readOnly"))}</span>`) +
        "</div></div>"
      )).join("") +
      "</div>" +
      '<div class="card-grid-2">' +
      '<form id="wh-form" class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("portal.settings.webhookTitle"))}</h2>` +
      `<p class="card-sub">${esc(t("portal.settings.webhookDesc"))}</p>` +
      `<div><label class="field-label" for="wh-url">${esc(t("portal.settings.webhookUrlLabel"))}</label><input id="wh-url" type="url" class="shadcn-input mono" value="${esc(app?.webhook_url || "")}" placeholder="https://api.example.com/neopush/webhook" /></div>` +
      `<div><label class="field-label" for="wh-secret">${esc(t("portal.settings.webhookSecretLabel"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="wh-secret" type="password" class="shadcn-input mono" placeholder="${esc(t("portal.settings.webhookSecretPlaceholder"))}" /></div>` +
      (canEdit ? `<div><button type="submit" id="btn-save-wh" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.settings.saveWebhookBtn"))}</span></button></div>` : "") +
      "</form>" +
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("portal.settings.rotationTitle"))}</h2>` +
      `<p class="card-sub">${esc(t("portal.settings.rotationDesc"))}</p>` +
      '<div class="inset-box kv-list">' +
      `<div class="cred-kv"><span class="cred-kv-label">app_id</span><span class="mono">${esc(app?.app_id || "—")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">app_key</span><span class="mono">${esc(app?.app_key || "—")}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">qps_limit</span><span>${fmt(app?.qps_limit || 0)}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">daily_user_cap</span><span>${fmt(app?.daily_user_cap || 0)}</span></div>` +
      "</div>" +
      (isOwner() ? `<div><button type="button" id="btn-rotate-secret" class="shadcn-btn-outline btn-xs">${icon("key", "ui-icon-xs")}${esc(t("portal.settings.rotateBtn"))}</button></div>` : `<p class="text-11 text-muted">${esc(t("portal.settings.ownerRequired"))}</p>`) +
      "</div></div>"
    );
  }

  function renderCompose() {
    if (!state.appId) return renderNoAppNotice();
    const c = state.composer;
    const bytes = new TextEncoder().encode(JSON.stringify(buildPushRequest())).length;
    const over = bytes > PAYLOAD_MAX_BYTES;
    const acc = (key, title, sub) => (
      `<button type="button" class="accordion-trigger" data-acc="${key}" aria-expanded="${Boolean(state.openSections[key])}">` +
      `<div class="min-w-0"><div class="text-sm font-medium">${esc(title)}</div><div class="text-xs text-muted truncate">${esc(sub)}</div></div>` +
      icon(state.openSections[key] ? "chevron-up" : "chevron-down", "ui-icon-sm") +
      "</button>"
    );

    const formHtml =
      '<div class="shadcn-card accordion-group">' +
      '<div class="accordion-section">' +
      acc("payload", t("portal.compose.secPayload"), c.title || t("portal.compose.untitled")) +
      (state.openSections.payload
        ? '<div class="accordion-body">' +
          '<div class="form-grid-2">' +
          `<div><label class="field-label" for="c-title">${esc(t("common.title"))}</label><input id="c-title" class="shadcn-input" value="${esc(c.title)}" /></div>` +
          `<div><label class="field-label" for="c-subtitle">${esc(t("portal.compose.subtitleLabel"))}</label><input id="c-subtitle" class="shadcn-input" value="${esc(c.subtitle)}" /></div>` +
          "</div>" +
          `<div><label class="field-label" for="c-body">${esc(t("common.body"))}</label><textarea id="c-body" class="shadcn-textarea" rows="2">${esc(c.body)}</textarea></div>` +
          '<div class="form-grid-2">' +
          `<div><label class="field-label" for="c-deeplink">${esc(t("portal.compose.deepLinkLabel"))}</label><input id="c-deeplink" class="shadcn-input mono" value="${esc(c.deepLink)}" /></div>` +
          `<div><label class="field-label" for="c-tplcode">${esc(t("portal.compose.templateCodeLabel"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="c-tplcode" class="shadcn-input mono" value="${esc(c.templateCode)}" /></div>` +
          "</div>" +
          `<label class="shadcn-checkbox-row"><input id="c-chk-img" type="checkbox" ${c.includeImage ? "checked" : ""} /> ${esc(t("portal.compose.attachImage"))}</label>` +
          "</div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("target", t("portal.compose.secTarget"), t("portal.compose.targetSub", { target: c.targetType })) +
      (state.openSections.target
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list tabs-grid-5" role="tablist">' +
          ["user", "device", "topic", "tag", "broadcast"].map((tt) =>
            `<button type="button" role="tab" aria-selected="${c.targetType === tt}" class="shadcn-tab" data-t-type="${tt}" data-active="${c.targetType === tt}">${tt}</button>`
          ).join("") +
          "</div>" +
          (c.targetType === "user"
            ? `<div><label class="field-label" for="c-users">${esc(t("portal.compose.userIdsLabel"))}</label><input id="c-users" class="shadcn-input mono" value="${esc(c.userIds)}" /></div>`
            : c.targetType === "device"
            ? `<div><label class="field-label" for="c-devices">${esc(t("portal.compose.deviceIdsLabel"))}</label><input id="c-devices" class="shadcn-input mono" value="${esc(c.deviceIds)}" /></div>`
            : c.targetType === "topic"
            ? `<div><label class="field-label" for="c-topic">${esc(t("common.topic"))}</label><input id="c-topic" class="shadcn-input mono" value="${esc(c.topic)}" /></div>`
            : c.targetType === "tag"
            ? '<div class="form-grid-2">' +
              `<div><label class="field-label" for="c-tag-all">ALL</label><input id="c-tag-all" class="shadcn-input mono" value="${esc(c.tagAll)}" /></div>` +
              `<div><label class="field-label" for="c-tag-any">ANY</label><input id="c-tag-any" class="shadcn-input mono" value="${esc(c.tagAny)}" /></div>` +
              `<div><label class="field-label" for="c-tag-not">NOT</label><input id="c-tag-not" class="shadcn-input mono" value="${esc(c.tagNot)}" /></div></div>`
            : `<p class="text-xs text-muted">${esc(t("portal.compose.broadcastNote"))}</p>`) +
          "</div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("delivery", t("portal.compose.secDelivery"), t("portal.compose.deliverySub", { qos: c.qos, ttl: c.ttlSec })) +
      (state.openSections.delivery
        ? '<div class="accordion-body"><div class="form-grid-2">' +
          `<div><label class="field-label" for="c-qos">${esc(t("common.qos"))}</label><select id="c-qos" class="shadcn-select"><option value="1" ${Number(c.qos) === 1 ? "selected" : ""}>QoS 1</option><option value="0" ${Number(c.qos) === 0 ? "selected" : ""}>QoS 0</option></select></div>` +
          `<div><label class="field-label" for="c-ttl">${esc(t("portal.compose.ttlLabel"))}</label><input id="c-ttl" type="number" min="0" class="shadcn-input mono tabular-nums" value="${esc(c.ttlSec)}" /></div>` +
          `<div><label class="field-label" for="c-collapse">${esc(t("portal.compose.collapseKeyLabel"))}</label><input id="c-collapse" class="shadcn-input mono" value="${esc(c.collapseKey)}" /></div>` +
          `<div><label class="field-label" for="c-qps">${esc(t("portal.compose.rateLimitLabel"))}</label><input id="c-qps" type="number" min="0" class="shadcn-input mono tabular-nums" value="${esc(c.rateLimitQps)}" /></div>` +
          "</div></div>"
        : "") +
      "</div>" +
      '<div class="accordion-section">' +
      acc("schedule", t("portal.compose.secSchedule"), c.scheduleMode === "now" ? t("portal.compose.sendImmediately") : t("portal.compose.scheduledSub", { time: c.scheduleAt || t("portal.compose.pickTime") })) +
      (state.openSections.schedule
        ? '<div class="accordion-body">' +
          '<div class="shadcn-tabs-list" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${c.scheduleMode === "now"}" class="shadcn-tab" data-sched="now" data-active="${c.scheduleMode === "now"}">${esc(t("portal.compose.sendNow"))}</button>` +
          `<button type="button" role="tab" aria-selected="${c.scheduleMode === "scheduled"}" class="shadcn-tab" data-sched="scheduled" data-active="${c.scheduleMode === "scheduled"}">${esc(t("portal.compose.scheduled"))}</button>` +
          "</div>" +
          (c.scheduleMode === "scheduled"
            ? `<div class="form-grid-2"><div><label class="field-label" for="c-sched-at">${esc(t("portal.compose.fireAtLabel"))}</label><input id="c-sched-at" type="datetime-local" class="shadcn-input mono" value="${esc(c.scheduleAt)}" /></div><label class="shadcn-checkbox-row"><input id="c-respect-tz" type="checkbox" ${c.respectTimezone ? "checked" : ""} /> ${esc(t("portal.compose.respectTimezone"))}</label></div>`
            : "") +
          "</div>"
        : "") +
      "</div></div>";

    const jsonHtml =
      '<div class="shadcn-card card-pad stack-md">' +
      `<div class="row-between"><label class="text-sm font-medium" for="raw-json-ed">${esc(t("portal.compose.rawJsonTitle"))}</label><button type="button" id="btn-copy-json" class="shadcn-btn-outline btn-xs">${esc(t("common.copy"))}</button></div>` +
      `<textarea id="raw-json-ed" class="shadcn-textarea shadcn-textarea-code" rows="15">${esc(JSON.stringify(buildPushRequest(), null, 2))}</textarea>` +
      `<div class="row-between"><span class="text-xs text-muted">${esc(t("portal.compose.syncsWithForm"))}</span><button type="button" id="btn-apply-json" class="shadcn-btn-primary btn-xs">${esc(t("portal.compose.applyToForm"))}</button></div>` +
      "</div>";

    return (
      pageHeaderHtml(
        t("portal.compose.title"),
        `<code>${esc(currentApp()?.app_key || "")}</code>`,
        '<div class="shadcn-tabs-list" role="tablist">' +
          `<button type="button" role="tab" aria-selected="${state.composerTab === "form"}" class="shadcn-tab" data-comp-tab="form" data-active="${state.composerTab === "form"}">${esc(t("portal.compose.tabForm"))}</button>` +
          `<button type="button" role="tab" aria-selected="${state.composerTab === "json"}" class="shadcn-tab" data-comp-tab="json" data-active="${state.composerTab === "json"}">${esc(t("portal.compose.tabJson"))}</button>` +
          "</div>"
      ) +
      '<div class="compose-grid"><div class="stack-lg">' +
      (state.composerTab === "form" ? formHtml : jsonHtml) +
      '<div class="shadcn-card compose-footer">' +
      `<div class="row"><span id="compose-byte-count" class="mono text-xs tabular-nums ${over ? "text-red font-semibold" : "text-muted"}">${fmt(bytes)} / ${fmt(PAYLOAD_MAX_BYTES)} B</span>` +
      `<progress id="compose-byte-meter" class="byte-meter ${over ? "over" : ""}" value="${Math.min(bytes, PAYLOAD_MAX_BYTES)}" max="${PAYLOAD_MAX_BYTES}"></progress></div>` +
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

  async function openInspectTaskModal(taskId) {
    const task = state.tasksPage.items.find((x) => String(x.task_id) === String(taskId))
      || (state.overview.recent_tasks || []).find((x) => String(x.task_id) === String(taskId));
    let funnel = {};
    try { funnel = (await api("GET", `${appBase()}/tasks/${encodeURIComponent(taskId)}/stats`)).funnel || {}; } catch (_) {}
    UI.openModal({
      title: t("portal.campaigns.inspectTitle", { id: taskId }),
      wide: true,
      bodyHtml:
        '<div class="metric-strip">' +
        ["accepted", "dispatched", "delivered", "displayed"].map((k) =>
          `<div class="metric-strip-item"><div class="kpi-label">${esc(t("funnel." + k))}</div><div class="metric-strip-value">${fmt(funnel[k] || 0)}</div></div>`
        ).join("") +
        `</div><div class="text-xs text-muted mb-2 mono">${esc(t("common.source"))}: ${esc(UI.taskSourceLabel(task?.source))}</div>` +
        `<pre class="code-block code-block-soft">${esc(JSON.stringify(task || {}, null, 2))}</pre>`,
      footerHtml: `<button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.close"))}</button>`,
      onMount: () => document.getElementById("m-ok").addEventListener("click", UI.closeModal),
    });
  }

  function openQuickTestModal(prefillDevice) {
    if (!state.appId || !canOperate()) return UI.toast(t("portal.quickTest.roleRequired"), t("portal.quickTest.roleRequiredDesc"), "error");
    UI.openModal({
      title: t("portal.quickTest.modalTitle"),
      bodyHtml:
        '<form id="qt-form" class="stack-md">' +
        '<div class="form-grid-2">' +
        `<div><label class="field-label" for="qt-type">${esc(t("common.targetType"))}</label><select id="qt-type" class="shadcn-select"><option value="device" ${prefillDevice ? "selected" : ""}>device</option><option value="user" ${!prefillDevice ? "selected" : ""}>user</option><option value="topic">topic</option></select></div>` +
        `<div><label class="field-label" for="qt-target">${esc(t("common.target"))}</label><input id="qt-target" class="shadcn-input mono" value="${esc(prefillDevice || "user-1")}" /></div>` +
        "</div>" +
        `<div><label class="field-label" for="qt-title">${esc(t("common.title"))}</label><input id="qt-title" class="shadcn-input" value="${esc(t("portal.quickTest.defaultTitle"))}" /></div>` +
        `<div><label class="field-label" for="qt-body">${esc(t("common.body"))}</label><input id="qt-body" class="shadcn-input" value="${esc(t("portal.quickTest.defaultBody"))}" /></div>` +
        "</form>",
      footerHtml: `<button type="button" id="qt-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="qt-form" id="qt-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.quickTest.sendBtn"))}</span></button>`,
      onMount: () => {
        document.getElementById("qt-c").addEventListener("click", UI.closeModal);
        document.getElementById("qt-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          const tt = document.getElementById("qt-type").value;
          const tg = document.getElementById("qt-target").value.trim();
          const body = { target_type: tt, payload: { title: document.getElementById("qt-title").value, body: document.getElementById("qt-body").value } };
          if (tt === "user") body.user_ids = [tg];
          if (tt === "device") body.device_ids = [tg];
          if (tt === "topic") body.topic = tg;
          const btn = document.getElementById("qt-s");
          UI.setButtonLoading(btn, true);
          try {
            const res = await api("POST", `${appBase()}/push`, body);
            UI.closeModal();
            UI.toast(t("portal.quickTest.sentToast"), `task_id=${res.task_id}`);
            await loadAppData();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("portal.quickTest.failedToast"), err.message, "error");
          }
        });
      },
    });
  }

  function openNewAppModal() {
    UI.openModal({
      title: t("portal.newApp.modalTitle"),
      bodyHtml:
        '<form id="na-form" class="stack-md" novalidate>' +
        `<div><label class="field-label" for="na-key">${esc(t("common.appKey"))}</label><input id="na-key" class="shadcn-input mono" placeholder="acme_mobile_prod" required /></div>` +
        `<div><label class="field-label" for="na-name">${esc(t("portal.newApp.displayNameLabel"))}</label><input id="na-name" class="shadcn-input" placeholder="Acme Mobile Prod" required /></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="na-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.newApp.createBtn"))}</span></button>`,
      onMount: () => {
        const keyEl = document.getElementById("na-key");
        const nameEl = document.getElementById("na-name");
        const checkKey = UI.validateField(keyEl, (v) => v.trim().length > 0, t("common.requiredField"));
        const checkName = UI.validateField(nameEl, (v) => v.trim().length > 0, t("common.requiredField"));
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("na-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkKey()) return keyEl.focus();
          if (!checkName()) return nameEl.focus();
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            const res = await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/apps`, {
              app_key: keyEl.value.trim(),
              name: nameEl.value.trim(),
            });
            UI.closeModal();
            showSecretOnceModal(t("portal.newApp.createdModalTitle"), res.app_secret, `app_id: ${res.app_id}\napp_key: ${res.app_key}`);
            state.appId = String(res.app_id);
            await loadApps();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("portal.newApp.createFailed"), err.message, "error");
          }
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
        `<label class="field-label" for="vc-json">JSON</label>` +
        `<textarea id="vc-json" class="shadcn-textarea shadcn-textarea-code" rows="10">${esc(JSON.stringify(sample, null, 2))}</textarea>`,
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.settings.saveEncryptedBtn"))}</span></button>`,
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("m-s").addEventListener("click", async () => {
          const btn = document.getElementById("m-s");
          let parsed;
          try {
            parsed = JSON.parse(document.getElementById("vc-json").value);
          } catch (err) {
            return UI.toast(t("portal.settings.saveFailed"), err.message, "error");
          }
          UI.setButtonLoading(btn, true);
          try {
            await api("PUT", `${appBase()}/vendor-configs`, parsed);
            UI.closeModal();
            UI.toast(t("portal.settings.vendorSavedToast"), t("portal.settings.vendorSavedDesc", { vendor: vendor.toUpperCase() }));
            await loadApps();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("portal.settings.saveFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function openRegisterDeviceModal() {
    UI.openModal({
      title: t("portal.devices.regModalTitle"),
      bodyHtml:
        '<form id="rd-form" class="stack-md" novalidate>' +
        '<div class="form-grid-2">' +
        `<div><label class="field-label" for="rd-id">${esc(t("common.device"))}</label><input id="rd-id" class="shadcn-input mono" required /></div>` +
        `<div><label class="field-label" for="rd-u">${esc(t("common.user"))}</label><input id="rd-u" class="shadcn-input mono" /></div>` +
        `<div><label class="field-label" for="rd-p">${esc(t("common.platform"))}</label><select id="rd-p" class="shadcn-select"><option value="ios">ios</option><option value="android">android</option><option value="web">web</option></select></div>` +
        `<div><label class="field-label" for="rd-v">${esc(t("common.vendor"))}</label><select id="rd-v" class="shadcn-select"><option value="apns">apns</option><option value="fcm">fcm</option><option value="webpush">webpush</option><option value="hms">hms</option><option value="xiaomi">xiaomi</option><option value="none">none</option></select></div>` +
        `</div><div><label class="field-label" for="rd-tok">${esc(t("common.pushToken"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="rd-tok" class="shadcn-input mono" /></div>` +
        `<div><label class="field-label" for="rd-tags">${esc(t("common.tags"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="rd-tags" class="shadcn-input mono" placeholder="vip, beta" /></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="rd-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.register"))}</span></button>`,
      onMount: () => {
        const idEl = document.getElementById("rd-id");
        const checkId = UI.validateField(idEl, (v) => v.trim().length > 0, t("common.requiredField"));
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("rd-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkId()) return idEl.focus();
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            await api("POST", `${appBase()}/devices`, {
              device_id: idEl.value.trim(),
              user_id: document.getElementById("rd-u").value.trim(),
              platform: document.getElementById("rd-p").value,
              vendor: document.getElementById("rd-v").value,
              push_token: document.getElementById("rd-tok").value.trim(),
              tags: splitCSV(document.getElementById("rd-tags").value),
            });
            UI.closeModal();
            UI.toast(t("portal.devices.regSuccess"), t("portal.devices.regSuccessDesc"));
            await loadAppData();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("portal.devices.regFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function openNewTemplateModal() {
    UI.openModal({
      title: t("portal.templates.modalTitle"),
      bodyHtml:
        '<form id="nt-form" class="stack-md" novalidate>' +
        `<div class="form-grid-2"><div><label class="field-label" for="nt-code">${esc(t("portal.templates.codeLabel"))}</label><input id="nt-code" class="shadcn-input mono" required /></div><div><label class="field-label" for="nt-loc">${esc(t("common.locale"))}</label><input id="nt-loc" class="shadcn-input mono" value="en-US" /></div></div>` +
        `<div><label class="field-label" for="nt-title">${esc(t("portal.templates.titleLabel"))}</label><input id="nt-title" class="shadcn-input" required /></div>` +
        `<div><label class="field-label" for="nt-body">${esc(t("portal.templates.bodyLabel"))}</label><textarea id="nt-body" class="shadcn-textarea" rows="2"></textarea></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="nt-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.save"))}</span></button>`,
      onMount: () => {
        const codeEl = document.getElementById("nt-code");
        const titleEl = document.getElementById("nt-title");
        const checkCode = UI.validateField(codeEl, (v) => v.trim().length > 0, t("common.requiredField"));
        const checkTitle = UI.validateField(titleEl, (v) => v.trim().length > 0, t("common.requiredField"));
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("nt-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkCode()) return codeEl.focus();
          if (!checkTitle()) return titleEl.focus();
          const payload = {
            template_code: codeEl.value.trim(),
            locale: document.getElementById("nt-loc").value.trim() || "en-US",
            title_tpl: titleEl.value,
            body_tpl: document.getElementById("nt-body").value,
          };
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            const res = await api("POST", `${appBase()}/templates`, payload);
            state.templates = [Object.assign({}, payload, { version: res.version || 1 })].concat(state.templates.filter((x) => x.template_code !== payload.template_code));
            UI.closeModal();
            renderViewContent();
            UI.toast(t("portal.templates.savedToast"), payload.template_code);
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("portal.templates.saveFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function bindCampaignRowActions() {
    document.querySelectorAll('[data-jump="compose"]').forEach((b) =>
      b.addEventListener("click", () => setView("compose"))
    );
    const clr = document.getElementById("btn-clear-cmp-filters");
    if (clr) clr.addEventListener("click", () => {
      state.campaignSearch = "";
      state.campaignStatusFilter = "All";
      state.campaignSourceFilter = "All";
      UI.resetPageState(state.tasksPage);
      loadTasksPage(false);
    });
    UI.bindClickableRows(document, "tr[data-inspect-task]", (row) => openInspectTaskModal(row.getAttribute("data-inspect-task")));
    document.querySelectorAll("button[data-inspect-task]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        openInspectTaskModal(b.getAttribute("data-inspect-task"));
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
        state.composer.targetType = task.target_type || "user";
        state.composer.qos = Number(task.qos || 0);
        setView("compose");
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
              const res = await api("POST", `${appBase()}/tasks/${encodeURIComponent(id)}/cancel`, {});
              UI.toast(res.cancelled ? t("portal.campaigns.cancelledToast") : t("portal.campaigns.cannotCancelToast"), id);
              await loadAppData();
            } catch (err) {
              UI.toast(t("portal.campaigns.cancelFailed"), err.message, "error");
              throw err;
            }
          },
        });
      })
    );
  }

  function bindPageControls(containerId, ps, loader) {
    const el = document.getElementById(containerId);
    if (!el) return;
    UI.bindPagination(el, containerId.replace(/-pg$/, ""), {
      onPrev: () => {
        if (ps.page <= 1) return;
        ps.page--;
        loader(true);
      },
      onNext: () => {
        if (!ps.hasMore || !ps.nextCursor) return;
        ps.cursors[ps.page] = ps.nextCursor;
        ps.page++;
        loader(true);
      },
      onLimitChange: (lim) => {
        ps.limit = lim;
        UI.resetPageState(ps);
        loader(true);
      },
    });
  }

  function updateCampaignsTable() {
    const tbody = document.getElementById("campaigns-tbody");
    if (tbody) tbody.innerHTML = renderCampaignRows();
    const pg = document.getElementById("campaigns-pg");
    if (pg) pg.innerHTML = renderCampaignsPagination();
    bindCampaignRowActions();
    bindPageControls("campaigns-pg", state.tasksPage, loadTasksPage);
  }

  function bindDeviceRowActions() {
    document.querySelectorAll("[data-open-reg-dev]").forEach((b) =>
      b.addEventListener("click", openRegisterDeviceModal)
    );
    const clr = document.getElementById("btn-clear-dev-filters");
    if (clr) clr.addEventListener("click", () => {
      state.deviceSearch = "";
      state.devicePlatformFilter = "All";
      UI.resetPageState(state.devicesPage);
      loadDevicesPage(false);
    });
    UI.bindClickableRows(document, "tr[data-inspect-dev]", (row) => openDeviceDetailsModal(row.getAttribute("data-inspect-dev")));
    document.querySelectorAll("[data-test-dev]").forEach((b) =>
      b.addEventListener("click", (e) => { e.stopPropagation(); openQuickTestModal(b.getAttribute("data-test-dev")); })
    );
    document.querySelectorAll("[data-copy-dev]").forEach((b) =>
      b.addEventListener("click", (e) => { e.stopPropagation(); UI.copyText(b.getAttribute("data-copy-dev"), t("portal.devices.copiedToast")); })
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
              await api("DELETE", `${appBase()}/devices/${encodeURIComponent(id)}`);
              UI.toast(t("portal.devices.deletedToast"), id);
              await loadAppData();
            } catch (err) {
              UI.toast(t("portal.devices.deleteFailed"), err.message, "error");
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
    bindDeviceRowActions();
    bindPageControls("devices-pg", state.devicesPage, loadDevicesPage);
  }

  function bindMemberRowActions() {
    document.querySelectorAll("[data-del-member]").forEach((b) =>
      b.addEventListener("click", () => {
        const uid = b.getAttribute("data-del-member");
        UI.confirm({
          title: t("confirm.removeMemberTitle", { id: uid }),
          description: t("confirm.removeMemberDesc"),
          confirmLabel: t("common.remove"),
          danger: true,
          onConfirm: async () => {
            try {
              await api("DELETE", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members/${encodeURIComponent(uid)}`);
              UI.toast(t("portal.team.removedToast"), uid);
              await loadMembersPage(false);
            } catch (err) {
              UI.toast(t("portal.team.removeFailed"), err.message, "error");
              throw err;
            }
          },
        });
      })
    );
  }

  function updateMembersTable() {
    const tbody = document.getElementById("members-tbody");
    if (tbody) tbody.innerHTML = renderMemberRows();
    const pg = document.getElementById("members-pg");
    if (pg) pg.innerHTML = renderMembersPagination();
    bindMemberRowActions();
    bindPageControls("members-pg", state.membersPage, loadMembersPage);
  }

  function bindAuditRowActions() {
    const clr = document.getElementById("btn-clear-aud-search");
    if (clr) clr.addEventListener("click", () => {
      state.auditSearch = "";
      const inp = document.getElementById("inp-aud-search");
      if (inp) { inp.value = ""; inp.focus(); }
      UI.resetPageState(state.auditPage);
      loadAuditPage(true);
    });
  }

  function updateAuditTable() {
    const tbody = document.getElementById("audit-tbody");
    if (tbody) tbody.innerHTML = renderAuditRows();
    const pg = document.getElementById("audit-pg");
    if (pg) pg.innerHTML = renderAuditPagination();
    bindAuditRowActions();
    bindPageControls("audit-pg", state.auditPage, loadAuditPage);
  }

  function bindView() {
    UI.bindTabKeyboard(document.getElementById("view-root"));

    const retryBtn = document.getElementById("btn-retry-load");
    if (retryBtn) retryBtn.addEventListener("click", loadAppData);

    document.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => setView(b.getAttribute("data-jump")))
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
        resetAllPages();
        await loadActiveView();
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
        b.addEventListener("click", () => { state.overviewChart = b.getAttribute("data-ov-chart"); renderViewContent(); })
      );
      document.querySelectorAll("button.list-row[data-inspect-task]").forEach((b) =>
        b.addEventListener("click", () => openInspectTaskModal(b.getAttribute("data-inspect-task")))
      );
      const rf = document.getElementById("btn-refresh-ov");
      if (rf) rf.addEventListener("click", loadAppData);
      const canvas = document.getElementById("overview-chart");
      if (canvas) {
        const isDark = UI.getTheme() === "dark";
        const primary = isDark ? "#e4e4e7" : "#18181b";
        const soft = "#71717a";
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
            colors: [primary, primary, primary, soft, soft, "#dc2626", "#d97706"],
          });
        } else {
          const map = new Map();
          (state.overview.recent_tasks || []).slice().reverse().forEach((task) => {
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
              { label: "QoS 1", data: labels.length ? labels.map((l) => map.get(l).q1) : [0], color: primary },
              { label: "QoS 0", data: labels.length ? labels.map((l) => map.get(l).q0) : [0], color: soft },
            ],
          });
        }
      }
    }

    if (state.activeView === "campaigns") {
      const s = document.getElementById("inp-cmp-search");
      if (s) s.addEventListener("input", (e) => {
        state.campaignSearch = e.target.value;
        debouncedCampaignSearch();
      });
      const srcSel = document.getElementById("sel-cmp-source");
      if (srcSel) srcSel.addEventListener("change", (e) => {
        state.campaignSourceFilter = e.target.value;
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
      const rf = document.getElementById("btn-rf-tasks");
      if (rf) rf.addEventListener("click", () => loadTasksPage(false));
      bindCampaignRowActions();
      bindPageControls("campaigns-pg", state.tasksPage, loadTasksPage);
    }

    if (state.activeView === "audiences") {
      document.querySelectorAll("[data-aud-tab]").forEach((b) =>
        b.addEventListener("click", () => { state.audienceTab = b.getAttribute("data-aud-tab"); renderViewContent(); })
      );
      document.querySelectorAll("[data-target-seg]").forEach((b) =>
        b.addEventListener("click", () => {
          const seg = state.segments.find((x) => x.id === b.getAttribute("data-target-seg"));
          if (!seg) return;
          state.composer.targetType = "tag";
          state.composer.tagAll = seg.all.join(", ");
          state.composer.tagAny = seg.any.join(", ");
          state.composer.tagNot = seg.not.join(", ");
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
            title: t("portal.audiences.unsubTitle", { topic: tp }),
            bodyHtml: `<form id="u-form"><label class="field-label" for="u-id">${esc(t("common.user"))}</label><input id="u-id" class="shadcn-input mono" placeholder="user-1" required /></form>`,
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="u-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.unsubscribe"))}</span></button>`,
            onMount: () => {
              const idEl = document.getElementById("u-id");
              const checkId = UI.validateField(idEl, (v) => v.trim().length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("u-form").addEventListener("submit", async (e) => {
                e.preventDefault();
                if (!checkId()) return idEl.focus();
                const btn = document.getElementById("m-s");
                UI.setButtonLoading(btn, true);
                try {
                  await api("POST", `${appBase()}/topics/unsubscribe`, { user_id: idEl.value.trim(), topics: [tp] });
                  UI.closeModal();
                  UI.toast(t("portal.audiences.unsubSuccess"), tp);
                } catch (err) {
                  UI.setButtonLoading(btn, false);
                  UI.toast(t("portal.audiences.unsubFailed"), err.message, "error");
                }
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
              '<form id="ns-form" class="stack-md" novalidate>' +
              `<div><label class="field-label" for="ns-name">${esc(t("common.name"))}</label><input id="ns-name" class="shadcn-input" required /></div>` +
              '<div><label class="field-label" for="ns-all">ALL</label><input id="ns-all" class="shadcn-input mono" placeholder="vip" /></div>' +
              '<div><label class="field-label" for="ns-any">ANY</label><input id="ns-any" class="shadcn-input mono" placeholder="beta, ios" /></div>' +
              '<div><label class="field-label" for="ns-not">NOT</label><input id="ns-not" class="shadcn-input mono" placeholder="muted" /></div>' +
              "</form>",
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="ns-form" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.save"))}</button>`,
            onMount: () => {
              const nameEl = document.getElementById("ns-name");
              const checkName = UI.validateField(nameEl, (v) => v.trim().length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("ns-form").addEventListener("submit", (e) => {
                e.preventDefault();
                if (!checkName()) return nameEl.focus();
                state.segments.unshift({ id: "seg_" + Date.now(), name: nameEl.value.trim(), all: splitCSV(document.getElementById("ns-all").value), any: splitCSV(document.getElementById("ns-any").value), not: splitCSV(document.getElementById("ns-not").value) });
                UI.closeModal();
                renderViewContent();
              });
            },
          });
        } else {
          UI.openModal({
            title: t("portal.audiences.subModalTitle"),
            bodyHtml:
              '<form id="sub-form" class="stack-md" novalidate>' +
              `<div><label class="field-label" for="s-u">${esc(t("common.user"))}</label><input id="s-u" class="shadcn-input mono" placeholder="user-1" required /></div>` +
              `<div><label class="field-label" for="s-t">${esc(t("portal.audiences.topicsPlaceholder"))}</label><input id="s-t" class="shadcn-input mono" placeholder="order-updates" required /></div>` +
              "</form>",
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="sub-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.subscribe"))}</span></button>`,
            onMount: () => {
              const uEl = document.getElementById("s-u");
              const tEl = document.getElementById("s-t");
              const checkU = UI.validateField(uEl, (v) => v.trim().length > 0, t("common.requiredField"));
              const checkT = UI.validateField(tEl, (v) => splitCSV(v).length > 0, t("common.requiredField"));
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("sub-form").addEventListener("submit", async (e) => {
                e.preventDefault();
                if (!checkU()) return uEl.focus();
                if (!checkT()) return tEl.focus();
                const topics = splitCSV(tEl.value);
                const btn = document.getElementById("m-s");
                UI.setButtonLoading(btn, true);
                try {
                  await api("POST", `${appBase()}/topics/subscribe`, { user_id: uEl.value.trim(), topics });
                  topics.forEach((tp) => { if (!state.topics.includes(tp)) state.topics.unshift(tp); });
                  UI.closeModal();
                  renderViewContent();
                  UI.toast(t("portal.audiences.subSuccess"), topics.join(", "));
                } catch (err) {
                  UI.setButtonLoading(btn, false);
                  UI.toast(t("portal.audiences.subFailed"), err.message, "error");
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
        debouncedDeviceSearch();
      });
      const sp = document.getElementById("sel-dev-plat");
      if (sp) sp.addEventListener("change", (e) => {
        state.devicePlatformFilter = e.target.value;
        UI.resetPageState(state.devicesPage);
        loadDevicesPage(true);
      });
      const rf = document.getElementById("btn-rf-devs");
      if (rf) rf.addEventListener("click", () => Promise.all([loadDevicesPage(false), loadDeviceAnalytics()]));
      const reg = document.getElementById("btn-reg-dev");
      if (reg) reg.addEventListener("click", openRegisterDeviceModal);
      bindDeviceRowActions();
      bindPageControls("devices-pg", state.devicesPage, loadDevicesPage);
    }

    if (state.activeView === "templates") {
      const nt = document.getElementById("btn-new-tpl");
      if (nt) nt.addEventListener("click", openNewTemplateModal);
      document.querySelectorAll("[data-open-new-tpl]").forEach((b) =>
        b.addEventListener("click", openNewTemplateModal)
      );
      document.querySelectorAll("[data-use-tpl]").forEach((b) =>
        b.addEventListener("click", () => {
          const tpl = state.templates.find((x) => x.template_code === b.getAttribute("data-use-tpl"));
          if (!tpl) return;
          state.composer.templateCode = tpl.template_code;
          state.composer.title = tpl.title_tpl;
          state.composer.body = tpl.body_tpl;
          setView("compose");
        })
      );
    }

    if (state.activeView === "traces") {
      const inp = document.getElementById("inp-trace-id");
      if (inp) inp.addEventListener("input", (e) => { state.traceMsgId = e.target.value; });
      const form = document.getElementById("trace-form");
      if (form) form.addEventListener("submit", async (e) => {
        e.preventDefault();
        const id = state.traceMsgId.trim();
        if (!id) return inp && inp.focus();
        const btn = document.getElementById("btn-trace-go");
        UI.setButtonLoading(btn, true);
        try {
          const res = await api("GET", `${appBase()}/messages/${encodeURIComponent(id)}/trace`);
          state.traceEvents = res.events || [];
          renderViewContent();
        } catch (err) {
          UI.setButtonLoading(btn, false);
          UI.toast(t("portal.traces.failedToast"), err.message, "error");
        }
      });
      const openTrace = (idx) => {
        const j = JSON.stringify(state.traceEvents[Number(idx)], null, 2);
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
      };
      UI.bindClickableRows(document, "tr[data-trace-json]", (row) => openTrace(row.getAttribute("data-trace-json")));
      document.querySelectorAll("button[data-trace-json]").forEach((b) =>
        b.addEventListener("click", (e) => {
          e.stopPropagation();
          openTrace(b.getAttribute("data-trace-json"));
        })
      );
    }

    if (state.activeView === "team") {
      document.querySelectorAll("[data-team-tab]").forEach((b) =>
        b.addEventListener("click", () => {
          state.teamTab = b.getAttribute("data-team-tab");
          renderViewContent();
          loadActiveView();
        })
      );
      const am = document.getElementById("btn-add-member");
      if (am) am.addEventListener("click", () => {
        UI.openModal({
          title: t("portal.team.modalTitle"),
          bodyHtml:
            '<form id="tm-form" class="stack-md" novalidate>' +
            `<div><label class="field-label" for="tm-u">${esc(t("portal.team.colUserId"))}</label><input id="tm-u" class="shadcn-input mono" required /></div>` +
            `<div><label class="field-label" for="tm-r">${esc(t("common.role"))}</label><select id="tm-r" class="shadcn-select"><option value="viewer">${esc(roleLabel("viewer"))}</option><option value="operator">${esc(roleLabel("operator"))}</option><option value="owner">${esc(roleLabel("owner"))}</option></select></div>` +
            "</form>",
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="tm-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("portal.team.saveMemberBtn"))}</span></button>`,
          onMount: () => {
            const uEl = document.getElementById("tm-u");
            const checkU = UI.validateField(uEl, (v) => v.trim().length > 0, t("common.requiredField"));
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("tm-form").addEventListener("submit", async (e) => {
              e.preventDefault();
              if (!checkU()) return uEl.focus();
              const btn = document.getElementById("m-s");
              UI.setButtonLoading(btn, true);
              try {
                await api("POST", `/portal/v1/tenants/${encodeURIComponent(state.tenantId)}/members`, {
                  user_id: uEl.value.trim(),
                  role: document.getElementById("tm-r").value,
                });
                UI.closeModal();
                UI.toast(t("portal.team.updatedToast"), t("portal.team.updatedDesc"));
                await loadMembersPage(false);
              } catch (err) {
                UI.setButtonLoading(btn, false);
                UI.toast(t("portal.team.updateFailed"), err.message, "error");
              }
            });
          },
        });
      });
      if (state.teamTab === "members") {
        bindMemberRowActions();
        bindPageControls("members-pg", state.membersPage, loadMembersPage);
      } else {
        const as = document.getElementById("inp-aud-search");
        if (as) as.addEventListener("input", (e) => {
          state.auditSearch = e.target.value;
          debouncedAuditSearch();
        });
        bindAuditRowActions();
        bindPageControls("audit-pg", state.auditPage, loadAuditPage);
      }
    }

    if (state.activeView === "settings") {
      document.querySelectorAll("[data-cfg-vendor]").forEach((b) =>
        b.addEventListener("click", () => openVendorModal(b.getAttribute("data-cfg-vendor")))
      );
      const whForm = document.getElementById("wh-form");
      if (whForm) whForm.addEventListener("submit", async (e) => {
        e.preventDefault();
        const btn = document.getElementById("btn-save-wh");
        UI.setButtonLoading(btn, true);
        try {
          await api("PUT", `${appBase()}/webhook`, {
            webhook_url: document.getElementById("wh-url").value.trim(),
            webhook_secret: document.getElementById("wh-secret").value,
          });
          document.getElementById("wh-secret").value = "";
          UI.toast(t("portal.settings.webhookUpdatedToast"), t("portal.settings.webhookUpdatedDesc"));
          await loadApps();
        } catch (err) {
          UI.setButtonLoading(btn, false);
          UI.toast(t("portal.settings.webhookFailedToast"), err.message, "error");
        }
      });
      const rs = document.getElementById("btn-rotate-secret");
      if (rs) rs.addEventListener("click", () => {
        UI.confirm({
          title: t("confirm.rotateSecretTitle"),
          description: t("confirm.rotateSecretDesc"),
          confirmLabel: t("portal.settings.rotateBtn"),
          danger: true,
          onConfirm: async () => {
            try {
              const res = await api("POST", `${appBase()}/secret/rotate`, { grace_period_sec: 86400 });
              showSecretOnceModal(t("portal.settings.rotatedModalTitle"), res.app_secret, t("portal.settings.prevExpires", { time: UI.formatTime(res.prev_expires_at) }));
            } catch (err) {
              UI.toast(t("portal.settings.rotationFailed"), err.message, "error");
              throw err;
            }
          },
        });
      });
    }

    if (state.activeView === "compose") {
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
      const cj = document.getElementById("btn-copy-json");
      if (cj) cj.addEventListener("click", () => UI.copyText(document.getElementById("raw-json-ed").value, t("portal.compose.jsonCopied")));
      const aj = document.getElementById("btn-apply-json");
      if (aj) aj.addEventListener("click", () => {
        try {
          const p = JSON.parse(document.getElementById("raw-json-ed").value);
          if (p.target_type) state.composer.targetType = p.target_type;
          if (p.payload?.title !== undefined) state.composer.title = p.payload.title;
          if (p.payload?.body !== undefined) state.composer.body = p.payload.body;
          state.composerTab = "form";
          renderViewContent();
        } catch (err) { UI.toast(t("portal.compose.invalidJson"), err.message, "error"); }
      });
      const pub = document.getElementById("btn-review-push");
      if (pub) pub.addEventListener("click", () => {
        const req = buildPushRequest();
        UI.openModal({
          title: t("portal.compose.reviewModalTitle"),
          bodyHtml: `<pre class="code-block code-block-soft">${esc(JSON.stringify(req, null, 2))}</pre>`,
          footerHtml: `<button type="button" id="m-b" class="shadcn-btn-outline btn-xs">${esc(t("common.back"))}</button><button type="button" id="m-p" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.publish"))}</span></button>`,
          onMount: () => {
            document.getElementById("m-b").addEventListener("click", UI.closeModal);
            document.getElementById("m-p").addEventListener("click", async () => {
              const btn = document.getElementById("m-p");
              UI.setButtonLoading(btn, true);
              try {
                const res = await api("POST", `${appBase()}/push`, req);
                UI.closeModal();
                UI.toast(t("portal.compose.pushAccepted"), `task_id=${res.task_id}`);
                setView("campaigns");
                await loadAppData();
              } catch (err) {
                UI.setButtonLoading(btn, false);
                UI.toast(t("portal.compose.publishFailed"), err.message, "error");
              }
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
    UI.bindTabKeyboard(document.getElementById("compose-right-pane"));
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
    const bytes = new TextEncoder().encode(JSON.stringify(buildPushRequest())).length;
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
    if (pubBtn) pubBtn.disabled = over || !canOperate();
  }

  function renderViewContent() {
    const root = document.getElementById("view-root");
    if (!root) return;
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
      `<select class="shadcn-select text-xs" data-sel="tenant" aria-label="${esc(t("admin.apps.colTenant"))}">` +
      (state.tenants.length
        ? state.tenants.map((tn) => `<option value="${esc(tn.tenant_id)}" ${String(tn.tenant_id) === String(state.tenantId) ? "selected" : ""}>${esc(tn.name)} [${esc(roleLabel(tn.role))}]</option>`).join("")
        : `<option value="">${esc(t("portal.noTenants"))}</option>`) +
      "</select>";
    const aSel =
      `<div class="row"><select class="shadcn-select text-xs flex-1" data-sel="app" aria-label="${esc(t("common.appKey"))}">` +
      (state.apps.length
        ? state.apps.map((a) => `<option value="${esc(a.app_id)}" ${String(a.app_id) === String(state.appId) ? "selected" : ""}>${esc(a.name)}</option>`).join("")
        : `<option value="">${esc(t("portal.noApps"))}</option>`) +
      "</select>" +
      (isOwner() ? `<button type="button" class="shadcn-btn-outline btn-icon" data-action="new-app" aria-label="${esc(t("portal.newAppTitleAttr"))}" title="${esc(t("portal.newAppTitleAttr"))}">${icon("plus", "ui-icon-xs")}</button>` : "") +
      "</div>";

    const crumbs = state.activeView === "compose"
      ? [currentTenant()?.slug || "tenant", t("portal.nav.campaigns"), t("portal.bc.compose")]
      : [labelMap[state.activeView] || t("portal.nav.overview")];

    document.getElementById("app").innerHTML = UI.renderShell({
      brandTitle: "NeoPush",
      brandSubtitle: t("portal.brandSubtitle"),
      brandIcon: "bell",
      navItems: getNavItems(),
      activeView: state.activeView,
      breadcrumb: crumbs,
      statusText: roleLabel(currentRole()),
      statusTone: "ok",
      showTest: canOperate(),
      showNew: false,
      sidebarTopHtml: tSel + aSel,
      footerHtml:
        `<div class="text-11 text-muted truncate">${esc(state.user?.email || state.user?.name || "")}</div>` +
        `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-action="logout"><span class="row">${icon("log-out", "ui-icon-xs")}${esc(t("common.signOut"))}</span></button>`,
    });
    UI.bindShellEvents({
      onNav: (id) => setView(id),
      onTest: () => openQuickTestModal(),
      onNew: () => setView("compose"),
    });
    renderViewContent();
  }

  UI.initTheme(() => { if (state.authenticated && state.activeView === "overview") renderViewContent(); });
  UI.syncViewToUrl(state.activeView, true);
  initSession();
})();
