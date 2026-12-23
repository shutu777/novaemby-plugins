"use strict";
/* NovaForge — 交互逻辑（Bento 总览 / 画廊与表格双模式刮削异常 / 版本对比重复媒体 / 连接维护）。 */
(function () {
  const C = window.Core;
  const $ = (id) => document.getElementById(id);

  const state = {
    boot: null,
    view: "overview",
    pollTimer: null,
    scrape: {
      layout: "grid", // grid | table
      layoutFromURL: false,
      issue: "all",
      type: "",
      library: "",
      q: "",
      page: 1,
      size: 24,
      data: null,
    },
    dup: {
      mode: "single",
      modeFromURL: false,
      type: "",
      library: "",
      q: "",
      page: 1,
      size: 20,
      data: null,
      openGroups: {},
    },
    probe: {
      scope: "current", // current | history
      kind: "",         // "" | strm | file
      libraryId: "",
      category: "",
      after: "",
      cursorStack: [],
      next: "",
      includePath: false,
      historyDays: 7,
      settingsLoaded: false,
      supported: true,
      useProxy: false,
      reqSeq: 0,
      selected: new Map(),
      data: null,
      summary: {
        status: "idle", // idle | loading | ready | unsupported | error
        total: 0,
        strm: 0,
        file: 0,
        hasMore: false,
        exactBreakdown: false,
        error: "",
        reqSeq: 0,
      },
    },
    orphan: {
      category: "all", // all | nfo | json | image
      library: "",
      q: "",
      page: 1,
      size: 50,
      data: null,
      selected: new Map(),
      permissionWarning: false,
    },
    testConn: null,
    libraries: null,
    modalCleanup: null,
  };

  function showError(msg) {
    const box = $("notice");
    if (!msg) { box.hidden = true; return; }
    $("noticeText").textContent = msg;
    box.hidden = false;
  }

  function applyTheme(val, persist) {
    const theme = val === "light" ? "light" : "dark";
    document.documentElement.dataset.theme = theme;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", theme === "dark" ? "#080a10" : "#f4f5f8");
    $("themeBtn").innerHTML = C.themeIcon(theme === "dark" ? "light" : "dark");
    $("themeBtn").setAttribute("aria-label", theme === "dark" ? "切换到浅色主题" : "切换到深色主题");
    if (persist) { try { localStorage.setItem("novaforge.theme", theme); } catch {} }
  }

  function initTheme() {
    let saved = "";
    try { saved = localStorage.getItem("novaforge.theme") || ""; } catch {}
    if (saved === "dark" || saved === "light") { applyTheme(saved, false); return; }
    const dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    applyTheme(dark ? "dark" : "light", false);
  }

  function openModal({ title, sub, bodyHTML, footHTML, onMount }) {
    $("modalTitle").textContent = title || "";
    $("modalSub").textContent = sub || "";
    $("modalBody").innerHTML = bodyHTML || "";
    $("modalFoot").innerHTML = footHTML || "";
    $("modalBackdrop").hidden = false;
    C.fillIcons($("modalBackdrop"));
    if (typeof onMount === "function") {
      state.modalCleanup = onMount($("modalBody"), $("modalFoot")) || null;
    }
  }

  function closeModal() {
    if (typeof state.modalCleanup === "function") {
      try { state.modalCleanup(); } catch {}
      state.modalCleanup = null;
    }
    $("modalBackdrop").hidden = true;
  }

  function renderSyncBanner(sync) {
    const banner = $("syncBanner");
    const btn = $("syncBtn");
    const btnText = $("syncBtnText");
    if (!sync || !sync.running) {
      banner.hidden = true;
      btn.disabled = false;
      btn.classList.remove("is-spinning");
      btnText.textContent = "全量巡检";
      return;
    }
    banner.hidden = false;
    btn.disabled = true;
    btn.classList.add("is-spinning");
    btnText.textContent = "巡检中…";
    const phaseMap = {
      libraries: "正在读取媒体库与挂载目录…",
      scrape: sync.currentLibrary ? `极速直扫刮削异常 · ${sync.currentLibrary}` : "正在 4 并发直扫电影与剧集元数据…",
      duplicate: sync.currentLibrary ? `极速直扫重复媒体 · ${sync.currentLibrary}` : "正在直扫重复电影与挂载 STRM 剧集…",
      resolve: sync.currentLibrary ? `按需反查重复项体积 · ${sync.currentLibrary}` : "正在向宿主反查重复条目 ID 与大小…",
      orphan: sync.currentLibrary ? `极速直扫 STRM 残留文件 · ${sync.currentLibrary}` : "正在遍历挂载 STRM 目录检查残留 NFO / JSON / 图片…",
    };
    $("syncBannerTitle").textContent = phaseMap[sync.phase] || "正在极速巡检媒体库…";
    const processed = C.num(sync.processedItems);
    const total = C.num(sync.totalEstimate);
    const engTag = sync.engine === "fs+api" ? "挂载直扫 · " : "";
    $("syncBannerMeta").textContent = total > 0
      ? `${engTag}${C.formatCount(processed)} / ${C.formatCount(total)}`
      : `${engTag}已扫描 ${C.formatCount(processed)} 条`;
    let pct = 14;
    if (sync.phase === "orphan") pct = 93;
    else if (sync.phase === "resolve") pct = 89;
    else if (total > 0) pct = Math.max(8, Math.min(86, Math.round((processed / total) * 86)));
    $("syncProgress").style.width = `${pct}%`;
  }

  function startSyncPolling() {
    if (state.pollTimer) return;
    state.pollTimer = setInterval(async () => {
      try {
        const res = await C.api("./api/sync/status");
        if (state.boot) {
          state.boot.sync = res.sync;
          state.boot.cache = res.cache;
        }
        renderSyncBanner(res.sync);
        if (!res.sync || !res.sync.running) {
          stopSyncPolling();
          if (res.sync && res.sync.phase === "error" && res.sync.lastError) {
            showError("巡检失败：" + res.sync.lastError);
          } else {
            const sec = res.sync && res.sync.durationMs ? `（耗时 ${(res.sync.durationMs / 1000).toFixed(1)}s）` : "";
            C.toast(`极速巡检已完成${sec}`);
            state.orphan.selected.clear();
            state.orphan.permissionWarning = false;
          }
          await loadBootstrap(true);
          await renderView();
        }
      } catch {
        stopSyncPolling();
      }
    }, 1500);
  }

  function stopSyncPolling() {
    if (state.pollTimer) {
      clearInterval(state.pollTimer);
      state.pollTimer = null;
    }
  }

  async function triggerSync(mode) {
    showError("");
    const scanMode = typeof mode === "string" ? mode : "all";
    try {
      const res = await C.api("./api/sync", { method: "POST", body: { mode: scanMode } });
      renderSyncBanner(res.sync);
      startSyncPolling();
      const label = { scrape: "刮削异常极速直扫", duplicate: "重复媒体极速直扫", orphan: "STRM 残留文件极速直扫", all: "全量极速巡检" }[scanMode] || "极速巡检";
      C.toast(`已启动${label}`);
    } catch (e) {
      showError(e.message);
    }
  }

  async function loadBootstrap(force) {
    if (state.boot && !force) return state.boot;
    const boot = await C.api("./api/bootstrap");
    state.boot = boot;
    if (!state.dup.modeFromURL) {
      const savedMode = localStorage.getItem("novaforge.dupMode");
      if (savedMode === "single" || savedMode === "dual") {
        state.dup.mode = savedMode;
      } else if (boot.config && boot.config.defaultVersionMode) {
        state.dup.mode = boot.config.defaultVersionMode;
      }
    }
    if (!state.scrape.layoutFromURL) {
      const savedLayout = localStorage.getItem("novaforge.scrapeLayout");
      if (savedLayout === "grid" || savedLayout === "table") state.scrape.layout = savedLayout;
    }

    renderChrome(boot);
    renderSyncBanner(boot.sync);
    if (boot.sync && boot.sync.running) startSyncPolling();
    if (force || state.probe.summary.status === "idle") {
      loadProbeSummary(Boolean(force));
    }
    return boot;
  }

  function renderProbeBadge() {
    const bp = $("badgeProbe");
    if (!bp) return;
    const pb = state.probe.summary;
    if (!pb || pb.status !== "ready" || pb.total <= 0) {
      bp.hidden = true;
      return;
    }
    bp.textContent = (pb.total > 999 || pb.hasMore) ? "999+" : String(pb.total);
    bp.hidden = false;
  }

  function renderChrome(boot) {
    $("cacheCount").textContent = C.formatCount(boot.cache ? boot.cache.totalItems : 0);
    $("versionLine").textContent = "v" + (boot.version || "1.0.0");
    $("zoneLine").textContent = boot.timeZone || "UTC";
    $("footNote").textContent = boot.cache && boot.cache.lastSyncAt
      ? `最近同步 ${boot.cache.lastSyncAt} · 纯 NovaEmby 回环接口`
      : "纯 NovaEmby 回环接口 · 全路由管理员鉴权与 CSRF 保护";

    const sc = boot.scrapeSummary ? C.num(boot.scrapeSummary.total) : 0;
    const bs = $("badgeScrape");
    bs.textContent = sc > 999 ? "999+" : String(sc);
    bs.hidden = sc === 0;

    const dupSum = state.dup.mode === "dual" ? boot.dupDual : boot.dupSingle;
    const dc = dupSum ? C.num(dupSum.totalGroups) : 0;
    const bd = $("badgeDup");
    bd.textContent = dc > 999 ? "999+" : String(dc);
    bd.hidden = dc === 0;

    const oc = boot.orphanSummary ? C.num(boot.orphanSummary.total) : 0;
    const bo = $("badgeOrphan");
    if (bo) {
      bo.textContent = oc > 999 ? "999+" : String(oc);
      bo.hidden = oc === 0;
    }

    renderProbeBadge();
  }

  const VALID_VIEWS = new Set(["overview", "scrape", "duplicates", "probe", "orphans", "settings"]);

  function getBasePath() {
    try {
      const p = new URL(document.baseURI).pathname;
      return p.endsWith("/") ? p : p + "/";
    } catch {
      return "/novaforge/";
    }
  }

  function parseRouteFromLocation(useSessionFallback) {
    const base = getBasePath();
    let view = "";
    let params = new URLSearchParams(window.location.search);

    const pathname = window.location.pathname || "";
    if (pathname.startsWith(base)) {
      const rel = pathname.slice(base.length).replace(/^\/+|\/+$/g, "");
      if (VALID_VIEWS.has(rel)) view = rel;
    }

    if (!view && window.location.hash) {
      const rawHash = window.location.hash.replace(/^#\/?/, "");
      const qIdx = rawHash.indexOf("?");
      const hashView = (qIdx >= 0 ? rawHash.slice(0, qIdx) : rawHash).replace(/\/+$/g, "");
      if (VALID_VIEWS.has(hashView)) {
        view = hashView;
        if (qIdx >= 0) params = new URLSearchParams(rawHash.slice(qIdx + 1));
      }
    }

    if (!view && useSessionFallback) {
      try {
        const saved = JSON.parse(sessionStorage.getItem("novaforge.lastRoute") || "null");
        if (saved && VALID_VIEWS.has(saved.view)) {
          view = saved.view;
          if (saved.search && !params.toString()) params = new URLSearchParams(saved.search);
        }
      } catch {}
    }

    return { view: VALID_VIEWS.has(view) ? view : "overview", params };
  }

  function applyRouteParams(view, params) {
    if (!params) return;
    if (view === "scrape") {
      const issue = params.get("issue");
      state.scrape.issue = (issue === "poster" || issue === "provider") ? issue : "all";
      state.scrape.type = params.get("type") || "";
      state.scrape.library = params.get("library") || "";
      state.scrape.q = params.get("q") || "";
      const p = parseInt(params.get("page") || "1", 10);
      state.scrape.page = Number.isFinite(p) && p >= 1 ? p : 1;
      const layout = params.get("layout");
      if (layout === "grid" || layout === "table") {
        state.scrape.layout = layout;
        state.scrape.layoutFromURL = true;
      }
    } else if (view === "duplicates") {
      const mode = params.get("mode");
      if (mode === "single" || mode === "dual") {
        state.dup.mode = mode;
        state.dup.modeFromURL = true;
      }
      state.dup.type = params.get("type") || "";
      state.dup.library = params.get("library") || "";
      state.dup.q = params.get("q") || "";
      const p = parseInt(params.get("page") || "1", 10);
      state.dup.page = Number.isFinite(p) && p >= 1 ? p : 1;
    } else if (view === "probe") {
      const scope = params.get("scope");
      state.probe.scope = scope === "history" ? "history" : "current";
      const kind = params.get("kind");
      state.probe.kind = (kind === "strm" || kind === "file") ? kind : "";
      state.probe.libraryId = params.get("libraryId") || "";
      state.probe.category = params.get("category") || "";
      state.probe.after = "";
      state.probe.cursorStack = [];
    } else if (view === "orphans") {
      const cat = params.get("category");
      state.orphan.category = (cat === "nfo" || cat === "json" || cat === "image") ? cat : "all";
      state.orphan.library = params.get("library") || "";
      state.orphan.q = params.get("q") || "";
      const p = parseInt(params.get("page") || "1", 10);
      state.orphan.page = Number.isFinite(p) && p >= 1 ? p : 1;
    }
  }

  function buildRouteQuery(view) {
    const qs = new URLSearchParams();
    if (view === "scrape") {
      const f = state.scrape;
      if (f.issue && f.issue !== "all") qs.set("issue", f.issue);
      if (f.type) qs.set("type", f.type);
      if (f.library) qs.set("library", f.library);
      if (f.q) qs.set("q", f.q);
      if (f.page > 1) qs.set("page", String(f.page));
    } else if (view === "duplicates") {
      const f = state.dup;
      if (f.mode === "dual" || f.mode === "single") qs.set("mode", f.mode);
      if (f.type) qs.set("type", f.type);
      if (f.library) qs.set("library", f.library);
      if (f.q) qs.set("q", f.q);
      if (f.page > 1) qs.set("page", String(f.page));
    } else if (view === "probe") {
      const f = state.probe;
      if (f.scope === "history") qs.set("scope", "history");
      if (f.kind) qs.set("kind", f.kind);
      if (f.libraryId) qs.set("libraryId", f.libraryId);
      if (f.category) qs.set("category", f.category);
    } else if (view === "orphans") {
      const f = state.orphan;
      if (f.category && f.category !== "all") qs.set("category", f.category);
      if (f.library) qs.set("library", f.library);
      if (f.q) qs.set("q", f.q);
      if (f.page > 1) qs.set("page", String(f.page));
    }
    return qs;
  }

  function syncURL(historyMode) {
    const view = VALID_VIEWS.has(state.view) ? state.view : "overview";
    const base = getBasePath();
    const qs = buildRouteQuery(view);
    const search = qs.toString();
    const targetPath = view === "overview" ? base : base + view;
    const targetURL = targetPath + (search ? "?" + search : "");
    try {
      sessionStorage.setItem("novaforge.lastRoute", JSON.stringify({ view, search }));
    } catch {}
    if (historyMode === "none") return;
    const currentURL = window.location.pathname + window.location.search;
    if (currentURL === targetURL && !window.location.hash) return;
    try {
      if (historyMode === "push") history.pushState({ view }, "", targetURL);
      else history.replaceState({ view }, "", targetURL);
    } catch {}
  }

  function setView(view, opts) {
    const next = VALID_VIEWS.has(view) ? view : "overview";
    const historyMode = (opts && opts.history) || "push";
    state.view = next;
    document.querySelectorAll("#nav .nav-tab").forEach((b) => {
      b.classList.toggle("is-active", b.dataset.view === next);
    });
    syncURL(historyMode);
    renderView();
  }

  async function renderView() {
    showError("");
    try {
      await loadBootstrap(false);
      if (state.view === "overview") renderOverview();
      else if (state.view === "scrape") await renderScrapeView();
      else if (state.view === "duplicates") await renderDuplicateView();
      else if (state.view === "probe") await renderProbeView();
      else if (state.view === "orphans") await renderOrphanView();
      else if (state.view === "settings") await renderSettingsView();
    } catch (e) {
      showError(e.message);
    }
  }

  // ───── 视图 1：Bento 总览 ─────

  function computeHealthSummary({ total, movies, series, episodes, anomalyTotal, missingPoster, dupGroups, dupDeletable, orphanTotal, probeSummary }) {
    const probeReady = probeSummary && probeSummary.status === "ready";
    const probeFailed = probeReady ? C.num(probeSummary.total) : 0;
    const probeHasMore = Boolean(probeReady && probeSummary.hasMore);

    if (total === 0 && probeFailed === 0 && orphanTotal === 0) {
      return {
        score: 100,
        label: "尚未巡检",
        headline: "准备开始首次媒体库质量巡检",
        desc: "点击右上角「全量巡检」，NovaForge 将通过回环接口与挂载目录直扫检测刮削异常、重复版本与 STRM 残留文件。",
      };
    }

    if (anomalyTotal === 0 && dupDeletable === 0 && probeFailed === 0 && orphanTotal === 0) {
      return {
        score: 100,
        label: "状态极佳",
        headline: "媒体库整洁有序，未发现异常或残留",
        desc: `已索引 ${C.formatCount(total)} 条媒体，所有电影与剧集均拥有完整封面与外部 ID，且无重复版本、探测失败与 STRM 残留附属文件。`,
      };
    }

    // 刮削与重复的基准采用电影+剧集总量，避免被海量单集稀释；探测失败采用可播放条目总量。
    const catalogBase = Math.max(1, movies + series > 0 ? movies + series : total);
    const playableBase = Math.max(1, movies + episodes > 0 ? movies + episodes : total);

    // 刮削异常扣分（最高 40 分）：绝对量对数平滑 + 比例惩罚
    const scrapePenalty = anomalyTotal > 0
      ? Math.min(40, Math.min(25, Math.log1p(anomalyTotal) * 4.5) + Math.min(20, (anomalyTotal / catalogBase) * 300))
      : 0;

    // 探测失败扣分（最高 40 分）：直接影响可播放性，权重最高
    const probeAbs = probeHasMore ? 28 : Math.min(28, Math.log1p(probeFailed) * 5.2);
    const probePenalty = probeFailed > 0
      ? Math.min(40, probeAbs + Math.min(18, (probeFailed / playableBase) * 400))
      : 0;

    // 重复媒体扣分（最高 30 分）：按组数与可精简条数综合评估
    const dupEffective = Math.max(dupGroups, Math.round(dupDeletable * 0.7));
    const dupPenalty = dupEffective > 0
      ? Math.min(30, Math.min(18, Math.log1p(dupEffective) * 3.0) + Math.min(15, (dupEffective / catalogBase) * 200))
      : 0;

    // STRM 残留附属文件扣分（最高 15 分）：不影响播放但会干扰扫库与产生垃圾
    const orphanPenalty = orphanTotal > 0
      ? Math.min(15, Math.log1p(orphanTotal) * 2.1)
      : 0;

    const rawScore = Math.round(100 - Math.min(100, scrapePenalty + probePenalty + dupPenalty + orphanPenalty));
    // 只要存在任一异常，最高不超过 99 分
    const score = Math.max(0, Math.min(99, rawScore));

    const parts = [];
    if (anomalyTotal > 0) parts.push(`${C.formatCount(anomalyTotal)} 处刮削异常`);
    if (probeFailed > 0) parts.push(`${C.formatCount(probeFailed)}${probeHasMore ? "+" : ""} 条探测失败`);
    if (dupGroups > 0) parts.push(`${C.formatCount(dupGroups)} 组重复媒体`);
    if (orphanTotal > 0) parts.push(`${C.formatCount(orphanTotal)} 个 STRM 残留文件`);
    const summaryText = parts.join("、");

    const advice = [];
    if (probeFailed > 0) advice.push("优先排查失效 STRM 或损坏文件");
    if (missingPoster > 0) advice.push(`补全 ${C.formatCount(missingPoster)} 个缺失封面`);
    else if (anomalyTotal > 0) advice.push("修复缺失外部 ID 的刮削条目");
    if (dupDeletable > 0) advice.push(`精简 ${C.formatCount(dupDeletable)} 个冗余版本`);
    if (orphanTotal > 0) advice.push(`清理 ${C.formatCount(orphanTotal)} 个无对应 STRM 的残留附属文件`);

    if (score >= 85) {
      return {
        score,
        label: "整体良好",
        headline: `发现 ${summaryText}`,
        desc: `建议${advice.join("，")}。`,
      };
    }
    if (score >= 65) {
      return {
        score,
        label: "有待优化",
        headline: `检测到 ${summaryText}`,
        desc: `问题已影响媒体库观感或可用性，建议${advice.join("，")}。`,
      };
    }
    return {
      score,
      label: "建议治理",
      headline: `媒体库存在较多异常：${summaryText}`,
      desc: `建议立即分批处理，${advice.join("，")}。`,
    };
  }

  function renderOverview() {
    const b = state.boot;
    const cfg = b.config || {};
    const cache = b.cache || {};
    const sc = b.scrapeSummary || {};
    const dup = state.dup.mode === "dual" ? (b.dupDual || {}) : (b.dupSingle || {});
    const orph = b.orphanSummary || {};
    const pb = state.probe.summary;
    const libs = cache.libraries || [];
    const total = C.num(cache.totalItems);
    const movies = C.num(cache.movieCount);
    const series = C.num(cache.seriesCount);
    const episodes = C.num(cache.episodeCount);
    const anomalyTotal = C.num(sc.total);
    const dupGroups = C.num(dup.totalGroups);
    const dupDeletable = C.num(dup.deletableCount);
    const orphanTotal = C.num(orph.total);

    const health = computeHealthSummary({
      total,
      movies,
      series,
      episodes,
      anomalyTotal,
      missingPoster: C.num(sc.missingPoster),
      dupGroups,
      dupDeletable,
      orphanTotal,
      probeSummary: pb,
    });
    const healthScore = health.score;
    const healthLabel = health.label;
    const healthHeadline = health.headline;
    const healthDesc = health.desc;

    let probeTone = "tone-emerald";
    let probeVal = "0";
    let probeFoot = "STRM 0 · 本地文件 0";
    if (pb.status === "idle" || pb.status === "loading") {
      probeTone = "tone-accent";
      probeVal = "…";
      probeFoot = "正在读取宿主探测状态…";
    } else if (pb.status === "unsupported") {
      probeTone = "tone-accent";
      probeVal = "—";
      probeFoot = "需 NovaEmby 0.17.75+";
    } else if (pb.status === "error") {
      probeTone = "tone-amber";
      probeVal = "—";
      probeFoot = "读取失败，点击前往排查";
    } else {
      probeTone = pb.total > 0 ? "tone-rose" : "tone-emerald";
      probeVal = `${C.formatCount(pb.total)}${pb.hasMore ? "+" : ""}`;
      if (pb.exactBreakdown) {
        probeFoot = `STRM ${C.formatCount(pb.strm)} · 本地文件 ${C.formatCount(pb.file)}${pb.hasMore ? "（前 5,000 条）" : ""}`;
      } else {
        probeFoot = "当前失败条目 · 点击排查明细";
      }
    }

    let banners = "";
    if (!cfg.apiKeyConfigured) {
      banners += `<div class="callout tone-amber">
        <div class="callout-left">
          <span class="callout-ico">${C.icon("shield")}</span>
          <div>
            <strong>请先配置宿主管理员 API 密钥</strong>
            <p>前往 NovaEmby 插件设置填写 <code>serverApiKey</code>。密钥仅通过本机回环请求头传输，绝不写入日志或返回前端。</p>
          </div>
        </div>
        <button type="button" class="btn small" data-goto="settings">查看连接状态</button>
      </div>`;
    } else if (b.sync && b.sync.dirtySinceEvent && total > 0) {
      banners += `<div class="callout tone-accent">
        <div class="callout-left">
          <span class="callout-ico">${C.icon("sync")}</span>
          <div>
            <strong>检测到媒体库有近期入库或扫库变更</strong>
            <p>重新执行一次全量巡检，确保刮削异常与重复媒体分析结果与最新媒体库保持一致。</p>
          </div>
        </div>
        <button type="button" class="btn btn-primary small" id="bannerSyncBtn">立即巡检</button>
      </div>`;
    }

    const pctM = total ? ((movies / total) * 100).toFixed(1) : "0.0";
    const pctS = total ? ((series / total) * 100).toFixed(1) : "0.0";
    const pctE = total ? ((episodes / total) * 100).toFixed(1) : "0.0";
    const maxLib = Math.max(1, ...libs.map((l) => C.num(l.total)));

    const libRows = libs.length ? libs.slice(0, 10).map((l) => {
      const w = Math.max(3, Math.round((C.num(l.total) / maxLib) * 100));
      const gotoView = l.anomalyCount > 0 ? "scrape" : l.dupGroups > 0 ? "duplicates" : l.orphanCount > 0 ? "orphans" : "scrape";
      return `<div class="lib-row" data-lib-jump="${C.esc(l.name)}" data-lib-view="${gotoView}" title="点击筛选该媒体库">
        <div class="lib-row-head">
          <span class="lib-name">${C.esc(l.name)}</span>
          <span class="lib-badges">
            ${l.anomalyCount > 0 ? `<span class="chip tone-rose">${C.formatCount(l.anomalyCount)} 异常</span>` : ""}
            ${l.dupGroups > 0 ? `<span class="chip tone-amber">${C.formatCount(l.dupGroups)} 重复</span>` : ""}
            ${l.orphanCount > 0 ? `<span class="chip tone-violet">${C.formatCount(l.orphanCount)} 残留</span>` : ""}
            <span class="tabular" style="font-size:12px;color:var(--muted);">${C.formatCount(l.total)}</span>
          </span>
        </div>
        <div class="lib-bar"><i style="width:${w}%"></i></div>
      </div>`;
    }).join("") : C.empty("暂无媒体库分布", "执行首次全量巡检后，可在此查看并一键筛选各媒体库。");

    const logs = b.logs || [];
    const modLabels = { sync: "全量巡检", scrape_anomaly: "刮削异常", duplicate_media: "重复媒体", orphan_files: "残留文件" };
    const logHTML = logs.length ? `<div class="table-wrap"><table>
      <thead><tr><th>完成时间</th><th>任务模块</th><th>状态</th><th>扫描规模</th><th>检出数</th><th>摘要</th></tr></thead>
      <tbody>${logs.slice(0, 8).map((l) => `<tr>
        <td><code class="tabular">${C.esc(l.finishedAt)}</code></td>
        <td><strong>${C.esc(modLabels[l.module] || l.module)}</strong></td>
        <td><span class="chip ${l.status === "ok" ? "tone-emerald" : "tone-rose"}">${l.status === "ok" ? "正常" : "失败"}</span></td>
        <td class="tabular">${C.formatCount(l.totalScanned)}</td>
        <td class="tabular">${C.formatCount(l.anomalyCount)}</td>
        <td style="color:var(--text-2);">${C.esc(l.message)}</td>
      </tr>`).join("")}</tbody>
    </table></div>` : C.empty("暂无巡检历史", "每次同步与分析任务将在此自动留痕。");

    $("view").innerHTML = `<div class="stack">
      ${banners}
      <div class="hero-bento">
        <section class="card health-card">
          ${C.healthGauge(healthScore, healthLabel)}
          <div class="health-copy">
            <span class="health-eyebrow">${C.icon("sparkles", 14)}<span>NovaForge 质量驾驶舱</span></span>
            <h1>${C.esc(healthHeadline)}</h1>
            <p>${C.esc(healthDesc)}</p>
            <div class="health-actions">
              <button type="button" class="btn btn-primary" data-goto="scrape">${C.icon("alert", 14)}<span>刮削异常</span></button>
              <button type="button" class="btn" data-goto="duplicates">${C.icon("copy", 14)}<span>重复媒体</span></button>
              <button type="button" class="btn" data-goto="probe">${C.icon("activity", 14)}<span>探测失败</span></button>
              <button type="button" class="btn" data-goto="orphans">${C.icon("filex", 14)}<span>残留文件</span></button>
            </div>
          </div>
        </section>

        <div class="metrics-grid">
          <div class="metric-tile">
            <div class="metric-top"><span>本地索引总量</span><span class="metric-ico tone-accent">${C.icon("database", 16)}</span></div>
            <div class="metric-val tabular">${C.formatCount(total)}</div>
            <div class="metric-foot">电影 ${C.formatCount(movies)} · 剧集 ${C.formatCount(series)} · 单集 ${C.formatCount(episodes)}</div>
          </div>
          <div class="metric-tile is-clickable" data-goto="scrape">
            <div class="metric-top"><span>刮削异常条目</span><span class="metric-ico tone-rose">${C.icon("alert", 16)}</span></div>
            <div class="metric-val tabular">${C.formatCount(anomalyTotal)}</div>
            <div class="metric-foot">缺封面 ${C.formatCount(sc.missingPoster)} · 缺外部 ID ${C.formatCount(sc.missingProvider)}</div>
          </div>
          <div class="metric-tile is-clickable" data-goto="duplicates">
            <div class="metric-top"><span>重复媒体组（${state.dup.mode === "dual" ? "双版本" : "单版本"}）</span><span class="metric-ico tone-amber">${C.icon("copy", 16)}</span></div>
            <div class="metric-val tabular">${C.formatCount(dup.totalGroups)}</div>
            <div class="metric-foot">涉及 ${C.formatCount(dup.totalItems)} 条 · 可精简 ${C.formatCount(dupDeletable)} 条</div>
          </div>
          <div class="metric-tile is-clickable" data-goto="probe">
            <div class="metric-top"><span>探测失败条目</span><span class="metric-ico ${probeTone}">${C.icon("activity", 16)}</span></div>
            <div class="metric-val tabular">${C.esc(probeVal)}</div>
            <div class="metric-foot">${C.esc(probeFoot)}</div>
          </div>
          <div class="metric-tile is-wide is-clickable" data-goto="orphans">
            <div class="metric-wide-left">
              <span class="metric-ico ${orphanTotal > 0 ? "tone-violet" : "tone-emerald"}">${C.icon("filex", 16)}</span>
              <div class="metric-wide-copy">
                <div class="metric-wide-title">STRM 残留附属文件</div>
                <div class="metric-foot">${orphanTotal > 0
                  ? `NFO ${C.formatCount(orph.nfoCount)} · JSON ${C.formatCount(orph.jsonCount)} · 图片 ${C.formatCount(orph.imageCount)} · 分布 ${C.formatCount(orph.dirCount)} 个目录（${C.formatSize(orph.totalBytes)}）`
                  : (b.lastOrphanAt ? `最近直扫 ${b.lastOrphanAt} · 未发现无对应 STRM 的残留垃圾` : "点击检查 STRM 目录下洗版遗留的 NFO / JSON / 图片")
                }</div>
              </div>
            </div>
            <div class="metric-wide-right">
              <span class="metric-val tabular">${C.formatCount(orphanTotal)}</span>
              <span style="font-size:12px;color:var(--muted);">个</span>
            </div>
          </div>
        </div>
      </div>

      <div class="insights-grid">
        <section class="card">
          <div class="card-head">
            <div><h2 class="card-title">媒体库构成</h2><p class="card-sub">本地 SQLite 索引的三大媒体类型占比</p></div>
          </div>
          <div class="comp-bar" aria-label="媒体构成比例">
            <span class="comp-seg" style="width:${pctM}%;background:var(--accent)"></span>
            <span class="comp-seg" style="width:${pctS}%;background:var(--emerald)"></span>
            <span class="comp-seg" style="width:${pctE}%;background:var(--violet)"></span>
          </div>
          <div class="comp-list">
            <div class="comp-item">
              <span class="comp-left"><span class="comp-dot" style="background:var(--accent)"></span><span>电影 Movie</span></span>
              <span class="comp-right"><strong class="tabular">${C.formatCount(movies)}</strong><span class="tabular">${pctM}%</span></span>
            </div>
            <div class="comp-item">
              <span class="comp-left"><span class="comp-dot" style="background:var(--emerald)"></span><span>剧集 Series</span></span>
              <span class="comp-right"><strong class="tabular">${C.formatCount(series)}</strong><span class="tabular">${pctS}%</span></span>
            </div>
            <div class="comp-item">
              <span class="comp-left"><span class="comp-dot" style="background:var(--violet)"></span><span>单集 Episode</span></span>
              <span class="comp-right"><strong class="tabular">${C.formatCount(episodes)}</strong><span class="tabular">${pctE}%</span></span>
            </div>
          </div>
        </section>

        <section class="card">
          <div class="card-head">
            <div><h2 class="card-title">媒体库健康矩阵</h2><p class="card-sub">点击任意媒体库即可直达对应筛选列表</p></div>
          </div>
          <div class="lib-matrix">${libRows}</div>
        </section>
      </div>

      <section class="card">
        <div class="card-head">
          <div><h2 class="card-title">巡检执行日志</h2><p class="card-sub">最近同步、刮削异常与重复媒体分析记录</p></div>
        </div>
        ${logHTML}
      </section>
    </div>`;

    $("view").querySelectorAll("[data-goto]").forEach((el) => {
      el.addEventListener("click", () => setView(el.dataset.goto));
    });
    $("view").querySelectorAll("[data-lib-jump]").forEach((el) => {
      el.addEventListener("click", () => {
        const lib = el.dataset.libJump;
        const target = el.dataset.libView;
        if (target === "duplicates") {
          state.dup.library = lib;
          state.dup.page = 1;
        } else if (target === "orphans") {
          state.orphan.library = lib;
          state.orphan.page = 1;
        } else {
          state.scrape.library = lib;
          state.scrape.page = 1;
        }
        setView(target);
      });
    });
    if ($("bannerSyncBtn")) $("bannerSyncBtn").addEventListener("click", () => triggerSync(true));
  }

  // ───── 视图 2：刮削异常（画廊 + 明细双模式） ─────

  async function renderScrapeView() {
    const activeEl = document.activeElement;
    const keepFocus = activeEl && activeEl.id === "scSearch";
    const selPos = keepFocus ? activeEl.selectionStart : null;

    const f = state.scrape;
    const qs = new URLSearchParams({
      issue: f.issue, type: f.type, library: f.library, q: f.q, page: String(f.page), size: String(f.size),
    });
    const data = await C.api(`./api/scrape-anomalies?${qs.toString()}`);
    f.data = data;
    f.page = data.page || 1;
    syncURL("replace");
    const libs = (state.boot && state.boot.cache && state.boot.cache.libraries) || [];
    const sum = data.summary || {};
    const items = data.items || [];

    const libOptions = `<option value="">全部媒体库</option>` + libs.map((l) =>
      `<option value="${C.esc(l.name)}"${f.library === l.name ? " selected" : ""}>${C.esc(l.name)}</option>`
    ).join("");

    let contentHTML = "";
    if (!items.length) {
      contentHTML = C.empty(
        sum.total > 0 ? "当前筛选条件下暂无结果" : "媒体库刮削完整，未发现异常",
        sum.total > 0 ? "试试切换筛选标签或清空关键词。" : "可点击「重新分析」或右上角「全量巡检」刷新检测。"
      );
    } else if (f.layout === "grid") {
      contentHTML = `<div class="poster-grid">${items.map((it) => {
        const imgURL = !it.missingPoster ? C.posterURL(it.itemId, 360) : "";
        return `<article class="media-card">
          <div class="media-cover ${it.missingPoster ? "is-missing" : ""}">
            ${imgURL ? `<img src="${imgURL}" alt="" loading="lazy" decoding="async" data-poster>` : ""}
            <div class="cover-placeholder">
              ${C.icon(it.missingPoster ? "image" : "sparkles", 24)}
              <span>${it.missingPoster ? "缺失主封面" : C.esc(it.name.slice(0, 10))}</span>
            </div>
            <div class="cover-badges">
              ${it.missingPoster ? `<span class="chip tone-rose">缺封面</span>` : ""}
              ${it.missingProvider ? `<span class="chip tone-amber">缺外部 ID</span>` : ""}
            </div>
            <span class="cover-type chip tone-${C.typeTone(it.type)}">${C.esc(C.typeLabel(it.type))}</span>
          </div>
          <div class="media-body">
            <div class="media-title" data-copy="${C.esc(it.name)}" title="点击复制名称">${C.esc(it.name)}</div>
            <div class="media-meta">
              <span>${C.esc(it.libraryName || "未分组")}</span>
              <span>·</span>
              <span class="tabular">#${C.esc(it.itemId)}</span>
            </div>
            <div class="media-path" data-copy="${C.esc(it.path)}" title="${C.esc(it.path)}">${C.esc(it.path || "—")}</div>
            <div class="media-foot">
              ${it.missingPoster
                ? `<button type="button" class="btn btn-emerald small" data-find-poster="${C.esc(it.itemId)}">${C.icon("image", 14)}<span>自动补封面</span></button>`
                : `<span style="font-size:11.5px;color:var(--muted);">已有主封面</span>`
              }
              <a class="btn btn-ghost small" href="${C.novaItemURL(it.itemId)}" target="_blank" rel="noopener noreferrer">${C.icon("external", 14)}<span>Nova</span></a>
            </div>
          </div>
        </article>`;
      }).join("")}</div>`;
    } else {
      contentHTML = `<div class="table-wrap"><table>
        <thead><tr><th>媒体条目</th><th>类型</th><th>媒体库</th><th>异常项</th><th>文件路径</th><th>操作</th></tr></thead>
        <tbody>${items.map((it) => `<tr>
          <td>
            <div class="item-cell">
              ${C.thumbArt(it.itemId, it.name, !it.missingPoster)}
              <div>
                <div class="item-name" data-copy="${C.esc(it.name)}">${C.esc(it.name)}</div>
                <div class="item-id">#${C.esc(it.itemId)}</div>
              </div>
            </div>
          </td>
          <td><span class="chip tone-${C.typeTone(it.type)}">${C.esc(C.typeLabel(it.type))}</span></td>
          <td><span class="chip">${C.esc(it.libraryName || "未分组")}</span></td>
          <td>
            ${it.missingPoster ? `<span class="chip tone-rose">缺封面</span> ` : ""}
            ${it.missingProvider ? `<span class="chip tone-amber">缺外部 ID</span>` : ""}
          </td>
          <td><div class="path-cell" data-copy="${C.esc(it.path)}">${C.esc(it.path || "—")}</div></td>
          <td>
            <div class="row-actions">
              ${it.missingPoster ? `<button type="button" class="btn btn-emerald small" data-find-poster="${C.esc(it.itemId)}">${C.icon("image", 14)}<span>补封面</span></button>` : ""}
              <a class="btn btn-ghost small" href="${C.novaItemURL(it.itemId)}" target="_blank" rel="noopener noreferrer">${C.icon("external", 14)}<span>Nova</span></a>
            </div>
          </td>
        </tr>`).join("")}</tbody>
      </table></div>`;
    }

    const pagerHTML = data.pages > 1 ? `<div class="pager">
      <button type="button" class="btn small" id="scPrev" ${data.page <= 1 ? "disabled" : ""}>上一页</button>
      <span class="tabular">第 ${data.page} / ${data.pages} 页 · 共 ${C.formatCount(data.total)} 条</span>
      <button type="button" class="btn small" id="scNext" ${data.page >= data.pages ? "disabled" : ""}>下一页</button>
    </div>` : "";

    const scrapeExLibs = (state.boot && state.boot.config && state.boot.config.scrapeExcludedLibraries) || [];
    const scrapeExHint = scrapeExLibs.length
      ? ` · <span title="${C.esc(scrapeExLibs.join("、"))}">已排除 ${scrapeExLibs.length} 个媒体库</span>`
      : "";

    $("view").innerHTML = `<div class="stack">
      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">刮削异常审计</h2>
            <p class="card-sub">共 ${C.formatCount(sum.total)} 条异常 · 缺封面 ${C.formatCount(sum.missingPoster)} · 缺外部 ID ${C.formatCount(sum.missingProvider)} · 最近分析 ${C.esc(data.lastAnalyzed || "—")}${scrapeExHint}</p>
          </div>
          <div class="row-actions">
            <button type="button" class="btn btn-primary small" id="btnReanalyzeScrape">${C.icon("play", 14)}<span>立即直扫</span></button>
            ${C.num(sum.missingPoster) > 0 ? `<button type="button" class="btn btn-emerald small" id="btnBatchPoster">${C.icon("image", 14)}<span>批量补封面</span></button>` : ""}
            ${items.length > 0 ? `<button type="button" class="btn btn-danger-soft small" id="btnBatchDelScrape">${C.icon("trash", 14)}<span>批量删除</span></button>` : ""}
          </div>
        </div>

        <div class="toolbar-bar">
          <div class="toolbar-group">
            <div class="segmented" id="scIssueSeg">
              <button type="button" data-val="all" class="${f.issue === "all" ? "is-active" : ""}">全部 ${C.formatCount(sum.total)}</button>
              <button type="button" data-val="poster" class="${f.issue === "poster" ? "is-active" : ""}">缺封面 ${C.formatCount(sum.missingPoster)}</button>
              <button type="button" data-val="provider" class="${f.issue === "provider" ? "is-active" : ""}">缺外部 ID ${C.formatCount(sum.missingProvider)}</button>
              <button type="button" data-val="both" class="${f.issue === "both" ? "is-active" : ""}">两者都缺 ${C.formatCount(sum.bothMissing)}</button>
            </div>
            <select id="scTypeSel" aria-label="媒体类型">
              <option value="">全部类型</option>
              <option value="Movie"${f.type === "Movie" ? " selected" : ""}>电影</option>
              <option value="Series"${f.type === "Series" ? " selected" : ""}>剧集</option>
            </select>
            <select id="scLibSel" aria-label="媒体库">${libOptions}</select>
          </div>
          <div class="toolbar-group">
            <label class="search-box">
              ${C.icon("search", 14)}
              <input type="search" id="scSearch" value="${C.esc(f.q)}" placeholder="搜索片名或路径…">
            </label>
            <div class="segmented" id="scLayoutSeg" aria-label="视图切换">
              <button type="button" data-layout="grid" class="${f.layout === "grid" ? "is-active" : ""}" title="画廊卡片">${C.icon("grid", 14)}</button>
              <button type="button" data-layout="table" class="${f.layout === "table" ? "is-active" : ""}" title="明细表格">${C.icon("list", 14)}</button>
            </div>
          </div>
        </div>

        ${contentHTML}
        ${pagerHTML}
      </section>
    </div>`;

    C.bindPosters($("view"));
    bindCopyHandlers($("view"));
    if (keepFocus && $("scSearch")) {
      $("scSearch").focus();
      if (selPos != null) $("scSearch").setSelectionRange(selPos, selPos);
    }

    $("scIssueSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => { f.issue = btn.dataset.val; f.page = 1; renderScrapeView(); });
    });
    $("scLayoutSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => {
        f.layout = btn.dataset.layout;
        try { localStorage.setItem("novaforge.scrapeLayout", f.layout); } catch {}
        renderScrapeView();
      });
    });
    $("scTypeSel").addEventListener("change", (e) => { f.type = e.target.value; f.page = 1; renderScrapeView(); });
    $("scLibSel").addEventListener("change", (e) => { f.library = e.target.value; f.page = 1; renderScrapeView(); });
    let stimer = null;
    $("scSearch").addEventListener("input", (e) => {
      clearTimeout(stimer);
      stimer = setTimeout(() => { f.q = e.target.value.trim(); f.page = 1; renderScrapeView(); }, 300);
    });
    if ($("scPrev")) $("scPrev").addEventListener("click", () => { f.page--; renderScrapeView(); });
    if ($("scNext")) $("scNext").addEventListener("click", () => { f.page++; renderScrapeView(); });

    $("btnReanalyzeScrape").addEventListener("click", () => triggerSync("scrape"));

    $("view").querySelectorAll("[data-find-poster]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const id = btn.dataset.findPoster;
        btn.disabled = true;
        try {
          const res = await C.api("./api/scrape-anomalies/find-poster", { method: "POST", body: { itemId: id } });
          C.toast(`已成功补全封面（来源：${res.providerName || "远程元数据"}）`);
          await loadBootstrap(true);
          await renderScrapeView();
        } catch (err) {
          C.toast(err.message);
          btn.disabled = false;
        }
      });
    });

    if ($("btnBatchPoster")) $("btnBatchPoster").addEventListener("click", openBatchPosterModal);
    if ($("btnBatchDelScrape")) $("btnBatchDelScrape").addEventListener("click", () => openBatchDeleteScrapeModal(items));
  }

  async function openBatchPosterModal() {
    openModal({
      title: "批量查找并设置封面",
      sub: "自动向 NovaEmby 请求远程候选海报并应用第一张可用图片",
      bodyHTML: `<div class="empty">正在加载缺封面列表…</div>`,
      footHTML: `<button type="button" class="btn" id="mCancel">关闭</button>`,
      onMount: (_, foot) => { foot.querySelector("#mCancel").addEventListener("click", closeModal); },
    });
    try {
      const res = await C.api("./api/scrape-anomalies/missing-posters");
      const list = (res.items || []).slice(0, 200);
      if (!list.length) { $("modalBody").innerHTML = C.empty("暂无需要补封面的条目", ""); return; }
      const selected = new Set(list.map((i) => i.itemId));
      const renderList = () => {
        $("modalBody").innerHTML = `
          <div class="modal-toolbar">
            <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:13px;">
              <input type="checkbox" id="mpAll" ${selected.size === list.length ? "checked" : ""}>
              <span>全选（共 ${list.length} 条，单次上限 200 条）</span>
            </label>
            <span class="chip tone-emerald">已选 ${selected.size} 项</span>
          </div>
          ${list.map((it) => `<label class="check-row ${selected.has(it.itemId) ? "is-add" : ""}">
            <input type="checkbox" data-mp="${C.esc(it.itemId)}" ${selected.has(it.itemId) ? "checked" : ""}>
            <div class="check-main">
              <div class="check-name">${C.esc(it.name)}</div>
              <div class="check-path">${C.esc(it.path)}</div>
            </div>
            <span class="chip tone-${C.typeTone(it.type)}">${C.esc(C.typeLabel(it.type))}</span>
          </label>`).join("")}
        `;
        $("modalFoot").innerHTML = `
          <span style="font-size:12px;color:var(--muted);">安全操作：仅下载远程封面，不改动任何媒体文件</span>
          <div class="row-actions">
            <button type="button" class="btn" id="mpCancel">取消</button>
            <button type="button" class="btn btn-primary" id="mpRun" ${selected.size === 0 ? "disabled" : ""}>开始补封面 (${selected.size})</button>
          </div>
        `;
        $("mpAll").addEventListener("change", (e) => {
          if (e.target.checked) list.forEach((i) => selected.add(i.itemId)); else selected.clear();
          renderList();
        });
        $("modalBody").querySelectorAll("[data-mp]").forEach((cb) => {
          cb.addEventListener("change", (e) => {
            if (e.target.checked) selected.add(cb.dataset.mp); else selected.delete(cb.dataset.mp);
            renderList();
          });
        });
        $("mpCancel").addEventListener("click", closeModal);
        $("mpRun").addEventListener("click", async (e) => {
          const btn = e.currentTarget;
          btn.disabled = true; btn.textContent = "正在补封面…";
          try {
            const out = await C.api("./api/scrape-anomalies/batch-find-posters", { method: "POST", body: { items: Array.from(selected) } });
            closeModal();
            C.toast(`批量补封面完成：成功 ${out.successCount}，无图 ${out.noImageCount}，失败 ${out.failedCount}`);
            await loadBootstrap(true);
            await renderScrapeView();
          } catch (err) {
            C.toast(err.message);
            btn.disabled = false; btn.textContent = `开始补封面 (${selected.size})`;
          }
        });
      };
      renderList();
    } catch (e) {
      $("modalBody").innerHTML = C.empty("加载失败", e.message);
    }
  }

  function openBatchDeleteScrapeModal(items) {
    const selected = new Set(items.map((i) => i.itemId));
    openModal({
      title: "批量删除刮削异常条目",
      sub: "将从 NovaEmby 永久删除所选异常条目（后端白名单校验，并写入宿主活动审计日志）",
      bodyHTML: "",
      footHTML: "",
    });
    const renderList = () => {
      $("modalBody").innerHTML = `
        <div class="modal-toolbar">
          <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:13px;">
            <input type="checkbox" id="mdAll" ${selected.size === items.length ? "checked" : ""}>
            <span>全选当前页（${items.length} 条）</span>
          </label>
          <span class="chip tone-rose">待删除 ${selected.size} 项</span>
        </div>
        ${items.map((it) => `<label class="check-row ${selected.has(it.itemId) ? "is-del" : ""}">
          <input type="checkbox" data-md="${C.esc(it.itemId)}" ${selected.has(it.itemId) ? "checked" : ""}>
          <div class="check-main">
            <div class="check-name">${C.esc(it.name)}</div>
            <div class="check-path">${C.esc(it.path)}</div>
          </div>
          ${it.missingPoster ? `<span class="chip tone-rose">缺封面</span>` : ""}
          ${it.missingProvider ? `<span class="chip tone-amber">缺外部 ID</span>` : ""}
        </label>`).join("")}
      `;
      $("modalFoot").innerHTML = `
        <span style="font-size:12px;color:var(--rose);">高危操作：请确认所选条目可永久移除</span>
        <div class="row-actions">
          <button type="button" class="btn" id="mdCancel">取消</button>
          <button type="button" class="btn btn-danger" id="mdRun" ${selected.size === 0 ? "disabled" : ""}>确认永久删除 (${selected.size})</button>
        </div>
      `;
      $("mdAll").addEventListener("change", (e) => {
        if (e.target.checked) items.forEach((i) => selected.add(i.itemId)); else selected.clear();
        renderList();
      });
      $("modalBody").querySelectorAll("[data-md]").forEach((cb) => {
        cb.addEventListener("change", (e) => {
          if (e.target.checked) selected.add(cb.dataset.md); else selected.delete(cb.dataset.md);
          renderList();
        });
      });
      $("mdCancel").addEventListener("click", closeModal);
      $("mdRun").addEventListener("click", async (e) => {
        const btn = e.currentTarget;
        btn.disabled = true; btn.textContent = "删除中…";
        try {
          const out = await C.api("./api/scrape-anomalies/delete", { method: "POST", body: { items: Array.from(selected), confirm: true } });
          closeModal();
          const deleted = C.num(out && out.deletedCount);
          const failed = C.num(out && out.failedCount);
          const firstErr = (out && Array.isArray(out.failedDetails) && out.failedDetails[0] && out.failedDetails[0].error) || "";
          C.toast(`删除完成：成功 ${deleted} 个${failed ? `，失败 ${failed} 个${firstErr ? `（${firstErr}）` : ""}` : ""}`);
          await loadBootstrap(true);
          await renderScrapeView();
        } catch (err) {
          C.toast(err.message);
          btn.disabled = false; btn.textContent = `确认永久删除 (${selected.size})`;
        }
      });
    };
    renderList();
  }

  // ───── 视图 3：重复媒体（版本体积可视化对比卡片） ─────

  async function renderDuplicateView() {
    const activeEl = document.activeElement;
    const keepFocus = activeEl && activeEl.id === "dpSearch";
    const selPos = keepFocus ? activeEl.selectionStart : null;

    const f = state.dup;
    const minCount = f.mode === "dual" ? 3 : 2;
    const qs = new URLSearchParams({
      minCount: String(minCount), type: f.type, library: f.library, q: f.q, page: String(f.page), size: String(f.size),
    });
    const data = await C.api(`./api/duplicate-media?${qs.toString()}`);
    f.data = data;
    f.page = data.page || 1;
    syncURL("replace");
    const libs = (state.boot && state.boot.cache && state.boot.cache.libraries) || [];
    const sum = data.summary || {};
    const groups = data.groups || [];

    const libOptions = `<option value="">全部媒体库</option>` + libs.map((l) =>
      `<option value="${C.esc(l.name)}"${f.library === l.name ? " selected" : ""}>${C.esc(l.name)}</option>`
    ).join("");

    const listHTML = groups.length ? `<div class="dup-list">${groups.map((g, gIdx) => {
      const open = f.openGroups[g.groupKey] !== undefined ? !!f.openGroups[g.groupKey] : gIdx === 0;
      const maxSz = Math.max(1, ...(g.items || []).map((it) => C.num(it.fileSize)));
      const rows = (g.items || []).map((it, idx) => {
        const keep = idx === 0;
        const pct = C.num(it.fileSize) > 0 ? Math.max(8, Math.round((C.num(it.fileSize) / maxSz) * 100)) : (keep ? 100 : 40);
        const res = C.resLabel(it.width, it.height);
        return `<div class="ver-row ${keep ? "is-keep" : ""}">
          <div style="display:flex;align-items:center;gap:5px;flex-wrap:wrap;">
            <span class="chip ${keep ? "tone-emerald" : "tone-rose"}">${keep ? "推荐保留" : "冗余版本"}</span>
            ${res ? `<span class="chip tone-accent">${C.esc(res)}</span>` : ""}
            ${it.libraryName ? `<span class="chip">${C.esc(it.libraryName)}</span>` : ""}
          </div>
          <div class="ver-info">
            <div class="ver-name" data-copy="${C.esc(it.name)}" title="点击复制名称">${C.esc(it.name)}</div>
            <div class="ver-path" data-copy="${C.esc(it.path)}" title="点击复制路径">${C.esc(it.path || "—")}</div>
          </div>
          <div class="ver-size">
            <strong class="tabular">${C.esc(C.formatSize(it.fileSize))}</strong>
            <div class="size-bar"><i style="width:${pct}%"></i></div>
          </div>
          <a class="btn btn-ghost small" href="${C.novaItemURL(it.itemId)}" target="_blank" rel="noopener noreferrer">${C.icon("external", 14)}<span>Nova</span></a>
        </div>`;
      }).join("");

      return `<div class="dup-card ${open ? "is-open" : ""}" data-group="${C.esc(g.groupKey)}">
        <button type="button" class="dup-head">
          <span class="dup-chev">${C.icon("chevron", 16)}</span>
          <span class="chip tone-amber tabular">${g.count} 个版本</span>
          <span class="chip tone-${C.typeTone(g.mediaType)}">${C.esc(C.typeLabel(g.mediaType))}</span>
          ${g.libraryName ? `<span class="chip">${C.esc(g.libraryName)}</span>` : ""}
          <span class="dup-title" title="${C.esc(g.groupName)}">${C.esc(g.groupName)}</span>
          ${g.freedSize > 0 ? `<span class="dup-reclaim tabular">可释放 ${C.esc(C.formatSize(g.freedSize))}</span>` : ""}
        </button>
        <div class="dup-body" ${open ? "" : "hidden"}>${rows}</div>
      </div>`;
    }).join("")}</div>` : C.empty(
      "当前模式下未发现重复媒体",
      f.mode === "dual" ? "双版本模式跳过恰好 2 个的组，可切换单版本模式查看全部 2+ 重复。" : "可点击「重新分析」或右上角「全量巡检」更新结果。"
    );

    const pagerHTML = data.pages > 1 ? `<div class="pager">
      <button type="button" class="btn small" id="dpPrev" ${data.page <= 1 ? "disabled" : ""}>上一页</button>
      <span class="tabular">第 ${data.page} / ${data.pages} 页 · 共 ${C.formatCount(data.totalGroups)} 组</span>
      <button type="button" class="btn small" id="dpNext" ${data.page >= data.pages ? "disabled" : ""}>下一页</button>
    </div>` : "";

    const dupExLibs = (state.boot && state.boot.config && state.boot.config.excludedLibraries) || [];
    const dupExHint = dupExLibs.length
      ? ` · <span title="${C.esc(dupExLibs.join("、"))}">已排除 ${dupExLibs.length} 个媒体库</span>`
      : "";

    $("view").innerHTML = `<div class="stack">
      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">重复媒体版本治理</h2>
            <p class="card-sub">共 ${C.formatCount(sum.totalGroups)} 组重复 · 可清理 ${C.formatCount(sum.deletableCount)} 个冗余版本${C.num(sum.reclaimableBytes) > 0 ? ` · 预计可释放 ${C.esc(C.formatSize(sum.reclaimableBytes))}` : ""} · 最近分析 ${C.esc(data.lastAnalyzed || "—")}${dupExHint}</p>
          </div>
          <div class="row-actions">
            <button type="button" class="btn btn-primary small" id="btnReanalyzeDup">${C.icon("play", 14)}<span>立即直扫</span></button>
            ${C.num(sum.totalGroups) > 0 ? `<button type="button" class="btn btn-danger-soft small" id="btnPreviewCleanup">${C.icon("trash", 14)}<span>智能预览清理</span></button>` : ""}
          </div>
        </div>

        <div class="toolbar-bar">
          <div class="toolbar-group">
            <div class="segmented" id="dpModeSeg">
              <button type="button" data-val="single" class="${f.mode === "single" ? "is-active" : ""}">单版本库 (2+)</button>
              <button type="button" data-val="dual" class="${f.mode === "dual" ? "is-active" : ""}">双版本库 (3+)</button>
            </div>
            <select id="dpTypeSel" aria-label="媒体类型">
              <option value="">全部类型</option>
              <option value="Movie"${f.type === "Movie" ? " selected" : ""}>电影</option>
              <option value="Episode"${f.type === "Episode" ? " selected" : ""}>剧集单集</option>
            </select>
            <select id="dpLibSel" aria-label="媒体库">${libOptions}</select>
          </div>
          <div class="toolbar-group">
            <label class="search-box">
              ${C.icon("search", 14)}
              <input type="search" id="dpSearch" value="${C.esc(f.q)}" placeholder="搜索片名、剧名或路径…">
            </label>
          </div>
        </div>

        ${listHTML}
        ${pagerHTML}
      </section>
    </div>`;

    bindCopyHandlers($("view"));
    if (keepFocus && $("dpSearch")) {
      $("dpSearch").focus();
      if (selPos != null) $("dpSearch").setSelectionRange(selPos, selPos);
    }

    $("dpModeSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => {
        f.mode = btn.dataset.val;
        try { localStorage.setItem("novaforge.dupMode", f.mode); } catch {}
        f.page = 1;
        if (state.boot) renderChrome(state.boot);
        renderDuplicateView();
      });
    });
    $("dpTypeSel").addEventListener("change", (e) => { f.type = e.target.value; f.page = 1; renderDuplicateView(); });
    $("dpLibSel").addEventListener("change", (e) => { f.library = e.target.value; f.page = 1; renderDuplicateView(); });
    let dtimer = null;
    $("dpSearch").addEventListener("input", (e) => {
      clearTimeout(dtimer);
      dtimer = setTimeout(() => { f.q = e.target.value.trim(); f.page = 1; renderDuplicateView(); }, 300);
    });
    $("view").querySelectorAll(".dup-head").forEach((head) => {
      head.addEventListener("click", () => {
        const card = head.parentElement;
        const body = card.querySelector(".dup-body");
        const next = body.hidden;
        body.hidden = !next;
        card.classList.toggle("is-open", next);
        f.openGroups[card.dataset.group] = next;
      });
    });
    if ($("dpPrev")) $("dpPrev").addEventListener("click", () => { f.page--; renderDuplicateView(); });
    if ($("dpNext")) $("dpNext").addEventListener("click", () => { f.page++; renderDuplicateView(); });

    $("btnReanalyzeDup").addEventListener("click", () => triggerSync("duplicate"));
    if ($("btnPreviewCleanup")) $("btnPreviewCleanup").addEventListener("click", openDuplicateCleanupModal);
  }

  function openDuplicateCleanupModal() {
    const minCount = state.dup.mode === "dual" ? 3 : 2;
    let pPage = 1;
    let deleteAll = false;
    const selected = new Set();
    let previewData = null;

    openModal({
      title: "智能清理重复媒体",
      sub: `默认每组保留体积最大版本，勾选其余较小版本（当前：${state.dup.mode === "dual" ? "双版本 3+" : "单版本 2+"} 模式）`,
      bodyHTML: `<div class="empty">正在生成清理预览…</div>`,
      footHTML: `<button type="button" class="btn" id="pvClose">关闭</button>`,
      onMount: (_, foot) => { foot.querySelector("#pvClose").addEventListener("click", closeModal); },
    });

    const loadPage = async () => {
      $("modalBody").innerHTML = `<div class="empty">正在加载第 ${pPage} 页预览…</div>`;
      try {
        previewData = await C.api(`./api/duplicate-media/preview?minCount=${minCount}&page=${pPage}&size=30`);
        if (!deleteAll) {
          (previewData.groups || []).forEach((g) => {
            (g.items || []).forEach((it) => { if (it.shouldDelete) selected.add(it.itemId); });
          });
        }
        renderPreview();
      } catch (e) {
        $("modalBody").innerHTML = C.empty("加载预览失败", e.message);
      }
    };

    const renderPreview = () => {
      const groups = (previewData && previewData.groups) || [];
      if (!groups.length) {
        $("modalBody").innerHTML = C.empty("没有可清理的重复媒体", "");
        $("modalFoot").innerHTML = `<button type="button" class="btn" id="pvCancel">关闭</button>`;
        $("pvCancel").addEventListener("click", closeModal);
        return;
      }
      const totalDel = C.num(previewData.totalDeleteCount);
      const totalFreed = C.formatSize(previewData.totalFreedSize);
      const countNow = deleteAll ? totalDel : selected.size;

      $("modalBody").innerHTML = `
        <div class="modal-toolbar">
          <div class="row-actions">
            ${deleteAll
              ? `<span class="chip tone-rose">跨页全选：将清理全部 ${C.formatCount(totalDel)} 个冗余版本${C.num(previewData.totalFreedSize) > 0 ? `（约 ${C.esc(totalFreed)}）` : ""}</span>
                 <button type="button" class="btn small" id="pvCancelAll">切回手动勾选</button>`
              : `<button type="button" class="btn btn-danger-soft small" id="pvSelectAllGlobal">跨页选择全部冗余 (${C.formatCount(totalDel)})</button>
                 <span class="chip">已勾选 ${selected.size} 项</span>`
            }
          </div>
          <span class="tabular" style="font-size:12px;color:var(--muted);">第 ${previewData.page} / ${previewData.pages} 页 · 共 ${C.formatCount(previewData.totalGroups)} 组</span>
        </div>
        ${groups.map((g) => `<div class="pv-group">
          <div class="pv-head">
            <span class="chip tone-${C.typeTone(g.mediaType)}">${C.esc(C.typeLabel(g.mediaType))}</span>
            <span>${C.esc(g.groupName)}</span>
          </div>
          <div class="pv-body">
            ${(g.items || []).map((it) => {
              const checked = deleteAll ? it.shouldDelete : selected.has(it.itemId);
              return `<label class="check-row ${checked ? "is-del" : ""}">
                <input type="checkbox" data-pv="${C.esc(it.itemId)}" ${checked ? "checked" : ""} ${deleteAll ? "disabled" : ""}>
                <span class="chip ${checked ? "tone-rose" : "tone-emerald"}">${checked ? "删除" : "保留"}</span>
                <div class="check-main">
                  <div class="check-name">${C.esc(it.name)}</div>
                  <div class="check-path">${C.esc(it.path)}</div>
                </div>
                <code class="tabular">${C.esc(C.formatSize(it.fileSize))}</code>
              </label>`;
            }).join("")}
          </div>
        </div>`).join("")}
      `;

      $("modalFoot").innerHTML = `
        <div class="row-actions">
          ${previewData.pages > 1 ? `
            <button type="button" class="btn small" id="pvPrev" ${pPage <= 1 ? "disabled" : ""}>上一页</button>
            <button type="button" class="btn small" id="pvNext" ${pPage >= previewData.pages ? "disabled" : ""}>下一页</button>
          ` : ""}
        </div>
        <div class="row-actions">
          <button type="button" class="btn" id="pvCancel">取消</button>
          <button type="button" class="btn btn-danger" id="pvExecute" ${countNow === 0 ? "disabled" : ""}>确认清理 (${C.formatCount(countNow)})</button>
        </div>
      `;

      if ($("pvSelectAllGlobal")) $("pvSelectAllGlobal").addEventListener("click", () => { deleteAll = true; renderPreview(); });
      if ($("pvCancelAll")) $("pvCancelAll").addEventListener("click", () => { deleteAll = false; renderPreview(); });
      if ($("pvPrev")) $("pvPrev").addEventListener("click", () => { pPage--; loadPage(); });
      if ($("pvNext")) $("pvNext").addEventListener("click", () => { pPage++; loadPage(); });
      $("modalBody").querySelectorAll("[data-pv]").forEach((cb) => {
        cb.addEventListener("change", (e) => {
          if (e.target.checked) selected.add(cb.dataset.pv); else selected.delete(cb.dataset.pv);
          renderPreview();
        });
      });
      $("pvCancel").addEventListener("click", closeModal);
      $("pvExecute").addEventListener("click", async (e) => {
        const btn = e.currentTarget;
        btn.disabled = true; btn.textContent = "清理中…";
        try {
          const payload = deleteAll ? { deleteAll: true, minCount, confirm: true } : { items: Array.from(selected), minCount, confirm: true };
          const out = await C.api("./api/duplicate-media/cleanup", { method: "POST", body: payload });
          closeModal();
          const deleted = C.num(out && out.deletedCount);
          const failed = C.num(out && out.failedCount);
          const freed = C.num(out && out.freedSize);
          const firstErr = (out && Array.isArray(out.failedDetails) && out.failedDetails[0] && out.failedDetails[0].error) || "";
          const freedPart = freed > 0 ? `，释放 ${C.formatSize(freed)}` : "";
          const failPart = failed > 0 ? `，失败 ${failed} 个${firstErr ? `（${firstErr}）` : ""}` : "";
          C.toast(`清理完成：成功删除 ${deleted} 个版本${freedPart}${failPart}`);
          await loadBootstrap(true);
          await renderDuplicateView();
        } catch (err) {
          C.toast(err.message);
          btn.disabled = false; btn.textContent = `确认清理 (${C.formatCount(countNow)})`;
        }
      });
    };

    loadPage();
  }

  // ───── 视图 3.5：探测失败明细（NovaEmby 0.17.75+） ─────

  function pickField(obj, keys) {
    if (!obj || typeof obj !== "object") return "";
    for (const k of keys) {
      const v = obj[k];
      if (v !== undefined && v !== null && String(v).trim() !== "") return String(v).trim();
    }
    return "";
  }

  function formatProbeTime(raw) {
    if (raw === undefined || raw === null || raw === "") return "—";
    const s = String(raw).trim();
    if (!s) return "—";
    let d = null;
    if (/^\d{10,13}$/.test(s)) {
      const n = Number(s);
      d = new Date(s.length <= 10 ? n * 1000 : n);
    } else if (/[-T:]/.test(s)) {
      d = new Date(s);
    }
    if (d && !Number.isNaN(d.getTime())) {
      const pad = (n) => String(n).padStart(2, "0");
      return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
    }
    return s;
  }

  function pickProbeTime(obj) {
    const direct = pickField(obj, [
      "failedAt", "failed_at", "lastFailedAt", "last_failed_at",
      "occurredAt", "occurred_at", "lastAttemptAt", "last_attempt_at",
      "firstFailedAt", "first_failed_at", "probedAt", "probed_at",
      "recordedAt", "recorded_at", "lastErrorAt", "last_error_at",
      "lastSeenAt", "last_seen_at", "updatedAt", "updated_at",
      "createdAt", "created_at", "at", "time", "timestamp", "ts",
    ]);
    if (direct) return direct;
    if (obj && typeof obj === "object") {
      for (const [k, v] of Object.entries(obj)) {
        if (v === undefined || v === null || v === "") continue;
        if (/(at|time|date|ts)$/i.test(k) && (typeof v === "string" || typeof v === "number")) {
          const s = String(v).trim();
          if (s && s !== "0") return s;
        }
      }
    }
    return "";
  }

  function normalizeProbeItem(raw, libMap) {
    const itemId = pickField(raw, ["itemId", "item_id", "mediaItemId", "media_item_id"]);
    const name = pickField(raw, ["name", "itemName", "item_name", "title", "fileName", "file_name"])
      || pickField(raw, ["path", "filePath", "file_path", "relPath", "relativePath"])
      || (itemId ? `#${itemId}` : "未命名条目");
    const kind = pickField(raw, ["kind", "sourceKind", "source_kind", "mediaKind"]).toLowerCase();
    const libraryId = pickField(raw, ["libraryId", "library_id"]);
    const libraryName = pickField(raw, ["libraryName", "library_name"]) || (libraryId && libMap[libraryId]) || libraryId || "未分组";
    const category = pickField(raw, ["category", "errorCategory", "error_category", "code", "reasonCode"]) || "未分类";
    const message = pickField(raw, ["message", "error", "detail", "reason", "errorMessage", "error_message"]) || "—";
    const path = pickField(raw, ["path", "filePath", "file_path", "relPath", "relativePath"]);
    const failedAt = pickProbeTime(raw);
    const attempts = pickField(raw, ["attempts", "failCount", "fail_count", "count", "retryCount"]);
    return { itemId, name, kind, libraryId, libraryName, category, message, path, failedAt, attempts };
  }

  async function fetchHostAdminJSON(absPath, opts) {
    const options = opts || {};
    const method = (options.method || "GET").toUpperCase();
    const headers = new Headers({ Accept: "application/json" });
    if (options.body !== undefined) headers.set("Content-Type", "application/json");
    if (!["GET", "HEAD"].includes(method)) {
      const token = C.csrf();
      if (token) headers.set("X-Nova-CSRF", token);
    }
    const resp = await fetch(absPath, {
      method,
      headers,
      credentials: "same-origin",
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    });
    const text = await resp.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch { data = null; }
    }
    const msg = (data && (data.error || data.message)) || (text && text.length < 160 ? text.trim() : "") || `宿主接口返回 ${resp.status}`;
    return { status: resp.status, ok: resp.ok, data, message: msg };
  }

  function extractHistoryDays(obj) {
    if (!obj || typeof obj !== "object") return 0;
    const raw = obj.probeHistoryDays !== undefined ? obj.probeHistoryDays
      : (obj.ProbeHistoryDays !== undefined ? obj.ProbeHistoryDays : (obj.settings && obj.settings.probeHistoryDays));
    const n = C.num(raw);
    return n > 0 ? Math.round(n) : 0;
  }

  function extractProbeTotal(obj) {
    if (!obj || typeof obj !== "object") return null;
    for (const k of ["total", "totalCount", "total_count"]) {
      const v = obj[k];
      if (typeof v === "number" && Number.isFinite(v) && v >= 0) return Math.round(v);
    }
    return null;
  }

  async function loadProbeFailures(qs) {
    const direct = await fetchHostAdminJSON(`/api/v1/admin/metadata/probe/failures?${qs.toString()}`);
    if (direct.ok && direct.data && typeof direct.data === "object") {
      state.probe.useProxy = false;
      const items = Array.isArray(direct.data.items) ? direct.data.items : [];
      const next = direct.data.next != null ? String(direct.data.next) : "";
      const total = extractProbeTotal(direct.data);
      return { supported: true, items, next, total };
    }
    if (direct.status === 404 || direct.status === 501) {
      state.probe.useProxy = false;
      return { supported: false, items: [], next: "", total: null };
    }
    if (direct.status === 401 || direct.status === 403) {
      const proxied = await C.api(`./api/probe-failures?${qs.toString()}`);
      state.probe.useProxy = true;
      return {
        supported: proxied.supported !== false,
        items: Array.isArray(proxied.items) ? proxied.items : [],
        next: proxied.next != null ? String(proxied.next) : "",
        total: extractProbeTotal(proxied),
      };
    }
    throw new Error(direct.message);
  }

  async function loadProbeSummary(force) {
    const pb = state.probe.summary;
    if (!force && (pb.status === "loading" || pb.status === "ready" || pb.status === "unsupported")) {
      return pb;
    }
    const seq = ++pb.reqSeq;
    pb.status = "loading";
    pb.error = "";
    if (state.view === "overview" && state.boot) renderOverview();

    try {
      let after = "";
      let total = 0;
      let strm = 0;
      let file = 0;
      let hasMore = false;
      let exactBreakdown = true;
      const maxPages = 25;

      for (let page = 0; page < maxPages; page++) {
        const qs = new URLSearchParams({ scope: "current", limit: "200" });
        if (after) qs.set("after", after);
        const res = await loadProbeFailures(qs);
        if (seq !== pb.reqSeq) return pb;

        if (!res.supported) {
          pb.status = "unsupported";
          pb.total = 0;
          pb.strm = 0;
          pb.file = 0;
          pb.hasMore = false;
          pb.exactBreakdown = false;
          renderProbeBadge();
          if (state.view === "overview" && state.boot) renderOverview();
          return pb;
        }

        const items = Array.isArray(res.items) ? res.items : [];
        for (const raw of items) {
          const kind = pickField(raw, ["kind", "sourceKind", "source_kind", "mediaKind"]).toLowerCase();
          if (kind === "strm") strm++;
          else if (kind === "file") file++;
        }
        total += items.length;

        // 若宿主直接提供总数字段且仍有下一页，直接使用宿主总数避免多余翻页
        if (page === 0 && res.total !== null && res.next) {
          total = Math.max(total, res.total);
          exactBreakdown = false;
          hasMore = false;
          break;
        }

        if (!res.next || items.length === 0) {
          if (page === 0 && res.total !== null && res.total > total) {
            total = res.total;
            exactBreakdown = false;
          }
          break;
        }
        if (page === maxPages - 1) {
          hasMore = true;
          break;
        }
        after = res.next;
      }

      if (seq !== pb.reqSeq) return pb;
      pb.status = "ready";
      pb.total = total;
      pb.strm = strm;
      pb.file = file;
      pb.hasMore = hasMore;
      pb.exactBreakdown = exactBreakdown;
    } catch (err) {
      if (seq !== pb.reqSeq) return pb;
      pb.status = "error";
      pb.error = err && err.message ? err.message : "读取失败";
    }

    renderProbeBadge();
    if (state.view === "overview" && state.boot) renderOverview();
    return pb;
  }

  async function loadProbeSettings() {
    const direct = await fetchHostAdminJSON("/api/v1/admin/metadata/settings");
    if (direct.ok && direct.data && typeof direct.data === "object") {
      return { supported: true, probeHistoryDays: extractHistoryDays(direct.data) || 7 };
    }
    if (direct.status === 404 || direct.status === 501) {
      return { supported: false, probeHistoryDays: 7 };
    }
    if (direct.status === 401 || direct.status === 403) {
      return C.api("./api/probe-failures/settings");
    }
    return null;
  }

  async function saveProbeHistoryDays(days) {
    if (!state.probe.useProxy) {
      const direct = await fetchHostAdminJSON("/api/v1/admin/metadata/settings", {
        method: "PUT",
        body: { probeHistoryDays: days },
      });
      if (direct.ok) return;
      if (direct.status !== 401 && direct.status !== 403) {
        throw new Error(direct.message);
      }
    }
    await C.api("./api/probe-failures/settings", { method: "POST", body: { probeHistoryDays: days } });
  }

  function buildProbeExportURL(f) {
    const qs = new URLSearchParams({ scope: f.scope });
    if (f.libraryId) qs.set("libraryId", f.libraryId);
    if (f.kind) qs.set("kind", f.kind);
    if (f.category) qs.set("category", f.category);
    if (f.includePath) qs.set("includePath", "true");
    if (f.useProxy) {
      return new URL(`./api/probe-failures/export?${qs.toString()}`, document.baseURI).toString();
    }
    return `/api/v1/admin/metadata/probe/failures/export?${qs.toString()}`;
  }

  async function renderProbeView() {
    const activeEl = document.activeElement;
    const keepFocus = activeEl && activeEl.id === "pbCatInput";
    const selPos = keepFocus ? activeEl.selectionStart : null;

    const f = state.probe;
    const seq = ++f.reqSeq;

    if (state.libraries === null) {
      try {
        const lr = await C.api("./api/libraries");
        state.libraries = lr.libraries || [];
      } catch {
        state.libraries = [];
      }
    }

    const qs = new URLSearchParams({ scope: f.scope });
    if (f.libraryId) qs.set("libraryId", f.libraryId);
    if (f.kind) qs.set("kind", f.kind);
    if (f.category) qs.set("category", f.category);
    if (f.after) qs.set("after", f.after);

    const reqs = [loadProbeFailures(qs)];
    if (!f.settingsLoaded) {
      reqs.push(loadProbeSettings().catch(() => null));
    }
    const [data, setRes] = await Promise.all(reqs);
    if (seq !== f.reqSeq || state.view !== "probe") return;

    f.data = data;
    f.supported = data.supported !== false;
    f.next = data.next || "";
    if (setRes && typeof setRes === "object") {
      f.settingsLoaded = true;
      const d = extractHistoryDays(setRes);
      if (d > 0) f.historyDays = d;
    }
    syncURL("replace");

    const allLibs = state.libraries || [];
    const libMap = {};
    allLibs.forEach((l) => { if (l.id) libMap[l.id] = l.name; });

    if (!f.supported) {
      $("view").innerHTML = `<div class="stack">
        <section class="card">
          <div class="card-head">
            <div>
              <h2 class="card-title">探测失败明细（STRM / 本地文件）</h2>
              <p class="card-sub">读取宿主媒体探测失败记录，不增加任何扫库或同步耗时</p>
            </div>
          </div>
          ${C.empty(
            "当前 NovaEmby 宿主版本暂不支持探测失败明细接口",
            "该能力需要 NovaEmby 0.17.75 或更新版本（插件开发教程 5.2 节）。升级宿主后即可在此筛选失效 STRM、坏文件并导出 CSV，无需更新本插件。"
          )}
        </section>
      </div>`;
      return;
    }

    const rawItems = Array.isArray(data.items) ? data.items : [];
    const items = rawItems.map((it) => normalizeProbeItem(it, libMap));
    const pageNo = f.cursorStack.length + 1;

    const libOptions = `<option value="">全部媒体库</option>` + allLibs
      .filter((l) => l.id)
      .map((l) => `<option value="${C.esc(l.id)}"${f.libraryId === l.id ? " selected" : ""}>${C.esc(l.name)}</option>`)
      .join("");

    const exportHref = buildProbeExportURL(f);
    const selectableItems = items.filter((it) => Boolean(it.itemId));
    const allPageSelected = selectableItems.length > 0 && selectableItems.every((it) => f.selected.has(it.itemId));
    const selectedCount = f.selected.size;

    let tableHTML = "";
    if (!items.length) {
      tableHTML = C.empty(
        f.scope === "history" ? "暂无探测失败历史记录" : "当前没有探测失败条目",
        "宿主在扫库或探测媒体信息时若遇到失效 STRM 或损坏文件，会自动记录并展示在这里。"
      );
    } else {
      tableHTML = `<div class="table-wrap"><table>
        <thead><tr>
          <th style="width:36px;text-align:center;">
            <input type="checkbox" id="pbSelectAll" aria-label="全选本页"${allPageSelected ? " checked" : ""}${selectableItems.length === 0 ? " disabled" : ""}>
          </th>
          <th>媒体 / 文件</th>
          <th>来源</th>
          <th>媒体库</th>
          <th>失败分类</th>
          <th>错误明细</th>
          <th>时间</th>
          <th>操作</th>
        </tr></thead>
        <tbody>${items.map((it) => {
          const kindBadge = it.kind === "strm"
            ? `<span class="chip tone-amber">STRM</span>`
            : it.kind === "file"
              ? `<span class="chip tone-accent">本地文件</span>`
              : `<span class="chip">${C.esc(it.kind || "未知")}</span>`;
          const subPath = it.path && it.path !== it.name
            ? `<div class="media-path" data-copy="${C.esc(it.path)}" title="${C.esc(it.path)}">${C.esc(it.path)}</div>`
            : "";
          const attemptTag = it.attempts ? ` <span class="chip" title="失败次数">×${C.esc(it.attempts)}</span>` : "";
          const checked = it.itemId && f.selected.has(it.itemId);
          return `<tr>
            <td style="text-align:center;">
              <input type="checkbox" data-pb-chk="${C.esc(it.itemId)}" aria-label="选择 ${C.esc(it.name)}"${checked ? " checked" : ""}${it.itemId ? "" : " disabled title=\"该记录缺少条目 ID，无法删除\""}>
            </td>
            <td>
              <div style="min-width:180px;max-width:300px;">
                <div class="media-title" data-copy="${C.esc(it.name)}" title="点击复制">${C.esc(it.name)}</div>
                ${subPath}
              </div>
            </td>
            <td>${kindBadge}</td>
            <td>${C.esc(it.libraryName)}</td>
            <td><button type="button" class="chip tone-rose" data-pb-cat="${C.esc(it.category)}" title="点击按此分类筛选" style="border:none;cursor:pointer;">${C.esc(it.category)}</button>${attemptTag}</td>
            <td><div style="max-width:320px;font-size:12.5px;color:var(--text-2);word-break:break-word;" data-copy="${C.esc(it.message)}" title="点击复制错误详情">${C.esc(it.message)}</div></td>
            <td class="tabular" style="white-space:nowrap;font-size:12.5px;color:var(--muted);">${C.esc(formatProbeTime(it.failedAt))}</td>
            <td>
              <div class="row-actions" style="white-space:nowrap;">
                ${it.itemId ? `<a class="btn btn-ghost small" href="${C.novaItemURL(it.itemId)}" target="_blank" rel="noopener noreferrer">${C.icon("external", 14)}<span>Nova</span></a>` : ""}
                ${it.itemId ? `<button type="button" class="btn btn-danger-soft small" data-pb-del="${C.esc(it.itemId)}">${C.icon("trash", 14)}<span>删除</span></button>` : `<span style="font-size:12px;color:var(--muted);">—</span>`}
              </div>
            </td>
          </tr>`;
        }).join("")}</tbody>
      </table></div>`;
    }

    const hasPrev = f.cursorStack.length > 0;
    const hasNext = Boolean(f.next);
    const pagerHTML = (hasPrev || hasNext) ? `<div class="pager">
      <button type="button" class="btn small" id="pbPrev" ${hasPrev ? "" : "disabled"}>上一页</button>
      <span class="tabular">第 ${pageNo} 页 · 本页 ${C.formatCount(items.length)} 条</span>
      <button type="button" class="btn small" id="pbNext" ${hasNext ? "" : "disabled"}>下一页</button>
    </div>` : "";

    $("view").innerHTML = `<div class="stack">
      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">探测失败明细（STRM / 本地文件）</h2>
            <p class="card-sub">直连 NovaEmby 0.17.75+ 管理接口按需查询，零额外扫库开销；接口不返回 STRM 文件内的真实目标地址</p>
          </div>
          <div class="row-actions" style="flex-wrap:wrap;align-items:center;">
            <button type="button" class="btn btn-ghost small" id="pbClearSel"${selectedCount === 0 ? " hidden" : ""}>清空已选</button>
            <button type="button" class="btn btn-danger-soft small" id="pbBatchDel" ${selectedCount === 0 ? "disabled title=\"请先在下方勾选要删除的条目\"" : ""}>${C.icon("trash", 14)}<span id="pbBatchDelText">${selectedCount > 0 ? `批量删除 (${C.formatCount(selectedCount)})` : "批量删除"}</span></button>
            <label style="display:inline-flex;align-items:center;gap:6px;font-size:12.5px;color:var(--text-2);cursor:pointer;">
              <input type="checkbox" id="pbIncludePath"${f.includePath ? " checked" : ""}>
              <span>CSV 含容器路径</span>
            </label>
            <a class="btn btn-primary small" id="pbExportBtn" href="${C.esc(exportHref)}" download>${C.icon("download", 14)}<span>导出 CSV</span></a>
          </div>
        </div>

        <div class="toolbar-bar">
          <div class="toolbar-group">
            <div class="segmented" id="pbScopeSeg">
              <button type="button" data-val="current" class="${f.scope === "current" ? "is-active" : ""}">当前失败</button>
              <button type="button" data-val="history" class="${f.scope === "history" ? "is-active" : ""}">失败历史（${C.formatCount(f.historyDays)}天）</button>
            </div>
            <div class="segmented" id="pbKindSeg">
              <button type="button" data-val="" class="${f.kind === "" ? "is-active" : ""}">全部来源</button>
              <button type="button" data-val="strm" class="${f.kind === "strm" ? "is-active" : ""}">STRM</button>
              <button type="button" data-val="file" class="${f.kind === "file" ? "is-active" : ""}">本地文件</button>
            </div>
            <select id="pbLibSel" aria-label="媒体库">${libOptions}</select>
          </div>
          <div class="toolbar-group">
            <label class="search-box">
              ${C.icon("search", 14)}
              <input type="search" id="pbCatInput" value="${C.esc(f.category)}" placeholder="按失败分类筛选…">
            </label>
            <div class="row-actions" style="align-items:center;gap:6px;">
              <span style="font-size:12px;color:var(--muted);white-space:nowrap;">历史保留</span>
              <input type="number" id="pbDaysInput" min="1" max="365" value="${C.esc(String(f.historyDays))}" aria-label="失败历史保留天数" style="width:68px;padding:6px 8px;border-radius:8px;border:1px solid var(--line);background:var(--surface-2);color:var(--text);font-size:12.5px;">
              <span style="font-size:12px;color:var(--muted);">天</span>
              <button type="button" class="btn small" id="pbSaveDays">保存</button>
            </div>
          </div>
        </div>

        ${tableHTML}
        ${pagerHTML}
      </section>
    </div>`;

    bindCopyHandlers($("view"));
    if (keepFocus && $("pbCatInput")) {
      $("pbCatInput").focus();
      if (selPos != null) $("pbCatInput").setSelectionRange(selPos, selPos);
    }

    const resetAndReload = () => {
      f.after = "";
      f.cursorStack = [];
      f.selected.clear();
      renderProbeView();
    };

    const itemById = new Map();
    items.forEach((it) => { if (it.itemId) itemById.set(it.itemId, it); });

    const syncSelectionUI = () => {
      const cnt = f.selected.size;
      const batchBtn = $("pbBatchDel");
      const batchText = $("pbBatchDelText");
      if (batchBtn) {
        batchBtn.disabled = cnt === 0;
        batchBtn.title = cnt === 0 ? "请先在下方勾选要删除的条目" : "";
      }
      if (batchText) {
        batchText.textContent = cnt > 0 ? `批量删除 (${C.formatCount(cnt)})` : "批量删除";
      }
      const clearBtn = $("pbClearSel");
      if (clearBtn) clearBtn.hidden = cnt === 0;
      const selAll = $("pbSelectAll");
      if (selAll) {
        selAll.checked = selectableItems.length > 0 && selectableItems.every((it) => f.selected.has(it.itemId));
      }
    };

    const openProbeDeleteModal = (targets) => {
      const list = targets.filter((t) => t && t.itemId);
      if (!list.length) {
        C.toast("没有可删除的有效条目");
        return;
      }
      const preview = list.slice(0, 12);
      const moreCount = list.length - preview.length;
      const bodyHTML = `
        <div class="callout tone-rose" style="margin-bottom:14px;">
          <div class="callout-left">
            <span class="callout-ico">${C.icon("alert")}</span>
            <div>
              <strong>不可撤销的真实删除</strong>
              <p>将通过 NovaEmby 宿主删除这 <strong>${C.formatCount(list.length)}</strong> 个媒体条目（按媒体库设置执行深度删除，含对应的本地文件或 .strm 文件），删除后无法恢复。</p>
            </div>
          </div>
        </div>
        <div class="table-wrap" style="max-height:280px;overflow:auto;">
          <table>
            <thead><tr><th>条目名称</th><th>来源</th><th>媒体库</th><th>分类</th></tr></thead>
            <tbody>${preview.map((it) => `<tr>
              <td><div class="media-title">${C.esc(it.name)}</div></td>
              <td><span class="chip ${it.kind === "strm" ? "tone-amber" : "tone-accent"}">${it.kind === "strm" ? "STRM" : (it.kind === "file" ? "本地文件" : C.esc(it.kind || "未知"))}</span></td>
              <td>${C.esc(it.libraryName || "—")}</td>
              <td><span class="chip tone-rose">${C.esc(it.category || "—")}</span></td>
            </tr>`).join("")}</tbody>
          </table>
        </div>
        ${moreCount > 0 ? `<p style="margin-top:8px;font-size:12px;color:var(--muted);">以及其余 ${C.formatCount(moreCount)} 个已勾选条目…</p>` : ""}
      `;
      openModal({
        title: list.length === 1 ? "确认删除探测失败条目" : `确认批量删除 ${C.formatCount(list.length)} 个条目`,
        sub: "删除将遵循插件设置的并发数与 503 自动退避重试策略，并写入宿主活动日志。",
        bodyHTML,
        footHTML: `<span style="font-size:12px;color:var(--muted);">共 ${C.formatCount(list.length)} 项</span>
          <div class="row-actions">
            <button type="button" class="btn" id="pbDelCancel">取消</button>
            <button type="button" class="btn btn-danger" id="pbDelConfirm">确认删除 (${C.formatCount(list.length)})</button>
          </div>`,
        onMount: (_, foot) => {
          foot.querySelector("#pbDelCancel").addEventListener("click", closeModal);
          foot.querySelector("#pbDelConfirm").addEventListener("click", async (ev) => {
            const btn = ev.currentTarget;
            btn.disabled = true;
            const ids = list.map((it) => it.itemId);
            const batchSize = 500;
            let totalDeleted = 0;
            let totalFailed = 0;
            let firstErr = "";
            try {
              for (let i = 0; i < ids.length; i += batchSize) {
                const chunk = ids.slice(i, i + batchSize);
                btn.textContent = ids.length > batchSize
                  ? `删除中 (${Math.min(i + chunk.length, ids.length)}/${ids.length})…`
                  : "删除中…";
                const res = await C.api("./api/probe-failures/delete", {
                  method: "POST",
                  body: { items: chunk, confirm: true },
                });
                const failedSet = new Set((res.failedItems || []).map((x) => (typeof x === "string" ? x : x && x.itemId)).filter(Boolean));
                chunk.forEach((id) => { if (!failedSet.has(id)) f.selected.delete(id); });
                totalDeleted += C.num(res.deletedCount);
                totalFailed += C.num(res.failedCount);
                if (!firstErr && Array.isArray(res.failedDetails) && res.failedDetails.length) {
                  firstErr = res.failedDetails[0].error || "";
                }
              }
              closeModal();
              const failHint = totalFailed > 0
                ? `，失败 ${totalFailed} 个${firstErr ? `（${firstErr}）` : ""}`
                : "";
              C.toast(`删除完成：成功 ${totalDeleted} 个${failHint}`);
              await loadBootstrap(true);
              await renderProbeView();
            } catch (err) {
              C.toast(err.message);
              btn.disabled = false;
              btn.textContent = `确认删除 (${C.formatCount(list.length)})`;
            }
          });
        },
      });
    };

    if ($("pbSelectAll")) {
      $("pbSelectAll").addEventListener("change", (e) => {
        const checked = e.target.checked;
        selectableItems.forEach((it) => {
          if (checked) f.selected.set(it.itemId, it);
          else f.selected.delete(it.itemId);
        });
        $("view").querySelectorAll("input[data-pb-chk]").forEach((cb) => {
          if (!cb.disabled) cb.checked = checked;
        });
        syncSelectionUI();
      });
    }

    $("view").querySelectorAll("input[data-pb-chk]").forEach((cb) => {
      cb.addEventListener("change", () => {
        const id = cb.dataset.pbChk;
        const item = itemById.get(id);
        if (cb.checked && item) f.selected.set(id, item);
        else f.selected.delete(id);
        syncSelectionUI();
      });
    });

    if ($("pbClearSel")) {
      $("pbClearSel").addEventListener("click", () => {
        f.selected.clear();
        renderProbeView();
      });
    }

    if ($("pbBatchDel")) {
      $("pbBatchDel").addEventListener("click", () => {
        openProbeDeleteModal(Array.from(f.selected.values()));
      });
    }

    $("view").querySelectorAll("button[data-pb-del]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const item = itemById.get(btn.dataset.pbDel);
        if (item) openProbeDeleteModal([item]);
      });
    });

    $("view").querySelectorAll("button[data-pb-cat]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const cat = btn.dataset.pbCat || "";
        if (!cat || cat === "未分类") return;
        f.category = f.category === cat ? "" : cat;
        resetAndReload();
      });
    });

    $("pbScopeSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => { f.scope = btn.dataset.val; resetAndReload(); });
    });
    $("pbKindSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => { f.kind = btn.dataset.val; resetAndReload(); });
    });
    $("pbLibSel").addEventListener("change", (e) => { f.libraryId = e.target.value; resetAndReload(); });
    $("pbIncludePath").addEventListener("change", (e) => {
      f.includePath = e.target.checked;
      $("pbExportBtn").href = buildProbeExportURL(f);
    });

    let catTimer = null;
    $("pbCatInput").addEventListener("input", (e) => {
      f.category = e.target.value.trim();
      clearTimeout(catTimer);
      catTimer = setTimeout(resetAndReload, 320);
    });

    $("pbSaveDays").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      const days = parseInt($("pbDaysInput").value, 10);
      if (!Number.isFinite(days) || days < 1 || days > 365) {
        C.toast("历史保留天数需在 1 到 365 天之间");
        return;
      }
      btn.disabled = true;
      try {
        await saveProbeHistoryDays(days);
        f.historyDays = days;
        f.settingsLoaded = true;
        C.toast(`已将探测失败历史保留天数更新为 ${days} 天`);
        await renderProbeView();
      } catch (err) {
        showError(err.message);
      } finally {
        btn.disabled = false;
      }
    });

    if ($("pbPrev")) {
      $("pbPrev").addEventListener("click", () => {
        if (!f.cursorStack.length) return;
        f.after = f.cursorStack.pop() || "";
        renderProbeView();
      });
    }
    if ($("pbNext")) {
      $("pbNext").addEventListener("click", () => {
        if (!f.next) return;
        f.cursorStack.push(f.after);
        f.after = f.next;
        renderProbeView();
      });
    }
  }

  // ───── 视图 3.8：STRM 残留附属文件（洗版遗留 NFO / JSON / 图片） ─────

  function buildOrphanExportURL(f, format) {
    const qs = new URLSearchParams({ format: format || "csv" });
    if (f.category && f.category !== "all") qs.set("category", f.category);
    if (f.library) qs.set("library", f.library);
    if (f.q) qs.set("q", f.q);
    return new URL(`./api/orphan-files/export?${qs.toString()}`, document.baseURI).toString();
  }

  function orphanCategoryBadge(cat) {
    if (cat === "nfo") return `<span class="chip tone-amber">NFO</span>`;
    if (cat === "json") return `<span class="chip tone-violet">JSON</span>`;
    if (cat === "image") return `<span class="chip tone-accent">图片</span>`;
    return `<span class="chip">${C.esc(cat || "其他")}</span>`;
  }

  async function renderOrphanView() {
    const activeEl = document.activeElement;
    const keepFocus = activeEl && activeEl.id === "orSearch";
    const selPos = keepFocus ? activeEl.selectionStart : null;

    const f = state.orphan;
    const qs = new URLSearchParams({
      category: f.category,
      library: f.library,
      q: f.q,
      page: String(f.page),
      size: String(f.size),
    });
    const data = await C.api(`./api/orphan-files?${qs.toString()}`);
    f.data = data;
    f.page = data.page || 1;
    syncURL("replace");

    const libs = (state.boot && state.boot.cache && state.boot.cache.libraries) || [];
    const sum = data.summary || {};
    const items = data.items || [];
    const filteredTotal = C.num(data.total);
    const filteredBytes = C.num(data.filteredBytes);

    const libOptions = `<option value="">全部媒体库</option>` + libs.map((l) =>
      `<option value="${C.esc(l.name)}"${f.library === l.name ? " selected" : ""}>${C.esc(l.name)}</option>`
    ).join("");

    const allPageSelected = items.length > 0 && items.every((it) => f.selected.has(it.id));
    const selectedCount = f.selected.size;
    const csvHref = buildOrphanExportURL(f, "csv");
    const shHref = buildOrphanExportURL(f, "sh");
    const hasFilter = (f.category && f.category !== "all") || Boolean(f.library) || Boolean(f.q);

    let permBanner = "";
    if (f.permissionWarning) {
      permBanner = `<div class="callout tone-amber" style="margin-bottom:16px;">
        <div class="callout-left">
          <span class="callout-ico">${C.icon("shield")}</span>
          <div>
            <strong>部分文件因目录写权限不足未能直接删除</strong>
            <p>NovaEmby 插件在部分容器中以 <code>nobody</code> 身份运行，或媒体目录为只读挂载。你可以点击右上角「清理脚本 (.sh)」下载安全清理脚本，在宿主机 / NAS 终端中一键执行。</p>
          </div>
        </div>
        <a class="btn btn-primary small" href="${C.esc(shHref)}" download>${C.icon("terminal", 14)}<span>下载清理脚本</span></a>
      </div>`;
    }

    let tableHTML = "";
    if (!items.length) {
      if (!data.lastAnalyzed && C.num(sum.total) === 0) {
        tableHTML = C.empty(
          "尚未扫描 STRM 残留附属文件",
          "点击右上角「立即直扫」或「全量巡检」，NovaForge 将高速遍历挂载的 STRM 目录，检出洗版或删片后遗留的无对应 .strm 的 NFO、JSON 与缩略图。"
        );
      } else if (C.num(sum.total) > 0) {
        tableHTML = C.empty("当前筛选条件下暂无结果", "试试切换文件类型、媒体库或清空搜索关键词。");
      } else {
        tableHTML = C.empty("STRM 目录整洁有序，未发现残留附属文件", "未检测到无对应 .strm 的 NFO、MediaInfo JSON 或缩略图文件。");
      }
    } else {
      tableHTML = `<div class="table-wrap"><table>
        <thead><tr>
          <th style="width:36px;text-align:center;">
            <input type="checkbox" id="orSelectAll" aria-label="全选本页"${allPageSelected ? " checked" : ""}>
          </th>
          <th>残留文件 / 所在目录</th>
          <th>类型</th>
          <th>媒体库</th>
          <th>判定原因</th>
          <th>大小 / 修改时间</th>
          <th>操作</th>
        </tr></thead>
        <tbody>${items.map((it) => {
          const checked = f.selected.has(it.id);
          return `<tr>
            <td style="text-align:center;">
              <input type="checkbox" data-or-chk="${C.esc(it.id)}" aria-label="选择 ${C.esc(it.fileName)}"${checked ? " checked" : ""}>
            </td>
            <td>
              <div style="min-width:260px;max-width:520px;">
                <div class="media-title" style="white-space:normal;word-break:break-all;line-height:1.38;" data-copy="${C.esc(it.fileName)}" title="点击复制文件名">${C.esc(it.fileName)}</div>
                <div class="media-path" style="white-space:normal;word-break:break-all;" data-copy="${C.esc(it.path)}" title="点击复制完整路径：${C.esc(it.path)}">${C.esc(it.dir)}</div>
              </div>
            </td>
            <td>${orphanCategoryBadge(it.category)}</td>
            <td><span class="chip">${C.esc(it.libraryName || "未分组")}</span></td>
            <td style="font-size:12.5px;color:var(--text-2);white-space:nowrap;">${C.esc(it.reason || "无对应 STRM")}</td>
            <td style="white-space:nowrap;">
              <div class="tabular" style="font-size:12.5px;font-weight:600;">${C.esc(C.formatSize(it.fileSize))}</div>
              <div class="tabular" style="font-size:11px;color:var(--muted);">${C.esc(it.modTime || "—")}</div>
            </td>
            <td>
              <button type="button" class="btn btn-danger-soft small" data-or-del="${C.esc(it.id)}">${C.icon("trash", 14)}<span>删除</span></button>
            </td>
          </tr>`;
        }).join("")}</tbody>
      </table></div>`;
    }

    const pagerHTML = data.pages > 1 ? `<div class="pager">
      <button type="button" class="btn small" id="orPrev" ${data.page <= 1 ? "disabled" : ""}>上一页</button>
      <span class="tabular">第 ${data.page} / ${data.pages} 页 · 共 ${C.formatCount(filteredTotal)} 个</span>
      <button type="button" class="btn small" id="orNext" ${data.page >= data.pages ? "disabled" : ""}>下一页</button>
    </div>` : "";

    const orphanExLibs = (state.boot && state.boot.config && state.boot.config.orphanExcludedLibraries) || [];
    const orphanExHint = orphanExLibs.length
      ? ` · <span title="${C.esc(orphanExLibs.join("、"))}">已排除 ${orphanExLibs.length} 个媒体库</span>`
      : "";

    $("view").innerHTML = `<div class="stack">
      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">STRM 残留附属文件清理</h2>
            <p class="card-sub">共 ${C.formatCount(sum.total)} 个残留文件（${C.formatCount(sum.dirCount)} 个目录 · 共占 ${C.esc(C.formatSize(sum.totalBytes))}）· NFO ${C.formatCount(sum.nfoCount)} · JSON ${C.formatCount(sum.jsonCount)} · 图片 ${C.formatCount(sum.imageCount)} · 最近直扫 ${C.esc(data.lastAnalyzed || "—")}${orphanExHint}</p>
          </div>
          <div class="row-actions" style="flex-wrap:wrap;">
            <button type="button" class="btn btn-primary small" id="btnReanalyzeOrphan">${C.icon("play", 14)}<span>立即直扫</span></button>
            <button type="button" class="btn btn-ghost small" id="orClearSel"${selectedCount === 0 ? " hidden" : ""}>清空已选</button>
            <button type="button" class="btn btn-danger-soft small" id="orBatchDel" ${selectedCount === 0 ? "disabled title=\"请先在下方勾选要删除的文件\"" : ""}>${C.icon("trash", 14)}<span id="orBatchDelText">${selectedCount > 0 ? `删除已选 (${C.formatCount(selectedCount)})` : "删除已选"}</span></button>
            ${filteredTotal > 0 ? `<button type="button" class="btn btn-danger small" id="orDeleteAll">${C.icon("trash", 14)}<span>${hasFilter ? `清理筛选全部 (${C.formatCount(filteredTotal)})` : `一键清理全部 (${C.formatCount(filteredTotal)})`}</span></button>` : ""}
            ${filteredTotal > 0 ? `<a class="btn small" href="${C.esc(csvHref)}" download>${C.icon("download", 14)}<span>CSV</span></a>` : ""}
            ${filteredTotal > 0 ? `<a class="btn small" href="${C.esc(shHref)}" download title="适用于只读挂载或 nobody 无写权限场景">${C.icon("terminal", 14)}<span>清理脚本 (.sh)</span></a>` : ""}
          </div>
        </div>

        ${permBanner}

        <div class="toolbar-bar">
          <div class="toolbar-group">
            <div class="segmented" id="orCatSeg">
              <button type="button" data-val="all" class="${f.category === "all" ? "is-active" : ""}">全部 ${C.formatCount(sum.total)}</button>
              <button type="button" data-val="nfo" class="${f.category === "nfo" ? "is-active" : ""}">NFO ${C.formatCount(sum.nfoCount)}</button>
              <button type="button" data-val="json" class="${f.category === "json" ? "is-active" : ""}">JSON ${C.formatCount(sum.jsonCount)}</button>
              <button type="button" data-val="image" class="${f.category === "image" ? "is-active" : ""}">图片 ${C.formatCount(sum.imageCount)}</button>
            </div>
            <select id="orLibSel" aria-label="媒体库">${libOptions}</select>
          </div>
          <div class="toolbar-group">
            <label class="search-box">
              ${C.icon("search", 14)}
              <input type="search" id="orSearch" value="${C.esc(f.q)}" placeholder="搜索文件名或目录…">
            </label>
          </div>
        </div>

        ${tableHTML}
        ${pagerHTML}
      </section>
    </div>`;

    bindCopyHandlers($("view"));
    if (keepFocus && $("orSearch")) {
      $("orSearch").focus();
      if (selPos != null) $("orSearch").setSelectionRange(selPos, selPos);
    }

    const itemById = new Map();
    items.forEach((it) => itemById.set(it.id, it));

    const syncSelectionUI = () => {
      const cnt = f.selected.size;
      const batchBtn = $("orBatchDel");
      const batchText = $("orBatchDelText");
      if (batchBtn) {
        batchBtn.disabled = cnt === 0;
        batchBtn.title = cnt === 0 ? "请先在下方勾选要删除的文件" : "";
      }
      if (batchText) {
        batchText.textContent = cnt > 0 ? `删除已选 (${C.formatCount(cnt)})` : "删除已选";
      }
      const clearBtn = $("orClearSel");
      if (clearBtn) clearBtn.hidden = cnt === 0;
      const selAll = $("orSelectAll");
      if (selAll) {
        selAll.checked = items.length > 0 && items.every((it) => f.selected.has(it.id));
      }
    };

    const openOrphanDeleteModal = ({ targets, deleteAll }) => {
      const count = deleteAll ? filteredTotal : targets.length;
      if (count <= 0) {
        C.toast("没有可删除的残留文件");
        return;
      }
      const preview = deleteAll ? items.slice(0, 12) : targets.slice(0, 12);
      const moreCount = Math.max(0, count - preview.length);
      const sizeText = deleteAll
        ? C.formatSize(filteredBytes)
        : C.formatSize(targets.reduce((acc, it) => acc + C.num(it.fileSize), 0));

      const bodyHTML = `
        <div class="callout tone-amber" style="margin-bottom:14px;">
          <div class="callout-left">
            <span class="callout-ico">${C.icon("shield")}</span>
            <div>
              <strong>安全白名单删除（含实时目录复核）</strong>
              <p>将从磁盘永久删除这 <strong>${C.formatCount(count)}</strong> 个残留附属文件（约 ${C.esc(sizeText)}）。服务端仅允许删除 NFO / JSON / 图片文件，绝不删除任何 <code>.strm</code> 或视频文件；删除前会实时复核目录，若期间恢复了同名 <code>.strm</code> 将自动跳过。</p>
            </div>
          </div>
        </div>
        <div class="table-wrap" style="max-height:280px;overflow:auto;">
          <table>
            <thead><tr><th>文件名</th><th>类型</th><th>媒体库</th><th>大小</th></tr></thead>
            <tbody>${preview.map((it) => `<tr>
              <td>
                <div class="media-title">${C.esc(it.fileName)}</div>
                <div class="media-path">${C.esc(it.dir)}</div>
              </td>
              <td>${orphanCategoryBadge(it.category)}</td>
              <td>${C.esc(it.libraryName || "—")}</td>
              <td class="tabular" style="white-space:nowrap;">${C.esc(C.formatSize(it.fileSize))}</td>
            </tr>`).join("")}</tbody>
          </table>
        </div>
        ${moreCount > 0 ? `<p style="margin-top:8px;font-size:12px;color:var(--muted);">以及其余 ${C.formatCount(moreCount)} 个残留附属文件…</p>` : ""}
      `;

      openModal({
        title: deleteAll
          ? (hasFilter ? `确认清理当前筛选的 ${C.formatCount(count)} 个残留文件` : `确认一键清理全部 ${C.formatCount(count)} 个残留文件`)
          : (count === 1 ? "确认删除该残留附属文件" : `确认删除已选 ${C.formatCount(count)} 个残留文件`),
        sub: "若容器目录为只读挂载或插件无写入权限，可取消后点击「清理脚本 (.sh)」在宿主机执行。",
        bodyHTML,
        footHTML: `<span style="font-size:12px;color:var(--muted);">共 ${C.formatCount(count)} 个 · 约 ${C.esc(sizeText)}</span>
          <div class="row-actions">
            <button type="button" class="btn" id="orDelCancel">取消</button>
            <button type="button" class="btn btn-danger" id="orDelConfirm">确认永久删除 (${C.formatCount(count)})</button>
          </div>`,
        onMount: (_, foot) => {
          foot.querySelector("#orDelCancel").addEventListener("click", closeModal);
          foot.querySelector("#orDelConfirm").addEventListener("click", async (ev) => {
            const btn = ev.currentTarget;
            btn.disabled = true;
            try {
              let totalDeleted = 0;
              let totalSkipped = 0;
              let totalFailed = 0;
              let totalFreed = 0;
              let permDenied = false;
              let firstErr = "";

              if (deleteAll) {
                btn.textContent = "正在清理…";
                const res = await C.api("./api/orphan-files/delete", {
                  method: "POST",
                  body: {
                    deleteAll: true,
                    category: f.category,
                    library: f.library,
                    q: f.q,
                    confirm: true,
                  },
                });
                totalDeleted = C.num(res.deletedCount);
                totalSkipped = C.num(res.skippedCount);
                totalFailed = C.num(res.failedCount);
                totalFreed = C.num(res.freedSize);
                permDenied = Boolean(res.permissionDenied);
                if (Array.isArray(res.failedDetails) && res.failedDetails.length) {
                  firstErr = res.failedDetails[0].error || "";
                }
                if (totalFailed === 0) f.selected.clear();
              } else {
                const ids = targets.map((it) => it.id);
                const batchSize = 500;
                for (let i = 0; i < ids.length; i += batchSize) {
                  const chunk = ids.slice(i, i + batchSize);
                  btn.textContent = ids.length > batchSize
                    ? `删除中 (${Math.min(i + chunk.length, ids.length)}/${ids.length})…`
                    : "删除中…";
                  const res = await C.api("./api/orphan-files/delete", {
                    method: "POST",
                    body: { ids: chunk, confirm: true },
                  });
                  const failedSet = new Set((res.failedDetails || []).map((x) => x.id));
                  chunk.forEach((id) => { if (!failedSet.has(id)) f.selected.delete(id); });
                  totalDeleted += C.num(res.deletedCount);
                  totalSkipped += C.num(res.skippedCount);
                  totalFailed += C.num(res.failedCount);
                  totalFreed += C.num(res.freedSize);
                  if (res.permissionDenied) permDenied = true;
                  if (!firstErr && Array.isArray(res.failedDetails) && res.failedDetails.length) {
                    firstErr = res.failedDetails[0].error || "";
                  }
                }
              }

              f.permissionWarning = permDenied;
              closeModal();
              const parts = [`成功清理 ${totalDeleted} 个`];
              if (totalFreed > 0) parts.push(`释放 ${C.formatSize(totalFreed)}`);
              if (totalSkipped > 0) parts.push(`跳过 ${totalSkipped} 个（已存在同名 STRM）`);
              if (totalFailed > 0) parts.push(`失败 ${totalFailed} 个${firstErr ? `（${firstErr}）` : ""}`);
              C.toast(parts.join("，"));
              await loadBootstrap(true);
              await renderOrphanView();
            } catch (err) {
              C.toast(err.message);
              btn.disabled = false;
              btn.textContent = `确认永久删除 (${C.formatCount(count)})`;
            }
          });
        },
      });
    };

    $("btnReanalyzeOrphan").addEventListener("click", () => triggerSync("orphan"));
    $("orCatSeg").querySelectorAll("button").forEach((btn) => {
      btn.addEventListener("click", () => { f.category = btn.dataset.val; f.page = 1; renderOrphanView(); });
    });
    $("orLibSel").addEventListener("change", (e) => { f.library = e.target.value; f.page = 1; renderOrphanView(); });
    let otimer = null;
    $("orSearch").addEventListener("input", (e) => {
      clearTimeout(otimer);
      otimer = setTimeout(() => { f.q = e.target.value.trim(); f.page = 1; renderOrphanView(); }, 300);
    });
    if ($("orPrev")) $("orPrev").addEventListener("click", () => { f.page--; renderOrphanView(); });
    if ($("orNext")) $("orNext").addEventListener("click", () => { f.page++; renderOrphanView(); });

    if ($("orSelectAll")) {
      $("orSelectAll").addEventListener("change", (e) => {
        const checked = e.target.checked;
        items.forEach((it) => {
          if (checked) f.selected.set(it.id, it);
          else f.selected.delete(it.id);
        });
        $("view").querySelectorAll("input[data-or-chk]").forEach((cb) => { cb.checked = checked; });
        syncSelectionUI();
      });
    }
    $("view").querySelectorAll("input[data-or-chk]").forEach((cb) => {
      cb.addEventListener("change", () => {
        const id = Number(cb.dataset.orChk);
        const item = itemById.get(id);
        if (cb.checked && item) f.selected.set(id, item);
        else f.selected.delete(id);
        syncSelectionUI();
      });
    });
    if ($("orClearSel")) {
      $("orClearSel").addEventListener("click", () => {
        f.selected.clear();
        renderOrphanView();
      });
    }
    if ($("orBatchDel")) {
      $("orBatchDel").addEventListener("click", () => {
        openOrphanDeleteModal({ targets: Array.from(f.selected.values()), deleteAll: false });
      });
    }
    if ($("orDeleteAll")) {
      $("orDeleteAll").addEventListener("click", () => {
        openOrphanDeleteModal({ targets: [], deleteAll: true });
      });
    }
    $("view").querySelectorAll("button[data-or-del]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const item = itemById.get(Number(btn.dataset.orDel));
        if (item) openOrphanDeleteModal({ targets: [item], deleteAll: false });
      });
    });
  }

  // ───── 视图 4：连接与维护（内置可编辑插件设置 + 排除媒体库） ─────

  async function renderSettingsView() {
    const b = state.boot;
    const cfg = b.config || {};
    const tc = state.testConn;

    if (!state.libraries && cfg.apiKeyConfigured) {
      try {
        const lr = await C.api("./api/libraries");
        state.libraries = lr.libraries || [];
      } catch {
        state.libraries = [];
      }
    }
    const allLibs = state.libraries || [];
    const excludedSet = new Set(cfg.excludedLibraries || []);
    const scrapeExcludedSet = new Set(cfg.scrapeExcludedLibraries || []);
    const orphanExcludedSet = new Set(cfg.orphanExcludedLibraries || []);

    const connBanner = tc ? (tc.ok
      ? `<div class="callout tone-emerald" style="margin-top:16px;">
          <div class="callout-left">
            <span class="callout-ico">${C.icon("check")}</span>
            <div>
              <strong>回环通信正常 · ${C.esc(tc.serverName)} (v${C.esc(tc.version)})</strong>
              <p>已探测 ${C.formatCount(tc.libraryCount)} 个媒体库 · 电影 ${C.formatCount(tc.counts.movies)} · 剧集 ${C.formatCount(tc.counts.series)} · 单集 ${C.formatCount(tc.counts.episodes)}（合计 ${C.formatCount(tc.counts.total)} 条）</p>
            </div>
          </div>
        </div>`
      : `<div class="callout tone-amber" style="margin-top:16px;">
          <div class="callout-left">
            <span class="callout-ico">${C.icon("alert")}</span>
            <div><strong>连接检测未通过</strong><p>${C.esc(tc.error)}</p></div>
          </div>
        </div>`) : "";

    const renderLibPills = (targetSet, attrName) => {
      const known = new Set(allLibs.map((l) => l.name));
      const merged = allLibs.map((l) => ({ ...l, isMissing: false }));
      targetSet.forEach((name) => {
        if (!known.has(name)) merged.push({ name, isVirtual: false, isMissing: true });
      });
      if (!merged.length) {
        return `<p class="card-sub">暂未获取到媒体库列表（请先配置 API 密钥或点击「测试回环连接」刷新）。</p>`;
      }
      return merged.map((l) => {
        const ex = targetSet.has(l.name);
        return `<button type="button" class="lib-pill ${ex ? "is-excluded" : ""}" ${attrName}="${C.esc(l.name)}">
          <span>${ex ? "✕" : "+"}</span>
          <span>${C.esc(l.name)}</span>
          ${l.isVirtual ? `<span class="lib-pill-tag">虚拟库</span>` : ""}
          ${l.isMissing ? `<span class="lib-pill-tag">已不存在</span>` : ""}
        </button>`;
      }).join("");
    };

    const libPillsHTML = renderLibPills(excludedSet, "data-ex-lib");
    const scrapeLibPillsHTML = renderLibPills(scrapeExcludedSet, "data-scrape-ex-lib");
    const orphanLibPillsHTML = renderLibPills(orphanExcludedSet, "data-orphan-ex-lib");

    $("view").innerHTML = `<div class="stack">
      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">巡检与查重设置</h2>
            <p class="card-sub">在此直接修改查重模式、跨库查重开关与排除媒体库，保存后立即生效（下一次直扫按新规则执行）</p>
          </div>
          <button type="button" class="btn btn-primary small" id="btnSaveSettings">${C.icon("check", 14)}<span>保存设置</span></button>
        </div>

        <div class="kv-list">
          <div class="kv-row">
            <div>
              <div style="font-weight:600;">跨媒体库查重检测</div>
              <div class="card-sub">开启后电影与剧集按全局 TMDB ID 跨库查重；关闭时仅在各自媒体库内部查重</div>
            </div>
            <label class="switch">
              <input type="checkbox" id="cfgCrossLib" ${cfg.crossLibraryDedup !== false ? "checked" : ""}>
              <span class="switch-track"></span>
            </label>
          </div>

          <div class="kv-row">
            <div>
              <div style="font-weight:600;">默认重复判定模式</div>
              <div class="card-sub">单版本库显示 2+ 重复；双版本库（如 1080P + 4K 共存）仅显示 3+ 重复</div>
            </div>
            <select id="cfgDupMode" aria-label="默认重复判定模式">
              <option value="single"${cfg.defaultVersionMode !== "dual" ? " selected" : ""}>单版本库 (2+ 重复)</option>
              <option value="dual"${cfg.defaultVersionMode === "dual" ? " selected" : ""}>双版本库 (3+ 重复)</option>
            </select>
          </div>

          <div class="kv-row">
            <div>
              <div style="font-weight:600;">扫库完成后自动巡检</div>
              <div class="card-sub">收到宿主 library.scan_finished 事件后自动在后台触发极速巡检（内置 5 分钟冷却）</div>
            </div>
            <label class="switch">
              <input type="checkbox" id="cfgAutoScan" ${cfg.autoAnalyzeOnScan ? "checked" : ""}>
              <span class="switch-track"></span>
            </label>
          </div>

          <div class="kv-row">
            <div>
              <div style="font-weight:600;">批量删除并发数</div>
              <div class="card-sub">NovaEmby 深度删除内部使用排他锁，强烈建议保持 1（串行 + 503 自动退避重试）</div>
            </div>
            <select id="cfgDelConc" aria-label="批量删除并发数">
              ${[1, 2, 3, 4, 5].map((n) => `<option value="${n}"${(cfg.deleteConcurrency || 1) === n ? " selected" : ""}>${n} 并发${n === 1 ? "（推荐）" : ""}</option>`).join("")}
            </select>
          </div>
        </div>

        <div style="margin-top:16px;padding-top:16px;border-top:1px solid var(--line);">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
            <div>
              <div style="font-weight:620;font-size:13.5px;">刮削异常排除媒体库 <span class="chip ${scrapeExcludedSet.size ? "tone-rose" : ""}" id="scrapeExCountChip">已排除 ${scrapeExcludedSet.size} 个</span></div>
              <div class="card-sub">点击下方媒体库即可切换排除状态；被排除的媒体库不参与刮削异常（缺失封面 / 外部 ID）检测</div>
            </div>
            <div class="row-actions">
              <button type="button" class="btn small" id="btnScrapeExVirtual">一键排除虚拟库</button>
              <button type="button" class="btn btn-ghost small" id="btnScrapeExClear">清空排除</button>
            </div>
          </div>
          <div class="lib-picker" id="scrapeLibPicker">${scrapeLibPillsHTML}</div>
        </div>

        <div style="margin-top:16px;padding-top:16px;border-top:1px solid var(--line);">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
            <div>
              <div style="font-weight:620;font-size:13.5px;">查重排除媒体库 <span class="chip ${excludedSet.size ? "tone-rose" : ""}" id="exCountChip">已排除 ${excludedSet.size} 个</span></div>
              <div class="card-sub">点击下方媒体库即可切换排除状态；被排除的虚拟库或独立实体库不参与重复媒体检测与跨库查重</div>
            </div>
            <div class="row-actions">
              <button type="button" class="btn small" id="btnExVirtual">一键排除虚拟库</button>
              <button type="button" class="btn btn-ghost small" id="btnExClear">清空排除</button>
            </div>
          </div>
          <div class="lib-picker" id="libPicker">${libPillsHTML}</div>
        </div>

        <div style="margin-top:16px;padding-top:16px;border-top:1px solid var(--line);">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
            <div>
              <div style="font-weight:620;font-size:13.5px;">残留文件排除媒体库 <span class="chip ${orphanExcludedSet.size ? "tone-rose" : ""}" id="orphanExCountChip">已排除 ${orphanExcludedSet.size} 个</span></div>
              <div class="card-sub">点击下方媒体库即可切换排除状态；被排除的媒体库不参与 STRM 残留附属文件（NFO / JSON / 图片）直扫</div>
            </div>
            <div class="row-actions">
              <button type="button" class="btn small" id="btnOrphanExVirtual">一键排除虚拟库</button>
              <button type="button" class="btn btn-ghost small" id="btnOrphanExClear">清空排除</button>
            </div>
          </div>
          <div class="lib-picker" id="orphanLibPicker">${orphanLibPillsHTML}</div>
        </div>
      </section>

      <div class="settings-grid">
        <section class="card">
          <div class="card-head">
            <div><h2 class="card-title">宿主回环连接</h2><p class="card-sub">密钥仅在 NovaEmby「插件设置」安全配置，不向浏览器回显</p></div>
            <button type="button" class="btn small" id="btnTestConn">${C.icon("shield", 14)}<span>测试回环连接</span></button>
          </div>
          <div class="kv-list">
            <div class="kv-row"><span class="kv-k">宿主回环地址</span><span class="kv-v"><code>${C.esc(cfg.serverUrl || "http://127.0.0.1:8098")}</code></span></div>
            <div class="kv-row"><span class="kv-k">管理员 API 密钥</span><span class="kv-v"><span class="chip ${cfg.apiKeyConfigured ? "tone-emerald" : "tone-rose"}">${cfg.apiKeyConfigured ? "已安全配置（不回显）" : "未配置"}</span></span></div>
          </div>
          ${connBanner}
        </section>

        <section class="card">
          <div class="card-head">
            <div><h2 class="card-title">巡检与缓存维护</h2><p class="card-sub">以下操作仅管理插件本地巡检结果，不会删除真实媒体文件</p></div>
          </div>
          <div class="stack" style="gap:10px;">
            <button type="button" class="btn btn-primary" id="btnSyncAll">${C.icon("play", 14)}<span>全量极速巡检（刮削 + 重复 + 残留）</span></button>
            <button type="button" class="btn" id="btnSyncScrape">${C.icon("alert", 14)}<span>仅极速直扫刮削异常</span></button>
            <button type="button" class="btn" id="btnSyncDup">${C.icon("copy", 14)}<span>仅极速直扫重复媒体</span></button>
            <button type="button" class="btn" id="btnSyncOrphan">${C.icon("filex", 14)}<span>仅极速直扫 STRM 残留文件</span></button>
            <button type="button" class="btn btn-danger-soft" id="btnClearCache">${C.icon("trash", 14)}<span>清空本地巡检结果</span></button>
          </div>
        </section>
      </div>
    </div>`;

    const bindExcludePicker = (pickerId, chipId, virtualBtnId, clearBtnId, attrName, datasetKey, targetSet) => {
      const refresh = () => {
        $(chipId).textContent = `已排除 ${targetSet.size} 个`;
        $(chipId).className = `chip ${targetSet.size ? "tone-rose" : ""}`;
        $(pickerId).querySelectorAll(`[${attrName}]`).forEach((btn) => {
          const ex = targetSet.has(btn.dataset[datasetKey]);
          btn.classList.toggle("is-excluded", ex);
          btn.firstElementChild.textContent = ex ? "✕" : "+";
        });
      };
      $(pickerId).querySelectorAll(`[${attrName}]`).forEach((btn) => {
        btn.addEventListener("click", () => {
          const name = btn.dataset[datasetKey];
          if (targetSet.has(name)) targetSet.delete(name);
          else targetSet.add(name);
          refresh();
        });
      });
      $(virtualBtnId).addEventListener("click", () => {
        let added = 0;
        allLibs.forEach((l) => { if (l.isVirtual) { targetSet.add(l.name); added++; } });
        refresh();
        C.toast(added > 0 ? `已勾选 ${added} 个虚拟库，请点击右上角「保存设置」` : "未检测到无物理路径的虚拟库，你也可以手动点击任意库排除");
      });
      $(clearBtnId).addEventListener("click", () => {
        targetSet.clear();
        refresh();
      });
    };

    bindExcludePicker("scrapeLibPicker", "scrapeExCountChip", "btnScrapeExVirtual", "btnScrapeExClear", "data-scrape-ex-lib", "scrapeExLib", scrapeExcludedSet);
    bindExcludePicker("libPicker", "exCountChip", "btnExVirtual", "btnExClear", "data-ex-lib", "exLib", excludedSet);
    bindExcludePicker("orphanLibPicker", "orphanExCountChip", "btnOrphanExVirtual", "btnOrphanExClear", "data-orphan-ex-lib", "orphanExLib", orphanExcludedSet);

    $("btnSaveSettings").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      try {
        await C.api("./api/settings", {
          method: "POST",
          body: {
            defaultVersionMode: $("cfgDupMode").value,
            crossLibraryDedup: $("cfgCrossLib").checked,
            autoAnalyzeOnScan: $("cfgAutoScan").checked,
            deleteConcurrency: Number($("cfgDelConc").value) || 1,
            excludedLibraries: Array.from(excludedSet),
            scrapeExcludedLibraries: Array.from(scrapeExcludedSet),
            orphanExcludedLibraries: Array.from(orphanExcludedSet),
          },
        });
        C.toast("设置已保存，将在下一次极速直扫时生效");
        await loadBootstrap(true);
        await renderSettingsView();
      } catch (err) {
        showError(err.message);
      } finally {
        btn.disabled = false;
      }
    });

    $("btnTestConn").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      try {
        state.testConn = await C.api("./api/test-connection", { method: "POST" });
        const lr = await C.api("./api/libraries");
        state.libraries = lr.libraries || [];
      } catch (err) {
        state.testConn = { ok: false, error: err.message };
      } finally {
        btn.disabled = false;
        renderSettingsView();
      }
    });
    $("btnSyncAll").addEventListener("click", () => triggerSync("all"));
    $("btnSyncScrape").addEventListener("click", () => triggerSync("scrape"));
    $("btnSyncDup").addEventListener("click", () => triggerSync("duplicate"));
    $("btnSyncOrphan").addEventListener("click", () => triggerSync("orphan"));
    $("btnClearCache").addEventListener("click", () => {
      openModal({
        title: "清空本地分析缓存",
        sub: "仅清空 NovaForge 插件本地 SQLite 缓存与分析结果，不影响 NovaEmby 真实媒体库。",
        bodyHTML: `<p style="font-size:13px;color:var(--text-2);">清空后可随时点击右上角「全量巡检」重新建立索引。</p>`,
        footHTML: `<span/><div class="row-actions"><button type="button" class="btn" id="ccCancel">取消</button><button type="button" class="btn btn-danger" id="ccOk">确认清空</button></div>`,
        onMount: (_, foot) => {
          foot.querySelector("#ccCancel").addEventListener("click", closeModal);
          foot.querySelector("#ccOk").addEventListener("click", async (ev) => {
            ev.currentTarget.disabled = true;
            try {
              await C.api("./api/cache/clear", { method: "POST", body: { confirm: true } });
              closeModal();
              C.toast("已清空本地缓存");
              await loadBootstrap(true);
              renderSettingsView();
            } catch (err) {
              C.toast(err.message);
              ev.currentTarget.disabled = false;
            }
          });
        },
      });
    });
  }

  function bindCopyHandlers(root) {
    root.querySelectorAll("[data-copy]").forEach((el) => {
      el.addEventListener("click", (e) => {
        e.stopPropagation();
        C.copyText(el.dataset.copy, el.dataset.copy.slice(0, 42));
      });
    });
  }

  function boot() {
    C.fillIcons(document);
    initTheme();

    $("brandHome").addEventListener("click", () => setView("overview"));
    $("brandHome").addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") setView("overview"); });
    document.querySelectorAll("#nav .nav-tab").forEach((btn) => {
      btn.addEventListener("click", () => setView(btn.dataset.view));
    });
    $("themeBtn").addEventListener("click", () => {
      applyTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark", true);
    });
    $("refreshBtn").addEventListener("click", async () => {
      state.probe.settingsLoaded = false;
      state.libraries = null;
      await loadBootstrap(true);
      await renderView();
      C.toast("已刷新");
    });
    $("syncBtn").addEventListener("click", () => triggerSync("all"));
    $("cancelSyncBtn").addEventListener("click", async () => {
      try {
        await C.api("./api/sync/cancel", { method: "POST" });
        C.toast("已发送中止同步请求");
      } catch (e) { showError(e.message); }
    });
    $("retryBtn").addEventListener("click", () => renderView());
    $("modalClose").addEventListener("click", closeModal);
    $("modalBackdrop").addEventListener("click", (e) => { if (e.target === $("modalBackdrop")) closeModal(); });
    document.addEventListener("keydown", (e) => { if (e.key === "Escape" && !$("modalBackdrop").hidden) closeModal(); });

    const syncFromLocation = () => {
      const route = parseRouteFromLocation(false);
      applyRouteParams(route.view, route.params);
      setView(route.view, { history: "none" });
    };
    window.addEventListener("popstate", syncFromLocation);
    window.addEventListener("hashchange", syncFromLocation);

    const initial = parseRouteFromLocation(true);
    applyRouteParams(initial.view, initial.params);
    setView(initial.view, { history: "replace" });
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot, { once: true });
  } else {
    boot();
  }
})();
