package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

const (
	maxEnrichSizeItems = 5000
	autoScanCooldown   = 5 * time.Minute
	scanConcurrency    = 4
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

func normalizeScanMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "scrape", "scrape_anomaly":
		return "scrape"
	case "duplicate", "duplicate_media":
		return "duplicate"
	case "orphan", "orphan_files":
		return "orphan"
	default:
		return "all"
	}
}

func (a *application) startBackgroundScan(h *sdk.Host, mode string) (SyncState, error) {
	if _, err := a.novaClient(); err != nil {
		return a.syncMgr.snapshot(), err
	}
	mode = normalizeScanMode(mode)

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
		Mode:      mode,
		Phase:     "libraries",
		StartedAt: a.clk.nowStamp(),
	}
	st := a.syncMgr.state
	a.syncMgr.mu.Unlock()

	go func() {
		defer cancel()
		_, _ = a.executeFastScan(ctx, h, mode, nil)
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
		return "", sdk.Skip("已有巡检任务正在运行")
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.syncMgr.cancel = cancel
	a.syncMgr.state = SyncState{
		Running:   true,
		Mode:      "all",
		Phase:     "libraries",
		StartedAt: a.clk.nowStamp(),
	}
	a.syncMgr.mu.Unlock()
	defer cancel()

	return a.executeFastScan(runCtx, h, "all", progress)
}

