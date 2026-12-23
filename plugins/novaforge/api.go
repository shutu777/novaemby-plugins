package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

//go:embed assets/*
var assetsFS embed.FS

const (
	cspHeader = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
		"connect-src 'self'; frame-ancestors 'self'; base-uri 'self'; object-src 'none'; form-action 'self'"
	maxBatchItems = 500
)

func fail(status int, message string) *sdk.Response {
	return sdk.JSON(status, map[string]any{"error": message})
}

var uiViewPaths = []string{"/overview", "/scrape", "/duplicates", "/probe", "/orphans", "/settings"}

func (a *application) assetVersion() string {
	a.mu.RLock()
	v := strings.TrimSpace(a.version)
	a.mu.RUnlock()
	if v == "" {
		return "1"
	}
	return v
}

func (a *application) page(r *sdk.Request) *sdk.Response {
	body, err := assetsFS.ReadFile("assets/index.html")
	if err != nil {
		return fail(http.StatusInternalServerError, "页面资源不可用")
	}
	path := r.OriginalPath
	if path == "" {
		path = r.Path
	}
	if path == "" {
		path = "/novaforge"
	}
	trimmed := strings.TrimSuffix(path, "/")
	for _, sub := range uiViewPaths {
		if strings.HasSuffix(trimmed, sub) {
			trimmed = strings.TrimSuffix(trimmed, sub)
			break
		}
	}
	if trimmed == "" {
		trimmed = "/novaforge"
	}
	base := trimmed + "/"
	body = bytes.Replace(body, []byte("<head>"), []byte(`<head><base href="`+html.EscapeString(base)+`">`), 1)
	ver := html.EscapeString(a.assetVersion())
	body = bytes.ReplaceAll(body, []byte(`href="./styles.css"`), []byte(`href="./styles.css?v=`+ver+`"`))
	body = bytes.ReplaceAll(body, []byte(`src="./core.js"`), []byte(`src="./core.js?v=`+ver+`"`))
	body = bytes.ReplaceAll(body, []byte(`src="./app.js"`), []byte(`src="./app.js?v=`+ver+`"`))
	resp := sdk.Bytes(http.StatusOK, "text/html; charset=utf-8", body)
	resp.Header.Set("Content-Security-Policy", cspHeader)
	resp.Header.Set("X-Content-Type-Options", "nosniff")
	resp.Header.Set("Referrer-Policy", "same-origin")
	return resp
}

func (a *application) static(name, mime string) sdk.HandlerFunc {
	return func(_ *sdk.Host, r *sdk.Request) *sdk.Response {
		body, err := assetsFS.ReadFile("assets/" + name)
		if err != nil {
			return fail(http.StatusNotFound, "资源不存在")
		}
		resp := sdk.Bytes(http.StatusOK, mime, body)
		if r != nil && r.Query.Get("v") != "" {
			resp.Header.Set("Cache-Control", "public, max-age=86400")
		} else {
			resp.Header.Set("Cache-Control", "no-cache")
		}
		return resp
	}
}

func (a *application) ready(fn sdk.HandlerFunc) sdk.HandlerFunc {
	return func(h *sdk.Host, r *sdk.Request) *sdk.Response {
		if a.store == nil {
			return fail(http.StatusServiceUnavailable, "插件存储尚未就绪")
		}
		return fn(h, r)
	}
}

func (a *application) routes() map[string]sdk.HandlerFunc {
	raw := map[string]sdk.HandlerFunc{
		"GET /novaforge":            func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/":           func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/overview":   func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/scrape":     func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/duplicates": func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/probe":      func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/orphans":    func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/settings":   func(_ *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /novaforge/app.js":     a.static("app.js", "text/javascript; charset=utf-8"),
		"GET /novaforge/core.js":    a.static("core.js", "text/javascript; charset=utf-8"),
		"GET /novaforge/styles.css": a.static("styles.css", "text/css; charset=utf-8"),

		"GET /novaforge/api/bootstrap":                         a.ready(a.bootstrapAPI),
		"GET /novaforge/api/sync/status":                       a.ready(a.syncStatusAPI),
		"POST /novaforge/api/sync":                             a.ready(a.startSyncAPI),
		"POST /novaforge/api/sync/cancel":                      a.ready(a.cancelSyncAPI),
		"POST /novaforge/api/test-connection":                  a.ready(a.testConnectionAPI),
		"GET /novaforge/api/libraries":                         a.ready(a.librariesAPI),
		"POST /novaforge/api/settings":                         a.ready(a.saveSettingsAPI),
		"POST /novaforge/api/analyze/scrape-anomaly":           a.ready(a.analyzeScrapeAPI),
		"GET /novaforge/api/scrape-anomalies":                  a.ready(a.listScrapeAnomaliesAPI),
		"GET /novaforge/api/scrape-anomalies/missing-posters":  a.ready(a.missingPostersAPI),
		"POST /novaforge/api/scrape-anomalies/find-poster":     a.ready(a.findSinglePosterAPI),
		"POST /novaforge/api/scrape-anomalies/batch-find-posters": a.ready(a.batchFindPostersAPI),
		"POST /novaforge/api/scrape-anomalies/delete":          a.ready(a.deleteScrapeAnomaliesAPI),
		"POST /novaforge/api/analyze/duplicate-media":          a.ready(a.analyzeDuplicateAPI),
		"GET /novaforge/api/duplicate-media":                   a.ready(a.listDuplicatesAPI),
		"GET /novaforge/api/duplicate-media/preview":           a.ready(a.previewDuplicateCleanupAPI),
		"POST /novaforge/api/duplicate-media/cleanup":          a.ready(a.cleanupDuplicatesAPI),
		"GET /novaforge/api/probe-failures":                    a.ready(a.probeFailuresAPI),
		"GET /novaforge/api/probe-failures/export":             a.ready(a.exportProbeFailuresAPI),
		"GET /novaforge/api/probe-failures/settings":           a.ready(a.probeSettingsAPI),
		"POST /novaforge/api/probe-failures/settings":          a.ready(a.saveProbeSettingsAPI),
		"POST /novaforge/api/probe-failures/delete":            a.ready(a.deleteProbeFailuresAPI),
		"POST /novaforge/api/analyze/orphan-files":             a.ready(a.analyzeOrphansAPI),
		"GET /novaforge/api/orphan-files":                      a.ready(a.listOrphansAPI),
		"POST /novaforge/api/orphan-files/delete":              a.ready(a.deleteOrphansAPI),
		"GET /novaforge/api/orphan-files/export":               a.ready(a.exportOrphansAPI),
		"POST /novaforge/api/cache/clear":                      a.ready(a.clearCacheAPI),
	}

	// 统一管理员强校验与安全响应头：绝不依赖单一层鉴权
	wrapped := make(map[string]sdk.HandlerFunc, len(raw))
	for key, handler := range raw {
		next := handler
		wrapped[key] = func(h *sdk.Host, r *sdk.Request) *sdk.Response {
			if r.User == nil {
				return fail(http.StatusUnauthorized, "需要登录管理员账号")
			}
			if !r.User.IsAdmin {
				return fail(http.StatusForbidden, "仅管理员可访问 NovaForge")
			}
			resp := next(h, r)
			if resp == nil {
				resp = sdk.Status(http.StatusNoContent)
			}
			if resp.Header == nil {
				resp.Header = http.Header{}
			}
			if resp.Header.Get("Cache-Control") == "" {
				resp.Header.Set("Cache-Control", "no-store")
			}
			if resp.Header.Get("X-Content-Type-Options") == "" {
				resp.Header.Set("X-Content-Type-Options", "nosniff")
			}
			resp.Header.Set("Referrer-Policy", "same-origin")
			return resp
		}
	}
	return wrapped
}

