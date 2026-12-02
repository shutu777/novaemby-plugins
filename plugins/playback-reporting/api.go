package main

import (
	"bytes"
	"embed"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

//go:embed assets/*
var assetsFS embed.FS

const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'self'; base-uri 'self'; object-src 'none'; form-action 'self'"

func fail(status int, message string) *sdk.Response {
	return sdk.JSON(status, map[string]any{"error": message})
}

func badRequest(err error) *sdk.Response { return fail(http.StatusBadRequest, err.Error()) }

func (a *application) page(r *sdk.Request) *sdk.Response {
	body, err := assetsFS.ReadFile("assets/index.html")
	if err != nil {
		return fail(http.StatusInternalServerError, "页面资源不可用")
	}
	path := first(r.OriginalPath, r.Path)
	if path == "" {
		path = "/playback-reporting"
	}
	base := strings.TrimSuffix(path, "/") + "/"
	body = bytes.Replace(body, []byte("<head>"), []byte(`<head><base href="`+html.EscapeString(base)+`">`), 1)
	resp := sdk.Bytes(http.StatusOK, "text/html; charset=utf-8", body)
	resp.Header.Set("Content-Security-Policy", csp)
	resp.Header.Set("X-Content-Type-Options", "nosniff")
	resp.Header.Set("Referrer-Policy", "same-origin")
	return resp
}

func (a *application) static(name, mime string) sdk.HandlerFunc {
	return func(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
		body, err := assetsFS.ReadFile("assets/" + name)
		if err != nil {
			return fail(http.StatusNotFound, "资源不存在")
		}
		resp := sdk.Bytes(http.StatusOK, mime, body)
		resp.Header.Set("Cache-Control", "public, max-age=300")
		return resp
	}
}

func (a *application) routes() map[string]sdk.HandlerFunc {
	routes := map[string]sdk.HandlerFunc{
		"GET /playback-reporting":  func(h *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },
		"GET /playback-reporting/": func(h *sdk.Host, r *sdk.Request) *sdk.Response { return a.page(r) },

		"GET /playback-reporting/app.js":     a.static("app.js", "text/javascript; charset=utf-8"),
		"GET /playback-reporting/core.js":    a.static("core.js", "text/javascript; charset=utf-8"),
		"GET /playback-reporting/styles.css": a.static("styles.css", "text/css; charset=utf-8"),

		"GET /playback-reporting/api/bootstrap": a.ready(a.bootstrap),
		"GET /playback-reporting/api/overview":  a.ready(a.overviewAPI),
		"GET /playback-reporting/api/activity":  a.ready(a.activityAPI),
		"GET /playback-reporting/api/users":     a.ready(a.usersAPI),
		"GET /playback-reporting/api/user-ids":  a.ready(a.userIDsAPI),
		"GET /playback-reporting/api/user/{id}": a.ready(a.userAPI),
		"GET /playback-reporting/api/items":     a.ready(a.itemsAPI),
		"GET /playback-reporting/api/hourly":    a.ready(a.hourlyAPI),
		"GET /playback-reporting/api/breakdown": a.ready(a.breakdownAPI),
		"GET /playback-reporting/api/sessions":  a.ready(a.sessionsAPI),
		"GET /playback-reporting/api/backups":   a.ready(a.backupsAPI),
		"GET /playback-reporting/api/export":    a.ready(a.exportAPI),

		"POST /playback-reporting/api/backup":             a.ready(a.backupAPI),
		"POST /playback-reporting/api/import":             a.ready(a.importAPI),
		"POST /playback-reporting/api/clear":              a.ready(a.clearAPI),
		"DELETE /playback-reporting/api/activity/{rowId}": a.ready(a.deleteAPI),
		"POST /playback-reporting/api/users/{id}/exclude": a.ready(a.excludeAPI),
		"POST /playback-reporting/api/users/{id}/include": a.ready(a.includeAPI),
	}
	// Emby「Playback Reporting」兼容接口
	for key, handler := range a.embyRoutes() {
		routes[key] = handler
	}
	// 统一的管理员校验、缓存与安全头
	for key, handler := range routes {
		next := handler
		routes[key] = func(h *sdk.Host, r *sdk.Request) *sdk.Response {
			if r.User == nil {
				return fail(http.StatusUnauthorized, "需要登录管理员账号")
			}
			if !r.User.IsAdmin {
				return fail(http.StatusForbidden, "仅管理员可访问 Playback Reporting")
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
	return routes
}

func (a *application) ready(next sdk.HandlerFunc) sdk.HandlerFunc {
	return func(h *sdk.Host, r *sdk.Request) *sdk.Response {
		if a == nil || a.store == nil || a.engine == nil {
			return fail(http.StatusServiceUnavailable, "Playback Reporting 尚未就绪，请稍后重试")
		}
		return next(h, r)
	}
}

// --- 请求参数 ---

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func queryDays(q url.Values, fallback int) int {
	raw := q.Get("days")
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	if n > 3660 {
		n = 3660
	}
	return n
}

// embyDays 把 Emby 接口的 days 参数换算成本插件报表窗口的天数。
//
// Emby 原版 Playback Reporting 的报表窗口是 start = end_date - days 天，
// 也就是「含 end_date 当天、共 days+1 天」：days=0 为当天，days=6 为 7 天，
// days=29 为 30 天。插件的报表函数按「窗口天数」组织，所以在这里 +1，
// 保证与 Emby 返回的数据范围完全一致（RT / EmbyBot 的日榜、周榜、月榜都依赖这一点）。
func embyDays(days int) int {
	if days < 0 {
		return 1
	}
	return days + 1
}

func (a *application) endDate(q url.Values) (time.Time, error) {
	raw := first(q.Get("end_date"), q.Get("endDate"))
	if raw == "" {
		return a.clk.now(), nil
	}
	t, err := time.ParseInLocation(dayLayout, raw, a.clk.zone)
	if err != nil {
		return time.Time{}, fmt.Errorf("end_date 格式应为 yyyy-MM-dd")
	}
	return t, nil
}

func (a *application) minSeconds() int64 {
	v := cfgInt(a.cfg(), "ignoreShorterThan", 0)
	if v < 0 {
		return 0
	}
	return v
}

func (a *application) cfg() sdk.Config {
	if a.host == nil {
		return sdk.Config{}
	}
	return a.host.Config()
}

func splitList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *application) userName(id string) string {
	users, err := a.store.Users()
	if err != nil {
		return displayName(id, "")
	}
	for _, u := range users {
		if u.ID == id {
			return displayName(u.ID, u.Name)
		}
	}
	return displayName(id, "")
}
