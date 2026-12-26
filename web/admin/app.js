(function () {
  "use strict";

  const UI = window.NeoUI;
  const esc = UI.escapeHtml;
  const fmt = UI.formatNumber;
  const icon = UI.icon;
  const t = UI.t;
  const th = UI.th;

  const state = {
    authenticated: false,
    csrfToken: "",
    adminUser: null,
    activeView: "overview",
    overview: { tenant_count: 0, app_count: 0, active_connections: 0, recent_dlq_count: 0, funnel_totals: {}, partition_health: {} },
    tenants: [],
    apps: [],
    admins: [],
    auditLogs: [],
    tenantSearch: "",
    appSearch: "",
    auditSearch: "",
    lastRotateResult: null,
  };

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

  async function loadAll() {
    try {
      const me = await api("GET", "/admin/v1/me");
      state.authenticated = true;
      state.csrfToken = me.csrf_token || "";
      state.adminUser = me;
    } catch (_) {
      state.authenticated = false;
      renderAll();
      return;
    }
    const [ov, tRes, aRes, adRes, auRes] = await Promise.all([
      api("GET", "/admin/v1/overview").catch(() => state.overview),
      api("GET", "/admin/v1/tenants").catch(() => ({ tenants: [] })),
      api("GET", "/admin/v1/apps").catch(() => ({ apps: [] })),
      api("GET", "/admin/v1/admins").catch(() => ({ admins: [] })),
      api("GET", "/admin/v1/audit-logs").catch(() => ({ audit_logs: [] })),
    ]);
    state.overview = ov || state.overview;
    state.tenants = tRes.tenants || [];
    state.apps = aRes.apps || [];
    state.admins = adRes.admins || [];
    state.auditLogs = auRes.audit_logs || [];
    renderAll();
  }

  function renderAuthView() {
    document.title = t("admin.docTitle");
    const themeLabel = UI.getTheme() === "dark" ? t("shell.themeDark") : t("shell.themeLight");
    document.getElementById("app").innerHTML =
      '<div class="auth-shell">' +
      '<div class="auth-theme-corner">' +
      `<button type="button" id="auth-lang-btn" class="shadcn-btn-outline btn-xs" aria-label="${esc(t("shell.switchLang"))}">${icon("globe", "ui-icon-xs")}<span class="lang-label">${esc(t("shell.langShort"))}</span></button>` +
      `<button type="button" id="auth-theme-btn" class="shadcn-btn-outline btn-xs">${icon("sun-moon", "ui-icon-xs")}<span class="theme-label">${esc(themeLabel)}</span></button>` +
      "</div>" +
      '<div class="shadcn-card auth-card">' +
      '<div class="auth-brand">' +
      `<div class="brand-mark">${icon("shield")}</div>` +
      `<div><div class="brand-title">NeoPush</div><div class="brand-sub">${esc(t("admin.authSubtitle"))}</div></div>` +
      "</div>" +
      `<h1 class="page-title mb-1">${esc(t("admin.authTitle"))}</h1>` +
      `<p class="text-xs text-muted mb-4">${esc(t("admin.authDesc"))}</p>` +
      '<form id="login-form" class="stack-md">' +
      `<div><label class="field-label">${esc(t("admin.authUserLabel"))}</label><input id="login-user" class="shadcn-input" autocomplete="username" placeholder="admin" required /></div>` +
      `<div><label class="field-label">${esc(t("admin.authPassLabel"))}</label><input id="login-pass" type="password" class="shadcn-input" autocomplete="current-password" placeholder="${esc(t("admin.authPassPlaceholder"))}" required /></div>` +
      `<button type="submit" class="shadcn-btn-primary w-full">${esc(t("admin.authSubmit"))}</button>` +
      '<p id="login-err" class="auth-error" role="alert"></p>' +
      "</form></div></div>";

    document.getElementById("auth-lang-btn").addEventListener("click", UI.toggleLang);
    document.getElementById("auth-theme-btn").addEventListener("click", UI.toggleTheme);
    document.getElementById("login-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const errEl = document.getElementById("login-err");
      errEl.textContent = "";
      try {
        await api("POST", "/admin/v1/auth/login", {
          username: document.getElementById("login-user").value.trim(),
          password: document.getElementById("login-pass").value,
        });
        document.getElementById("login-pass").value = "";
        await loadAll();
      } catch (err) {
        errEl.textContent = err.message;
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

  function renderOverview() {
    const ov = state.overview;
    const ph = ov.partition_health || {};
    const phOk = !ph.inbox_default_non_empty && !ph.logs_default_non_empty;
    const recentAud = state.auditLogs.slice(0, 5);
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.overview.title"))}</h1><p class="page-subtitle">${esc(t("admin.overview.subtitle"))}</p></div>` +
      `<button type="button" id="btn-rf-ov" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
      "</div>" +
      '<div class="kpi-grid">' +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiTenants"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.tenant_count)}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiTenantsFoot"))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiApps"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.app_count)}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiAppsFoot"))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiWs"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.active_connections)}</span><span class="kpi-chip kpi-chip-emerald">${esc(t("admin.overview.kpiWsChip"))}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiWsFoot"))}</p></div>` +
      `<div class="shadcn-card card-pad"><div class="kpi-label">${esc(t("admin.overview.kpiDlq"))}</div><div class="kpi-value-row"><span class="kpi-value">${fmt(ov.recent_dlq_count)}</span><span class="kpi-chip ${ov.recent_dlq_count > 0 ? "kpi-chip-red" : "kpi-chip-emerald"}">${esc(ov.recent_dlq_count > 0 ? t("admin.overview.kpiDlqAttention") : t("admin.overview.kpiDlqClear"))}</span></div><p class="kpi-foot">${esc(t("admin.overview.kpiDlqFoot"))}</p></div>` +
      "</div>" +
      '<div class="overview-grid">' +
      '<div class="shadcn-card card-pad">' +
      `<div class="card-head"><div><h2 class="card-title">${esc(t("admin.overview.funnelTitle"))}</h2><p class="card-sub">${esc(t("admin.overview.funnelSub"))}</p></div><a href="/metrics" class="shadcn-btn-ghost btn-xs">${icon("external-link", "ui-icon-xs")}/metrics</a></div>` +
      '<div class="chart-wrap"><canvas id="admin-funnel-chart" class="chart-canvas"></canvas></div>' +
      "</div>" +
      '<div class="stack-lg">' +
      '<div class="shadcn-card card-pad stack-sm">' +
      `<div class="row-between"><h2 class="card-title">${esc(t("admin.overview.partitionTitle"))}</h2>${UI.statusBadge(phOk ? "Healthy" : "Warning")}</div>` +
      `<div class="cred-kv"><span class="cred-kv-label">user_inbox DEFAULT</span><span>${esc(ph.inbox_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">delivery_logs DEFAULT</span><span>${esc(ph.logs_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      "</div>" +
      '<div class="shadcn-card card-pad stack-sm">' +
      `<div class="row-between"><h2 class="card-title">${esc(t("admin.overview.recentAuditTitle"))}</h2><button type="button" class="shadcn-btn-ghost btn-xs" data-jump="audit">${esc(t("common.viewAll"))}</button></div>` +
      (recentAud.length
        ? recentAud.map((l) => (
            '<div class="issue-item">' +
            `<div class="row-between"><span class="mono font-medium">${esc(l.action)}</span><span class="text-10 text-muted">${esc(UI.formatTime(l.created_at).slice(11))}</span></div>` +
            `<div class="text-11 text-muted truncate">${esc(l.target || "—")}</div></div>`
          )).join("")
        : `<div class="text-xs text-muted">${esc(t("admin.overview.noAudit"))}</div>`) +
      "</div></div></div>"
    );
  }

  function renderTenants() {
    const q = state.tenantSearch.toLowerCase();
    const filtered = state.tenants.filter((tItem) =>
      !q || tItem.slug.toLowerCase().includes(q) || tItem.name.toLowerCase().includes(q) || String(tItem.tenant_id).includes(q)
    );
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.tenants.title"))}</h1><p class="page-subtitle">${esc(t("admin.tenants.subtitle"))}</p></div>` +
      `<button type="button" id="btn-new-tenant" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.tenants.newBtn"))}</button>` +
      "</div>" +
      '<div class="shadcn-card">' +
      `<div class="table-toolbar"><input id="inp-t-search" class="shadcn-input input-max-xs" value="${esc(state.tenantSearch)}" placeholder="${esc(t("admin.tenants.searchPlaceholder"))}" /></div>` +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.tenantId"))}</th><th>${esc(t("common.slug"))}</th><th>${esc(t("common.name"))}</th><th>${esc(t("admin.tenants.colSso"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody>` +
      (filtered.length
        ? filtered.map((tItem) => (
            "<tr>" +
            `<td class="mono">${esc(tItem.tenant_id)}</td>` +
            `<td class="mono font-medium">${esc(tItem.slug)}</td>` +
            `<td>${esc(tItem.name)}</td>` +
            `<td>${UI.statusBadge(tItem.has_sso_config ? "Configured" : "Default")}</td>` +
            `<td>${UI.statusBadge(tItem.status === 1 ? "Active" : "Suspended")}</td>` +
            '<td class="text-right whitespace-nowrap">' +
            `<button type="button" class="shadcn-btn-outline btn-xs" data-assign-member="${esc(tItem.tenant_id)}">${esc(t("admin.tenants.assignMemberBtn"))}</button>` +
            `<button type="button" class="shadcn-btn-ghost btn-xs" data-toggle-tenant="${esc(tItem.tenant_id)}" data-cur-status="${esc(tItem.status)}">${esc(tItem.status === 1 ? t("admin.tenants.suspend") : t("admin.tenants.activate"))}</button>` +
            "</td></tr>"
          )).join("")
        : `<tr><td colspan="6" class="td-empty">${esc(t("admin.tenants.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderApps() {
    const q = state.appSearch.toLowerCase();
    const filtered = state.apps.filter((a) =>
      !q || a.app_key.toLowerCase().includes(q) || a.name.toLowerCase().includes(q) || String(a.app_id).includes(q)
    );
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.apps.title"))}</h1><p class="page-subtitle">${esc(t("admin.apps.subtitle"))}</p></div>` +
      `<button type="button" id="btn-new-app" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.apps.newBtn"))}</button>` +
      "</div>" +
      '<div class="shadcn-card">' +
      `<div class="table-toolbar"><input id="inp-a-search" class="shadcn-input input-max-xs" value="${esc(state.appSearch)}" placeholder="${esc(t("admin.apps.searchPlaceholder"))}" /></div>` +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("common.appId"))}</th><th>${esc(t("admin.apps.colTenant"))}</th><th>${esc(t("common.appKey"))}</th><th>${esc(t("common.name"))}</th><th class="text-right">${esc(t("admin.apps.colQps"))}</th><th class="text-right">${esc(t("admin.apps.colDailyCap"))}</th><th>${esc(t("common.status"))}</th><th class="text-right">${esc(t("common.actions"))}</th></tr></thead><tbody>` +
      (filtered.length
        ? filtered.map((a) => (
            "<tr>" +
            `<td class="mono text-11">${esc(a.app_id)}</td>` +
            `<td class="mono text-11 text-muted">${esc(a.tenant_id)}</td>` +
            `<td class="mono font-medium">${esc(a.app_key)}</td>` +
            `<td>${esc(a.name)}</td>` +
            `<td class="text-right mono tabular-nums">${fmt(a.qps_limit)}</td>` +
            `<td class="text-right mono tabular-nums">${fmt(a.daily_user_cap)}</td>` +
            `<td>${UI.statusBadge(a.status === 1 ? "Active" : "Disabled")}</td>` +
            `<td class="text-right"><button type="button" class="shadcn-btn-outline btn-xs" data-edit-app="${esc(a.app_id)}">${esc(t("common.edit"))}</button></td></tr>`
          )).join("")
        : `<tr><td colspan="8" class="td-empty">${esc(t("admin.apps.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderAdmins() {
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.admins.title"))}</h1><p class="page-subtitle">${esc(t("admin.admins.subtitle"))}</p></div>` +
      `<button type="button" id="btn-new-admin" class="shadcn-btn-primary btn-xs">${icon("plus", "ui-icon-xs")}${esc(t("admin.admins.newBtn"))}</button>` +
      "</div>" +
      `<div class="shadcn-card"><div class="table-wrap"><table><thead><tr><th>${esc(t("admin.admins.colAdminId"))}</th><th>${esc(t("admin.admins.colUsername"))}</th><th>${esc(t("admin.admins.colEmail"))}</th><th>${esc(t("common.status"))}</th><th>${esc(t("admin.admins.colLastLogin"))}</th><th>${esc(t("common.created"))}</th></tr></thead><tbody>` +
      (state.admins.length
        ? state.admins.map((a) => (
            "<tr>" +
            `<td class="mono text-11">${esc(a.admin_id)}</td>` +
            `<td class="font-medium">${esc(a.username)}</td>` +
            `<td class="text-muted">${esc(a.email || "—")}</td>` +
            `<td>${UI.statusBadge(a.status === 1 ? "Active" : "Disabled")}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(a.last_login_at))}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(a.created_at))}</td></tr>`
          )).join("")
        : `<tr><td colspan="6" class="td-empty">${esc(t("admin.admins.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function renderSecurity() {
    const ph = state.overview.partition_health || {};
    const phOk = !ph.inbox_default_non_empty && !ph.logs_default_non_empty;
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.security.title"))}</h1><p class="page-subtitle">${esc(t("admin.security.subtitle"))}</p></div>` +
      "</div>" +
      '<div class="card-grid-2">' +
      '<div class="shadcn-card card-pad stack-md">' +
      `<h2 class="card-title">${esc(t("admin.security.rotationTitle"))}</h2>` +
      `<p class="text-xs text-muted">${th("admin.security.rotationDesc", {
        f1: "<code>app_secret_enc</code>",
        f2: "<code>vendor_configs_enc</code>",
        f3: "<code>webhook_secret_enc</code>",
      })}</p>` +
      `<div><button type="button" id="btn-rotate-keys" class="shadcn-btn-primary btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("admin.security.rotateBtn"))}</button></div>` +
      (state.lastRotateResult ? `<pre class="code-block code-block-soft">${esc(JSON.stringify(state.lastRotateResult, null, 2))}</pre>` : "") +
      "</div>" +
      '<div class="shadcn-card card-pad stack-md">' +
      `<div class="row-between"><h2 class="card-title">${esc(t("admin.security.storageTitle"))}</h2>${UI.statusBadge(phOk ? "Healthy" : "Warning")}</div>` +
      '<div class="inset-box stack-sm">' +
      `<div class="cred-kv"><span class="cred-kv-label">user_inbox DEFAULT</span><span>${esc(ph.inbox_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">delivery_logs DEFAULT</span><span>${esc(ph.logs_default_non_empty ? t("admin.overview.nonEmpty") : t("admin.overview.empty"))}</span></div>` +
      `<div class="cred-kv"><span class="cred-kv-label">recent_dlq_count</span><span>${fmt(state.overview.recent_dlq_count)}</span></div>` +
      "</div>" +
      '<div class="row-wrap">' +
      `<a href="/metrics" class="shadcn-btn-outline btn-xs">${icon("external-link", "ui-icon-xs")}${esc(t("admin.security.openMetrics"))}</a>` +
      `<button type="button" id="btn-recheck-health" class="shadcn-btn-ghost btn-xs">${esc(t("admin.security.recheckBtn"))}</button>` +
      "</div></div></div>"
    );
  }

  function renderAudit() {
    const q = state.auditSearch.toLowerCase();
    const filtered = state.auditLogs.filter((l) =>
      !q || (l.action || "").toLowerCase().includes(q) || (l.target || "").toLowerCase().includes(q) || String(l.actor_id).includes(q)
    );
    return (
      '<div class="page-header">' +
      `<div><h1 class="page-title">${esc(t("admin.audit.title"))}</h1><p class="page-subtitle">${esc(t("admin.audit.subtitle"))}</p></div>` +
      `<button type="button" id="btn-rf-audit" class="shadcn-btn-outline btn-xs">${icon("refresh-cw", "ui-icon-xs")}${esc(t("common.refresh"))}</button>` +
      "</div>" +
      '<div class="shadcn-card">' +
      `<div class="table-toolbar"><input id="inp-aud-search" class="shadcn-input input-max-xs" value="${esc(state.auditSearch)}" placeholder="${esc(t("admin.audit.searchPlaceholder"))}" /></div>` +
      `<div class="table-wrap"><table><thead><tr><th>${esc(t("admin.audit.colAction"))}</th><th>${esc(t("admin.audit.colActor"))}</th><th>${esc(t("admin.audit.colIp"))}</th><th>${esc(t("admin.audit.colTenant"))}</th><th>${esc(t("admin.audit.colTarget"))}</th><th>${esc(t("common.timestamp"))}</th><th class="text-right">${esc(t("admin.audit.colDiff"))}</th></tr></thead><tbody>` +
      (filtered.length
        ? filtered.map((l) => (
            "<tr>" +
            `<td class="mono font-medium">${esc(l.action)}</td>` +
            `<td class="mono text-11 text-muted">${esc(l.actor_type)}:${esc(l.actor_id)}</td>` +
            `<td class="mono text-11 text-muted">${esc(l.actor_ip || "—")}</td>` +
            `<td class="mono text-11 text-muted">${esc(l.tenant_id || "—")}</td>` +
            `<td class="mono text-11">${esc(l.target || "—")}</td>` +
            `<td class="text-muted whitespace-nowrap">${esc(UI.formatTime(l.created_at))}</td>` +
            `<td class="text-right"><button type="button" class="shadcn-btn-ghost btn-xs" data-diff-id="${esc(l.id)}">${esc(t("common.json"))}</button></td></tr>`
          )).join("")
        : `<tr><td colspan="7" class="td-empty">${esc(t("admin.audit.empty"))}</td></tr>`) +
      "</tbody></table></div></div>"
    );
  }

  function restoreFocus(id, pos) {
    const el = document.getElementById(id);
    if (el) {
      el.focus();
      try { el.setSelectionRange(pos, pos); } catch (_) {}
    }
  }

  function bindView() {
    document.querySelectorAll("[data-jump]").forEach((b) =>
      b.addEventListener("click", () => { state.activeView = b.getAttribute("data-jump"); renderAll(); })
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
      const canvas = document.getElementById("admin-funnel-chart");
      if (canvas) {
        const f = state.overview.funnel_totals || {};
        const isDark = UI.getTheme() === "dark";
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
      }
    }

    if (state.activeView === "tenants") {
      const ts = document.getElementById("inp-t-search");
      if (ts) ts.addEventListener("input", (e) => { state.tenantSearch = e.target.value; renderAll(); restoreFocus("inp-t-search", e.target.value.length); });
      const nt = document.getElementById("btn-new-tenant");
      if (nt) nt.addEventListener("click", () => {
        UI.openModal({
          title: t("admin.tenants.createTitle"),
          bodyHtml:
            `<div><label class="field-label">${esc(t("common.slug"))}</label><input id="nt-slug" class="shadcn-input mono" placeholder="acme" /></div>` +
            `<div><label class="field-label">${esc(t("common.name"))}</label><input id="nt-name" class="shadcn-input" placeholder="Acme Corp" /></div>` +
            `<div><label class="field-label">${esc(t("admin.tenants.ssoLabel"))}</label><textarea id="nt-sso" class="shadcn-textarea shadcn-textarea-code" rows="4" placeholder="{&quot;issuer_url&quot;:&quot;...&quot;}"></textarea></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("admin.tenants.createTitle"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              const payload = { slug: document.getElementById("nt-slug").value.trim(), name: document.getElementById("nt-name").value.trim() };
              const ssoRaw = document.getElementById("nt-sso").value.trim();
              if (ssoRaw) {
                try { payload.sso_config = JSON.parse(ssoRaw); }
                catch (err) { return UI.toast(t("admin.tenants.invalidSsoJson"), err.message, "error"); }
              }
              try {
                await api("POST", "/admin/v1/tenants", payload);
                UI.closeModal(); UI.toast(t("admin.tenants.createdToast"), payload.slug); await loadAll();
              } catch (err) { UI.toast(t("admin.tenants.createFailed"), err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-toggle-tenant]").forEach((b) =>
        b.addEventListener("click", async () => {
          const tid = b.getAttribute("data-toggle-tenant");
          const next = Number(b.getAttribute("data-cur-status")) === 1 ? 0 : 1;
          try { await api("PUT", `/admin/v1/tenants/${encodeURIComponent(tid)}`, { status: next }); UI.toast(t("admin.tenants.updatedToast"), next === 1 ? t("admin.tenants.activated") : t("admin.tenants.suspended")); await loadAll(); }
          catch (err) { UI.toast(t("admin.tenants.updateFailed"), err.message, "error"); }
        })
      );
      document.querySelectorAll("[data-assign-member]").forEach((b) =>
        b.addEventListener("click", () => {
          const tid = b.getAttribute("data-assign-member");
          UI.openModal({
            title: t("admin.tenants.assignTitle", { id: tid }),
            bodyHtml:
              `<div><label class="field-label">${esc(t("admin.tenants.tenantUserId"))}</label><input id="am-uid" class="shadcn-input mono" /></div>` +
              `<div><label class="field-label">${esc(t("common.role"))}</label><select id="am-role" class="shadcn-select"><option value="owner">${esc(roleLabel("owner"))}</option><option value="operator">${esc(roleLabel("operator"))}</option><option value="viewer">${esc(roleLabel("viewer"))}</option></select></div>`,
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.assign"))}</button>`,
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                try {
                  await api("POST", `/admin/v1/tenants/${encodeURIComponent(tid)}/members`, {
                    user_id: document.getElementById("am-uid").value.trim(),
                    role: document.getElementById("am-role").value,
                  });
                  UI.closeModal(); UI.toast(t("admin.tenants.assignedToast"), t("admin.tenants.assignedDesc", { id: tid }));
                } catch (err) { UI.toast(t("admin.tenants.assignFailed"), err.message, "error"); }
              });
            },
          });
        })
      );
    }

    if (state.activeView === "apps") {
      const as = document.getElementById("inp-a-search");
      if (as) as.addEventListener("input", (e) => { state.appSearch = e.target.value; renderAll(); restoreFocus("inp-a-search", e.target.value.length); });
      const na = document.getElementById("btn-new-app");
      if (na) na.addEventListener("click", () => {
        UI.openModal({
          title: t("admin.apps.createTitle"),
          bodyHtml:
            `<div><label class="field-label">${esc(t("common.tenantId"))}</label><input id="na-tid" class="shadcn-input mono" value="${esc(state.tenants[0]?.tenant_id || "1")}" /></div>` +
            `<div><label class="field-label">${esc(t("common.appKey"))}</label><input id="na-key" class="shadcn-input mono" placeholder="acme_prod" /></div>` +
            `<div><label class="field-label">${esc(t("common.name"))}</label><input id="na-name" class="shadcn-input" placeholder="Acme Prod" /></div>` +
            `<div class="form-grid-2"><div><label class="field-label">${esc(t("admin.apps.qpsLimitLabel"))}</label><input id="na-qps" type="number" class="shadcn-input mono" value="1000" /></div>` +
            `<div><label class="field-label">${esc(t("admin.apps.dailyCapLabel"))}</label><input id="na-cap" type="number" class="shadcn-input mono" value="50" /></div></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("admin.apps.createBtn"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                const res = await api("POST", "/admin/v1/apps", {
                  tenant_id: document.getElementById("na-tid").value.trim(),
                  app_key: document.getElementById("na-key").value.trim(),
                  name: document.getElementById("na-name").value.trim(),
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
              } catch (err) { UI.toast(t("admin.apps.createFailed"), err.message, "error"); }
            });
          },
        });
      });
      document.querySelectorAll("[data-edit-app]").forEach((b) =>
        b.addEventListener("click", () => {
          const a = state.apps.find((x) => String(x.app_id) === b.getAttribute("data-edit-app"));
          if (!a) return;
          UI.openModal({
            title: t("admin.apps.editTitle", { appKey: a.app_key }),
            bodyHtml:
              `<div><label class="field-label">${esc(t("common.status"))}</label><select id="ea-st" class="shadcn-select"><option value="1" ${a.status === 1 ? "selected" : ""}>${esc(t("status.active"))}</option><option value="0" ${a.status !== 1 ? "selected" : ""}>${esc(t("status.disabled"))}</option></select></div>` +
              `<div class="form-grid-2"><div><label class="field-label">${esc(t("admin.apps.qpsLimitLabel"))}</label><input id="ea-qps" type="number" class="shadcn-input mono" value="${esc(a.qps_limit)}" /></div>` +
              `<div><label class="field-label">${esc(t("admin.apps.dailyCapLabel"))}</label><input id="ea-cap" type="number" class="shadcn-input mono" value="${esc(a.daily_user_cap)}" /></div></div>`,
            footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("common.save"))}</button>`,
            onMount: () => {
              document.getElementById("m-c").addEventListener("click", UI.closeModal);
              document.getElementById("m-s").addEventListener("click", async () => {
                try {
                  await api("PUT", `/admin/v1/apps/${encodeURIComponent(a.app_id)}`, {
                    status: Number(document.getElementById("ea-st").value),
                    qps_limit: Number(document.getElementById("ea-qps").value),
                    daily_user_cap: Number(document.getElementById("ea-cap").value),
                  });
                  UI.closeModal(); UI.toast(t("admin.apps.updatedToast"), a.app_key); await loadAll();
                } catch (err) { UI.toast(t("admin.apps.updateFailed"), err.message, "error"); }
              });
            },
          });
        })
      );
    }

    if (state.activeView === "admins") {
      const na = document.getElementById("btn-new-admin");
      if (na) na.addEventListener("click", () => {
        UI.openModal({
          title: t("admin.admins.createTitle"),
          bodyHtml:
            `<div><label class="field-label">${esc(t("admin.authUserLabel"))}</label><input id="ad-u" class="shadcn-input" /></div>` +
            `<div><label class="field-label">${esc(t("admin.admins.emailLabel"))}</label><input id="ad-e" class="shadcn-input" type="email" /></div>` +
            `<div><label class="field-label">${esc(t("admin.admins.passwordLabel"))}</label><input id="ad-p" class="shadcn-input" type="password" /></div>`,
          footerHtml: `<button type="button" id="m-c" class="shadcn-btn-outline btn-xs">${esc(t("common.cancel"))}</button><button type="button" id="m-s" class="shadcn-btn-primary btn-xs">${esc(t("admin.admins.createBtn"))}</button>`,
          onMount: () => {
            document.getElementById("m-c").addEventListener("click", UI.closeModal);
            document.getElementById("m-s").addEventListener("click", async () => {
              try {
                await api("POST", "/admin/v1/admins", {
                  username: document.getElementById("ad-u").value.trim(),
                  email: document.getElementById("ad-e").value.trim(),
                  password: document.getElementById("ad-p").value,
                });
                UI.closeModal(); UI.toast(t("admin.admins.createdToast"), t("admin.admins.createdDesc")); await loadAll();
              } catch (err) { UI.toast(t("admin.admins.createFailed"), err.message, "error"); }
            });
          },
        });
      });
    }

    if (state.activeView === "security") {
      const rk = document.getElementById("btn-rotate-keys");
      if (rk) rk.addEventListener("click", async () => {
        try {
          state.lastRotateResult = await api("POST", "/admin/v1/crypto/rotate");
          UI.toast(t("admin.security.rotatedToast"), t("admin.security.rotatedDesc", {
            ver: state.lastRotateResult.active_version,
            apps: state.lastRotateResult.rotated_apps,
          }));
          await loadAll();
        } catch (err) { UI.toast(t("admin.security.rotationFailed"), err.message, "error"); }
      });
      const rc = document.getElementById("btn-recheck-health");
      if (rc) rc.addEventListener("click", loadAll);
    }

    if (state.activeView === "audit") {
      const as = document.getElementById("inp-aud-search");
      if (as) as.addEventListener("input", (e) => { state.auditSearch = e.target.value; renderAll(); restoreFocus("inp-aud-search", e.target.value.length); });
      const rf = document.getElementById("btn-rf-audit");
      if (rf) rf.addEventListener("click", loadAll);
      document.querySelectorAll("[data-diff-id]").forEach((b) =>
        b.addEventListener("click", () => {
          const item = state.auditLogs.find((x) => String(x.id) === b.getAttribute("data-diff-id"));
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
        })
      );
    }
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
      breadcrumb: [t("admin.bc.platform"), t("admin.bc.admin"), labelMap[state.activeView] || t("admin.nav.overview")],
      statusText: t("admin.statusWs", { count: fmt(state.overview.active_connections) }),
      statusTone: "ok",
      showTest: false,
      showNew: false,
      footerHtml:
        `<div class="text-11 text-muted truncate">${esc(t("admin.signedInAs", { user: state.adminUser?.username || "" }))}</div>` +
        `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-action="logout"><span class="row">${icon("log-out", "ui-icon-xs")}${esc(t("common.signOut"))}</span></button>`,
    });
    UI.bindShellEvents({
      onNav: (id) => { state.activeView = id; renderAll(); },
    });
    const root = document.getElementById("view-root");
    if (state.activeView === "overview") root.innerHTML = renderOverview();
    else if (state.activeView === "tenants") root.innerHTML = renderTenants();
    else if (state.activeView === "apps") root.innerHTML = renderApps();
    else if (state.activeView === "admins") root.innerHTML = renderAdmins();
    else if (state.activeView === "security") root.innerHTML = renderSecurity();
    else if (state.activeView === "audit") root.innerHTML = renderAudit();
    bindView();
  }

  UI.initLang(() => renderAll());
  UI.initTheme(() => { if (state.authenticated && state.activeView === "overview") renderAll(); });
  loadAll();
})();