// executeFastScan 极速直扫引擎：
//   - 彻底抛弃“先同步 46 万条到 SQLite 再分析”的老旧流程；
//   - 刮削异常：仅 4 并发直扫 Movie+Series（跳过 43 万 Episode），数秒出结果；
//   - 重复媒体：电影 4 并发直扫 Movie + 剧集优先直扫容器挂载 STRM/视频目录（不可读时自动回退并发 API），
//     仅对检出的重复剧集按需反查 Nova 条目 ID 与精准文件大小。
func (a *application) executeFastScan(ctx context.Context, h *sdk.Host, mode string, progress func(float64)) (string, error) {
	started := time.Now()
	mode = normalizeScanMode(mode)

	finishErr := func(err error) (string, error) {
		msg := err.Error()
		now := a.clk.nowStamp()
		dur := time.Since(started).Milliseconds()
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Running = false
		a.syncMgr.state.Phase = "error"
		a.syncMgr.state.DurationMs = dur
		a.syncMgr.state.FinishedAt = now
		a.syncMgr.state.LastError = msg
		a.syncMgr.cancel = nil
		a.syncMgr.mu.Unlock()
		_ = a.store.InsertScanLog("sync", "error", 0, 0, msg, now)
		if h != nil {
			h.Warn("媒体库巡检失败", "mode", mode, "error", msg)
		}
		return "", err
	}

	client, err := a.novaClient()
	if err != nil {
		return finishErr(err)
	}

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

	// 1. 获取宿主实时统计与媒体库列表
	var counts ItemCounts
	if mode != "orphan" {
		counts, err = client.ItemCounts(ctx)
		if err != nil {
			return finishErr(fmt.Errorf("获取媒体库统计失败: %w", err))
		}
	}
	folders, err := client.VirtualFolders(ctx)
	if err != nil {
		return finishErr(fmt.Errorf("获取媒体库列表失败: %w", err))
	}

	estimate := 0
	if mode == "scrape" {
		estimate = int(counts.MovieCount + counts.SeriesCount)
	} else if mode != "orphan" {
		estimate = int(counts.TotalMedia())
	}
	a.syncMgr.mu.Lock()
	a.syncMgr.state.TotalEstimate = estimate
	a.syncMgr.mu.Unlock()

	var validFolders []VirtualFolder
	for _, vf := range folders {
		if vf.EffectiveID() != "" {
			validFolders = append(validFolders, vf)
		}
	}

	nowStamp := a.clk.nowStamp()
	var processed atomic.Int64
	updateProcessed := func(delta int64, libName string) {
		cur := int(processed.Add(delta))
		a.syncMgr.mu.Lock()
		a.syncMgr.state.ProcessedItems = cur
		if libName != "" {
			a.syncMgr.state.CurrentLibrary = libName
		}
		a.syncMgr.mu.Unlock()
	}

	// 保存全局与分库快照（毫秒级轻量表，不存 46 万行全量明细）
	libCounts := make([]LibraryCount, 0, len(validFolders))
	for _, vf := range validFolders {
		libCounts = append(libCounts, LibraryCount{Name: strings.TrimSpace(vf.Name)})
	}
	libCountMu := sync.Mutex{}
	libCountMap := map[string]*LibraryCount{}
	for i := range libCounts {
		libCountMap[libCounts[i].Name] = &libCounts[i]
	}

	var (
		scrapeRes     AnalysisResult
		dupRes        AnalysisResult
		orphanRes     AnalysisResult
		usedFS        bool
		movieCache    []MediaItem
		movieCacheMu  sync.Mutex
		seriesIndex   = newSeriesLookupIndex()
		scrapeDur     time.Duration
		dupDur        time.Duration
		orphanDur     time.Duration
	)

	scrapeExcludedLibs := a.scrapeExcludedLibrariesSet()
	excludedLibs := a.excludedLibrariesSet()
	orphanExcludedLibs := a.orphanExcludedLibrariesSet()

	// 2. 刮削异常极速直扫（仅拉 Movie,Series，跳过 43 万 Episode；若 mode=="all" 则同时缓存 Movie 供重复检测复用，避免重复拉取！）
	if mode == "all" || mode == "scrape" {
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Phase = "scrape"
		a.syncMgr.state.CurrentLibrary = "并发直扫电影与剧集元数据"
		a.syncMgr.mu.Unlock()
		reportProgress(10)

		var anomaliesMu sync.Mutex
		var anomalies []ScrapeAnomaly
		var totalScrapeScanned atomic.Int64

		scanFolderScrape := func(vf VirtualFolder) error {
			libID := vf.EffectiveID()
			libName := strings.TrimSpace(vf.Name)
			if scrapeExcludedLibs[libName] {
				return nil
			}
			return client.StreamItems(ctx, libID, "Movie,Series", func(raw []hostMediaItem, _ int) error {
				localAnom := make([]ScrapeAnomaly, 0)
				localMovies := make([]MediaItem, 0)
				var mvCnt, srCnt int64
				for _, it := range raw {
					if it.ID == "" {
						continue
					}
					m := it.toMediaItem(libID, libName, nowStamp)
					if m.Type != "Movie" && m.Type != "Series" {
						continue
					}
					if m.Type == "Movie" {
						mvCnt++
						if mode == "all" {
							localMovies = append(localMovies, m)
						}
					} else if m.Type == "Series" {
						srCnt++
						if mode == "all" {
							seriesIndex.add(m.ItemID, m.Path, providerID(m.ProviderIDs, "Tmdb"))
						}
					}
					missingPoster := !m.HasPoster
					hasTmdb := providerID(m.ProviderIDs, "Tmdb") != ""
					hasImdb := providerID(m.ProviderIDs, "Imdb") != ""
					if missingPoster || (!hasTmdb && !hasImdb) {
						localAnom = append(localAnom, ScrapeAnomaly{
							ItemID:          m.ItemID,
							Name:            m.Name,
							Type:            m.Type,
							MissingPoster:   missingPoster,
							MissingProvider: !hasTmdb && !hasImdb,
							Path:            m.Path,
							LibraryName:     libName,
							CreatedAt:       nowStamp,
						})
					}
				}
				totalScrapeScanned.Add(int64(len(raw)))
				updateProcessed(int64(len(raw)), libName)

				if len(localAnom) > 0 {
					anomaliesMu.Lock()
					anomalies = append(anomalies, localAnom...)
					anomaliesMu.Unlock()
				}
				if len(localMovies) > 0 {
					movieCacheMu.Lock()
					movieCache = append(movieCache, localMovies...)
					movieCacheMu.Unlock()
				}
				if libName != "" {
					libCountMu.Lock()
					if lc := libCountMap[libName]; lc != nil {
						lc.Movies += mvCnt
						lc.Series += srCnt
						lc.Total += mvCnt + srCnt
					}
					libCountMu.Unlock()
				}
				return nil
			})
		}

		if err := runFoldersConcurrent(ctx, validFolders, scanConcurrency, scanFolderScrape); err != nil {
			return finishErr(fmt.Errorf("刮削异常直扫失败: %w", err))
		}
		if err := a.store.replaceScrapeAnomalies(anomalies); err != nil {
			return finishErr(fmt.Errorf("写入刮削异常失败: %w", err))
		}
		scrapeRes = AnalysisResult{
			TotalScanned: int(totalScrapeScanned.Load()),
			AnomalyCount: len(anomalies),
		}
		scrapeDur = time.Since(started)
		_ = a.store.InsertScanLog("scrape_anomaly", "ok", scrapeRes.TotalScanned, scrapeRes.AnomalyCount,
			fmt.Sprintf("极速直扫电影/剧集，耗时 %.1fs", scrapeDur.Seconds()), a.clk.nowStamp())
		reportProgress(45)
	}

	// 3. 重复媒体极速直扫（电影 API 并发直扫 + 剧集优先容器挂载 STRM 目录直扫，不可读时自动回退并发 API）
	if mode == "all" || mode == "duplicate" {
		dupStart := time.Now()
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Phase = "duplicate"
		a.syncMgr.state.CurrentLibrary = "直扫重复电影与挂载 STRM 剧集"
		a.syncMgr.mu.Unlock()

		// 3a. 若单独运行重复扫描，先并发拉取 Movie（跳过已排除的媒体库）
		fetchMovieFolder := func(vf VirtualFolder) error {
			if strings.EqualFold(vf.CollectionType, "tvshows") {
				return nil
			}
			libID := vf.EffectiveID()
			libName := strings.TrimSpace(vf.Name)
			if excludedLibs[libName] {
				return nil
			}
			return client.StreamItems(ctx, libID, "Movie", func(raw []hostMediaItem, _ int) error {
				local := make([]MediaItem, 0, len(raw))
				for _, it := range raw {
					if it.ID != "" {
						local = append(local, it.toMediaItem(libID, libName, nowStamp))
					}
				}
				updateProcessed(int64(len(local)), libName)
				movieCacheMu.Lock()
				movieCache = append(movieCache, local...)
				movieCacheMu.Unlock()
				if libName != "" && len(local) > 0 {
					libCountMu.Lock()
					if lc := libCountMap[libName]; lc != nil {
						lc.Movies += int64(len(local))
						lc.Total += int64(len(local))
					}
					libCountMu.Unlock()
				}
				return nil
			})
		}
		if mode == "duplicate" {
			if err := runFoldersConcurrent(ctx, validFolders, scanConcurrency, fetchMovieFolder); err != nil {
				return finishErr(fmt.Errorf("直扫电影失败: %w", err))
			}
		} else {
			// mode=="all" 复用 scrape 阶段缓存的电影时，过滤掉查重已排除的媒体库
			if len(excludedLibs) > 0 && len(movieCache) > 0 {
				filtered := movieCache[:0]
				for _, m := range movieCache {
					if !excludedLibs[strings.TrimSpace(m.LibraryName)] {
						filtered = append(filtered, m)
					}
				}
				movieCache = filtered
			}
			// 若有媒体库仅被「刮削异常」排除而未被「重复媒体」排除，补扫其电影用于查重
			if len(scrapeExcludedLibs) > 0 {
				var missingMovieFolders []VirtualFolder
				for _, vf := range validFolders {
					libName := strings.TrimSpace(vf.Name)
					if scrapeExcludedLibs[libName] && !excludedLibs[libName] && !strings.EqualFold(vf.CollectionType, "tvshows") {
						missingMovieFolders = append(missingMovieFolders, vf)
					}
				}
				if len(missingMovieFolders) > 0 {
					if err := runFoldersConcurrent(ctx, missingMovieFolders, scanConcurrency, fetchMovieFolder); err != nil {
						return finishErr(fmt.Errorf("补扫电影失败: %w", err))
					}
				}
			}
		}

		var allDups []DuplicateMedia
		var dupsMu sync.Mutex
		var dupScanned atomic.Int64
		dupScanned.Add(int64(len(movieCache)))
		crossLib := a.crossLibraryDedup()

		movieDups := detectDuplicateMovies(movieCache, nowStamp, crossLib)
		allDups = append(allDups, movieDups...)
		movieCache = nil

		// 3b. 剧集单集：优先直扫挂载目录（极速！），目录不可读时自动回退 API；跳过已排除媒体库
		var fsUsedAtomic atomic.Bool
		var allFSFiles []fsMediaFile
		var fsFilesMu sync.Mutex

		err := runFoldersConcurrent(ctx, validFolders, scanConcurrency, func(vf VirtualFolder) error {
			if strings.EqualFold(vf.CollectionType, "movies") {
				return nil
			}
			libID := vf.EffectiveID()
			libName := strings.TrimSpace(vf.Name)
			if excludedLibs[libName] {
				return nil
			}

			var readableRoots []string
			for _, loc := range vf.Locations {
				if isReadableDir(loc) {
					readableRoots = append(readableRoots, loc)
				}
			}

			if len(readableRoots) > 0 {
				fsUsedAtomic.Store(true)
				a.syncMgr.mu.Lock()
				a.syncMgr.state.Engine = "fs+api"
				a.syncMgr.mu.Unlock()

				files, err := walkLibraryEpisodesFS(ctx, readableRoots, libName, func(delta int) {
					updateProcessed(int64(delta), libName+" (本地直扫)")
				})
				if err != nil {
					return err
				}
				dupScanned.Add(int64(len(files)))

				if libName != "" {
					libCountMu.Lock()
					if lc := libCountMap[libName]; lc != nil {
						lc.Episodes += int64(len(files))
						lc.Total += int64(len(files))
					}
					libCountMu.Unlock()
				}
				if len(files) > 0 {
					fsFilesMu.Lock()
					allFSFiles = append(allFSFiles, files...)
					fsFilesMu.Unlock()
				}
				return nil
			}

			// 回退：挂载目录不可读，使用宿主回环接口拉取该库单集
			bySeries := make(map[string][]MediaItem)
			seriesNames := make(map[string]string)
			var epCnt int64
			err := client.StreamItems(ctx, libID, "Episode", func(raw []hostMediaItem, _ int) error {
				for _, it := range raw {
					if it.ID == "" || it.SeriesID == "" {
						continue
					}
					m := it.toMediaItem(libID, libName, nowStamp)
					bySeries[m.SeriesID] = append(bySeries[m.SeriesID], m)
					if m.SeriesName != "" && seriesNames[m.SeriesID] == "" {
						seriesNames[m.SeriesID] = m.SeriesName
					}
				}
				epCnt += int64(len(raw))
				dupScanned.Add(int64(len(raw)))
				updateProcessed(int64(len(raw)), libName)
				return nil
			})
			if err != nil {
				return err
			}
			if libName != "" {
				libCountMu.Lock()
				if lc := libCountMap[libName]; lc != nil {
					lc.Episodes += epCnt
					lc.Total += epCnt
				}
				libCountMu.Unlock()
			}
			var localDups []DuplicateMedia
			for sid, eps := range bySeries {
				localDups = append(localDups, detectDuplicateSeriesEpisodes(eps, seriesNames[sid], nowStamp)...)
			}
			if len(localDups) > 0 {
				dupsMu.Lock()
				allDups = append(allDups, localDups...)
				dupsMu.Unlock()
			}
			return nil
		})
		if err != nil {
			return finishErr(fmt.Errorf("重复媒体直扫失败: %w", err))
		}
		usedFS = fsUsedAtomic.Load()

		// 汇总所有本地直扫到的剧集文件，按 crossLibraryDedup 开关执行同库或跨库查重并按需反查 Nova
		if len(allFSFiles) > 0 {
			fsGroups := groupFSDuplicateEpisodes(allFSFiles, crossLib)
			allFSFiles = nil
			if len(fsGroups) > 0 {
				a.syncMgr.mu.Lock()
				a.syncMgr.state.Phase = "resolve"
				a.syncMgr.state.CurrentLibrary = fmt.Sprintf("反查 %d 组重复剧集 ID 与体积", len(fsGroups))
				a.syncMgr.mu.Unlock()
				resolved := resolveFSDuplicatesWithNova(ctx, client, fsGroups, seriesIndex, nowStamp, func(done, total int) {
					a.syncMgr.mu.Lock()
					a.syncMgr.state.CurrentLibrary = fmt.Sprintf("反查重复剧集 (%d/%d 部)", done, total)
					a.syncMgr.mu.Unlock()
				})
				if len(resolved) > 0 {
					allDups = append(allDups, resolved...)
				}
			}
		}
		reportProgress(82)

		// 3c. 为尚未获取到精确文件大小的重复项按需补查 MediaSources[0].Size
		needSizeIDs := make([]string, 0)
		seenID := map[string]struct{}{}
		for _, d := range allDups {
			if d.FileSize == 0 && d.ItemID != "" && validateItemID(d.ItemID) == nil {
				if _, ok := seenID[d.ItemID]; !ok {
					seenID[d.ItemID] = struct{}{}
					needSizeIDs = append(needSizeIDs, d.ItemID)
				}
			}
		}
		if len(needSizeIDs) > 0 {
			if len(needSizeIDs) > maxEnrichSizeItems {
				needSizeIDs = needSizeIDs[:maxEnrichSizeItems]
			}
			if sizes, err := client.FetchItemSizes(ctx, needSizeIDs); err == nil && len(sizes) > 0 {
				for i := range allDups {
					if sz, ok := sizes[allDups[i].ItemID]; ok && sz > 0 {
						allDups[i].FileSize = sz
					}
				}
			}
		}

		if err := a.store.replaceDuplicates(allDups); err != nil {
			return finishErr(fmt.Errorf("写入重复媒体失败: %w", err))
		}

		groupSet := map[string]struct{}{}
		for _, d := range allDups {
			groupSet[d.GroupKey] = struct{}{}
		}
		dupRes = AnalysisResult{
			TotalScanned: int(dupScanned.Load()),
			AnomalyCount: len(allDups),
			GroupCount:   len(groupSet),
		}
		engineLabel := "回环并发直扫"
		if usedFS {
			engineLabel = "挂载目录极速直扫 + Nova 反查"
		}
		dupDur = time.Since(dupStart)
		_ = a.store.InsertScanLog("duplicate_media", "ok", dupRes.TotalScanned, dupRes.GroupCount,
			fmt.Sprintf("%s，耗时 %.1fs", engineLabel, dupDur.Seconds()), a.clk.nowStamp())
		reportProgress(85)
	}

	// 3.5 STRM 残留附属文件极速直扫（仅遍历可读的容器挂载目录）
	if mode == "all" || mode == "orphan" {
		orphanStart := time.Now()
		a.syncMgr.mu.Lock()
		a.syncMgr.state.Phase = "orphan"
		a.syncMgr.state.CurrentLibrary = "直扫挂载 STRM 目录残留附属文件"
		a.syncMgr.mu.Unlock()

		targets, allRootSet, unreadableRoots := buildOrphanScanPlan(validFolders, orphanExcludedLibs)
		if len(targets) == 0 {
			if mode == "orphan" {
				return finishErr(fmt.Errorf("未检测到可读的容器挂载媒体目录（不可读路径 %d 个），请确认媒体目录已挂载且插件有读取权限", unreadableRoots))
			}
		} else {
			usedFS = true
			a.syncMgr.mu.Lock()
			a.syncMgr.state.Engine = "fs+api"
			a.syncMgr.mu.Unlock()

			var (
				orphansMu    sync.Mutex
				allOrphans   []OrphanFile
				seenPath     = map[string]struct{}{}
				totalDirs    atomic.Int64
				totalStrms   atomic.Int64
				totalFiles   atomic.Int64
			)

			if err := runOrphanTargetsConcurrent(ctx, targets, scanConcurrency, func(t orphanRootTarget) error {
				res, err := scanOrphanRootFS(ctx, t, allRootSet, nowStamp, a.clk, func(dirsDelta, filesDelta int) {
					dCur := totalDirs.Add(int64(dirsDelta))
					if mode == "orphan" {
						updateProcessed(int64(filesDelta), fmt.Sprintf("%s · 已扫 %d 目录", t.LibraryName, dCur))
					} else {
						a.syncMgr.mu.Lock()
						a.syncMgr.state.CurrentLibrary = fmt.Sprintf("%s · 已扫 %d 目录", t.LibraryName, dCur)
						a.syncMgr.mu.Unlock()
					}
				})
				if err != nil {
					return err
				}
				totalStrms.Add(int64(res.ScannedStrms))
				totalFiles.Add(int64(res.ScannedFiles))
				if len(res.Orphans) > 0 {
					orphansMu.Lock()
					for _, it := range res.Orphans {
						clean := filepath.Clean(it.Path)
						if _, dup := seenPath[clean]; dup {
							continue
						}
						seenPath[clean] = struct{}{}
						allOrphans = append(allOrphans, it)
					}
					orphansMu.Unlock()
				}
				return nil
			}); err != nil {
				return finishErr(fmt.Errorf("STRM 残留文件直扫失败: %w", err))
			}

			if err := a.store.replaceOrphanFiles(allOrphans); err != nil {
				return finishErr(fmt.Errorf("写入 STRM 残留文件结果失败: %w", err))
			}
			orphanRes = AnalysisResult{
				TotalScanned: int(totalFiles.Load()),
				AnomalyCount: len(allOrphans),
			}
			orphanDur = time.Since(orphanStart)
			_ = a.store.InsertScanLog("orphan_files", "ok", orphanRes.TotalScanned, orphanRes.AnomalyCount,
				fmt.Sprintf("直扫 %d 个目录（%d 个 STRM），耗时 %.1fs", totalDirs.Load(), totalStrms.Load(), orphanDur.Seconds()), a.clk.nowStamp())
		}
		reportProgress(95)
	}

	// 4. 更新轻量快照（局部扫描或排除媒体库时保留未扫描维度的分库计数，避免清零）
	if mode != "orphan" {
		if prev, err := a.store.CacheStats(); err == nil && len(prev.Libraries) > 0 {
			prevMap := map[string]LibraryCount{}
			for _, pl := range prev.Libraries {
				prevMap[pl.Name] = pl
			}
			for i := range libCounts {
				name := libCounts[i].Name
				old, ok := prevMap[name]
				if !ok {
					continue
				}
				if (mode == "scrape" || excludedLibs[name]) && libCounts[i].Episodes == 0 {
					libCounts[i].Episodes = old.Episodes
				}
				if mode == "duplicate" || scrapeExcludedLibs[name] {
					if libCounts[i].Movies == 0 {
						libCounts[i].Movies = old.Movies
					}
					if libCounts[i].Series == 0 {
						libCounts[i].Series = old.Series
					}
				}
				libCounts[i].Total = libCounts[i].Movies + libCounts[i].Series + libCounts[i].Episodes
			}
		}
		_ = a.store.SaveSnapshot(counts, libCounts, a.clk.nowStamp())
	}

	durMs := time.Since(started).Milliseconds()
	doneAt := a.clk.nowStamp()
	engine := "api"
	if usedFS {
		engine = "fs+api"
	}

	var summary string
	switch mode {
	case "scrape":
		summary = fmt.Sprintf("直扫 %d 条电影/剧集，发现 %d 条刮削异常（%.1fs）", scrapeRes.TotalScanned, scrapeRes.AnomalyCount, float64(durMs)/1000)
	case "duplicate":
		summary = fmt.Sprintf("直扫 %d 条媒体，发现 %d 组重复（%.1fs）", dupRes.TotalScanned, dupRes.GroupCount, float64(durMs)/1000)
	case "orphan":
		summary = fmt.Sprintf("直扫 %d 个附属文件，发现 %d 个 STRM 残留文件（%.1fs）", orphanRes.TotalScanned, orphanRes.AnomalyCount, float64(durMs)/1000)
	default:
		summary = fmt.Sprintf("极速巡检完成：刮削 %d（%.1fs）、重复 %d 组（%.1fs）、残留 %d（%.1fs），总耗时 %.1fs",
			scrapeRes.AnomalyCount, scrapeDur.Seconds(),
			dupRes.GroupCount, dupDur.Seconds(),
			orphanRes.AnomalyCount, orphanDur.Seconds(),
			float64(durMs)/1000)
	}
	_ = a.store.InsertScanLog("sync", "ok", int(processed.Load()), scrapeRes.AnomalyCount+dupRes.GroupCount+orphanRes.AnomalyCount, summary, doneAt)

	a.syncMgr.mu.Lock()
	a.syncMgr.state.Running = false
	a.syncMgr.state.Engine = engine
	a.syncMgr.state.Phase = "done"
	a.syncMgr.state.CurrentLibrary = ""
	a.syncMgr.state.DurationMs = durMs
	a.syncMgr.state.FinishedAt = doneAt
	a.syncMgr.state.LastError = ""
	a.syncMgr.state.DirtySinceEvent = false
	a.syncMgr.cancel = nil
	a.syncMgr.mu.Unlock()

	reportProgress(100)
	if h != nil {
		h.Info("NovaForge 极速巡检完成", "mode", mode, "engine", engine, "durationMs", durMs,
			"anomalies", scrapeRes.AnomalyCount, "duplicateGroups", dupRes.GroupCount)
	}
	return summary, nil
}

