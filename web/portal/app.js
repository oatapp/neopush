let csrfToken = "";
let currentTenantId = "";
let currentAppId = "";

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

function taskStatusVariant(status) {
  const s = String(status || "").toLowerCase();
  if (s === "completed" || s === "done" || s === "sent") return "badge-success";
  if (s === "failed" || s === "canceled" || s === "cancelled") return "badge-destructive";
  if (s === "pending" || s === "running" || s === "scheduled") return "badge-warn";
  return "badge-outline";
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
  const tasks = data.tasks || [];
  if (tasks.length === 0) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 5;
    td.className = "empty-cell";
    td.textContent = "No push tasks yet.";
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }
  for (const t of tasks) {
    const tr = document.createElement("tr");

    const tdId = document.createElement("td");
    tdId.className = "mono";
    tdId.textContent = String(t.task_id ?? "");
    tr.appendChild(tdId);

    const tdTarget = document.createElement("td");
    tdTarget.textContent = String(t.target_type ?? "");
    tr.appendChild(tdTarget);

    const tdQos = document.createElement("td");
    tdQos.appendChild(makeBadge(`QoS ${t.qos ?? 0}`, "badge-outline"));
    tr.appendChild(tdQos);

    const tdStatus = document.createElement("td");
    const statusText = String(t.status ?? "");
    tdStatus.appendChild(makeBadge(statusText, taskStatusVariant(statusText)));
    tr.appendChild(tdStatus);

    const tdCreated = document.createElement("td");
    tdCreated.className = "mono";
    tdCreated.textContent = String(t.created_at ?? "");
    tr.appendChild(tdCreated);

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
  document.getElementById("btn-logout").classList.remove("hidden");
  const tenants = me.tenants || [];
  setOptions("sel-tenant", tenants, t => t.tenant_id, t => `${t.name} [${t.role}]`);
  currentTenantId = tenants[0]?.tenant_id || "";
  await loadApps();
}

document.getElementById("sso-form").addEventListener("submit", (e) => {
  e.preventDefault();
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
  try {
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
  } catch (err) {
    document.getElementById("push-out").textContent = `Send failed: ${err.message}`;
  }
});

document.getElementById("btn-wh").addEventListener("click", async () => {
  try {
    const res = await api("PUT", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/webhook`, {
      webhook_url: document.getElementById("wh-url").value.trim(),
      webhook_secret: document.getElementById("wh-secret").value,
    });
    document.getElementById("wh-secret").value = "";
    document.getElementById("sec-out").textContent = JSON.stringify(res, null, 2);
  } catch (err) {
    document.getElementById("sec-out").textContent = `Save webhook failed: ${err.message}`;
  }
});

document.getElementById("btn-rot-secret").addEventListener("click", async () => {
  try {
    const res = await api("POST", `/portal/v1/tenants/${currentTenantId}/apps/${currentAppId}/secret/rotate`, { grace_period_sec: 86400 });
    document.getElementById("sec-out").textContent = `New Secret (copy once): ${res.app_secret}\nPrevious expires: ${res.prev_expires_at}`;
  } catch (err) {
    document.getElementById("sec-out").textContent = `Rotate secret failed: ${err.message}`;
  }
});

document.getElementById("btn-logout").addEventListener("click", async () => {
  await api("POST", "/portal/v1/auth/logout");
  location.reload();
});

initTheme();
initPortal().catch(() => {});
