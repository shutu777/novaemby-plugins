package main

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// 本文件是 Emby「Playback Reporting」统计 SQL 的 Go 移植。
// 所有统计都以「一条记录 = 一次播放」计数，时长取 PlayDuration - PauseDuration。

func (s *Store) userNameMap() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT UserId, UserName FROM Users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func (s *Store) nameFor(names map[string]string, id string) string {
	if name := names[id]; strings.TrimSpace(name) != "" {
		return name
	}
	return displayName(id, "")
}

func (s *Store) dayStart(t time.Time) time.Time {
	t = t.In(s.zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, s.zone)
}

// window 计算报表窗口：包含 end 当天在内共 days 天。
func (s *Store) window(days int, end time.Time) (time.Time, time.Time, int) {
	if days <= 0 {
		days = 1
	}
	if days > 3660 {
		days = 3660
	}
	if end.IsZero() {
		end = time.Now()
	}
	toDay := s.dayStart(end)
	from := toDay.AddDate(0, 0, -(days - 1))
	to := toDay.AddDate(0, 0, 1).Add(-time.Second)
	return from, to, days
}

func (s *Store) typeClause(types []string) (string, []any) {
	var clean []string
	for _, t := range types {
		if t = strings.TrimSpace(t); t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return "", nil
	}
	return " AND a.ItemType IN (" + placeholders(len(clean)) + ")", anySlice(clean)
}

func placeholders(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ",")
}