// seriesLookupIndex 缓存刮削阶段拉取到的 Series（按路径与 TMDB ID 索引），
// 供全量巡检的重复剧集反查阶段 O(1) 命中 SeriesID，彻底消除 FindSeriesByTMDB / FindSeriesByName 额外 HTTP 与全文检索。
type seriesLookupIndex struct {
	mu     sync.RWMutex
	byPath map[string][]string
	byTMDB map[string][]hostMediaItem
}

func newSeriesLookupIndex() *seriesLookupIndex {
	return &seriesLookupIndex{
		byPath: make(map[string][]string),
		byTMDB: make(map[string][]hostMediaItem),
	}
}

func (idx *seriesLookupIndex) add(id, path, tmdbID string) {
	if idx == nil || id == "" {
		return
	}
	cleanPath := ""
	if strings.TrimSpace(path) != "" {
		cleanPath = filepath.Clean(path)
	}
	idx.mu.Lock()
	if cleanPath != "" {
		idx.byPath[cleanPath] = append(idx.byPath[cleanPath], id)
	}
	if tmdbID != "" {
		idx.byTMDB[tmdbID] = append(idx.byTMDB[tmdbID], hostMediaItem{ID: id, Path: cleanPath})
	}
	idx.mu.Unlock()
}

func (idx *seriesLookupIndex) match(dirs map[string]struct{}, tmdbID string) []string {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	seen := map[string]struct{}{}
	var out []string
	addID := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for d := range dirs {
		for _, id := range idx.byPath[d] {
			addID(id)
		}
	}
	if tmdbID != "" {
		for _, c := range idx.byTMDB[tmdbID] {
			addID(c.ID)
		}
	}
	return out
}

