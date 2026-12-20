package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

// tracker 复刻 Emby 插件的 PlaybackInfo：开始播放就写一行，
// 播放期间按墙钟时间更新 PlayDuration，暂停区间累计到 PauseDuration。
type tracker struct {
	key   string
	rowID int64
	start time.Time

	userID     string
	userName   string
	deviceID   string
	deviceName string
	client     string
	method     string
	remote     string

	itemID   string
	itemType string
	itemName string

	pauseDur   int64
	pauseSince *time.Time
	lastEvent  time.Time

	enriched bool
}

func (t *tracker) playSeconds(now time.Time) int64 {
	if now.Before(t.start) {
		return 0
	}
	return int64(now.Sub(t.start) / time.Second)
}

func (t *tracker) pauseSeconds(now time.Time) int64 {
	total := t.pauseDur
	if t.pauseSince != nil && now.After(*t.pauseSince) {
		total += int64(now.Sub(*t.pauseSince) / time.Second)
	}
	return total
}

type engine struct {
	store *Store
	clk   clock
	host  *sdk.Host

	mu       sync.Mutex
	trackers map[string]*tracker
	queued   map[int64]bool

	jobs   chan enrichJob
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	cfgMu sync.RWMutex
	cfg   sdk.Config

	backupDir    string
	onUserChange func()

	events      atomic.Uint64
	unsupported atomic.Uint64
	failedWrite atomic.Uint64
}

type enrichJob struct {
	rowID    int64
	itemID   string
	fallback string
	kind     string
}

func newEngine(store *Store, clk clock, host *sdk.Host, cfg sdk.Config, backupDir string) *engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &engine{
		store: store, clk: clk, host: host,
		trackers:  map[string]*tracker{},
		queued:    map[int64]bool{},
		jobs:      make(chan enrichJob, 512),
		ctx:       ctx,
		cancel:    cancel,
		cfg:       cfg,
		backupDir: backupDir,
	}
	e.wg.Add(1)
	go e.loop()
	return e
}

func (e *engine) setConfig(cfg sdk.Config) {
	e.cfgMu.Lock()
	e.cfg = cfg
	e.cfgMu.Unlock()
}

func (e *engine) config() sdk.Config {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	return e.cfg
}

