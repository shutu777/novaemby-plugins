package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

const (
	maxEnrichSizeItems = 5000
	autoScanCooldown   = 5 * time.Minute
)

type syncManager struct {
	mu           sync.Mutex
	state        SyncState
	cancel       context.CancelFunc
	lastAutoSync time.Time
}

func (m *syncManager) snapshot() SyncState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *syncManager) markDirty() {
	m.mu.Lock()
	m.state.DirtySinceEvent = true
	m.mu.Unlock()
}

func (m *syncManager) stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *application) startBackgroundSync(h *sdk.Host, analyzeAfter bool) (SyncState, error) {
	if _, err := a.novaClient(); err != nil {
		return a.syncMgr.snapshot(), err
	}

	a.syncMgr.mu.Lock()
	if a.syncMgr.state.Running {
		st := a.syncMgr.state
		a.syncMgr.mu.Unlock()
		return st, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.syncMgr.cancel = cancel
	a.syncMgr.state = SyncState{
		Running:   true,
		Phase:     "libraries",
		StartedAt: a.clk.nowStamp(),
	}
	st := a.syncMgr.state
	a.syncMgr.mu.Unlock()

	go func() {
		defer cancel()
		_, _ = a.executeSync(ctx, h, analyzeAfter, nil)
	}()
	return st, nil
}

// runSyncTask 供计划任务同步调用，支持进度上报与取消。
func (a *application) runSyncTask(ctx context.Context, h *sdk.Host, progress func(float64)) (string, error) {
	if _, err := a.novaClient(); err != nil {
		return "", sdk.Skip("尚未配置宿主管理员 API 密钥")
	}

	a.syncMgr.mu.Lock()
	if a.syncMgr.state.Running {
		a.syncMgr.mu.Unlock()
		return "", sdk.Skip("已有同步任务正在运行")
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.syncMgr.cancel = cancel
	a.syncMgr.state = SyncState{
		Running:   true,
		Phase:     "libraries",
		StartedAt: a.clk.nowStamp(),
	}
	a.syncMgr.mu.Unlock()
	defer cancel()

	return a.executeSync(runCtx, h, true, progress)
}

func (a *application) executeSync(ctx context.Context, h *sdk.Host, analyzeAfter bool, progress func(float64)) (string, error) {
	finishErr := func(err error) (string, error) {
		msg := err.Error()
		now := a.clk.nowStamp()
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Running = false
		a.syncMgr.state.Phase = "error"
		a.syncMgr.state.FinishedAt = now
		a.syncMgr.state.LastError = msg
		a.syncMgr.cancel = nil
		a.syncMgr.mu.Unlock()
		_ = a.store.InsertScanLog("sync", "error", 0, 0, msg, now)
		if h != nil {
			h.Warn("媒体库同步失败", "error", msg)
		}
		return "", err
	}

	client, err := a.novaClient()
	if err != nil {
		return finishErr(err)
	}

	// 1. 估算总条目数（NovaEmby 0.17.73 Items/Counts）
	var estimate int
	if counts, err := client.ItemCounts(ctx); err == nil {
		estimate = int(counts.TotalMedia())
	}
	a.syncMgr.mu.Lock()
	a.syncMgr.state.TotalEstimate = estimate
	a.syncMgr.state.Phase = "libraries"
	a.syncMgr.mu.Unlock()

	// 2. 获取媒体库列表（仅服务端内部用于分库遍历）
	folders, err := client.VirtualFolders(ctx)
	if err != nil {
		return finishErr(fmt.Errorf("获取媒体库列表失败: %w", err))
	}

	a.syncMgr.mu.Lock()
	a.syncMgr.state.Phase = "items"
	a.syncMgr.mu.Unlock()

	// 使用本次同步唯一时间戳，待全部媒体库流式写入成功后再清理陈旧行，避免中途失败清空已有缓存
	nowStamp := a.clk.nowStamp()
	processed := 0
	reportProgress := func(pct float64) {
		if progress != nil {
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			progress(pct)
		}
	}

	// 过滤出有效媒体库 ID
	var validFolders []VirtualFolder
	for _, vf := range folders {
		if vf.EffectiveID() != "" {
			validFolders = append(validFolders, vf)
		}
	}

	syncTypes := "Movie,Series,Episode"
	handlePage := func(libID, libName string) func([]hostMediaItem, int) error {
		return func(raw []hostMediaItem, _ int) error {
			batch := make([]MediaItem, 0, len(raw))
			for _, it := range raw {
				if it.ID == "" {
					continue
				}
				batch = append(batch, it.toMediaItem(libID, libName, nowStamp))
			}
			if err := a.store.UpsertMediaBatch(batch); err != nil {
				return err
			}
			processed += len(batch)
			a.syncMgr.mu.Lock()
			a.syncMgr.state.ProcessedItems = processed
			a.syncMgr.mu.Unlock()
			if estimate > 0 {
				pct := float64(processed) * 80.0 / float64(estimate)
				if pct > 80 {
					pct = 80
				}
				reportProgress(pct)
			}
			return nil
		}
	}

	if len(validFolders) > 0 {
		for _, vf := range validFolders {
			if err := ctx.Err(); err != nil {
				return finishErr(err)
			}
			libID := vf.EffectiveID()
			libName := strings.TrimSpace(vf.Name)
			a.syncMgr.mu.Lock()
			a.syncMgr.state.CurrentLibrary = libName
			a.syncMgr.mu.Unlock()

			if err := client.StreamItems(ctx, libID, syncTypes, handlePage(libID, libName)); err != nil {
				return finishErr(fmt.Errorf("同步媒体库「%s」失败: %w", libName, err))
			}
		}
	} else {
		a.syncMgr.mu.Lock()
		a.syncMgr.state.CurrentLibrary = "全部媒体库"
		a.syncMgr.mu.Unlock()
		if err := client.StreamItems(ctx, "", syncTypes, handlePage("", "")); err != nil {
			return finishErr(fmt.Errorf("全库同步失败: %w", err))
		}
	}

	if err := a.store.PruneStaleMediaCache(nowStamp); err != nil {
		return finishErr(fmt.Errorf("清理陈旧缓存条目失败: %w", err))
	}

	var scrapeRes, dupRes AnalysisResult
	if analyzeAfter {
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Phase = "analyze"
		a.syncMgr.state.CurrentLibrary = "正在分析刮削异常与重复媒体"
		a.syncMgr.mu.Unlock()
		reportProgress(85)

		var err error
		scrapeRes, err = a.store.AnalyzeScrapeAnomaliesFromCache(a.clk.nowStamp())
		if err != nil {
			return finishErr(fmt.Errorf("分析刮削异常失败: %w", err))
		}
		var needSizeIDs []string
		dupRes, needSizeIDs, err = a.store.AnalyzeDuplicateMediaFromCache(a.clk.nowStamp())
		if err != nil {
			return finishErr(fmt.Errorf("分析重复媒体失败: %w", err))
		}
		reportProgress(92)

		// Stage 2：仅为重复条目补查精准文件大小（避免 40 万+ 全量拉取 MediaSources）
		if len(needSizeIDs) > 0 {
			if len(needSizeIDs) > maxEnrichSizeItems {
				needSizeIDs = needSizeIDs[:maxEnrichSizeItems]
			}
			if sizes, err := client.FetchItemSizes(ctx, needSizeIDs); err == nil && len(sizes) > 0 {
				_ = a.store.UpdateItemSizes(sizes)
			}
		}
	}

	doneAt := a.clk.nowStamp()
	summary := fmt.Sprintf("同步 %d 条媒体", processed)
	if analyzeAfter {
		summary = fmt.Sprintf("同步 %d 条媒体；发现 %d 条刮削异常、%d 组重复媒体",
			processed, scrapeRes.AnomalyCount, dupRes.GroupCount)
	}
	_ = a.store.InsertScanLog("sync", "ok", processed, scrapeRes.AnomalyCount+dupRes.GroupCount, summary, doneAt)

	a.syncMgr.mu.Lock()
	a.syncMgr.state.Running = false
	a.syncMgr.state.Phase = "done"
	a.syncMgr.state.CurrentLibrary = ""
	a.syncMgr.state.ProcessedItems = processed
	a.syncMgr.state.FinishedAt = doneAt
	a.syncMgr.state.LastError = ""
	a.syncMgr.state.DirtySinceEvent = false
	a.syncMgr.cancel = nil
	a.syncMgr.mu.Unlock()

	reportProgress(100)
	if h != nil {
		h.Info("媒体库同步完成", "processed", processed, "anomalies", scrapeRes.AnomalyCount, "duplicateGroups", dupRes.GroupCount)
	}
	return summary, nil
}

// onEvent 处理来自 NovaEmby 宿主的实时事件。
func (a *application) onEvent(h *sdk.Host, ev sdk.Event) {
	if a.store == nil {
		return
	}
	switch ev.Name {
	case "library.items_deleted":
		var payload struct {
			Items []struct {
				ID json.RawMessage `json:"ID"`
			} `json:"Items"`
		}
		if err := ev.Decode(&payload); err != nil {
			return
		}
		ids := make([]string, 0, len(payload.Items))
		for _, it := range payload.Items {
			id := decodeFlexibleID(it.ID)
			if id != "" && validateItemID(id) == nil {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			_ = a.store.RemoveItems(ids)
		}
	case "library.scan_finished":
		a.syncMgr.markDirty()
		cfg := a.cfg()
		if cfg.Bool("autoAnalyzeOnScan") {
			a.syncMgr.mu.Lock()
			canRun := !a.syncMgr.state.Running && time.Since(a.syncMgr.lastAutoSync) >= autoScanCooldown
			if canRun {
				a.syncMgr.lastAutoSync = time.Now()
			}
			a.syncMgr.mu.Unlock()
			if canRun {
				_, _ = a.startBackgroundSync(h, true)
			}
		}
	case "metadata.item_ready", "library.created", "library.updated", "library.deleted":
		a.syncMgr.markDirty()
	}
}

// decodeFlexibleID 兼容事件 JSON 中 ID 为字符串或整数两种编码。
func decodeFlexibleID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			return strings.TrimSpace(str)
		}
	}
	return s
}

