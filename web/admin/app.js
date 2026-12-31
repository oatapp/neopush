(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const t = UI.t;
  const th = UI.th;

  const VALID_VIEWS = ["overview", "tenants", "apps", "admins", "security", "audit"];

  const state = {
    authenticated: false,
    csrfToken: "",
    adminUser: null,
    activeView: UI.readViewFromUrl(VALID_VIEWS, "overview"),
    loading: false,
    showSkeleton: false,
    loadError: "",
    overview: { tenant_count: 0, app_count: 0, active_connections: 0, recent_dlq_count: 0, funnel_totals: {}, partition_health: {} },
    recentAuditLogs: [],
    tenantsPage: UI.createPageState(20),
    appsPage: UI.createPageState(20),
    adminsPage: UI.createPageState(20),
    auditPage: UI.createPageState(20),
    tenantSearch: "",
    appSearch: "",
    adminSearch: "",
    auditSearch: "",
    lastRotateResult: null,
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

  async function initSession() {
    try {
      const me = await api("GET", "/admin/v1/me");
      state.authenticated = true;
      state.csrfToken = me.csrf_token || "";
      state.adminUser = me;
      renderAll();
      await loadActiveView();
    } catch (_) {
      state.authenticated = false;
      renderAll();
    }
  }

  async function loadOverview() {
    const [ov, auRes] = await Promise.all([
      api("GET", "/admin/v1/overview"),
      api("GET", "/admin/v1/audit-logs?limit=5"),
    ]);
    state.overview = ov || state.overview;
    state.recentAuditLogs = auRes.audit_logs || [];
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

  async function loadTenantsPage(partial) {
    const q = buildPageQuery(state.tenantsPage, { q: state.tenantSearch });
    await loadListPage(state.tenantsPage, `/admin/v1/tenants?${q}`, "tenants", () => {
      if (state.activeView === "tenants") {
        if (partial && document.getElementById("tenants-tbody")) updateTenantsTable();
        else renderViewContent();
      }
    });
  }

  async function loadAppsPage(partial) {
    const q = buildPageQuery(state.appsPage, { q: state.appSearch });
    await loadListPage(state.appsPage, `/admin/v1/apps?${q}`, "apps", () => {
      if (state.activeView === "apps") {
        if (partial && document.getElementById("apps-tbody")) updateAppsTable();
        else renderViewContent();
      }
    });
  }

  async function loadAdminsPage(partial) {
    const q = buildPageQuery(state.adminsPage, { q: state.adminSearch });
    await loadListPage(state.adminsPage, `/admin/v1/admins?${q}`, "admins", () => {
      if (state.activeView === "admins") {
        if (partial && document.getElementById("admins-tbody")) updateAdminsTable();
        else renderViewContent();
      }
    });
  }

  async function loadAuditPage(partial) {
    const q = buildPageQuery(state.auditPage, { q: state.auditSearch });
    await loadListPage(state.auditPage, `/admin/v1/audit-logs?${q}`, "audit_logs", () => {
      if (state.activeView === "audit") {
        if (partial && document.getElementById("audit-tbody")) updateAuditTable();
        else renderViewContent();
      }
    });
  }

  async function loadActiveView() {
    if (!state.authenticated) return;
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
      } else if (state.activeView === "tenants") {
        await loadTenantsPage(false);
      } else if (state.activeView === "apps") {
        await loadAppsPage(false);
      } else if (state.activeView === "admins") {
        await loadAdminsPage(false);
      } else if (state.activeView === "security") {
        const ov = await api("GET", "/admin/v1/overview");
        state.overview = ov || state.overview;
      } else if (state.activeView === "audit") {
        await loadAuditPage(false);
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

  function loadAll() {
    return state.authenticated ? loadActiveView() : initSession();
  }

  const debouncedTenantSearch = UI.debounce(() => {
    UI.resetPageState(state.tenantsPage);
    loadTenantsPage(true);
  }, 250);

  const debouncedAppSearch = UI.debounce(() => {
    UI.resetPageState(state.appsPage);
    loadAppsPage(true);
  }, 250);

  const debouncedAdminSearch = UI.debounce(() => {
    UI.resetPageState(state.adminsPage);
    loadAdminsPage(true);
  }, 250);

  const debouncedAuditSearch = UI.debounce(() => {
    UI.resetPageState(state.auditPage);
    loadAuditPage(true);
  }, 250);

  function renderAuthView() {
    document.title = t("admin.docTitle");
    const themeLabel = UI.getTheme() === "dark" ? t("shell.themeDark") : t("shell.themeLight");
    document.getElementById("app").innerHTML =
      '<div class="auth-shell">' +
      '<div class="auth-theme-corner">' +
      `<button type="button" id="auth-lang-btn" class="shadcn-btn-ghost btn-xs" aria-label="${esc(t("shell.switchLang"))}">${icon("globe", "ui-icon-xs")}<span class="lang-label">${esc(t("shell.langShort"))}</span></button>` +
      `<button type="button" id="auth-theme-btn" class="shadcn-btn-ghost btn-xs">${icon("sun-moon", "ui-icon-xs")}<span class="theme-label">${esc(themeLabel)}</span></button>` +
      "</div>" +
      '<div class="shadcn-card auth-card">' +
      '<div class="auth-brand">' +
      `<div class="brand-mark">${icon("shield")}</div>` +
      `<div><div class="brand-title">NeoPush</div><div class="brand-sub">${esc(t("admin.authSubtitle"))}</div></div>` +
      "</div>" +
      `<h1 class="page-title mb-1">${esc(t("admin.authTitle"))}</h1>` +
      `<p class="text-xs text-muted mb-4">${esc(t("admin.authDesc"))}</p>` +
      '<form id="login-form" class="stack-md" novalidate>' +
      `<div><label class="field-label" for="login-user">${esc(t("admin.authUserLabel"))}</label><input id="login-user" class="shadcn-input" autocomplete="username" placeholder="admin" required /></div>` +
      `<div><label class="field-label" for="login-pass">${esc(t("admin.authPassLabel"))}</label><input id="login-pass" type="password" class="shadcn-input" autocomplete="current-password" placeholder="${esc(t("admin.authPassPlaceholder"))}" required /></div>` +
      `<button type="submit" id="login-submit" class="shadcn-btn-primary w-full"><span class="btn-label">${esc(t("admin.authSubmit"))}</span></button>` +
      '<p id="login-err" class="auth-error" role="alert"></p>' +
      "</form></div></div>";

    document.getElementById("auth-lang-btn").addEventListener("click", UI.toggleLang);
    document.getElementById("auth-theme-btn").addEventListener("click", UI.toggleTheme);

    const userInput = document.getElementById("login-user");
    const passInput = document.getElementById("login-pass");
    const checkUser = UI.validateField(userInput, (v) => v.trim().length > 0, t("common.requiredField"));
    const checkPass = UI.validateField(passInput, (v) => v.length > 0, t("common.requiredField"));

    document.getElementById("login-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const errEl = document.getElementById("login-err");
      errEl.textContent = "";
      const okU = checkUser();
      const okP = checkPass();
      if (!okU) return userInput.focus();
      if (!okP) return passInput.focus();

      const btn = document.getElementById("login-submit");
      UI.setButtonLoading(btn, true);
      try {
        await api("POST", "/admin/v1/auth/login", {
          username: userInput.value.trim(),
          password: passInput.value,
        });
        passInput.value = "";
        await loadAll();
      } catch (err) {
        errEl.textContent = err.message;
        UI.setButtonLoading(btn, false);
      }
    });
  }

  function getNavItems() {
    return [
      { id: "overview", label: t("admin.nav.overview"), icon: "layout-grid" },
      { id: "tenants", label: t("admin.nav.tenants"), icon: "building" },
      { id: "apps", label: t("admin.nav.apps"), icon: "layers" },
      { id: "admins", label: t("admin.nav.admins"), icon: "users" },
      { id: "security", label: t("admin.nav.security"), icon: "key" },
      {
        id: "audit",
        label: t("admin.nav.audit"),
        icon: "file-text",
        badge: () => (state.overview.recent_dlq_count > 0 ? String(state.overview.recent_dlq_count) : ""),
      },
    ];
  }

  function pageHeaderHtml(title, subtitle, actionHtml) {
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(title)}</h1>${subtitle ? `<p class="page-subtitle">${esc(subtitle)}</p>` : ""}</div>` +
      (actionHtml ? `<div class="page-actions">${actionHtml}</div>` : "") +
      "</div>"
    );
  }

  function renderErrorIfAny() {
    return state.loadError ? UI.renderErrorBanner({ message: state.loadError, retryId: "btn-retry-load" }) : "";
  }

  function renderOverview() {
    const ov = state.overview;
    const ph = ov.partition_health || {};
    const phOk = !ph.inbox_default_non_empty && !ph.logs_default_non_empty;
    const recentAud = state.recentAuditLogs.slice(0, 5);
    const dlqCount = Number(ov.recent_dlq_count || 0);

    return (
      pageHeaderHtml(
        t("admin.overview.title"),
        t("admin.overview.subtitle"),
        `<button type="button" id="btn-rf-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-kpi") + UI.renderSkeleton("skeleton-h-chart")
        : '<div class="kpi-grid">' +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiTenants"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.tenant_count)}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiTenantsFoot"))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiApps"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.app_count)}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiAppsFoot"))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiWs"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.active_connections)}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiWsFoot"))}</p></div>` +
          `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiDlq"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(dlqCount)}</span>${dlqCount > 0 ? `<span class="kpi-chip kpi-chip-red">${esc(t("admin.overview.kpiDlqAttention"))}</span>` : ""}</div><p class="kpi-foot">${esc(t("admin.overview.kpiDlqFoot"))}</p></div>` +
          "</div>" +
          '<div class="overview-grid">' +
          '<div class="shadcn-card card-pad">' +
          `<div class="card-head"><div><h2 class="card-title">${esc(t("admin.overview.funnelTitle"))}</h2><p class="card-sub">${esc(t("admin.overview.funnelSub"))}</p></div><a href="/metrics" class="shadcn-btn-ghost btn-xs">${icon("external-link", "ui-icon-xs")}/metrics</a></div>` +
          '<div class="chart-wrap"><canvas id="admin-funnel-chart" class="chart-canvas"></canvas></div>' +
          "</div>" +
          '<div class="stack-lg">' +
          '<div class="shadcn-card card-pad stack-sm">' +
          `<div class="row-between"><h2 class="card-title">${esc(t("admin.overview.partitionTitle"))}</h2>${phOk ? `<span class="status-plain">${esc(t("status.healthy"))}</span>` : UI.statusBadge("Warning")}</div>` +
          '<div class="kv-list">' +
          `<div class="cred-kv"><span class="cred-kv-label">user_inbox DEFAULT</span><span>${esc(ph.inbox_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
          `<div class="cred-kv"><span class="cred-kv-label">delivery_logs DEFAULT</span><span>${esc(ph.logs_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
          "</div></div>" +
          '<div class="shadcn-card card-pad stack-sm">' +
          `<div class="row-between"><h2 class="card-title">${esc(t("admin.overview.recentAuditTitle"))}</h2><button type="button" class="shadcn-btn-ghost btn-xs" data-jump="audit">${esc(t("common.viewAll"))}</button></div>` +
          (recentAud.length
            ? '<div class="list-group">' +
              recentAud.map((l) => (
                `<button type="button" class="list-row" data-diff-id="${esc(l.id)}">` +
                `<div class="row-between w-full"><span class="mono text-xs font-medium truncate">${esc(l.action)}</span><span class="text-10 text-muted tabular-nums whitespace-nowrap">${esc(UI.formatTime(l.created_at).slice(11))}</span></div>` +
                `<div class="text-xs text-muted truncate">${esc(l.target || "—")}</div></button>`
              )).join("") +
              "</div>"
            : `<p class="text-xs text-muted">${esc(t("admin.overview.noAudit"))}</p>`) +
          "</div></div></div>")
    );
  }

  function renderTenantsRows() {
    const filtered = state.tenantsPage.items;
    const q = state.tenantSearch.trim();
    if (!filtered.length) {
      if (q) {
        return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-tenant-search",
        })}</td></tr>`;
      }
      return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
        title: t("admin.tenants.empty"),
        description: t("admin.tenants.emptyDesc"),
        actionLabel: t("admin.tenants.newBtn"),
        actionAttr: 'data-open-new-tenant="1"',
      })}</td></tr>`;
    }
    return filtered.map((tItem) => (
      "<tr>" +
      `<td class="mono text-muted tabular-nums">${esc(tItem.tenant_id)}</td>` +
      `<td class="mono font-medium">${esc(tItem.slug)}</td>` +
      `<td>${esc(tItem.name)}</td>` +
      `<td>${tItem.has_sso_config ? `<span class="status-plain">${esc(t("status.configured"))}</span>` : '<span class="status-plain">—</span>'}</td>` +
      `<td>${UI.statusBadge(tItem.status === 1 ? "Active" : "Suspended")}</td>` +
      '<td class="text-right whitespace-nowrap">' +
      `<button type="button" class="shadcn-btn-outline btn-xs" data-assign-member="${esc(tItem.tenant_id)}">${esc(t("admin.tenants.assignMemberBtn"))}</button> ` +
      `<button type="button" class="shadcn-btn-ghost btn-xs" data-toggle-tenant="${esc(tItem.tenant_id)}" data-cur-status="${esc(tItem.status)}">${esc(tItem.status === 1 ? t("admin.tenants.suspend") : t("admin.tenants.activate"))}</button>` +
      "</td></tr>"
    )).join("");
  }

  function renderTenantsPagination() {
    const ps = state.tenantsPage;
    return UI.renderPagination({ id: "tenants", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderTenants() {
    return (
      pageHeaderHtml(
        t("admin.tenants.title"),
        t("admin.tenants.subtitle"),
        `<button type="button" id="btn-new-tenant" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.tenants.newBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="shadcn-card">' +
          `<div class="table-toolbar"><input id="inp-t-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("admin.tenants.searchPlaceholder"))}" value="${esc(state.tenantSearch)}" placeholder="${esc(t("admin.tenants.searchPlaceholder"))}" /></div>` +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.tenantId"))}</th><th>${esc(t("common.slug"))}</th><th>${esc(t("common.name"))}</th><th>${esc(t("admin.tenants.colSso"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody id="tenants-tbody">${renderTenantsRows()}</tbody></table></div>` +
          `<div id="tenants-pg">${renderTenantsPagination()}</div></div>`)
    );
  }

  function renderAppsRows() {
    const filtered = state.appsPage.items;
    const q = state.appSearch.trim();
    if (!filtered.length) {
      if (q) {
        return `<tr><td colspan="8" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-app-search",
        })}</td></tr>`;
      }
      return `<tr><td colspan="8" class="td-empty">${UI.renderEmptyState({
        title: t("admin.apps.empty"),
        description: t("admin.apps.emptyDesc"),
        actionLabel: t("admin.apps.newBtn"),
        actionAttr: 'data-open-new-app="1"',
      })}</td></tr>`;
    }
    return filtered.map((a) => (
      `<tr class="row-clickable" tabindex="0" data-edit-app="${esc(a.app_id)}">` +
      `<td class="mono text-11 tabular-nums">${esc(a.app_id)}</td>` +
      `<td class="mono text-11 text-muted tabular-nums">${esc(a.tenant_id)}</td>` +
      `<td class="mono font-medium">${esc(a.app_key)}</td>` +
      `<td>${esc(a.name)}</td>` +
      `<td class="text-right tabular-nums">${fmt(a.qps_limit)}</td>` +
      `<td class="text-right tabular-nums">${fmt(a.daily_user_cap)}</td>` +
      `<td>${UI.statusBadge(a.status === 1 ? "Active" : "Disabled")}</td>` +
      `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-edit-app="${esc(a.app_id)}">${esc(t("common.edit"))}</button></td></tr>`
    )).join("");
  }

  function renderAppsPagination() {
    const ps = state.appsPage;
    return UI.renderPagination({ id: "apps", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderApps() {
    return (
      pageHeaderHtml(
        t("admin.apps.title"),
        t("admin.apps.subtitle"),
        `<button type="button" id="btn-new-app" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.apps.newBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="shadcn-card">' +
          `<div class="table-toolbar"><input id="inp-a-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("admin.apps.searchPlaceholder"))}" value="${esc(state.appSearch)}" placeholder="${esc(t("admin.apps.searchPlaceholder"))}" /></div>` +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.appId"))}</th><th>${esc(t("admin.apps.colTenant"))}</th><th>${esc(t("common.appKey"))}</th><th>${esc(t("common.name"))}</th><th class="text-right">${esc(t("admin.apps.colQps"))}</th><th class="text-right">${esc(t("admin.apps.colDailyCap"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody id="apps-tbody">${renderAppsRows()}</tbody></table></div>` +
          `<div id="apps-pg">${renderAppsPagination()}</div></div>`)
    );
  }

  function renderAdminsRows() {
    const items = state.adminsPage.items;
    if (!items.length) {
      if (state.adminSearch.trim()) {
        return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-admin-search",
        })}</td></tr>`;
      }
      return `<tr><td colspan="6" class="td-empty">${UI.renderEmptyState({
        title: t("admin.admins.empty"),
        description: t("admin.admins.emptyDesc"),
        actionLabel: t("admin.admins.newBtn"),
        actionAttr: 'data-open-new-admin="1"',
      })}</td></tr>`;
    }
    return items.map((a) => (
      "<tr>" +
      `<td class="mono text-11 tabular-nums">${esc(a.admin_id)}</td>` +
      `<td class="font-medium">${esc(a.username)}</td>` +
      `<td class="text-muted">${esc(a.email || "—")}</td>` +
      `<td>${UI.statusBadge(a.status === 1 ? "Active" : "Disabled")}</td>` +
      `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(a.last_login_at))}</td>` +
      `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(a.created_at))}</td></tr>`
    )).join("");
  }

  function renderAdminsPagination() {
    const ps = state.adminsPage;
    return UI.renderPagination({ id: "admins", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderAdmins() {
    return (
      pageHeaderHtml(
        t("admin.admins.title"),
        t("admin.admins.subtitle"),
        `<button type="button" id="btn-new-admin" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.admins.newBtn"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="shadcn-card">' +
          `<div class="table-toolbar"><input id="inp-ad-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("common.search"))}" value="${esc(state.adminSearch)}" placeholder="${esc(t("common.search"))}" /></div>` +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("admin.admins.colAdminId"))}</th><th>${esc(t("admin.admins.colUsername"))}</th><th>${esc(t("admin.admins.colEmail"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("admin.admins.colLastLogin"))}</th><th>${esc(t("common.created"))}</th></tr></thead><tbody id="admins-tbody">${renderAdminsRows()}</tbody></table></div>` +
          `<div id="admins-pg">${renderAdminsPagination()}</div></div>`)
    );
  }

  function renderSecurity() {
    const ph = state.overview.partition_health || {};
    const phOk = !ph.inbox_default_non_empty && !ph.logs_default_non_empty;
    return (
      pageHeaderHtml(t("admin.security.title"), t("admin.security.subtitle")) +
      renderErrorIfAny() +
      '<div class="card-grid-2">' +
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("admin.security.rotationTitle"))}</h2>` +
      `<p class="card-sub">${th("admin.security.rotationDesc", {
        f1: "<code>app_secret_enc</code>",
        f2: "<code>vendor_configs_enc</code>",
        f3: "<code>webhook_secret_enc</code>",
      })}</p>` +
      `<div><button type="button" id="btn-rotate-keys" class="shadcn-btn-primary btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("admin.security.rotateBtn"))}</button></div>` +
      (state.lastRotateResult ? `<pre class="code-block code-block-soft">${esc(JSON.stringify(state.lastRotateResult, null, 2))}</pre>` : "") +
      "</div>" +
      '<div class="shadcn-card card-pad stack-md">' +
      `<div class="row-between"><h2 class="card-title">${esc(t("admin.security.storageTitle"))}</h2>${phOk ? `<span class="status-plain">${esc(t("status.healthy"))}</span>` : UI.statusBadge("Warning")}</div>` +
      '<div class="inset-box kv-list">' +
      `<div class="cred-kv"><span class="cred-kv-label">user_inbox DEFAULT</span><span>${esc(ph.inbox_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">delivery_logs DEFAULT</span><span>${esc(ph.logs_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">recent_dlq_count</span><span class="tabular-nums">${fmt(state.overview.recent_dlq_count)}</span></div>` +
      "</div>" +
      '<div class="row-wrap">' +
      `<a href="/metrics" class="shadcn-btn-outline btn-xs">${icon("external-link", "ui-icon-xs")}${esc(t("admin.security.openMetrics"))}</a>` +
      `<button type="button" id="btn-recheck-health" class="shadcn-btn-ghost btn-xs">${esc(t("admin.security.recheckBtn"))}</button>` +
      "</div></div></div>"
    );
  }

  function renderAuditRows() {
    const filtered = state.auditPage.items;
    const q = state.auditSearch.trim();
    if (!filtered.length) {
      if (q) {
        return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
          title: t("common.noResults"),
          description: t("common.noResultsDesc"),
          actionLabel: t("common.clearFilters"),
          actionId: "btn-clear-audit-search",
        })}</td></tr>`;
      }
      return `<tr><td colspan="7" class="td-empty">${UI.renderEmptyState({
        title: t("admin.audit.empty"),
        description: t("admin.audit.emptyDesc"),
      })}</td></tr>`;
    }
    return filtered.map((l) => (
      `<tr class="row-clickable" tabindex="0" data-diff-id="${esc(l.id)}">` +
      `<td class="mono font-medium">${esc(l.action)}</td>` +
      `<td class="mono text-11 text-muted">${esc(l.actor_type)}:${esc(l.actor_id)}</td>` +
      `<td class="mono text-11 text-muted tabular-nums">${esc(l.actor_ip || "—")}</td>` +
      `<td class="mono text-11 text-muted tabular-nums">${esc(l.tenant_id || "—")}</td>` +
      `<td class="mono text-11">${esc(l.target || "—")}</td>` +
      `<td class="text-muted whitespace-nowrap tabular-nums">${esc(UI.formatTime(l.created_at))}</td>` +
      `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-diff-id="${esc(l.id)}">${esc(t("common.json"))}</button></td></tr>`
    )).join("");
  }

  function renderAuditPagination() {
    const ps = state.auditPage;
    return UI.renderPagination({ id: "audit", page: ps.page, limit: ps.limit, count: ps.items.length, hasMore: ps.hasMore, loading: ps.loading });
  }

  function renderAudit() {
    return (
      pageHeaderHtml(
        t("admin.audit.title"),
        t("admin.audit.subtitle"),
        `<button type="button" id="btn-rf-audit" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>`
      ) +
      renderErrorIfAny() +
      (state.showSkeleton
        ? UI.renderSkeleton("skeleton-h-table")
        : '<div class="shadcn-card">' +
          `<div class="table-toolbar"><input id="inp-aud-search" type="search" class="shadcn-input input-max-xs" aria-label="${esc(t("admin.audit.searchPlaceholder"))}" value="${esc(state.auditSearch)}" placeholder="${esc(t("admin.audit.searchPlaceholder"))}" /></div>` +
          `<div class="table-wrap"><table><thead><tr><th>${esc(t("admin.audit.colAction"))}</th><th>${esc(t("admin.audit.colActor"))}</th><th>${esc(t("admin.audit.colIp"))}</th><th>${esc(t("admin.audit.colTenant"))}</th><th>${esc(t("admin.audit.colTarget"))}</th><th>${esc(t("common.timestamp"))}</th><th class="text-right">${esc(t("admin.audit.colDiff"))}</th></tr></thead><tbody id="audit-tbody">${renderAuditRows()}</tbody></table></div>` +
          `<div id="audit-pg">${renderAuditPagination()}</div></div>`)
    );
  }

  function openAuditModal(id) {
    const item = state.auditPage.items.find((x) => String(x.id) === String(id)) ||
      state.recentAuditLogs.find((x) => String(x.id) === String(id));
    const j = JSON.stringify(item || {}, null, 2);
    UI.openModal({
      title: t("admin.audit.modalTitle", { action: item?.action || "" }),
      wide: true,
      bodyHtml: `<pre class="code-block code-block-soft">${esc(j)}</pre>`,
      footerHtml: `<button type="button" id="m-cp" class="shadcn-btn-outline btn-xs">${esc(t("common.copyJson"))}</button><button type="button" id="m-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.close"))}</button>`,
      onMount: () => {
        document.getElementById("m-cp").addEventListener("click", () => UI.copyText(j));
        document.getElementById("m-ok").addEventListener("click", UI.closeModal);
      },
    });
  }

  function openNewTenantModal() {
    UI.openModal({
      title: t("admin.tenants.createTitle"),
      bodyHtml:
        '<form id="nt-form" class="stack-md" novalidate>' +
        `<div><label class="field-label" for="nt-slug">${esc(t("common.slug"))}</label><input id="nt-slug" class="shadcn-input mono" placeholder="acme" required /></div>` +
        `<div><label class="field-label" for="nt-name">${esc(t("common.name"))}</label><input id="nt-name" class="shadcn-input" placeholder="Acme Corp" required /></div>` +
        `<div><label class="field-label" for="nt-sso">${esc(t("admin.tenants.ssoLabel"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><textarea id="nt-sso" class="shadcn-textarea shadcn-textarea-code" rows="4" placeholder="{&quot;issuer_url&quot;:&quot;...&quot;}"></textarea></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="nt-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("admin.tenants.createTitle"))}</span></button>`,
      onMount: () => {
        const slugEl = document.getElementById("nt-slug");
        const nameEl = document.getElementById("nt-name");
        const checkSlug = UI.validateField(slugEl, (v) => v.trim().length > 0, t("common.requiredField"));
        const checkName = UI.validateField(nameEl, (v) => v.trim().length > 0, t("common.requiredField"));
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("nt-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkSlug()) return slugEl.focus();
          if (!checkName()) return nameEl.focus();
          const payload = { slug: slugEl.value.trim(), name: nameEl.value.trim() };
          const ssoRaw = document.getElementById("nt-sso").value.trim();
          if (ssoRaw) {
            try { payload.sso_config = JSON.parse(ssoRaw); }
            catch (err) { return UI.toast(t("admin.tenants.invalidSsoJson"), err.message, "error"); }
          }
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            await api("POST", "/admin/v1/tenants", payload);
            UI.closeModal();
            UI.toast(t("admin.tenants.createdToast"), payload.slug);
            await loadAll();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("admin.tenants.createFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function openNewAppModal() {
    UI.openModal({
      title: t("admin.apps.createTitle"),
      bodyHtml:
        '<form id="na-form" class="stack-md" novalidate>' +
        `<div><label class="field-label" for="na-tid">${esc(t("common.tenantId"))}</label><input id="na-tid" class="shadcn-input mono" value="${esc(state.tenantsPage.items[0]?.tenant_id || "1")}" required /></div>` +
        `<div><label class="field-label" for="na-key">${esc(t("common.appKey"))}</label><input id="na-key" class="shadcn-input mono" placeholder="acme_prod" required /></div>` +
        `<div><label class="field-label" for="na-name">${esc(t("common.name"))}</label><input id="na-name" class="shadcn-input" placeholder="Acme Prod" required /></div>` +
        `<div class="form-grid-2"><div><label class="field-label" for="na-qps">${esc(t("admin.apps.qpsLimitLabel"))}</label><input id="na-qps" type="number" min="0" class="shadcn-input mono tabular-nums" value="1000" /></div>` +
        `<div><label class="field-label" for="na-cap">${esc(t("admin.apps.dailyCapLabel"))}</label><input id="na-cap" type="number" min="0" class="shadcn-input mono tabular-nums" value="50" /></div></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="na-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("admin.apps.createBtn"))}</span></button>`,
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
            const res = await api("POST", "/admin/v1/apps", {
              tenant_id: document.getElementById("na-tid").value.trim(),
              app_key: keyEl.value.trim(),
              name: nameEl.value.trim(),
              qps_limit: Number(document.getElementById("na-qps").value) || 0,
              daily_user_cap: Number(document.getElementById("na-cap").value) || 0,
            });
            UI.closeModal();
            UI.openModal({
              title: t("admin.apps.createdModalTitle"),
              bodyHtml:
                `<p class="text-xs text-amber">${esc(t("admin.apps.secretOnceWarning"))}</p>` +
                `<pre class="code-block code-block-soft">app_id: ${esc(res.app_id)}\napp_key: ${esc(res.app_key)}</pre>` +
                `<pre class="code-block">${esc(res.app_secret)}</pre>`,
              footerHtml: `<button type="button" id="ms-cp" class="shadcn-btn-outline btn-xs">${esc(t("common.copySecret"))}</button><button type="button" id="ms-ok" class="shadcn-btn-primary btn-xs">${esc(t("common.done"))}</button>`,
              onMount: () => {
                document.getElementById("ms-cp").addEventListener("click", () => UI.copyText(res.app_secret, t("admin.apps.secretCopied")));
                document.getElementById("ms-ok").addEventListener("click", UI.closeModal);
              },
            });
            await loadAll();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("admin.apps.createFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function openEditAppModal(appId) {
    const a = state.appsPage.items.find((x) => String(x.app_id) === String(appId));
    if (!a) return;
    UI.openModal({
      title: t("admin.apps.editTitle", { appKey: a.app_key }),
      bodyHtml:
        '<form id="ea-form" class="stack-md">' +
        `<div><label class="field-label" for="ea-st">${esc(t("common.status"))}</label><select id="ea-st" class="shadcn-select"><option value="1" ${a.status === 1 ? "selected" : ""}>${esc(t("status.active"))}</option><option value="0" ${a.status !== 1 ? "selected" : ""}>${esc(t("status.disabled"))}</option></select></div>` +
        `<div class="form-grid-2"><div><label class="field-label" for="ea-qps">${esc(t("admin.apps.qpsLimitLabel"))}</label><input id="ea-qps" type="number" min="0" class="shadcn-input mono tabular-nums" value="${esc(a.qps_limit)}" /></div>` +
        `<div><label class="field-label" for="ea-cap">${esc(t("admin.apps.dailyCapLabel"))}</label><input id="ea-cap" type="number" min="0" class="shadcn-input mono tabular-nums" value="${esc(a.daily_user_cap)}" /></div></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="ea-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.save"))}</span></button>`,
      onMount: () => {
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("ea-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            await api("PUT", `/admin/v1/apps/${encodeURIComponent(a.app_id)}`, {
              status: Number(document.getElementById("ea-st").value),
              qps_limit: Number(document.getElementById("ea-qps").value),
              daily_user_cap: Number(document.getElementById("ea-cap").value),
            });
            UI.closeModal();
            UI.toast(t("admin.apps.updatedToast"), a.app_key);
            await loadAll();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("admin.apps.updateFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function openNewAdminModal() {
    UI.openModal({
      title: t("admin.admins.createTitle"),
      bodyHtml:
        '<form id="ad-form" class="stack-md" novalidate>' +
        `<div><label class="field-label" for="ad-u">${esc(t("admin.authUserLabel"))}</label><input id="ad-u" class="shadcn-input" autocomplete="off" required /></div>` +
        `<div><label class="field-label" for="ad-e">${esc(t("admin.admins.emailLabel"))} <span class="text-muted">${esc(t("common.optional"))}</span></label><input id="ad-e" class="shadcn-input" type="email" /></div>` +
        `<div><label class="field-label" for="ad-p">${esc(t("admin.admins.passwordLabel"))}</label><input id="ad-p" class="shadcn-input" type="password" autocomplete="new-password" required /></div>` +
        "</form>",
      footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="ad-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("admin.admins.createBtn"))}</span></button>`,
      onMount: () => {
        const uEl = document.getElementById("ad-u");
        const pEl = document.getElementById("ad-p");
        const checkU = UI.validateField(uEl, (v) => v.trim().length > 0, t("common.requiredField"));
        const checkP = UI.validateField(pEl, (v) => v.length >= 10, t("admin.admins.passwordLabel"));
        document.getElementById("m-c").addEventListener("click", UI.closeModal);
        document.getElementById("ad-form").addEventListener("submit", async (e) => {
          e.preventDefault();
          if (!checkU()) return uEl.focus();
          if (!checkP()) return pEl.focus();
          const btn = document.getElementById("m-s");
          UI.setButtonLoading(btn, true);
          try {
            await api("POST", "/admin/v1/admins", {
              username: uEl.value.trim(),
              email: document.getElementById("ad-e").value.trim(),
              password: pEl.value,
            });
            UI.closeModal();
            UI.toast(t("admin.admins.createdToast"), t("admin.admins.createdDesc"));
            await loadAll();
          } catch (err) {
            UI.setButtonLoading(btn, false);
            UI.toast(t("admin.admins.createFailed"), err.message, "error");
          }
        });
      },
    });
  }

  function bindTenantRowActions() {
    document.querySelectorAll("[data-open-new-tenant]").forEach((b) =>
      b.addEventListener("click", openNewTenantModal)
    );
    const clr = document.getElementById("btn-clear-tenant-search");
    if (clr) clr.addEventListener("click", () => {
      state.tenantSearch = "";
      const inp = document.getElementById("inp-t-search");
      if (inp) { inp.value = ""; inp.focus(); }
      UI.resetPageState(state.tenantsPage);
      loadTenantsPage(true);
    });
    document.querySelectorAll("[data-toggle-tenant]").forEach((b) =>
      b.addEventListener("click", async () => {
        const tid = b.getAttribute("data-toggle-tenant");
        const isActive = Number(b.getAttribute("data-cur-status")) === 1;
        const doToggle = async () => {
          const next = isActive ? 0 : 1;
          try {
            await api("PUT", `/admin/v1/tenants/${encodeURIComponent(tid)}`, { status: next });
            UI.toast(t("admin.tenants.updatedToast"), next === 1 ? t("admin.tenants.activated") : t("admin.tenants.suspended"));
            await loadAll();
          } catch (err) {
            UI.toast(t("admin.tenants.updateFailed"), err.message, "error");
          }
        };
        if (isActive) {
          UI.confirm({
            title: t("confirm.suspendTenantTitle", { id: tid }),
            description: t("confirm.suspendTenantDesc"),
            confirmLabel: t("admin.tenants.suspend"),
            danger: true,
            onConfirm: doToggle,
          });
        } else {
          await doToggle();
        }
      })
    );
    document.querySelectorAll("[data-assign-member]").forEach((b) =>
      b.addEventListener("click", () => {
        const tid = b.getAttribute("data-assign-member");
        UI.openModal({
          title: t("admin.tenants.assignTitle"),
          bodyHtml:
            '<form id="am-form" class="stack-md" novalidate>' +
            `<div><label class="field-label" for="am-uid">${esc(t("admin.tenants.tenantUserId"))}</label><input id="am-uid" class="shadcn-input mono" required /></div>` +
            `<div><label class="field-label" for="am-role">${esc(t("common.role"))}</label><select id="am-role" class="shadcn-select"><option value="owner">${esc(roleLabel("owner"))}</option><option value="operator">${esc(roleLabel("operator"))}</option><option value="viewer">${esc(roleLabel("viewer"))}</option></select></div>` +
            "</form>",
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="submit" form="am-form" id="m-s" class="shadcn-btn-primary btn-xs"><span class="btn-label">${esc(t("common.assign"))}</span></button>`,
          onMount: () => {
            const uidEl = document.getElementById("am-uid");
            const checkUid = UI.validateField(uidEl, (v) => v.trim().length > 0, t("common.requiredField"));
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("am-form").addEventListener("submit", async (e) => {
              e.preventDefault();
              if (!checkUid()) return uidEl.focus();
              const btn = document.getElementById("m-s");
              UI.setButtonLoading(btn, true);
              try {
                await api("POST", `/admin/v1/tenants/${encodeURIComponent(tid)}/members`, {
                  user_id: uidEl.value.trim(),
                  role: document.getElementById("am-role").value,
                });
                UI.closeModal();
                UI.toast(t("admin.tenants.assignedToast"), t("admin.tenants.assignedDesc", { id: tid }));
              } catch (err) {
                UI.setButtonLoading(btn, false);
                UI.toast(t("admin.tenants.assignFailed"), err.message, "error");
              }
            });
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

  function updateTenantsTable() {
    const tbody = document.getElementById("tenants-tbody");
    if (tbody) tbody.innerHTML = renderTenantsRows();
    const pg = document.getElementById("tenants-pg");
    if (pg) pg.innerHTML = renderTenantsPagination();
    bindTenantRowActions();
    bindPageControls("tenants-pg", state.tenantsPage, loadTenantsPage);
  }

  function bindAppsRowActions() {
    document.querySelectorAll("[data-open-new-app]").forEach((b) =>
      b.addEventListener("click", openNewAppModal)
    );
    const clr = document.getElementById("btn-clear-app-search");
    if (clr) clr.addEventListener("click", () => {
      state.appSearch = "";
      const inp = document.getElementById("inp-a-search");
      if (inp) { inp.value = ""; inp.focus(); }
      UI.resetPageState(state.appsPage);
      loadAppsPage(true);
    });
    UI.bindClickableRows(document, "tr[data-edit-app]", (row) => openEditAppModal(row.getAttribute("data-edit-app")));
    document.querySelectorAll("button[data-edit-app]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        openEditAppModal(b.getAttribute("data-edit-app"));
      })
    );
  }

  function updateAppsTable() {
    const tbody = document.getElementById("apps-tbody");
    if (tbody) tbody.innerHTML = renderAppsRows();
    const pg = document.getElementById("apps-pg");
    if (pg) pg.innerHTML = renderAppsPagination();
    bindAppsRowActions();
    bindPageControls("apps-pg", state.appsPage, loadAppsPage);
  }

  function bindAdminsRowActions() {
    document.querySelectorAll("[data-open-new-admin]").forEach((b) =>
      b.addEventListener("click", openNewAdminModal)
    );
    const clr = document.getElementById("btn-clear-admin-search");
    if (clr) clr.addEventListener("click", () => {
      state.adminSearch = "";
      const inp = document.getElementById("inp-ad-search");
      if (inp) { inp.value = ""; inp.focus(); }
      UI.resetPageState(state.adminsPage);
      loadAdminsPage(true);
    });
  }

  function updateAdminsTable() {
    const tbody = document.getElementById("admins-tbody");
    if (tbody) tbody.innerHTML = renderAdminsRows();
    const pg = document.getElementById("admins-pg");
    if (pg) pg.innerHTML = renderAdminsPagination();
    bindAdminsRowActions();
    bindPageControls("admins-pg", state.adminsPage, loadAdminsPage);
  }

  function bindAuditRowActions() {
    const clr = document.getElementById("btn-clear-audit-search");
    if (clr) clr.addEventListener("click", () => {
      state.auditSearch = "";
      const inp = document.getElementById("inp-aud-search");
      if (inp) { inp.value = ""; inp.focus(); }
      UI.resetPageState(state.auditPage);
      loadAuditPage(true);
    });
    UI.bindClickableRows(document, "tr[data-diff-id]", (row) => openAuditModal(row.getAttribute("data-diff-id")));
    document.querySelectorAll("button[data-diff-id]").forEach((b) =>
      b.addEventListener("click", (e) => {
        e.stopPropagation();
        openAuditModal(b.getAttribute("data-diff-id"));
      })
    );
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
    const retryBtn = document.getElementById("btn-retry-load");
    if (retryBtn) retryBtn.addEventListener("click", loadAll);

    document.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => setView(b.getAttribute("data-jump")))
    );
    document.querySelectorAll('[data-action="logout"]').forEach((b) =>
      b.addEventListener("click", async () => {
        await api("POST", "/admin/v1/auth/logout").catch(() => {});
        location.reload();
      })
    );

    if (state.activeView === "overview") {
      const rf = document.getElementById("btn-rf-ov");
      if (rf) rf.addEventListener("click", loadAll);
      document.querySelectorAll("button.list-row[data-diff-id]").forEach((b) =>
        b.addEventListener("click", () => openAuditModal(b.getAttribute("data-diff-id")))
      );
      const canvas = document.getElementById("admin-funnel-chart");
      if (canvas) {
        const f = state.overview.funnel_totals || {};
        const isDark = UI.getTheme() === "dark";
        const primary = isDark ? "#e4e4e7" : "#18181b";
        const soft = isDark ? "#71717a" : "#71717a";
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
      }
    }

    if (state.activeView === "tenants") {
      const ts = document.getElementById("inp-t-search");
      if (ts) ts.addEventListener("input", (e) => {
        state.tenantSearch = e.target.value;
        debouncedTenantSearch();
      });
      const nt = document.getElementById("btn-new-tenant");
      if (nt) nt.addEventListener("click", openNewTenantModal);
      bindTenantRowActions();
      bindPageControls("tenants-pg", state.tenantsPage, loadTenantsPage);
    }

    if (state.activeView === "apps") {
      const as = document.getElementById("inp-a-search");
      if (as) as.addEventListener("input", (e) => {
        state.appSearch = e.target.value;
        debouncedAppSearch();
      });
      const na = document.getElementById("btn-new-app");
      if (na) na.addEventListener("click", openNewAppModal);
      bindAppsRowActions();
      bindPageControls("apps-pg", state.appsPage, loadAppsPage);
    }

    if (state.activeView === "admins") {
      const ads = document.getElementById("inp-ad-search");
      if (ads) ads.addEventListener("input", (e) => {
        state.adminSearch = e.target.value;
        debouncedAdminSearch();
      });
      const na = document.getElementById("btn-new-admin");
      if (na) na.addEventListener("click", openNewAdminModal);
      bindAdminsRowActions();
      bindPageControls("admins-pg", state.adminsPage, loadAdminsPage);
    }

    if (state.activeView === "security") {
      const rk = document.getElementById("btn-rotate-keys");
      if (rk) rk.addEventListener("click", () => {
        UI.confirm({
          title: t("confirm.rotateKeysTitle"),
          description: t("confirm.rotateKeysDesc"),
          confirmLabel: t("admin.security.rotateBtn"),
          danger: true,
          onConfirm: async () => {
            try {
              state.lastRotateResult = await api("POST", "/admin/v1/crypto/rotate");
              UI.toast(t("admin.security.rotatedToast"), t("admin.security.rotatedDesc", {
                ver: state.lastRotateResult.active_version,
                apps: state.lastRotateResult.rotated_apps,
              }));
              await loadAll();
            } catch (err) {
              UI.toast(t("admin.security.rotationFailed"), err.message, "error");
              throw err;
            }
          },
        });
      });
      const rc = document.getElementById("btn-recheck-health");
      if (rc) rc.addEventListener("click", loadAll);
    }

    if (state.activeView === "audit") {
      const as = document.getElementById("inp-aud-search");
      if (as) as.addEventListener("input", (e) => {
        state.auditSearch = e.target.value;
        debouncedAuditSearch();
      });
      const rf = document.getElementById("btn-rf-audit");
      if (rf) rf.addEventListener("click", loadAll);
      bindAuditRowActions();
      bindPageControls("audit-pg", state.auditPage, loadAuditPage);
    }
  }

  function renderViewContent() {
    const root = document.getElementById("view-root");
    if (!root) return;
    if (state.activeView === "overview") root.innerHTML = renderOverview();
    else if (state.activeView === "tenants") root.innerHTML = renderTenants();
    else if (state.activeView === "apps") root.innerHTML = renderApps();
    else if (state.activeView === "admins") root.innerHTML = renderAdmins();
    else if (state.activeView === "security") root.innerHTML = renderSecurity();
    else if (state.activeView === "audit") root.innerHTML = renderAudit();
    bindView();
  }

  function renderAll() {
    document.title = t("admin.docTitle");
    if (!state.authenticated) return renderAuthView();
    const labelMap = {
      overview: t("admin.nav.overview"),
      tenants: t("admin.nav.tenants"),
      apps: t("admin.nav.apps"),
      admins: t("admin.nav.admins"),
      security: t("admin.nav.security"),
      audit: t("admin.nav.audit"),
    };
    document.getElementById("app").innerHTML = UI.renderShell({
      brandTitle: "NeoPush",
      brandSubtitle: t("admin.brandSubtitle"),
      brandIcon: "shield",
      navItems: getNavItems(),
      activeView: state.activeView,
      breadcrumb: [labelMap[state.activeView] || t("admin.nav.overview")],
      statusText: t("admin.statusWs", { count: fmt(state.overview.active_connections) }),
      statusTone: "ok",
      showTest: false,
      showNew: false,
      footerHtml:
        `<div class="text-11 text-muted truncate">${esc(state.adminUser?.username || "")}</div>` +
        `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-action="logout"><span class="row">${icon("log-out", "ui-icon-xs")}${esc(t("common.signOut"))}</span></button>`,
    });
    UI.bindShellEvents({
      onNav: (id) => setView(id),
    });
    renderViewContent();
  }

  UI.initLang(() => renderAll());
  UI.initTheme(() => { if (state.authenticated && state.activeView === "overview") renderViewContent(); });
  UI.syncViewToUrl(state.activeView, true);
  initSession();
})();
