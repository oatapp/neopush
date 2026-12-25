let csrfToken = "";

function initTheme() {
  const saved = localStorage.getItem("neopush-theme");
  const prefersDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.dataset.theme = saved || (prefersDark ? "dark" : "light");
  const btn = document.getElementById("btn-theme");
  if (btn) {
    btn.addEventListener("click", () => {
      const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
      document.documentElement.dataset.theme = next;
      localStorage.setItem("neopush-theme", next);
    });
  }
}

function makeBadge(text, variant) {
  const span = document.createElement("span");
  span.className = `badge ${variant}`;
  span.textContent = text;
  return span;
}

function setTableRows(tbodyId, colCount, emptyText, rows) {
  const tbody = document.getElementById(tbodyId);
  tbody.replaceChildren();
  if (!rows.length) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = colCount;
    td.className = "empty-cell";
    td.textContent = emptyText;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }
  for (const cols of rows) {
    const tr = document.createElement("tr");
    for (const col of cols) {
      const td = document.createElement("td");
      if (col && typeof col === "object" && col.badge) {
        td.appendChild(makeBadge(col.badge, col.variant || "badge-outline"));
      } else if (col && typeof col === "object" && "text" in col) {
        if (col.mono) td.className = "mono";
        td.textContent = String(col.text ?? "");
      } else {
        td.textContent = String(col ?? "");
      }
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
}

async function api(method, path, body) {
  const headers = { "Content-Type": "application/json" };
  if (csrfToken && method !== "GET") headers["X-CSRF-Token"] = csrfToken;
  const resp = await fetch(path, {
    method,
    credentials: "same-origin",
    headers,
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
  return data;
}

async function loadDashboard() {
  const me = await api("GET", "/admin/v1/me");
  csrfToken = me.csrf_token || "";
  document.getElementById("admin-user").textContent = `Signed in as ${me.username}`;
  document.getElementById("login-card").classList.add("hidden");
  document.getElementById("dash").classList.remove("hidden");
  document.getElementById("btn-logout").classList.remove("hidden");

  const [ov, tenants, apps] = await Promise.all([
    api("GET", "/admin/v1/overview"),
    api("GET", "/admin/v1/tenants"),
    api("GET", "/admin/v1/apps"),
  ]);
  document.getElementById("stat-tenants").textContent = String(ov.tenant_count ?? 0);
  document.getElementById("stat-apps").textContent = String(ov.app_count ?? 0);
  document.getElementById("stat-conns").textContent = String(ov.active_connections ?? 0);
  document.getElementById("stat-dlq").textContent = String(ov.recent_dlq_count ?? 0);

  setTableRows(
    "tenants-body",
    5,
    "No tenants found.",
    (tenants.tenants || []).map(t => [
      { text: t.tenant_id, mono: true },
      { text: t.slug, mono: true },
      t.name,
      { badge: t.has_sso_config ? "Configured" : "Default", variant: t.has_sso_config ? "badge-success" : "badge-outline" },
      { badge: t.status === 1 ? "Active" : "Suspended", variant: t.status === 1 ? "badge-success" : "badge-destructive" },
    ])
  );
  setTableRows(
    "apps-body",
    6,
    "No applications found.",
    (apps.apps || []).map(a => [
      { text: a.app_id, mono: true },
      { text: a.tenant_id, mono: true },
      { text: a.app_key, mono: true },
      a.name,
      a.qps_limit,
      { badge: a.status === 1 ? "Active" : "Disabled", variant: a.status === 1 ? "badge-success" : "badge-destructive" },
    ])
  );
}

document.getElementById("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const errEl = document.getElementById("login-err");
  errEl.textContent = "";
  try {
    await api("POST", "/admin/v1/auth/login", {
      username: document.getElementById("username").value.trim(),
      password: document.getElementById("password").value,
    });
    document.getElementById("password").value = "";
    await loadDashboard();
  } catch (err) {
    errEl.textContent = err.message;
  }
});

document.getElementById("btn-create-tenant").addEventListener("click", async () => {
  try {
    await api("POST", "/admin/v1/tenants", {
      slug: document.getElementById("t-slug").value.trim(),
      name: document.getElementById("t-name").value.trim(),
    });
    document.getElementById("t-slug").value = "";
    document.getElementById("t-name").value = "";
    await loadDashboard();
  } catch (err) {
    document.getElementById("ops-log").textContent = `Create tenant failed: ${err.message}`;
  }
});

document.getElementById("btn-create-app").addEventListener("click", async () => {
  try {
    const res = await api("POST", "/admin/v1/apps", {
      tenant_id: document.getElementById("a-tenant").value.trim(),
      app_key: document.getElementById("a-key").value.trim(),
      name: document.getElementById("a-name").value.trim(),
    });
    document.getElementById("app-secret-out").textContent = `App ID: ${res.app_id}\nSecret (copy once): ${res.app_secret}`;
    await loadDashboard();
  } catch (err) {
    document.getElementById("app-secret-out").textContent = `Create app failed: ${err.message}`;
  }
});

document.getElementById("btn-rotate").addEventListener("click", async () => {
  try {
    const res = await api("POST", "/admin/v1/crypto/rotate");
    document.getElementById("ops-log").textContent = JSON.stringify(res, null, 2);
  } catch (err) {
    document.getElementById("ops-log").textContent = `Rotate failed: ${err.message}`;
  }
});

document.getElementById("btn-logout").addEventListener("click", async () => {
  await api("POST", "/admin/v1/auth/logout");
  location.reload();
});

initTheme();
loadDashboard().catch(() => {});