func (a *application) bootstrapAPI(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
	cacheStats, err := a.store.CacheStats()
	if err != nil {
		return fail(http.StatusInternalServerError, "读取缓存统计失败")
	}
	anomalySum, err := a.store.ScrapeAnomalySummary()
	if err != nil {
		return fail(http.StatusInternalServerError, "读取异常统计失败")
	}
	dupSingle, _ := a.store.DuplicateSummary(2)
	dupDual, _ := a.store.DuplicateSummary(3)
	orphanSum, _ := a.store.OrphanSummary()
	logs, _ := a.store.RecentScanLogs(15)

	cfg := a.cfg()
	rawServerURL := strings.TrimSpace(cfg.String("serverUrl"))
	serverURL := ""
	if rawServerURL != "" {
		if v, err := validateLoopbackServerURL(rawServerURL); err == nil {
			serverURL = v
		}
	}
	prefs := a.effectivePrefs()
	// 安全：绝不返回 serverApiKey 原文或片段，仅返回是否已配置布尔值
	return sdk.JSON(http.StatusOK, map[string]any{
		"version":  a.version,
		"server":   a.server,
		"timeZone": a.clk.zone.String(),
		"now":      a.clk.nowStamp(),
		"config": map[string]any{
			"apiKeyConfigured":        strings.TrimSpace(cfg.String("serverApiKey")) != "",
			"serverUrl":               serverURL,
			"defaultVersionMode":      prefs.DefaultVersionMode,
			"crossLibraryDedup":       prefs.CrossLibraryDedup,
			"autoAnalyzeOnScan":       prefs.AutoAnalyzeOnScan,
			"deleteConcurrency":       prefs.DeleteConcurrency,
			"excludedLibraries":       prefs.ExcludedLibraries,
			"scrapeExcludedLibraries": prefs.ScrapeExcludedLibraries,
			"orphanExcludedLibraries": prefs.OrphanExcludedLibraries,
		},
		"cache":          cacheStats,
		"scrapeSummary":  anomalySum,
		"dupSingle":      dupSingle,
		"dupDual":        dupDual,
		"orphanSummary":  orphanSum,
		"sync":           a.syncMgr.snapshot(),
		"logs":           logs,
		"lastScrapeAt":   a.store.LastModuleTime("scrape_anomaly"),
		"lastDupAt":      a.store.LastModuleTime("duplicate_media"),
		"lastOrphanAt":   a.store.LastModuleTime("orphan_files"),
	})
}

func (a *application) syncStatusAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	stats, _ := a.store.CacheStats()
	resp := map[string]any{
		"sync":  a.syncMgr.snapshot(),
		"cache": stats,
	}
	if r.Query.Get("freshness") == "1" {
		resp["freshness"] = a.checkFreshness(r.Context)
	}
	return sdk.JSON(http.StatusOK, resp)
}

func (a *application) startSyncAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var body struct {
		Mode string `json:"mode"`
	}
	if len(r.Body) > 0 {
		_ = json.Unmarshal(r.Body, &body)
	}
	st, err := a.startBackgroundScan(h, body.Mode)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return sdk.JSON(http.StatusAccepted, map[string]any{
		"message": "极速巡检任务已启动",
		"sync":    st,
	})
}

func (a *application) cancelSyncAPI(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
	if !a.syncMgr.snapshot().Running {
		return sdk.JSON(http.StatusOK, map[string]any{"cancelled": false, "sync": a.syncMgr.snapshot()})
	}
	a.syncMgr.stop()
	return sdk.JSON(http.StatusOK, map[string]any{"cancelled": true, "sync": a.syncMgr.snapshot()})
}

