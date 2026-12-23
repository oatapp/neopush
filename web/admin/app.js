let csrfToken = "";

function setTableRows(tbodyId, rows) {
  const tbody = document.getElementById(tbodyId);
  tbody.replaceChildren();
  for (const cols of rows) {
    const tr = document.createElement("tr");
    for (const val of cols) {
      const td = document.createElement("td");
      td.textContent = String(val ?? "");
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

  const [ov, tenants, apps] = await Promise.all([
    api("GET", "/admin/v1/overview"),
    api("GET", "/admin/v1/tenants"),
    api("GET", "/admin/v1/apps"),
  ]);
  document.getElementById("stat-tenants").textContent = String(ov.tenant_count ?? 0);
  document.getElementById("stat-apps").textContent = String(ov.app_count ?? 0);
  document.getElementById("stat-conns").textContent = String(ov.active_connections ?? 0);
  document.getElementById("stat-dlq").textContent = String(ov.recent_dlq_count ?? 0);

  setTableRows("tenants-body", (tenants.tenants || []).map(t => [t.tenant_id, t.slug, t.name, t.has_sso_config ? "Configured" : "Default", t.status === 1 ? "Active" : "Suspended"]));
  setTableRows("apps-body", (apps.apps || []).map(a => [a.app_id, a.tenant_id, a.app_key, a.name, a.qps_limit, a.status === 1 ? "Active" : "Disabled"]));
}

document.getElementById("btn-login").addEventListener("click", async () => {
  const errEl = document.getElementById("login-err");
  errEl.textContent = "";
  try {
    await api("POST", "/admin/v1/auth/login", {
      username: document.getElementById("username").value.trim(),
      password: document.getElementById("password").value,
    });
    document.getElementById("password").value = "";
    await loadDashboard();
  } catch (e) {
    errEl.textContent = e.message;
  }
});

document.getElementById("btn-create-tenant").addEventListener("click", async () => {
  await api("POST", "/admin/v1/tenants", {
    slug: document.getElementById("t-slug").value.trim(),
    name: document.getElementById("t-name").value.trim(),
  });
  await loadDashboard();
});

document.getElementById("btn-create-app").addEventListener("click", async () => {
  const res = await api("POST", "/admin/v1/apps", {
    tenant_id: document.getElementById("a-tenant").value.trim(),
    app_key: document.getElementById("a-key").value.trim(),
    name: document.getElementById("a-name").value.trim(),
  });
  document.getElementById("app-secret-out").textContent = `App ID: ${res.app_id}\nSecret (copy once): ${res.app_secret}`;
  await loadDashboard();
});

document.getElementById("btn-rotate").addEventListener("click", async () => {
  const res = await api("POST", "/admin/v1/crypto/rotate");
  document.getElementById("ops-log").textContent = JSON.stringify(res, null, 2);
});

document.getElementById("btn-logout").addEventListener("click", async () => {
  await api("POST", "/admin/v1/auth/logout");
  location.reload();
});

loadDashboard().catch(() => {});
