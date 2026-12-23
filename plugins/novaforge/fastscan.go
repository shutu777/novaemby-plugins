package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	videoExtensions = map[string]bool{
		".strm": true, ".mkv": true, ".mp4": true, ".avi": true,
		".ts": true, ".m2ts": true, ".mov": true, ".wmv": true,
		".flv": true, ".webm": true, ".rmvb": true, ".iso": true,
	}
	tmdbTagRe         = regexp.MustCompile(`(?i)[\{\[\(]tmdb(?:id)?[-=_:](\d+)[\}\]\)]`)
	seasonDirRe       = regexp.MustCompile(`(?i)(?:^|[\s._-])Season\s+\d+$|^Specials$|^SPs?$`)
	yearSuffixRe      = regexp.MustCompile(`\s*\(\d{4}\).*$`)
	inlineExtraFileRe = regexp.MustCompile(`(?i)[.\-_ ](?:trailer|sample|behindthescenes|deleted|deletedscene|featurette|interview|scene|short|other|extra)(?:[-_ ]?\d+)?$`)
)

// fsMediaFile 表示从容器挂载媒体目录高速扫描到的单个视频 / STRM 文件。
type fsMediaFile struct {
	Path        string
	FileName    string
	FileSize    int64
	SeriesDir   string
	SeriesKey   string // 优先 "tmdb:<id>"，无 TMDB 标签时回退 "dir:<seriesDir>"
	SeriesName  string
	SeriesTMDB  string
	LibraryName string
}

func isReadableDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func isVideoOrStrm(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if !videoExtensions[ext] {
		return false
	}
	// 对齐 NovaEmby 0.17.94：忽略同目录内联预告片、花絮与样片，避免误判为重复单集
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	return !inlineExtraFileRe.MatchString(stem)
}

// extractSeriesMeta 从剧集目录名提取剧名与 {tmdb-xxx}（如有）。
func extractSeriesMeta(seriesDir string) (name, tmdbID string) {
	base := filepath.Base(seriesDir)
	if m := tmdbTagRe.FindStringSubmatch(base); len(m) == 2 {
		tmdbID = m[1]
	}
	clean := tmdbTagRe.ReplaceAllString(base, "")
	clean = yearSuffixRe.ReplaceAllString(clean, "")
	clean = strings.TrimSpace(clean)
	if clean == "" {
		clean = base
	}
	return clean, tmdbID
}

// resolveSeriesDirForFile 根据单集路径向上追溯所属剧集目录：
// 1. 优先命中包含 {tmdb-xxx} 的祖先目录（兼容 Season 1/4K/ 等多层嵌套）；
// 2. 否则命中 Season N / Specials 的上一级目录；
// 3. 最终回退到文件直接父目录。
func resolveSeriesDirForFile(rootDir, filePath string) string {
	cleanRoot := filepath.Clean(rootDir)
	directParent := filepath.Dir(filePath)
	if directParent == cleanRoot {
		return directParent
	}

	var seasonParent string
	cur := directParent
	for depth := 0; depth < 6 && cur != "" && cur != "/" && cur != "." && cur != cleanRoot; depth++ {
		base := filepath.Base(cur)
		if tmdbTagRe.MatchString(base) {
			return cur
		}
		if seasonParent == "" && seasonDirRe.MatchString(base) {
			p := filepath.Dir(cur)
			if p != "" && p != "/" && p != "." && p != cleanRoot {
				seasonParent = p
			}
		}
		cur = filepath.Dir(cur)
	}
	if seasonParent != "" {
		return seasonParent
	}
	return directParent
}

// walkLibraryEpisodesFS 遍历单个媒体库挂载目录下的 STRM / 视频文件并返回原始文件列表。
// 跳过非媒体目录且不在遍历阶段对每个文件执行 stat（避免 CD2/FUSE 挂载触发海量 getattr 阻塞）。
func walkLibraryEpisodesFS(ctx context.Context, roots []string, libraryName string, onProgress func(delta int)) ([]fsMediaFile, error) {
	var files []fsMediaFile
	pending := 0
	flush := func() {
		if pending > 0 && onProgress != nil {
			onProgress(pending)
			pending = 0
		}
	}
	for _, root := range roots {
		if !isReadableDir(root) {
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && isIgnoredOrphanDirName(name) {
					return filepath.SkipDir
				}
				return nil
			}
			// 绝不对软链调用 os.Stat：SA/Symedia 软链可能指向 CD2 FUSE 挂载，stat 会触发海量网盘请求卡死；
			// filepath.WalkDir 天然不递归进入软链目录，此处直接按文件名后缀判定视频/.strm 即可。
			if !isVideoOrStrm(name) {
				return nil
			}
			sDir := resolveSeriesDirForFile(root, p)
			sName, sTmdb := extractSeriesMeta(sDir)
			sKey := "dir:" + sDir
			if sTmdb != "" {
				sKey = "tmdb:" + sTmdb
			}
			files = append(files, fsMediaFile{
				Path:        p,
				FileName:    name,
				SeriesDir:   sDir,
				SeriesKey:   sKey,
				SeriesName:  sName,
				SeriesTMDB:  sTmdb,
				LibraryName: libraryName,
			})
			pending++
			if pending >= 500 {
				flush()
			}
			return nil
		})
		flush()
		if err != nil {
			return files, err
		}
	}
	return files, nil
}

// groupFSDuplicateEpisodes 将遍历得到的视频 / STRM 文件按「剧集键 + 季 + 集」分组并筛出重复组。
// crossLibrary 为 true 时相同 {tmdb-xxx} 跨媒体库合并归桶；为 false 时按库隔离。
func groupFSDuplicateEpisodes(files []fsMediaFile, crossLibrary bool) map[string][]fsMediaFile {
	bySeries := make(map[string][]fsMediaFile)
	for _, f := range files {
		bucketKey := f.SeriesKey
		if !crossLibrary && f.LibraryName != "" {
			bucketKey = f.LibraryName + "|" + bucketKey
		}
		bySeries[bucketKey] = append(bySeries[bucketKey], f)
	}
	dupGroups := make(map[string][]fsMediaFile)
	for bKey, list := range bySeries {
		if len(list) < 2 {
			continue
		}
		epBuckets := make(map[string][]fsMediaFile)
		for _, f := range list {
			fake := MediaItem{
				Type:     "Episode",
				SeriesID: bKey,
				Path:     f.Path,
			}
			key, skip := episodeDuplicateKey(fake)
			if skip {
				continue
			}
			epBuckets[key] = append(epBuckets[key], f)
		}
		for key, grp := range epBuckets {
			if len(grp) >= 2 {
				dupGroups[key] = grp
			}
		}
	}
	return dupGroups
}

// scanLibraryEpisodesFS 单库便捷包装（兼容测试与同库扫描）。
func scanLibraryEpisodesFS(ctx context.Context, roots []string, libraryName string) (int, map[string][]fsMediaFile, error) {
	files, err := walkLibraryEpisodesFS(ctx, roots, libraryName, nil)
	if err != nil {
		return len(files), nil, err
	}
	return len(files), groupFSDuplicateEpisodes(files, false), nil
}
