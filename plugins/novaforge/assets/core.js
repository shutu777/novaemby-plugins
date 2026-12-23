"use strict";
/* NovaForge — 共享工具、矢量图标、健康度仪表盘、同源 CSRF API 封装（零外部依赖，兼容严格 CSP）。 */
(function () {
  const ICONS = {
    overview: '<rect x="3" y="3" width="7" height="7" rx="1.8"/><rect x="14" y="3" width="7" height="7" rx="1.8"/><rect x="3" y="14" width="7" height="7" rx="1.8"/><rect x="14" y="14" width="7" height="7" rx="1.8"/>',
    alert: '<path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4M12 17h.01"/>',
    copy: '<rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>',
    settings: '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .34 1.87l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.7 1.7 0 0 0-1.87-.34 1.7 1.7 0 0 0-1 1.55V21a2 2 0 1 1-4 0v-.09a1.7 1.7 0 0 0-1.11-1.55 1.7 1.7 0 0 0-1.87.34l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.7 1.7 0 0 0 .34-1.87 1.7 1.7 0 0 0-1.55-1H3a2 2 0 1 1 0-4h.09a1.7 1.7 0 0 0 1.55-1.11 1.7 1.7 0 0 0-.34-1.87l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.7 1.7 0 0 0 1.87.34H9a1.7 1.7 0 0 0 1-1.55V3a2 2 0 1 1 4 0v.09a1.7 1.7 0 0 0 1 1.55 1.7 1.7 0 0 0 1.87-.34l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.7 1.7 0 0 0-.34 1.87V9a1.7 1.7 0 0 0 1.55 1H21a2 2 0 1 1 0 4h-.09a1.7 1.7 0 0 0-1.51 1Z"/>',
    sync: '<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/>',
    refresh: '<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>',
    search: '<circle cx="11" cy="11" r="7"/><path d="M21 21l-4.3-4.3"/>',
    image: '<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m21 15-5-5L5 21"/>',
    trash: '<path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/>',
    external: '<path d="M14 4h6v6"/><path d="M20 4 10 14"/><path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    close: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    chevron: '<path d="m9 18 6-6-6-6"/>',
    database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v7c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12v7c0 1.7 3.6 3 8 3s8-1.3 8-3v-7"/>',
    shield: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>',
    play: '<path d="M8 5.5v13l10-6.5-10-6.5Z"/>',
    harddrive: '<line x1="22" y1="12" x2="2" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>',
    grid: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
    list: '<path d="M8 6h13M8 12h13M8 18h13"/><path d="M3.5 6h.01M3.5 12h.01M3.5 18h.01"/>',
    sparkles: '<path d="M12 3l1.9 4.6L18.5 9.5l-4.6 1.9L12 16l-1.9-4.6L5.5 9.5l4.6-1.9L12 3z"/>',
    activity: '<polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/>',
    download: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/>',
    filex: '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="9.5" y1="12.5" x2="14.5" y2="17.5"/><line x1="14.5" y1="12.5" x2="9.5" y2="17.5"/>',
    terminal: '<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>',
  };

  const THEME_ICONS = {
    light: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M5 5l1.5 1.5M17.5 17.5 19 19M5 19l1.5-1.5M17.5 6.5 19 5"/>',
    dark: '<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/>',
  };

  function icon(name, size) {
    const body = ICONS[name] || ICONS.database;
    const attrs = size ? ` width="${size}" height="${size}"` : "";
    return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"${attrs}>${body}</svg>`;
  }

  function themeIcon(theme) {
    return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${THEME_ICONS[theme] || THEME_ICONS.light}</svg>`;
  }

  function fillIcons(root) {
    (root || document).querySelectorAll("[data-icon]").forEach((node) => {
      if (node.dataset.filled) return;
      node.innerHTML = icon(node.dataset.icon);
      node.dataset.filled = "1";
    });
  }

  function esc(value) {
    return String(value == null ? "" : value).replace(/[&<>"']/g, (c) => (
      { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]
    ));
  }

  const num = (v) => (Number.isFinite(Number(v)) ? Number(v) : 0);

  function formatCount(v) {
    return num(v).toLocaleString("zh-CN");
  }

  function formatSize(bytes) {
    const b = num(bytes);
    if (b <= 0) return "—";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let i = 0;
    let val = b;
    while (val >= 1024 && i < units.length - 1) {
      val /= 1024;
      i++;
    }
    return `${val.toFixed(val >= 100 ? 0 : 1)} ${units[i]}`;
  }

  function typeLabel(t) {
    return { Movie: "电影", Series: "剧集", Episode: "单集" }[t] || t || "其他";
  }

  function typeTone(t) {
    return t === "Movie" ? "accent" : "emerald";
  }

  function resLabel(w, h) {
    const width = num(w), height = num(h);
    if (width >= 3600 || height >= 2000) return "4K";
    if (width >= 1800 || height >= 1000) return "1080p";
    if (width >= 1200 || height >= 700) return "720p";
    if (height > 0) return `${height}p`;
    return "";
  }

  function novaItemURL(id) {
    if (!id) return "";
    return `/web/item/${encodeURIComponent(id)}`;
  }

  function posterURL(id, width) {
    if (!id) return "";
    return `/emby/Items/${encodeURIComponent(id)}/Images/Primary?maxWidth=${width || 320}&quality=85&EnableImageEnhancers=false`;
  }

  function thumbArt(id, title, hasPoster) {
    const url = hasPoster ? posterURL(id, 120) : "";
    return `<span class="thumb">
      ${url ? `<img src="${url}" alt="" loading="lazy" decoding="async" data-poster>` : ""}
      <span class="thumb-fb">${esc(String(title || "?").slice(0, 4))}</span>
    </span>`;
  }

  function bindPosters(root) {
    (root || document).querySelectorAll("img[data-poster]").forEach((img) => {
      if (img.dataset.bound) return;
      img.dataset.bound = "1";
      img.addEventListener("load", () => {
        if (img.parentElement) img.parentElement.classList.add("is-loaded");
      }, { once: true });
      img.addEventListener("error", () => {
        img.remove();
      }, { once: true });
    });
  }

  // 媒体库健康度环形仪表盘（0–100）
  function healthGauge(score, label) {
    const s = Math.max(0, Math.min(100, Math.round(num(score))));
    const size = 148, r = 58, stroke = 12, cx = size / 2, cy = size / 2;
    const c = 2 * Math.PI * r;
    const dash = (s / 100) * c;
    const gradId = "nfHealthGrad";
    const c1 = s >= 90 ? "#10b981" : s >= 70 ? "#6366f1" : "#f59e0b";
    const c2 = s >= 90 ? "#38bdf8" : s >= 70 ? "#0ea5e9" : "#fb7185";
    return `<div class="gauge-wrap">
      <svg viewBox="0 0 ${size} ${size}" role="img" aria-label="媒体库健康度 ${s} 分">
        <defs>
          <linearGradient id="${gradId}" x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stop-color="${c1}"/>
            <stop offset="100%" stop-color="${c2}"/>
          </linearGradient>
        </defs>
        <circle cx="${cx}" cy="${cy}" r="${r}" fill="none" stroke="var(--line)" stroke-width="${stroke}"/>
        <circle cx="${cx}" cy="${cy}" r="${r}" fill="none" stroke="url(#${gradId})" stroke-width="${stroke}"
          stroke-dasharray="${dash.toFixed(2)} ${c.toFixed(2)}" stroke-linecap="round"
          transform="rotate(-90 ${cx} ${cy})"/>
      </svg>
      <div class="gauge-center">
        <span class="gauge-score tabular">${s}</span>
        <span class="gauge-label">${esc(label || "健康指数")}</span>
      </div>
    </div>`;
  }

  function empty(title, hint) {
    return `<div class="empty"><span class="empty-ico">${icon("sparkles", 20)}</span><strong>${esc(title)}</strong>${hint ? `<p>${esc(hint)}</p>` : ""}</div>`;
  }

  function csrf() {
    const m = document.cookie.match(/(?:^|;\s*)nova_csrf=([^;]*)/);
    if (!m) return "";
    try { return decodeURIComponent(m[1]); } catch { return ""; }
  }

  async function api(path, opts) {
    const options = opts || {};
    const headers = new Headers({ Accept: "application/json" });
    if (options.body !== undefined) headers.set("Content-Type", "application/json");
    const method = (options.method || "GET").toUpperCase();
    if (!["GET", "HEAD"].includes(method)) {
      const token = csrf();
      if (token) headers.set("X-Nova-CSRF", token);
    }
    const response = await fetch(new URL(path, document.baseURI), {
      method,
      headers,
      credentials: "same-origin",
      signal: options.signal,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    });
    const text = await response.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch { data = null; }
    }
    if (!response.ok) {
      const fallback = {
        401: "登录已失效或缺少 CSRF 令牌，请刷新 NovaEmby 页面",
        403: "仅管理员账号可访问 NovaForge",
        503: "插件尚未就绪，请稍后重试",
      }[response.status] || `请求失败（${response.status}）`;
      throw new Error((data && data.error) || fallback);
    }
    return data;
  }

  let toastTimer = null;
  function toast(message) {
    const box = document.getElementById("toast");
    if (!box) return;
    box.textContent = message;
    box.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { box.hidden = true; }, 3800);
  }

  async function copyText(text, label) {
    if (!text) return;
    try {
      if (navigator.clipboard && window.isSecureContext) {
        try {
          await navigator.clipboard.writeText(text);
          toast(`已复制：${label || text}`);
          return;
        } catch {
          // 降级到 execCommand（例如 iframe 未授权 clipboard-write 时）
        }
      }
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.top = "0";
      ta.style.left = "-9999px";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      try {
        ta.focus({ preventScroll: true });
        ta.select();
        ta.setSelectionRange(0, text.length);
        if (!document.execCommand("copy")) throw new Error("execCommand copy failed");
      } finally {
        document.body.removeChild(ta);
      }
      toast(`已复制：${label || text}`);
    } catch {
      toast("浏览器拒绝写入剪贴板");
    }
  }

  window.Core = {
    icon, themeIcon, fillIcons, esc, num, formatCount, formatSize, typeLabel, typeTone, resLabel,
    novaItemURL, posterURL, thumbArt, bindPosters, healthGauge, empty, csrf, api, toast, copyText,
  };
})();
