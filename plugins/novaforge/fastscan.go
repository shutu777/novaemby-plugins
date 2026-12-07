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
	tmdbTagRe    = regexp.MustCompile(`(?i)[\{\[\(]tmdb[-=](\d+)[\}\]\)]`)
	seasonDirRe  = regexp.MustCompile(`(?i)^Season\s+\d+$|^Specials$|^SPs?$`)
	yearSuffixRe = regexp.MustCompile(`\s*\(\d{4}\).*$`)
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

// scanLibraryEpisodesFS 直接并发遍历挂载目录里的 STRM / 视频文件，秒级检出重复组：
//   - 同库内相同 {tmdb-xxx} 的多个目录自动归并检测（防止同一部剧误放两个目录漏检）；
//   - 支持软链视频/STRM 文件（仅跳过软链目录防循环）；
//   - 支持多层子目录嵌套（如 Season 1/4K/）。
func scanLibraryEpisodesFS(ctx context.Context, roots []string, libraryName string) (int, map[string][]fsMediaFile, error) {
	scanned := 0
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
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && (strings.HasPrefix(name, ".") || name == "@eaDir" || name == "#recycle") {
					return filepath.SkipDir
				}
				return nil
			}
			// 仅跳过指向目录的软链，允许指向 .strm / 视频文件的软链
			if d.Type()&os.ModeSymlink != 0 {
				if info, err := os.Stat(p); err != nil || info.IsDir() {
					return nil
				}
			}
			if !isVideoOrStrm(name) {
				return nil
			}
			scanned++
			sDir := resolveSeriesDirForFile(root, p)
			sName, sTmdb := extractSeriesMeta(sDir)
			sKey := "dir:" + sDir
			if sTmdb != "" {
				sKey = "tmdb:" + sTmdb
			}
			var sz int64
			if strings.ToLower(filepath.Ext(name)) != ".strm" {
				if info, err := d.Info(); err == nil {
					sz = info.Size()
				}
			}
			bySeries[sKey] = append(bySeries[sKey], fsMediaFile{
				Path:        p,
				FileName:    name,
				FileSize:    sz,
				SeriesDir:   sDir,
				SeriesKey:   sKey,
				SeriesName:  sName,
				SeriesTMDB:  sTmdb,
				LibraryName: libraryName,
			})
			return nil
		})
		if err != nil {
			return scanned, nil, err
		}
	}

	dupGroups := make(map[string][]fsMediaFile)
	for sKey, files := range bySeries {
		if len(files) < 2 {
			continue
		}
		epBuckets := make(map[string][]fsMediaFile)
		for _, f := range files {
			fake := MediaItem{
				Type:     "Episode",
				SeriesID: sKey,
				Path:     f.Path,
			}
			key, skip := episodeDuplicateKey(fake)
			if skip {
				continue
			}
			epBuckets[key] = append(epBuckets[key], f)
		}
		for key, list := range epBuckets {
			if len(list) >= 2 {
				dupGroups[key] = list
			}
		}
	}
	return scanned, dupGroups, nil
}
