package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

type store struct {
	db   *sql.DB
	path string
}

func openStore(dataDir string) (*store, error) {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	dbPath := filepath.Join(dataDir, "novaforge.db")
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &store{db: db, path: dbPath}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS media_cache (
			item_id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			has_poster INTEGER NOT NULL DEFAULT 0,
			path TEXT NOT NULL DEFAULT '',
			provider_ids TEXT NOT NULL DEFAULT '{}',
			file_size INTEGER NOT NULL DEFAULT 0,
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			index_number INTEGER NOT NULL DEFAULT 0,
			parent_index_number INTEGER NOT NULL DEFAULT 0,
			series_id TEXT NOT NULL DEFAULT '',
			series_name TEXT NOT NULL DEFAULT '',
			library_id TEXT NOT NULL DEFAULT '',
			library_name TEXT NOT NULL DEFAULT '',
			date_last_saved TEXT NOT NULL DEFAULT '',
			cached_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_media_cache_type ON media_cache(type)`,
		`CREATE INDEX IF NOT EXISTS idx_media_cache_series ON media_cache(type, series_id)`,
		`CREATE INDEX IF NOT EXISTS idx_media_cache_lib ON media_cache(library_name)`,

		`CREATE TABLE IF NOT EXISTS scrape_anomalies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			item_id TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			missing_poster INTEGER NOT NULL DEFAULT 0,
			missing_provider INTEGER NOT NULL DEFAULT 0,
			path TEXT NOT NULL DEFAULT '',
			library_name TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scrape_type ON scrape_anomalies(type)`,
		`CREATE INDEX IF NOT EXISTS idx_scrape_lib ON scrape_anomalies(library_name)`,
		`CREATE INDEX IF NOT EXISTS idx_scrape_flags ON scrape_anomalies(missing_poster, missing_provider)`,

		`CREATE TABLE IF NOT EXISTS duplicate_media (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_key TEXT NOT NULL,
			group_name TEXT NOT NULL,
			item_id TEXT NOT NULL,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			path TEXT NOT NULL DEFAULT '',
			library_name TEXT NOT NULL DEFAULT '',
			file_size INTEGER NOT NULL DEFAULT 0,
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_dup_group ON duplicate_media(group_key)`,
		`CREATE INDEX IF NOT EXISTS idx_dup_item ON duplicate_media(item_id)`,
		`CREATE INDEX IF NOT EXISTS idx_dup_type ON duplicate_media(type)`,
		`CREATE INDEX IF NOT EXISTS idx_dup_lib ON duplicate_media(library_name)`,

		`CREATE TABLE IF NOT EXISTS orphan_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			path TEXT NOT NULL UNIQUE,
			dir TEXT NOT NULL DEFAULT '',
			file_name TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			ext TEXT NOT NULL DEFAULT '',
			library_name TEXT NOT NULL DEFAULT '',
			file_size INTEGER NOT NULL DEFAULT 0,
			mod_time TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_orphan_cat ON orphan_files(category)`,
		`CREATE INDEX IF NOT EXISTS idx_orphan_lib ON orphan_files(library_name)`,
		`CREATE INDEX IF NOT EXISTS idx_orphan_dir ON orphan_files(dir)`,

		`CREATE TABLE IF NOT EXISTS library_snapshot (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			movie_count INTEGER NOT NULL DEFAULT 0,
			series_count INTEGER NOT NULL DEFAULT 0,
			episode_count INTEGER NOT NULL DEFAULT 0,
			libraries_json TEXT NOT NULL DEFAULT '[]',
			updated_at TEXT NOT NULL DEFAULT ''
		)`,

		`CREATE TABLE IF NOT EXISTS plugin_prefs (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			prefs_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL DEFAULT ''
		)`,

		`CREATE TABLE IF NOT EXISTS scan_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			module TEXT NOT NULL,
			status TEXT NOT NULL,
			total_scanned INTEGER NOT NULL DEFAULT 0,
			anomaly_count INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			finished_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scan_logs_mod ON scan_logs(module, id DESC)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("初始化数据库表失败: %w", err)
		}
	}
	// 兼容旧版数据库平滑补充 width / height 列
	_, _ = s.db.Exec(`ALTER TABLE duplicate_media ADD COLUMN width INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE duplicate_media ADD COLUMN height INTEGER NOT NULL DEFAULT 0`)
	return nil
}

// PruneStaleMediaCache 在全量同步成功后清理本次未出现的陈旧条目，避免同步中途失败导致缓存被清空。
func (s *store) PruneStaleMediaCache(syncStamp string) error {
	_, err := s.db.Exec(`DELETE FROM media_cache WHERE cached_at != ?`, syncStamp)
	return err
}

// ClearAll 清空所有本地扫描结果与快照（不删日志），并压缩 SQLite 回收磁盘空间。
func (s *store) ClearAll() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, tbl := range []string{"media_cache", "library_snapshot", "scrape_anomalies", "duplicate_media", "orphan_files"} {
		if _, err := tx.Exec("DELETE FROM " + tbl); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.db.Exec(`VACUUM`)
	return nil
}

