package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

// 本文件实现与 Emby「Playback Reporting」插件完全一致的 HTTP 接口：
// 路由、查询参数、响应字段都按 Emby 插件 2.1.x 的实现对齐，便于现有脚本/面板直接复用。
// 宿主会把 /emby、/mediabrowser 前缀去掉后转发到这里。

func param(r *sdk.Request, names ...string) string {
	for _, name := range names {
		if v, ok := r.Params[name]; ok && v != "" {
			return v
		}
		for key, v := range r.Params {
			if strings.EqualFold(key, name) && v != "" {
				return v
			}
		}
	}
	return ""
}

func (a *application) embyRoutes() map[string]sdk.HandlerFunc {
	return map[string]sdk.HandlerFunc{
		"GET /user_usage_stats/session_list":                    a.ready(a.embySessions),
		"GET /user_usage_stats/user_activity":                   a.ready(a.embyUserActivity),
		"GET /user_usage_stats/user_manage/{Action}/{Id}":       a.ready(a.embyUserManage),
		"GET /user_usage_stats/user_list":                       a.ready(a.embyUserList),
		"GET /user_usage_stats/type_filter_list":                a.ready(a.embyTypeFilter),
		"GET /user_usage_stats/PlayActivity":                    a.ready(a.embyPlayActivity),
		"GET /user_usage_stats/{UserID}/{Date}/GetItems":        a.ready(a.embyGetItemsForDay),
		"GET /user_usage_stats/UserPlaylist":                    a.ready(a.embyUserPlaylist),
		"GET /user_usage_stats/HourlyReport":                    a.ready(a.embyHourly),
		"GET /user_usage_stats/{BreakdownType}/BreakdownReport": a.ready(a.embyBreakdown),
		"GET /user_usage_stats/TvShowsReport":                   a.ready(a.embyTvShows),
		"GET /user_usage_stats/MoviesReport":                    a.ready(a.embyMovies),
		"GET /user_usage_stats/get_items":                       a.ready(a.embyGetItems),
		"GET /user_usage_stats/get_item_stats":                  a.ready(a.embyGetItemStats),
		"GET /user_usage_stats/get_item_path":                   a.ready(a.embyGetItemPath),
		"GET /user_usage_stats/save_backup":                     a.ready(a.embySaveBackup),
		"GET /user_usage_stats/load_backup":                     a.ready(a.embyLoadBackup),
		"POST /user_usage_stats/import_backup":                  a.ready(a.embyImportBackup),
		"POST /user_usage_stats/submit_custom_query":            a.ready(a.embyCustomQuery),
	}
}

// ───── /user_usage_stats/PlayActivity ─────