func anySlice(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func (s *Store) minClause(minSec int64) (string, []any) {
	if minSec <= 0 {
		return "", nil
	}
	return " AND (a.PlayDuration - a.PauseDuration) > ?", []any{minSec}
}

// ───── PlayActivity：每用户每日播放次数 / 时长 ─────

func (s *Store) UsageForDays(days int, end time.Time, types []string, dataType string, minSec int64) (map[string]map[string]int64, int, error) {
	from, to, days := s.window(days, end)
	agg := "COUNT(1)"
	if dataType != "count" {
		agg = "SUM(a.PlayDuration - a.PauseDuration)"
	}
	typeWhere, typeArgs := s.typeClause(types)
	minWhere, minArgs := s.minClause(minSec)

	sqlText := `SELECT COALESCE(NULLIF(a.UserId,''), 'unknown') AS uid,
		strftime('%Y-%m-%d', a.DateCreated) AS day, ` + agg + `
		FROM PlaybackActivity a
		WHERE a.DateCreated >= ? AND a.DateCreated <= ?
		AND a.UserId NOT IN (SELECT UserId FROM UserList)` + typeWhere + minWhere + `
		GROUP BY uid, day ORDER BY uid, day`

	args := []any{s.stamp(from), s.stamp(to)}
	args = append(args, typeArgs...)
	args = append(args, minArgs...)

	rows, err := s.db.Query(sqlText, args...)
	if err != nil {
		return nil, days, err
	}
	defer rows.Close()
	out := map[string]map[string]int64{}
	for rows.Next() {
		var uid, day string
		var value sql.NullInt64
		if err := rows.Scan(&uid, &day, &value); err != nil {
			return nil, days, err
		}
		if out[uid] == nil {
			out[uid] = map[string]int64{}
		}
		out[uid][day] = value.Int64
	}
	return out, days, rows.Err()
}

// UsageForUser 返回某用户某天的播放明细（Emby 的 {UserID}/{Date}/GetItems）。
func (s *Store) UsageForUser(date string, userID string, types []string, minSec int64) ([]Activity, error) {
	day, err := time.ParseInLocation(dayLayout, date, s.zone)
	if err != nil {
		return nil, fmt.Errorf("日期格式应为 yyyy-MM-dd")
	}
	typeWhere, typeArgs := s.typeClause(types)
	minWhere, minArgs := s.minClause(minSec)
	args := []any{s.stamp(day), s.stamp(day.AddDate(0, 0, 1).Add(-time.Second)), userID}
	args = append(args, typeArgs...)
	args = append(args, minArgs...)
	rows, err := s.db.Query(`SELECT `+activityColumns+` FROM PlaybackActivity a
		WHERE a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId = ?`+typeWhere+minWhere+`
		ORDER BY a.DateCreated ASC, a.rowid ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		a, err := s.scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ───── 7×24 热力图 ─────

func (s *Store) HourlyUsage(userID string, days int, end time.Time, types []string, minSec int64) (map[string]int64, error) {
	from, to, _ := s.window(days, end)
	typeWhere, typeArgs := s.typeClause(types)
	minWhere, minArgs := s.minClause(minSec)
	where := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)` + typeWhere + minWhere
	args := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		where += " AND a.UserId = ?"
		args = append(args, userID)
	}
	args = append(args, typeArgs...)
	args = append(args, minArgs...)

	rows, err := s.db.Query(`SELECT a.DateCreated, (a.PlayDuration - a.PauseDuration) AS duration
		FROM PlaybackActivity a WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	report := map[string]int64{}
	for rows.Next() {
		var created string
		var duration sql.NullInt64
		if err := rows.Scan(&created, &duration); err != nil {
			return nil, err
		}
		t, err := parseStamp(created, s.zone)
		if err != nil {
			continue
		}
		t = t.In(s.zone)
		left := int64(3600 - (t.Minute()*60 + t.Second()))
		remaining := duration.Int64
		for remaining > 0 {
			key := fmt.Sprintf("%d-%02d", int(t.Weekday()), t.Hour())
			if remaining > left {
				report[key] += left
			} else {
				report[key] += remaining
			}
			remaining -= left
			left = 3600
			t = t.Add(time.Hour)
		}
	}
	return report, rows.Err()
}

// ───── Breakdown / Movies / TV ─────

var breakdownColumns = map[string]string{
	"UserId":         "a.UserId",
	"ItemType":       "a.ItemType",
	"PlaybackMethod": "a.PlaybackMethod",
	"ClientName":     "a.ClientName",
	"DeviceName":     "a.DeviceName",
}

func (s *Store) Breakdown(kind string, userID string, days int, end time.Time, minSec int64) ([]ranking, error) {
	col, ok := breakdownColumns[kind]
	if !ok {
		return nil, fmt.Errorf("不支持的统计维度 %q", kind)
	}
	from, to, _ := s.window(days, end)
	minWhere, minArgs := s.minClause(minSec)
	where := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)` + minWhere
	args := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		where += " AND a.UserId = ?"
		args = append(args, userID)
	}
	args = append(args, minArgs...)
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(`+col+`,''),'unknown') AS label,
		COUNT(1) AS count, COALESCE(SUM(a.PlayDuration - a.PauseDuration),0) AS time
		FROM PlaybackActivity a WHERE `+where+` GROUP BY label`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ranking{}
	for rows.Next() {
		var r ranking
		if err := rows.Scan(&r.Label, &r.Count, &r.Time); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if kind == "UserId" {
		names, err := s.userNameMap()
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].Label = s.nameFor(names, out[i].Label)
		}
	}
	return out, rows.Err()
}

func (s *Store) TitleReport(itemType string, userID string, days int, end time.Time, minSec int64) ([]ranking, error) {
	from, to, _ := s.window(days, end)
	minWhere, minArgs := s.minClause(minSec)
	where := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)
		AND a.ItemType = ?` + minWhere
	args := []any{s.stamp(from), s.stamp(to), itemType}
	if userID != "" {
		where += " AND a.UserId = ?"
		args = append(args, userID)
	}
	args = append(args, minArgs...)

	label := "a.ItemName"
	if itemType == "Episode" {
		// 与 Emby 插件一致：ItemName 为 "剧名 - s01e02 - 集名"，取第一个 " - " 之前作为剧名。
		label = "CASE WHEN instr(a.ItemName, ' - ') > 0 THEN substr(a.ItemName, 1, instr(a.ItemName, ' - ') - 1) ELSE a.ItemName END"
	}
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(`+label+`,''),'unknown') AS label,
		COUNT(1) AS count, COALESCE(SUM(a.PlayDuration - a.PauseDuration),0) AS time
		FROM PlaybackActivity a WHERE `+where+` GROUP BY label`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ranking{}
	for rows.Next() {
		var r ranking
		if err := rows.Scan(&r.Label, &r.Count, &r.Time); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ───── 用户报表（user_activity）─────

type userReportRow struct {
	LatestDate string `json:"latest_date"`
	UserID     string `json:"user_id"`
	TotalCount int64  `json:"total_count"`
	TotalTime  int64  `json:"total_time"`
	ItemName   string `json:"item_name"`
	ClientName string `json:"client_name"`
	ItemID     string `json:"item_id"`
	ItemType   string `json:"-"`
	UserName   string `json:"user_name"`
	HasImage   bool   `json:"has_image"`
	LastSeen   string `json:"last_seen"`
	TotalPlay  string `json:"total_play_time"`
}

func (s *Store) UserReport(days int, end time.Time) ([]userReportRow, error) {
	from, to, _ := s.window(days, end)
	names, err := s.userNameMap()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT a.DateCreated, a.UserId, agg.play_count, agg.total_time,
		COALESCE(a.ItemName,''), COALESCE(a.ClientName,''), COALESCE(a.ItemId,''), COALESCE(a.ItemType,'')
		FROM PlaybackActivity a
		JOIN (
			SELECT UserId, MAX(DateCreated) AS latest, COUNT(1) AS play_count,
				SUM(PlayDuration - PauseDuration) AS total_time
			FROM PlaybackActivity
			WHERE DateCreated >= ? AND DateCreated <= ?
			AND UserId NOT IN (SELECT UserId FROM UserList)
			GROUP BY UserId
		) agg ON agg.UserId = a.UserId AND agg.latest = a.DateCreated
		WHERE a.UserId NOT IN (SELECT UserId FROM UserList)
		GROUP BY a.UserId
		ORDER BY a.DateCreated DESC`, s.stamp(from), s.stamp(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.zone0()
	out := []userReportRow{}
	for rows.Next() {
		var r userReportRow
		var created string
		if err := rows.Scan(&created, &r.UserID, &r.TotalCount, &r.TotalTime, &r.ItemName, &r.ClientName, &r.ItemID, &r.ItemType); err != nil {
			return nil, err
		}
		r.LatestDate = created
		r.UserName = s.nameFor(names, r.UserID)
		if t, err := parseStamp(created, s.zone); err == nil {
			r.LastSeen = ago(now.Sub(t))
		}
		r.TotalPlay = humanDuration(r.TotalTime)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) zone0() time.Time {
	return time.Now().In(s.zone)
}

// 与 Emby 插件的 "1h 20m" 风格一致。
func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	var b strings.Builder
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	minutes := int(d.Minutes()) % 60
	if days > 365 {
		fmt.Fprintf(&b, "%dy ", days/365)
		days %= 365
	}
	if days > 7 {
		fmt.Fprintf(&b, "%dw ", days/7)
		days %= 7
	}
	if days > 0 {
		fmt.Fprintf(&b, "%dd ", days)
	}
	if hours > 0 {
		fmt.Fprintf(&b, "%dh ", hours)
	}
	if minutes > 0 {
		fmt.Fprintf(&b, "%dm ", minutes)
	}
	return strings.TrimSpace(b.String())
}