// LoadPrefs 读取本地保存的偏好设置；未保存过时返回 found=false。
func (s *store) LoadPrefs() (PluginPrefs, bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT prefs_json FROM plugin_prefs WHERE id = 1`).Scan(&raw)
	if err == sql.ErrNoRows {
		return PluginPrefs{}, false, nil
	}
	if err != nil {
		return PluginPrefs{}, false, err
	}
	var p PluginPrefs
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return PluginPrefs{}, false, err
	}
	if p.ExcludedLibraries == nil {
		p.ExcludedLibraries = []string{}
	}
	if p.ScrapeExcludedLibraries == nil {
		p.ScrapeExcludedLibraries = []string{}
	}
	if p.OrphanExcludedLibraries == nil {
		p.OrphanExcludedLibraries = []string{}
	}
	return p, true, nil
}

// SavePrefs 保存页面可编辑的偏好设置到本地 SQLite。
func (s *store) SavePrefs(p PluginPrefs, updatedAt string) error {
	if p.ExcludedLibraries == nil {
		p.ExcludedLibraries = []string{}
	}
	if p.ScrapeExcludedLibraries == nil {
		p.ScrapeExcludedLibraries = []string{}
	}
	if p.OrphanExcludedLibraries == nil {
		p.OrphanExcludedLibraries = []string{}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO plugin_prefs (id, prefs_json, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET prefs_json=excluded.prefs_json, updated_at=excluded.updated_at`,
		string(b), updatedAt)
	return err
}

// SaveSnapshot 保存宿主实时统计与各媒体库轻量计数快照（极小体积，避免存储 46 万行全量明细）。
func (s *store) SaveSnapshot(counts ItemCounts, libs []LibraryCount, updatedAt string) error {
	if libs == nil {
		libs = []LibraryCount{}
	}
	b, err := json.Marshal(libs)
	if err != nil {
		b = []byte("[]")
	}
	_, err = s.db.Exec(`INSERT INTO library_snapshot (id, movie_count, series_count, episode_count, libraries_json, updated_at)
		VALUES (1, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			movie_count=excluded.movie_count,
			series_count=excluded.series_count,
			episode_count=excluded.episode_count,
			libraries_json=excluded.libraries_json,
			updated_at=excluded.updated_at`,
		counts.MovieCount, counts.SeriesCount, counts.EpisodeCount, string(b), updatedAt)
	return err
}

