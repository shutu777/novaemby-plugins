package main

import (
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) (*Store, *time.Location) {
	t.Helper()
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	store, err := OpenStore(filepath.Join(t.TempDir(), "playback_reporting.db"), zone)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store, zone
}

func addActivity(t *testing.T, s *Store, zone *time.Location, stamp string, user, item, itemType string, play, pause int64) {
	t.Helper()
	at, err := time.ParseInLocation(dateLayout, stamp, zone)
	if err != nil {
		t.Fatalf("parse %s: %v", stamp, err)
	}
	if _, err := s.InsertActivity(&Activity{
		Date: at, UserID: user, ItemID: "item-" + item, ItemType: itemType, ItemName: item,
		PlaybackMethod: "DirectPlay", ClientName: "Emby for Android", DeviceName: "Pixel",
		PlayDuration: play, PauseDuration: pause,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
}

func TestUsageCountsAndDurations(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "Movie One", "Movie", 3600, 600)
	addActivity(t, s, zone, "2026-11-02 23:30:00", "u1", "Show - s01e01 - Pilot", "Episode", 600, 0)
	addActivity(t, s, zone, "2026-11-03 01:00:00", "u2", "Show - s01e02 - Second", "Episode", 300, 100)

	end := time.Date(2026, 11, 3, 15, 0, 0, 0, zone)
	counts, days, err := s.UsageForDays(7, end, nil, "count", 0)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if days != 7 {
		t.Fatalf("days = %d, want 7", days)
	}
	if counts["u1"]["2026-11-01"] != 1 || counts["u1"]["2026-11-02"] != 1 {
		t.Fatalf("u1 counts = %#v", counts["u1"])
	}
	if counts["u2"]["2026-11-03"] != 1 {
		t.Fatalf("u2 counts = %#v", counts["u2"])
	}

	times, _, err := s.UsageForDays(7, end, nil, "time", 0)
	if err != nil {
		t.Fatalf("times: %v", err)
	}
	if times["u1"]["2026-11-01"] != 3000 {
		t.Fatalf("u1 net seconds = %d, want 3000", times["u1"]["2026-11-01"])
	}
	if times["u2"]["2026-11-03"] != 200 {
		t.Fatalf("u2 net seconds = %d, want 200", times["u2"]["2026-11-03"])
	}

	// 窗口外（8 天前）不应计入
	old := time.Date(2026, 11, 20, 0, 0, 0, 0, zone)
	late, _, err := s.UsageForDays(7, old, nil, "count", 0)
	if err != nil {
		t.Fatalf("late window: %v", err)
	}
	if len(late) != 0 {
		t.Fatalf("late window = %#v, want empty", late)
	}
}

func TestTypeFilterAndExcludedUsers(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "Movie One", "Movie", 1000, 0)
	addActivity(t, s, zone, "2026-11-01 12:00:00", "u1", "Show - s01e01 - Pilot", "Episode", 500, 0)
	addActivity(t, s, zone, "2026-11-02 09:00:00", "u2", "Movie Two", "Movie", 900, 100)

	end := time.Date(2026, 11, 3, 0, 0, 0, 0, zone)
	counts, _, err := s.UsageForDays(7, end, []string{"Movie"}, "count", 0)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if counts["u1"]["2026-11-01"] != 1 {
		t.Fatalf("movie filter = %#v", counts)
	}
	if _, ok := counts["u1"]["2026-11-01"]; !ok || len(counts["u1"]) != 1 {
		t.Fatalf("episode leaked into movie filter: %#v", counts["u1"])
	}

	if err := s.SetExcluded("u2", true); err != nil {
		t.Fatalf("exclude: %v", err)
	}
	counts, _, err = s.UsageForDays(7, end, nil, "count", 0)
	if err != nil {
		t.Fatalf("counts after exclude: %v", err)
	}
	if _, ok := counts["u2"]; ok {
		t.Fatalf("excluded user still counted: %#v", counts)
	}

	// 明细查询不受排除名单影响（与 Emby 插件的 UserPlaylist 一致）
	rows, err := s.UserPlaylist(7, end, "", "", false, 0)
	if err != nil {
		t.Fatalf("playlist: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("playlist rows = %d, want 3", len(rows))
	}
}

func TestBreakdownAndTitles(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "Movie One", "Movie", 1000, 0)
	addActivity(t, s, zone, "2026-11-01 12:00:00", "u1", "Show - s01e01 - Pilot", "Episode", 500, 0)
	addActivity(t, s, zone, "2026-11-02 09:00:00", "u2", "Show - s01e02 - Second", "Episode", 900, 100)

	end := time.Date(2026, 11, 2, 23, 0, 0, 0, zone)
	types, err := s.Breakdown("ItemType", "", 7, end, 0)
	if err != nil {
		t.Fatalf("breakdown: %v", err)
	}
	got := map[string]ranking{}
	for _, r := range types {
		got[r.Label] = r
	}
	if got["Movie"].Count != 1 || got["Movie"].Time != 1000 {
		t.Fatalf("movie breakdown = %#v", got["Movie"])
	}
	if got["Episode"].Count != 2 || got["Episode"].Time != 1300 {
		t.Fatalf("episode breakdown = %#v", got["Episode"])
	}

	shows, err := s.TitleReport("Episode", "", 7, end, 0)
	if err != nil {
		t.Fatalf("tv: %v", err)
	}
	if len(shows) != 1 || shows[0].Label != "Show" || shows[0].Count != 2 || shows[0].Time != 1300 {
		t.Fatalf("tv report = %#v", shows)
	}

	// 按用户过滤
	userOnly, err := s.Breakdown("ItemType", "u2", 7, end, 0)
	if err != nil {
		t.Fatalf("user breakdown: %v", err)
	}
	if len(userOnly) != 1 || userOnly[0].Label != "Episode" || userOnly[0].Count != 1 {
		t.Fatalf("user breakdown = %#v", userOnly)
	}
}