func humanDuration(seconds int64) string {
	if seconds < 60 {
		return "< 1m"
	}
	return ago(time.Duration(seconds) * time.Second)
}

// ───── 播放清单（UserPlaylist）─────

type playlistRow struct {
	Date         string `json:"date"`
	Time         string `json:"time"`
	UserID       string `json:"user_id"`
	ItemName     string `json:"item_name"`
	ItemID       string `json:"item_id"`
	ItemType     string `json:"item_type"`
	Duration     int64  `json:"duration"`
	RemoteAddr   string `json:"remote_address"`
	UserName     string `json:"user_name"`
	UserHasImage bool   `json:"user_has_image"`
	RowID        int64  `json:"row_id"`
}

func (s *Store) UserPlaylist(days int, end time.Time, userID, filterName string, aggregate bool, minSec int64) ([]playlistRow, error) {
	from, to, _ := s.window(days, end)
	where := `a.DateCreated >= ? AND a.DateCreated <= ?`
	args := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		where += " AND a.UserId = ?"
		args = append(args, userID)
	}
	if strings.TrimSpace(filterName) != "" {
		like := strings.ReplaceAll(strings.TrimSpace(filterName), "*", "%")
		where += " AND a.ItemName LIKE ?"
		args = append(args, like)
	}
	minWhere, minArgs := s.minClause(minSec)
	where += minWhere
	args = append(args, minArgs...)

	query := `SELECT strftime('%Y-%m-%d', a.DateCreated) AS d, MIN(strftime('%H:%M:%S', a.DateCreated)) AS t,
		COALESCE(a.UserId,''), COALESCE(a.ItemName,''), COALESCE(a.ItemId,''), COALESCE(a.ItemType,''),
		SUM(a.PlayDuration - a.PauseDuration) AS dur, COALESCE(MAX(a.RemoteAddress),''), MIN(a.rowid)
		FROM PlaybackActivity a WHERE ` + where
	if aggregate {
		query += ` GROUP BY d, a.UserId, a.ItemName, a.ItemId, a.ItemType ORDER BY d DESC, t DESC`
	} else {
		query = `SELECT strftime('%Y-%m-%d', a.DateCreated) AS d, strftime('%H:%M:%S', a.DateCreated) AS t,
			COALESCE(a.UserId,''), COALESCE(a.ItemName,''), COALESCE(a.ItemId,''), COALESCE(a.ItemType,''),
			(a.PlayDuration - a.PauseDuration) AS dur, COALESCE(a.RemoteAddress,''), a.rowid
			FROM PlaybackActivity a WHERE ` + where + ` ORDER BY d DESC, t DESC`
	}
	names, err := s.userNameMap()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []playlistRow{}
	for rows.Next() {
		var r playlistRow
		if err := rows.Scan(&r.Date, &r.Time, &r.UserID, &r.ItemName, &r.ItemID, &r.ItemType, &r.Duration, &r.RemoteAddr, &r.RowID); err != nil {
			return nil, err
		}
		r.UserName = s.nameFor(names, r.UserID)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ───── 类型清单 ─────

func (s *Store) TypeFilterList() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT ItemType FROM PlaybackActivity WHERE ItemType IS NOT NULL AND ItemType <> '' ORDER BY ItemType`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ───── UI 总览聚合 ─────

type overviewTotals struct {
	Plays       int64 `json:"plays"`
	Seconds     int64 `json:"seconds"`
	Users       int64 `json:"users"`
	Items       int64 `json:"items"`
	Avg         int64 `json:"avgSeconds"`
	PrevPlays   int64 `json:"prevPlays"`
	PrevSeconds int64 `json:"prevSeconds"`
}

type overviewUser struct {
	UserID   string `json:"userId"`
	UserName string `json:"userName"`
	Plays    int64  `json:"plays"`
	Seconds  int64  `json:"seconds"`
	LastAt   string `json:"lastAt"`
}

type overviewItem struct {
	ItemID   string `json:"itemId"`
	ItemName string `json:"itemName"`
	ItemType string `json:"itemType"`
	Plays    int64  `json:"plays"`
	Seconds  int64  `json:"seconds"`
	LastAt   string `json:"lastAt"`
	PosterID string `json:"posterId,omitempty"`
}

type overview struct {
	Totals  overviewTotals `json:"totals"`
	Daily   []bucket       `json:"daily"`
	Types   []ranking      `json:"types"`
	Clients []ranking      `json:"clients"`
	Devices []ranking      `json:"devices"`
	Users   []overviewUser `json:"users"`
	Items   []overviewItem `json:"items"`
	Recent  []Activity     `json:"recent"`
}

func (s *Store) Overview(days int, end time.Time, userID string, minSec int64) (overview, error) {
	from, to, days := s.window(days, end)
	var out overview
	prevFrom := from.AddDate(0, 0, -days)
	prevTo := from.Add(-time.Second)
	names, err := s.userNameMap()
	if err != nil {
		return out, err
	}

	minWhere, minArgs := s.minClause(minSec)
	base := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)` + minWhere
	baseArgs := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		base += " AND a.UserId = ?"
		baseArgs = append(baseArgs, userID)
	}
	baseArgs = append(baseArgs, minArgs...)

	if err := s.db.QueryRow(`SELECT COUNT(1), COALESCE(SUM(a.PlayDuration - a.PauseDuration),0),
		COUNT(DISTINCT a.UserId), COUNT(DISTINCT a.ItemId) FROM PlaybackActivity a WHERE `+base, baseArgs...).
		Scan(&out.Totals.Plays, &out.Totals.Seconds, &out.Totals.Users, &out.Totals.Items); err != nil {
		return out, err
	}
	if out.Totals.Plays > 0 {
		out.Totals.Avg = out.Totals.Seconds / out.Totals.Plays
	}
	prevWhere := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)
		AND (a.PlayDuration - a.PauseDuration) > 0`
	prevArgs := []any{s.stamp(prevFrom), s.stamp(prevTo)}
	if userID != "" {
		prevWhere += " AND a.UserId = ?"
		prevArgs = append(prevArgs, userID)
	}
	if err := s.db.QueryRow(`SELECT COUNT(1), COALESCE(SUM(a.PlayDuration - a.PauseDuration),0)
		FROM PlaybackActivity a WHERE `+prevWhere, prevArgs...).
		Scan(&out.Totals.PrevPlays, &out.Totals.PrevSeconds); err != nil {
		return out, err
	}

	// 每日序列
	out.Daily = make([]bucket, days)
	index := map[string]int{}
	startDay := s.dayStart(from)
	for i := range out.Daily {
		date := startDay.AddDate(0, 0, i).Format(dayLayout)
		index[date] = i
		out.Daily[i].Date = date
	}
	rows, err := s.db.Query(`SELECT strftime('%Y-%m-%d', a.DateCreated) AS day, COUNT(1),
		COALESCE(SUM(a.PlayDuration - a.PauseDuration),0) FROM PlaybackActivity a WHERE `+base+` GROUP BY day`, baseArgs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var day string
		var plays, secs int64
		if err := rows.Scan(&day, &plays, &secs); err != nil {
			rows.Close()
			return out, err
		}
		if i, ok := index[day]; ok {
			out.Daily[i].Plays, out.Daily[i].Seconds = plays, secs
		}
	}
	rows.Close()

	out.Types, err = s.groupBy("a.ItemType", base, baseArgs, 20)
	if err != nil {
		return out, err
	}
	out.Clients, err = s.groupBy("a.ClientName", base, baseArgs, 6)
	if err != nil {
		return out, err
	}
	out.Devices, err = s.groupBy("a.DeviceName", base, baseArgs, 6)
	if err != nil {
		return out, err
	}

	// 用户排行
	rows, err = s.db.Query(`SELECT COALESCE(NULLIF(a.UserId,''),'unknown'), COUNT(1),
		COALESCE(SUM(a.PlayDuration - a.PauseDuration),0), MAX(a.DateCreated)
		FROM PlaybackActivity a WHERE `+base+` GROUP BY a.UserId ORDER BY 3 DESC LIMIT 12`, baseArgs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var u overviewUser
		if err := rows.Scan(&u.UserID, &u.Plays, &u.Seconds, &u.LastAt); err != nil {
			rows.Close()
			return out, err
		}
		u.UserName = s.nameFor(names, u.UserID)
		out.Users = append(out.Users, u)
	}
	rows.Close()

	// 内容排行
	rows, err = s.db.Query(`SELECT COALESCE(a.ItemId,''), COALESCE(a.ItemName,''), COALESCE(a.ItemType,''),
		COUNT(1), COALESCE(SUM(a.PlayDuration - a.PauseDuration),0), MAX(a.DateCreated)
		FROM PlaybackActivity a WHERE `+base+`
		GROUP BY a.ItemId, a.ItemName ORDER BY 4 DESC, 5 DESC LIMIT 12`, baseArgs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var it overviewItem
		if err := rows.Scan(&it.ItemID, &it.ItemName, &it.ItemType, &it.Plays, &it.Seconds, &it.LastAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Items = append(out.Items, it)
	}
	rows.Close()

	// 最近播放
	recentWhere := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)`
	recentArgs := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		recentWhere += " AND a.UserId = ?"
		recentArgs = append(recentArgs, userID)
	}
	rows, err = s.db.Query(`SELECT `+activityColumns+` FROM PlaybackActivity a WHERE `+recentWhere+`
		ORDER BY a.DateCreated DESC, a.rowid DESC LIMIT 10`, recentArgs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		a, err := s.scanActivity(rows)
		if err != nil {
			rows.Close()
			return out, err
		}
		out.Recent = append(out.Recent, a)
	}
	rows.Close()
	for i := range out.Recent {
		out.Recent[i].UserName = s.nameFor(names, out.Recent[i].UserID)
	}
	s.fillPosters(out.Recent)
	s.fillItemPosters(out.Items)
	return out, rows.Err()
}

