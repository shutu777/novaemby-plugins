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
	tmdbTagRe     = regexp.MustCompile(`(?i)[\{\[\(]tmdb[-=](\d+)[\}\]\)]`)
	seasonDirRe   = regexp.MustCompile(`(?i)^Season\s+\d+$|^Specials$|^SPs?$`)
	yearSuffixRe  = regexp.MustCompile(`\s*\(\d{4}\).*$`)
)

// fsMediaFile 表示从容器挂载媒体目录高速扫描到的单个视频 / STRM 文件。
type fsMediaFile struct {
	Path        string
	FileName    string
	FileSize    int64
	SeriesDir   string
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
	return videoExtensions[ext]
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

// resolveSeriesDirForFile 根据单集路径推导所属剧集目录（跳过 Season N 目录层级）。
func resolveSeriesDirForFile(rootDir, filePath string) string {
	parent := filepath.Dir(filePath)
	if parent == rootDir {
		return parent
	}
	if seasonDirRe.MatchString(filepath.Base(parent)) {
		grand := filepath.Dir(parent)
		if grand != "" && grand != "." && grand != "/" {
			return grand
		}
	}
	return parent
}

// scanLibraryEpisodesFS 直接并发遍历挂载目录里的 STRM / 视频文件，按「剧集目录 + 季 + 集」秒级检出重复组。
// 返回：扫描到的文件总数、检出的重复文件分组（key -> []fsMediaFile）。
func scanLibraryEpisodesFS(ctx context.Context, roots []string, libraryName string) (int, map[string][]fsMediaFile, error) {
	scanned := 0
	// 先按 seriesDir 分桶，减少跨目录误撞
	bySeries := make(map[string][]fsMediaFile)

	for _, root := range roots {
		if !isReadableDir(root) {
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil // 跳过单个不可读子目录
			}
			name := d.Name()
			if d.IsDir() {
				// 跳过隐藏目录、系统回收站和群晖索引目录
				if p != root && (strings.HasPrefix(name, ".") || name == "@eaDir" || name == "#recycle") {
					return filepath.SkipDir
				}
				return nil
			}
			// 跳过软链防循环
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if !isVideoOrStrm(name) {
				return nil
			}
			scanned++
			sDir := resolveSeriesDirForFile(root, p)
			var sz int64
			if strings.ToLower(filepath.Ext(name)) != ".strm" {
				if info, err := d.Info(); err == nil {
					sz = info.Size()
				}
			}
			bySeries[sDir] = append(bySeries[sDir], fsMediaFile{
				Path:        p,
				FileName:    name,
				FileSize:    sz,
				SeriesDir:   sDir,
				LibraryName: libraryName,
			})
			return nil
		})
		if err != nil {
			return scanned, nil, err
		}
	}

	dupGroups := make(map[string][]fsMediaFile)
	for sDir, files := range bySeries {
		if len(files) < 2 {
			continue
		}
		sName, sTmdb := extractSeriesMeta(sDir)
		epBuckets := make(map[string][]fsMediaFile)
		for i := range files {
			files[i].SeriesName = sName
			files[i].SeriesTMDB = sTmdb
			fake := MediaItem{
				Type:     "Episode",
				SeriesID: sDir,
				Path:     files[i].Path,
			}
			key, skip := episodeDuplicateKey(fake)
			if skip {
				continue
			}
			epBuckets[key] = append(epBuckets[key], files[i])
		}
		for key, list := range epBuckets {
			if len(list) >= 2 {
				dupGroups[key] = list
			}
		}
	}
	return scanned, dupGroups, nil
}
