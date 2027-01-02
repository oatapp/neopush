(function () {
  "use strict";

  const ICONS = {
    bell: '<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>',
    shield: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10"/>',
    menu: '<line x1="4" x2="20" y1="6" y2="6"/><line x1="4" x2="20" y1="12" y2="12"/><line x1="4" x2="20" y1="18" y2="18"/>',
    x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    plus: '<path d="M5 12h14"/><path d="M12 5v14"/>',
    terminal: '<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>',
    sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>',
    moon: '<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>',
    "sun-moon": '<path d="M12 8a2.83 2.83 0 0 0 4 4 4 4 0 1 1-4-4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.9 4.9 1.4 1.4"/><path d="m17.7 17.7 1.4 1.4"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.3 17.7-1.4 1.4"/><path d="m19.1 4.9-1.4 1.4"/>',
    search: '<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>',
    "rotate-ccw": '<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/>',
    "layout-grid": '<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>',
    megaphone: '<path d="m3 11 18-5v12L3 14v-3z"/><path d="M11.6 16.8a3 3 0 1 1-5.8-1.6"/>',
    users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
    smartphone: '<rect width="14" height="20" x="5" y="2" rx="2" ry="2"/><path d="M12 18h.01"/>',
    "layout-template": '<rect width="18" height="7" x="3" y="3" rx="1"/><rect width="9" height="7" x="3" y="14" rx="1"/><rect width="5" height="7" x="16" y="14" rx="1"/>',
    receipt: '<path d="M4 2v20l2-1 2 1 2-1 2 1 2-1 2 1 2-1 2 1V2l-2 1-2-1-2 1-2-1-2 1-2-1-2 1Z"/><path d="M14 8H8"/><path d="M16 12H8"/><path d="M13 16H8"/>',
    settings: '<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>',
    "chevron-up": '<path d="m18 15-6-6-6 6"/>',
    "chevron-down": '<path d="m6 9 6 6 6-6"/>',
    "chevron-right": '<path d="m9 18 6-6-6-6"/>',
    copy: '<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
    "trash-2": '<path d="M3 6h18"/><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/><line x1="10" x2="10" y1="11" y2="17"/><line x1="14" x2="14" y1="11" y2="17"/>',
    "refresh-cw": '<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>',
    activity: '<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>',
    key: '<circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/>',
    "file-text": '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>',
    "external-link": '<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>',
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

  function initials(str) {
    const s = String(str || "").trim();
    if (!s) return "NP";
    const parts = s.split(/[\s@._-]+/).filter(Boolean);
    if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase();
    return s.slice(0, 2).toUpperCase();
  }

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
  let lastOverlayTrigger = null;
  let lastDrawerTrigger = null;
  let shellRootEl = null;
  let shellNavItems = [];
  const chartObservers = new WeakMap();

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

  function cssVar(name, fallback) {
    try {
      const val = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
      return val || fallback;
    } catch (_) {
      return fallback;
    }
  }

  function getTheme() {
    return document.documentElement.classList.contains("dark") ? "dark" : "light";
  }

  function syncThemeDom() {
    const isDark = getTheme() === "dark";
    document.querySelectorAll(".theme-label").forEach((el) => {
      el.textContent = isDark ? t("shell.themeDark") : t("shell.themeLight");
    });
    document.querySelectorAll("[data-theme-icon]").forEach((el) => {
      el.innerHTML = icon(isDark ? "sun" : "moon", "ui-icon-sm");
    });
  }

  function applyTheme(theme) {
    const isDark = theme !== "light";
    document.documentElement.classList.toggle("dark", isDark);
    try {
      localStorage.setItem("neopush-theme", isDark ? "dark" : "light");
    } catch (_) {}
    syncThemeDom();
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

  // Toasts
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
      (action ? `<button type="button" class="btn btn-outline btn-sm toast-action">${escapeHtml(action.label)}</button>` : "") +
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

  // Unified Overlay Manager (Modal & Right-Hand Slide-Over Sheet — strictly 1 layer max)
  function getFocusable(container) {
    return [...container.querySelectorAll(
      'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    )].filter((el) => el.offsetParent !== null);
  }

  function ensureOverlayRoot() {
    let root = document.getElementById("modal-root");
    if (!root) {
      root = document.createElement("div");
      root.id = "modal-root";
      root.className = "overlay-backdrop hidden";
      document.body.appendChild(root);
    }
    return root;
  }

  function closeOverlay() {
    const root = document.getElementById("modal-root");
    if (!root || root.classList.contains("hidden")) return;
    root.classList.add("hidden");
    root.classList.remove("sheet-backdrop");
    root.innerHTML = "";
    const trigger = lastOverlayTrigger;
    lastOverlayTrigger = null;
    if (trigger && typeof trigger.focus === "function" && document.contains(trigger)) {
      trigger.focus();
    }
  }

  function openModal(opts) {
    const root = ensureOverlayRoot();
    if (root.classList.contains("hidden")) {
      lastOverlayTrigger = document.activeElement;
    }
    root.className = "overlay-backdrop";
    const dialogCls = opts.wide ? "modal-dialog modal-dialog-wide" : "modal-dialog";
    root.innerHTML =
      `<div class="${dialogCls}" role="dialog" aria-modal="true" aria-labelledby="overlay-title-heading">` +
      `<div class="modal-head"><h2 id="overlay-title-heading" class="modal-title">${escapeHtml(opts.title || "")}</h2>` +
      `<button type="button" id="overlay-close-x" class="btn btn-ghost btn-icon-sm" aria-label="${escapeHtml(t("common.close"))}">${icon("x", "ui-icon-sm")}</button></div>` +
      `<div class="modal-body">${opts.bodyHtml || ""}</div>` +
      (opts.footerHtml ? `<div class="modal-foot">${opts.footerHtml}</div>` : "") +
      "</div>";
    const closeBtn = document.getElementById("overlay-close-x");
    if (closeBtn) closeBtn.addEventListener("click", closeOverlay);
    root.onclick = (e) => {
      if (e.target === root) closeOverlay();
    };
    if (opts.onMount) opts.onMount(root);

    const dialog = root.querySelector('[role="dialog"]');
    if (dialog) {
      const target = dialog.querySelector(".modal-body input:not([disabled]), .modal-body select:not([disabled]), .modal-body textarea:not([disabled])")
        || dialog.querySelector(".modal-foot button:not([disabled])")
        || closeBtn;
      if (target && typeof target.focus === "function") target.focus();
    }
  }

  function openSheet(opts) {
    const root = ensureOverlayRoot();
    if (root.classList.contains("hidden")) {
      lastOverlayTrigger = document.activeElement;
    }
    root.className = "overlay-backdrop sheet-backdrop";
    root.innerHTML =
      '<div class="sheet-panel" role="dialog" aria-modal="true" aria-labelledby="overlay-title-heading">' +
      `<div class="sheet-head"><h2 id="overlay-title-heading" class="sheet-title">${escapeHtml(opts.title || "")}</h2>` +
      `<button type="button" id="overlay-close-x" class="btn btn-ghost btn-icon-sm" aria-label="${escapeHtml(t("common.close"))}">${icon("x", "ui-icon-sm")}</button></div>` +
      `<div class="sheet-body">${opts.bodyHtml || ""}</div>` +
      (opts.footerHtml ? `<div class="sheet-foot">${opts.footerHtml}</div>` : "") +
      "</div>";
    const closeBtn = document.getElementById("overlay-close-x");
    if (closeBtn) closeBtn.addEventListener("click", closeOverlay);
    root.onclick = (e) => {
      if (e.target === root) closeOverlay();
    };
    if (opts.onMount) opts.onMount(root);

    const panel = root.querySelector('[role="dialog"]');
    if (panel) {
      const target = closeBtn || panel.querySelector("button:not([disabled])");
      if (target && typeof target.focus === "function") target.focus();
    }
  }

  function confirm(opts) {
    const confirmCls = opts.danger ? "btn btn-destructive btn-sm" : "btn btn-primary btn-sm";
    openModal({
      title: opts.title || t("common.confirm"),
      bodyHtml: opts.description ? `<p class="text-sm text-muted">${escapeHtml(opts.description)}</p>` : "",
      footerHtml:
        `<button type="button" id="confirm-cancel" class="btn btn-outline btn-sm">${escapeHtml(t("common.cancel"))}</button>` +
        `<button type="button" id="confirm-ok" class="${confirmCls}"><span class="btn-label">${escapeHtml(opts.confirmLabel || t("common.confirm"))}</span></button>`,
      onMount: () => {
        const cancelBtn = document.getElementById("confirm-cancel");
        const okBtn = document.getElementById("confirm-ok");
        cancelBtn.addEventListener("click", closeOverlay);
        okBtn.addEventListener("click", async () => {
          if (typeof opts.onConfirm !== "function") {
            closeOverlay();
            return;
          }
          setButtonLoading(okBtn, true);
          try {
            await opts.onConfirm();
            closeOverlay();
          } catch (_) {
            setButtonLoading(okBtn, false);
          }
        });
      },
    });
  }

  document.addEventListener("keydown", (e) => {
    const modalRoot = document.getElementById("modal-root");
    const overlayOpen = modalRoot && !modalRoot.classList.contains("hidden");
    if (overlayOpen) {
      if (e.key === "Escape") {
        e.preventDefault();
        closeOverlay();
        return;
      }
      if (e.key === "Tab") {
        const dialog = modalRoot.querySelector('[role="dialog"]');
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

  // Buttons, Validation, Tabs & Clickable Rows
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

  function debounce(fn, delayMs) {
    let timer = null;
    return function (...args) {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => fn.apply(this, args), delayMs || 250);
    };
  }

  // Delayed Skeleton View Loader (180ms delay, 300ms min display)
  function createViewLoader(onSkeletonChange) {
    let timer = null;
    let activeCount = 0;
    let showing = false;
    let shownAt = 0;
    return {
      isShowing: () => showing,
      async run(fn) {
        activeCount++;
        const myToken = activeCount;
        if (timer) clearTimeout(timer);
        timer = setTimeout(() => {
          if (activeCount === myToken && !showing) {
            showing = true;
            shownAt = Date.now();
            if (onSkeletonChange) onSkeletonChange(true);
          }
        }, 180);
        try {
          return await fn();
        } finally {
          if (activeCount === myToken) {
            if (timer) { clearTimeout(timer); timer = null; }
            const wait = showing ? Math.max(0, 300 - (Date.now() - shownAt)) : 0;
            if (wait > 0) {
              setTimeout(() => {
                if (activeCount === myToken) {
                  showing = false;
                  if (onSkeletonChange) onSkeletonChange(false);
                }
              }, wait);
            } else if (showing) {
              showing = false;
              if (onSkeletonChange) onSkeletonChange(false);
            }
          }
        }
      },
      reset() {
        activeCount++;
        if (timer) { clearTimeout(timer); timer = null; }
        showing = false;
      },
    };
  }

  // Shared UI Rendering Primitives
  function pageHeader(title, subtitleHtml, actionHtml) {
    return (
      '<div class="page-header">' +
      `<div class="min-w-0"><h1 class="page-title">${escapeHtml(title)}</h1>${subtitleHtml ? `<p class="page-subtitle">${subtitleHtml}</p>` : ""}</div>` +
      (actionHtml ? `<div class="page-actions">${actionHtml}</div>` : "") +
      "</div>"
    );
  }

  function searchBox(opts) {
    const cls = opts.wide ? "search-box search-box-wide" : "search-box";
    return (
      `<div class="${cls}">` +
      `<span class="search-icon">${icon("search", "ui-icon-sm")}</span>` +
      `<input id="${escapeHtml(opts.id)}" type="search" class="input ${opts.mono ? "mono" : ""}" aria-label="${escapeHtml(opts.placeholder || t("common.search"))}" value="${escapeHtml(opts.value || "")}" placeholder="${escapeHtml(opts.placeholder || t("common.search"))}" />` +
      "</div>"
    );
  }

  function renderKvList(rows, boxed) {
    const inner = rows
      .filter((r) => r && r.label !== undefined)
      .map((r) =>
        '<div class="kv-row-item">' +
        `<span class="kv-label">${escapeHtml(r.label)}</span>` +
        `<span class="kv-value ${r.mono ? "mono" : ""}">${r.html !== undefined ? r.html : escapeHtml(r.value ?? "—")}</span>` +
        "</div>"
      ).join("");
    return `<div class="${boxed ? "inset-box " : ""}kv-list">${inner}</div>`;
  }

  function renderEmptyState(opts) {
    const actionHtml = opts.actionLabel
      ? `<button type="button" ${opts.actionId ? `id="${escapeHtml(opts.actionId)}"` : ""} ${opts.actionAttr || ""} class="btn btn-outline btn-sm mt-2">${escapeHtml(opts.actionLabel)}</button>`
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
      (opts.retryId ? `<button type="button" id="${escapeHtml(opts.retryId)}" class="btn btn-outline btn-sm">${escapeHtml(t("common.retry"))}</button>` : "") +
      "</div>"
    );
  }

  function renderSkeleton(heightClass) {
    return `<div class="skeleton-block ${escapeHtml(heightClass || "skeleton-h-table")}" aria-hidden="true"></div>`;
  }

  // Keyset Pagination Helpers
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
      `<select class="select select-sm pagination-size" data-pg-size="${id}" aria-label="${escapeHtml(t("pagination.pageSizeLabel"))}" ${loading ? "disabled" : ""}>` +
      sizes.map((n) => `<option value="${n}" ${n === limit ? "selected" : ""}>${escapeHtml(t("pagination.perPage", { n }))}</option>`).join("") +
      "</select>" +
      `<button type="button" class="btn btn-outline btn-sm" data-pg-prev="${id}" ${page <= 1 || loading ? "disabled" : ""}>${escapeHtml(t("pagination.prev"))}</button>` +
      `<span class="pagination-page">${escapeHtml(t("pagination.page", { page: formatNumber(page) }))}</span>` +
      `<button type="button" class="btn btn-outline btn-sm" data-pg-next="${id}" ${!hasMore || loading ? "disabled" : ""}>${escapeHtml(t("pagination.next"))}</button>` +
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

  function bindPageControls(containerId, ps, loader) {
    const el = document.getElementById(containerId);
    if (!el) return;
    bindPagination(el, containerId.replace(/-pg$/, ""), {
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
        resetPageState(ps);
        loader(true);
      },
    });
  }

  // Exception-Only Status & Domain Formatters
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

  function taskSourceCell(source) {
    return `<span class="status-plain">${escapeHtml(taskSourceLabel(source))}</span>`;
  }

  function taskSourceBadge(source) {
    return taskSourceCell(source);
  }

  function renderTagsCell(tags, maxVisible) {
    const list = Array.isArray(tags) ? tags.filter(Boolean) : [];
    if (!list.length) return '<span class="text-muted">—</span>';
    const limit = maxVisible || 2;
    const shown = list.slice(0, limit);
    const rest = list.length - shown.length;
    return (
      '<div class="tags-cell">' +
      shown.map((tg) => `<span class="badge badge-outline">${escapeHtml(tg)}</span>`).join("") +
      (rest > 0 ? `<span class="tag-more">${escapeHtml(t("common.moreTags", { count: rest }))}</span>` : "") +
      "</div>"
    );
  }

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

  // Shared Device Environment & Inspection Sheets
  function formatDeviceEnv(d) {
    const os = [d.os_name, d.os_version].filter(Boolean).join(" ");
    const br = [d.browser_name, d.browser_version].filter(Boolean).join(" ");
    let primary = "—";
    if (os && br) primary = `${os} · ${d.browser_name}`;
    else if (os) primary = os;
    else if (d.device_model) primary = d.device_model;
    else if (br) primary = br;
    const parts = [];
    if (d.device_model && d.os_name) parts.push(d.device_model);
    if (d.app_version) parts.push(`v${d.app_version}`);
    if (d.sdk_version) parts.push(d.sdk_version);
    return { primary, sub: parts.join(" · ") };
  }

  function renderDeviceAnalyticsCard(stats, activeDimId, fallbackTotal) {
    const dims = [
      { id: "os", label: t("devices.dimOs"), key: "by_os" },
      { id: "browser", label: t("devices.dimBrowser"), key: "by_browser" },
      { id: "platform", label: t("devices.dimPlatform"), key: "by_platform" },
      { id: "vendor", label: t("devices.dimVendor"), key: "by_vendor" },
      { id: "app_version", label: t("devices.dimAppVersion"), key: "by_app_version" },
    ];
    const activeDim = dims.find((x) => x.id === activeDimId) || dims[0];
    const rows = stats && Array.isArray(stats[activeDim.key]) ? stats[activeDim.key].slice(0, 6) : [];
    const hasAnyData = stats && dims.some((d) => Array.isArray(stats[d.key]) && stats[d.key].length > 0);
    if (!hasAnyData) return "";

    const total = Number(stats?.total_active || fallbackTotal || 0);
    const maxCount = rows.reduce((m, r) => Math.max(m, Number(r.count || 0)), 0);

    return (
      '<div class="card card-pad mb-4">' +
      '<div class="card-head">' +
      `<div><h2 class="card-title">${escapeHtml(t("devices.envTitle"))}</h2><p class="card-sub">${escapeHtml(t("devices.envSub", { dim: activeDim.label }))}</p></div>` +
      '<div class="tabs" role="tablist">' +
      dims.map((d) =>
        `<button type="button" role="tab" aria-selected="${activeDim.id === d.id}" class="tab" data-dev-dim="${d.id}" data-active="${activeDim.id === d.id}">${escapeHtml(d.label)}</button>`
      ).join("") +
      "</div></div>" +
      (rows.length
        ? '<div class="env-breakdown-list">' +
          rows.map((r) => {
            const cnt = Number(r.count || 0);
            const pct = total > 0 ? (cnt / total) * 100 : 0;
            return (
              '<div class="env-bar-row">' +
              `<span class="env-bar-label" title="${escapeHtml(r.name)}">${escapeHtml(r.name)}</span>` +
              `<progress class="env-bar-progress" value="${cnt}" max="${maxCount || 1}"></progress>` +
              `<span class="env-bar-val">${formatNumber(cnt)} · ${pct.toFixed(1)}%</span>` +
              "</div>"
            );
          }).join("") +
          "</div>"
        : `<p class="text-xs text-muted">${escapeHtml(t("devices.envEmpty"))}</p>`) +
      "</div>"
    );
  }

  function openJsonSheet(title, objOrStr) {
    const j = typeof objOrStr === "string" ? objOrStr : JSON.stringify(objOrStr || {}, null, 2);
    openSheet({
      title,
      bodyHtml: `<pre class="code-block code-block-soft">${escapeHtml(j)}</pre>`,
      footerHtml:
        `<button type="button" id="sh-cp" class="btn btn-outline btn-sm">${icon("copy", "ui-icon-xs")}${escapeHtml(t("common.copyJson"))}</button>` +
        `<button type="button" id="sh-ok" class="btn btn-primary btn-sm">${escapeHtml(t("common.close"))}</button>`,
      onMount: () => {
        document.getElementById("sh-cp").addEventListener("click", () => copyText(j));
        document.getElementById("sh-ok").addEventListener("click", closeOverlay);
      },
    });
  }

  function openDeviceDetailsSheet(d) {
    if (!d) return;
    const os = [d.os_name, d.os_version].filter(Boolean).join(" ") || "—";
    const br = [d.browser_name, d.browser_version].filter(Boolean).join(" ") || "—";
    const meta = d.env_meta && Object.keys(d.env_meta).length ? JSON.stringify(d.env_meta, null, 2) : "";
    const tagList = Array.isArray(d.tags) && d.tags.length
      ? `<div class="tags-cell">${d.tags.map((tg) => `<span class="badge badge-outline">${escapeHtml(tg)}</span>`).join("")}</div>`
      : '<span class="text-muted">—</span>';

    openSheet({
      title: t("devices.detailTitle"),
      bodyHtml:
        renderKvList([
          { label: t("common.device"), value: d.device_id, mono: true },
          { label: t("common.user"), value: d.user_id || t("common.anonymous"), mono: true },
          { label: t("common.platform"), html: `${escapeHtml(d.platform)} · <span class="mono">${escapeHtml(d.vendor || t("common.none"))}</span>` },
          { label: t("common.status"), html: statusBadge(d.status === 1 ? "Active" : "Disabled") },
          { label: t("common.tags"), html: tagList },
          { label: t("devices.detailOs"), value: os },
          { label: t("devices.detailBrowser"), value: br },
          { label: t("devices.detailModel"), value: d.device_model || "—" },
          { label: t("devices.detailAppVer"), value: d.app_version || "—", mono: true },
          { label: t("devices.detailSdkVer"), value: d.sdk_version || "—", mono: true },
          { label: t("common.locale"), value: d.locale || "—", mono: true },
          { label: t("devices.detailTimezone"), value: d.timezone || "—", mono: true },
        ], true) +
        (d.user_agent
          ? `<div><div class="row-between mb-1"><span class="sheet-section-title">${escapeHtml(t("devices.detailUserAgent"))}</span><button type="button" id="sh-cp-ua" class="btn btn-ghost btn-sm">${icon("copy", "ui-icon-xs")}${escapeHtml(t("common.copy"))}</button></div><pre class="code-block code-block-soft">${escapeHtml(d.user_agent)}</pre></div>`
          : "") +
        (meta
          ? `<div><h3 class="sheet-section-title">${escapeHtml(t("devices.detailEnvMeta"))}</h3><pre class="code-block code-block-soft">${escapeHtml(meta)}</pre></div>`
          : ""),
      footerHtml:
        `<button type="button" id="sh-cp-id" class="btn btn-outline btn-sm">${icon("copy", "ui-icon-xs")}${escapeHtml(t("common.copy"))}</button>` +
        `<button type="button" id="sh-ok" class="btn btn-primary btn-sm">${escapeHtml(t("common.close"))}</button>`,
      onMount: () => {
        const cpUa = document.getElementById("sh-cp-ua");
        if (cpUa) cpUa.addEventListener("click", () => copyText(d.user_agent, t("devices.uaCopied")));
        document.getElementById("sh-cp-id").addEventListener("click", () => copyText(d.device_id));
        document.getElementById("sh-ok").addEventListener("click", closeOverlay);
      },
    });
  }

  function openTaskInspectSheet(title, task, funnel, summaryText) {
    const f = funnel || {};
    const j = JSON.stringify(task || {}, null, 2);
    openSheet({
      title,
      bodyHtml:
        '<div class="metric-strip">' +
        ["accepted", "dispatched", "delivered", "displayed"].map((k) =>
          `<div class="metric-strip-item"><div class="stat-label">${escapeHtml(t("funnel." + k))}</div><div class="metric-strip-value">${formatNumber(f[k] || 0)}</div></div>`
        ).join("") +
        "</div>" +
        renderKvList([
          { label: t("common.status"), html: statusBadge(task?.status) },
          { label: t("common.source"), value: taskSourceLabel(task?.source) },
          { label: t("common.target"), value: task?.target_type || "—", mono: true },
          { label: t("common.qos"), value: task?.qos !== undefined ? `QoS ${task.qos}` : "—", mono: true },
          { label: t("common.created"), value: formatTime(task?.created_at), mono: true },
        ], true) +
        (summaryText ? `<p class="text-xs text-muted tabular-nums">${escapeHtml(summaryText)}</p>` : "") +
        `<div><h3 class="sheet-section-title">${escapeHtml(t("common.rawPayload"))}</h3><pre class="code-block code-block-soft">${escapeHtml(j)}</pre></div>`,
      footerHtml:
        `<button type="button" id="sh-cp" class="btn btn-outline btn-sm">${icon("copy", "ui-icon-xs")}${escapeHtml(t("common.copyJson"))}</button>` +
        `<button type="button" id="sh-ok" class="btn btn-primary btn-sm">${escapeHtml(t("common.close"))}</button>`,
      onMount: () => {
        document.getElementById("sh-cp").addEventListener("click", () => copyText(j));
        document.getElementById("sh-ok").addEventListener("click", closeOverlay);
      },
    });
  }

  // Charts (CSS token driven + WeakMap ResizeObserver + hover highlights)
  function prepCanvas(canvas) {
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    const w = Math.max(240, Math.round(rect.width || canvas.parentElement?.clientWidth || 500));
    const h = Math.max(180, Math.round(rect.height || 260));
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
    const existing = chartObservers.get(canvas);
    if (existing) existing.disconnect();
    let timer = null;
    const obs = new ResizeObserver(() => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        if (document.contains(canvas)) redraw();
      }, 90);
    });
    obs.observe(canvas.parentElement);
    chartObservers.set(canvas, obs);
  }

  function drawLineAreaChart(canvas, opts) {
    let hoverIdx = -1;
    const render = () => {
      const ready = prepCanvas(canvas);
      if (!ready) return;
      const { ctx, w, h } = ready;
      const labels = opts.labels || [];
      const datasets = opts.datasets || [];
      const pad = { top: 30, right: 16, bottom: 28, left: 48 };
      const cw = Math.max(40, w - pad.left - pad.right);
      const ch = Math.max(40, h - pad.top - pad.bottom);

      let maxVal = 0;
      datasets.forEach((ds) => (ds.data || []).forEach((v) => { if (v > maxVal) maxVal = v; }));
      const empty = maxVal === 0;
      maxVal = maxVal <= 5 ? 5 : Math.ceil(maxVal * 1.18);

      const gridColor = cssVar("--chart-grid", "rgba(228,228,231,0.9)");
      const textColor = cssVar("--chart-axis", "#71717a");
      const fgColor = cssVar("--foreground", "#09090b");
      const cardColor = cssVar("--card", "#ffffff");
      ctx.font = '11px ui-sans-serif, system-ui, -apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif';
      ctx.textBaseline = "middle";

      // Legend (pill swatches)
      let lx = w - pad.right;
      for (let i = datasets.length - 1; i >= 0; i--) {
        const ds = datasets[i];
        const tw = ctx.measureText(ds.label || "").width;
        lx -= tw;
        ctx.fillStyle = textColor;
        ctx.textAlign = "left";
        ctx.fillText(ds.label || "", lx, 11);
        lx -= 14;
        ctx.fillStyle = ds.color || fgColor;
        ctx.beginPath();
        ctx.arc(lx + 4, 11, 3.5, 0, Math.PI * 2);
        ctx.fill();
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

      const step = labels.length > 1 ? cw / (labels.length - 1) : 0;

      // Crosshair on hover
      if (hoverIdx >= 0 && hoverIdx < labels.length) {
        const hx = labels.length > 1 ? pad.left + hoverIdx * step : pad.left + cw / 2;
        ctx.strokeStyle = gridColor;
        ctx.setLineDash([3, 3]);
        ctx.beginPath();
        ctx.moveTo(hx, pad.top);
        ctx.lineTo(hx, pad.top + ch);
        ctx.stroke();
        ctx.setLineDash([]);
      }

      // X labels
      ctx.textAlign = "center";
      ctx.textBaseline = "top";
      labels.forEach((lbl, i) => {
        const x = labels.length > 1 ? pad.left + i * step : pad.left + cw / 2;
        ctx.fillStyle = i === hoverIdx ? fgColor : textColor;
        ctx.fillText(String(lbl), x, h - pad.bottom + 9);
      });

      // Series (area fill + smooth stroke + points)
      datasets.forEach((ds) => {
        const color = ds.color || fgColor;
        const pts = (ds.data || []).map((v, i) => ({
          x: labels.length > 1 ? pad.left + i * step : pad.left + cw / 2,
          y: pad.top + ch - (Math.max(0, v) / maxVal) * ch,
        }));
        if (!pts.length) return;

        // Subtle area gradient for first series
        if (pts.length > 1 && ds.area !== false) {
          ctx.beginPath();
          pts.forEach((p, i) => {
            if (i === 0) ctx.moveTo(p.x, p.y);
            else {
              const prev = pts[i - 1];
              const cx = (prev.x + p.x) / 2;
              ctx.bezierCurveTo(cx, prev.y, cx, p.y, p.x, p.y);
            }
          });
          ctx.lineTo(pts[pts.length - 1].x, pad.top + ch);
          ctx.lineTo(pts[0].x, pad.top + ch);
          ctx.closePath();
          ctx.save();
          ctx.globalAlpha = 0.08;
          ctx.fillStyle = color;
          ctx.fill();
          ctx.restore();
        }

        ctx.beginPath();
        pts.forEach((p, i) => {
          if (i === 0) ctx.moveTo(p.x, p.y);
          else {
            const prev = pts[i - 1];
            const cx = (prev.x + p.x) / 2;
            ctx.bezierCurveTo(cx, prev.y, cx, p.y, p.x, p.y);
          }
        });
        ctx.strokeStyle = color;
        ctx.lineWidth = 2;
        ctx.stroke();

        pts.forEach((p, i) => {
          const active = i === hoverIdx;
          ctx.beginPath();
          ctx.arc(p.x, p.y, active ? 4.5 : 2.5, 0, Math.PI * 2);
          ctx.fillStyle = active ? cardColor : color;
          ctx.fill();
          if (active) {
            ctx.strokeStyle = color;
            ctx.lineWidth = 2;
            ctx.stroke();
          }
        });
      });

      const summary = labels.map((lbl, i) =>
        `${lbl}: ${datasets.map((ds) => `${ds.label} ${formatNumber((ds.data || [])[i] || 0)}`).join(", ")}`
      ).join("; ");
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", summary || t("chart.empty"));
    };

    const tip = ensureChartTooltip(canvas);
    canvas.onmousemove = (e) => {
      const labels = opts.labels || [];
      const datasets = opts.datasets || [];
      if (!tip || !labels.length) return;
      const rect = canvas.getBoundingClientRect();
      const padLeft = 48;
      const padRight = 16;
      const cw = Math.max(40, rect.width - padLeft - padRight);
      const step = labels.length > 1 ? cw / (labels.length - 1) : 0;
      const mx = e.clientX - rect.left;
      let closest = 0;
      let best = Infinity;
      labels.forEach((_, i) => {
        const x = labels.length > 1 ? padLeft + i * step : padLeft + cw / 2;
        const d = Math.abs(mx - x);
        if (d < best) { best = d; closest = i; }
      });
      if (closest !== hoverIdx) {
        hoverIdx = closest;
        render();
      }
      const px = labels.length > 1 ? padLeft + closest * step : padLeft + cw / 2;
      const clampedX = Math.max(58, Math.min(rect.width - 58, px));
      const rowsHtml = datasets.map((ds, idx) => {
        const swatchCls = idx === 0 ? "chart-swatch chart-swatch-1" : "chart-swatch chart-swatch-2";
        return `<div class="chart-tooltip-row"><span class="${swatchCls}"></span><span>${escapeHtml(ds.label || "")}: ${formatNumber((ds.data || [])[closest] || 0)}</span></div>`;
      }).join("");
      tip.innerHTML = `<div class="chart-tooltip-label">${escapeHtml(labels[closest])}</div>${rowsHtml}`;
      tip.style.left = `${clampedX}px`;
      tip.style.top = "44px";
      tip.classList.remove("hidden");
    };
    canvas.onmouseleave = () => {
      if (hoverIdx !== -1) { hoverIdx = -1; render(); }
      if (tip) tip.classList.add("hidden");
    };

    render();
    observeCanvasResize(canvas, render);
  }

  function drawBarChart(canvas, opts) {
    let hoverIdx = -1;
    let bars = [];
    const render = () => {
      const ready = prepCanvas(canvas);
      if (!ready) return;
      const { ctx, w, h } = ready;
      const labels = opts.labels || [];
      const values = opts.values || [];
      const colors = opts.colors || [];
      const swatches = opts.swatches || [];
      const pad = { top: 22, right: 16, bottom: 30, left: 48 };
      const cw = Math.max(40, w - pad.left - pad.right);
      const ch = Math.max(40, h - pad.top - pad.bottom);

      let maxVal = 0;
      values.forEach((v) => { if (v > maxVal) maxVal = v; });
      const empty = maxVal === 0;
      maxVal = maxVal <= 5 ? 5 : Math.ceil(maxVal * 1.18);

      const gridColor = cssVar("--chart-grid", "rgba(228,228,231,0.9)");
      const textColor = cssVar("--chart-axis", "#71717a");
      const fgColor = cssVar("--foreground", "#09090b");
      const hoverBg = cssVar("--chart-hover", "rgba(24,24,27,0.045)");
      const defaultBar = cssVar("--chart-1", "#18181b");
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
      const barW = Math.min(52, Math.max(14, slot * 0.54));
      bars = [];
      labels.forEach((lbl, i) => {
        const v = Math.max(0, Number(values[i] || 0));
        const bh = (v / maxVal) * ch;
        const slotX = pad.left + i * slot;
        const x = slotX + (slot - barW) / 2;
        const y = pad.top + ch - bh;
        bars.push({ lbl, v, x, y, w: barW, h: bh, cx: x + barW / 2, swatch: swatches[i] || "chart-swatch-1" });

        if (i === hoverIdx) {
          ctx.fillStyle = hoverBg;
          ctx.fillRect(slotX + 2, pad.top, slot - 4, ch);
        }

        ctx.fillStyle = colors[i] || defaultBar;
        const r = Math.min(5, bh / 2, barW / 2);
        if (bh > 0) {
          ctx.beginPath();
          ctx.moveTo(x, pad.top + ch);
          ctx.lineTo(x, y + r);
          ctx.quadraticCurveTo(x, y, x + r, y);
          ctx.lineTo(x + barW - r, y);
          ctx.quadraticCurveTo(x + barW, y, x + barW, y + r);
          ctx.lineTo(x + barW, pad.top + ch);
          ctx.closePath();
          ctx.fill();
        }
        ctx.fillStyle = i === hoverIdx ? fgColor : textColor;
        ctx.textAlign = "center";
        ctx.textBaseline = "top";
        ctx.fillText(String(lbl), x + barW / 2, h - pad.bottom + 9);
        if (v > 0 && bh > 14) {
          ctx.fillStyle = fgColor;
          ctx.textBaseline = "bottom";
          ctx.fillText(formatCompact(v), x + barW / 2, y - 5);
        }
      });

      const summary = labels.map((lbl, i) => `${lbl}: ${formatNumber(values[i] || 0)}`).join(", ");
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", summary || t("chart.empty"));
    };

    const tip = ensureChartTooltip(canvas);
    canvas.onmousemove = (e) => {
      if (!tip || !bars.length) return;
      const rect = canvas.getBoundingClientRect();
      const padLeft = 48;
      const padRight = 16;
      const cw = Math.max(40, rect.width - padLeft - padRight);
      const slot = cw / bars.length;
      const mx = e.clientX - rect.left;
      const idx = Math.floor((mx - padLeft) / slot);
      if (idx < 0 || idx >= bars.length) {
        if (hoverIdx !== -1) { hoverIdx = -1; render(); }
        tip.classList.add("hidden");
        return;
      }
      if (idx !== hoverIdx) {
        hoverIdx = idx;
        render();
      }
      const b = bars[idx];
      const clampedX = Math.max(52, Math.min(rect.width - 52, b.cx));
      const clampedY = Math.max(42, b.y);
      tip.innerHTML =
        `<div class="chart-tooltip-label">${escapeHtml(b.lbl)}</div>` +
        `<div class="chart-tooltip-row"><span class="chart-swatch ${escapeHtml(b.swatch)}"></span><span>${escapeHtml(formatNumber(b.v))}</span></div>`;
      tip.style.left = `${clampedX}px`;
      tip.style.top = `${clampedY}px`;
      tip.classList.remove("hidden");
    };
    canvas.onmouseleave = () => {
      if (hoverIdx !== -1) { hoverIdx = -1; render(); }
      if (tip) tip.classList.add("hidden");
    };

    render();
    observeCanvasResize(canvas, render);
  }

  function drawFunnelChart(canvas, funnel) {
    if (!canvas) return;
    const f = funnel || {};
    const c1 = cssVar("--chart-1", "#18181b");
    const c2 = cssVar("--chart-2", "#71717a");
    const cd = cssVar("--chart-danger", "#dc2626");
    const cw = cssVar("--chart-warn", "#d97706");
    drawBarChart(canvas, {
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
      colors: [c1, c1, c1, c2, c2, cd, cw],
      swatches: ["chart-swatch-1", "chart-swatch-1", "chart-swatch-1", "chart-swatch-2", "chart-swatch-2", "chart-swatch-danger", "chart-swatch-warn"],
    });
  }

  function drawActivityChart(canvas, tasks) {
    if (!canvas) return;
    const map = new Map();
    (tasks || []).slice().reverse().forEach((task) => {
      const day = String(task.created_at || "").slice(5, 10) || t("common.today");
      const cur = map.get(day) || { q1: 0, q0: 0 };
      if (Number(task.qos) === 1) cur.q1++;
      else cur.q0++;
      map.set(day, cur);
    });
    const labels = [...map.keys()];
    const c1 = cssVar("--chart-1", "#18181b");
    const c2 = cssVar("--chart-2", "#71717a");
    drawLineAreaChart(canvas, {
      labels: labels.length ? labels : [t("common.today")],
      datasets: [
        { label: "QoS 1", data: labels.length ? labels.map((l) => map.get(l).q1) : [0], color: c1, area: true },
        { label: "QoS 0", data: labels.length ? labels.map((l) => map.get(l).q0) : [0], color: c2, area: false },
      ],
    });
  }

  // Device Notification Preview
  function renderDevicePreview(opts) {
    const p = opts.platform || "ios";
    const exp = opts.expanded !== false;
    const cardCls = p === "web" ? "preview-card preview-card-web" : p === "android" ? "preview-card preview-card-android" : "preview-card";
    const showImg = exp && opts.includeImage && opts.imageUrl;
    const imgSrc = !opts.imageUrl || opts.imageUrl === SAMPLE_BANNER_SVG ? getSampleBannerSvg() : opts.imageUrl;
    return (
      '<div class="card">' +
      '<div class="preview-header">' +
      `<span class="text-sm font-medium">${escapeHtml(t("preview.title"))}</span>` +
      '<div class="row">' +
      '<div class="tabs" role="tablist">' +
      `<button type="button" role="tab" aria-selected="${p === "ios"}" class="tab" data-preview-plat="ios" data-active="${p === "ios"}">iOS</button>` +
      `<button type="button" role="tab" aria-selected="${p === "android"}" class="tab" data-preview-plat="android" data-active="${p === "android"}">Android</button>` +
      `<button type="button" role="tab" aria-selected="${p === "web"}" class="tab" data-preview-plat="web" data-active="${p === "web"}">Web</button>` +
      "</div>" +
      `<button type="button" id="btn-toggle-expand" class="btn btn-outline btn-sm">${escapeHtml(exp ? t("preview.expanded") : t("preview.compact"))}</button>` +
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
          `<span class="text-2xs text-muted whitespace-nowrap">${escapeHtml(t("preview.now"))}</span>` +
          "</div>" +
          (p === "ios" && opts.subtitle ? `<div class="text-xs font-medium truncate">${escapeHtml(opts.subtitle)}</div>` : "") +
          `<p class="preview-body ${exp ? "" : "line-clamp-1"}">${escapeHtml(opts.body || t("preview.defaultBody"))}</p>` +
          (opts.deepLink && exp ? `<div class="text-2xs mono text-muted truncate mt-1">${escapeHtml(opts.deepLink)}</div>` : "") +
          "</div></div>" +
          (showImg ? `<img src="${escapeHtml(imgSrc)}" alt="${escapeHtml(t("preview.imageAlt"))}" class="preview-banner" />` : "") +
          "</div>") +
      "</div></div>"
    );
  }

  // Persistent Grouped App Shell (mountShell once + updateShell in-place)
  function renderGroupedNav(items, activeView) {
    const groups = [];
    let current = null;
    (items || []).forEach((item) => {
      const gName = item.group || "";
      if (!current || current.name !== gName) {
        current = { name: gName, items: [] };
        groups.push(current);
      }
      current.items.push(item);
    });
    return groups.map((g) =>
      '<div class="nav-group">' +
      (g.name ? `<div class="nav-group-label">${escapeHtml(g.name)}</div>` : "") +
      g.items.map((item) => {
        const active = activeView === item.id || (item.match && item.match.includes(activeView));
        const badgeVal = typeof item.badge === "function" ? item.badge() : item.badge;
        const badgeCls = item.badgeOk ? "nav-badge nav-badge-ok" : "nav-badge";
        return (
          `<button type="button" class="nav-item" data-nav="${escapeHtml(item.id)}" data-active="${active}" ${active ? 'aria-current="page"' : ""}>` +
          `<span class="nav-item-label">${icon(item.icon)}<span>${escapeHtml(item.label)}</span></span>` +
          `<span class="${badgeCls} ${badgeVal ? "" : "hidden"}" data-nav-badge="${escapeHtml(item.id)}">${escapeHtml(badgeVal || "")}</span>` +
          "</button>"
        );
      }).join("") +
      "</div>"
    ).join("");
  }

  function renderContextHtml(contextParts) {
    const parts = (contextParts || []).filter(Boolean);
    if (!parts.length) return "";
    return parts.map((part, i, arr) => {
      const cls = i === arr.length - 1 ? "topbar-context-current truncate" : "truncate";
      const sep = i < arr.length - 1 ? `<span class="topbar-sep">${icon("chevron-right", "ui-icon-xs")}</span>` : "";
      return `<span class="${cls}">${escapeHtml(part)}</span>${sep}`;
    }).join("");
  }

  function mountShell(container, cfg, handlers) {
    if (!container) return;
    shellRootEl = container;
    shellNavItems = cfg.navItems || [];
    const isDark = getTheme() === "dark";
    const themeLabel = isDark ? t("shell.themeDark") : t("shell.themeLight");
    const themeIcon = icon(isDark ? "sun" : "moon", "ui-icon-sm");
    const langLabel = t("shell.langShort");
    const navHtml = renderGroupedNav(shellNavItems, cfg.activeView);
    const brandIcon = icon(cfg.brandIcon || "bell");
    const statusDotCls = cfg.statusTone === "err" ? "status-dot status-dot-err" : cfg.statusTone === "warn" ? "status-dot status-dot-warn" : "status-dot";
    const testBtn = cfg.showTest
      ? `<button type="button" class="btn btn-outline btn-sm" data-shell-action="test">${icon("terminal", "ui-icon-xs")}${escapeHtml(t("common.test"))}</button>`
      : "";

    const drawerUtilsHtml =
      '<div class="sidebar-drawer-utils">' +
      `<button type="button" class="btn btn-ghost btn-sm btn-justify-between" data-shell-action="lang">` +
      `<span class="row">${icon("globe", "ui-icon-xs")}${escapeHtml(t("shell.language"))}</span>` +
      `<span class="lang-label text-muted">${escapeHtml(langLabel)}</span>` +
      "</button>" +
      `<button type="button" class="btn btn-ghost btn-sm btn-justify-between" data-shell-action="theme">` +
      `<span class="row">${icon("sun-moon", "ui-icon-xs")}${escapeHtml(t("shell.appearance"))}</span>` +
      `<span class="theme-label text-muted">${escapeHtml(themeLabel)}</span>` +
      "</button>" +
      "</div>";

    container.innerHTML =
      '<div class="app-shell" data-shell-mounted="true">' +
      `<a href="#view-root" class="skip-link">${escapeHtml(t("shell.skipToContent"))}</a>` +
      '<header class="mobile-topbar">' +
      '<div class="mobile-brand">' +
      `<button type="button" class="btn btn-ghost btn-icon-sm" data-shell-action="menu-open" aria-label="${escapeHtml(t("shell.openMenu"))}">${icon("menu")}</button>` +
      `<div class="brand-mark brand-mark-sm">${brandIcon}</div>` +
      `<span class="brand-title truncate">${escapeHtml(cfg.brandTitle || "NeoPush")}</span>` +
      "</div>" +
      `<div class="mobile-actions">${testBtn}</div>` +
      "</header>" +
      '<div id="mobile-nav-drawer" class="drawer-backdrop hidden" role="dialog" aria-modal="true">' +
      '<div class="drawer-panel">' +
      '<div class="drawer-head">' +
      `<div class="row min-w-0"><div class="brand-mark brand-mark-sm">${brandIcon}</div><div class="min-w-0"><div class="brand-title truncate">${escapeHtml(cfg.brandTitle || "NeoPush")}</div><div class="brand-sub truncate">${escapeHtml(cfg.brandSubtitle || "")}</div></div></div>` +
      `<button type="button" class="btn btn-ghost btn-icon-sm" data-shell-action="menu-close" aria-label="${escapeHtml(t("shell.closeMenu"))}">${icon("x")}</button>` +
      "</div>" +
      (cfg.sidebarTopHtml ? `<div class="sidebar-selectors" data-shell-selectors="drawer">${cfg.sidebarTopHtml}</div>` : "") +
      `<nav class="sidebar-nav" aria-label="Main navigation">${navHtml}</nav>` +
      `<div class="sidebar-footer">${drawerUtilsHtml}${cfg.footerHtml || ""}</div>` +
      "</div></div>" +
      '<aside class="sidebar">' +
      `<div class="sidebar-head"><div class="brand-mark">${brandIcon}</div><div class="min-w-0"><div class="brand-title truncate">${escapeHtml(cfg.brandTitle || "NeoPush")}</div><div class="brand-sub truncate">${escapeHtml(cfg.brandSubtitle || "")}</div></div></div>` +
      (cfg.sidebarTopHtml ? `<div class="sidebar-selectors" data-shell-selectors="desktop">${cfg.sidebarTopHtml}</div>` : "") +
      `<nav class="sidebar-nav" aria-label="Main navigation">${navHtml}</nav>` +
      (cfg.footerHtml ? `<div class="sidebar-footer">${cfg.footerHtml}</div>` : "") +
      "</aside>" +
      '<div class="main-area">' +
      '<header class="desktop-topbar">' +
      `<div id="shell-context" class="topbar-context">${renderContextHtml(cfg.context || cfg.breadcrumb)}</div>` +
      '<div class="topbar-right">' +
      `<span id="shell-status-pill" class="status-pill ${cfg.statusText ? "" : "hidden"}"><span id="shell-status-dot" class="${statusDotCls}"></span><span id="shell-status-text">${escapeHtml(cfg.statusText || "")}</span></span>` +
      testBtn +
      (cfg.statusText || cfg.showTest ? '<span class="topbar-divider" aria-hidden="true"></span>' : "") +
      `<button type="button" class="btn btn-ghost btn-sm" data-shell-action="lang" aria-label="${escapeHtml(t("shell.switchLang"))}"><span class="lang-label">${escapeHtml(langLabel)}</span></button>` +
      `<button type="button" class="btn btn-ghost btn-icon-sm" data-shell-action="theme" aria-label="${escapeHtml(t("shell.toggleTheme"))}"><span data-theme-icon>${themeIcon}</span></button>` +
      "</div></header>" +
      '<main class="content-container"><div id="view-root" tabindex="-1"></div></main>' +
      "</div></div>";

    bindShellEvents(handlers || {});
    if (handlers && typeof handlers.onAfterMount === "function") handlers.onAfterMount(container);
  }

  function updateShell(cfg) {
    if (!shellRootEl || !shellRootEl.querySelector("[data-shell-mounted]")) return false;
    if (cfg.navItems) shellNavItems = cfg.navItems;
    const activeView = cfg.activeView;

    shellRootEl.querySelectorAll("[data-nav]").forEach((btn) => {
      const id = btn.getAttribute("data-nav");
      const item = shellNavItems.find((x) => x.id === id);
      const active = activeView === id || (item && item.match && item.match.includes(activeView));
      btn.setAttribute("data-active", String(Boolean(active)));
      if (active) btn.setAttribute("aria-current", "page");
      else btn.removeAttribute("aria-current");
      if (item) {
        const badgeEl = btn.querySelector("[data-nav-badge]");
        if (badgeEl) {
          const val = typeof item.badge === "function" ? item.badge() : item.badge;
          badgeEl.textContent = val || "";
          badgeEl.classList.toggle("hidden", !val);
          badgeEl.classList.toggle("nav-badge-ok", Boolean(item.badgeOk));
        }
      }
    });

    const ctxEl = document.getElementById("shell-context");
    if (ctxEl && (cfg.context !== undefined || cfg.breadcrumb !== undefined)) {
      ctxEl.innerHTML = renderContextHtml(cfg.context || cfg.breadcrumb);
    }

    const pill = document.getElementById("shell-status-pill");
    const dot = document.getElementById("shell-status-dot");
    const txt = document.getElementById("shell-status-text");
    if (pill && cfg.statusText !== undefined) {
      pill.classList.toggle("hidden", !cfg.statusText);
      if (txt) txt.textContent = cfg.statusText || "";
    }
    if (dot && cfg.statusTone !== undefined) {
      dot.className = cfg.statusTone === "err" ? "status-dot status-dot-err" : cfg.statusTone === "warn" ? "status-dot status-dot-warn" : "status-dot";
    }
    return true;
  }

  function updateShellSelectors(html, onBind) {
    if (!shellRootEl) return;
    shellRootEl.querySelectorAll("[data-shell-selectors]").forEach((el) => {
      el.innerHTML = html;
    });
    if (typeof onBind === "function") onBind(shellRootEl);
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
    initials,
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
    openSheet,
    closeOverlay,
    closeModal: closeOverlay,
    confirm,
    setButtonLoading,
    validateField,
    bindTabKeyboard,
    bindClickableRows,
    debounce,
    createViewLoader,
    pageHeader,
    searchBox,
    renderKvList,
    renderEmptyState,
    renderErrorBanner,
    renderSkeleton,
    createPageState,
    resetPageState,
    buildPageQuery,
    renderPagination,
    bindPagination,
    bindPageControls,
    taskStatusLabel,
    taskSourceLabel,
    taskSourceCell,
    taskSourceBadge,
    renderTagsCell,
    statusBadge,
    formatDeviceEnv,
    renderDeviceAnalyticsCard,
    openJsonSheet,
    openDeviceDetailsSheet,
    openTaskInspectSheet,
    drawLineAreaChart,
    drawBarChart,
    drawFunnelChart,
    drawActivityChart,
    renderDevicePreview,
    mountShell,
    updateShell,
    updateShellSelectors,
  };
})();