func (s *Store) groupBy(column, base string, baseArgs []any, limit int) ([]ranking, error) {
	args := append(append([]any{}, baseArgs...), limit)
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(`+column+`,''),'unknown') AS label,
		COUNT(1), COALESCE(SUM(a.PlayDuration - a.PauseDuration),0)
		FROM PlaybackActivity a WHERE `+base+` GROUP BY label ORDER BY 2 DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ranking{}
	for rows.Next() {
		var r ranking
		if err := rows.Scan(&r.Label, &r.Count, &r.Time); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Summary 是任意过滤条件下的合计，用于明细页表头。
func (s *Store) Summary(f activityFilter) (plays, seconds int64, err error) {
	where, args := s.whereClause(f, true)
	err = s.db.QueryRow(`SELECT COUNT(1), COALESCE(SUM(a.PlayDuration - a.PauseDuration),0) FROM PlaybackActivity a WHERE `+where, args...).
		Scan(&plays, &seconds)
	return plays, seconds, err
}

// ItemStats 返回某媒体按用户的播放次数（get_item_stats 的本地近似）。
func (s *Store) ItemStats(itemID string) ([]map[string]any, error) {
	names, _ := s.userNameMap()
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(a.UserId,''),'unknown'), COUNT(1),
		COALESCE(SUM(a.PlayDuration - a.PauseDuration),0), MAX(a.DateCreated)
		FROM PlaybackActivity a WHERE a.ItemId = ? GROUP BY a.UserId ORDER BY 2 DESC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var uid, last string
		var count, seconds int64
		if err := rows.Scan(&uid, &count, &seconds, &last); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"user_id": uid, "user_name": s.nameFor(names, uid),
			"play_count": count, "total_time": seconds, "last_played": last,
		})
	}
	return out, rows.Err()
}