func TestHourlyUsageSplitsAcrossHours(t *testing.T) {
	s, zone := testStore(t)
	// 23:30 开始，净播放 60 分钟：30 分钟落在 23 点，30 分钟落在次日 0 点。
	addActivity(t, s, zone, "2026-11-02 23:30:00", "u1", "Movie One", "Movie", 3600, 0)
	end := time.Date(2026, 11, 3, 0, 0, 0, 0, zone)
	grid, err := s.HourlyUsage("", 7, end, nil, 0)
	if err != nil {
		t.Fatalf("hourly: %v", err)
	}
	monday := fmtWeekday(2026, 11, 2, zone)
	if grid[monday+"-23"] != 1800 {
		t.Fatalf("23h = %d, want 1800 (grid=%v)", grid[monday+"-23"], grid)
	}
	next := fmtWeekday(2026, 11, 3, zone)
	if grid[next+"-00"] != 1800 {
		t.Fatalf("00h = %d, want 1800", grid[next+"-00"])
	}
	total := int64(0)
	for _, v := range grid {
		total += v
	}
	if total != 3600 {
		t.Fatalf("total = %d, want 3600", total)
	}
}

func fmtWeekday(y int, m time.Month, d int, zone *time.Location) string {
	return string(rune('0' + int(time.Date(y, m, d, 0, 0, 0, 0, zone).Weekday())))
}

