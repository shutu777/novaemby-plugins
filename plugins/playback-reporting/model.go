package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 本插件把 Emby「Playback Reporting」的统计口径完整复刻到 NovaEmby：
//
//   - 一条 PlaybackActivity = 一次播放行为（开始播放即落一行，播放中更新时长）。
//   - 播放次数 = 该时间窗口内的记录条数（COUNT(1)）。
//   - 播放时长 = PlayDuration - PauseDuration（净播放秒数，不含暂停）。
//   - 自然日按宿主时区的墙钟时间切分，与 Emby 插件把本地时间写进 DateCreated 的行为一致。
const (
	dateLayout   = "2006-01-02 15:04:05"
	dayLayout    = "2006-01-02"
	tickSecond   = 10_000_000
	trackerPoll  = 20 * time.Second
	trackerIdle  = 15 * time.Minute
	maxBackup    = 8 << 20
	defaultLimit = 200000
)

// Activity 对应 Emby 的 PlaybackActivity 表。
type Activity struct {
	RowID          int64     `json:"rowId"`
	Date           time.Time `json:"date"`
	UserID         string    `json:"userId"`
	UserName       string    `json:"userName"`
	ItemID         string    `json:"itemId"`
	ItemType       string    `json:"itemType"`
	ItemName       string    `json:"itemName"`
	PlaybackMethod string    `json:"playbackMethod"`
	ClientName     string    `json:"clientName"`
	DeviceName     string    `json:"deviceName"`
	PlayDuration   int64     `json:"playDuration"`
	PauseDuration  int64     `json:"pauseDuration"`
	RemoteAddress  string    `json:"remoteAddress"`
	Transcode      string    `json:"transcodeReasons"`
	// PosterID 是海报条目 ID：剧集取所属剧集，其余取自身。派生字段，不入库。
	PosterID string `json:"posterId,omitempty"`

	// 派生字段（查询结果用，不入库）
	Seconds int64 `json:"seconds"`
}

// Seconds 是 Emby 报表统一使用的净播放时长。
func (a Activity) NetSeconds() int64 {
	if a.PlayDuration-a.PauseDuration < 0 {
		return 0
	}
	return a.PlayDuration - a.PauseDuration
}

// playbackEvent 是从宿主事件解析出的播放会话快照。
type playbackEvent struct {
	SessionID  string
	UserID     string
	UserName   string
	DeviceID   string
	DeviceName string
	Client     string
	PlayMethod string
	RemoteAddr string

	ItemID   string
	ItemName string
	ItemType string

	PositionTicks int64
	RuntimeTicks  int64
	HasPosition   bool
	IsPaused      *bool
	Completed     bool

	At time.Time
}

func (e playbackEvent) key() string {
	return strings.Join([]string{e.DeviceID, e.UserID, e.ItemID, e.PlayMethod}, "|")
}

func (e playbackEvent) paused() bool { return e.IsPaused != nil && *e.IsPaused }

func text(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func pick(m map[string]any, names ...string) any {
	for _, n := range names {
		if v, ok := m[n]; ok && v != nil {
			return v
		}
	}
	return nil
}

func pickString(m map[string]any, names ...string) string {
	return text(pick(m, names...))
}

func pickInt(m map[string]any, names ...string) (int64, bool) {
	raw := pick(m, names...)
	s := text(raw)
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return 0, false
		}
		n = int64(f)
	}
	return n, true
}

func pickBool(m map[string]any, names ...string) (bool, bool) {
	raw := pick(m, names...)
	if b, ok := raw.(bool); ok {
		return b, true
	}
	if s := text(raw); s != "" {
		if b, err := strconv.ParseBool(s); err == nil {
			return b, true
		}
	}
	return false, false
}

// decodePlayback 只认宿主标准 Session 事件字段；不猜测数值形状。
func decodePlayback(raw []byte, at time.Time) (playbackEvent, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return playbackEvent{}, err
	}
	session := object(root["Session"])
	if session == nil {
		return playbackEvent{}, errors.New("播放事件缺少标准 Session 结构")
	}
	var e playbackEvent
	e.SessionID = pickString(session, "PlaySessionID", "PlaySessionId", "SessionID", "SessionId")
	e.UserID = pickString(session, "UserID", "UserId")
	e.UserName = pickString(session, "UserName", "Username")
	e.DeviceID = pickString(session, "DeviceID", "DeviceId")
	e.DeviceName = pickString(session, "DeviceName")
	e.Client = pickString(session, "Client", "ClientName")
	e.PlayMethod = pickString(session, "PlayMethod")
	e.RemoteAddr = pickString(session, "RemoteAddress", "RemoteAddr", "RemoteEndPoint", "RemoteEndpoint", "RemoteIPAddress")
	e.ItemID = pickString(root, "ItemID", "ItemId")
	if e.ItemID == "" {
		e.ItemID = pickString(session, "ItemID", "ItemId")
	}
	e.ItemName = pickString(root, "ItemName")
	e.ItemType = pickString(root, "ItemType")
	if n, ok := pickInt(root, "RuntimeTicks"); ok {
		e.RuntimeTicks = n
	} else if n, ok := pickInt(session, "RuntimeTicks"); ok {
		e.RuntimeTicks = n
	}
	if n, ok := pickInt(session, "PositionTicks"); ok {
		e.PositionTicks, e.HasPosition = n, true
	} else if n, ok := pickInt(root, "PositionTicks"); ok {
		e.PositionTicks, e.HasPosition = n, true
	}
	if b, ok := pickBool(session, "IsPaused", "Paused"); ok {
		e.IsPaused = &b
	}
	if b, ok := pickBool(root, "PlayedToCompletion"); ok {
		e.Completed = b
	} else if b, ok := pickBool(session, "PlayedToCompletion"); ok {
		e.Completed = b
	}
	if e.PlayMethod == "" {
		e.PlayMethod = "na"
	}
	if e.UserID == "" && e.UserName == "" && e.ItemID == "" {
		return e, errors.New("播放事件缺少用户与媒体标识")
	}
	if at.IsZero() {
		at = time.Now()
	}
	e.At = at
	return e, nil
}