// DistinctItems 供 get_items 使用。
func (s *Store) DistinctItems(filter, itemType string, limit int) ([]map[string]any, error) {
	where := "1=1"
	var args []any
	if filter != "" {
		where += " AND a.ItemName LIKE ?"
		args = append(args, "%"+filter+"%")
	}
	if itemType != "" {
		where += " AND a.ItemType = ?"
		args = append(args, itemType)
	}
	qargs := append(append([]any{}, args...), limit)
	rows, err := s.db.Query(`SELECT a.ItemId, a.ItemName, a.ItemType, COUNT(1)
		FROM PlaybackActivity a WHERE `+where+` GROUP BY a.ItemId, a.ItemName ORDER BY 2 COLLATE NOCASE LIMIT ?`, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, kind string
		var count int64
		if err := rows.Scan(&id, &name, &kind, &count); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "name": name, "item_type": kind, "plays": count})
	}
	return out, rows.Err()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ───── 内容聚合（新版页面）─────

type itemAggregate struct {
	ItemID   string `json:"itemId"`
	ItemName string `json:"itemName"`
	ItemType string `json:"itemType"`
	Plays    int64  `json:"plays"`
	Seconds  int64  `json:"seconds"`
	LastAt   string `json:"lastAt"`
	Users    int64  `json:"users"`
	PosterID string `json:"posterId,omitempty"`
}