func (a *application) testConnectionAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context, 15*time.Second)
	defer cancel()

	info, err := client.TestConnection(ctx)
	if err != nil {
		return fail(http.StatusBadGateway, err.Error())
	}
	counts, err := client.ItemCounts(ctx)
	if err != nil {
		return fail(http.StatusBadGateway, err.Error())
	}
	folders, _ := client.VirtualFolders(ctx)

	return sdk.JSON(http.StatusOK, map[string]any{
		"ok":           true,
		"serverName":   info.ServerName,
		"version":      info.Version,
		"libraryCount": len(folders),
		"counts": map[string]int64{
			"movies":   counts.MovieCount,
			"series":   counts.SeriesCount,
			"episodes": counts.EpisodeCount,
			"total":    counts.TotalMedia(),
		},
	})
}

// librariesAPI 返回媒体库列表（不含物理路径），用于「连接与维护」页勾选排除媒体库。
func (a *application) librariesAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	out := make([]LibraryInfo, 0)
	if client, err := a.novaClient(); err == nil {
		ctx, cancel := context.WithTimeout(r.Context, 10*time.Second)
		defer cancel()
		if folders, err := client.VirtualFolders(ctx); err == nil {
			for _, vf := range folders {
				name := strings.TrimSpace(vf.Name)
				if name == "" {
					continue
				}
				out = append(out, LibraryInfo{
					ID:             vf.EffectiveID(),
					Name:           name,
					CollectionType: vf.CollectionType,
					IsVirtual:      len(vf.Locations) == 0,
				})
			}
			return sdk.JSON(http.StatusOK, map[string]any{"libraries": out})
		}
	}
	if st, err := a.store.CacheStats(); err == nil {
		for _, l := range st.Libraries {
			out = append(out, LibraryInfo{Name: l.Name})
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{"libraries": out})
}

// saveSettingsAPI 在「连接与维护」页面直接保存插件巡检与查重设置（本地 SQLite 持久化）。
func (a *application) saveSettingsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var body struct {
		DefaultVersionMode      string    `json:"defaultVersionMode"`
		CrossLibraryDedup       bool      `json:"crossLibraryDedup"`
		AutoAnalyzeOnScan       bool      `json:"autoAnalyzeOnScan"`
		DeleteConcurrency       int       `json:"deleteConcurrency"`
		ExcludedLibraries       *[]string `json:"excludedLibraries"`
		ScrapeExcludedLibraries *[]string `json:"scrapeExcludedLibraries"`
		OrphanExcludedLibraries *[]string `json:"orphanExcludedLibraries"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return fail(http.StatusBadRequest, "设置参数格式不正确")
	}
	if body.DefaultVersionMode != "single" && body.DefaultVersionMode != "dual" {
		return fail(http.StatusBadRequest, "默认重复判定模式仅支持 single 或 dual")
	}
	if body.DeleteConcurrency < 1 || body.DeleteConcurrency > 5 {
		return fail(http.StatusBadRequest, "批量清理并发数必须在 1 到 5 之间")
	}
	cur := a.effectivePrefs()
	rawDupLibs := cur.ExcludedLibraries
	if body.ExcludedLibraries != nil {
		rawDupLibs = *body.ExcludedLibraries
	}
	rawScrapeLibs := cur.ScrapeExcludedLibraries
	if body.ScrapeExcludedLibraries != nil {
		rawScrapeLibs = *body.ScrapeExcludedLibraries
	}
	rawOrphanLibs := cur.OrphanExcludedLibraries
	if body.OrphanExcludedLibraries != nil {
		rawOrphanLibs = *body.OrphanExcludedLibraries
	}
	cleanDupLibs, err := sanitizeExcludedLibraries(rawDupLibs)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	cleanScrapeLibs, err := sanitizeExcludedLibraries(rawScrapeLibs)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	cleanOrphanLibs, err := sanitizeExcludedLibraries(rawOrphanLibs)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	req := PluginPrefs{
		DefaultVersionMode:      body.DefaultVersionMode,
		CrossLibraryDedup:       body.CrossLibraryDedup,
		AutoAnalyzeOnScan:       body.AutoAnalyzeOnScan,
		DeleteConcurrency:       body.DeleteConcurrency,
		ExcludedLibraries:       cleanDupLibs,
		ScrapeExcludedLibraries: cleanScrapeLibs,
		OrphanExcludedLibraries: cleanOrphanLibs,
	}

	if err := a.store.SavePrefs(req, a.clk.nowStamp()); err != nil {
		return fail(http.StatusInternalServerError, "保存设置失败")
	}
	if h != nil {
		h.Info("管理员在页面更新了 NovaForge 巡检设置", "user", r.User.Name,
			"crossLibraryDedup", req.CrossLibraryDedup,
			"excludedCount", len(cleanDupLibs),
			"scrapeExcludedCount", len(cleanScrapeLibs),
			"orphanExcludedCount", len(cleanOrphanLibs))
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"saved": true,
		"prefs": req,
	})
}

func sanitizeExcludedLibraries(rawList []string) ([]string, error) {
	if len(rawList) > 200 {
		return nil, fmt.Errorf("排除媒体库数量超出上限")
	}
	seen := map[string]struct{}{}
	clean := make([]string, 0, len(rawList))
	for _, raw := range rawList {
		name := strings.TrimSpace(raw)
		if name == "" || len(name) > 120 {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		clean = append(clean, name)
	}
	return clean, nil
}

func (a *application) analyzeScrapeAPI(h *sdk.Host, _ *sdk.Request) *sdk.Response {
	if a.syncMgr.snapshot().Running {
		return fail(http.StatusConflict, "已有巡检任务正在运行中，请稍候")
	}
	st, err := a.startBackgroundScan(h, "scrape")
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return sdk.JSON(http.StatusAccepted, map[string]any{
		"message": "刮削异常极速直扫已启动",
		"sync":    st,
	})
}

func (a *application) listScrapeAnomaliesAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	f := anomalyFilter{
		Issue:   strings.TrimSpace(r.Query.Get("issue")),
		Type:    strings.TrimSpace(r.Query.Get("type")),
		Library: strings.TrimSpace(r.Query.Get("library")),
		Search:  strings.TrimSpace(r.Query.Get("q")),
		Page:    atoiDefault(r.Query.Get("page"), 1),
		Size:    atoiDefault(r.Query.Get("size"), 20),
	}
	items, total, err := a.store.ListScrapeAnomalies(f)
	if err != nil {
		return fail(http.StatusInternalServerError, "查询刮削异常列表失败")
	}
	sum, _ := a.store.ScrapeAnomalySummary()
	pages := 1
	if total > 0 {
		pages = int((total + int64(f.Size) - 1) / int64(f.Size))
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"items":        items,
		"total":        total,
		"page":         minInt(f.Page, pages),
		"size":         f.Size,
		"pages":        pages,
		"summary":      sum,
		"lastAnalyzed": a.store.LastModuleTime("scrape_anomaly"),
	})
}

func (a *application) missingPostersAPI(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
	items, err := a.store.ListMissingPosterItems(500)
	if err != nil {
		return fail(http.StatusInternalServerError, "查询缺封面列表失败")
	}
	return sdk.JSON(http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (a *application) findSinglePosterAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		ItemID string `json:"itemId"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil || validateItemID(req.ItemID) != nil {
		return fail(http.StatusBadRequest, "请提供有效的条目 ID")
	}
	// 白名单校验：只允许处理刮削异常表中实际存在的条目
	existing, err := a.store.FilterExistingAnomalies([]string{req.ItemID})
	if err != nil || len(existing) == 0 {
		return fail(http.StatusNotFound, "该条目不在当前刮削异常列表中")
	}
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}

	images, err := client.RemoteImages(r.Context, req.ItemID, "Primary")
	if err != nil {
		return fail(http.StatusBadGateway, err.Error())
	}
	if len(images) == 0 {
		return fail(http.StatusNotFound, "未找到可用的远程封面图片")
	}
	chosen := images[0]
	if err := client.DownloadRemoteImage(r.Context, req.ItemID, "Primary", chosen.URL, chosen.ProviderName); err != nil {
		return fail(http.StatusBadGateway, err.Error())
	}
	_ = a.store.MarkPosterFixed(req.ItemID)
	if h != nil {
		h.Info("已补全条目封面", "itemId", req.ItemID, "provider", chosen.ProviderName)
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"itemId":       req.ItemID,
		"providerName": chosen.ProviderName,
	})
}

