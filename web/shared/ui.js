(function () {
  "use strict";

  const ICONS = {
    bell: '<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>',
    shield: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10"/>',
    menu: '<line x1="4" x2="20" y1="6" y2="6"/><line x1="4" x2="20" y1="12" y2="12"/><line x1="4" x2="20" y1="18" y2="18"/>',
    x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    plus: '<path d="M5 12h14"/><path d="M12 5v14"/>',
    terminal: '<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>',
    "sun-moon": '<path d="M12 8a2.83 2.83 0 0 0 4 4 4 4 0 1 1-4-4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.9 4.9 1.4 1.4"/><path d="m17.7 17.7 1.4 1.4"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.3 17.7-1.4 1.4"/><path d="m19.1 4.9-1.4 1.4"/>',
    "layout-grid": '<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>',
    megaphone: '<path d="m3 11 18-5v12L3 14v-3z"/><path d="M11.6 16.8a3 3 0 1 1-5.8-1.6"/>',
    users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
    smartphone: '<rect width="14" height="20" x="5" y="2" rx="2" ry="2"/><path d="M12 18h.01"/>',
    "layout-template": '<rect width="18" height="7" x="3" y="3" rx="1"/><rect width="9" height="7" x="3" y="14" rx="1"/><rect width="5" height="7" x="16" y="14" rx="1"/>',
    receipt: '<path d="M4 2v20l2-1 2 1 2-1 2 1 2-1 2 1 2-1 2 1V2l-2 1-2-1-2 1-2-1-2 1-2-1-2 1Z"/><path d="M14 8H8"/><path d="M16 12H8"/><path d="M13 16H8"/>',
    settings: '<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>',
    "chevron-up": '<path d="m18 15-6-6-6 6"/>',
    "chevron-down": '<path d="m6 9 6 6 6-6"/>',
    copy: '<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
    "trash-2": '<path d="M3 6h18"/><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/><line x1="10" x2="10" y1="11" y2="17"/><line x1="14" x2="14" y1="11" y2="17"/>',
    "refresh-cw": '<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>',
    scissors: '<circle cx="6" cy="6" r="3"/><path d="M8.12 8.12 12 12"/><path d="M20 4 8.12 15.88"/><circle cx="6" cy="18" r="3"/><path d="M14.8 14.8 20 20"/>',
    activity: '<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>',
    key: '<circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/>',
    "file-text": '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>',
    "external-link": '<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>',
    radio: '<path d="M4.9 19.1C1 15.2 1 8.8 4.9 4.9"/><path d="M7.8 16.2c-2.3-2.3-2.3-6.1 0-8.5"/><circle cx="12" cy="12" r="2"/><path d="M16.2 7.8c2.3 2.3 2.3 6.1 0 8.5"/><path d="M19.1 4.9C23 8.8 23 15.1 19.1 19"/>',
    ban: '<circle cx="12" cy="12" r="10"/><path d="m4.9 4.9 14.2 14.2"/>',
    eye: '<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    "log-out": '<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><polyline points="16 17 21 12 16 7"/><line x1="21" x2="9" y1="12" y2="12"/>',
    building: '<rect width="16" height="20" x="4" y="2" rx="2" ry="2"/><path d="M9 22v-4h6v4"/><path d="M8 6h.01"/><path d="M16 6h.01"/><path d="M12 6h.01"/><path d="M12 10h.01"/><path d="M12 14h.01"/><path d="M16 10h.01"/><path d="M16 14h.01"/><path d="M8 10h.01"/><path d="M8 14h.01"/>',
    layers: '<path d="m12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83Z"/><path d="m22 17.65-9.17 4.16a2 2 0 0 1-1.66 0L2 17.65"/><path d="m22 12.65-9.17 4.16a2 2 0 0 1-1.66 0L2 12.65"/>',
    globe: '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>',
  };

  const I18n = window.NeoI18n || {
    getLang: () => "en",
    setLang: () => "en",
    initLang: () => "en",
    toggleLang: () => "en",
    t: (key) => String(key),
    th: (key) => escapeHtml(key),
    translateStatus: (_, fallback) => String(fallback || ""),
  };

  const t = (key, vars) => I18n.t(key, vars);
  const th = (key, htmlVars) => I18n.th(key, htmlVars);
  const getLang = () => I18n.getLang();
  const setLang = (lang) => I18n.setLang(lang);
  const initLang = (onChange) => I18n.initLang(onChange);
  const toggleLang = () => I18n.toggleLang();

  function getSampleBannerSvg() {
    const badge = escapeHtml(t("preview.bannerBadge"));
    const title = escapeHtml(t("preview.bannerTitle"));
    const sub = escapeHtml(t("preview.bannerSubtitle"));
    const cta = escapeHtml(t("preview.bannerCta"));
    return "data:image/svg+xml;utf8," + encodeURIComponent(
      '<svg xmlns="http://www.w3.org/2000/svg" width="600" height="240" viewBox="0 0 600 240">' +
      '<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">' +
      '<stop offset="0%" stop-color="#18181b"/><stop offset="60%" stop-color="#27272a"/><stop offset="100%" stop-color="#3f3f46"/>' +
      '</linearGradient></defs>' +
      '<rect width="600" height="240" fill="url(#g)"/>' +
      '<circle cx="490" cy="50" r="85" fill="#ffffff" fill-opacity="0.06"/>' +
      '<rect x="34" y="38" width="92" height="22" rx="11" fill="#10b981" fill-opacity="0.2" stroke="#10b981" stroke-opacity="0.45"/>' +
      `<text x="80" y="53" fill="#6ee7b7" font-family="sans-serif" font-size="11" font-weight="600" text-anchor="middle">${badge}</text>` +
      `<text x="34" y="114" fill="#fafafa" font-family="sans-serif" font-size="26" font-weight="600">${title}</text>` +
      `<text x="34" y="146" fill="#a1a1aa" font-family="sans-serif" font-size="14">${sub}</text>` +
      '<rect x="34" y="174" width="136" height="32" rx="8" fill="#fafafa"/>' +
      `<text x="102" y="194" fill="#09090b" font-family="sans-serif" font-size="12" font-weight="600" text-anchor="middle">${cta}</text>` +
      '</svg>'
    );
  }

  const SAMPLE_BANNER_SVG = getSampleBannerSvg();

  let themeChangeCb = null;
  let lastModalTrigger = null;
  let lastDrawerTrigger = null;
  let chartResizeObs = null;

  function icon(name, cls) {
    const body = ICONS[name] || ICONS.bell;
    const classes = cls ? `ui-icon ${cls}` : "ui-icon";
    return `<svg class="${classes}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;
  }

  function escapeHtml(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function formatNumber(n) {
    const num = Number(n || 0);
    const locale = getLang() === "zh-CN" ? "zh-CN" : "en-US";
    return Number.isFinite(num) ? num.toLocaleString(locale) : "0";
  }

  function formatCompact(n) {
    const num = Number(n || 0);
    if (!Number.isFinite(num)) return "0";
    if (Math.abs(num) >= 1_000_000) return `${(num / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
    if (Math.abs(num) >= 1_000) return `${(num / 1_000).toFixed(1).replace(/\.0$/, "")}k`;
    return String(Math.round(num));
  }

  function formatTime(iso) {
    if (!iso) return "—";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return String(iso);
    return d.toISOString().replace("T", " ").slice(0, 19);
  }

  function parseJSONSafe(raw, fallback) {
    if (raw === null || raw === undefined) return fallback;
    if (typeof raw === "object") return raw;
    try {
      return JSON.parse(raw);
    } catch (_) {
      return fallback;
    }
  }

  function getTheme() {
    return document.documentElement.classList.contains("dark") ? "dark" : "light";
  }

  function applyTheme(theme) {
    const isDark = theme !== "light";
    document.documentElement.classList.toggle("dark", isDark);
    try {
      localStorage.setItem("neopush-theme", isDark ? "dark" : "light");
    } catch (_) {}
    document.querySelectorAll(".theme-label").forEach((el) => {
      el.textContent = isDark ? t("shell.themeDark") : t("shell.themeLight");
    });
  }

  function initTheme(onChange) {
    themeChangeCb = onChange || null;
    let saved = null;
    try {
      saved = localStorage.getItem("neopush-theme");
    } catch (_) {}
    if (!saved && window.matchMedia) {
      saved = window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
    }
    applyTheme(saved || "dark");
    return getTheme();
  }

  function toggleTheme() {
    const next = getTheme() === "dark" ? "light" : "dark";
    applyTheme(next);
    if (themeChangeCb) themeChangeCb(next);
    return next;
  }

  // URL state sync
  function readViewFromUrl(validViews, defaultView) {
    try {
      const params = new URLSearchParams(window.location.search);
      const v = params.get("view");
      if (v && Array.isArray(validViews) && validViews.includes(v)) return v;
    } catch (_) {}
    return defaultView;
  }

  function syncViewToUrl(view, replace) {
    try {
      const url = new URL(window.location.href);
      if (url.searchParams.get("view") === view) return;
      url.searchParams.set("view", view);
      if (replace) window.history.replaceState({ view }, "", url.toString());
      else window.history.pushState({ view }, "", url.toString());
    } catch (_) {}
  }

  function ensureToastRoot() {
    let root = document.getElementById("toast-root");
    if (!root) {
      root = document.createElement("div");
      root.id = "toast-root";
      root.className = "toast-root";
      root.setAttribute("aria-live", "polite");
      root.setAttribute("aria-atomic", "false");
      document.body.appendChild(root);
    }
    return root;
  }

  function toast(title, description, variantOrOpts) {
    const root = ensureToastRoot();
    const isErr = variantOrOpts === "error" || (variantOrOpts && variantOrOpts.variant === "error");
    const action = variantOrOpts && typeof variantOrOpts === "object" ? variantOrOpts.action : null;
    const duration = isErr ? 6500 : (variantOrOpts && variantOrOpts.duration) || (action ? 6000 : 4200);

    const el = document.createElement("div");
    el.className = isErr ? "toast toast-error" : "toast";
    if (isErr) el.setAttribute("role", "alert");
    el.innerHTML =
      '<div class="min-w-0">' +
      `<div class="toast-title">${escapeHtml(title)}</div>` +
      (description ? `<div class="toast-desc">${escapeHtml(description)}</div>` : "") +
      "</div>" +
      '<div class="toast-actions">' +
      (action ? `<button type="button" class="shadcn-btn-outline btn-xs toast-action">${escapeHtml(action.label)}</button>` : "") +
      `<button type="button" class="toast-close" aria-label="${escapeHtml(t("shell.dismiss"))}">${icon("x", "ui-icon-sm")}</button>` +
      "</div>";
    root.appendChild(el);

    let timer = null;
    let remaining = duration;
    let startedAt = Date.now();

    const remove = () => {
      if (timer) { clearTimeout(timer); timer = null; }
      if (el.parentNode) el.parentNode.removeChild(el);
    };
    const startTimer = () => {
      if (timer) clearTimeout(timer);
      startedAt = Date.now();
      timer = setTimeout(remove, remaining);
    };
    const pauseTimer = () => {
      if (!timer) return;
      clearTimeout(timer);
      timer = null;
      remaining = Math.max(800, remaining - (Date.now() - startedAt));
    };

    el.addEventListener("mouseenter", pauseTimer);
    el.addEventListener("mouseleave", startTimer);
    el.addEventListener("focusin", pauseTimer);
    el.addEventListener("focusout", startTimer);
    el.querySelector(".toast-close").addEventListener("click", remove);
    const actBtn = el.querySelector(".toast-action");
    if (actBtn && action && typeof action.onClick === "function") {
      actBtn.addEventListener("click", () => {
        remove();
        action.onClick();
      });
    }
    startTimer();
  }

  function fallbackCopy(text, label) {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.className = "hidden";
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
      toast(label || t("common.copiedTitle"), t("common.copiedDesc"));
    } catch (_) {
      toast(t("common.copyFailedTitle"), t("common.copyFailedDesc"), "error");
    }
    document.body.removeChild(ta);
  }

  function copyText(text, label) {
    const str = String(text ?? "");
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(str).then(
        () => toast(label || t("common.copiedTitle"), t("common.copiedDesc")),
        () => fallbackCopy(str, label)
      );
    } else {
      fallbackCopy(str, label);
    }
  }

  function getFocusable(container) {
    return [...container.querySelectorAll(
      'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    )].filter((el) => el.offsetParent !== null);
  }

  function closeModal() {
    const root = document.getElementById("modal-root");
    if (!root || root.classList.contains("hidden")) return;
    root.classList.add("hidden");
    root.innerHTML = "";
    const trigger = lastModalTrigger;
    lastModalTrigger = null;
    if (trigger && typeof trigger.focus === "function" && document.contains(trigger)) {
      trigger.focus();
    }
  }

  function openModal(opts) {
    let root = document.getElementById("modal-root");
    if (!root) {
      root = document.createElement("div");
      root.id = "modal-root";
      root.className = "modal-backdrop hidden";
      document.body.appendChild(root);
    }
    if (root.classList.contains("hidden")) {
      lastModalTrigger = document.activeElement;
    }
    const dialogCls = opts.wide ? "modal-dialog modal-dialog-wide" : "modal-dialog";
    root.innerHTML =
      `<div class="${dialogCls}" role="dialog" aria-modal="true" aria-labelledby="modal-title-heading">` +
      `<div class="modal-head"><h2 id="modal-title-heading" class="modal-title">${escapeHtml(opts.title || "")}</h2>` +
      `<button type="button" id="modal-close-x" class="shadcn-btn-ghost btn-icon" aria-label="${escapeHtml(t("common.close"))}">${icon("x", "ui-icon-sm")}</button></div>` +
      `<div class="modal-body">${opts.bodyHtml || ""}</div>` +
      (opts.footerHtml ? `<div class="modal-foot">${opts.footerHtml}</div>` : "") +
      "</div>";
    root.classList.remove("hidden");
    const closeBtn = document.getElementById("modal-close-x");
    if (closeBtn) closeBtn.addEventListener("click", closeModal);
    root.onclick = (e) => {
      if (e.target === root) closeModal();
    };
    if (opts.onMount) opts.onMount(root);

    // Move focus to first interactive control inside modal body/footer.
    const dialog = root.querySelector(".modal-dialog");
    if (dialog) {
      const target = dialog.querySelector('.modal-body input:not([disabled]), .modal-body select:not([disabled]), .modal-body textarea:not([disabled])')
        || dialog.querySelector('.modal-foot button:not([disabled])')
        || closeBtn;
      if (target && typeof target.focus === "function") target.focus();
    }
  }

  function confirm(opts) {
    const confirmCls = opts.danger ? "shadcn-btn-confirm-danger btn-xs" : "shadcn-btn-primary btn-xs";
    openModal({
      title: opts.title || t("common.confirm"),
      bodyHtml: opts.description ? `<p class="text-sm text-muted">${escapeHtml(opts.description)}</p>` : "",
      footerHtml:
        `<button type="button" id="confirm-cancel" class="shadcn-btn-outline btn-xs">${escapeHtml(t("common.cancel"))}</button>` +
        `<button type="button" id="confirm-ok" class="${confirmCls}"><span class="btn-label">${escapeHtml(opts.confirmLabel || t("common.confirm"))}</span></button>`,
      onMount: () => {
        const cancelBtn = document.getElementById("confirm-cancel");
        const okBtn = document.getElementById("confirm-ok");
        cancelBtn.addEventListener("click", closeModal);
        okBtn.addEventListener("click", async () => {
          if (typeof opts.onConfirm !== "function") {
            closeModal();
            return;
          }
          setButtonLoading(okBtn, true);
          try {
            await opts.onConfirm();
            closeModal();
          } catch (_) {
            setButtonLoading(okBtn, false);
          }
        });
      },
    });
  }

  document.addEventListener("keydown", (e) => {
    const modalRoot = document.getElementById("modal-root");
    const modalOpen = modalRoot && !modalRoot.classList.contains("hidden");
    if (modalOpen) {
      if (e.key === "Escape") {
        e.preventDefault();
        closeModal();
        return;
      }
      if (e.key === "Tab") {
        const dialog = modalRoot.querySelector(".modal-dialog");
        if (!dialog) return;
        const focusables = getFocusable(dialog);
        if (!focusables.length) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
      return;
    }

    if (e.key === "Escape") {
      const drawer = document.getElementById("mobile-nav-drawer");
      if (drawer && !drawer.classList.contains("hidden")) {
        drawer.classList.add("hidden");
        if (lastDrawerTrigger && typeof lastDrawerTrigger.focus === "function" && document.contains(lastDrawerTrigger)) {
          lastDrawerTrigger.focus();
        }
        lastDrawerTrigger = null;
      }
    }
  });

  function setButtonLoading(btn, loading) {
    if (!btn) return;
    if (loading) {
      if (!btn.querySelector(".btn-label")) {
        const span = document.createElement("span");
        span.className = "btn-label";
        while (btn.firstChild) span.appendChild(btn.firstChild);
        btn.appendChild(span);
      }
      if (!btn.querySelector(".btn-spinner")) {
        const sp = document.createElement("span");
        sp.className = "btn-spinner";
        sp.setAttribute("aria-hidden", "true");
        btn.appendChild(sp);
      }
      btn.classList.add("btn-loading");
      btn.setAttribute("aria-busy", "true");
      btn.disabled = true;
    } else {
      btn.classList.remove("btn-loading");
      btn.removeAttribute("aria-busy");
      const sp = btn.querySelector(".btn-spinner");
      if (sp) sp.remove();
      btn.disabled = false;
    }
  }

  function validateField(input, checkFn, message) {
    if (!input) return () => true;
    const errId = `${input.id || "field"}-err`;
    let errEl = document.getElementById(errId);
    if (!errEl && input.parentElement) {
      errEl = document.createElement("p");
      errEl.id = errId;
      errEl.className = "field-error";
      input.parentElement.appendChild(errEl);
    }
    if (errEl) input.setAttribute("aria-describedby", errId);

    const run = () => {
      const ok = Boolean(checkFn(input.value));
      input.classList.toggle("input-invalid", !ok);
      if (ok) input.removeAttribute("aria-invalid");
      else input.setAttribute("aria-invalid", "true");
      if (errEl) errEl.textContent = ok ? "" : message;
      return ok;
    };
    input.addEventListener("blur", run);
    input.addEventListener("input", () => {
      if (input.getAttribute("aria-invalid") === "true") run();
    });
    return run;
  }

  function bindTabKeyboard(root) {
    const scope = root || document;
    scope.querySelectorAll('[role="tablist"]').forEach((list) => {
      list.addEventListener("keydown", (e) => {
        if (e.key !== "ArrowLeft" && e.key !== "ArrowRight" && e.key !== "Home" && e.key !== "End") return;
        const tabs = [...list.querySelectorAll('[role="tab"]:not([disabled])')];
        if (!tabs.length) return;
        const idx = tabs.indexOf(document.activeElement);
        if (idx < 0) return;
        e.preventDefault();
        let nextIdx = idx;
        if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
        else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
        else if (e.key === "Home") nextIdx = 0;
        else if (e.key === "End") nextIdx = tabs.length - 1;
        tabs[nextIdx].focus();
        tabs[nextIdx].click();
      });
    });
  }

  function bindClickableRows(root, selector, onActivate) {
    const scope = root || document;
    scope.querySelectorAll(selector).forEach((row) => {
      row.addEventListener("click", (e) => {
        if (e.target.closest("button, a, input, select, textarea, label")) return;
        const sel = window.getSelection ? window.getSelection().toString() : "";
        if (sel && sel.length > 0) return;
        onActivate(row, e);
      });
      if (row.getAttribute("tabindex") === "0") {
        row.addEventListener("keydown", (e) => {
          if (e.target !== row) return;
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onActivate(row, e);
          }
        });
      }
    });
  }

  function renderEmptyState(opts) {
    const actionHtml = opts.actionLabel
      ? `<button type="button" ${opts.actionId ? `id="${escapeHtml(opts.actionId)}"` : ""} ${opts.actionAttr || ""} class="shadcn-btn-outline btn-xs mt-2">${escapeHtml(opts.actionLabel)}</button>`
      : "";
    return (
      '<div class="empty-state">' +
      `<p class="empty-state-title">${escapeHtml(opts.title || "")}</p>` +
      (opts.description ? `<p class="empty-state-desc">${escapeHtml(opts.description)}</p>` : "") +
      actionHtml +
      "</div>"
    );
  }

  function renderErrorBanner(opts) {
    return (
      '<div class="error-banner" role="alert">' +
      `<span>${escapeHtml(opts.message || t("common.loadFailed"))}</span>` +
      (opts.retryId ? `<button type="button" id="${escapeHtml(opts.retryId)}" class="shadcn-btn-outline btn-xs">${escapeHtml(t("common.retry"))}</button>` : "") +
      "</div>"
    );
  }

  function debounce(fn, delayMs) {
    let timer = null;
    return function (...args) {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => fn.apply(this, args), delayMs || 250);
    };
  }

  function createPageState(defaultLimit) {
    return {
      items: [],
      limit: defaultLimit || 20,
      page: 1,
      cursors: [""],
      nextCursor: "",
      hasMore: false,
      loading: false,
      error: "",
      reqSeq: 0,
    };
  }

  function resetPageState(ps) {
    ps.page = 1;
    ps.cursors = [""];
    ps.nextCursor = "";
    ps.hasMore = false;
  }

  function renderPagination(opts) {
    const id = escapeHtml(opts.id || "pg");
    const page = Number(opts.page || 1);
    const limit = Number(opts.limit || 20);
    const count = Number(opts.count || 0);
    const hasMore = Boolean(opts.hasMore);
    const loading = Boolean(opts.loading);
    const from = count > 0 ? (page - 1) * limit + 1 : 0;
    const to = count > 0 ? from + count - 1 : 0;
    const summary = count > 0
      ? t("pagination.showing", { from: formatNumber(from), to: formatNumber(to) })
      : t("pagination.showingEmpty");
    const sizes = [20, 50, 100];
    return (
      `<div class="table-pagination" data-pg-id="${id}">` +
      `<span class="pagination-summary">${escapeHtml(summary)}</span>` +
      '<div class="pagination-controls">' +
      `<select class="shadcn-select pagination-size" data-pg-size="${id}" aria-label="${escapeHtml(t("pagination.pageSizeLabel"))}" ${loading ? "disabled" : ""}>` +
      sizes.map((n) => `<option value="${n}" ${n === limit ? "selected" : ""}>${escapeHtml(t("pagination.perPage", { n }))}</option>`).join("") +
      "</select>" +
      `<button type="button" class="shadcn-btn-outline btn-xs" data-pg-prev="${id}" ${page <= 1 || loading ? "disabled" : ""}>${escapeHtml(t("pagination.prev"))}</button>` +
      `<span class="pagination-page">${escapeHtml(t("pagination.page", { page: formatNumber(page) }))}</span>` +
      `<button type="button" class="shadcn-btn-outline btn-xs" data-pg-next="${id}" ${!hasMore || loading ? "disabled" : ""}>${escapeHtml(t("pagination.next"))}</button>` +
      "</div></div>"
    );
  }

  function bindPagination(root, id, handlers) {
    const scope = root || document;
    const prev = scope.querySelector(`[data-pg-prev="${id}"]`);
    if (prev && handlers.onPrev) prev.addEventListener("click", handlers.onPrev);
    const next = scope.querySelector(`[data-pg-next="${id}"]`);
    if (next && handlers.onNext) next.addEventListener("click", handlers.onNext);
    const size = scope.querySelector(`[data-pg-size="${id}"]`);
    if (size && handlers.onLimitChange) {
      size.addEventListener("change", (e) => handlers.onLimitChange(Number(e.target.value) || 20));
    }
  }

  function renderSkeleton(heightClass) {
    return `<div class="skeleton-block ${escapeHtml(heightClass || "skeleton-h-table")}" aria-hidden="true"></div>`;
  }

  function taskStatusLabel(status) {
    if (status === 0 || status === "0") return "Pending";
    if (status === 1 || status === "1") return "Running";
    if (status === 2 || status === "2") return "Completed";
    if (status === 3 || status === "3") return "Cancelled";
    if (status === 4 || status === "4") return "Failed";
    return String(status || "Unknown");
  }

  function taskSourceLabel(source) {
    const v = String(source ?? "").trim().toLowerCase();
    if (v === "1" || v === "api") return t("source.api");
    if (v === "2" || v === "web") return t("source.web");
    if (v === "3" || v === "system") return t("source.system");
    return v || "—";
  }

  function taskSourceBadge(source) {
    return `<span class="badge badge-outline">${escapeHtml(taskSourceLabel(source))}</span>`;
  }

  // Exception-only status display: normal states render as plain muted text,
  // live/transient states show a quiet dot, roles use outline tags, and
  // exceptions/warnings use tinted badges.
  function statusBadge(status) {
    const label = typeof status === "number" || /^[0-4]$/.test(String(status))
      ? taskStatusLabel(status)
      : String(status || "—");
    if (label === "—") return '<span class="status-plain">—</span>';
    const key = label.toLowerCase();
    const displayLabel = I18n.translateStatus(key, label);

    if (["completed", "active", "ok", "delivered", "displayed", "clicked", "configured", "healthy", "default", "accepted", "dispatched"].includes(key)) {
      return `<span class="status-plain">${escapeHtml(displayLabel)}</span>`;
    }
    if (key === "online") {
      return `<span class="status-inline"><span class="status-dot"></span>${escapeHtml(displayLabel)}</span>`;
    }
    if (["pending", "running", "scheduled", "draining"].includes(key)) {
      return `<span class="status-inline"><span class="status-dot status-dot-info"></span>${escapeHtml(displayLabel)}</span>`;
    }
    if (["owner", "operator", "viewer"].includes(key)) {
      return `<span class="badge badge-outline">${escapeHtml(displayLabel)}</span>`;
    }
    if (key === "warning") {
      return `<span class="badge badge-amber">${escapeHtml(displayLabel)}</span>`;
    }
    if (["failed", "error", "cancelled", "canceled", "suspended", "disabled", "revoked", "unregistered", "disconnected"].includes(key)) {
      return `<span class="badge badge-red">${escapeHtml(displayLabel)}</span>`;
    }
    return `<span class="status-plain">${escapeHtml(displayLabel)}</span>`;
  }

  function prepCanvas(canvas) {
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    const w = Math.max(240, Math.round(rect.width || canvas.parentElement?.clientWidth || 500));
    const h = Math.max(180, Math.round(rect.height || 240));
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = w * dpr;
    canvas.height = h * dpr;
    const ctx = canvas.getContext("2d");
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    return { ctx, w, h };
  }

  function ensureChartTooltip(canvas) {
    const wrap = canvas.parentElement;
    if (!wrap) return null;
    let tip = wrap.querySelector(".chart-tooltip");
    if (!tip) {
      tip = document.createElement("div");
      tip.className = "chart-tooltip hidden";
      wrap.appendChild(tip);
    }
    return tip;
  }

  function observeCanvasResize(canvas, redraw) {
    if (typeof ResizeObserver === "undefined" || !canvas || !canvas.parentElement) return;
    if (chartResizeObs) {
      chartResizeObs.disconnect();
    }
    let timer = null;
    chartResizeObs = new ResizeObserver(() => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        if (document.contains(canvas)) redraw();
      }, 100);
    });
    chartResizeObs.observe(canvas.parentElement);
  }

  function drawLineAreaChart(canvas, opts) {
    const render = () => {
      const ready = prepCanvas(canvas);
      if (!ready) return;
      const { ctx, w, h } = ready;
      const isDark = opts.isDark !== false;
      const labels = opts.labels || [];
      const datasets = opts.datasets || [];
      const pad = { top: 28, right: 16, bottom: 28, left: 48 };
      const cw = Math.max(40, w - pad.left - pad.right);
      const ch = Math.max(40, h - pad.top - pad.bottom);

      let maxVal = 0;
      datasets.forEach((ds) => (ds.data || []).forEach((v) => { if (v > maxVal) maxVal = v; }));
      const empty = maxVal === 0;
      maxVal = maxVal <= 5 ? 5 : Math.ceil(maxVal * 1.15);

      const gridColor = isDark ? "rgba(63,63,70,0.4)" : "rgba(228,228,231,0.9)";
      const textColor = isDark ? "#a1a1aa" : "#5f5f6a";
      ctx.font = '11px ui-sans-serif, system-ui, -apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif';
      ctx.textBaseline = "middle";

      // Legend
      let lx = w - pad.right;
      for (let i = datasets.length - 1; i >= 0; i--) {
        const ds = datasets[i];
        const tw = ctx.measureText(ds.label || "").width;
        lx -= tw;
        ctx.fillStyle = textColor;
        ctx.textAlign = "left";
        ctx.fillText(ds.label || "", lx, 11);
        lx -= 14;
        ctx.fillStyle = ds.color || (isDark ? "#f4f4f5" : "#18181b");
        ctx.fillRect(lx, 7, 10, 8);
        lx -= 14;
      }

      // Y gridlines
      const ticks = 4;
      for (let i = 0; i <= ticks; i++) {
        const y = pad.top + ch - (ch * i) / ticks;
        const val = (maxVal * i) / ticks;
        ctx.strokeStyle = gridColor;
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.moveTo(pad.left, y);
        ctx.lineTo(w - pad.right, y);
        ctx.stroke();
        ctx.fillStyle = textColor;
        ctx.textAlign = "right";
        ctx.fillText(formatCompact(val), pad.left - 8, y);
      }

      if (empty) {
        ctx.fillStyle = textColor;
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        ctx.fillText(t("chart.empty"), pad.left + cw / 2, pad.top + ch / 2);
      }

      // X labels
      const step = labels.length > 1 ? cw / (labels.length - 1) : 0;
      ctx.textAlign = "center";
      ctx.textBaseline = "top";
      labels.forEach((lbl, i) => {
        const x = labels.length > 1 ? pad.left + i * step : pad.left + cw / 2;
        ctx.fillStyle = textColor;
        ctx.fillText(String(lbl), x, h - pad.bottom + 8);
      });

      // Series
      datasets.forEach((ds) => {
        const pts = (ds.data || []).map((v, i) => ({
          x: labels.length > 1 ? pad.left + i * step : pad.left + cw / 2,
          y: pad.top + ch - (Math.max(0, v) / maxVal) * ch,
        }));
        if (!pts.length) return;
        ctx.beginPath();
        pts.forEach((p, i) => {
          if (i === 0) ctx.moveTo(p.x, p.y);
          else {
            const prev = pts[i - 1];
            const cx = (prev.x + p.x) / 2;
            ctx.bezierCurveTo(cx, prev.y, cx, p.y, p.x, p.y);
          }
        });
        ctx.strokeStyle = ds.color || (isDark ? "#f4f4f5" : "#18181b");
        ctx.lineWidth = 2;
        ctx.stroke();

        pts.forEach((p) => {
          ctx.beginPath();
          ctx.arc(p.x, p.y, 3, 0, Math.PI * 2);
          ctx.fillStyle = ds.color || (isDark ? "#f4f4f5" : "#18181b");
          ctx.fill();
        });
      });

      // Accessible summary
      const summary = labels.map((lbl, i) =>
        `${lbl}: ${datasets.map((ds) => `${ds.label} ${formatNumber((ds.data || [])[i] || 0)}`).join(", ")}`
      ).join("; ");
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", summary || t("chart.empty"));

      // Hover tooltip
      const tip = ensureChartTooltip(canvas);
      canvas.onmousemove = (e) => {
        if (!tip || !labels.length) return;
        const rect = canvas.getBoundingClientRect();
        const mx = e.clientX - rect.left;
        let closest = 0;
        let best = Infinity;
        labels.forEach((_, i) => {
          const x = labels.length > 1 ? pad.left + i * step : pad.left + cw / 2;
          const d = Math.abs(mx - x);
          if (d < best) { best = d; closest = i; }
        });
        const px = labels.length > 1 ? pad.left + closest * step : pad.left + cw / 2;
        const clampedX = Math.max(52, Math.min(w - 52, px));
        const lines = datasets.map((ds) => `${escapeHtml(ds.label || "")}: ${formatNumber((ds.data || [])[closest] || 0)}`).join(" · ");
        tip.innerHTML = `<div class="chart-tooltip-label">${escapeHtml(labels[closest])}</div><div class="chart-tooltip-value">${lines}</div>`;
        tip.style.left = `${clampedX}px`;
        tip.style.top = `${pad.top + 16}px`;
        tip.classList.remove("hidden");
      };
      canvas.onmouseleave = () => { if (tip) tip.classList.add("hidden"); };
    };

    render();
    observeCanvasResize(canvas, render);
  }

  function drawBarChart(canvas, opts) {
    const render = () => {
      const ready = prepCanvas(canvas);
      if (!ready) return;
      const { ctx, w, h } = ready;
      const isDark = opts.isDark !== false;
      const labels = opts.labels || [];
      const values = opts.values || [];
      const colors = opts.colors || [];
      const pad = { top: 20, right: 16, bottom: 30, left: 48 };
      const cw = Math.max(40, w - pad.left - pad.right);
      const ch = Math.max(40, h - pad.top - pad.bottom);

      let maxVal = 0;
      values.forEach((v) => { if (v > maxVal) maxVal = v; });
      const empty = maxVal === 0;
      maxVal = maxVal <= 5 ? 5 : Math.ceil(maxVal * 1.15);

      const gridColor = isDark ? "rgba(63,63,70,0.4)" : "rgba(228,228,231,0.9)";
      const textColor = isDark ? "#a1a1aa" : "#5f5f6a";
      const defaultBar = isDark ? "#e4e4e7" : "#18181b";
      ctx.font = '11px ui-sans-serif, system-ui, -apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif';

      for (let i = 0; i <= 4; i++) {
        const y = pad.top + ch - (ch * i) / 4;
        const val = (maxVal * i) / 4;
        ctx.strokeStyle = gridColor;
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.moveTo(pad.left, y);
        ctx.lineTo(w - pad.right, y);
        ctx.stroke();
        ctx.fillStyle = textColor;
        ctx.textAlign = "right";
        ctx.textBaseline = "middle";
        ctx.fillText(formatCompact(val), pad.left - 8, y);
      }

      if (empty) {
        ctx.fillStyle = textColor;
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        ctx.fillText(t("chart.empty"), pad.left + cw / 2, pad.top + ch / 2);
      }

      const slot = labels.length ? cw / labels.length : cw;
      const barW = Math.min(48, Math.max(12, slot * 0.56));
      const bars = [];
      labels.forEach((lbl, i) => {
        const v = Math.max(0, Number(values[i] || 0));
        const bh = (v / maxVal) * ch;
        const x = pad.left + i * slot + (slot - barW) / 2;
        const y = pad.top + ch - bh;
        bars.push({ lbl, v, x, y, w: barW, h: bh, cx: x + barW / 2 });
        ctx.fillStyle = colors[i] || defaultBar;
        const r = Math.min(4, bh / 2, barW / 2);
        ctx.beginPath();
        if (bh > 0) {
          ctx.moveTo(x, pad.top + ch);
          ctx.lineTo(x, y + r);
          ctx.quadraticCurveTo(x, y, x + r, y);
          ctx.lineTo(x + barW - r, y);
          ctx.quadraticCurveTo(x + barW, y, x + barW, y + r);
          ctx.lineTo(x + barW, pad.top + ch);
          ctx.closePath();
          ctx.fill();
        }
        ctx.fillStyle = textColor;
        ctx.textAlign = "center";
        ctx.textBaseline = "top";
        ctx.fillText(String(lbl), x + barW / 2, h - pad.bottom + 8);
        if (v > 0 && bh > 14) {
          ctx.fillStyle = isDark ? "#f4f4f5" : "#09090b";
          ctx.textBaseline = "bottom";
          ctx.fillText(formatCompact(v), x + barW / 2, y - 4);
        }
      });

      const summary = labels.map((lbl, i) => `${lbl}: ${formatNumber(values[i] || 0)}`).join(", ");
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", summary || t("chart.empty"));

      const tip = ensureChartTooltip(canvas);
      canvas.onmousemove = (e) => {
        if (!tip || !bars.length) return;
        const rect = canvas.getBoundingClientRect();
        const mx = e.clientX - rect.left;
        const idx = Math.floor((mx - pad.left) / slot);
        if (idx < 0 || idx >= bars.length) {
          tip.classList.add("hidden");
          return;
        }
        const b = bars[idx];
        const clampedX = Math.max(48, Math.min(w - 48, b.cx));
        const clampedY = Math.max(36, b.y);
        tip.innerHTML = `<div class="chart-tooltip-label">${escapeHtml(b.lbl)}</div><div class="chart-tooltip-value">${escapeHtml(formatNumber(b.v))}</div>`;
        tip.style.left = `${clampedX}px`;
        tip.style.top = `${clampedY}px`;
        tip.classList.remove("hidden");
      };
      canvas.onmouseleave = () => { if (tip) tip.classList.add("hidden"); };
    };

    render();
    observeCanvasResize(canvas, render);
  }

  function renderDevicePreview(opts) {
    const p = opts.platform || "ios";
    const exp = opts.expanded !== false;
    const cardCls = p === "web" ? "preview-card preview-card-web" : p === "android" ? "preview-card preview-card-android" : "preview-card";
    const showImg = exp && opts.includeImage && opts.imageUrl;
    const imgSrc = !opts.imageUrl || opts.imageUrl === SAMPLE_BANNER_SVG ? getSampleBannerSvg() : opts.imageUrl;
    return (
      '<div class="shadcn-card">' +
      '<div class="preview-header">' +
      `<span class="text-sm font-medium">${escapeHtml(t("preview.title"))}</span>` +
      '<div class="row">' +
      '<div class="shadcn-tabs-list" role="tablist">' +
      `<button type="button" role="tab" aria-selected="${p === "ios"}" class="shadcn-tab" data-preview-plat="ios" data-active="${p === "ios"}">iOS</button>` +
      `<button type="button" role="tab" aria-selected="${p === "android"}" class="shadcn-tab" data-preview-plat="android" data-active="${p === "android"}">Android</button>` +
      `<button type="button" role="tab" aria-selected="${p === "web"}" class="shadcn-tab" data-preview-plat="web" data-active="${p === "web"}">Web</button>` +
      "</div>" +
      `<button type="button" id="btn-toggle-expand" class="shadcn-btn-outline btn-xs">${escapeHtml(exp ? t("preview.expanded") : t("preview.compact"))}</button>` +
      "</div></div>" +
      '<div class="preview-stage">' +
      (opts.dataOnly
        ? `<div class="preview-silent">${escapeHtml(t("preview.silent"))}</div>`
        : `<div class="${cardCls}">` +
          '<div class="row">' +
          '<div class="preview-icon-wrap">' +
          icon("bell", "ui-icon-sm") +
          (p === "ios" && Number(opts.badge) > 0 ? `<span class="preview-badge-pill">${escapeHtml(opts.badge)}</span>` : "") +
          "</div>" +
          '<div class="flex-1 min-w-0">' +
          '<div class="row-between">' +
          `<span class="text-xs font-semibold truncate">${escapeHtml(opts.title || t("preview.defaultTitle"))}</span>` +
          `<span class="text-10 text-muted whitespace-nowrap">${escapeHtml(t("preview.now"))}</span>` +
          "</div>" +
          (p === "ios" && opts.subtitle ? `<div class="text-11 font-medium truncate">${escapeHtml(opts.subtitle)}</div>` : "") +
          `<p class="preview-body ${exp ? "" : "line-clamp-1"}">${escapeHtml(opts.body || t("preview.defaultBody"))}</p>` +
          (opts.deepLink && exp ? `<div class="text-10 mono text-muted truncate mt-1">${escapeHtml(opts.deepLink)}</div>` : "") +
          "</div></div>" +
          (showImg ? `<img src="${escapeHtml(imgSrc)}" alt="${escapeHtml(t("preview.imageAlt"))}" class="preview-banner" />` : "") +
          "</div>") +
      "</div></div>"
    );
  }

  function renderNavButtons(items, activeView) {
    return items.map((item) => {
      const active = activeView === item.id || (item.match && item.match.includes(activeView));
      const badgeVal = typeof item.badge === "function" ? item.badge() : item.badge;
      const badgeCls = item.badgeOk ? "nav-badge nav-badge-ok" : "nav-badge";
      return (
        `<button type="button" class="nav-item" data-nav="${escapeHtml(item.id)}" data-active="${active}" ${active ? 'aria-current="page"' : ""}>` +
        `<span class="nav-item-label">${icon(item.icon)}<span>${escapeHtml(item.label)}</span></span>` +
        (badgeVal ? `<span class="${badgeCls}">${escapeHtml(badgeVal)}</span>` : "") +
        "</button>"
      );
    }).join("");
  }

  function renderShell(cfg) {
    const themeLabel = getTheme() === "dark" ? t("shell.themeDark") : t("shell.themeLight");
    const langLabel = t("shell.langShort");
    const navHtml = renderNavButtons(cfg.navItems || [], cfg.activeView);
    const brandIcon = icon(cfg.brandIcon || "bell");
    const statusDotCls = cfg.statusTone === "err" ? "status-dot status-dot-err" : cfg.statusTone === "warn" ? "status-dot status-dot-warn" : "status-dot";

    const crumbs = cfg.breadcrumb || [];
    const breadcrumbHtml = crumbs.length >= 3
      ? crumbs.map((part, i, arr) => {
          const cls = i < arr.length - 1 ? "text-muted" : "";
          return `<span class="${cls}">${escapeHtml(part)}</span>${i < arr.length - 1 ? '<span class="breadcrumb-sep">/</span>' : ""}`;
        }).join("")
      : (crumbs.length ? `<span>${escapeHtml(crumbs[crumbs.length - 1])}</span>` : "");

    const actionButtons = (showTest, showNew) => {
      let out = "";
      if (cfg.showTest === true && showTest) {
        out += `<button type="button" class="shadcn-btn-outline btn-xs" data-shell-action="test">${icon("terminal", "ui-icon-xs")}${escapeHtml(t("common.test"))}</button>`;
      }
      if (cfg.showNew === true && showNew) {
        out += `<button type="button" class="shadcn-btn-primary btn-xs" data-shell-action="new">${icon("plus", "ui-icon-xs")}${escapeHtml(cfg.newLabel || t("common.new"))}</button>`;
      }
      return out;
    };

    const footerActions =
      `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-shell-action="lang">` +
      `<span class="row">${icon("globe", "ui-icon-xs")}${escapeHtml(t("shell.language"))}</span>` +
      `<span class="lang-label text-muted">${escapeHtml(langLabel)}</span>` +
      "</button>" +
      `<button type="button" class="shadcn-btn-ghost btn-justify-between btn-xs" data-shell-action="theme">` +
      `<span class="row">${icon("sun-moon", "ui-icon-xs")}${escapeHtml(t("shell.appearance"))}</span>` +
      `<span class="theme-label text-muted">${escapeHtml(themeLabel)}</span>` +
      "</button>" +
      (cfg.footerHtml || "");

    return (
      '<div class="app-shell">' +
      `<a href="#view-root" class="skip-link">${escapeHtml(t("shell.skipToContent"))}</a>` +
      '<header class="mobile-topbar">' +
      '<div class="mobile-brand">' +
      `<button type="button" class="shadcn-btn-ghost btn-icon" data-shell-action="menu-open" aria-label="${escapeHtml(t("shell.openMenu"))}">${icon("menu")}</button>` +
      `<div class="brand-mark brand-mark-sm">${brandIcon}</div>` +
      `<span class="brand-title truncate">${escapeHtml(cfg.brandTitle || "NeoPush")}</span>` +
      "</div>" +
      `<div class="mobile-actions">${actionButtons(true, true)}</div>` +
      "</header>" +
      '<div id="mobile-nav-drawer" class="drawer-backdrop hidden" role="dialog" aria-modal="true">' +
      '<div class="drawer-panel">' +
      '<div class="drawer-head">' +
      `<div class="row"><div class="brand-mark">${brandIcon}</div><div><div class="brand-title">${escapeHtml(cfg.brandTitle || "NeoPush")}</div><div class="brand-sub">${escapeHtml(cfg.brandSubtitle || "")}</div></div></div>` +
      `<button type="button" class="shadcn-btn-ghost btn-icon" data-shell-action="menu-close" aria-label="${escapeHtml(t("shell.closeMenu"))}">${icon("x")}</button>` +
      "</div>" +
      (cfg.sidebarTopHtml ? `<div class="stack-sm">${cfg.sidebarTopHtml}</div>` : "") +
      `<nav class="sidebar-nav" aria-label="Main navigation">${navHtml}</nav>` +
      `<div class="sidebar-footer">${footerActions}</div>` +
      "</div></div>" +
      '<aside class="sidebar">' +
      `<div class="sidebar-head"><div class="brand-mark">${brandIcon}</div><div class="min-w-0"><div class="brand-title truncate">${escapeHtml(cfg.brandTitle || "NeoPush")}</div><div class="brand-sub truncate">${escapeHtml(cfg.brandSubtitle || "")}</div></div></div>` +
      (cfg.sidebarTopHtml ? `<div class="sidebar-selectors">${cfg.sidebarTopHtml}</div>` : "") +
      `<nav class="sidebar-nav" aria-label="Main navigation">${navHtml}</nav>` +
      `<div class="sidebar-footer">${footerActions}</div>` +
      "</aside>" +
      '<div class="main-area">' +
      '<div class="desktop-topbar">' +
      `<div class="breadcrumb">${breadcrumbHtml}</div>` +
      '<div class="topbar-right">' +
      (cfg.statusText ? `<span id="shell-status-pill" class="status-pill"><span id="shell-status-dot" class="${statusDotCls}"></span><span id="shell-status-text">${escapeHtml(cfg.statusText)}</span></span>` : "") +
      actionButtons(true, true) +
      "</div></div>" +
      '<main class="content-container"><div id="view-root" tabindex="-1"></div></main>' +
      "</div></div>"
    );
  }

  function bindShellEvents(handlers) {
    document.querySelectorAll("[data-nav]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const drawer = document.getElementById("mobile-nav-drawer");
        if (drawer) drawer.classList.add("hidden");
        if (handlers.onNav) handlers.onNav(btn.getAttribute("data-nav"));
      });
    });
    document.querySelectorAll('[data-shell-action="lang"]').forEach((btn) => {
      btn.addEventListener("click", () => toggleLang());
    });
    document.querySelectorAll('[data-shell-action="theme"]').forEach((btn) => {
      btn.addEventListener("click", () => toggleTheme());
    });
    document.querySelectorAll('[data-shell-action="menu-open"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        const d = document.getElementById("mobile-nav-drawer");
        if (d) {
          lastDrawerTrigger = btn;
          d.classList.remove("hidden");
          const closeB = d.querySelector('[data-shell-action="menu-close"]');
          if (closeB) closeB.focus();
        }
      });
    });
    document.querySelectorAll('[data-shell-action="menu-close"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        const d = document.getElementById("mobile-nav-drawer");
        if (d) d.classList.add("hidden");
        if (lastDrawerTrigger && typeof lastDrawerTrigger.focus === "function" && document.contains(lastDrawerTrigger)) {
          lastDrawerTrigger.focus();
        }
        lastDrawerTrigger = null;
      });
    });
    const drawer = document.getElementById("mobile-nav-drawer");
    if (drawer) {
      drawer.addEventListener("click", (e) => {
        if (e.target === drawer) {
          drawer.classList.add("hidden");
          if (lastDrawerTrigger && typeof lastDrawerTrigger.focus === "function" && document.contains(lastDrawerTrigger)) {
            lastDrawerTrigger.focus();
          }
          lastDrawerTrigger = null;
        }
      });
    }
    document.querySelectorAll('[data-shell-action="test"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        if (handlers.onTest) handlers.onTest();
      });
    });
    document.querySelectorAll('[data-shell-action="new"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        if (handlers.onNew) handlers.onNew();
      });
    });
  }

  window.NeoUI = {
    SAMPLE_BANNER_SVG,
    getSampleBannerSvg,
    t,
    th,
    getLang,
    setLang,
    initLang,
    toggleLang,
    icon,
    escapeHtml,
    formatNumber,
    formatCompact,
    formatTime,
    parseJSONSafe,
    getTheme,
    initTheme,
    toggleTheme,
    readViewFromUrl,
    syncViewToUrl,
    toast,
    copyText,
    openModal,
    closeModal,
    confirm,
    setButtonLoading,
    validateField,
    bindTabKeyboard,
    bindClickableRows,
    renderEmptyState,
    renderErrorBanner,
    renderSkeleton,
    debounce,
    createPageState,
    resetPageState,
    renderPagination,
    bindPagination,
    taskStatusLabel,
    taskSourceLabel,
    taskSourceBadge,
    statusBadge,
    drawLineAreaChart,
    drawBarChart,
    renderDevicePreview,
    renderShell,
    bindShellEvents,
  };
})();