// itemNames 依据 Emby「Playback Reporting」的命名规则生成 ItemName，
// 剧集为 "剧名 - s01e02 - 集名"，其余为条目名。
func itemNames(it *itemInfo, fallbackName, fallbackType string) (name, kind string) {
	name, kind = fallbackName, fallbackType
	if it == nil {
		return
	}
	if it.Name != "" {
		name = it.Name
	}
	if it.Type != "" {
		kind = it.Type
	}
	if kind == "Episode" {
		series := it.SeriesName
		if series == "" {
			series = it.Name
		}
		season, episode := 0, 0
		if it.SeasonNumber != nil {
			season = *it.SeasonNumber
		}
		if it.EpisodeNumber != nil {
			episode = *it.EpisodeNumber
		}
		name = fmt.Sprintf("%s - s%02de%02d - %s", series, season, episode, it.Name)
	}
	return name, kind
}

// itemInfo 是 host.item 的最小投影。
type itemInfo struct {
	ID            string
	Type          string
	Name          string
	SeriesName    string
	SeasonNumber  *int
	EpisodeNumber *int
}

// --- 时间 ---

type clock struct {
	zone *time.Location
}

var tzPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_+\-]*/[A-Za-z][A-Za-z0-9_+\-]*`)

// newClock 解析宿主时区。NovaEmby 的 docker-compose 里 TZ 变量可能被拼成
// "Asia/ShanghaiAsia/Shanghai" 这类重复串，这里做容错：整串 → 重复串前半 →
// 任意 IANA 形状的子串 → 环境变量 TZ → 系统本地时区。
func newClock(name string) clock {
	name = strings.TrimSpace(name)
	candidates := []string{name}
	if len(name) > 0 && len(name)%2 == 0 {
		half := name[:len(name)/2]
		if half == name[len(name)/2:] {
			candidates = append(candidates, half)
		}
	}
	candidates = append(candidates, tzPattern.FindAllString(name, -1)...)
	candidates = append(candidates, strings.TrimSpace(os.Getenv("TZ")))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if loc, err := time.LoadLocation(candidate); err == nil {
			return clock{zone: loc}
		}
	}
	return clock{zone: time.Local}
}

func (c clock) now() time.Time { return time.Now().In(c.zone) }

func (c clock) stamp(t time.Time) string { return t.In(c.zone).Format(dateLayout) }

func (c clock) day(t time.Time) string { return t.In(c.zone).Format(dayLayout) }

func (c clock) dayStart(t time.Time) time.Time {
	t = t.In(c.zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, c.zone)
}

// parseStamp 兼容 Emby 备份里的多种时间写法。
func parseStamp(value string, zone *time.Location) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("空时间")
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.9999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02T15:04:05.9999999Z07:00",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05.9999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, value, zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("无法识别的时间 %q", value)
}

// --- 用户目录 ---

type directoryUser struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Deleted  bool   `json:"deleted"`
	Excluded bool   `json:"excluded"`
	Plays    int64  `json:"plays"`
	Seconds  int64  `json:"seconds"`
	LastAt   string `json:"lastAt"`
}

func displayName(id, name string) string {
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if id != "" {
		return id
	}
	return "未知用户"
}

// --- 统计辅助 ---

type bucket struct {
	Date    string `json:"date"`
	Plays   int64  `json:"plays"`
	Seconds int64  `json:"seconds"`
}

type ranking struct {
	Label string `json:"label"`
	Count int64  `json:"count"`
	Time  int64  `json:"time"`
	Extra string `json:"extra,omitempty"`
}

func sortRanking(rows []ranking, by string) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if by == "time" && a.Time != b.Time {
			return a.Time > b.Time
		}
		if by != "time" && a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Time != b.Time {
			return a.Time > b.Time
		}
		return strings.ToLower(a.Label) < strings.ToLower(b.Label)
	})
}