type seriesAggregate struct {
	Name     string `json:"name"`
	Plays    int64  `json:"plays"`
	Seconds  int64  `json:"seconds"`
	Episodes int    `json:"episodes"`
	LastAt   string `json:"lastAt"`
	PosterID string `json:"posterId,omitempty"`
}

func (s *Store) AggregateItems(days int, end time.Time, userID, itemType, search string, limit int, minSec int64) ([]itemAggregate, error) {
	from, to, _ := s.window(days, end)
	base := `a.DateCreated >= ? AND a.DateCreated <= ? AND a.UserId NOT IN (SELECT UserId FROM UserList)`
	args := []any{s.stamp(from), s.stamp(to)}
	if userID != "" {
		base += " AND a.UserId = ?"
		args = append(args, userID)
	}
	if itemType != "" && itemType != "all" {
		base += " AND a.ItemType = ?"
		args = append(args, itemType)
	}
	if search != "" {
		base += " AND a.ItemName LIKE ?"
		args = append(args, "%"+search+"%")
	}
	minWhere, minArgs := s.minClause(minSec)
	base += minWhere
	args = append(args, minArgs...)
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT COALESCE(a.ItemId,''), COALESCE(a.ItemName,''), COALESCE(a.ItemType,''),
		COUNT(1) AS plays, COALESCE(SUM(a.PlayDuration - a.PauseDuration),0) AS seconds,
		COALESCE(MAX(a.DateCreated),'') AS last_at, COUNT(DISTINCT a.UserId) AS users
		FROM PlaybackActivity a WHERE `+base+`
		GROUP BY a.ItemId, a.ItemName ORDER BY plays DESC, seconds DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []itemAggregate{}
	for rows.Next() {
		var it itemAggregate
		if err := rows.Scan(&it.ItemID, &it.ItemName, &it.ItemType, &it.Plays, &it.Seconds, &it.LastAt, &it.Users); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ───── 海报条目 ─────

func (s *Store) posterID(series map[string]string, itemID, itemType string) string {
	if itemType == "Episode" {
		if sid := series[itemID]; sid != "" {
			return sid
		}
	}
	return itemID
}

func (s *Store) fillPosters(rows []Activity) {
	var ids []string
	for _, r := range rows {
		if r.ItemType == "Episode" {
			ids = append(ids, r.ItemID)
		}
	}
	series, err := s.SeriesMap(ids)
	if err != nil {
		return
	}
	for i := range rows {
		rows[i].PosterID = s.posterID(series, rows[i].ItemID, rows[i].ItemType)
	}
}

func (s *Store) fillItemPosters(rows []overviewItem) {
	var ids []string
	for _, r := range rows {
		if r.ItemType == "Episode" {
			ids = append(ids, r.ItemID)
		}
	}
	series, err := s.SeriesMap(ids)
	if err != nil {
		return
	}
	for i := range rows {
		rows[i].PosterID = s.posterID(series, rows[i].ItemID, rows[i].ItemType)
	}
}

func (s *Store) fillItemAggregates(rows []itemAggregate) {
	var ids []string
	for _, r := range rows {
		if r.ItemType == "Episode" {
			ids = append(ids, r.ItemID)
		}
	}
	series, err := s.SeriesMap(ids)
	if err != nil {
		return
	}
	for i := range rows {
		rows[i].PosterID = s.posterID(series, rows[i].ItemID, rows[i].ItemType)
	}
}