func (a *application) batchFindPostersAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		Items []string `json:"items"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil || len(req.Items) == 0 {
		return fail(http.StatusBadRequest, "请至少选择一个条目")
	}
	if len(req.Items) > maxBatchItems {
		return fail(http.StatusBadRequest, fmt.Sprintf("单次最多批量处理 %d 个条目", maxBatchItems))
	}
	cleanIDs := sanitizeIDList(req.Items)
	allowed, err := a.store.FilterExistingAnomalies(cleanIDs)
	if err != nil {
		return fail(http.StatusInternalServerError, "校验条目列表失败")
	}
	if len(allowed) == 0 {
		return fail(http.StatusBadRequest, "所选条目不在当前刮削异常列表中")
	}
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}

	successCount, noImageCount, failedCount := 0, 0, 0
	for _, id := range cleanIDs {
		if _, ok := allowed[id]; !ok {
			continue
		}
		if r.Context.Err() != nil {
			failedCount++
			continue
		}
		images, err := client.RemoteImages(r.Context, id, "Primary")
		if err != nil {
			failedCount++
			continue
		}
		if len(images) == 0 {
			noImageCount++
			continue
		}
		if err := client.DownloadRemoteImage(r.Context, id, "Primary", images[0].URL, images[0].ProviderName); err != nil {
			failedCount++
			continue
		}
		_ = a.store.MarkPosterFixed(id)
		successCount++
	}

	if h != nil && successCount > 0 {
		_ = h.Activity(r.Context, "NovaForge 批量补封面",
			fmt.Sprintf("管理员 %s 批量补全封面：成功 %d，无图 %d，失败 %d", r.User.Name, successCount, noImageCount, failedCount), "info")
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"successCount": successCount,
		"noImageCount": noImageCount,
		"failedCount":  failedCount,
	})
}

func (a *application) deleteScrapeAnomaliesAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		Items   []string `json:"items"`
		Confirm bool     `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil || len(req.Items) == 0 {
		return fail(http.StatusBadRequest, "请选择要删除的异常条目")
	}
	if !req.Confirm {
		return fail(http.StatusBadRequest, "删除操作需要显式确认（confirm: true）")
	}
	if len(req.Items) > maxBatchItems {
		return fail(http.StatusBadRequest, fmt.Sprintf("单次最多删除 %d 个条目", maxBatchItems))
	}
	cleanIDs := sanitizeIDList(req.Items)
	// 安全白名单：禁止删除不在刮削异常表中的任意 ID
	allowed, err := a.store.FilterExistingAnomalies(cleanIDs)
	if err != nil {
		return fail(http.StatusInternalServerError, "校验待删除条目失败")
	}
	targetIDs := make([]string, 0, len(allowed))
	pathMap := make(map[string]string, len(allowed))
	for _, id := range cleanIDs {
		if item, ok := allowed[id]; ok {
			targetIDs = append(targetIDs, id)
			pathMap[id] = item.Path
		}
	}
	if len(targetIDs) == 0 {
		return fail(http.StatusBadRequest, "所选条目均不在当前刮削异常列表中")
	}

	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}

	// 使用独立超时上下文，避免前端/反代断连导致宿主深度删除中途 context canceled
	delCtx, cancel := context.WithTimeout(context.Background(), 280*time.Second)
	defer cancel()
	succeeded, failed, failedDetails := deleteItemsSmart(delCtx, client, targetIDs, pathMap, a.deleteConcurrency())
	if len(succeeded) > 0 {
		_ = a.store.RemoveItems(succeeded)
		if h != nil {
			_ = h.Activity(r.Context, "NovaForge 删除刮削异常",
				fmt.Sprintf("管理员 %s 删除 %d 个刮削异常条目（失败 %d）", r.User.Name, len(succeeded), len(failed)), "warn")
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"deletedCount":  len(succeeded),
		"failedCount":   len(failed),
		"failedItems":   failed,
		"failedDetails": failedDetails,
	})
}

