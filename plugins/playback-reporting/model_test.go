package main

import (
	"testing"
	"time"
)

func TestDecodePlaybackStandardSession(t *testing.T) {
	raw := []byte(`{
		"ItemID": "item-1",
		"ItemName": "Pilot",
		"ItemType": "Episode",
		"RuntimeTicks": 14400000000,
		"PlayedToCompletion": false,
		"Session": {
			"PlaySessionID": "ps-1",
			"UserName": "alice",
			"UserID": "u1",
			"DeviceID": "device-1",
			"DeviceName": "Living Room TV",
			"Client": "Emby for Android",
			"PlayMethod": "Transcode",
			"PositionTicks": 1200000000,
			"IsPaused": true,
			"RemoteAddress": "10.0.0.9"
		}
	}`)
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ev, err := decodePlayback(raw, at)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ev.UserID != "u1" || ev.UserName != "alice" || ev.ItemID != "item-1" || ev.ItemType != "Episode" {
		t.Fatalf("identity = %#v", ev)
	}
	if ev.PlayMethod != "Transcode" || ev.DeviceName != "Living Room TV" || ev.RemoteAddr != "10.0.0.9" {
		t.Fatalf("session = %#v", ev)
	}
	if ev.PositionTicks != 1200000000 || ev.RuntimeTicks != 14400000000 {
		t.Fatalf("ticks = %d/%d", ev.PositionTicks, ev.RuntimeTicks)
	}
	if ev.IsPaused == nil || !*ev.IsPaused {
		t.Fatalf("paused flag not decoded")
	}
	if !ev.At.Equal(at) {
		t.Fatalf("at = %v", ev.At)
	}
	if ev.key() != "device-1|u1|item-1|Transcode" {
		t.Fatalf("key = %q", ev.key())
	}
}

func TestDecodePlaybackRejectsMissingSession(t *testing.T) {
	if _, err := decodePlayback([]byte(`{"ItemID":"x"}`), time.Now()); err == nil {
		t.Fatal("expected error for missing Session")
	}
}

func TestItemNamesMatchEmbyFormat(t *testing.T) {
	season, episode := 1, 2
	name, kind := itemNames(&itemInfo{
		Name: "第二章", Type: "Episode", SeriesName: "漫长的季节",
		SeasonNumber: &season, EpisodeNumber: &episode,
	}, "第二章", "Episode")
	if name != "漫长的季节 - s01e02 - 第二章" || kind != "Episode" {
		t.Fatalf("name = %q kind = %q", name, kind)
	}

	name, _ = itemNames(&itemInfo{Name: "流浪地球", Type: "Movie"}, "流浪地球", "Movie")
	if name != "流浪地球" {
		t.Fatalf("movie name = %q", name)
	}

	// 缺少季集号时按 Emby 的 00 处理
	name, _ = itemNames(&itemInfo{Name: "Pilot", Type: "Episode", SeriesName: "Show"}, "Pilot", "Episode")
	if name != "Show - s00e00 - Pilot" {
		t.Fatalf("fallback name = %q", name)
	}
}

func TestTrackerDuration(t *testing.T) {
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	tr := &tracker{start: start}
	if got := tr.playSeconds(start.Add(90 * time.Second)); got != 90 {
		t.Fatalf("play = %d", got)
	}
	pauseAt := start.Add(90 * time.Second)
	tr.pauseSince = &pauseAt
	tr.pauseDur = 10
	if got := tr.pauseSeconds(start.Add(150 * time.Second)); got != 70 {
		t.Fatalf("pause = %d", got)
	}
	if got := tr.playSeconds(start.Add(-10 * time.Second)); got != 0 {
		t.Fatalf("negative play = %d", got)
	}
}

func TestNewClockToleratesHostBug(t *testing.T) {
	for _, name := range []string{"Asia/Shanghai", "Asia/ShanghaiAsia/Shanghai", " Asia/Shanghai "} {
		c := newClock(name)
		if c.zone.String() != "Asia/Shanghai" {
			t.Fatalf("%q -> %q, want Asia/Shanghai", name, c.zone.String())
		}
	}
	if c := newClock("not-a-zone"); c.zone == nil {
		t.Fatal("fallback zone is nil")
	}
}

func TestParseStampAcceptEmbyFormats(t *testing.T) {
	zone, _ := time.LoadLocation("Asia/Shanghai")
	cases := map[string]string{
		"2026-11-30 12:00:00":               "2026-11-30 12:00:00",
		"2026-11-30T12:00:00":               "2026-11-30 12:00:00",
		"2026-11-30 12:00:00.1234567+08:00": "2026-11-30 12:00:00",
	}
	for input, want := range cases {
		got, err := parseStamp(input, zone)
		if err != nil {
			t.Fatalf("%s: %v", input, err)
		}
		if got.In(zone).Format(dateLayout) != want {
			t.Fatalf("%s -> %s, want %s", input, got.In(zone).Format(dateLayout), want)
		}
	}
}
