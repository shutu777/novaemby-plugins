package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	seasonFromPathRe           = regexp.MustCompile(`(?i)[/\\][^/\\]*Season\s+(\d+)[/\\]`)
	episodeFromFilenameRe      = regexp.MustCompile(`(?i)S\d+E(\d+)`)
	multiEpisodeRangeRe        = regexp.MustCompile(`(?i)S(\d+)E(\d+)-E?(\d+)`)
	multiEpisodeXRangeRe       = regexp.MustCompile(`(?i)(?:^|[.\-_\s/\\])(\d{1,2})x(\d{1,3})(?:-|x)(\d{1,3})(?:$|[.\-_\s])`)
	episodeXFormatRe           = regexp.MustCompile(`(?i)(?:^|[.\-_\s/\\])(\d{1,2})x(\d{1,3})(?:$|[.\-_\s])`)
	multiEpisodeEPRangeRe      = regexp.MustCompile(`(?i)(?:^|[.\-_\s/\\])EP(\d+)-E?P?(\d+)`)
	multiEpisodeChineseRangeRe = regexp.MustCompile(`第(\d+)[\-~](\d+)集`)
	episodeEPFormatRe          = regexp.MustCompile(`(?i)(?:^|[.\-_\s/\\])EP(\d+)`)
	episodeWordFormatRe        = regexp.MustCompile(`(?i)(?:^|[.\-_\s/\\])Episode\s*(\d+)(?:$|[.\-_\s])`)
	episodeChineseRe           = regexp.MustCompile(`第(\d+)集`)
	episodeDateRe              = regexp.MustCompile(`(?:^|[.\-_\s/\\])((?:19|20)\d{2})[.\-_](\d{2})[.\-_](\d{2})(?:$|[.\-_\s])`)
	episodeBareNumberRe        = regexp.MustCompile(`[/\\](\d+)\.[^/\\]+$`)
	episodeLastNumberRe        = regexp.MustCompile(`(\d+)\.[^./\\]+$`)
)

// providerID 不区分大小写读取外部 ID（Tmdb / Imdb 等），忽略空值与 "0"。
func providerID(providers map[string]string, key string) string {
	if len(providers) == 0 {
		return ""
	}
	if v, ok := providers[key]; ok {
		v = strings.TrimSpace(v)
		if v != "" && v != "0" {
			return v
		}
	}
	for k, v := range providers {
		if strings.EqualFold(k, key) {
			v = strings.TrimSpace(v)
			if v != "" && v != "0" {
				return v
			}
		}
	}
	return ""
}

// DetectScrapeAnomalies 检测 Movie 和 Series 中缺少封面或缺少 TMDB/IMDB 外部 ID 的条目。
func DetectScrapeAnomalies(items []MediaItem, createdAt string) []ScrapeAnomaly {
	var out []ScrapeAnomaly
	for _, it := range items {
		if it.Type != "Movie" && it.Type != "Series" {
			continue
		}
		missingPoster := !it.HasPoster
		hasTmdb := providerID(it.ProviderIDs, "Tmdb") != ""
		hasImdb := providerID(it.ProviderIDs, "Imdb") != ""
		missingProvider := !hasTmdb && !hasImdb
		if missingPoster || missingProvider {
			out = append(out, ScrapeAnomaly{
				ItemID:          it.ItemID,
				Name:            it.Name,
				Type:            it.Type,
				MissingPoster:   missingPoster,
				MissingProvider: missingProvider,
				Path:            it.Path,
				LibraryName:     it.LibraryName,
				CreatedAt:       createdAt,
			})
		}
	}
	return out
}

// resolveSeasonNumber 优先从路径提取 Season 编号，失败时回退 ParentIndexNumber。
func resolveSeasonNumber(item MediaItem) int {
	if m := seasonFromPathRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return item.ParentIndexNumber
}

// resolveEpisodeNumber 提取单集集号及其可靠性标记。
func resolveEpisodeNumber(item MediaItem) (int, bool) {
	if m := episodeFromFilenameRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, true
		}
	}
	if m := episodeXFormatRe.FindStringSubmatch(item.Path); len(m) == 3 {
		if n, err := strconv.Atoi(m[2]); err == nil {
			return n, true
		}
	}
	if m := episodeEPFormatRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, true
		}
	}
	if m := episodeWordFormatRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, true
		}
	}
	if m := episodeChineseRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, true
		}
	}
	if m := episodeBareNumberRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, true
		}
	}
	if m := episodeLastNumberRe.FindStringSubmatch(item.Path); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n, false
		}
	}
	return item.IndexNumber, false
}

