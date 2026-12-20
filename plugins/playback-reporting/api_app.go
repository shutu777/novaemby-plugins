package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

// 本文件是重做后的页面使用的聚合接口（/playback-reporting/api/*）。
// 它不改变 Emby 兼容层的口径：播放次数 = 行数，播放时长 = PlayDuration - PauseDuration。

func (a *application) bootstrap(h *sdk.Host, r *sdk.Request) *sdk.Response {
	users, err := a.store.Users()
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	types, _ := a.store.TypeFilterList()
	backups, _ := a.store.Backups(a.backupDir)
	rows, userCount, _ := a.store.Counts()
	cfg := a.cfg()
	return sdk.JSON(http.StatusOK, map[string]any{
		"version":     a.version,
		"server":      a.server,
		"timeZone":    a.clk.zone.String(),
		"now":         a.clk.now().Format(dateLayout),
		"counts":      map[string]int64{"rows": rows, "users": userCount},
		"users":       users,
		"types":       types,
		"backups":     backups,
		"sessions":    a.engine.sessions(),
		"events":      a.engine.events.Load(),
		"unsupported": a.engine.unsupported.Load(),
		"config": map[string]any{
			"recordMovies":      cfgBool(cfg, "recordMovies", true),
			"recordEpisodes":    cfgBool(cfg, "recordEpisodes", true),
			"recordOther":       cfgBool(cfg, "recordOther", true),
			"retentionDays":     cfgInt(cfg, "retentionDays", 365),
			"maxRows":           cfgInt(cfg, "maxRows", defaultLimit),
			"ignoreShorterThan": cfgInt(cfg, "ignoreShorterThan", 0),
		},
		"capabilities": map[string]bool{"customQuery": true, "backup": true, "import": true, "export": true},
	})
}

// userIDsAPI 给管理员看的用户 ID 对照：插件库里的账号主键 vs 宿主对外 ID。
// 两边不一致时，外部脚本用宿主 ID 查 /user_usage_stats/* 会查不到数据，
// 在插件设置里填管理员 API 密钥后插件会自动映射（见 resolve.go）。
func (a *application) userIDsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	report := a.userIDReport(h)
	if aliases, err := a.store.Aliases(); err == nil {
		report["aliases"] = aliases
	}
	return sdk.JSON(http.StatusOK, report)
}

func (a *application) overviewAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	userID := a.resolveUserID(h, r.Query.Get("user"))
	data, err := a.store.Overview(days, end, userID, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	names, _ := a.store.userNameMap()
	for i := range data.Recent {
		data.Recent[i].UserName = a.userNameFor(names, data.Recent[i].UserID)
	}
	from, to, days := a.store.window(days, end)
	peakDay, peakSeconds := "", int64(0)
	for _, b := range data.Daily {
		if b.Seconds > peakSeconds {
			peakDay, peakSeconds = b.Date, b.Seconds
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"range": map[string]any{
			"days": days, "from": from.Format(dayLayout), "to": to.Format(dayLayout),
			"endDate": a.clk.day(end),
		},
		"totals":   data.Totals,
		"daily":    data.Daily,
		"types":    data.Types,
		"clients":  data.Clients,
		"devices":  data.Devices,
		"users":    data.Users,
		"items":    data.Items,
		"recent":   data.Recent,
		"sessions": a.engine.sessions(),
		"peak":     map[string]any{"date": peakDay, "seconds": peakSeconds},
		"timeZone": a.clk.zone.String(),
	})
}

func (a *application) activityAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	f := activityFilter{
		UserID:   a.resolveUserID(h, r.Query.Get("user")),
		ItemType: r.Query.Get("type"),
		Search:   strings.TrimSpace(r.Query.Get("q")),
		Page:     atoiDefault(r.Query.Get("page"), 1),
		Size:     atoiDefault(r.Query.Get("size"), 25),
		Sort:     first(r.Query.Get("sort"), "date_desc"),
		// 明细不受 ignoreShorterThan 影响，与 README 的口径一致。
	}
	if f.Size <= 0 || f.Size > 200 {
		f.Size = 25
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	if from := r.Query.Get("from"); from != "" {
		t, err := time.ParseInLocation(dayLayout, from, a.clk.zone)
		if err != nil {
			return fail(http.StatusBadRequest, "from 格式应为 yyyy-MM-dd")
		}
		f.From = t
	}
	if to := r.Query.Get("to"); to != "" {
		t, err := time.ParseInLocation(dayLayout, to, a.clk.zone)
		if err != nil {
			return fail(http.StatusBadRequest, "to 格式应为 yyyy-MM-dd")
		}
		f.To = t.AddDate(0, 0, 1).Add(-time.Second)
	}
	rows, total, err := a.store.Activities(f)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	names, _ := a.store.userNameMap()
	for i := range rows {
		rows[i].UserName = a.userNameFor(names, rows[i].UserID)
	}
	a.store.fillPosters(rows)
	plays, seconds, err := a.store.Summary(f)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	pages := 1
	if total > 0 {
		pages = int((total + int64(f.Size) - 1) / int64(f.Size))
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"rows": rows, "total": total, "page": min(f.Page, pages), "pages": pages,
		"summary":  map[string]any{"plays": plays, "seconds": seconds},
		"timeZone": a.clk.zone.String(),
	})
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