func TestUserReportAndOverview(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "Movie One", "Movie", 3600, 600)
	addActivity(t, s, zone, "2026-11-02 11:00:00", "u1", "Movie One", "Movie", 1200, 0)
	addActivity(t, s, zone, "2026-11-02 12:00:00", "u2", "Show - s01e01 - Pilot", "Episode", 600, 0)
	if err := s.UpsertUser("u1", "Alice", false); err != nil {
		t.Fatal(err)
	}

	end := time.Date(2026, 11, 2, 23, 59, 0, 0, zone)
	report, err := s.UserReport(7, end)
	if err != nil {
		t.Fatalf("user report: %v", err)
	}
	if len(report) != 2 {
		t.Fatalf("report rows = %d, want 2", len(report))
	}
	for _, row := range report {
		if row.UserID == "u1" {
			if row.TotalCount != 2 || row.TotalTime != 4200 {
				t.Fatalf("u1 report = %#v", row)
			}
			if row.UserName != "Alice" {
				t.Fatalf("u1 name = %q", row.UserName)
			}
		}
	}

	ov, err := s.Overview(7, end, "", 0)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if ov.Totals.Plays != 3 || ov.Totals.Seconds != 4800 || ov.Totals.Users != 2 || ov.Totals.Items != 2 {
		t.Fatalf("overview totals = %#v", ov.Totals)
	}
	if len(ov.Daily) != 7 {
		t.Fatalf("daily len = %d", len(ov.Daily))
	}
	var sum int64
	for _, b := range ov.Daily {
		sum += b.Seconds
	}
	if sum != 4800 {
		t.Fatalf("daily sum = %d", sum)
	}
	if len(ov.Items) != 2 || ov.Items[0].Plays != 2 {
		t.Fatalf("top items = %#v", ov.Items)
	}
}

func TestImportExportRoundTrip(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "Movie One", "Movie", 3600, 600)
	addActivity(t, s, zone, "2026-11-01 23:59:00", "u2", "Show\twith tab", "Episode", 60, 0)

	data, err := s.ExportTSV()
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	target, _ := testStore(t)
	n, err := target.ImportTSV(data)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if n != 2 {
		t.Fatalf("imported = %d, want 2", n)
	}
	// 再次导入应因为重复而跳过
	again, err := target.ImportTSV(data)
	if err != nil || again != 0 {
		t.Fatalf("re-import = %d, %v", again, err)
	}
	rows, err := target.Recent(10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	if rows[0].PlayDuration != 3600 && rows[1].PlayDuration != 3600 {
		t.Fatalf("duration lost: %#v", rows)
	}
}

func TestCleanup(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2024-01-01 10:00:00", "u1", "Old", "Movie", 100, 0)
	addActivity(t, s, zone, "2026-11-01 10:00:00", "u1", "New", "Movie", 100, 0)
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, zone)
	removed, err := s.Cleanup(365, 10, now)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	rows, _ := s.Recent(10)
	if len(rows) != 1 || rows[0].ItemName != "New" {
		t.Fatalf("rows = %#v", rows)
	}
}

// Emby 原版 Playback Reporting 的窗口是 start = end_date - days，含当天共 days+1 天。
// RT 的日榜（days=0）/周榜（days=6）/月榜（days=29）与 EmbyBot 依赖这个口径。
func TestEmbyLookbackWindowMatchesPlaybackReporting(t *testing.T) {
	s, zone := testStore(t)
	addActivity(t, s, zone, "2026-11-29 10:00:00", "u1", "Movie A", "Movie", 600, 0)
	addActivity(t, s, zone, "2026-11-28 10:00:00", "u1", "Movie B", "Movie", 600, 0)
	addActivity(t, s, zone, "2026-11-23 10:00:00", "u1", "Movie C", "Movie", 600, 0)
	addActivity(t, s, zone, "2026-11-22 10:00:00", "u1", "Movie D", "Movie", 600, 0)

	end := time.Date(2026, 11, 29, 15, 0, 0, 0, zone)
	cases := []struct {
		embyDays int
		want     int64
	}{
		{0, 1}, // 当天：11-29
		{1, 2}, // 11-28 ~ 11-29
		{6, 3}, // 11-23 ~ 11-29（周榜窗口 7 天）
		{7, 4}, // 11-22 ~ 11-29
	}
	for _, tc := range cases {
		rows, err := s.UserReport(embyDays(tc.embyDays), end)
		if err != nil {
			t.Fatalf("UserReport(days=%d): %v", tc.embyDays, err)
		}
		var got int64
		for _, row := range rows {
			got += row.TotalCount
		}
		if got != tc.want {
			t.Fatalf("days=%d 窗口命中 %d 条，期望 %d 条", tc.embyDays, got, tc.want)
		}
	}
}
