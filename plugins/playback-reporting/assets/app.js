"use strict";
/* Playback Reporting — 页面逻辑。数据口径与 Emby Playback Reporting 一致。 */
(function () {
  const C = window.Core;
  const $ = (id) => document.getElementById(id);
  const state = {
    boot: null,
    view: "overview",
    days: 30,
    user: "",
    metric: "plays",
    detailUser: null,
    booting: false,
    loading: false,
    error: "",
    request: null,
    activity: { page: 1, size: 25, type: "", q: "", from: "", to: "", sort: "date_desc" },
    items: { type: "all", q: "" },
    query: { sql: "SELECT DateCreated, UserId, ItemName, ItemType, PlayDuration, PauseDuration FROM PlaybackActivity ORDER BY DateCreated DESC LIMIT 50", result: null, message: "", running: false },
    backups: [],
  };

  const VIEW_META = {
    overview: { title: "总览", eyebrow: "观看统计", sub: "播放次数、净播放时长与内容分布" },
    users: { title: "用户", eyebrow: "用户报表", sub: "按用户汇总播放次数、时长与最近活动" },
    items: { title: "内容", eyebrow: "内容报表", sub: "电影与剧集的播放次数、累计时长" },
    time: { title: "时段", eyebrow: "时段分布", sub: "一周 7×24 小时的播放时长热力图" },
    activity: { title: "播放明细", eyebrow: "原始记录", sub: "每条记录 = 一次播放行为" },
    query: { title: "自定义查询", eyebrow: "高级", sub: "对 PlaybackActivity 执行只读 SQL" },
    settings: { title: "设置与备份", eyebrow: "维护", sub: "数据保留、备份、导入与用户过滤" },
    user: { title: "用户详情", eyebrow: "用户报表", sub: "" },
  };

  let toastTimer = null;
  function toast(message) {
    const box = $("toast");
    box.textContent = message;
    box.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { box.hidden = true; }, 4200);
  }

  function showError(message) {
    state.error = message || "";
    const box = $("notice");
    if (!message) { box.hidden = true; return; }
    $("noticeText").textContent = message;
    box.hidden = false;
  }

  function setLoading(on) {
    state.loading = on;
    const view = $("view");
    view.classList.toggle("is-loading", on);
    if (on) view.setAttribute("aria-busy", "true"); else view.removeAttribute("aria-busy");
    $("refresh").disabled = on;
  }

  function cancelRequest() {
    if (state.request) { state.request.abort(); state.request = null; }
  }

  function newSignal() {
    cancelRequest();
    const controller = new AbortController();
    state.request = controller;
    return controller.signal;
  }

  function themeNow() {
    return document.documentElement.dataset.theme === "dark" ? "dark" : "light";
  }

  function applyTheme(value, persist) {
    const theme = value === "dark" ? "dark" : "light";
    document.documentElement.dataset.theme = theme;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", theme === "dark" ? "#0e1118" : "#f6f7fb");
    $("themeBtn").innerHTML = C.themeIcon(theme === "dark" ? "light" : "dark");
    $("themeBtn").setAttribute("aria-label", theme === "dark" ? "切换到浅色主题" : "切换到深色主题");
    if (persist) { try { localStorage.setItem("playback-reporting.theme", theme); } catch (e) { /* ignore */ } }
  }

  function initialTheme() {
    let saved = "";
    try { saved = localStorage.getItem("playback-reporting.theme") || ""; } catch (e) { /* ignore */ }
    if (saved === "dark" || saved === "light") { applyTheme(saved, false); return; }
    const dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    applyTheme(dark ? "dark" : "light", false);
  }

  // ───── 数据加载 ─────

  async function loadBoot(force) {
    if (state.boot && !force) return state.boot;
    state.booting = true;
    try {
      const boot = await C.api("./api/bootstrap", { signal: newSignal() });
      state.boot = boot;
      state.backups = boot.backups || [];
      renderChrome(boot);
      return boot;
    } finally {
      state.booting = false;
    }
  }

  function renderChrome(boot) {
    $("rowCount").textContent = C.formatCount(boot.counts ? boot.counts.rows : 0);
    $("versionLine").textContent = "v" + (boot.version || "1.0.0");
    $("zoneLine").textContent = boot.timeZone || "UTC";
    const select = $("userFilter");
    const current = state.user;
    const users = (boot.users || []).filter((u) => !u.deleted || u.plays > 0);
    select.innerHTML = '<option value="">全部用户</option>' + users.map((u) =>
      `<option value="${C.esc(u.id)}">${C.esc(u.name)}${u.excluded ? "（已排除）" : ""}${u.deleted ? "（已删除）" : ""}</option>`).join("");
    if (current && !users.some((u) => u.id === current)) {
      select.insertAdjacentHTML("beforeend", `<option value="${C.esc(current)}">${C.esc(current)}</option>`);
    }
    select.value = current;
    $("footNote").textContent = `时区 ${boot.timeZone || "UTC"} · 共 ${C.formatCount((boot.types || []).length)} 种内容类型`;
  }

  async function api(path, options) {
    const opts = options || {};
    return C.api(path, Object.assign({ signal: newSignal() }, opts));
  }

  let loadSeq = 0;
  async function load() {
    const seq = ++loadSeq;
    setLoading(true);
    showError("");
    try {
      await loadBoot(!state.boot);
      if (seq !== loadSeq) return;
      const view = state.view;
      let html = "";
      if (view === "overview") html = await viewOverview();
      else if (view === "users") html = await viewUsers();
      else if (view === "user") html = await viewUserDetail();
      else if (view === "items") html = await viewItems();
      else if (view === "time") html = await viewTime();
      else if (view === "activity") html = await viewActivity();
      else if (view === "query") html = viewQuery();
      else if (view === "settings") html = viewSettings();
      if (seq !== loadSeq) return;
      $("view").innerHTML = html;
      bindView(view);
      C.fillIcons($("view"));
      C.bindPosters($("view"));
      updateHeading();
    } catch (error) {
      if (error && error.name === "AbortError") return;
      if (seq === loadSeq) showError(error.message || String(error));
    } finally {
      if (seq === loadSeq) setLoading(false);
    }
  }

  function updateHeading() {
    const meta = VIEW_META[state.view] || VIEW_META.overview;
    $("eyebrow").textContent = meta.eyebrow;
    $("title").textContent = state.view === "user" && state.detailUser ? (state.bootUser || "用户详情") : meta.title;
    let sub = meta.sub;
    if (state.view === "user" && state.detailUser) sub = `${state.detailUser} · 近 ${state.days} 天`;
    if (state.user && ["overview", "users", "items", "time"].includes(state.view)) {
      const u = (state.boot.users || []).find((x) => x.id === state.user);
      sub = `${u ? u.name : state.user} · ${sub}`;
    }
    $("subtitle").textContent = sub;
    document.querySelectorAll("#nav .nav-item").forEach((btn) => {
      const active = btn.dataset.view === state.view || (state.view === "user" && btn.dataset.view === "users");
      btn.classList.toggle("is-active", active);
      btn.setAttribute("aria-current", active ? "page" : "false");
    });
    document.querySelectorAll("#range button").forEach((btn) => {
      const active = Number(btn.dataset.days) === state.days;
      btn.classList.toggle("is-active", active);
      btn.setAttribute("aria-pressed", String(active));
    });
    document.body.dataset.view = state.view;
  }

  function rangeText(range) {
    return range ? `${C.formatStamp(range.from, { dateOnly: true })} 至 ${C.formatStamp(range.to, { dateOnly: true })}` : "";
  }

  function deltaBadge(d) {
    return `<span class="delta ${d.dir}" title="与上一周期对比">${d.dir === "up" ? "↑" : d.dir === "down" ? "↓" : "→"} ${C.esc(d.text)}</span>`;
  }

  function kpi(label, value, unit, foot, extra) {
    return `<article class="card kpi">
      <div class="kpi-head"><span class="kpi-label">${C.esc(label)}</span>${extra || ""}</div>
      <div class="kpi-value">${C.esc(value)}${unit ? `<small>${C.esc(unit)}</small>` : ""}</div>
      <p class="kpi-foot">${foot || ""}</p>
    </article>`;
  }

  // ───── 剧集名展示 ─────

  // 存库的剧集名是 Emby 的风格「剧名 - s01e02 - 集名」（导出与兼容接口都靠它），
  // 页面上拆成「剧名 + 第 1 季 第 2 集 + 集名」，比 s01e02 好读。解析失败时原样显示。
  const EPISODE_RE = /^(.+?)\s*-\s*[sS](\d{1,2})[eE](\d{1,3})\s*(?:-\s*(.*))?$/;

  function splitItemName(name) {
    const raw = String(name == null ? "" : name);
    const m = EPISODE_RE.exec(raw);
    if (!m) return { raw: raw, series: raw, season: 0, episode: 0, episodeName: "", isEpisode: false };
    return {
      raw: raw,
      series: m[1].trim(),
      season: Number(m[2]),
      episode: Number(m[3]),
      episodeName: (m[4] || "").trim(),
      isEpisode: true,
    };
  }

  // 海报兜底文字、title 提示只显示剧名，避免被截成「怪奇物语 - s」。
  function displayTitle(name) {
    const info = splitItemName(name);
    return info.isEpisode ? info.series : info.raw;
  }

  function seasonLabel(season, episode) {
    return season > 0 ? `第 ${season} 季 第 ${episode} 集` : `第 ${episode} 集`;
  }

  function seasonCompact(season, episode) {
    return season > 0 ? `第${season}季第${episode}集` : `第${episode}集`;
  }

  // 明细里的「内容」列：剧集两行显示（剧名 + 季集徽章，第二行集名）。
  function contentCell(row) {
    const info = splitItemName(row.itemName);
    if (!info.isEpisode) {
      return `<strong class="ellipsis" title="${C.esc(info.raw)}">${C.esc(info.raw || "未知内容")}</strong>`;
    }
    const sub = info.episodeName && info.episodeName !== info.series ? `<small class="title-sub">${C.esc(info.episodeName)}</small>` : "";
    return `<span class="title-cell">
      <span class="title-main"><strong class="ellipsis" title="${C.esc(info.raw)}">${C.esc(info.series)}</strong>
        <span class="chip tone-teal se-chip">${C.esc(seasonLabel(info.season, info.episode))}</span></span>
      ${sub}
    </span>`;
  }

  // ───── 总览 ─────

  function posterTile(item) {
    const info = splitItemName(item.itemName);
    const title = info.isEpisode ? info.series : info.raw;
    const poster = C.posterArt(item.posterId || item.itemId, { title: title || info.raw, badge: C.typeLabel(item.itemType) });
    const se = info.isEpisode ? `${seasonCompact(info.season, info.episode)} · ` : "";
    return `<button type="button" class="poster-tile" data-goto-item="${C.esc(info.raw)}" title="${C.esc(info.raw)}">
      ${poster}
      <span class="poster-tile-name">${C.esc(title || "未知内容")}</span>
      <span class="poster-tile-meta">${C.esc(se)}${C.formatCount(item.plays)} 次 · ${C.formatDuration(item.seconds)}</span>
    </button>`;
  }

  function posterCard(record) {
    const info = splitItemName(record.itemName);
    const title = info.isEpisode ? info.series : info.raw;
    const se = info.isEpisode ? `<span class="se-inline">${C.esc(seasonCompact(info.season, info.episode))}</span> · ` : "";
    return `<button type="button" class="poster-card" data-goto-item="${C.esc(info.raw)}" title="${C.esc(info.raw)}">
      ${C.posterArt(record.posterId || record.itemId, { title: title || info.raw, badge: C.typeLabel(record.itemType) })}
      <span class="poster-card-name">${C.esc(title || "未知内容")}</span>
      <span class="poster-card-meta">${se}${C.esc(record.userName || "未知用户")} · ${C.formatDuration(record.seconds)}</span>
      <span class="poster-card-time">${C.formatStamp(record.date, { short: true })}</span>
    </button>`;
  }

  function seriesTile(s) {
    return `<button type="button" class="series-tile" data-series="${C.esc(s.name)}">
      ${C.posterArt(s.posterId, { title: s.name })}
      <span class="series-tile-body"><strong>${C.esc(s.name)}</strong>
        <small>${C.formatCount(s.plays)} 次 · ${C.formatDuration(s.seconds)} · ${C.formatCount(s.episodes)} 集</small></span>
    </button>`;
  }

  function userTile(u) {
    const known = (state.boot.users || []).find((x) => x.id === u.id);
    const excluded = u.excluded || (known && known.excluded);
    const deleted = u.deleted || (known && known.deleted);
    return `<div class="user-tile ${excluded ? "is-muted" : ""}" data-user-row="${C.esc(u.id)}">
      <button type="button" class="user-tile-main" data-user-open="${C.esc(u.id)}">
        ${C.posterArt(u.topPosterId || "", { title: u.topItem || u.name })}
        <span class="user-tile-body">
          <span class="user-tile-head"><span class="avatar sm">${C.esc((u.name || "?").slice(0, 1))}</span><strong>${C.esc(u.name)}</strong></span>
          <span class="user-tile-id">${C.esc(u.id)}${deleted ? " · 已删除" : ""}${excluded ? " · 已排除统计" : ""}</span>
          <span class="user-tile-nums"><b>${C.formatCount(u.plays)}</b> 次<span class="dot">·</span><b>${C.formatDuration(u.seconds)}</b></span>
          <span class="user-tile-last">${u.topItem ? "最近：" + C.esc(u.topItem) : "还没有播放记录"}</span>
          <span class="user-tile-sub">${u.lastSeen ? C.esc(u.lastSeen) + "前" : C.formatStamp(u.lastAt)}${u.client ? " · " + C.esc(u.client) : ""}</span>
        </span>
      </button>
      <button type="button" class="user-tile-toggle" data-user-toggle="${C.esc(u.id)}" data-excluded="${excluded ? "1" : "0"}">${excluded ? "恢复" : "排除"}</button>
    </div>`;
  }

  async function viewOverview() {
    const data = await api(`./api/overview?days=${state.days}&user=${encodeURIComponent(state.user)}`);
    const t = data.totals || {};
    const types = (data.types || []).map((row, i) => ({ label: C.typeLabel(row.label), value: row.count, time: row.time, color: C.PALETTE[i % C.PALETTE.length] }));
    const typeTotal = types.reduce((sum, x) => sum + x.value, 0);
    const daily = data.daily || [];
    const hasData = (t.plays || 0) > 0;
    const peak = data.peak || {};
    const sessions = data.sessions || [];
    const top = data.items || [];
    const recent = data.recent || [];
    return `
      <div class="view-stack">
        <div class="kpi-grid">
          ${kpi("播放次数", C.formatCount(t.plays), "次", `上一周期 ${C.formatCount(t.prevPlays)} 次`, deltaBadge(C.delta(t.plays, t.prevPlays)))}
          ${kpi("净播放时长", C.formatHours(t.seconds), "小时", `平均每次 ${C.formatDuration(t.avgSeconds)}`, deltaBadge(C.delta(t.seconds, t.prevSeconds)))}
          ${kpi("活跃用户", C.formatCount(t.users), "位", `目录中共 ${C.formatCount((state.boot.users || []).length)} 位用户`, "")}
          ${kpi("观看内容", C.formatCount(t.items), "项", `峰值日 ${peak.date ? C.shortDay(peak.date) : "—"} · ${C.formatDuration(peak.seconds)}`, "")}
        </div>

        <section class="split split-2">
          <article class="card chart-card">
            <header class="card-head">
              <div><h2>播放趋势</h2><p class="muted">${rangeText(data.range)} · 按宿主时区自然日</p></div>
              <div class="segmented small" id="metricSwitch" role="group" aria-label="图表指标">
                <button type="button" data-metric="plays" class="${state.metric === "plays" ? "is-active" : ""}">次数</button>
                <button type="button" data-metric="seconds" class="${state.metric === "seconds" ? "is-active" : ""}">时长</button>
              </div>
            </header>
            <div class="chart-body">${C.trendChart(daily, state.metric)}</div>
            <footer class="card-foot">
              <span>${C.icon("calendar")} ${C.formatCount(daily.length)} 天</span>
              <span>平均 ${C.formatCount(t.plays && daily.length ? Math.round(t.plays / daily.length) : 0)} 次/天</span>
              <span>${C.formatHours(t.seconds && daily.length ? t.seconds / daily.length : 0)} 小时/天</span>
            </footer>
          </article>

          <article class="card">
            <header class="card-head"><div><h2>内容类型</h2><p class="muted">按播放次数</p></div></header>
            ${hasData ? `<div class="donut-row">${C.donut(types, C.formatCount(typeTotal))}
              <ul class="legend">${types.map((x) => `<li><span class="legend-swatch" style="background:${x.color}"></span><span class="legend-label">${C.esc(x.label)}</span><span class="legend-value">${C.formatCount(x.value)} <small>${C.formatDuration(x.time)}</small></span></li>`).join("")}</ul>
            </div>` : C.empty("还没有播放记录", "启用插件并开始播放后，这里会出现统计。")}
            <div class="divider"></div>
            <header class="card-head compact"><div><h3>客户端</h3></div><span class="muted small">按净播放时长</span></header>
            ${(data.clients || []).length ? C.barList((data.clients || []).slice(0, 5).map((r) => ({ label: r.label || "未知", time: r.time })), { format: C.formatDuration }) : `<p class="muted small">暂无客户端数据</p>`}
          </article>
        </section>

        <section class="split split-hot">
          <article class="card">
            <header class="card-head"><div><h2>热门内容</h2><p class="muted">按播放次数 · 点击查看播放记录</p></div>
              <span class="muted small">${C.formatCount(top.length)} 项</span></header>
            ${top.length ? `<div class="poster-grid">${top.slice(0, 8).map(posterTile).join("")}</div>` : C.empty("暂无内容数据")}
          </article>

          <article class="card">
            <header class="card-head"><div><h2>用户排行</h2><p class="muted">按净播放时长</p></div><span class="muted small">${C.formatCount((data.users || []).length)} 位</span></header>
            ${(data.users || []).length ? `<div class="rank-list">${(data.users || []).slice(0, 6).map((u, i) => `
              <button type="button" class="rank-item" data-user="${C.esc(u.userId)}">
                <span class="rank-no">${i + 1}</span>
                <span class="avatar">${C.esc((u.userName || "?").slice(0, 1))}</span>
                <span class="rank-main"><strong>${C.esc(u.userName)}</strong><small>${C.formatCount(u.plays)} 次播放</small></span>
                <span class="rank-value">${C.formatDuration(u.seconds)}</span>
              </button>`).join("")}</div>` : C.empty("暂无用户数据")}
            <div class="divider"></div>
            <header class="card-head compact"><div><h3>设备</h3></div><span class="muted small">按净播放时长</span></header>
            ${(data.devices || []).length ? C.barList((data.devices || []).slice(0, 5).map((r) => ({ label: r.label || "未知设备", time: r.time })), { format: C.formatDuration }) : `<p class="muted small">暂无设备数据</p>`}
          </article>
        </section>

        <section class="card">
          <header class="card-head"><div><h2>最近播放</h2><p class="muted">最新 ${Math.min(10, recent.length)} 条记录</p></div>
            <button type="button" class="btn btn-ghost" data-view-jump="activity">全部明细 ${C.icon("next")}</button></header>
          ${recent.length ? `<div class="poster-strip">${recent.slice(0, 10).map(posterCard).join("")}</div>` : C.empty("暂无播放记录")}
        </section>

        <section class="card">
          <header class="card-head"><div><h2>实时会话</h2><p class="muted">插件正在跟踪的播放</p></div><span class="muted small">进行中 ${sessions.length}</span></header>
          ${sessions.length ? `<div class="session-grid">${sessions.slice(0, 6).map((s) => `
            <article class="session-card">
              <div class="session-top"><span class="pulse"></span><strong>${C.esc(s.user_name)}</strong><span class="status-badge">播放中</span></div>
              <p class="session-title" title="${C.esc(s.item_name)}">${C.esc(s.item_name || "未知内容")}</p>
              <p class="session-meta">${C.esc([s.device_name, s.client_name].filter(Boolean).join(" · ") || "设备未知")}</p>
              <div class="session-progress"><span>已记录 ${C.formatDuration(s.duration)}</span></div>
            </article>`).join("")}</div>` : `<p class="muted small">当前没有正在记录的播放会话</p>`}
        </section>
      </div>`;
  }

  // ───── 用户 ─────

  async function viewUsers() {
    const data = await api(`./api/users?days=${state.days}`);
    const users = data.users || [];
    const active = users.filter((u) => u.plays > 0 && !u.excluded);
    const counted = users.filter((u) => !u.excluded);
    const totalSeconds = counted.reduce((sum, u) => sum + C.num(u.seconds), 0);
    return `<div class="view-stack">
      <div class="kpi-grid kpi-3">
        ${kpi("用户总数", C.formatCount(users.length), "位", `参与统计 ${C.formatCount(counted.length)} 位`)}
        ${kpi("活跃用户", C.formatCount(active.length), "位", counted.length ? `占比 ${Math.round((active.length / counted.length) * 100)}%` : "暂无播放")}
        ${kpi("总播放时长", C.formatHours(totalSeconds), "小时", `人均 ${C.formatDuration(active.length ? totalSeconds / active.length : 0)}`)}
      </div>
      <section class="card">
        <header class="card-head">
          <div><h2>用户</h2><p class="muted">播放次数与时长来自 PlaybackActivity；排除的用户不参与统计。</p></div>
          <label class="search-field">${C.icon("search")}<input id="userSearch" type="search" placeholder="搜索用户" autocomplete="off"></label>
        </header>
        <div class="user-grid">${users.map(userTile).join("") || C.empty("还没有用户记录", "开始播放后，用户会自动出现在这里。")}</div>
      </section>
    </div>`;
  }

  async function viewUserDetail() {
    if (!state.detailUser) { state.view = "users"; return viewUsers(); }
    const data = await api(`./api/user/${encodeURIComponent(state.detailUser)}?days=${state.days}`);
    state.bootUser = data.user ? data.user.name : state.detailUser;
    const t = data.totals || {};
    const daily = data.daily || [];
    const hourlyGrid = data.hourly || {};
    return `<div class="view-stack">
      <div class="view-actions"><button type="button" class="btn btn-ghost" data-user-back>${C.icon("back")} 返回用户列表</button></div>
      <div class="kpi-grid">
        ${kpi("播放次数", C.formatCount(t.plays), "次", `近 ${state.days} 天`, "")}
        ${kpi("净播放时长", C.formatHours(t.seconds), "小时", `平均每次 ${C.formatDuration(t.avgSeconds)}`, "")}
        ${kpi("观看内容", C.formatCount(t.items), "项", `近 ${state.days} 天去重内容`, "")}
        ${kpi("最近活动", (data.recent && data.recent[0]) ? C.formatStamp(data.recent[0].date) : "—", "", "该用户最近一条播放记录", "")}
      </div>
      <section class="split split-2">
        <article class="card chart-card">
          <header class="card-head"><div><h2>播放趋势</h2><p class="muted">${rangeText(data.range)}</p></div>
            <div class="segmented small" id="metricSwitch" role="group" aria-label="图表指标">
              <button type="button" data-metric="plays" class="${state.metric === "plays" ? "is-active" : ""}">次数</button>
              <button type="button" data-metric="seconds" class="${state.metric === "seconds" ? "is-active" : ""}">时长</button>
            </div></header>
          <div class="chart-body">${C.trendChart(daily, state.metric)}</div>
        </article>
        <article class="card">
          <header class="card-head"><div><h2>常看内容</h2><p class="muted">按播放次数</p></div></header>
          ${(data.items || []).length ? `<div class="poster-grid poster-grid-sm">${(data.items || []).slice(0, 8).map(posterTile).join("")}</div>` : C.empty("暂无数据")}
        </article>
      </section>
      <section class="split split-2">
        <article class="card"><header class="card-head"><div><h2>客户端</h2><p class="muted">净播放时长</p></div></header>${(data.clients || []).length ? C.barList(data.clients.slice(0, 8), { format: C.formatDuration }) : `<p class="muted small">暂无客户端数据</p>`}</article>
        <article class="card"><header class="card-head"><div><h2>设备</h2><p class="muted">净播放时长</p></div></header>${(data.devices || []).length ? C.barList(data.devices.slice(0, 8), { format: C.formatDuration }) : `<p class="muted small">暂无设备数据</p>`}</article>
      </section>
      <section class="card"><header class="card-head"><div><h2>时段分布</h2><p class="muted">7×24 小时净播放时长</p></div></header>${heatmap(hourlyGrid)}</section>
      <section class="card"><header class="card-head"><div><h2>最近播放</h2></div></header>${(data.recent || []).length ? activityTable(data.recent, { compact: true }) : C.empty("暂无记录")}</section>
    </div>`;
  }

  // ───── 内容 ─────

  async function viewItems() {
    const data = await api(`./api/items?days=${state.days}&user=${encodeURIComponent(state.user)}&type=${encodeURIComponent(state.items.type)}&q=${encodeURIComponent(state.items.q)}`);
    const rows = data.rows || [];
    const series = data.series || [];
    const showSeries = (state.items.type === "all" || state.items.type === "Episode") && series.length > 0;
    return `<div class="view-stack">
      <section class="card">
        <header class="card-head wrap">
          <div class="field-row">
            <div class="segmented" id="itemTypeSwitch" role="group" aria-label="内容类型">
              <button type="button" data-item-type="all" class="${state.items.type === "all" ? "is-active" : ""}">全部</button>
              <button type="button" data-item-type="Movie" class="${state.items.type === "Movie" ? "is-active" : ""}">电影</button>
              <button type="button" data-item-type="Episode" class="${state.items.type === "Episode" ? "is-active" : ""}">剧集</button>
            </div>
            <label class="search-field">${C.icon("search")}<input id="itemSearch" type="search" value="${C.esc(state.items.q)}" placeholder="搜索内容名称（回车）" autocomplete="off"></label>
          </div>
          <span class="muted small">近 ${state.days} 天 · ${C.formatCount(rows.length)} 项</span>
        </header>
        ${showSeries ? `<div class="series-strip">${series.map(seriesTile).join("")}</div>` : ""}
      </section>
      <section class="card">
        <header class="card-head"><div><h2>内容</h2><p class="muted">播放次数 = 记录条数；时长 = PlayDuration − PauseDuration</p></div></header>
        ${rows.length ? `<div class="poster-grid poster-grid-wide">${rows.map(posterTile).join("")}</div>` : C.empty("暂无内容数据", "换一个时间范围或类型试试。")}
      </section>
    </div>`;
  }

  // ───── 时段 ─────

  async function viewTime() {
    const data = await api(`./api/hourly?days=${state.days}&user=${encodeURIComponent(state.user)}`);
    const grid = data.grid || {};
    const peak = data.peak || {};
    let peakText = "—";
    if (peak.key) {
      const [d, h] = peak.key.split("-");
      peakText = `周${["日", "一", "二", "三", "四", "五", "六"][Number(d)]} ${String(h).padStart(2, "0")}:00–${String((Number(h) + 1) % 24).padStart(2, "0")}:00`;
    }
    return `<div class="view-stack">
      <div class="kpi-grid kpi-3">
        ${kpi("峰值时段", peakText, "", `该时段净播放 ${C.formatDuration(peak.seconds)}`, "")}
        ${kpi("统计范围", `${state.days} 天`, "", "按宿主时区把记录拆分到小时", "")}
        ${kpi("统计用户", state.user ? ((state.boot.users || []).find((u) => u.id === state.user) || {}).name || state.user : "全部用户", "", "排除名单中的用户不计入")}
      </div>
      <section class="card">
        <header class="card-head"><div><h2>一周播放热力图</h2><p class="muted">单元格颜色越深表示该时段的净播放时长越长；跨小时的记录按分钟拆分到对应小时。</p></div></header>
        ${heatmap(grid, { large: true })}
        <footer class="card-foot"><span>${C.icon("clock")} 时区 ${C.esc((state.boot && state.boot.timeZone) || "UTC")}</span><span>颜色分级：低 → 高</span></footer>
      </section>
    </div>`;
  }

  function heatmap(grid, opts) {
    const o = opts || {};
    const values = Object.values(grid || {}).map(C.num);
    const max = Math.max(1, ...values);
    const dayNames = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
    let head = '<div class="heat-hour-row"><span class="heat-day-label"></span>';
    for (let h = 0; h < 24; h++) head += `<span class="heat-hour">${h % 3 === 0 ? h : ""}</span>`;
    head += "</div>";
    let body = "";
    for (let d = 0; d < 7; d++) {
      body += `<div class="heat-row"><span class="heat-day-label">${dayNames[d]}</span>`;
      for (let h = 0; h < 24; h++) {
        const v = C.num(grid[`${d}-${String(h).padStart(2, "0")}`]);
        const level = v <= 0 ? 0 : Math.min(5, Math.ceil((v / max) * 5));
        body += `<span class="heat-cell heat-${level}" title="${dayNames[d]} ${String(h).padStart(2, "0")}:00 · ${C.formatDuration(v)}"></span>`;
      }
      body += "</div>";
    }
    return `<div class="heatmap ${o.large ? "heatmap-large" : ""}">${head}${body}
      <div class="heat-scale"><span>少</span><i class="heat-1"></i><i class="heat-2"></i><i class="heat-3"></i><i class="heat-4"></i><i class="heat-5"></i><span>多</span></div>
    </div>`;
  }

  // ───── 明细 ─────

  function activityTable(rows, opts) {
    const o = opts || {};
    return `<div class="table-wrap"><table class="data-table activity-table">
      <thead><tr><th class="poster-col"><span class="sr-only">海报</span></th><th>时间</th>${o.compact ? "" : "<th>用户</th>"}<th>内容</th><th>类型</th><th>客户端 / 设备</th><th class="num">净时长</th>${o.compact ? "" : "<th class=\"num\">暂停</th><th class=\"actions\">操作</th>"}</tr></thead>
      <tbody>${rows.map((r) => `
        <tr>
          <td class="poster-cell">${C.posterArt(r.posterId || r.itemId, { title: displayTitle(r.itemName), size: "xs" })}</td>
          <td class="muted nowrap">${C.formatStamp(r.date)}</td>
          ${o.compact ? "" : `<td>${C.esc(r.userName || "未知用户")}</td>`}
          <td>${contentCell(r)}</td>
          <td><span class="chip tone-${C.typeTone(r.itemType)}">${C.esc(C.typeLabel(r.itemType))}</span></td>
          <td class="muted ellipsis">${C.esc([r.clientName, r.deviceName].filter(Boolean).join(" · ") || "—")}</td>
          <td class="num">${C.formatDuration(r.seconds)}</td>
          ${o.compact ? "" : `<td class="num muted">${C.formatDuration(r.pauseDuration)}</td>
          <td class="actions"><button type="button" class="icon-btn small danger" data-delete-row="${r.rowId}" aria-label="删除这条记录" title="删除这条记录">${C.icon("trash")}</button></td>`}
        </tr>`).join("")}
      </tbody></table></div>`;
  }

  async function viewActivity() {
    const a = state.activity;
    const qs = new URLSearchParams({ page: String(a.page), size: String(a.size), sort: a.sort });
    if (a.user || state.user) qs.set("user", a.user || state.user);
    if (a.type) qs.set("type", a.type);
    if (a.q) qs.set("q", a.q);
    if (a.from) qs.set("from", a.from);
    if (a.to) qs.set("to", a.to);
    const data = await api(`./api/activity?${qs.toString()}`);
    state.activity.page = data.page || 1;
    const pages = data.pages || 1;
    const types = (state.boot.types || []).map((t) => `<option value="${C.esc(t)}" ${a.type === t ? "selected" : ""}>${C.esc(C.typeLabel(t))}</option>`).join("");
    return `<div class="view-stack">
      <section class="card">
        <div class="filter-bar">
          <label class="field"><span>从</span><input type="date" id="actFrom" value="${C.esc(a.from)}"></label>
          <label class="field"><span>到</span><input type="date" id="actTo" value="${C.esc(a.to)}"></label>
          <label class="field"><span>类型</span><select id="actType"><option value="">全部类型</option>${types}</select></label>
          <label class="field grow"><span>搜索</span><input type="search" id="actSearch" value="${C.esc(a.q)}" placeholder="片名、客户端、设备"></label>
          <label class="field"><span>排序</span><select id="actSort">
            <option value="date_desc" ${a.sort === "date_desc" ? "selected" : ""}>最近播放</option>
            <option value="date_asc" ${a.sort === "date_asc" ? "selected" : ""}>最早播放</option>
            <option value="duration_desc" ${a.sort === "duration_desc" ? "selected" : ""}>时长从长到短</option>
            <option value="duration_asc" ${a.sort === "duration_asc" ? "selected" : ""}>时长从短到长</option>
          </select></label>
          <button type="button" class="btn" id="actApply">应用筛选</button>
          <button type="button" class="btn btn-ghost" id="actReset">清除</button>
        </div>
        <header class="card-head compact">
          <div><h2>全部记录</h2><p class="muted">${C.formatCount(data.total)} 条 · 净时长 ${C.formatDuration(data.summary ? data.summary.seconds : 0)}</p></div>
          <a class="btn btn-ghost" href="./api/export" download>${C.icon("download")} 导出 TSV</a>
        </header>
        ${(data.rows || []).length ? activityTable(data.rows) : C.empty("没有符合条件的记录", "调整筛选条件，或等待新的播放产生。")}
        ${pages > 1 ? `<div class="pager">
          <button type="button" class="btn btn-ghost" id="pagePrev" ${state.activity.page <= 1 ? "disabled" : ""}>${C.icon("back")} 上一页</button>
          <span class="muted">第 ${state.activity.page} / ${pages} 页</span>
          <button type="button" class="btn btn-ghost" id="pageNext" ${state.activity.page >= pages ? "disabled" : ""}>下一页 ${C.icon("next")}</button>
        </div>` : ""}
      </section>
    </div>`;
  }

  // ───── 查询 ─────

  function viewQuery() {
    const q = state.query;
    let result = "";
    if (q.message) result += `<div class="notice soft">${C.esc(q.message)}</div>`;
    if (q.result) {
      const cols = q.result.colums || [];
      const rows = q.result.results || [];
      result += `<div class="table-wrap"><table class="data-table"><thead><tr>${cols.map((c) => `<th>${C.esc(c)}</th>`).join("")}</tr></thead>
        <tbody>${rows.slice(0, 500).map((row) => `<tr>${row.map((cell) => `<td>${C.esc(cell)}</td>`).join("")}</tr>`).join("") || `<tr><td colspan="${Math.max(1, cols.length)}" class="muted">没有数据</td></tr>`}</tbody></table></div>
        <p class="muted small table-note">显示 ${Math.min(500, rows.length)} / ${rows.length} 行。</p>`;
    }
    return `<div class="view-stack">
      <section class="card">
        <header class="card-head"><div><h2>只读 SQL</h2><p class="muted">表 <code>PlaybackActivity</code>（Emby 同构）与 <code>UserList</code>。仅允许单条 SELECT。</p></div>
          <button type="button" class="btn btn-primary" id="runQuery" ${q.running ? "disabled" : ""}>${C.icon("play")} 运行</button></header>
        <textarea id="sqlInput" class="code-input" spellcheck="false" rows="7">${C.esc(q.sql)}</textarea>
        <div class="examples"><span class="muted small">示例：</span>
          <button type="button" class="chip-btn" data-sql="SELECT strftime('%Y-%m-%d', DateCreated) AS day, COUNT(*) AS plays, SUM(PlayDuration - PauseDuration) AS seconds FROM PlaybackActivity GROUP BY day ORDER BY day DESC LIMIT 30">每日次数与时长</button>
          <button type="button" class="chip-btn" data-sql="SELECT ItemName, COUNT(*) AS plays, SUM(PlayDuration - PauseDuration) AS seconds FROM PlaybackActivity GROUP BY ItemName ORDER BY plays DESC LIMIT 20">播放最多的内容</button>
          <button type="button" class="chip-btn" data-sql="SELECT UserId, COUNT(*) AS plays, SUM(PlayDuration - PauseDuration) AS seconds, MAX(DateCreated) AS last_seen FROM PlaybackActivity GROUP BY UserId ORDER BY seconds DESC">用户汇总</button>
        </div>
      </section>
      <section class="card"><header class="card-head"><div><h2>结果</h2></div></header>${result || C.empty("还没有运行查询", "选择示例或输入 SQL 后点击“运行”。")}</section>
    </div>`;
  }

  // ───── 设置 ─────

  function viewSettings() {
    const boot = state.boot || {};
    const cfg = boot.config || {};
    const configRows = [
      ["记录电影", cfg.recordMovies ? "开启" : "关闭"],
      ["记录剧集", cfg.recordEpisodes ? "开启" : "关闭"],
      ["记录其他类型", cfg.recordOther ? "开启" : "关闭"],
      ["数据保留天数", cfg.retentionDays ? `${cfg.retentionDays} 天` : "永久"],
      ["最多记录数", C.formatCount(cfg.maxRows)],
      ["忽略短播放", cfg.ignoreShorterThan ? `${cfg.ignoreShorterThan} 秒` : "不过滤"],
    ];
    const users = (boot.users || []);
    return `<div class="view-stack">
      <section class="split split-2">
        <article class="card">
          <header class="card-head"><div><h2>采集配置</h2><p class="muted">在 NovaEmby 的插件设置中修改，保存后立即生效。</p></div></header>
          <dl class="setting-list">${configRows.map(([k, v]) => `<div><dt>${C.esc(k)}</dt><dd>${C.esc(v)}</dd></div>`).join("")}</dl>
        </article>
        <article class="card">
          <header class="card-head"><div><h2>运行状态</h2><p class="muted">插件与数据库信息</p></div></header>
          <dl class="setting-list">
            <div><dt>插件版本</dt><dd>v${C.esc(boot.version || "")}</dd></div>
            <div><dt>时区</dt><dd>${C.esc(boot.timeZone || "")}</dd></div>
            <div><dt>播放记录</dt><dd>${C.formatCount(boot.counts ? boot.counts.rows : 0)} 条</dd></div>
            <div><dt>进行中会话</dt><dd>${C.formatCount((boot.sessions || []).length)}</dd></div>
            <div><dt>收到事件</dt><dd>${C.formatCount(boot.events || 0)}</dd></div>
            <div><dt>未识别事件</dt><dd>${C.formatCount(boot.unsupported || 0)}</dd></div>
          </dl>
        </article>
      </section>

      <section class="card">
        <header class="card-head"><div><h2>备份与导入</h2><p class="muted">TSV 格式与 Emby Playback Reporting 的 save_backup / load_backup 互通。</p></div>
          <div class="field-row">
            <button type="button" class="btn" id="makeBackup">${C.icon("database")} 生成备份</button>
            <a class="btn btn-ghost" href="./api/export" download>${C.icon("download")} 导出全部</a>
          </div></header>
        <div class="backup-grid">
          <div>
            <h3>已有备份</h3>
            ${(state.backups || []).length ? `<ul class="backup-list">${state.backups.map((name) => `<li><span>${C.esc(name)}</span></li>`).join("")}</ul>` : `<p class="muted small">插件数据目录下还没有备份文件。</p>`}
          </div>
          <div>
            <h3>导入 TSV</h3>
            <label class="file-field" for="importFile">${C.icon("upload")}<span id="fileLabel">选择 TSV 文件</span><input type="file" id="importFile" accept=".tsv,.txt"></label>
            <textarea id="importText" class="code-input" rows="4" placeholder="或直接粘贴 TSV 内容（DateCreated, UserId, ItemId… 12 列）"></textarea>
            <button type="button" class="btn" id="runImport">${C.icon("upload")} 导入</button>
          </div>
        </div>
      </section>

      <section class="split split-2">
        <article class="card">
          <header class="card-head"><div><h2>参与统计的用户</h2><p class="muted">被排除的用户仍会保留记录，但不计入任何报表。</p></div></header>
          <div class="user-chips">${users.map((u) => `<button type="button" class="user-chip ${u.excluded ? "is-excluded" : ""}" data-chip-user="${C.esc(u.id)}" data-excluded="${u.excluded ? "1" : "0"}" title="点击${u.excluded ? "恢复统计" : "排除统计"}">
            <span class="avatar xs">${C.esc((u.name || "?").slice(0, 1))}</span>${C.esc(u.name)}${u.excluded ? ` <small>已排除</small>` : ""}</button>`).join("") || `<p class="muted small">暂无用户</p>`}</div>
        </article>
        <article class="card danger-zone">
          <header class="card-head"><div><h2>危险操作</h2><p class="muted">无法撤销；建议先导出或生成备份。</p></div></header>
          <div class="danger-row"><div><strong>清空全部播放记录</strong><p class="muted small">删除 PlaybackActivity 中的所有行。</p></div>
            <button type="button" class="btn btn-danger" id="clearAll">${C.icon("trash")} 清空</button></div>
        </article>
      </section>
    </div>`;
  }

  // ───── 事件绑定 ─────

  function bindView(view) {
    const root = $("view");
    if (state.viewAbort) state.viewAbort.abort();
    state.viewAbort = new AbortController();
    const viewSignal = { signal: state.viewAbort.signal };
    if (view === "overview" || view === "user") {
      const metricSwitch = $("metricSwitch");
      if (metricSwitch) metricSwitch.addEventListener("click", (e) => {
        const btn = e.target.closest("[data-metric]");
        if (!btn) return;
        state.metric = btn.dataset.metric;
        load();
      });
    }
    if (view === "users") {
      const search = $("userSearch");
      if (search) search.addEventListener("input", () => {
        const q = search.value.trim().toLowerCase();
        root.querySelectorAll("[data-user-row]").forEach((tr) => {
          const text = tr.textContent.toLowerCase();
          tr.hidden = q !== "" && !text.includes(q);
        });
      });
      root.addEventListener("click", async (e) => {
        const open = e.target.closest("[data-user-open]");
        const row = e.target.closest("[data-user-row]");
        const toggle = e.target.closest("[data-user-toggle]");
        if (toggle) {
          e.stopPropagation();
          const id = toggle.dataset.userToggle;
          const excluded = toggle.dataset.excluded === "1";
          await writeAction(`./api/users/${encodeURIComponent(id)}/${excluded ? "include" : "exclude"}`, {});
          await loadBoot(true);
          toast(excluded ? "已恢复该用户的统计" : "已将该用户从统计中排除");
          load();
          return;
        }
        if (open) { state.detailUser = open.dataset.userOpen; switchView("user"); return; }
        if (row) { state.detailUser = row.dataset.userRow; switchView("user"); }
      }, viewSignal);
    }
    if (view === "user") {
      const back = root.querySelector("[data-user-back]");
      if (back) back.addEventListener("click", () => switchView("users"));
    }
    if (view === "items") {
      const typeSwitch = $("itemTypeSwitch");
      if (typeSwitch) typeSwitch.addEventListener("click", (e) => {
        const btn = e.target.closest("[data-item-type]");
        if (!btn) return;
        state.items.type = btn.dataset.itemType;
        load();
      });
      const search = $("itemSearch");
      if (search) {
        search.addEventListener("keydown", (e) => {
          if (e.key === "Enter") { state.items.q = search.value.trim(); load(); }
        });
        search.addEventListener("change", () => { state.items.q = search.value.trim(); load(); });
      }
      root.addEventListener("click", (e) => {
        const series = e.target.closest("[data-series]");
        if (series) {
          state.activity = { page: 1, size: 25, type: "Episode", q: series.dataset.series, from: "", to: "", sort: "date_desc" };
          switchView("activity");
        }
      });
    }
    if (view === "activity") {
      $("actApply").addEventListener("click", () => {
        state.activity.from = $("actFrom").value;
        state.activity.to = $("actTo").value;
        state.activity.type = $("actType").value;
        state.activity.q = $("actSearch").value.trim();
        state.activity.sort = $("actSort").value;
        state.activity.page = 1;
        load();
      });
      $("actReset").addEventListener("click", () => {
        state.activity = { page: 1, size: 25, type: "", q: "", from: "", to: "", sort: "date_desc" };
        load();
      });
      const prev = $("pagePrev"), next = $("pageNext");
      if (prev) prev.addEventListener("click", () => { state.activity.page = Math.max(1, state.activity.page - 1); load(); });
      if (next) next.addEventListener("click", () => { state.activity.page += 1; load(); });
      root.addEventListener("click", async (e) => {
        const del = e.target.closest("[data-delete-row]");
        if (!del) return;
        if (!window.confirm("删除这条播放记录？媒体文件不会受影响。")) return;
        await writeAction(`./api/activity/${encodeURIComponent(del.dataset.deleteRow)}`, undefined, "DELETE");
        toast("记录已删除");
        await loadBoot(true);
        load();
      }, viewSignal);
    }
    if (view === "query") {
      $("runQuery").addEventListener("click", runQuery);
      root.querySelectorAll("[data-sql]").forEach((btn) => btn.addEventListener("click", () => {
        state.query.sql = btn.dataset.sql;
        $("sqlInput").value = state.query.sql;
      }));
    }
    if (view === "settings") {
      $("makeBackup").addEventListener("click", async () => {
        const res = await writeAction("./api/backup", {});
        toast("已生成备份 " + (res && res.file ? res.file : ""));
        state.backups = (await C.api("./api/backups")).backups || [];
        load();
      });
      $("runImport").addEventListener("click", importTSV);
      $("importFile").addEventListener("change", async (e) => {
        const file = e.target.files && e.target.files[0];
        if (!file) return;
        const text = await file.text();
        $("importText").value = text;
        const label = $("fileLabel");
        if (label) label.textContent = file.name;
        toast(`已读取 ${file.name}（${C.formatCount(text.length)} 字符）`);
      });
      root.querySelectorAll("[data-chip-user]").forEach((chip) => chip.addEventListener("click", async () => {
        const id = chip.dataset.chipUser;
        const excluded = chip.dataset.excluded === "1";
        await writeAction(`./api/users/${encodeURIComponent(id)}/${excluded ? "include" : "exclude"}`, {});
        await loadBoot(true);
        toast(excluded ? "已恢复统计" : "已排除统计");
        load();
      }));
      $("clearAll").addEventListener("click", async () => {
        if (!window.confirm("确定清空全部播放记录？此操作无法撤销，建议先导出备份。")) return;
        if (!window.confirm("再次确认：所有用户的所有播放记录都会被删除。")) return;
        const res = await writeAction("./api/clear", { confirm: true });
        toast(`已清空 ${C.formatCount(res && res.removed)} 条记录`);
        await loadBoot(true);
        load();
      });
    }
    // 通用：跳转明细 / 内容记录
    root.addEventListener("click", (e) => {
      const gotoItem = e.target.closest("[data-goto-item]");
      if (gotoItem) {
        state.activity = { page: 1, size: 25, type: "", q: gotoItem.dataset.gotoItem, from: "", to: "", sort: "date_desc" };
        switchView("activity");
        return;
      }
      const jump = e.target.closest("[data-view-jump]");
      if (jump) switchView(jump.dataset.viewJump);
      const user = e.target.closest("[data-user]");
      if (user) { state.detailUser = user.dataset.user; switchView("user"); }
    }, viewSignal);
  }

  async function writeAction(path, body, method) {
    try {
      return await C.api(path, { method: method || "POST", body: body || {} });
    } catch (error) {
      toast(error.message || String(error));
      throw error;
    }
  }

  async function runQuery() {
    if (state.query.running) return;
    const sql = $("sqlInput").value.trim();
    if (!sql) { toast("请输入 SQL"); return; }
    state.query.running = true;
    state.query.sql = sql;
    $("runQuery").disabled = true;
    try {
      const result = await C.api("./user_usage_stats/submit_custom_query", { method: "POST", body: { CustomQueryString: sql, ReplaceUserId: false } });
      state.query.result = result;
      state.query.message = result && result.message ? result.message : "";
    } catch (error) {
      state.query.result = null;
      state.query.message = error.message || String(error);
    } finally {
      state.query.running = false;
      load();
    }
  }

  async function importTSV() {
    const text = $("importText").value;
    if (!text.trim()) { toast("请选择文件或粘贴 TSV 内容"); return; }
    if (!window.confirm("导入会追加记录（相同时间/用户/内容的重复行会跳过）。继续？")) return;
    try {
      const res = await writeAction("./api/import", { tsv: text });
      toast(`已导入 ${C.formatCount(res && res.imported)} 条记录`);
      $("importText").value = "";
      await loadBoot(true);
      load();
    } catch (error) { /* toast 已提示 */ }
  }

  function switchView(view) {
    state.view = view;
    if (view !== "user") state.detailUser = null;
    load();
  }

  // ───── 初始化 ─────

  function bindChrome() {
    $("nav").addEventListener("click", (e) => {
      const btn = e.target.closest("[data-view]");
      if (btn) { state.detailUser = null; switchView(btn.dataset.view); }
    });
    $("range").addEventListener("click", (e) => {
      const btn = e.target.closest("[data-days]");
      if (!btn) return;
      state.days = Number(btn.dataset.days) || 30;
      load();
    });
    $("userFilter").addEventListener("change", () => {
      state.user = $("userFilter").value;
      state.activity.user = "";
      state.detailUser = null;
      load();
    });
    $("refresh").addEventListener("click", () => load());
    $("retry").addEventListener("click", () => load());
    $("themeBtn").addEventListener("click", () => applyTheme(themeNow() === "dark" ? "light" : "dark", true));
    window.addEventListener("storage", (event) => {
      if (event.key === "playback-reporting.theme") applyTheme(event.newValue === "dark" ? "dark" : "light", false);
    });
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && state.view === "overview" && !state.loading) load();
    });
  }

  function start() {
    initialTheme();
    C.fillIcons(document);
    bindChrome();
    applyTheme(themeNow(), false);
    load();
  }

  start();
})();
