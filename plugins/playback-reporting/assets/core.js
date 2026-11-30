"use strict";
/* Playback Reporting — 共享工具与轻量 SVG 图表（无外部依赖，兼容 CSP）。 */
(function () {
  const ICONS = {
    overview: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
    users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
    film: '<rect x="2" y="2" width="20" height="20" rx="2.5"/><path d="M7 2v20M17 2v20M2 12h20M2 7h5M2 17h5M17 17h5M17 7h5"/>',
    clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
    list: '<path d="M8 6h13M8 12h13M8 18h13"/><path d="M3.5 6h.01M3.5 12h.01M3.5 18h.01"/>',
    terminal: '<path d="M4 17l6-6-6-6"/><path d="M12 19h8"/>',
    settings: '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .34 1.87l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.7 1.7 0 0 0-1.87-.34 1.7 1.7 0 0 0-1 1.55V21a2 2 0 1 1-4 0v-.09a1.7 1.7 0 0 0-1.11-1.55 1.7 1.7 0 0 0-1.87.34l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.7 1.7 0 0 0 .34-1.87 1.7 1.7 0 0 0-1.55-1H3a2 2 0 1 1 0-4h.09a1.7 1.7 0 0 0 1.55-1.11 1.7 1.7 0 0 0-.34-1.87l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.7 1.7 0 0 0 1.87.34H9a1.7 1.7 0 0 0 1-1.55V3a2 2 0 1 1 4 0v.09a1.7 1.7 0 0 0 1 1.55 1.7 1.7 0 0 0 1.87-.34l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.7 1.7 0 0 0-.34 1.87V9a1.7 1.7 0 0 0 1.55 1H21a2 2 0 1 1 0 4h-.09a1.7 1.7 0 0 0-1.51 1Z"/>',
    refresh: '<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>',
    search: '<circle cx="11" cy="11" r="7"/><path d="M21 21l-4.3-4.3"/>',
    download: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="M7 10l5 5 5-5"/><path d="M12 15V3"/>',
    upload: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="M17 8l-5-5-5 5"/><path d="M12 3v12"/>',
    trash: '<path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/>',
    back: '<path d="M15 18l-6-6 6-6"/>',
    next: '<path d="M9 18l6-6-6-6"/>',
    alert: '<path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4M12 17h.01"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    play: '<path d="M8 5.5v13l10-6.5-10-6.5Z"/>',
    user: '<circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-6.5 8-6.5s8 2.5 8 6.5"/>',
    calendar: '<rect x="3" y="5" width="18" height="16" rx="2.5"/><path d="M8 3v4M16 3v4M3 10h18"/>',
    database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v7c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12v7c0 1.7 3.6 3 8 3s8-1.3 8-3v-7"/>',
    external: '<path d="M14 4h6v6"/><path d="M20 4 10 14"/><path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/>',
    more: '<circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/>',
    spark: '<path d="M12 3v4M12 17v4M3 12h4M17 12h4M5.6 5.6l2.8 2.8M15.6 15.6l2.8 2.8M5.6 18.4l2.8-2.8M15.6 8.4l2.8-2.8"/>',
  };
  const THEME_ICONS = {
    light: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M5 5l1.5 1.5M17.5 17.5 19 19M5 19l1.5-1.5M17.5 6.5 19 5"/>',
    dark: '<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/>',
  };

  function icon(name, size) {
    const body = ICONS[name] || ICONS.more;
    const attrs = size ? ` width="${size}" height="${size}"` : "";
    return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"${attrs}>${body}</svg>`;
  }

  function fillIcons(root) {
    (root || document).querySelectorAll("[data-icon]").forEach((node) => {
      if (node.dataset.filled) return;
      node.innerHTML = icon(node.dataset.icon);
      node.dataset.filled = "1";
    });
  }

  function themeIcon(theme) {
    return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${THEME_ICONS[theme] || THEME_ICONS.light}</svg>`;
  }

  function esc(value) {
    return String(value == null ? "" : value).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  const num = (v) => (Number.isFinite(Number(v)) ? Number(v) : 0);
  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));

  function formatCount(v) {
    return num(v).toLocaleString("zh-CN");
  }

  function formatDuration(seconds) {
    const s = Math.max(0, Math.floor(num(seconds)));
    if (s < 60) return `${s} 秒`;
    const m = Math.floor(s / 60);
    if (m < 60) return s % 60 ? `${m} 分 ${s % 60} 秒` : `${m} 分钟`;
    const h = Math.floor(m / 60);
    if (h < 24) return m % 60 ? `${h} 小时 ${m % 60} 分` : `${h} 小时`;
    const d = Math.floor(h / 24);
    return h % 24 ? `${d} 天 ${h % 24} 小时` : `${d} 天`;
  }

  function compactDuration(seconds) {
    const s = Math.max(0, Math.floor(num(seconds)));
    if (s < 60) return `${s}s`;
    const m = Math.floor(s / 60);
    if (m < 60) return `${m}m`;
    const h = Math.floor(m / 60);
    if (h < 100) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
    return `${Math.round(h)}h`;
  }

  function formatHours(seconds) {
    const h = num(seconds) / 3600;
    if (h >= 100) return Math.round(h).toLocaleString("zh-CN");
    return h.toLocaleString("zh-CN", { maximumFractionDigits: h >= 10 ? 0 : 1 });
  }

  function pct(part, total) {
    if (!num(total)) return 0;
    return clamp((num(part) / num(total)) * 100, 0, 100);
  }

  function delta(current, previous) {
    const c = num(current), p = num(previous);
    if (!p) return c ? { dir: "up", text: "新增" } : { dir: "flat", text: "—" };
    const value = ((c - p) / p) * 100;
    const dir = value > 0.5 ? "up" : value < -0.5 ? "down" : "flat";
    const text = dir === "flat" ? "持平" : `${value > 0 ? "+" : ""}${value.toFixed(value >= 10 ? 0 : 1)}%`;
    return { dir, text };
  }

  // 服务器时间是宿主时区的墙钟字符串；按字符串格式化，避免浏览器时区二次换算。
  function parseStamp(value) {
    if (!value) return null;
    const m = String(value).match(/^(\d{4})-(\d{2})-(\d{2})(?:[ T](\d{2}):(\d{2})(?::(\d{2}))?)?/);
    if (!m) return null;
    return { y: m[1], mo: m[2], d: m[3], h: m[4] || "00", mi: m[5] || "00", s: m[6] || "00" };
  }

  function formatStamp(value, opts) {
    const t = parseStamp(value);
    if (!t) return "—";
    const o = opts || {};
    if (o.dateOnly) return `${t.y}-${t.mo}-${t.d}`;
    if (o.short) return `${t.mo}-${t.d} ${t.h}:${t.mi}`;
    return `${t.y}-${t.mo}-${t.d} ${t.h}:${t.mi}`;
  }

  function shortDay(dateStr) {
    const t = parseStamp(dateStr);
    return t ? `${t.mo}-${t.d}` : String(dateStr || "");
  }

  function weekday(dateStr) {
    const t = parseStamp(dateStr);
    if (!t) return "";
    const d = new Date(Date.UTC(Number(t.y), Number(t.mo) - 1, Number(t.d)));
    return ["周日", "周一", "周二", "周三", "周四", "周五", "周六"][d.getUTCDay()];
  }

  function typeLabel(type) {
    return { Movie: "电影", Episode: "剧集", Series: "剧集", Season: "季", Audio: "音乐", MusicVideo: "MV", Video: "视频", Trailer: "预告片", LiveTv: "直播" }[type] || type || "其他";
  }

  function typeTone(type) {
    if (type === "Movie") return "blue";
    if (type === "Episode" || type === "Series") return "teal";
    if (type === "Audio") return "violet";
    return "slate";
  }

  const PALETTE = ["#5b7cfa", "#17b3a3", "#f0a04b", "#a06bfa", "#e0657a", "#4aa8e0", "#8bc34a", "#c9a227", "#7b8aa6"];

  function niceMax(value) {
    const v = Math.max(1, num(value));
    const exp = Math.floor(Math.log10(v));
    const base = Math.pow(10, exp);
    const step = v / base <= 1.5 ? 1.5 : v / base <= 2 ? 2 : v / base <= 3 ? 3 : v / base <= 5 ? 5 : 10;
    return step * base;
  }

  function sparkline(values, tone) {
    const data = (values || []).map(num);
    if (data.length < 2) return `<svg class="spark" viewBox="0 0 96 28" aria-hidden="true"></svg>`;
    const max = Math.max(1, ...data);
    const step = 96 / (data.length - 1);
    const pts = data.map((v, i) => `${(i * step).toFixed(1)},${(26 - (v / max) * 22).toFixed(1)}`).join(" ");
    return `<svg class="spark spark-${tone || "accent"}" viewBox="0 0 96 28" preserveAspectRatio="none" aria-hidden="true"><polyline points="${pts}" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
  }

  // 趋势图：<=45 天用柱状，更多天用面积折线。
  function trendChart(daily, metric, opts) {
    const rows = daily || [];
    const width = 880, height = 240;
    const pad = { l: 46, r: 14, t: 18, b: 30 };
    const innerW = width - pad.l - pad.r;
    const innerH = height - pad.t - pad.b;
    const values = rows.map((r) => num(metric === "seconds" ? r.seconds : r.plays));
    const max = niceMax(Math.max(1, ...values));
    const n = Math.max(1, rows.length);
    const step = innerW / n;
    const labelFor = (v) => (metric === "seconds" ? compactDuration(v) : formatCount(v));
    const isArea = n > 45;

    let grid = "";
    for (let i = 0; i <= 4; i++) {
      const y = pad.t + (innerH * i) / 4;
      const value = max * (1 - i / 4);
      grid += `<line class="grid-line" x1="${pad.l}" y1="${y}" x2="${width - pad.r}" y2="${y}"/>`;
      grid += `<text class="axis-label" x="${pad.l - 8}" y="${y + 4}" text-anchor="end">${esc(labelFor(value))}</text>`;
    }

    let marks = "";
    if (isArea) {
      const pts = values.map((v, i) => [pad.l + step * i + step / 2, pad.t + innerH - (v / max) * innerH]);
      const line = pts.map((p, i) => `${i ? "L" : "M"}${p[0].toFixed(1)},${p[1].toFixed(1)}`).join(" ");
      const area = `${line} L${(pad.l + innerW).toFixed(1)},${pad.t + innerH} L${pad.l},${pad.t + innerH} Z`;
      marks = `<defs><linearGradient id="areaFill" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="var(--accent)" stop-opacity=".28"/>
          <stop offset="100%" stop-color="var(--accent)" stop-opacity="0"/>
        </linearGradient></defs>
        <path d="${area}" fill="url(#areaFill)"/>
        <path d="${line}" fill="none" stroke="var(--accent)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`;
    } else {
      const barW = Math.max(3, Math.min(26, step * 0.56));
      marks = values.map((v, i) => {
        const h = Math.max(v > 0 ? 3 : 1, (v / max) * innerH);
        const x = pad.l + step * i + (step - barW) / 2;
        const y = pad.t + innerH - h;
        const row = rows[i] || {};
        const tip = `${row.date || ""} · ${formatCount(row.plays)} 次 · ${formatDuration(row.seconds)}`;
        return `<rect class="trend-bar" x="${x.toFixed(1)}" y="${y.toFixed(1)}" width="${barW.toFixed(1)}" height="${h.toFixed(1)}" rx="${Math.min(5, barW / 2).toFixed(1)}" data-empty="${v ? "0" : "1"}"><title>${esc(tip)}</title></rect>`;
      }).join("");
    }

    const ticks = [0, Math.floor((n - 1) / 2), n - 1].filter((v, i, arr) => v >= 0 && arr.indexOf(v) === i);
    const axis = ticks.map((i) => {
      const row = rows[i];
      if (!row) return "";
      const x = pad.l + step * i + step / 2;
      return `<text class="axis-label" x="${x.toFixed(1)}" y="${height - 9}" text-anchor="middle">${esc(shortDay(row.date))}</text>`;
    }).join("");

    const peakIdx = values.indexOf(Math.max(...values));
    const peak = rows[peakIdx];
    const summary = peak ? `峰值 ${shortDay(peak.date)} · ${formatDuration(peak.seconds)}` : "";

    return `<div class="chart-block">
      <svg class="trend-svg" viewBox="0 0 ${width} ${height}" role="img" aria-label="每日播放趋势">
        ${grid}${marks}${axis}
      </svg>
      <div class="chart-legend"><span class="legend-dot"></span><span>${metric === "seconds" ? "净播放时长" : "播放次数"}</span><span class="chart-summary">${esc(summary)}</span></div>
    </div>`;
  }

  function donut(segments, centerLabel) {
    const data = (segments || []).filter((s) => num(s.value) > 0);
    const total = data.reduce((sum, s) => sum + num(s.value), 0);
    const size = 168, r = 62, stroke = 18, cx = size / 2, cy = size / 2;
    const circumference = 2 * Math.PI * r;
    if (!total) {
      return `<div class="donut empty"><svg viewBox="0 0 ${size} ${size}"><circle cx="${cx}" cy="${cy}" r="${r}" fill="none" stroke="var(--soft-strong)" stroke-width="${stroke}"/></svg><div class="donut-center"><strong>0</strong><span>暂无数据</span></div></div>`;
    }
    let offset = 0;
    const arcs = data.map((s, i) => {
      const value = num(s.value);
      const len = (value / total) * circumference;
      const el = `<circle class="donut-arc" cx="${cx}" cy="${cy}" r="${r}" fill="none" stroke="${s.color || PALETTE[i % PALETTE.length]}" stroke-width="${stroke}" stroke-dasharray="${Math.max(0, len - 3).toFixed(2)} ${(circumference - len + 3).toFixed(2)}" stroke-dashoffset="${(-offset).toFixed(2)}" stroke-linecap="round" transform="rotate(-90 ${cx} ${cy})"><title>${esc(s.label)}：${formatCount(value)}</title></circle>`;
      offset += len;
      return el;
    }).join("");
    return `<div class="donut"><svg viewBox="0 0 ${size} ${size}">${arcs}</svg><div class="donut-center"><strong>${esc(centerLabel != null ? centerLabel : formatCount(total))}</strong><span>合计</span></div></div>`;
  }

  function barList(rows, opts) {
    const o = opts || {};
    const max = Math.max(1, ...rows.map((r) => num(o.metric === "count" ? r.count : r.time)));
    return rows.map((row, i) => {
      const value = num(o.metric === "count" ? row.count : row.time);
      const label = row.label || row.name || "—";
      return `<div class="bar-row">
        <span class="bar-rank">${i + 1}</span>
        <div class="bar-main">
          <div class="bar-head"><span class="bar-label" title="${esc(label)}">${esc(label)}</span><span class="bar-value">${esc(o.format ? o.format(value) : formatCount(value))}</span></div>
          <span class="bar-track"><i style="width:${pct(value, max).toFixed(1)}%"></i></span>
        </div>
      </div>`;
    }).join("");
  }

  function empty(message, hint) {
    return `<div class="empty"><span class="empty-mark">${icon("database")}</span><strong>${esc(message)}</strong>${hint ? `<p>${esc(hint)}</p>` : ""}</div>`;
  }

  function posterURL(id, width) {
    if (!id) return "";
    const w = width || 320;
    return `/emby/Items/${encodeURIComponent(id)}/Images/Primary?maxWidth=${w}&quality=90`;
  }

  // 海报容器：图片由宿主同源图片接口提供，失败时保留文字占位。
  function posterArt(id, opts) {
    const o = opts || {};
    const title = String(o.title || "");
    const tag = o.badge ? `<span class="poster-tag">${esc(o.badge)}</span>` : "";
    const url = posterURL(id, o.width || 320);
    return `<span class="poster-art ${o.size ? "poster-" + o.size : ""}">
      ${url ? `<img src="${url}" alt="" loading="lazy" decoding="async" data-poster>` : ""}
      <span class="poster-fallback">${esc(title.slice(0, 6) || "?")}</span>
      ${tag}
    </span>`;
  }

  function bindPosters(root) {
    (root || document).querySelectorAll("img[data-poster]").forEach((img) => {
      if (img.dataset.bound) return;
      img.dataset.bound = "1";
      img.addEventListener("load", () => {
        const wrap = img.parentElement;
        if (wrap) wrap.classList.add("is-loaded");
      }, { once: true });
      img.addEventListener("error", () => {
        const wrap = img.parentElement;
        img.remove();
        if (wrap) wrap.classList.add("is-fallback");
      }, { once: true });
    });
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
    let data = null;
    const text = await response.text();
    if (text) {
      try { data = JSON.parse(text); } catch { data = null; }
    }
    if (!response.ok) {
      const fallback = { 401: "登录已失效，请回到 NovaEmby 重新登录", 403: "当前账号没有权限", 503: "插件尚未就绪，请稍后重试" }[response.status] || `请求失败（${response.status}）`;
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
    toastTimer = setTimeout(() => { box.hidden = true; }, 4200);
  }

  window.Core = {
    icon, fillIcons, themeIcon, esc, num, clamp, formatCount, formatDuration, compactDuration, formatHours,
    pct, delta, parseStamp, formatStamp, shortDay, weekday, typeLabel, typeTone, PALETTE, sparkline,
    trendChart, donut, barList, empty, posterURL, posterArt, bindPosters, csrf, api, toast, niceMax, count: formatCount,
  };
})();