func (a *application) analyzeDuplicateAPI(h *sdk.Host, _ *sdk.Request) *sdk.Response {
	if a.syncMgr.snapshot().Running {
		return fail(http.StatusConflict, "已有巡检任务正在运行中，请稍候")
	}
	st, err := a.startBackgroundScan(h, "duplicate")
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return sdk.JSON(http.StatusAccepted, map[string]any{
		"message": "重复媒体极速直扫已启动",
		"sync":    st,
	})
}

func (a *application) listDuplicatesAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	minCount := atoiDefault(r.Query.Get("minCount"), 2)
	if minCount < 2 {
		minCount = 2
	}
	f := duplicateFilter{
		MinCount: minCount,
		Type:     strings.TrimSpace(r.Query.Get("type")),
		Library:  strings.TrimSpace(r.Query.Get("library")),
		Search:   strings.TrimSpace(r.Query.Get("q")),
		Page:     atoiDefault(r.Query.Get("page"), 1),
		Size:     atoiDefault(r.Query.Get("size"), 20),
	}
	groups, totalGroups, err := a.store.ListDuplicateGroups(f)
	if err != nil {
		return fail(http.StatusInternalServerError, "查询重复媒体列表失败")
	}
	sum, _ := a.store.DuplicateSummary(minCount)
	pages := 1
	if totalGroups > 0 {
		pages = int((totalGroups + int64(f.Size) - 1) / int64(f.Size))
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"groups":       groups,
		"totalGroups":  totalGroups,
		"page":         minInt(f.Page, pages),
		"size":         f.Size,
		"pages":        pages,
		"summary":      sum,
		"lastAnalyzed": a.store.LastModuleTime("duplicate_media"),
	})
}

func (a *application) previewDuplicateCleanupAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	minCount := atoiDefault(r.Query.Get("minCount"), 2)
	if minCount < 2 {
		minCount = 2
	}
	page := atoiDefault(r.Query.Get("page"), 1)
	size := atoiDefault(r.Query.Get("size"), 50)

	groups, totalGroups, sum, err := a.store.PreviewDuplicateCleanup(minCount, page, size)
	if err != nil {
		return fail(http.StatusInternalServerError, "生成清理预览失败")
	}
	pages := 1
	if totalGroups > 0 {
		pages = int((totalGroups + int64(size) - 1) / int64(size))
	}
	resp := map[string]any{
		"groups":           groups,
		"totalGroups":      totalGroups,
		"page":             minInt(page, pages),
		"size":             size,
		"pages":            pages,
		"totalDeleteCount": sum.DeletableCount,
		"totalFreedSize":   sum.ReclaimableBytes,
	}
	if r.Query.Get("hostInfo") == "1" {
		if client, err := a.novaClient(); err == nil {
			var pageDelIDs []string
			for _, g := range groups {
				for _, it := range g.Items {
					if it.ShouldDelete && validateItemID(it.ItemID) == nil {
						pageDelIDs = append(pageDelIDs, it.ItemID)
					}
				}
			}
			if len(pageDelIDs) > 0 {
				infoCtx, cancel := context.WithTimeout(r.Context, 3*time.Second)
				defer cancel()
				if info, err := client.DeleteInfo(infoCtx, pageDelIDs); err == nil {
					resp["hostDeletePathsCount"] = len(info.PathsToDelete)
				}
			}
		}
	}
	return sdk.JSON(http.StatusOK, resp)
}