// UpsertMediaBatch 批量写入媒体缓存（每页一个事务，保证 40 万+ 条目写入高效且低内存）。
func (s *store) UpsertMediaBatch(items []MediaItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT INTO media_cache (
		item_id, name, type, has_poster, path, provider_ids, file_size, width, height,
		index_number, parent_index_number, series_id, series_name, library_id, library_name,
		date_last_saved, cached_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(item_id) DO UPDATE SET
		name=excluded.name, type=excluded.type, has_poster=excluded.has_poster,
		path=excluded.path, provider_ids=excluded.provider_ids,
		file_size=CASE WHEN excluded.file_size > 0 THEN excluded.file_size ELSE media_cache.file_size END,
		width=excluded.width, height=excluded.height,
		index_number=excluded.index_number, parent_index_number=excluded.parent_index_number,
		series_id=excluded.series_id, series_name=excluded.series_name,
		library_id=excluded.library_id, library_name=excluded.library_name,
		date_last_saved=excluded.date_last_saved, cached_at=excluded.cached_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range items {
		pjson := "{}"
		if len(it.ProviderIDs) > 0 {
			if b, err := json.Marshal(it.ProviderIDs); err == nil {
				pjson = string(b)
			}
		}
		hasPoster := 0
		if it.HasPoster {
			hasPoster = 1
		}
		if _, err := stmt.Exec(
			it.ItemID, it.Name, it.Type, hasPoster, it.Path, pjson,
			it.FileSize, it.Width, it.Height,
			it.IndexNumber, it.ParentIndexNumber, it.SeriesID, it.SeriesName,
			it.LibraryID, it.LibraryName, it.DateLastSaved, it.CachedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CacheStats 优先读取极速直扫后的轻量快照并叠加实时异常/重复计数；无快照时兼容读取旧 media_cache。
func (s *store) CacheStats() (CacheStats, error) {
	st := CacheStats{Libraries: make([]LibraryCount, 0)}

	var libsJSON string
	err := s.db.QueryRow(`SELECT movie_count, series_count, episode_count, libraries_json, updated_at
		FROM library_snapshot WHERE id = 1`).Scan(&st.MovieCount, &st.SeriesCount, &st.EpisodeCount, &libsJSON, &st.LastSyncAt)
	if err == nil {
		st.TotalItems = st.MovieCount + st.SeriesCount + st.EpisodeCount
		if libsJSON != "" {
			_ = json.Unmarshal([]byte(libsJSON), &st.Libraries)
		}
		if st.Libraries == nil {
			st.Libraries = make([]LibraryCount, 0)
		}
	} else {
		row := s.db.QueryRow(`SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN type='Movie' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type='Series' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type='Episode' THEN 1 ELSE 0 END), 0),
			COALESCE(MAX(cached_at), '')
		FROM media_cache`)
		if scanErr := row.Scan(&st.TotalItems, &st.MovieCount, &st.SeriesCount, &st.EpisodeCount, &st.LastSyncAt); scanErr != nil {
			return st, scanErr
		}
		if st.TotalItems > 0 {
			rows, qErr := s.db.Query(`SELECT
				CASE WHEN library_name = '' THEN '未分组' ELSE library_name END AS lib,
				COUNT(*),
				COALESCE(SUM(CASE WHEN type='Movie' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN type='Series' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN type='Episode' THEN 1 ELSE 0 END), 0)
			FROM media_cache
			GROUP BY lib
			ORDER BY COUNT(*) DESC, lib ASC`)
			if qErr == nil {
				for rows.Next() {
					var lc LibraryCount
					if rows.Scan(&lc.Name, &lc.Total, &lc.Movies, &lc.Series, &lc.Episodes) == nil {
						st.Libraries = append(st.Libraries, lc)
					}
				}
				rows.Close()
			}
		}
	}

	libIdx := map[string]int{}
	for i := range st.Libraries {
		st.Libraries[i].AnomalyCount = 0
		st.Libraries[i].DupGroups = 0
		st.Libraries[i].OrphanCount = 0
		libIdx[st.Libraries[i].Name] = i
	}
	ensureLib := func(name string) int {
		if idx, ok := libIdx[name]; ok {
			return idx
		}
		idx := len(st.Libraries)
		st.Libraries = append(st.Libraries, LibraryCount{Name: name})
		libIdx[name] = idx
		return idx
	}

	// 实时补充各库异常数
	if aRows, err := s.db.Query(`SELECT CASE WHEN library_name = '' THEN '未分组' ELSE library_name END AS lib, COUNT(*) FROM scrape_anomalies GROUP BY lib`); err == nil {
		defer aRows.Close()
		for aRows.Next() {
			var lib string
			var cnt int64
			if aRows.Scan(&lib, &cnt) == nil {
				st.Libraries[ensureLib(lib)].AnomalyCount = cnt
			}
		}
	}

	// 实时补充各库重复组数
	if dRows, err := s.db.Query(`SELECT CASE WHEN library_name = '' THEN '未分组' ELSE library_name END AS lib, COUNT(DISTINCT group_key) FROM duplicate_media GROUP BY lib`); err == nil {
		defer dRows.Close()
		for dRows.Next() {
			var lib string
			var cnt int64
			if dRows.Scan(&lib, &cnt) == nil {
				st.Libraries[ensureLib(lib)].DupGroups = cnt
			}
		}
	}

	// 实时补充各库 STRM 残留文件数
	if oRows, err := s.db.Query(`SELECT CASE WHEN library_name = '' THEN '未分组' ELSE library_name END AS lib, COUNT(*) FROM orphan_files GROUP BY lib`); err == nil {
		defer oRows.Close()
		for oRows.Next() {
			var lib string
			var cnt int64
			if oRows.Scan(&lib, &cnt) == nil {
				st.Libraries[ensureLib(lib)].OrphanCount = cnt
			}
		}
	}
	return st, nil
}

// AnalyzeScrapeAnomaliesFromCache 流式扫描缓存中的 Movie 和 Series，重建 scrape_anomalies 表。
func (s *store) AnalyzeScrapeAnomaliesFromCache(nowStamp string) (AnalysisResult, error) {
	rows, err := s.db.Query(`SELECT item_id, name, type, has_poster, path, provider_ids, library_name
		FROM media_cache WHERE type IN ('Movie', 'Series')`)
	if err != nil {
		return AnalysisResult{}, err
	}
	var items []MediaItem
	for rows.Next() {
		var it MediaItem
		var hp int
		var pjson string
		if err := rows.Scan(&it.ItemID, &it.Name, &it.Type, &hp, &it.Path, &pjson, &it.LibraryName); err != nil {
			rows.Close()
			return AnalysisResult{}, err
		}
		it.HasPoster = hp != 0
		it.ProviderIDs = map[string]string{}
		if pjson != "" && pjson != "{}" {
			_ = json.Unmarshal([]byte(pjson), &it.ProviderIDs)
		}
		items = append(items, it)
	}
	rows.Close()

	anomalies := DetectScrapeAnomalies(items, nowStamp)
	if err := s.replaceScrapeAnomalies(anomalies); err != nil {
		return AnalysisResult{}, err
	}
	res := AnalysisResult{
		TotalScanned: len(items),
		AnomalyCount: len(anomalies),
	}
	_ = s.InsertScanLog("scrape_anomaly", "ok", res.TotalScanned, res.AnomalyCount, "基于本地缓存完成刮削异常分析", nowStamp)
	return res, nil
}

func (s *store) replaceScrapeAnomalies(anomalies []ScrapeAnomaly) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM scrape_anomalies`); err != nil {
		return err
	}
	if len(anomalies) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO scrape_anomalies
			(item_id, name, type, missing_poster, missing_provider, path, library_name, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, a := range anomalies {
			mp, mprov := 0, 0
			if a.MissingPoster {
				mp = 1
			}
			if a.MissingProvider {
				mprov = 1
			}
			if _, err := stmt.Exec(a.ItemID, a.Name, a.Type, mp, mprov, a.Path, a.LibraryName, a.CreatedAt); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// AnalyzeDuplicateMediaFromCache 低内存流式分析缓存中的电影与剧集单集重复，重建 duplicate_media 表。
// 返回分析摘要以及重复条目的 item_id 列表（便于后续按需向宿主拉取精准文件大小）。
func (s *store) AnalyzeDuplicateMediaFromCache(nowStamp string) (AnalysisResult, []string, error) {
	totalScanned := 0
	var allDuplicates []DuplicateMedia

	// 1. 电影（通常数万条以内）
	mRows, err := s.db.Query(`SELECT item_id, name, type, path, provider_ids, file_size, width, height, library_name
		FROM media_cache WHERE type = 'Movie'`)
	if err != nil {
		return AnalysisResult{}, nil, err
	}
	var movies []MediaItem
	for mRows.Next() {
		var it MediaItem
		var pjson string
		if err := mRows.Scan(&it.ItemID, &it.Name, &it.Type, &it.Path, &pjson, &it.FileSize, &it.Width, &it.Height, &it.LibraryName); err != nil {
			mRows.Close()
			return AnalysisResult{}, nil, err
		}
		it.ProviderIDs = map[string]string{}
		if pjson != "" && pjson != "{}" {
			_ = json.Unmarshal([]byte(pjson), &it.ProviderIDs)
		}
		movies = append(movies, it)
		totalScanned++
	}
	mRows.Close()
	allDuplicates = append(allDuplicates, detectDuplicateMovies(movies, nowStamp, true)...)
	movies = nil

	// 2. 剧集名称映射（仅 SeriesID -> Name）
	seriesNames := map[string]string{}
	sRows, err := s.db.Query(`SELECT item_id, name FROM media_cache WHERE type = 'Series'`)
	if err != nil {
		return AnalysisResult{}, nil, err
	}
	for sRows.Next() {
		var id, name string
		if sRows.Scan(&id, &name) == nil && id != "" {
			seriesNames[id] = name
			totalScanned++
		}
	}
	sRows.Close()

	// 3. 单集按 series_id 排序流式处理：内存中每次只保留 1 部剧的单集
	eRows, err := s.db.Query(`SELECT item_id, name, type, path, file_size, width, height, index_number, parent_index_number,
		series_id, series_name, library_name
		FROM media_cache WHERE type = 'Episode' ORDER BY series_id ASC`)
	if err != nil {
		return AnalysisResult{}, nil, err
	}
	var curSeriesID string
	var curBatch []MediaItem
	flushSeries := func() {
		if len(curBatch) >= 2 {
			allDuplicates = append(allDuplicates, detectDuplicateSeriesEpisodes(curBatch, seriesNames[curSeriesID], nowStamp)...)
		}
		curBatch = curBatch[:0]
	}
	for eRows.Next() {
		var it MediaItem
		if err := eRows.Scan(
			&it.ItemID, &it.Name, &it.Type, &it.Path, &it.FileSize, &it.Width, &it.Height,
			&it.IndexNumber, &it.ParentIndexNumber, &it.SeriesID, &it.SeriesName, &it.LibraryName,
		); err != nil {
			eRows.Close()
			return AnalysisResult{}, nil, err
		}
		totalScanned++
		if it.SeriesID == "" {
			continue
		}
		if curSeriesID != "" && it.SeriesID != curSeriesID {
			flushSeries()
		}
		curSeriesID = it.SeriesID
		curBatch = append(curBatch, it)
	}
	eRows.Close()
	flushSeries()

	if err := s.replaceDuplicates(allDuplicates); err != nil {
		return AnalysisResult{}, nil, err
	}

	groupSet := map[string]struct{}{}
	needSizeIDs := make([]string, 0, len(allDuplicates))
	seenID := map[string]struct{}{}
	for _, d := range allDuplicates {
		groupSet[d.GroupKey] = struct{}{}
		if d.FileSize == 0 {
			if _, ok := seenID[d.ItemID]; !ok {
				seenID[d.ItemID] = struct{}{}
				needSizeIDs = append(needSizeIDs, d.ItemID)
			}
		}
	}

	res := AnalysisResult{
		TotalScanned: totalScanned,
		AnomalyCount: len(allDuplicates),
		GroupCount:   len(groupSet),
	}
	_ = s.InsertScanLog("duplicate_media", "ok", res.TotalScanned, res.GroupCount, "基于本地缓存完成重复媒体分析", nowStamp)
	return res, needSizeIDs, nil
}

func (s *store) replaceDuplicates(dups []DuplicateMedia) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM duplicate_media`); err != nil {
		return err
	}
	if len(dups) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO duplicate_media
			(group_key, group_name, item_id, name, type, path, library_name, file_size, width, height, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, d := range dups {
			if _, err := stmt.Exec(d.GroupKey, d.GroupName, d.ItemID, d.Name, d.Type, d.Path, d.LibraryName, d.FileSize, d.Width, d.Height, d.CreatedAt); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// UpdateItemSizes 将按需查到的精准文件大小回填到 media_cache 和 duplicate_media。
func (s *store) UpdateItemSizes(sizes map[string]int64) error {
	if len(sizes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmtCache, err := tx.Prepare(`UPDATE media_cache SET file_size = ? WHERE item_id = ?`)
	if err != nil {
		return err
	}
	defer stmtCache.Close()
	stmtDup, err := tx.Prepare(`UPDATE duplicate_media SET file_size = ? WHERE item_id = ?`)
	if err != nil {
		return err
	}
	defer stmtDup.Close()
	for id, sz := range sizes {
		if sz <= 0 {
			continue
		}
		if _, err := stmtCache.Exec(sz, id); err != nil {
			return err
		}
		if _, err := stmtDup.Exec(sz, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type anomalyFilter struct {
	Issue   string // all / poster / provider / both
	Type    string // "" / Movie / Series
	Library string
	Search  string
	Page    int
	Size    int
}

type anomalySummary struct {
	Total           int64 `json:"total"`
	MissingPoster   int64 `json:"missingPoster"`
	MissingProvider int64 `json:"missingProvider"`
	BothMissing     int64 `json:"bothMissing"`
}

func (s *store) ScrapeAnomalySummary() (anomalySummary, error) {
	var sum anomalySummary
	err := s.db.QueryRow(`SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN missing_poster = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN missing_provider = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN missing_poster = 1 AND missing_provider = 1 THEN 1 ELSE 0 END), 0)
	FROM scrape_anomalies`).Scan(&sum.Total, &sum.MissingPoster, &sum.MissingProvider, &sum.BothMissing)
	return sum, err
}

func (s *store) ListScrapeAnomalies(f anomalyFilter) ([]ScrapeAnomaly, int64, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 100 {
		f.Size = 20
	}
	where, args := buildAnomalyWhere(f)

	var total int64
	if err := s.db.QueryRow("SELECT COUNT(*) FROM scrape_anomalies"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []ScrapeAnomaly{}, 0, nil
	}
	pages := int((total + int64(f.Size) - 1) / int64(f.Size))
	if f.Page > pages {
		f.Page = pages
	}

	offset := (f.Page - 1) * f.Size
	qArgs := append(append([]any{}, args...), f.Size, offset)
	rows, err := s.db.Query(
		`SELECT id, item_id, name, type, missing_poster, missing_provider, path, library_name, created_at
		FROM scrape_anomalies`+where+` ORDER BY id ASC LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]ScrapeAnomaly, 0)
	for rows.Next() {
		var a ScrapeAnomaly
		var mp, mprov int
		if err := rows.Scan(&a.ID, &a.ItemID, &a.Name, &a.Type, &mp, &mprov, &a.Path, &a.LibraryName, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		a.MissingPoster = mp != 0
		a.MissingProvider = mprov != 0
		list = append(list, a)
	}
	return list, total, nil
}

func buildAnomalyWhere(f anomalyFilter) (string, []any) {
	var conds []string
	var args []any
	switch f.Issue {
	case "poster":
		conds = append(conds, "missing_poster = 1")
	case "provider":
		conds = append(conds, "missing_provider = 1")
	case "both":
		conds = append(conds, "missing_poster = 1 AND missing_provider = 1")
	}
	if f.Type == "Movie" || f.Type == "Series" {
		conds = append(conds, "type = ?")
		args = append(args, f.Type)
	}
	if f.Library != "" {
		conds = append(conds, "library_name = ?")
		args = append(args, f.Library)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(name LIKE ? OR path LIKE ?)")
		args = append(args, like, like)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListMissingPosterItems 返回所有缺封面的刮削异常条目（用于批量补封面弹窗）。
func (s *store) ListMissingPosterItems(limit int) ([]ScrapeAnomaly, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.db.Query(`SELECT id, item_id, name, type, missing_poster, missing_provider, path, library_name, created_at
		FROM scrape_anomalies WHERE missing_poster = 1 ORDER BY id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ScrapeAnomaly, 0)
	for rows.Next() {
		var a ScrapeAnomaly
		var mp, mprov int
		if err := rows.Scan(&a.ID, &a.ItemID, &a.Name, &a.Type, &mp, &mprov, &a.Path, &a.LibraryName, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.MissingPoster = mp != 0
		a.MissingProvider = mprov != 0
		out = append(out, a)
	}
	return out, nil
}

// MarkPosterFixed 标记条目已补好封面；若不再缺少外部 ID，则直接移出异常表。
func (s *store) MarkPosterFixed(itemID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE media_cache SET has_poster = 1 WHERE item_id = ?`, itemID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE scrape_anomalies SET missing_poster = 0 WHERE item_id = ?`, itemID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scrape_anomalies WHERE item_id = ? AND missing_poster = 0 AND missing_provider = 0`, itemID); err != nil {
		return err
	}
	return tx.Commit()
}

type duplicateFilter struct {
	MinCount int
	Type     string // "" / Movie / Episode
	Library  string
	Search   string
	Page     int
	Size     int
}

type duplicateSummary struct {
	TotalGroups      int64 `json:"totalGroups"`
	TotalItems       int64 `json:"totalItems"`
	DeletableCount   int64 `json:"deletableCount"`
	ReclaimableBytes int64 `json:"reclaimableBytes"`
}

// DuplicateSummary 计算指定 minCount 下的重复组数、冗余条数与预计可释放空间。
func (s *store) DuplicateSummary(minCount int) (duplicateSummary, error) {
	if minCount < 2 {
		minCount = 2
	}
	rows, err := s.db.Query(`SELECT group_key, COUNT(*), COALESCE(SUM(file_size), 0), COALESCE(MAX(file_size), 0)
		FROM duplicate_media
		GROUP BY group_key
		HAVING COUNT(*) >= ?`, minCount)
	if err != nil {
		return duplicateSummary{}, err
	}
	defer rows.Close()

	var sum duplicateSummary
	for rows.Next() {
		var gk string
		var cnt, totalSz, maxSz int64
		if err := rows.Scan(&gk, &cnt, &totalSz, &maxSz); err != nil {
			return duplicateSummary{}, err
		}
		sum.TotalGroups++
		sum.TotalItems += cnt
		sum.DeletableCount += cnt - 1
		if totalSz > maxSz {
			sum.ReclaimableBytes += totalSz - maxSz
		}
	}
	return sum, nil
}

func buildDuplicateWhere(f duplicateFilter) (string, []any) {
	var conds []string
	var args []any
	if f.Type == "Movie" || f.Type == "Episode" {
		conds = append(conds, "type = ?")
		args = append(args, f.Type)
	}
	if f.Library != "" {
		conds = append(conds, "library_name = ?")
		args = append(args, f.Library)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(group_name LIKE ? OR name LIKE ? OR path LIKE ?)")
		args = append(args, like, like, like)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListDuplicateGroups 分页返回重复媒体分组。
func (s *store) ListDuplicateGroups(f duplicateFilter) ([]DuplicateGroup, int64, error) {
	if f.MinCount < 2 {
		f.MinCount = 2
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 100 {
		f.Size = 20
	}
	where, args := buildDuplicateWhere(f)

	countSQL := `SELECT COUNT(*) FROM (
		SELECT group_key FROM duplicate_media` + where + ` GROUP BY group_key HAVING COUNT(*) >= ?
	)`
	var totalGroups int64
	if err := s.db.QueryRow(countSQL, append(append([]any{}, args...), f.MinCount)...).Scan(&totalGroups); err != nil {
		return nil, 0, err
	}
	if totalGroups == 0 {
		return []DuplicateGroup{}, 0, nil
	}
	pages := int((totalGroups + int64(f.Size) - 1) / int64(f.Size))
	if f.Page > pages {
		f.Page = pages
	}

	offset := (f.Page - 1) * f.Size
	groupSQL := `SELECT group_key, MAX(group_name), MAX(type), MAX(library_name), COUNT(*),
		COALESCE(SUM(file_size), 0), COALESCE(MAX(file_size), 0)
		FROM duplicate_media` + where + `
		GROUP BY group_key
		HAVING COUNT(*) >= ?
		ORDER BY COUNT(*) DESC, group_key ASC
		LIMIT ? OFFSET ?`
	qArgs := append(append([]any{}, args...), f.MinCount, f.Size, offset)
	gRows, err := s.db.Query(groupSQL, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	var groups []DuplicateGroup
	var keys []string
	for gRows.Next() {
		var g DuplicateGroup
		var maxSz int64
		if err := gRows.Scan(&g.GroupKey, &g.GroupName, &g.MediaType, &g.LibraryName, &g.Count, &g.TotalSize, &maxSz); err != nil {
			gRows.Close()
			return nil, 0, err
		}
		if g.TotalSize > maxSz {
			g.FreedSize = g.TotalSize - maxSz
		}
		groups = append(groups, g)
		keys = append(keys, g.GroupKey)
	}
	gRows.Close()

	itemsByKey, err := s.fetchDuplicateItemsByKeys(keys)
	if err != nil {
		return nil, 0, err
	}
	for i := range groups {
		groups[i].Items = itemsByKey[groups[i].GroupKey]
	}
	return groups, totalGroups, nil
}

func (s *store) fetchDuplicateItemsByKeys(keys []string) (map[string][]DuplicateMedia, error) {
	out := make(map[string][]DuplicateMedia, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	placeholders := strings.Repeat("?,", len(keys))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := s.db.Query(
		`SELECT id, group_key, group_name, item_id, name, type, path, library_name, file_size, width, height, created_at
		FROM duplicate_media
		WHERE group_key IN (`+placeholders+`)
		ORDER BY group_key ASC, file_size DESC, (width * height) DESC, item_id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d DuplicateMedia
		if err := rows.Scan(&d.ID, &d.GroupKey, &d.GroupName, &d.ItemID, &d.Name, &d.Type, &d.Path, &d.LibraryName, &d.FileSize, &d.Width, &d.Height, &d.CreatedAt); err != nil {
			return nil, err
		}
		out[d.GroupKey] = append(out[d.GroupKey], d)
	}
	return out, nil
}

// PreviewDuplicateCleanup 返回分页后的清理预览（每组最大文件保留，其余默认标记删除）。
func (s *store) PreviewDuplicateCleanup(minCount, page, size int) ([]PreviewGroup, int64, duplicateSummary, error) {
	if minCount < 2 {
		minCount = 2
	}
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	sum, err := s.DuplicateSummary(minCount)
	if err != nil {
		return nil, 0, duplicateSummary{}, err
	}
	groups, totalGroups, err := s.ListDuplicateGroups(duplicateFilter{
		MinCount: minCount,
		Page:     page,
		Size:     size,
	})
	if err != nil {
		return nil, 0, sum, err
	}
	out := make([]PreviewGroup, 0, len(groups))
	for _, g := range groups {
		if len(g.Items) < 2 {
			continue
		}
		pg := PreviewGroup{
			GroupKey:    g.GroupKey,
			GroupName:   g.GroupName,
			MediaType:   g.MediaType,
			LibraryName: g.LibraryName,
			Items:       make([]PreviewItem, 0, len(g.Items)),
		}
		// g.Items 已按 file_size DESC, item_id DESC 排序，索引 0 为最大版本（保留）
		for idx, it := range g.Items {
			pg.Items = append(pg.Items, PreviewItem{
				ItemID:       it.ItemID,
				Name:         it.Name,
				Type:         it.Type,
				Path:         it.Path,
				LibraryName:  it.LibraryName,
				FileSize:     it.FileSize,
				Width:        it.Width,
				Height:       it.Height,
				ShouldDelete: idx > 0,
			})
		}
		out = append(out, pg)
	}
	return out, totalGroups, sum, nil
}

// CollectAllAutoDeleteDuplicates 收集所有满足 minCount 的重复组中除最大版本外的待删除项。
func (s *store) CollectAllAutoDeleteDuplicates(minCount int) ([]DuplicateMedia, error) {
	if minCount < 2 {
		minCount = 2
	}
	rows, err := s.db.Query(`SELECT id, group_key, group_name, item_id, name, type, path, library_name, file_size, width, height, created_at
		FROM duplicate_media
		WHERE group_key IN (
			SELECT group_key FROM duplicate_media GROUP BY group_key HAVING COUNT(*) >= ?
		)
		ORDER BY group_key ASC, file_size DESC, (width * height) DESC, item_id DESC`, minCount)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var toDelete []DuplicateMedia
	var lastGroup string
	for rows.Next() {
		var d DuplicateMedia
		if err := rows.Scan(&d.ID, &d.GroupKey, &d.GroupName, &d.ItemID, &d.Name, &d.Type, &d.Path, &d.LibraryName, &d.FileSize, &d.Width, &d.Height, &d.CreatedAt); err != nil {
			return nil, err
		}
		if d.GroupKey != lastGroup {
			// 每组第一条为最大文件，保留
			lastGroup = d.GroupKey
			continue
		}
		toDelete = append(toDelete, d)
	}
	return toDelete, nil
}

// FilterExistingAnomalies 安全白名单校验：仅返回当前刮削异常表中实际存在的条目。
func (s *store) FilterExistingAnomalies(ids []string) (map[string]ScrapeAnomaly, error) {
	out := map[string]ScrapeAnomaly{}
	if len(ids) == 0 {
		return out, nil
	}
	const chunk = 400
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]
		ph := strings.Repeat("?,", len(batch))
		ph = ph[:len(ph)-1]
		args := make([]any, len(batch))
		for j, id := range batch {
			args[j] = id
		}
		rows, err := s.db.Query(
			`SELECT id, item_id, name, type, missing_poster, missing_provider, path, library_name, created_at
			FROM scrape_anomalies WHERE item_id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a ScrapeAnomaly
			var mp, mprov int
			if err := rows.Scan(&a.ID, &a.ItemID, &a.Name, &a.Type, &mp, &mprov, &a.Path, &a.LibraryName, &a.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			a.MissingPoster = mp != 0
			a.MissingProvider = mprov != 0
			out[a.ItemID] = a
		}
		rows.Close()
	}
	return out, nil
}

// FilterExistingDuplicates 安全白名单校验：仅返回当前重复媒体表中实际存在的条目。
func (s *store) FilterExistingDuplicates(ids []string) (map[string]DuplicateMedia, error) {
	out := map[string]DuplicateMedia{}
	if len(ids) == 0 {
		return out, nil
	}
	const chunk = 400
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]
		ph := strings.Repeat("?,", len(batch))
		ph = ph[:len(ph)-1]
		args := make([]any, len(batch))
		for j, id := range batch {
			args[j] = id
		}
		rows, err := s.db.Query(
			`SELECT id, group_key, group_name, item_id, name, type, path, library_name, file_size, created_at
			FROM duplicate_media WHERE item_id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var d DuplicateMedia
			if err := rows.Scan(&d.ID, &d.GroupKey, &d.GroupName, &d.ItemID, &d.Name, &d.Type, &d.Path, &d.LibraryName, &d.FileSize, &d.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			out[d.ItemID] = d
		}
		rows.Close()
	}
	return out, nil
}

// RemoveItems 从所有本地表中清理已删除条目，并移除只剩不到 2 条记录的重复组。
func (s *store) RemoveItems(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const chunk = 400
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]
		ph := strings.Repeat("?,", len(batch))
		ph = ph[:len(ph)-1]
		args := make([]any, len(batch))
		for j, id := range batch {
			args[j] = id
		}
		for _, tbl := range []string{"media_cache", "scrape_anomalies", "duplicate_media"} {
			if _, err := tx.Exec("DELETE FROM "+tbl+" WHERE item_id IN ("+ph+")", args...); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM duplicate_media WHERE group_key IN (
		SELECT group_key FROM duplicate_media GROUP BY group_key HAVING COUNT(*) < 2
	)`); err != nil {
		return err
	}
	return tx.Commit()
}

// InsertScanLog 写入一条同步或分析记录，并仅保留最近 100 条。
func (s *store) InsertScanLog(module, status string, totalScanned, anomalyCount int, message, finishedAt string) error {
	if _, err := s.db.Exec(
		`INSERT INTO scan_logs (module, status, total_scanned, anomaly_count, message, finished_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		module, status, totalScanned, anomalyCount, message, finishedAt,
	); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM scan_logs WHERE id NOT IN (SELECT id FROM scan_logs ORDER BY id DESC LIMIT 100)`)
	return nil
}

// RecentScanLogs 返回最近的操作日志。
func (s *store) RecentScanLogs(limit int) ([]ScanLog, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(
		`SELECT id, module, status, total_scanned, anomaly_count, message, finished_at
		FROM scan_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ScanLog, 0)
	for rows.Next() {
		var l ScanLog
		if err := rows.Scan(&l.ID, &l.Module, &l.Status, &l.TotalScanned, &l.AnomalyCount, &l.Message, &l.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// LastModuleTime 返回某模块最近一次成功完成的时间。
func (s *store) LastModuleTime(module string) string {
	var ts string
	_ = s.db.QueryRow(`SELECT finished_at FROM scan_logs WHERE module = ? AND status = 'ok' ORDER BY id DESC LIMIT 1`, module).Scan(&ts)
	return ts
}

type orphanFilter struct {
	Category string // "" / all / nfo / json / image
	Library  string
	Search   string
	Page     int
	Size     int
}

func (s *store) replaceOrphanFiles(items []OrphanFile) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM orphan_files`); err != nil {
		return err
	}
	if len(items) > 0 {
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO orphan_files
			(path, dir, file_name, category, ext, library_name, file_size, mod_time, reason, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, it := range items {
			if _, err := stmt.Exec(it.Path, it.Dir, it.FileName, it.Category, it.Ext, it.LibraryName, it.FileSize, it.ModTime, it.Reason, it.CreatedAt); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *store) OrphanSummary() (OrphanSummary, error) {
	var sum OrphanSummary
	err := s.db.QueryRow(`SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN category = 'nfo' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN category = 'json' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN category = 'image' THEN 1 ELSE 0 END), 0),
		COUNT(DISTINCT dir),
		COALESCE(SUM(file_size), 0)
	FROM orphan_files`).Scan(&sum.Total, &sum.NFOCount, &sum.JSONCount, &sum.ImageCount, &sum.DirCount, &sum.TotalBytes)
	return sum, err
}

func buildOrphanWhere(f orphanFilter) (string, []any) {
	var conds []string
	var args []any
	switch f.Category {
	case "nfo", "json", "image":
		conds = append(conds, "category = ?")
		args = append(args, f.Category)
	}
	if f.Library != "" {
		conds = append(conds, "library_name = ?")
		args = append(args, f.Library)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(file_name LIKE ? OR dir LIKE ? OR path LIKE ?)")
		args = append(args, like, like, like)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func (s *store) ListOrphanFiles(f orphanFilter) ([]OrphanFile, int64, int64, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 200 {
		f.Size = 50
	}
	where, args := buildOrphanWhere(f)

	var total, totalBytes int64
	if err := s.db.QueryRow("SELECT COUNT(*), COALESCE(SUM(file_size), 0) FROM orphan_files"+where, args...).Scan(&total, &totalBytes); err != nil {
		return nil, 0, 0, err
	}
	if total == 0 {
		return []OrphanFile{}, 0, 0, nil
	}
	pages := int((total + int64(f.Size) - 1) / int64(f.Size))
	if f.Page > pages {
		f.Page = pages
	}

	offset := (f.Page - 1) * f.Size
	qArgs := append(append([]any{}, args...), f.Size, offset)
	rows, err := s.db.Query(
		`SELECT id, path, dir, file_name, category, ext, library_name, file_size, mod_time, reason, created_at
		FROM orphan_files`+where+` ORDER BY library_name ASC, dir ASC, file_name ASC LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()

	list := make([]OrphanFile, 0)
	for rows.Next() {
		var it OrphanFile
		if err := rows.Scan(&it.ID, &it.Path, &it.Dir, &it.FileName, &it.Category, &it.Ext, &it.LibraryName, &it.FileSize, &it.ModTime, &it.Reason, &it.CreatedAt); err != nil {
			return nil, 0, 0, err
		}
		list = append(list, it)
	}
	return list, total, totalBytes, nil
}

func (s *store) CollectOrphanFiles(f orphanFilter, limit int) ([]OrphanFile, error) {
	where, args := buildOrphanWhere(f)
	q := `SELECT id, path, dir, file_name, category, ext, library_name, file_size, mod_time, reason, created_at
		FROM orphan_files` + where + ` ORDER BY library_name ASC, dir ASC, file_name ASC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]OrphanFile, 0)
	for rows.Next() {
		var it OrphanFile
		if err := rows.Scan(&it.ID, &it.Path, &it.Dir, &it.FileName, &it.Category, &it.Ext, &it.LibraryName, &it.FileSize, &it.ModTime, &it.Reason, &it.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, it)
	}
	return list, nil
}

// FilterExistingOrphans 安全白名单校验：仅返回当前 orphan_files 表中存在的记录，杜绝客户端伪造任意路径删除。
func (s *store) FilterExistingOrphans(ids []int64) ([]OrphanFile, error) {
	if len(ids) == 0 {
		return []OrphanFile{}, nil
	}
	out := make([]OrphanFile, 0, len(ids))
	const chunk = 400
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]
		ph := strings.Repeat("?,", len(batch))
		ph = ph[:len(ph)-1]
		args := make([]any, len(batch))
		for j, id := range batch {
			args[j] = id
		}
		rows, err := s.db.Query(
			`SELECT id, path, dir, file_name, category, ext, library_name, file_size, mod_time, reason, created_at
			FROM orphan_files WHERE id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var it OrphanFile
			if err := rows.Scan(&it.ID, &it.Path, &it.Dir, &it.FileName, &it.Category, &it.Ext, &it.LibraryName, &it.FileSize, &it.ModTime, &it.Reason, &it.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, it)
		}
		rows.Close()
	}
	return out, nil
}

func (s *store) RemoveOrphanIDs(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const chunk = 400
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]
		ph := strings.Repeat("?,", len(batch))
		ph = ph[:len(ph)-1]
		args := make([]any, len(batch))
		for j, id := range batch {
			args[j] = id
		}
		if _, err := tx.Exec(`DELETE FROM orphan_files WHERE id IN (`+ph+`)`, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
