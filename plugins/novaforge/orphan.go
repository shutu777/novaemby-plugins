package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

var (
	orphanVideoExts = map[string]bool{
		".strm": true, ".mkv": true, ".mp4": true, ".avi": true,
		".ts": true, ".m2ts": true, ".mov": true, ".wmv": true,
		".flv": true, ".webm": true, ".rmvb": true, ".m4v": true,
		".iso": true, ".mpg": true, ".mpeg": true, ".vob": true,
		".ogm": true, ".divx": true, ".f4v": true, ".asf": true,
		".rm": true, ".3gp": true,
	}

	orphanImageExts = map[string]bool{
		".jpg": true, ".jpeg": true, ".png": true,
		".webp": true, ".tbn": true, ".gif": true,
	}

	orphanSkipCollectionTypes = map[string]bool{
		"music":      true,
		"photos":     true,
		"books":      true,
		"audiobooks": true,
		"playlists":  true,
	}

	orphanIgnoredDirs = map[string]bool{
		"@eadir":                    true,
		"#recycle":                  true,
		"$recycle.bin":              true,
		"system volume information": true,
		"actors":                    true,
		"extrafanart":               true,
		"extrathumbs":               true,
		"backdrops":                 true,
		"theme-music":               true,
		"trailers":                  true,
		"extras":                    true,
		"featurettes":               true,
		"behind the scenes":         true,
		"deleted scenes":            true,
		"interviews":                true,
		"scenes":                    true,
		"shorts":                    true,
		"samples":                   true,
		"sample":                    true,
		"subs":                      true,
		"subtitles":                 true,
		"bdmv":                      true,
		"certificate":               true,
		"video_ts":                  true,
		"audio_ts":                  true,
		"metadata":                  true,
		"chapters":                  true,
		"chapterimages":             true,
	}

	orphanDiscMarkerDirs = map[string]bool{
		"bdmv":     true,
		"video_ts": true,
	}

	folderLevelNFOs = map[string]bool{
		"tvshow.nfo":     true,
		"season.nfo":     true,
		"movie.nfo":      true,
		"show.nfo":       true,
		"artist.nfo":     true,
		"album.nfo":      true,
		"collection.nfo": true,
		"boxset.nfo":     true,
		"person.nfo":     true,
		"musicvideo.nfo": true,
	}

	folderLevelJSONs = map[string]bool{
		"tvshow.json":   true,
		"season.json":   true,
		"series.json":   true,
		"movie.json":    true,
		"metadata.json": true,
		"info.json":     true,
		"config.json":   true,
		"settings.json": true,
		"index.json":    true,
		"manifest.json": true,
		"tmdb.json":     true,
		"douban.json":   true,
	}

	folderArtworkBaseRe = regexp.MustCompile(`(?i)^(?:poster|folder|cover|default|movie|show|series|fanart|backdrop|background|art|extrafanart|extrathumb|banner|landscape|thumb|thumbs|logo|clearlogo|clearart|disc|discart|cdart|keyart|character|characterart|front|back|box|boxrear|spine|menu)(?:[-_ ]?\d+)?$`)
	seasonArtworkBaseRe = regexp.MustCompile(`(?i)^(?:season(?:\d+|[-_ ]?(?:all|specials))|specials)(?:[-_ ](?:poster|fanart|backdrop|banner|landscape|thumb|logo|clearlogo|clearart|folder)(?:[-_ ]?\d+)?)?$`)
	itemArtworkSuffixRe = regexp.MustCompile(`(?i)(?:[-._](?:thumb|poster|fanart|backdrop|background|banner|landscape|logo|clearlogo|clearart|disc|discart|cdart|keyart|cover|folder|art|extrafanart|extrathumb|screenshot|screen|preview))(?:[-_ ]?\d+)?$`)
	mediainfoSuffixRe   = regexp.MustCompile(`(?i)(?:[-._](?:mediainfo|ffprobe))\.json$`)
	multiPartStemRe     = regexp.MustCompile(`(?i)[.\-_ ]?(?:cd|disc|disk|dvd|part|pt)\s*[1-9]$`)
)