func (a *application) cleanupDuplicatesAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		Items     []string `json:"items"`
		DeleteAll bool     `json:"deleteAll"`
		MinCount  int      `json:"minCount"`
		Confirm   bool     `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil {
		return fail(http.StatusBadRequest, "请求参数格式不正确")
	}
	if !req.Confirm {
		return fail(http.StatusBadRequest, "清理操作需要显式确认（confirm: true）")
	}
	if req.MinCount < 2 {
		req.MinCount = 2
	}

	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}

	var targetIDs []string
	sizeMap := map[string]int64{}
	pathMap := map[string]string{}

	if req.DeleteAll {
		list, err := a.store.CollectAllAutoDeleteDuplicates(req.MinCount)
		if err != nil {
			return fail(http.StatusInternalServerError, "收集待清理重复项失败")
		}
		for _, d := range list {
			if validateItemID(d.ItemID) == nil {
				targetIDs = append(targetIDs, d.ItemID)
				sizeMap[d.ItemID] = d.FileSize
				pathMap[d.ItemID] = d.Path
			}
		}
	} else {
		if len(req.Items) == 0 {
			return fail(http.StatusBadRequest, "请至少选择一个要清理的重复条目")
		}
		if len(req.Items) > maxBatchItems {
			return fail(http.StatusBadRequest, fmt.Sprintf("单次最多清理 %d 个条目", maxBatchItems))
		}
		cleanIDs := sanitizeIDList(req.Items)
		// 安全白名单：只允许清理当前 duplicate_media 表中存在的条目
		allowed, err := a.store.FilterExistingDuplicates(cleanIDs)
		if err != nil {
			return fail(http.StatusInternalServerError, "校验待清理条目失败")
		}
		for _, id := range cleanIDs {
			if d, ok := allowed[id]; ok {
				targetIDs = append(targetIDs, id)
				sizeMap[id] = d.FileSize
				pathMap[id] = d.Path
			}
		}
	}

	if len(targetIDs) == 0 {
		return sdk.JSON(http.StatusOK, map[string]any{
			"deletedCount":  0,
			"freedSize":     0,
			"failedCount":   0,
			"failedItems":   []string{},
			"failedDetails": []DeleteFailureDetail{},
		})
	}

	// 使用独立超时上下文，避免前端/反代断连导致宿主深度删除中途 context canceled
	// 优先走 NovaEmby 0.17.79 批量删除，遇到旧宿主或同目录多版本 409 自动降级逐条并按 MediaSourceId 精准单删
	delCtx, cancel := context.WithTimeout(context.Background(), 280*time.Second)
	defer cancel()
	succeeded, failed, failedDetails := deleteItemsSmart(delCtx, client, targetIDs, pathMap, a.deleteConcurrency())
	var freed int64
	for _, id := range succeeded {
		freed += sizeMap[id]
	}
	if len(succeeded) > 0 {
		_ = a.store.RemoveItems(succeeded)
		if h != nil {
			_ = h.Activity(r.Context, "NovaForge 清理重复媒体",
				fmt.Sprintf("管理员 %s 清理 %d 个重复版本（失败 %d）", r.User.Name, len(succeeded), len(failed)), "warn")
		}
	}

	return sdk.JSON(http.StatusOK, map[string]any{
		"deletedCount":  len(succeeded),
		"freedSize":     freed,
		"failedCount":   len(failed),
		"failedItems":   failed,
		"failedDetails": failedDetails,
	})
}

func (a *application) clearCacheAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil || !req.Confirm {
		return fail(http.StatusBadRequest, "清空本地缓存需要显式确认（confirm: true）")
	}
	if a.syncMgr.snapshot().Running {
		return fail(http.StatusConflict, "同步任务正在运行中，请稍后再清空")
	}
	if err := a.store.ClearAll(); err != nil {
		return fail(http.StatusInternalServerError, "清空本地缓存失败")
	}
	if h != nil {
		h.Info("管理员已清空 NovaForge 本地分析缓存", "user", r.User.Name)
	}
	return sdk.JSON(http.StatusOK, map[string]any{"cleared": true})
}

func parseProbeFailuresQuery(r *sdk.Request) ProbeFailuresQuery {
	return ProbeFailuresQuery{
		Scope:     strings.TrimSpace(r.Query.Get("scope")),
		LibraryID: strings.TrimSpace(r.Query.Get("libraryId")),
		Kind:      strings.TrimSpace(r.Query.Get("kind")),
		Category:  strings.TrimSpace(r.Query.Get("category")),
		After:     r.Query.Get("after"),
		Limit:     atoiDefault(r.Query.Get("limit"), 0),
	}
}

// probeFailuresAPI 查询宿主探测失败明细（NovaEmby 0.17.75+；低版本宿主返回 supported=false 优雅降级）。
func (a *application) probeFailuresAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	q := parseProbeFailuresQuery(r)
	if _, err := q.values(nil); err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context, 20*time.Second)
	defer cancel()

	res, err := client.ProbeFailures(ctx, q)
	if err != nil {
		if errors.Is(err, errProbeNotSupported) {
			return sdk.JSON(http.StatusOK, map[string]any{
				"supported":  false,
				"minVersion": "0.17.75",
				"message":    err.Error(),
				"items":      []any{},
			})
		}
		return fail(http.StatusBadGateway, err.Error())
	}
	payload := map[string]any{
		"supported": true,
		"items":     res.Items,
		"next":      res.Next,
	}
	if res.Total != nil {
		payload["total"] = *res.Total
	}
	return sdk.JSON(http.StatusOK, payload)
}

// exportProbeFailuresAPI 导出探测失败 CSV（透传宿主筛选；仅显式 includePath=true 才包含容器路径）。
func (a *application) exportProbeFailuresAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	q := parseProbeFailuresQuery(r)
	includePath := strings.EqualFold(strings.TrimSpace(r.Query.Get("includePath")), "true")
	if _, err := q.values(&includePath); err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context, 45*time.Second)
	defer cancel()

	csvBytes, ct, err := client.ExportProbeFailuresCSV(ctx, q, includePath)
	if err != nil {
		if errors.Is(err, errProbeNotSupported) {
			return fail(http.StatusNotImplemented, err.Error())
		}
		return fail(http.StatusBadGateway, err.Error())
	}
	scope := q.Scope
	if scope != "history" {
		scope = "current"
	}
	filename := fmt.Sprintf("novaforge-probe-failures-%s-%s.csv", scope, time.Now().Format("20060102"))
	resp := sdk.Bytes(http.StatusOK, ct, csvBytes)
	resp.Header.Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	return resp
}

// probeSettingsAPI 读取宿主探测失败历史保留天数设置。
func (a *application) probeSettingsAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context, 15*time.Second)
	defer cancel()

	settings, err := client.MetadataSettings(ctx)
	if err != nil {
		if errors.Is(err, errProbeNotSupported) {
			return sdk.JSON(http.StatusOK, map[string]any{
				"supported":        false,
				"minVersion":       "0.17.75",
				"probeHistoryDays": 7,
			})
		}
		return fail(http.StatusBadGateway, err.Error())
	}
	days := 7
	if v, ok := settings["probeHistoryDays"]; ok {
		switch n := v.(type) {
		case float64:
			if int(n) > 0 {
				days = int(n)
			}
		case int:
			if n > 0 {
				days = n
			}
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"supported":        true,
		"probeHistoryDays": days,
		"settings":         settings,
	})
}

// saveProbeSettingsAPI 更新宿主 probeHistoryDays 配置，并记录审计日志。
func (a *application) saveProbeSettingsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	var body struct {
		ProbeHistoryDays int `json:"probeHistoryDays"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return fail(http.StatusBadRequest, "参数格式不正确")
	}
	if body.ProbeHistoryDays < 1 || body.ProbeHistoryDays > 365 {
		return fail(http.StatusBadRequest, "探测失败历史保留天数必须在 1 到 365 之间")
	}
	ctx, cancel := context.WithTimeout(r.Context, 15*time.Second)
	defer cancel()

	updated, err := client.UpdateProbeHistoryDays(ctx, body.ProbeHistoryDays)
	if err != nil {
		if errors.Is(err, errProbeNotSupported) {
			return fail(http.StatusNotImplemented, err.Error())
		}
		return fail(http.StatusBadGateway, err.Error())
	}
	if h != nil {
		h.Info("管理员更新宿主探测失败历史保留天数", "user", r.User.Name, "probeHistoryDays", body.ProbeHistoryDays)
		_ = h.Activity(r.Context, "NovaForge 探测失败保留天数已更新",
			fmt.Sprintf("管理员 %s 将 probeHistoryDays 设置为 %d 天", r.User.Name, body.ProbeHistoryDays), "info")
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"saved":            true,
		"probeHistoryDays": body.ProbeHistoryDays,
		"settings":         updated,
	})
}

