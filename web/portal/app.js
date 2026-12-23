let csrfToken = "";
let currentTenantId = "";
let currentAppId = "";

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

function setOptions(selectId, items, getVal, getLabel) {
  const sel = document.getElementById(selectId);
  sel.replaceChildren();
  for (const item of items) {
    const opt = document.createElement("option");
    opt.value = String(getVal(item));
    opt.textContent = String(getLabel(item));
    sel.appendChild(opt);
  }
}

async function loadTasks() {
  if (!currentTenantId || !currentAppId) return;
  const data = await api("GET", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/tasks`);
  const tbody = document.getElementById("tasks-body");
  tbody.replaceChildren();
  for (const t of data.tasks || []) {
    const tr = document.createElement("tr");
    for (const val of [t.task_id, t.target_type, t.qos, t.status, t.created_at]) {
      const td = document.createElement("td");
      td.textContent = String(val ?? "");
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
}

async function loadApps() {
  if (!currentTenantId) return;
  const data = await api("GET", `/portal/v1/tenants/${currentTenantId}/apps`);
  const apps = data.apps || [];
  setOptions("sel-app", apps, a => a.app_id, a => `${a.name} (${a.app_key})`);
  currentAppId = apps[0]?.app_id || "";
  await loadTasks();
}

async function initPortal() {
  const me = await api("GET", "/portal/v1/me");
  csrfToken = me.csrf_token || "";
  document.getElementById("portal-user").textContent = me.email || me.name || me.user_id;
  document.getElementById("sso-card").classList.add("hidden");
  document.getElementById("portal-main").classList.remove("hidden");
  const tenants = me.tenants || [];
  setOptions("sel-tenant", tenants, t => t.tenant_id, t => `${t.name} [${t.role}]`);
  currentTenantId = tenants[0]?.tenant_id || "";
  await loadApps();
}

document.getElementById("btn-sso").addEventListener("click", () => {
  const slug = document.getElementById("sso-tenant").value.trim();
  const q = slug ? `?tenant=${encodeURIComponent(slug)}` : "";
  location.href = `/portal/v1/auth/login${q}`;
});

document.getElementById("sel-tenant").addEventListener("change", async (e) => {
  currentTenantId = e.target.value;
  await loadApps();
});

document.getElementById("sel-app").addEventListener("change", async (e) => {
  currentAppId = e.target.value;
  await loadTasks();
});

document.getElementById("btn-push").addEventListener("click", async () => {
  const targetType = document.getElementById("p-type").value;
  const target = document.getElementById("p-target").value.trim();
  const body = {
    target_type: targetType,
    payload: {
      title: document.getElementById("p-title").value,
      body: document.getElementById("p-body").value,
    },
  };
  if (targetType === "user") body.user_ids = [target];
  if (targetType === "topic") body.topic = target;
  const res = await api("POST", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/push`, body);
  document.getElementById("push-out").textContent = JSON.stringify(res, null, 2);
  await loadTasks();
});

document.getElementById("btn-wh").addEventListener("click", async () => {
  const res = await api("PUT", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/webhook`, {
    webhook_url: document.getElementById("wh-url").value.trim(),
    webhook_secret: document.getElementById("wh-secret").value,
  });
  document.getElementById("wh-secret").value = "";
  document.getElementById("sec-out").textContent = JSON.stringify(res, null, 2);
});

document.getElementById("btn-rot-secret").addEventListener("click", async () => {
  const res = await api("POST", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/secret/rotate`, { grace_period_sec: 86400 });
  document.getElementById("sec-out").textContent = `New Secret (copy once): ${res.app_secret}\nPrevious expires: ${res.prev_expires_at}`;
});

document.getElementById("btn-logout").addEventListener("click", async () => {
  await api("POST", "/portal/v1/auth/logout");
  location.reload();
});

initPortal().catch(() => {});