func (a *application) embyPlayActivity(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := embyDays(queryDays(r.Query, 0))
	usage, days, err := a.store.UsageForDays(days, end, splitList(r.Query.Get("filter")), r.Query.Get("data_type"), a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	names, _ := a.store.userNameMap()
	endDay := a.clk.dayStart(end)

	rows := make([]map[string]any, 0, len(usage)+1)
	userIDs := make([]string, 0, len(usage))
	for id := range usage {
		userIDs = append(userIDs, id)
	}
	sort.Slice(userIDs, func(i, j int) bool {
		return strings.ToLower(a.userNameFor(names, userIDs[i])) < strings.ToLower(a.userNameFor(names, userIDs[j]))
	})
	for _, id := range userIDs {
		series := map[string]int64{}
		for i := 0; i < days; i++ {
			day := endDay.AddDate(0, 0, i-days+1).Format(dayLayout)
			series[day] = usage[id][day]
		}
		rows = append(rows, map[string]any{
			"user_id":    id,
			"user_name":  a.userNameFor(names, id),
			"user_usage": series,
		})
	}
	// Emby 插件在原响应末尾附加一个空的 labels_user，供前端作为 X 轴标签。
	labels := map[string]int64{}
	for i := 0; i < days; i++ {
		labels[endDay.AddDate(0, 0, i-days+1).Format(dayLayout)] = 0
	}
	rows = append(rows, map[string]any{"user_id": "labels_user", "user_name": "labels_user", "user_usage": labels})
	return sdk.JSON(http.StatusOK, rows)
}

func (a *application) userNameFor(names map[string]string, id string) string {
	if name := strings.TrimSpace(names[id]); name != "" {
		return name
	}
	if id == "" || id == "unknown" {
		return "unknown"
	}
	return id
}

// ───── /user_usage_stats/{UserID}/{Date}/GetItems ─────

func (a *application) embyGetItemsForDay(h *sdk.Host, r *sdk.Request) *sdk.Response {
	userID := param(r, "UserID")
	date := param(r, "Date")
	if userID == "" || date == "" {
		return fail(http.StatusBadRequest, "缺少 UserID 或 Date")
	}
	filter := r.Query.Get("Filter")
	if filter == "" {
		filter = r.Query.Get("filter")
	}
	// 外部脚本可能用宿主对外 ID 查询；换成插件事件里的账号主键再查库。
	match := a.resolveUserID(h, userID)
	items, err := a.store.UsageForUser(date, match, splitList(filter), a.minSeconds())
	if err != nil {
		return badRequest(err)
	}
	activity := make([]map[string]any, 0, len(items))
	for _, it := range items {
		activity = append(activity, map[string]any{
			"Time":          it.Date.In(a.clk.zone).Format("15:04"),
			"Id":            it.ItemID,
			"Name":          it.ItemName,
			"Type":          it.ItemType,
			"Client":        it.ClientName,
			"Method":        it.PlaybackMethod,
			"Device":        it.DeviceName,
			"Duration":      fmt.Sprintf("%d", it.NetSeconds()),
			"RowId":         fmt.Sprintf("%d", it.RowID),
			"RemoteAddress": it.RemoteAddress,
		})
	}
	user := map[string]any{"has_image": false, "user_name": a.userName(match), "user_id": userID, "activity": activity}
	return sdk.JSON(http.StatusOK, user)
}

// ───── /user_usage_stats/UserPlaylist ─────

func (a *application) embyUserPlaylist(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	aggregate := r.Query.Get("aggregate_data") == "true" || r.Query.Get("aggregate_data") == "1"
	userID := r.Query.Get("user_id")
	if strings.TrimSpace(userID) != "" {
		userID = a.resolveUserID(h, userID)
	}
	rows, err := a.store.UserPlaylist(embyDays(queryDays(r.Query, 0)), end, userID, r.Query.Get("filter_name"), aggregate, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"date": row.Date, "time": row.Time, "user_id": row.UserID, "item_name": row.ItemName,
			"item_id": row.ItemID, "item_type": row.ItemType, "duration": fmt.Sprintf("%d", row.Duration),
			"remote_address": row.RemoteAddr, "user_name": row.UserName, "user_has_image": row.UserHasImage,
			"row_id": row.RowID,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// ───── /user_usage_stats/HourlyReport ─────

func (a *application) embyHourly(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	userID := a.resolveUserID(h, r.Query.Get("user_id"))
	report, err := a.store.HourlyUsage(userID, embyDays(queryDays(r.Query, 0)), end, splitList(r.Query.Get("filter")), a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	out := map[string]int64{}
	for day := 0; day < 7; day++ {
		for hour := 0; hour < 24; hour++ {
			key := fmt.Sprintf("%d-%02d", day, hour)
			out[key] = report[key]
		}
	}
	return sdk.JSON(http.StatusOK, out)
}

// ───── /user_usage_stats/{BreakdownType}/BreakdownReport ─────

func (a *application) embyBreakdown(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	kind := param(r, "BreakdownType")
	userID := a.resolveUserID(h, r.Query.Get("user_id"))
	rows, err := a.store.Breakdown(kind, userID, embyDays(queryDays(r.Query, 0)), end, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	sortRanking(rows, "count")
	return sdk.JSON(http.StatusOK, rows)
}

// ───── Movies / TV Shows ─────

func (a *application) embyTvShows(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return a.titleReport(h, r, "Episode")
}

func (a *application) embyMovies(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return a.titleReport(h, r, "Movie")
}

func (a *application) titleReport(h *sdk.Host, r *sdk.Request, itemType string) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	userID := a.resolveUserID(h, r.Query.Get("user_id"))
	rows, err := a.store.TitleReport(itemType, userID, embyDays(queryDays(r.Query, 0)), end, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	sortRanking(rows, "count")
	return sdk.JSON(http.StatusOK, rows)
}

// ───── /user_usage_stats/user_activity ─────

func (a *application) embyUserActivity(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	rows, err := a.store.UserReport(embyDays(queryDays(r.Query, 0)), end)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, rows)
}

// ───── 用户列表 / 类型列表 / 排除名单 ─────

func (a *application) embyUserList(h *sdk.Host, r *sdk.Request) *sdk.Response {
	users, err := a.store.Users()
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{"name": displayName(u.ID, u.Name), "id": u.ID, "in_list": u.Excluded})
	}
	return sdk.JSON(http.StatusOK, out)
}

func (a *application) embyTypeFilter(h *sdk.Host, r *sdk.Request) *sdk.Response {
	types, err := a.store.TypeFilterList()
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, types)
}

func (a *application) embyUserManage(h *sdk.Host, r *sdk.Request) *sdk.Response {
	action := strings.ToLower(param(r, "Action"))
	id := param(r, "Id")
	if id != "" {
		id = a.resolveUserID(h, id)
	}
	switch action {
	case "add":
		if id == "" {
			return fail(http.StatusBadRequest, "缺少用户 ID")
		}
		if err := a.store.SetExcluded(id, true); err != nil {
			return fail(http.StatusInternalServerError, err.Error())
		}
		return sdk.JSON(http.StatusOK, 1)
	case "remove_unknown":
		// Emby 里是“删除宿主中已不存在的用户”，这里退化为清理目录里没有播放记录的用户。
		users, err := a.store.Users()
		if err != nil {
			return fail(http.StatusInternalServerError, err.Error())
		}
		removed := 0
		for _, u := range users {
			if u.Plays == 0 && u.Excluded {
				_ = a.store.SetExcluded(u.ID, false)
				removed++
			}
		}
		return sdk.JSON(http.StatusOK, removed)
	default:
		if id == "" {
			return fail(http.StatusBadRequest, "缺少用户 ID")
		}
		if err := a.store.SetExcluded(id, false); err != nil {
			return fail(http.StatusInternalServerError, err.Error())
		}
		return sdk.JSON(http.StatusOK, 1)
	}
}

// ───── 会话 ─────

func (a *application) embySessions(h *sdk.Host, r *sdk.Request) *sdk.Response {
	out := a.engine.sessions()
	return sdk.JSON(http.StatusOK, out)
}

// ───── get_items / get_item_stats / get_item_path ─────

func (a *application) embyGetItems(h *sdk.Host, r *sdk.Request) *sdk.Response {
	items, err := a.store.DistinctItems(strings.TrimSpace(r.Query.Get("filter")), strings.TrimSpace(r.Query.Get("item_type")), 500)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		name := it["name"].(string)
		series := ""
		season := ""
		if kind, _ := it["item_type"].(string); kind == "Episode" {
			if idx := strings.Index(name, " - s"); idx > 0 {
				series = name[:idx]
				rest := name[idx+4:]
				if end := strings.Index(rest, "e"); end >= 2 {
					season = rest[:end]
				}
			}
		}
		out = append(out, map[string]any{
			"id": it["id"], "name": name, "itemType": it["item_type"],
			"series": series, "season": season,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

func (a *application) embyGetItemStats(h *sdk.Host, r *sdk.Request) *sdk.Response {
	id := strings.TrimSpace(r.Query.Get("id"))
	if id == "" {
		return fail(http.StatusBadRequest, "缺少 id")
	}
	rows, err := a.store.ItemStats(id)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	for _, row := range rows {
		// 与 Emby 插件的 get_item_stats 字段对齐；Played 由是否存在播放记录推断。
		row["name"] = row["user_name"]
		row["played"] = "True"
		delete(row, "user_id")
		delete(row, "total_time")
	}
	return sdk.JSON(http.StatusOK, rows)
}

func (a *application) embyGetItemPath(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return sdk.JSON(http.StatusOK, []any{})
}

// ───── 备份 / 导入 ─────

func (a *application) embySaveBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	name, err := a.store.SaveBackup(a.backupDir, a.clk.now())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, []string{"Backup saved: " + name})
}

func (a *application) embyLoadBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	name := first(r.Query.Get("backupfile"), r.Query.Get("file"))
	if name == "" {
		return sdk.JSON(http.StatusOK, []string{"Backup file does not exist"})
	}
	count, err := a.store.LoadBackup(a.backupDir, filepath.Base(name))
	if err != nil {
		return sdk.JSON(http.StatusOK, []string{err.Error()})
	}
	return sdk.JSON(http.StatusOK, []string{fmt.Sprintf("Backup loaded %d items", count)})
}

func (a *application) embyImportBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if len(r.Body) > maxBackup {
		return fail(http.StatusRequestEntityTooLarge, "备份内容超过 8 MiB")
	}
	count, err := a.store.ImportTSV(string(r.Body))
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	a.host.Info("导入 Emby 备份", "items", count)
	return sdk.Status(http.StatusNoContent)
}