// deleteProbeFailuresAPI 删除选中的探测失败媒体条目（单条与批量统一入口，串行/可控并发 + 503 退避重试 + 审计日志）。
func (a *application) deleteProbeFailuresAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		Items   []string `json:"items"`
		Confirm bool     `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil || len(req.Items) == 0 {
		return fail(http.StatusBadRequest, "请选择要删除的探测失败条目")
	}
	if !req.Confirm {
		return fail(http.StatusBadRequest, "删除操作需要显式确认（confirm: true）")
	}
	if len(req.Items) > maxBatchItems {
		return fail(http.StatusBadRequest, fmt.Sprintf("单次最多删除 %d 个条目", maxBatchItems))
	}
	targetIDs := sanitizeIDList(req.Items)
	if len(targetIDs) == 0 {
		return fail(http.StatusBadRequest, "所选条目缺少有效的媒体条目 ID")
	}

	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}

	// 使用独立超时上下文，避免前端/反代断连导致宿主深度删除中途 context canceled
	delCtx, cancel := context.WithTimeout(context.Background(), 280*time.Second)
	defer cancel()
	succeeded, failed, failedDetails := deleteItemsSmart(delCtx, client, targetIDs, nil, a.deleteConcurrency())
	if len(succeeded) > 0 {
		_ = a.store.RemoveItems(succeeded)
		if h != nil {
			_ = h.Activity(r.Context, "NovaForge 删除探测失败条目",
				fmt.Sprintf("管理员 %s 删除 %d 个探测失败条目（失败 %d）", r.User.Name, len(succeeded), len(failed)), "warn")
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"deletedCount":  len(succeeded),
		"failedCount":   len(failed),
		"failedItems":   failed,
		"failedDetails": failedDetails,
	})
}

func (a *application) analyzeOrphansAPI(h *sdk.Host, _ *sdk.Request) *sdk.Response {
	if a.syncMgr.snapshot().Running {
		return fail(http.StatusConflict, "已有巡检任务正在运行中，请稍候")
	}
	st, err := a.startBackgroundScan(h, "orphan")
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return sdk.JSON(http.StatusAccepted, map[string]any{
		"message": "STRM 残留文件极速直扫已启动",
		"sync":    st,
	})
}

func parseOrphanFilter(r *sdk.Request) orphanFilter {
	cat := strings.ToLower(strings.TrimSpace(r.Query.Get("category")))
	if cat != "nfo" && cat != "json" && cat != "image" {
		cat = "all"
	}
	return orphanFilter{
		Category: cat,
		Library:  strings.TrimSpace(r.Query.Get("library")),
		Search:   strings.TrimSpace(r.Query.Get("q")),
		Page:     atoiDefault(r.Query.Get("page"), 1),
		Size:     atoiDefault(r.Query.Get("size"), 50),
	}
}

func (a *application) listOrphansAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	f := parseOrphanFilter(r)
	items, total, filteredBytes, err := a.store.ListOrphanFiles(f)
	if err != nil {
		return fail(http.StatusInternalServerError, "查询 STRM 残留文件列表失败")
	}
	sum, _ := a.store.OrphanSummary()
	pages := 1
	if total > 0 {
		pages = int((total + int64(f.Size) - 1) / int64(f.Size))
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"items":         items,
		"total":         total,
		"filteredBytes": filteredBytes,
		"page":          minInt(f.Page, pages),
		"size":          f.Size,
		"pages":         pages,
		"summary":       sum,
		"lastAnalyzed":  a.store.LastModuleTime("orphan_files"),
	})
}

// deleteOrphansAPI 删除选中的或符合当前筛选条件的 STRM 残留附属文件。
// 严格执行：管理员鉴权 + confirm:true + 数据库 ID 白名单 + 实时宿主媒体库路径范围核验 + 实时目录复核。
func (a *application) deleteOrphansAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		IDs       []int64 `json:"ids"`
		DeleteAll bool    `json:"deleteAll"`
		Category  string  `json:"category"`
		Library   string  `json:"library"`
		Search    string  `json:"q"`
		Confirm   bool    `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &req); err != nil {
		return fail(http.StatusBadRequest, "请求参数格式不正确")
	}
	if !req.Confirm {
		return fail(http.StatusBadRequest, "删除操作需要显式确认（confirm: true）")
	}
	if a.syncMgr.snapshot().Running {
		return fail(http.StatusConflict, "巡检任务正在运行中，请稍后再执行清理")
	}

	client, err := a.novaClient()
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	vfCtx, vfCancel := context.WithTimeout(r.Context, 15*time.Second)
	defer vfCancel()
	folders, err := client.VirtualFolders(vfCtx)
	if err != nil {
		return fail(http.StatusBadGateway, "校验宿主媒体库挂载目录失败: "+err.Error())
	}
	allowedRoots := make([]string, 0)
	for _, vf := range folders {
		for _, loc := range vf.Locations {
			if loc = strings.TrimSpace(loc); loc != "" {
				allowedRoots = append(allowedRoots, loc)
			}
		}
	}
	if len(allowedRoots) == 0 {
		return fail(http.StatusBadRequest, "未获取到任何 NovaEmby 媒体库物理目录，已中止删除")
	}

	var targets []OrphanFile
	if req.DeleteAll {
		cat := strings.ToLower(strings.TrimSpace(req.Category))
		if cat != "nfo" && cat != "json" && cat != "image" {
			cat = "all"
		}
		targets, err = a.store.CollectOrphanFiles(orphanFilter{
			Category: cat,
			Library:  strings.TrimSpace(req.Library),
			Search:   strings.TrimSpace(req.Search),
		}, 0)
		if err != nil {
			return fail(http.StatusInternalServerError, "读取待清理残留文件列表失败")
		}
	} else {
		if len(req.IDs) == 0 {
			return fail(http.StatusBadRequest, "请至少选择一个残留文件")
		}
		if len(req.IDs) > maxBatchItems {
			return fail(http.StatusBadRequest, fmt.Sprintf("单次最多删除 %d 个残留文件", maxBatchItems))
		}
		seen := make(map[int64]struct{}, len(req.IDs))
		cleanIDs := make([]int64, 0, len(req.IDs))
		for _, id := range req.IDs {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			cleanIDs = append(cleanIDs, id)
		}
		targets, err = a.store.FilterExistingOrphans(cleanIDs)
		if err != nil {
			return fail(http.StatusInternalServerError, "校验残留文件白名单失败")
		}
	}

	if len(targets) == 0 {
		return sdk.JSON(http.StatusOK, map[string]any{
			"deletedCount":     0,
			"skippedCount":     0,
			"freedSize":        0,
			"failedCount":      0,
			"permissionDenied": false,
			"failedDetails":    []OrphanDeleteFailure{},
		})
	}

	delCtx, delCancel := context.WithTimeout(context.Background(), 260*time.Second)
	defer delCancel()
	outcome := deleteOrphanFilesSafely(delCtx, targets, allowedRoots)

	toRemove := append(append([]int64{}, outcome.DeletedIDs...), outcome.SkippedIDs...)
	if len(toRemove) > 0 {
		_ = a.store.RemoveOrphanIDs(toRemove)
	}
	if h != nil && len(outcome.DeletedIDs) > 0 {
		_ = h.Activity(r.Context, "NovaForge 清理 STRM 残留文件",
			fmt.Sprintf("管理员 %s 清理 %d 个 STRM 残留附属文件（跳过 %d，失败 %d）",
				r.User.Name, len(outcome.DeletedIDs), len(outcome.SkippedIDs), len(outcome.Failed)), "warn")
	}

	return sdk.JSON(http.StatusOK, map[string]any{
		"deletedCount":     len(outcome.DeletedIDs),
		"skippedCount":     len(outcome.SkippedIDs),
		"freedSize":        outcome.FreedBytes,
		"failedCount":      len(outcome.Failed),
		"permissionDenied": outcome.PermissionDenied,
		"failedDetails":    outcome.Failed,
	})
}

// exportOrphansAPI 导出当前筛选条件下的残留文件 CSV 清单或 POSIX 清理脚本（.sh）。
func (a *application) exportOrphansAPI(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	f := parseOrphanFilter(r)
	format := strings.ToLower(strings.TrimSpace(r.Query.Get("format")))
	items, err := a.store.CollectOrphanFiles(f, 0)
	if err != nil {
		return fail(http.StatusInternalServerError, "读取残留文件列表失败")
	}
	dateTag := a.clk.now().Format("20060102")
	if format == "sh" || format == "script" {
		body := formatOrphanShellScript(items, a.clk.nowStamp())
		resp := sdk.Bytes(http.StatusOK, "text/x-shellscript; charset=utf-8", body)
		resp.Header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="novaforge-clean-orphans-%s.sh"`, dateTag))
		return resp
	}
	body := formatOrphanCSV(items)
	resp := sdk.Bytes(http.StatusOK, "text/csv; charset=utf-8", body)
	resp.Header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="novaforge-orphans-%s.csv"`, dateTag))
	return resp
}

func sanitizeIDList(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || validateItemID(id) != nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func atoiDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