// episodeDuplicateKey 生成剧集单集的重复分组键；多集合并文件独立分组，避免与单集碰撞。
func episodeDuplicateKey(item MediaItem) (string, bool) {
	seasonNum := resolveSeasonNumber(item)

	if m := multiEpisodeRangeRe.FindStringSubmatch(item.Path); len(m) == 4 {
		sn := seasonNum
		if s, err := strconv.Atoi(m[1]); err == nil && !seasonFromPathRe.MatchString(item.Path) {
			sn = s
		}
		return fmt.Sprintf("series:%s:S%dE%s-%s", item.SeriesID, sn, m[2], m[3]), false
	}
	if m := multiEpisodeXRangeRe.FindStringSubmatch(item.Path); len(m) == 4 {
		sn := seasonNum
		if s, err := strconv.Atoi(m[1]); err == nil && !seasonFromPathRe.MatchString(item.Path) {
			sn = s
		}
		return fmt.Sprintf("series:%s:S%dE%s-%s", item.SeriesID, sn, m[2], m[3]), false
	}
	if m := multiEpisodeEPRangeRe.FindStringSubmatch(item.Path); len(m) == 3 {
		return fmt.Sprintf("series:%s:S%dEP%s-%s", item.SeriesID, seasonNum, m[1], m[2]), false
	}
	if m := multiEpisodeChineseRangeRe.FindStringSubmatch(item.Path); len(m) == 3 {
		return fmt.Sprintf("series:%s:S%dE%s-%s", item.SeriesID, seasonNum, m[1], m[2]), false
	}
	if !episodeFromFilenameRe.MatchString(item.Path) && !episodeXFormatRe.MatchString(item.Path) {
		if m := episodeDateRe.FindStringSubmatch(item.Path); len(m) == 4 {
			return fmt.Sprintf("series:%s:D%s-%s-%s", item.SeriesID, m[1], m[2], m[3]), false
		}
	}

	if m := episodeXFormatRe.FindStringSubmatch(item.Path); len(m) == 3 && !seasonFromPathRe.MatchString(item.Path) {
		if s, err := strconv.Atoi(m[1]); err == nil {
			seasonNum = s
		}
	}
	epNum, reliable := resolveEpisodeNumber(item)
	if epNum == 0 && !reliable {
		return "", true
	}
	return fmt.Sprintf("series:%s:S%dE%d", item.SeriesID, seasonNum, epNum), false
}

// detectDuplicateMovies 对电影按 TMDB ID 分组，返回重复条目。
// crossLibrary 为 true 时跨所有媒体库归并；为 false 时按「TMDB ID + 媒体库」同库分组。
func detectDuplicateMovies(movies []MediaItem, createdAt string, crossLibrary bool) []DuplicateMedia {
	groups := make(map[string][]MediaItem)
	for _, item := range movies {
		if item.Type != "Movie" {
			continue
		}
		tmdbID := providerID(item.ProviderIDs, "Tmdb")
		if tmdbID == "" {
			continue
		}
		key := "tmdb:movie:" + tmdbID
		if !crossLibrary && item.LibraryName != "" {
			key += ":lib:" + item.LibraryName
		}
		groups[key] = append(groups[key], item)
	}
	var out []DuplicateMedia
	for key, list := range groups {
		if len(list) < 2 {
			continue
		}
		groupName := list[0].Name
		for _, it := range list {
			out = append(out, DuplicateMedia{
				GroupKey:    key,
				GroupName:   groupName,
				ItemID:      it.ItemID,
				Name:        it.Name,
				Type:        it.Type,
				Path:        it.Path,
				LibraryName: it.LibraryName,
				FileSize:    it.FileSize,
				Width:       it.Width,
				Height:      it.Height,
				CreatedAt:   createdAt,
			})
		}
	}
	return out
}

// detectDuplicateSeriesEpisodes 对同一部剧（同一个 SeriesID）的单集检测重复。
// 按 Series 逐部调用可在 40 万+ 单集规模下保持极低内存占用。
func detectDuplicateSeriesEpisodes(episodes []MediaItem, seriesName, createdAt string) []DuplicateMedia {
	if len(episodes) < 2 {
		return nil
	}
	groups := make(map[string][]MediaItem)
	for _, it := range episodes {
		if it.SeriesID == "" {
			continue
		}
		key, skip := episodeDuplicateKey(it)
		if skip {
			continue
		}
		groups[key] = append(groups[key], it)
	}
	var out []DuplicateMedia
	for key, list := range groups {
		if len(list) < 2 {
			continue
		}
		first := list[0]
		sName := seriesName
		if sName == "" {
			sName = first.SeriesName
		}
		prefix := "series:" + first.SeriesID + ":"
		seasonEp := strings.TrimPrefix(key, prefix)
		groupName := strings.TrimSpace(sName + " " + seasonEp)
		for _, it := range list {
			out = append(out, DuplicateMedia{
				GroupKey:    key,
				GroupName:   groupName,
				ItemID:      it.ItemID,
				Name:        it.Name,
				Type:        it.Type,
				Path:        it.Path,
				LibraryName: it.LibraryName,
				FileSize:    it.FileSize,
				Width:       it.Width,
				Height:      it.Height,
				CreatedAt:   createdAt,
			})
		}
	}
	return out
}

// DetectDuplicateMedia 纯逻辑检测重复媒体（供单元测试直接调用）。
func DetectDuplicateMedia(items []MediaItem, createdAt string) []DuplicateMedia {
	var movies []MediaItem
	bySeries := make(map[string][]MediaItem)
	seriesNames := make(map[string]string)

	for _, it := range items {
		switch it.Type {
		case "Movie":
			movies = append(movies, it)
		case "Series":
			if it.ItemID != "" && it.Name != "" {
				seriesNames[it.ItemID] = it.Name
			}
		case "Episode":
			if it.SeriesID == "" {
				continue
			}
			if it.SeriesName != "" && seriesNames[it.SeriesID] == "" {
				seriesNames[it.SeriesID] = it.SeriesName
			}
			bySeries[it.SeriesID] = append(bySeries[it.SeriesID], it)
		}
	}

	out := detectDuplicateMovies(movies, createdAt, false)
	for sid, eps := range bySeries {
		out = append(out, detectDuplicateSeriesEpisodes(eps, seriesNames[sid], createdAt)...)
	}
	return out
}