func (a *application) checkFreshness(ctx context.Context) FreshnessInfo {
	var info FreshnessInfo
	stats, err := a.store.CacheStats()
	if err != nil {
		return info
	}
	info.LocalCount = stats.TotalItems
	client, err := a.novaClient()
	if err != nil {
		return info
	}
	fCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	counts, err := client.ItemCounts(fCtx)
	if err != nil {
		return info
	}
	info.Checked = true
	info.HostCount = counts.TotalMedia()
	if info.LocalCount != info.HostCount {
		info.IsStale = true
	}
	return info
}

// enrichDuplicateSizesOnDemand 在手动触发重复媒体分析后补齐重复条目的文件大小。
func (a *application) enrichDuplicateSizesOnDemand(ctx context.Context, needSizeIDs []string) {
	if len(needSizeIDs) == 0 {
		return
	}
	client, err := a.novaClient()
	if err != nil {
		return
	}
	if len(needSizeIDs) > maxEnrichSizeItems {
		needSizeIDs = needSizeIDs[:maxEnrichSizeItems]
	}
	eCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if sizes, err := client.FetchItemSizes(eCtx, needSizeIDs); err == nil && len(sizes) > 0 {
		_ = a.store.UpdateItemSizes(sizes)
	}
}

// deleteConcurrent 受控并发删除，避免过载宿主并保证结果汇总线程安全。
func deleteConcurrent(ctx context.Context, ids []string, concurrency int, fn func(context.Context, string) error) (succeeded []string, failed []string) {
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > 5 {
		concurrency = 5
	}
	sem := make(chan struct{}, concurrency)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, id := range ids {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			mu.Lock()
			failed = append(failed, id)
			mu.Unlock()
			continue
		}
		id := id
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ctx, id); err != nil {
				mu.Lock()
				failed = append(failed, id)
				mu.Unlock()
				return
			}
			mu.Lock()
			succeeded = append(succeeded, id)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return succeeded, failed
}