func (a *application) usersAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	report, err := a.store.UserReport(days, end)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	directory, err := a.store.Users()
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	type userRow struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Plays     int64  `json:"plays"`
		Seconds   int64  `json:"seconds"`
		LastAt    string `json:"lastAt"`
		LastSeen  string `json:"lastSeen"`
		Excluded  bool   `json:"excluded"`
		Deleted   bool   `json:"deleted"`
		TopItem   string `json:"topItem"`
		Client    string `json:"client"`
		TopPoster string `json:"topPosterId,omitempty"`
	}
	stats := map[string]userReportRow{}
	for _, row := range report {
		stats[row.UserID] = row
	}
	out := make([]userRow, 0, len(directory))
	seen := map[string]bool{}
	for _, u := range directory {
		row := userRow{ID: u.ID, Name: displayName(u.ID, u.Name), Excluded: u.Excluded, Deleted: u.Deleted}
		if st, ok := stats[u.ID]; ok {
			row.Plays, row.Seconds, row.LastAt = st.TotalCount, st.TotalTime, st.LatestDate
			row.LastSeen, row.TopItem, row.Client = st.LastSeen, st.ItemName, st.ClientName
			series, _ := a.store.SeriesMap([]string{st.ItemID})
			row.TopPoster = a.store.posterID(series, st.ItemID, st.ItemType)
		}
		out = append(out, row)
		seen[u.ID] = true
	}
	for id, st := range stats {
		if seen[id] {
			continue
		}
		out = append(out, userRow{ID: id, Name: displayName(id, ""), Plays: st.TotalCount, Seconds: st.TotalTime,
			LastAt: st.LatestDate, LastSeen: st.LastSeen, TopItem: st.ItemName, Client: st.ClientName})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seconds != out[j].Seconds {
			return out[i].Seconds > out[j].Seconds
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return sdk.JSON(http.StatusOK, map[string]any{"users": out, "timeZone": a.clk.zone.String()})
}

func (a *application) userAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	id := param(r, "id")
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	if id == "" {
		return fail(http.StatusBadRequest, "缺少用户 ID")
	}
	id = a.resolveUserID(h, id)
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	data, err := a.store.Overview(days, end, id, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	hourly, err := a.store.HourlyUsage(id, days, end, nil, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	items, err := a.store.AggregateItems(days, end, id, "", "", 30, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	clients, err := a.store.Breakdown("ClientName", id, days, end, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	devices, err := a.store.Breakdown("DeviceName", id, days, end, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	sortRanking(clients, "time")
	sortRanking(devices, "time")
	from, to, days := a.store.window(days, end)
	return sdk.JSON(http.StatusOK, map[string]any{
		"user":     map[string]any{"id": id, "name": a.userName(id)},
		"range":    map[string]any{"days": days, "from": from.Format(dayLayout), "to": to.Format(dayLayout)},
		"totals":   data.Totals,
		"daily":    data.Daily,
		"items":    items,
		"clients":  clients,
		"devices":  devices,
		"hourly":   hourly,
		"recent":   data.Recent,
		"timeZone": a.clk.zone.String(),
	})
}

func (a *application) itemsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	kind := r.Query.Get("type")
	search := strings.TrimSpace(r.Query.Get("q"))
	userID := a.resolveUserID(h, r.Query.Get("user"))
	rows, err := a.store.AggregateItems(days, end, userID, kind, search, 500, a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	a.store.fillItemAggregates(rows)
	series := map[string]*seriesAggregate{}
	for _, row := range rows {
		if row.ItemType != "Episode" {
			continue
		}
		name := seriesName(row.ItemName)
		if name == "" {
			name = row.ItemName
		}
		agg := series[name]
		if agg == nil {
			agg = &seriesAggregate{Name: name}
			series[name] = agg
		}
		agg.Plays += row.Plays
		agg.Seconds += row.Seconds
		agg.Episodes++
		if agg.PosterID == "" {
			agg.PosterID = row.PosterID
		}
		if row.LastAt > agg.LastAt {
			agg.LastAt = row.LastAt
		}
	}
	groups := make([]seriesAggregate, 0, len(series))
	for _, agg := range series {
		groups = append(groups, *agg)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Seconds != groups[j].Seconds {
			return groups[i].Seconds > groups[j].Seconds
		}
		return groups[i].Plays > groups[j].Plays
	})
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Plays != rows[j].Plays {
			return rows[i].Plays > rows[j].Plays
		}
		return rows[i].Seconds > rows[j].Seconds
	})
	return sdk.JSON(http.StatusOK, map[string]any{
		"rows": rows, "series": groups, "timeZone": a.clk.zone.String(),
		"range": map[string]any{"days": days, "endDate": a.clk.day(end)},
	})
}

// seriesName 从 Emby 风格的 "剧名 - s01e02 - 集名" 中提取剧名。
func seriesName(itemName string) string {
	if idx := strings.Index(itemName, " - s"); idx > 0 {
		return itemName[:idx]
	}
	return ""
}

func (a *application) hourlyAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	userID := a.resolveUserID(h, r.Query.Get("user"))
	grid, err := a.store.HourlyUsage(userID, days, end, splitList(r.Query.Get("filter")), a.minSeconds())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	full := map[string]int64{}
	for d := 0; d < 7; d++ {
		for hh := 0; hh < 24; hh++ {
			key := fmt.Sprintf("%d-%02d", d, hh)
			full[key] = grid[key]
		}
	}
	bestKey, best := "", int64(0)
	for key, v := range full {
		if v > best {
			bestKey, best = key, v
		}
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"grid": full, "peak": map[string]any{"key": bestKey, "seconds": best},
		"timeZone": a.clk.zone.String(),
	})
}