// orphanRootTarget 表示待扫描的单个媒体库挂载根目录。
type orphanRootTarget struct {
	Root        string
	LibraryName string
}

// orphanDirScanResult 汇总单库挂载根目录的残留附属文件扫描结果。
type orphanDirScanResult struct {
	Orphans        []OrphanFile
	ScannedDirs    int
	ScannedStrms   int
	ScannedFiles   int
	LibraryHasStrm bool
}

func isAllowedOrphanExt(ext string) bool {
	e := strings.ToLower(strings.TrimSpace(ext))
	return e == ".nfo" || e == ".json" || orphanImageExts[e]
}

func isIgnoredOrphanDirName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	low := strings.ToLower(name)
	if strings.HasSuffix(low, ".trickplay") {
		return true
	}
	return orphanIgnoredDirs[low]
}

// buildOrphanScanPlan 根据宿主 VirtualFolders、排除库集合构建去重且不重叠的挂载根目录扫描计划。
// allRootSet 包含所有媒体库（含排除库）的规范根路径，用于在嵌套目录结构下防止跨库重复扫描与误归属。
func buildOrphanScanPlan(folders []VirtualFolder, excluded map[string]bool) (targets []orphanRootTarget, allRootSet map[string]bool, unreadableRoots int) {
	allRootSet = make(map[string]bool)
	seenTarget := make(map[string]bool)

	for _, vf := range folders {
		for _, loc := range vf.Locations {
			loc = strings.TrimSpace(loc)
			if loc == "" {
				continue
			}
			allRootSet[filepath.Clean(loc)] = true
		}
	}

	for _, vf := range folders {
		libName := strings.TrimSpace(vf.Name)
		if excluded[libName] {
			continue
		}
		if orphanSkipCollectionTypes[strings.ToLower(strings.TrimSpace(vf.CollectionType))] {
			continue
		}
		for _, loc := range vf.Locations {
			loc = strings.TrimSpace(loc)
			if loc == "" {
				continue
			}
			clean := filepath.Clean(loc)
			if seenTarget[clean] {
				continue
			}
			if !isReadableDir(clean) {
				unreadableRoots++
				continue
			}
			seenTarget[clean] = true
			targets = append(targets, orphanRootTarget{
				Root:        clean,
				LibraryName: libName,
			})
		}
	}

	// 按路径长度降序排列，保证更具体的子路径优先归属
	sort.Slice(targets, func(i, j int) bool {
		if len(targets[i].Root) != len(targets[j].Root) {
			return len(targets[i].Root) > len(targets[j].Root)
		}
		return targets[i].Root < targets[j].Root
	})
	return targets, allRootSet, unreadableRoots
}

// dirMediaContext 描述单个目录内所有主媒体文件（.strm 与本地视频）的 stem 集合。
type dirMediaContext struct {
	mediaStems     map[string]bool
	mediaFullNames map[string]bool
	strmCount      int
	videoCount     int
	hasDiscDir     bool
	hasNormalSub   bool
}