func cfgBool(c sdk.Config, key string, fallback bool) bool {
	if v, ok := c[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return fallback
}

func cfgInt(c sdk.Config, key string, fallback int64) int64 {
	if _, ok := c[key]; ok {
		return c.Int(key)
	}
	return fallback
}

func (e *engine) close() {
	e.cancel()
	e.wg.Wait()
}

// recordEnabled 对应配置里的三档记录开关。
func (e *engine) recordEnabled(itemType string) bool {
	c := e.config()
	switch itemType {
	case "Movie":
		return cfgBool(c, "recordMovies", true)
	case "Episode":
		return cfgBool(c, "recordEpisodes", true)
	default:
		return cfgBool(c, "recordOther", true)
	}
}

func (e *engine) OnEvent(h *sdk.Host, ev sdk.Event) {
	if e == nil || e.store == nil {
		return
	}
	e.events.Add(1)
	switch ev.Name {
	case "user.created", "user.updated", "user.deleted":
		e.handleUser(ev)
		return
	case "playback.started", "playback.progress", "playback.paused", "playback.stopped":
	default:
		return
	}
	at := ev.At
	if at.IsZero() {
		at = e.clk.now()
	}
	pe, err := decodePlayback(ev.Data, at)
	if err != nil {
		n := e.unsupported.Add(1)
		if n == 1 || n%200 == 0 {
			h.Warn("播放事件无法识别，已跳过", "count", n, "error", err.Error())
		}
		return
	}
	if !e.recordEnabled(pe.ItemType) {
		return
	}
	e.handlePlayback(h, ev.Name, pe)
}

func (e *engine) handleUser(ev sdk.Event) {
	var raw map[string]any
	if err := ev.Decode(&raw); err != nil {
		return
	}
	id := pickString(raw, "UserID", "UserId", "Id", "ID")
	name := pickString(raw, "UserName", "Name")
	if id == "" && name == "" {
		return
	}
	if err := e.store.UpsertUser(id, name, ev.Name == "user.deleted"); err != nil {
		e.host.Warn("保存用户目录失败", "error", err.Error())
		return
	}
	if e.onUserChange != nil {
		e.onUserChange()
	}
}

func (e *engine) handlePlayback(h *sdk.Host, kind string, pe playbackEvent) {
	key := pe.key()
	now := pe.At
	if now.IsZero() {
		now = e.clk.now()
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	t := e.trackers[key]
	switch kind {
	case "playback.started":
		if t == nil {
			row := Activity{
				Date:           now,
				UserID:         pe.UserID,
				ItemID:         pe.ItemID,
				ItemType:       pe.ItemType,
				ItemName:       pe.ItemName,
				PlaybackMethod: pe.PlayMethod,
				ClientName:     pe.Client,
				DeviceName:     pe.DeviceName,
				RemoteAddress:  pe.RemoteAddr,
			}
			id, err := e.store.InsertActivity(&row)
			if err != nil {
				e.failedWrite.Add(1)
				h.Error("写入播放记录失败", "error", err.Error(), "item", pe.ItemName)
				return
			}
			t = &tracker{
				key: key, rowID: id, start: now,
				userID: pe.UserID, userName: pe.UserName,
				deviceID: pe.DeviceID, deviceName: pe.DeviceName,
				client: pe.Client, method: pe.PlayMethod, remote: pe.RemoteAddr,
				itemID: pe.ItemID, itemType: pe.ItemType, itemName: pe.ItemName,
			}
			e.trackers[key] = t
			e.store.UpsertUser(pe.UserID, pe.UserName, false)
			e.enqueueEnrich(t)
			h.Info("开始记录播放", "user", displayName(pe.UserID, pe.UserName), "item", pe.ItemName, "type", pe.ItemType)
		}
		if pe.IsPaused != nil && *pe.IsPaused {
			if t.pauseSince == nil {
				at := now
				t.pauseSince = &at
			}
		} else if t.pauseSince != nil {
			t.pauseDur += int64(now.Sub(*t.pauseSince) / time.Second)
			t.pauseSince = nil
		}
		t.lastEvent = now
		if pe.UserName != "" {
			t.userName = pe.UserName
		}
		if pe.Client != "" {
			t.client = pe.Client
		}
		if pe.DeviceName != "" {
			t.deviceName = pe.DeviceName
		}
		if pe.RemoteAddr != "" {
			t.remote = pe.RemoteAddr
		}

	case "playback.progress", "playback.paused":
		if t == nil {
			return
		}
		if pe.IsPaused != nil && *pe.IsPaused {
			if t.pauseSince == nil {
				at := now
				t.pauseSince = &at
			}
		} else if kind == "playback.progress" {
			if t.pauseSince != nil {
				t.pauseDur += int64(now.Sub(*t.pauseSince) / time.Second)
				t.pauseSince = nil
			}
		}
		if now.After(t.lastEvent) {
			t.lastEvent = now
		}

	case "playback.stopped":
		if t == nil {
			return
		}
		play := t.playSeconds(now)
		pause := t.pauseSeconds(now)
		if err := e.store.UpdateProgress(t.rowID, play, pause); err != nil {
			e.failedWrite.Add(1)
			h.Warn("保存最终播放时长失败", "error", err.Error())
		}
		delete(e.trackers, key)
		h.Debug("结束播放记录", "user", displayName(t.userID, t.userName), "item", t.itemName, "play", play, "pause", pause)
	}
}

func (e *engine) enqueueEnrich(t *tracker) {
	if t.itemID == "" || t.enriched {
		return
	}
	if e.queued[t.rowID] {
		return
	}
	select {
	case e.jobs <- enrichJob{rowID: t.rowID, itemID: t.itemID, fallback: t.itemName, kind: t.itemType}:
		e.queued[t.rowID] = true
		t.enriched = true
	default:
	}
}

// enrich 用 host.item 把剧集名称补成 Emby 的 "剧名 - s01e02 - 集名" 形式。
func (e *engine) enrich(job enrichJob) {
	ctx, cancel := context.WithTimeout(e.ctx, 3*time.Second)
	defer cancel()
	item, err := e.host.Item(ctx, job.itemID)
	if err != nil || item == nil {
		return
	}
	info := &itemInfo{
		ID: item.ID, Type: item.Type, Name: item.Name, SeriesName: item.SeriesName,
		SeasonNumber: item.SeasonNumber, EpisodeNumber: item.EpisodeNumber,
	}
	name, kind := itemNames(info, job.fallback, job.kind)
	if name == "" || (name == job.fallback && kind == job.kind) {
		return
	}
	if err := e.store.UpdateItem(job.rowID, job.itemID, kind, name); err != nil {
		e.host.Warn("补充媒体名称失败", "error", err.Error())
		return
	}
	if item.SeriesID != "" {
		_ = e.store.SaveItemSeries(job.itemID, item.SeriesID)
	}
	e.mu.Lock()
	for _, t := range e.trackers {
		if t.rowID == job.rowID {
			t.itemName = name
			t.itemType = kind
		}
	}
	e.mu.Unlock()
}

func (e *engine) loop() {
	defer e.wg.Done()
	ticker := time.NewTicker(trackerPoll)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			e.flushAll()
			return
		case job := <-e.jobs:
			e.mu.Lock()
			delete(e.queued, job.rowID)
			e.mu.Unlock()
			e.enrich(job)
		case <-ticker.C:
			e.tick()
		}
	}
}