func (a *application) breakdownAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	end, err := a.endDate(r.Query)
	if err != nil {
		return badRequest(err)
	}
	days := queryDays(r.Query, 30)
	kind := first(r.Query.Get("type"), "ItemType")
	userID := a.resolveUserID(h, r.Query.Get("user"))
	rows, err := a.store.Breakdown(kind, userID, days, end, a.minSeconds())
	if err != nil {
		return badRequest(err)
	}
	sortRanking(rows, "time")
	return sdk.JSON(http.StatusOK, map[string]any{"rows": rows, "type": kind})
}

func (a *application) sessionsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return sdk.JSON(http.StatusOK, map[string]any{"sessions": a.engine.sessions()})
}

func (a *application) backupsAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	list, err := a.store.Backups(a.backupDir)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, map[string]any{"backups": list})
}

func (a *application) backupAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	name, err := a.store.SaveBackup(a.backupDir, a.clk.now())
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, map[string]any{"file": name})
}

func (a *application) exportAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	data, err := a.store.ExportTSV()
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	resp := sdk.Bytes(http.StatusOK, "text/tab-separated-values; charset=utf-8", []byte(data))
	resp.Header.Set("Content-Disposition", `attachment; filename="playback_reporting_`+a.clk.now().Format("20060102_150405")+`.tsv"`)
	return resp
}

func (a *application) importAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var body struct {
		TSV  string `json:"tsv"`
		File string `json:"file"`
	}
	payload := string(r.Body)
	if json.Unmarshal(r.Body, &body) == nil && (body.TSV != "" || body.File != "") {
		payload = body.TSV
	}
	if len(payload) == 0 {
		return fail(http.StatusBadRequest, "导入内容为空")
	}
	if len(payload) > maxBackup {
		return fail(http.StatusRequestEntityTooLarge, "导入内容超过 8 MiB")
	}
	count, err := a.store.ImportTSV(payload)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, map[string]any{"imported": count})
}

func (a *application) clearAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var body struct {
		UserID  string `json:"userId"`
		Before  string `json:"before"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return fail(http.StatusBadRequest, "请求体不是有效 JSON")
	}
	if !body.Confirm {
		return fail(http.StatusBadRequest, "清空记录需要明确确认")
	}
	var before time.Time
	if body.Before != "" {
		t, err := time.ParseInLocation(dayLayout, body.Before, a.clk.zone)
		if err != nil {
			return fail(http.StatusBadRequest, "before 格式应为 yyyy-MM-dd")
		}
		before = t
	}
	userID := a.resolveUserID(h, body.UserID)
	removed, err := a.store.Clear(userID, before)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (a *application) deleteAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	raw := param(r, "rowId", "rowid", "id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return fail(http.StatusBadRequest, "记录 ID 不合法")
	}
	ok, err := a.store.DeleteActivity(id)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	if !ok {
		return fail(http.StatusNotFound, "记录已不存在")
	}
	return sdk.JSON(http.StatusOK, map[string]any{"deleted": true})
}

func (a *application) excludeAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return a.setExcluded(h, r, true)
}

func (a *application) includeAPI(h *sdk.Host, r *sdk.Request) *sdk.Response {
	return a.setExcluded(h, r, false)
}

func (a *application) setExcluded(h *sdk.Host, r *sdk.Request, excluded bool) *sdk.Response {
	id := param(r, "id")
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	if id == "" {
		return fail(http.StatusBadRequest, "缺少用户 ID")
	}
	id = a.resolveUserID(h, id)
	if err := a.store.SetExcluded(id, excluded); err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	return sdk.JSON(http.StatusOK, map[string]any{"excluded": excluded})
}