func inspectDirEntries(dir string, entries []fs.DirEntry) (dirMediaContext, []string) {
	ctx := dirMediaContext{
		mediaStems:     make(map[string]bool),
		mediaFullNames: make(map[string]bool),
	}
	var subdirs []string

	for _, d := range entries {
		name := d.Name()
		if d.IsDir() {
			low := strings.ToLower(name)
			if orphanDiscMarkerDirs[low] {
				ctx.hasDiscDir = true
				continue
			}
			if !isIgnoredOrphanDirName(name) {
				ctx.hasNormalSub = true
				subdirs = append(subdirs, filepath.Join(dir, name))
			}
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		// 绝不对软链调用 os.Stat（避免穿透到 CD2 FUSE 触发网盘限流）；直接按扩展名识别主媒体文件锚点
		ext := strings.ToLower(filepath.Ext(name))
		if !orphanVideoExts[ext] {
			continue
		}
		ctx.videoCount++
		if ext == ".strm" {
			ctx.strmCount++
		}
		lowFull := strings.ToLower(name)
		lowStem := strings.TrimSuffix(lowFull, ext)
		ctx.mediaFullNames[lowFull] = true
		ctx.mediaStems[lowStem] = true
		if multiPartStemRe.MatchString(lowStem) {
			base := strings.TrimSpace(multiPartStemRe.ReplaceAllString(lowStem, ""))
			if base != "" {
				ctx.mediaStems[base] = true
			}
		}
	}
	return ctx, subdirs
}

type orphanClassification struct {
	IsOrphan    bool
	NeedsLibStr bool // 为 true 时仅当所属媒体库确认包含 STRM 文件才判定为孤立残留
	Category    string
	Reason      string
}

// classifyOrphanCandidate 根据当前目录的媒体主文件上下文判断单个附属文件是否为无对应 STRM 的残留文件。
func classifyOrphanCandidate(dirBase, fileName string, dctx dirMediaContext) orphanClassification {
	if dctx.hasDiscDir || strings.HasPrefix(fileName, ".") {
		return orphanClassification{}
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	if !isAllowedOrphanExt(ext) {
		return orphanClassification{}
	}
	lowName := strings.ToLower(fileName)
	lowNoExt := strings.TrimSuffix(lowName, ext)
	dirBaseLow := strings.ToLower(strings.TrimSpace(dirBase))
	isSeasonDir := seasonDirRe.MatchString(strings.TrimSpace(dirBase))

	switch {
	case ext == ".nfo":
		if folderLevelNFOs[lowName] {
			return orphanClassification{}
		}
		if dctx.mediaStems[lowNoExt] || dctx.mediaFullNames[lowNoExt] {
			return orphanClassification{}
		}
		if dctx.strmCount > 0 {
			return orphanClassification{
				IsOrphan: true,
				Category: "nfo",
				Reason:   "同目录无同名 STRM（残留 NFO）",
			}
		}
		if dctx.videoCount == 0 && !dctx.hasNormalSub {
			return orphanClassification{
				IsOrphan:    true,
				NeedsLibStr: true,
				Category:    "nfo",
				Reason:      "所在目录已无 STRM 文件（残留 NFO）",
			}
		}
		return orphanClassification{}

	case ext == ".json":
		if mediainfoSuffixRe.MatchString(lowName) {
			base := mediainfoSuffixRe.ReplaceAllString(lowName, "")
			if dctx.mediaStems[base] || dctx.mediaFullNames[base] {
				return orphanClassification{}
			}
			if dctx.strmCount > 0 {
				return orphanClassification{
					IsOrphan: true,
					Category: "json",
					Reason:   "同目录无同名 STRM（残留 MediaInfo JSON）",
				}
			}
			if dctx.videoCount == 0 {
				return orphanClassification{
					IsOrphan:    true,
					NeedsLibStr: true,
					Category:    "json",
					Reason:      "所在目录已无 STRM 文件（残留 MediaInfo JSON）",
				}
			}
			return orphanClassification{}
		}
		if folderLevelJSONs[lowName] {
			return orphanClassification{}
		}
		if dctx.mediaStems[lowNoExt] || dctx.mediaFullNames[lowNoExt] {
			return orphanClassification{}
		}
		if dctx.strmCount > 0 {
			return orphanClassification{
				IsOrphan: true,
				Category: "json",
				Reason:   "同目录无同名 STRM（残留 JSON）",
			}
		}
		return orphanClassification{}

	case orphanImageExts[ext]:
		if folderArtworkBaseRe.MatchString(lowNoExt) || seasonArtworkBaseRe.MatchString(lowNoExt) {
			return orphanClassification{}
		}
		if dctx.mediaStems[lowNoExt] || dctx.mediaFullNames[lowNoExt] {
			return orphanClassification{}
		}
		if itemArtworkSuffixRe.MatchString(lowNoExt) {
			base := itemArtworkSuffixRe.ReplaceAllString(lowNoExt, "")
			if dctx.mediaStems[base] || dctx.mediaFullNames[base] {
				return orphanClassification{}
			}
			// 兼容 NovaEmby 0.17.94 目录名前缀图（如 电影目录/<目录名>-poster.jpg）
			if !isSeasonDir && dirBaseLow != "" && base == dirBaseLow {
				return orphanClassification{}
			}
			if dctx.strmCount > 0 {
				return orphanClassification{
					IsOrphan: true,
					Category: "image",
					Reason:   "同目录无同名 STRM（残留缩略图/图片）",
				}
			}
			if dctx.videoCount == 0 && !dctx.hasNormalSub {
				return orphanClassification{
					IsOrphan:    true,
					NeedsLibStr: true,
					Category:    "image",
					Reason:      "所在目录已无 STRM 文件（残留缩略图/图片）",
				}
			}
			return orphanClassification{}
		}
		if !isSeasonDir && dirBaseLow != "" && lowNoExt == dirBaseLow {
			return orphanClassification{}
		}
		if dctx.strmCount > 0 {
			return orphanClassification{
				IsOrphan: true,
				Category: "image",
				Reason:   "同目录无同名 STRM（残留图片）",
			}
		}
		return orphanClassification{}
	}
	return orphanClassification{}
}

// scanOrphanRootFS 递归直扫单个媒体库挂载根目录，检出 STRM 目录下无对应 .strm 主文件的残留附属文件。
// 采用逐目录 os.ReadDir 流式扫描，仅将孤立残留写入结果切片，在 40 万+ 规模下保持极低内存占用。
func scanOrphanRootFS(ctx context.Context, target orphanRootTarget, allRootSet map[string]bool, createdAt string, clk clock, onProgress func(dirsDelta, filesDelta int)) (orphanDirScanResult, error) {
	var res orphanDirScanResult
	var pendingLeaf []OrphanFile

	rootClean := filepath.Clean(target.Root)
	pendingDirs, pendingFiles := 0, 0
	flush := func() {
		if (pendingDirs > 0 || pendingFiles > 0) && onProgress != nil {
			onProgress(pendingDirs, pendingFiles)
			pendingDirs, pendingFiles = 0, 0
		}
	}

	var walk func(dir string) error
	walk = func(dir string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		res.ScannedDirs++
		pendingDirs++
		dctx, subdirs := inspectDirEntries(dir, entries)
		res.ScannedStrms += dctx.strmCount
		if dctx.strmCount > 0 {
			res.LibraryHasStrm = true
		}

		dirBase := filepath.Base(dir)
		if !dctx.hasDiscDir {
			for _, d := range entries {
				if d.IsDir() {
					continue
				}
				// 跳过符号链接文件，避免误删或误判跨目录软链
				if d.Type()&os.ModeSymlink != 0 {
					continue
				}
				res.ScannedFiles++
				pendingFiles++
				name := d.Name()
				cl := classifyOrphanCandidate(dirBase, name, dctx)
				if !cl.IsOrphan {
					continue
				}
				fullPath := filepath.Join(dir, name)
				var sz int64
				var modTime string
				if info, err := d.Info(); err == nil {
					sz = info.Size()
					modTime = info.ModTime().In(clk.zone).Format(stampLayout)
				}
				item := OrphanFile{
					Path:        fullPath,
					Dir:         dir,
					FileName:    name,
					Category:    cl.Category,
					Ext:         strings.ToLower(filepath.Ext(name)),
					LibraryName: target.LibraryName,
					FileSize:    sz,
					ModTime:     modTime,
					Reason:      cl.Reason,
					CreatedAt:   createdAt,
				}
				if cl.NeedsLibStr {
					pendingLeaf = append(pendingLeaf, item)
				} else {
					res.Orphans = append(res.Orphans, item)
				}
			}
		}
		if pendingDirs >= 200 || pendingFiles >= 1000 {
			flush()
		}

		for _, sub := range subdirs {
			subClean := filepath.Clean(sub)
			// 若子目录是另一媒体库（或已排除库）的独立根目录，则跳过，避免重复扫描或越界归属
			if subClean != rootClean && allRootSet[subClean] {
				continue
			}
			if err := walk(subClean); err != nil {
				return err
			}
		}
		return nil
	}

	err := walk(rootClean)
	flush()
	if err != nil {
		return res, err
	}
	if res.LibraryHasStrm && len(pendingLeaf) > 0 {
		res.Orphans = append(res.Orphans, pendingLeaf...)
	}
	return res, nil
}

// isPathStrictlyUnderRoots 校验目标路径必须是绝对路径且严格位于任一授权媒体库根目录下。
func isPathStrictlyUnderRoots(targetPath string, roots []string) bool {
	cleanTarget := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleanTarget) {
		return false
	}
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		cleanRoot := filepath.Clean(r)
		if !filepath.IsAbs(cleanRoot) {
			continue
		}
		rel, err := filepath.Rel(cleanRoot, cleanTarget)
		if err != nil {
			continue
		}
		if rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// OrphanDeleteFailure 记录单个残留文件删除失败的原因。
type OrphanDeleteFailure struct {
	ID       int64  `json:"id"`
	FileName string `json:"fileName"`
	Path     string `json:"path"`
	Error    string `json:"error"`
}

// OrphanDeleteOutcome 汇总一次残留文件清理的执行结果。
type OrphanDeleteOutcome struct {
	DeletedIDs       []int64
	SkippedIDs       []int64
	FreedBytes       int64
	PermissionDenied bool
	Failed           []OrphanDeleteFailure
}

// deleteOrphanFilesSafely 在删除每个磁盘残留文件前逐一执行路径白名单、扩展名、常规文件与实时目录复核，
// 确保绝不删除 .strm/视频文件、目录、软链或刚刚恢复了同名 STRM 的附属文件。
func deleteOrphanFilesSafely(ctx context.Context, files []OrphanFile, allowedRoots []string) OrphanDeleteOutcome {
	out := OrphanDeleteOutcome{
		DeletedIDs: []int64{},
		SkippedIDs: []int64{},
		Failed:     []OrphanDeleteFailure{},
	}
	if len(files) == 0 {
		return out
	}

	// 按目录分组，每个目录只读取一次做实时复核
	byDir := make(map[string][]OrphanFile)
	dirOrder := make([]string, 0)
	for _, f := range files {
		d := filepath.Clean(filepath.Dir(f.Path))
		if _, ok := byDir[d]; !ok {
			dirOrder = append(dirOrder, d)
		}
		byDir[d] = append(byDir[d], f)
	}

	for _, dir := range dirOrder {
		group := byDir[dir]
		if ctx.Err() != nil {
			for _, f := range group {
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: "清理超时或已取消",
				})
			}
			continue
		}

		// 实时读取目录构建最新主媒体文件集合
		entries, readErr := os.ReadDir(dir)
		var dctx dirMediaContext
		if readErr == nil {
			dctx, _ = inspectDirEntries(dir, entries)
		}
		dirBase := filepath.Base(dir)

		for _, f := range group {
			cleanPath := filepath.Clean(f.Path)
			if cleanPath != f.Path || !isPathStrictlyUnderRoots(cleanPath, allowedRoots) {
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: "文件路径不在当前 NovaEmby 媒体库挂载范围内，已拒绝删除",
				})
				continue
			}
			if !isAllowedOrphanExt(filepath.Ext(cleanPath)) {
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: "仅允许删除 NFO/JSON/图片附属文件，已拒绝删除该类型文件",
				})
				continue
			}

			info, statErr := os.Lstat(cleanPath)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					// 磁盘上已不存在，直接从本地结果表清理
					out.DeletedIDs = append(out.DeletedIDs, f.ID)
					continue
				}
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: fmt.Sprintf("读取文件状态失败: %v", statErr),
				})
				continue
			}
			if !info.Mode().IsRegular() {
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: "目标不是普通文件（目录或符号链接），已拒绝删除",
				})
				continue
			}

			// 实时复核：若扫描后该目录新出现了同名 .strm/视频文件，自动跳过删除并移出残留列表
			if readErr == nil {
				cl := classifyOrphanCandidate(dirBase, filepath.Base(cleanPath), dctx)
				if !cl.IsOrphan {
					out.SkippedIDs = append(out.SkippedIDs, f.ID)
					continue
				}
			}

			if err := os.Remove(cleanPath); err != nil {
				if os.IsNotExist(err) {
					out.DeletedIDs = append(out.DeletedIDs, f.ID)
					continue
				}
				errMsg := err.Error()
				if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EROFS) {
					out.PermissionDenied = true
					errMsg = "无目录写入权限（插件可能以 nobody 运行或媒体目录为只读挂载），可使用「清理脚本 (.sh)」在宿主机/NAS 执行"
				}
				out.Failed = append(out.Failed, OrphanDeleteFailure{
					ID: f.ID, FileName: f.FileName, Path: f.Path, Error: errMsg,
				})
				continue
			}
			out.DeletedIDs = append(out.DeletedIDs, f.ID)
			sz := f.FileSize
			if sz <= 0 {
				sz = info.Size()
			}
			out.FreedBytes += sz
		}
	}
	return out
}