// resolveFSDuplicatesWithNova 仅针对文件系统检出的重复剧集，按剧并发反查 NovaEmby 真实 ItemId 与文件大小。
// 优先复用 seriesIdx 内存索引（零额外查剧 HTTP），未命中时再回退宿主接口。
func resolveFSDuplicatesWithNova(ctx context.Context, client *novaClient, fsGroups map[string][]fsMediaFile, seriesIdx *seriesLookupIndex, createdAt string, onProgress func(done, total int)) []DuplicateMedia {
	type seriesEntry struct {
		sKey   string
		name   string
		tmdbID string
		dirs   map[string]struct{}
		groups map[string][]fsMediaFile
	}
	seriesMap := map[string]*seriesEntry{}
	for key, files := range fsGroups {
		if len(files) < 2 {
			continue
		}
		sKey := files[0].SeriesKey
		if sKey == "" {
			sKey = "dir:" + files[0].SeriesDir
		}
		entry := seriesMap[sKey]
		if entry == nil {
			entry = &seriesEntry{
				sKey:   sKey,
				name:   files[0].SeriesName,
				tmdbID: files[0].SeriesTMDB,
				dirs:   map[string]struct{}{},
				groups: map[string][]fsMediaFile{},
			}
			seriesMap[sKey] = entry
		}
		for _, f := range files {
			entry.dirs[filepath.Clean(f.SeriesDir)] = struct{}{}
		}
		entry.groups[key] = files
	}

	entries := make([]*seriesEntry, 0, len(seriesMap))
	for _, e := range seriesMap {
		entries = append(entries, e)
	}
	totalSeries := len(entries)
	if totalSeries == 0 {
		return nil
	}

	var (
		outMu sync.Mutex
		out   []DuplicateMedia
		done  atomic.Int64
		wg    sync.WaitGroup
		sem   = make(chan struct{}, scanConcurrency)
	)

	for _, info := range entries {
		if ctx.Err() != nil {
			break
		}
		info := info
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() {
				<-sem
				cur := int(done.Add(1))
				if onProgress != nil {
					onProgress(cur, totalSeries)
				}
			}()
			if ctx.Err() != nil {
				return
			}
			// 优先 O(1) 命中 scrape 阶段已缓存的 Series 索引，彻底省去 FindSeries HTTP 与模糊搜索
			matchedSeriesIDs := seriesIdx.match(info.dirs, info.tmdbID)

			if len(matchedSeriesIDs) == 0 {
				var candidates []hostMediaItem
				if info.tmdbID != "" {
					candidates, _ = client.FindSeriesByTMDB(ctx, info.tmdbID)
				}
				if len(candidates) == 0 && info.name != "" {
					candidates, _ = client.FindSeriesByName(ctx, info.name)
				}

				// 匹配所有命中的 Series（同一 TMDB 跨多目录时全部拉取）
				for _, c := range candidates {
					if c.ID == "" {
						continue
					}
					cPath := filepath.Clean(c.Path)
					if _, ok := info.dirs[cPath]; ok {
						matchedSeriesIDs = append(matchedSeriesIDs, c.ID)
						continue
					}
					for d := range info.dirs {
						if cPath != "" && (strings.HasPrefix(d, cPath+string(filepath.Separator)) || strings.HasPrefix(cPath, d+string(filepath.Separator))) {
							matchedSeriesIDs = append(matchedSeriesIDs, c.ID)
							break
						}
					}
				}
				if len(matchedSeriesIDs) == 0 && len(candidates) > 0 {
					for _, c := range candidates {
						if c.ID != "" {
							matchedSeriesIDs = append(matchedSeriesIDs, c.ID)
						}
					}
				}
			}

			epByPath := map[string]hostMediaItem{}
			for _, sid := range matchedSeriesIDs {
				if eps, err := client.SeriesEpisodesWithSize(ctx, sid); err == nil {
					for _, ep := range eps {
						if ep.Path != "" {
							epByPath[filepath.Clean(ep.Path)] = ep
						}
					}
				}
			}

			primarySeriesID := ""
			if len(matchedSeriesIDs) > 0 {
				primarySeriesID = matchedSeriesIDs[0]
			}

			var localOut []DuplicateMedia
			for key, files := range info.groups {
				prefix := "series:" + info.sKey + ":"
				seasonEp := strings.TrimPrefix(key, prefix)
				groupName := strings.TrimSpace(info.name + " " + seasonEp)
				groupKey := key
				if primarySeriesID != "" {
					groupKey = "series:" + primarySeriesID + ":" + seasonEp
				}
				matched := make([]DuplicateMedia, 0, len(files))
				for _, f := range files {
					if ep, ok := epByPath[filepath.Clean(f.Path)]; ok && ep.ID != "" {
						sz := ep.effectiveSize()
						if sz == 0 {
							sz = f.FileSize
						}
						matched = append(matched, DuplicateMedia{
							GroupKey:    groupKey,
							GroupName:   groupName,
							ItemID:      ep.ID,
							Name:        ep.Name,
							Type:        "Episode",
							Path:        ep.Path,
							LibraryName: f.LibraryName,
							FileSize:    sz,
							Width:       ep.Width,
							Height:      ep.Height,
							CreatedAt:   createdAt,
						})
					}
				}
				if len(matched) >= 2 {
					localOut = append(localOut, matched...)
				}
			}
			if len(localOut) > 0 {
				outMu.Lock()
				out = append(out, localOut...)
				outMu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

func runFoldersConcurrent(ctx context.Context, folders []VirtualFolder, concurrency int, fn func(VirtualFolder) error) error {
	if len(folders) == 0 {
		return nil
	}
	if concurrency < 1 {
		concurrency = 1
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	for _, vf := range folders {
		if ctx.Err() != nil {
			break
		}
		vf := vf
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(vf); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func runOrphanTargetsConcurrent(ctx context.Context, targets []orphanRootTarget, concurrency int, fn func(orphanRootTarget) error) error {
	if len(targets) == 0 {
		return nil
	}
	if concurrency < 1 {
		concurrency = 1
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	for _, t := range targets {
		if ctx.Err() != nil {
			break
		}
		t := t
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(t); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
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
		if a.effectivePrefs().AutoAnalyzeOnScan {
			a.syncMgr.mu.Lock()
			canRun := !a.syncMgr.state.Running && time.Since(a.syncMgr.lastAutoSync) >= autoScanCooldown
			if canRun {
				a.syncMgr.lastAutoSync = time.Now()
			}
			a.syncMgr.mu.Unlock()
			if canRun {
				_, _ = a.startBackgroundScan(h, "all")
			}
		}
	case "metadata.item_ready", "library.created", "library.updated", "library.deleted":
		a.syncMgr.markDirty()
	}
}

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

// DeleteFailureDetail 记录单条删除失败的原因，供前端展示清晰提示（如 409 多版本冲突）。
type DeleteFailureDetail struct {
	ItemID string `json:"itemId"`
	Error  string `json:"error"`
}

const hostBatchDeleteLimit = 500

// deleteItemsSmart 结合 NovaEmby 0.17.79 批量删除（单批上限 500、缺失 ID 幂等跳过）与单条智能删除（支持 409 按 MediaSourceId 精准单删）。
// 若宿主不支持批量 JSON 体或批内触发 409/部分错误，自动无缝降级到受控并发的逐条 DeleteItemSmart，确保单条异常不拖垮整批。
// 若宿主返回 401/403 鉴权或权限错误，直接快速失败，避免对整批条目发起无意义的逐条重试。
func deleteItemsSmart(ctx context.Context, client *novaClient, ids []string, pathByID map[string]string, concurrency int) (succeeded []string, failed []string, details []DeleteFailureDetail) {
	succeeded = []string{}
	failed = []string{}
	details = []DeleteFailureDetail{}
	if len(ids) == 0 {
		return succeeded, failed, details
	}
	if len(ids) == 1 {
		id := ids[0]
		if err := client.DeleteItemSmart(ctx, id, pathByID[id]); err != nil {
			return succeeded, []string{id}, []DeleteFailureDetail{{ItemID: id, Error: err.Error()}}
		}
		return []string{id}, failed, details
	}

	for start := 0; start < len(ids); start += hostBatchDeleteLimit {
		end := start + hostBatchDeleteLimit
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			for _, id := range chunk {
				failed = append(failed, id)
				details = append(details, DeleteFailureDetail{ItemID: id, Error: "删除超时或已取消"})
			}
			continue
		}
		err := client.DeleteItemsBatch(ctx, chunk)
		if err == nil {
			succeeded = append(succeeded, chunk...)
			continue
		}
		if isHostAuthError(err) {
			// 401/403 属于整批鉴权/权限错误，直接快速失败，避免逐条打爆宿主
			for _, id := range ids[start:] {
				failed = append(failed, id)
				details = append(details, DeleteFailureDetail{ItemID: id, Error: err.Error()})
			}
			return succeeded, failed, details
		}
		// 批量失败（如旧版宿主不支持 JSON 体、或批内含 409 同目录多版本需按 MediaSourceId 单删）-> 自动降级逐条智能删除
		okPart, failPart, detPart := deleteConcurrentDetailed(ctx, chunk, concurrency, func(c context.Context, id string) error {
			return client.DeleteItemSmart(c, id, pathByID[id])
		})
		succeeded = append(succeeded, okPart...)
		failed = append(failed, failPart...)
		details = append(details, detPart...)
	}
	return succeeded, failed, details
}

func deleteConcurrentDetailed(ctx context.Context, ids []string, concurrency int, fn func(context.Context, string) error) (succeeded []string, failed []string, details []DeleteFailureDetail) {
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
			details = append(details, DeleteFailureDetail{ItemID: id, Error: "删除超时或已取消"})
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
				details = append(details, DeleteFailureDetail{ItemID: id, Error: err.Error()})
				mu.Unlock()
				return
			}
			mu.Lock()
			succeeded = append(succeeded, id)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return succeeded, failed, details
}