func (e *engine) tick() {
	now := e.clk.now()
	type update struct {
		rowID int64
		play  int64
		pause int64
	}
	var updates []update
	var finished []update

	e.mu.Lock()
	for key, t := range e.trackers {
		play := t.playSeconds(now)
		pause := t.pauseSeconds(now)
		updates = append(updates, update{t.rowID, play, pause})
		idle := now.Sub(t.lastEvent)
		limit := trackerIdle
		if t.pauseSince != nil {
			limit = 60 * time.Minute
		}
		if idle > limit {
			finished = append(finished, update{t.rowID, play, pause})
			delete(e.trackers, key)
			e.host.Debug("会话长时间无事件，已结束", "item", t.itemName, "idle", idle.String())
		}
	}
	e.mu.Unlock()

	for _, u := range updates {
		if err := e.store.UpdateProgress(u.rowID, u.play, u.pause); err != nil {
			e.failedWrite.Add(1)
		}
	}
	for _, u := range finished {
		_ = e.store.UpdateProgress(u.rowID, u.play, u.pause)
	}
}

func (e *engine) flushAll() {
	now := e.clk.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, t := range e.trackers {
		play := t.playSeconds(now)
		pause := t.pauseSeconds(now)
		_ = e.store.UpdateProgress(t.rowID, play, pause)
		delete(e.trackers, key)
	}
}

func (e *engine) sessions() []map[string]any {
	now := e.clk.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]map[string]any, 0, len(e.trackers))
	for _, t := range e.trackers {
		out = append(out, map[string]any{
			"user_id":         t.userID,
			"user_name":       displayName(t.userID, t.userName),
			"item_id":         t.itemID,
			"item_name":       t.itemName,
			"item_type":       t.itemType,
			"device_name":     t.deviceName,
			"client_name":     t.client,
			"playback_method": t.method,
			"remote_address":  t.remote,
			"started":         t.start.Format(dateLayout),
			"duration":        t.playSeconds(now),
			"paused":          t.pauseSince != nil,
			"last_event":      t.lastEvent.Format(dateLayout),
		})
	}
	return out
}

var errNotReady = errors.New("插件尚未就绪")