// formatOrphanCSV 生成 UTF-8 BOM CSV，方便在 Excel 中直接打开排查。
func formatOrphanCSV(items []OrphanFile) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"媒体库", "类型", "文件名", "所在目录", "完整路径", "大小(字节)", "修改时间", "判定原因"})
	catLabel := map[string]string{"nfo": "NFO", "json": "JSON", "image": "图片"}
	for _, it := range items {
		cl := catLabel[it.Category]
		if cl == "" {
			cl = it.Category
		}
		_ = w.Write([]string{
			it.LibraryName,
			cl,
			it.FileName,
			it.Dir,
			it.Path,
			fmt.Sprintf("%d", it.FileSize),
			it.ModTime,
			it.Reason,
		})
	}
	w.Flush()
	return buf.Bytes()
}

// shellSingleQuote 使用 POSIX 单引号安全转义文件路径。
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// formatOrphanShellScript 生成可在宿主机 / NAS 直接执行的只删残留附属文件的安全清理脚本。
func formatOrphanShellScript(items []OrphanFile, generatedAt string) []byte {
	var buf bytes.Buffer
	var totalBytes int64
	valid := make([]OrphanFile, 0, len(items))
	for _, it := range items {
		if !isAllowedOrphanExt(filepath.Ext(it.Path)) {
			continue
		}
		if strings.ContainsAny(it.Path, "\r\n\x00") {
			continue
		}
		valid = append(valid, it)
		totalBytes += it.FileSize
	}

	fmt.Fprintf(&buf, "#!/usr/bin/env sh\n")
	fmt.Fprintf(&buf, "# NovaForge STRM 残留附属文件清理脚本\n")
	fmt.Fprintf(&buf, "# 生成时间: %s\n", generatedAt)
	fmt.Fprintf(&buf, "# 待清理文件数: %d（合计 %d 字节）\n", len(valid), totalBytes)
	fmt.Fprintf(&buf, "# 说明: 仅包含无对应 .strm 的残留 NFO / JSON / 图片文件，绝不含 .strm 或视频文件。\n")
	fmt.Fprintf(&buf, "# 提示: 若宿主机路径与容器内挂载路径前缀不同，执行前可用 sed 替换路径前缀。\n")
	fmt.Fprintf(&buf, "set -eu\n\n")

	for _, it := range valid {
		fmt.Fprintf(&buf, "rm -f -- %s\n", shellSingleQuote(it.Path))
	}
	fmt.Fprintf(&buf, "\necho \"清理完成，共处理 %d 个残留附属文件。\"\n", len(valid))
	return buf.Bytes()
}