// ───── 自定义查询（只读）─────

func (a *application) embyCustomQuery(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var body struct {
		CustomQueryString string `json:"CustomQueryString"`
		ReplaceUserID     bool   `json:"ReplaceUserId"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return fail(http.StatusBadRequest, "请求体不是有效 JSON")
	}
	cols, results, message := a.store.RunCustomQuery(body.CustomQueryString)
	if body.ReplaceUserID {
		for i, col := range cols {
			if col == "UserId" {
				cols[i] = "UserName"
				names, _ := a.store.userNameMap()
				for _, row := range results {
					if i < len(row) {
						if id, ok := row[i].(string); ok {
							row[i] = a.userNameFor(names, id)
						}
					}
				}
			}
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{"colums": cols, "results": results, "message": message})
}

// RunCustomQuery 执行管理员提交的只读 SQL（与 Emby 插件的“查询”标签一致）。
func (s *Store) RunCustomQuery(query string) ([]string, [][]any, string) {
	text := strings.TrimSpace(query)
	if text == "" {
		return []string{}, [][]any{}, "Query is empty"
	}
	upper := strings.ToUpper(text)
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") && !strings.HasPrefix(upper, "EXPLAIN") {
		return []string{}, [][]any{}, "Only read-only SELECT queries are allowed"
	}
	if strings.Contains(strings.TrimRight(text, "; "), ";") {
		return []string{}, [][]any{}, "Only one statement is allowed"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, text)
	if err != nil {
		return []string{}, [][]any{}, "Error Running Query: " + err.Error()
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return []string{}, [][]any{}, "Error Running Query: " + err.Error()
	}
	results := [][]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return cols, results, "Error Running Query: " + err.Error()
		}
		// 与 Emby 插件一致：自定义查询的所有单元格都以字符串返回。
		for i, v := range values {
			switch v := v.(type) {
			case []byte:
				values[i] = string(v)
			case nil:
				values[i] = ""
			case time.Time:
				values[i] = v.Format(dateLayout)
			default:
				values[i] = fmt.Sprint(v)
			}
		}
		results = append(results, values)
	}
	if err := rows.Err(); err != nil {
		return cols, results, "Error Running Query: " + err.Error()
	}
	if len(cols) == 0 && len(results) == 0 {
		return cols, results, "Query executed, no data returned."
	}
	return cols, results, ""
}
