package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jenley/novaemby-plugins/sdk"
)

func touchFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestScanOrphanRootFS_WashResidueAndZeroFalsePositives(t *testing.T) {
	root := t.TempDir()

	// 1. 复现真实截图场景：诛仙洗版后旧 strm 被删，留下 --mediainfo.json / --thumb.jpg / -.nfo
	zhuxianDir := filepath.Join(root, "诛仙 (2022) {tmdb-196114}")
	touchFile(t, filepath.Join(zhuxianDir, "tvshow.nfo"), "<tvshow/>")
	touchFile(t, filepath.Join(zhuxianDir, "poster.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "fanart.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "clearlogo.png"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "backdrop1.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "season01-poster.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "season-all-poster.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "season-specials-poster.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, ".actors", "actor_a.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "extrafanart", "extra_01.jpg"), "img")
	touchFile(t, filepath.Join(zhuxianDir, "metadata", "thumb_01.jpg"), "img")

	s1 := filepath.Join(zhuxianDir, "Season 1")
	touchFile(t, filepath.Join(s1, "season.nfo"), "<season/>")
	touchFile(t, filepath.Join(s1, "poster.jpg"), "img")
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.SDR.H265.strm"), "http://example/1")
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.SDR.H265.nfo"), "<episodedetails/>")
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.SDR.H265-mediainfo.json"), "{}")
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.SDR.H265-thumb.jpg"), "img")
	// 洗版残留的 3 个垃圾文件
	orphanJSON := filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.WEB-DL.SDR.H265--mediainfo.json")
	orphanThumb := filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.WEB-DL.SDR.H265--thumb.jpg")
	orphanNFO := filepath.Join(s1, "诛仙.2022.S01E01.第1集.2160p.WEB-DL.SDR.H265-.nfo")
	touchFile(t, orphanJSON, "{}")
	touchFile(t, orphanThumb, "jpg-bytes")
	touchFile(t, orphanNFO, "<nfo/>")
	// 同目录字幕和 trickplay 目录应被安全忽略
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.旧版.zh.ass"), "sub")
	touchFile(t, filepath.Join(s1, "诛仙.2022.S01E01.trickplay", "00001.jpg"), "sprite")

	// 2. 反向边界：当前 strm 本身带尾部 "-" 时，对应 --mediainfo.json / --thumb.jpg / -.nfo 必须判定为正常，绝不误报
	s2 := filepath.Join(zhuxianDir, "Season 2")
	touchFile(t, filepath.Join(s2, "大主宰.2023.S01E01.第1集.2160p.WEB-DL.SDR.H265-.strm"), "http://example/2")
	touchFile(t, filepath.Join(s2, "大主宰.2023.S01E01.第1集.2160p.WEB-DL.SDR.H265--mediainfo.json"), "{}")
	touchFile(t, filepath.Join(s2, "大主宰.2023.S01E01.第1集.2160p.WEB-DL.SDR.H265--thumb.jpg"), "img")
	touchFile(t, filepath.Join(s2, "大主宰.2023.S01E01.第1集.2160p.WEB-DL.SDR.H265-.nfo"), "<nfo/>")

	// 3. 电影目录：支持 movie.nfo、目录名前缀图（0.17.94）、cd1 多段电影及 .strm-mediainfo.json
	mvDir := filepath.Join(root, "流浪地球2 (2023) {tmdb-842675}")
	touchFile(t, filepath.Join(mvDir, "movie.nfo"), "<movie/>")
	touchFile(t, filepath.Join(mvDir, "流浪地球2 (2023) {tmdb-842675}-poster.jpg"), "img")
	touchFile(t, filepath.Join(mvDir, "流浪地球2.2023.2160p.cd1.strm"), "http://example/cd1")
	touchFile(t, filepath.Join(mvDir, "流浪地球2.2023.2160p.cd2.strm"), "http://example/cd2")
	touchFile(t, filepath.Join(mvDir, "流浪地球2.2023.2160p.nfo"), "<movie/>")
	touchFile(t, filepath.Join(mvDir, "流浪地球2.2023.2160p.cd1.strm-mediainfo.json"), "{}")
	orphanMovieNFO := filepath.Join(mvDir, "流浪地球2.2023.1080p.WEB-DL.nfo")
	touchFile(t, orphanMovieNFO, "<old/>")

	// 4. 整片 strm 已被删除的孤立叶子目录（仅剩残留附属文件 + 目录级 poster.jpg）
	deadDir := filepath.Join(root, "已删影片 (2020)")
	touchFile(t, filepath.Join(deadDir, "poster.jpg"), "keep-folder-art")
	orphanDeadJSON := filepath.Join(deadDir, "已删影片.2020.1080p-mediainfo.json")
	orphanDeadNFO := filepath.Join(deadDir, "已删影片.2020.1080p.nfo")
	orphanDeadThumb := filepath.Join(deadDir, "已删影片.2020.1080p-thumb.jpg")
	touchFile(t, orphanDeadJSON, "{}")
	touchFile(t, orphanDeadNFO, "<movie/>")
	touchFile(t, orphanDeadThumb, "img")

	// 5. 蓝光原盘目录（含 BDMV 子目录）应完整跳过
	bdmvDir := filepath.Join(root, "原盘电影 (2021)")
	touchFile(t, filepath.Join(bdmvDir, "BDMV", "index.bdmv"), "bdmv")
	touchFile(t, filepath.Join(bdmvDir, "原盘电影.nfo"), "<movie/>")

	res, err := scanOrphanRootFS(context.Background(), orphanRootTarget{Root: root, LibraryName: "国漫"}, map[string]bool{filepath.Clean(root): true}, "2026-12-23 10:30:00", newClock("UTC"), nil)
	if err != nil {
		t.Fatalf("scanOrphanRootFS: %v", err)
	}
	if !res.LibraryHasStrm {
		t.Fatalf("expected LibraryHasStrm=true")
	}

	got := map[string]string{}
	for _, it := range res.Orphans {
		got[it.Path] = it.Category
	}

	want := map[string]string{
		orphanJSON:      "json",
		orphanThumb:     "image",
		orphanNFO:       "nfo",
		orphanMovieNFO:  "nfo",
		orphanDeadJSON:  "json",
		orphanDeadNFO:   "nfo",
		orphanDeadThumb: "image",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d orphans (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for p, cat := range want {
		if got[p] != cat {
			t.Fatalf("orphan %s category = %q, want %q", p, got[p], cat)
		}
	}
}

func TestScanOrphanRootFS_NonStrmLocalLibraryUntouched(t *testing.T) {
	root := t.TempDir()
	mvDir := filepath.Join(root, "LocalMovie")
	touchFile(t, filepath.Join(mvDir, "LocalMovie.mkv"), "video")
	touchFile(t, filepath.Join(mvDir, "OldMovie.nfo"), "<old/>")
	touchFile(t, filepath.Join(mvDir, "OldMovie-mediainfo.json"), "{}")

	res, err := scanOrphanRootFS(context.Background(), orphanRootTarget{Root: root, LibraryName: "本地电影"}, map[string]bool{filepath.Clean(root): true}, "2026-12-23 10:30:00", newClock("UTC"), nil)
	if err != nil {
		t.Fatalf("scanOrphanRootFS: %v", err)
	}
	if res.LibraryHasStrm || len(res.Orphans) != 0 {
		t.Fatalf("expected non-strm local library untouched, got hasStrm=%v orphans=%v", res.LibraryHasStrm, res.Orphans)
	}
}

func TestEndToEndOrphanScanDeleteSecurityAndExport(t *testing.T) {
	const secretKey = "orphan-test-admin-key"

	mediaRoot := t.TempDir()
	guomanDir := filepath.Join(mediaRoot, "国漫")
	s1 := filepath.Join(guomanDir, "诛仙 (2022)", "Season 1")
	validStrm := filepath.Join(s1, "诛仙.S01E01.2160p.strm")
	validNFO := filepath.Join(s1, "诛仙.S01E01.2160p.nfo")
	orphan1 := filepath.Join(s1, "诛仙.S01E01.1080p--mediainfo.json")
	orphan2 := filepath.Join(s1, "诛仙.S01E01.1080p--thumb.jpg")
	orphanRestored := filepath.Join(s1, "诛仙.S01E02.1080p.nfo")
	touchFile(t, validStrm, "http://example/1")
	touchFile(t, validNFO, "<nfo/>")
	touchFile(t, orphan1, `{"streams":[]}`)
	touchFile(t, orphan2, "jpgdata")
	touchFile(t, orphanRestored, "<nfo/>")

	mockNova := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != secretKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/emby/Library/VirtualFolders":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"ItemId": "lib-gm", "Name": "国漫", "CollectionType": "tvshows", "Locations": []string{guomanDir}},
			})
		case "/emby/Items/Counts":
			_ = json.NewEncoder(w).Encode(map[string]any{"MovieCount": 0, "SeriesCount": 1, "EpisodeCount": 1})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}, "TotalRecordCount": 0})
		}
	}))
	defer mockNova.Close()

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	app.version = "1.3.0"
	app.setConfig(sdk.Config{
		"serverUrl":    mockNova.URL,
		"serverApiKey": secretKey,
	})
	routes := app.routes()
	admin := &sdk.User{ID: "u1", Name: "admin", IsAdmin: true}

	// 1. 仅直扫 STRM 残留文件
	if _, err := app.executeFastScan(context.Background(), nil, "orphan", nil); err != nil {
		t.Fatalf("executeFastScan(orphan): %v", err)
	}

	// 2. 查询接口返回 3 个残留
	listResp := routes["GET /novaforge/api/orphan-files"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{},
	})
	if listResp.Status != http.StatusOK {
		t.Fatalf("list orphans status=%d body=%s", listResp.Status, string(listResp.Body))
	}
	var listPayload struct {
		Items   []OrphanFile  `json:"items"`
		Total   int64         `json:"total"`
		Summary OrphanSummary `json:"summary"`
	}
	if err := json.Unmarshal(listResp.Body, &listPayload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listPayload.Total != 3 || listPayload.Summary.JSONCount != 1 || listPayload.Summary.ImageCount != 1 || listPayload.Summary.NFOCount != 1 {
		t.Fatalf("unexpected orphan list summary: total=%d sum=%+v", listPayload.Total, listPayload.Summary)
	}

	// 3. 导出 CSV 和 .sh 脚本
	csvResp := routes["GET /novaforge/api/orphan-files/export"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"format": {"csv"}},
	})
	if csvResp.Status != http.StatusOK || !strings.Contains(string(csvResp.Body), "诛仙.S01E01.1080p--mediainfo.json") {
		t.Fatalf("unexpected csv export: status=%d", csvResp.Status)
	}
	shResp := routes["GET /novaforge/api/orphan-files/export"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"format": {"sh"}},
	})
	shBody := string(shResp.Body)
	if shResp.Status != http.StatusOK || !strings.Contains(shBody, "rm -f -- ") {
		t.Fatalf("unexpected sh export: status=%d body=%s", shResp.Status, shBody)
	}
	for _, line := range strings.Split(shBody, "\n") {
		if strings.HasPrefix(line, "rm -f -- ") && strings.Contains(line, ".strm'") {
			t.Fatalf("SECURITY VIOLATION: sh script attempted to remove strm file: %s", line)
		}
	}

	// 4. 实时目录复核（TOCTOU 安全保障）：删除前恢复 S01E02.1080p.strm，则 orphanRestored 必须被跳过而非误删！
	touchFile(t, filepath.Join(s1, "诛仙.S01E02.1080p.strm"), "http://example/restored")

	// 缺少 confirm:true 必须拒绝
	noConfirmResp := routes["POST /novaforge/api/orphan-files/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body:    []byte(`{"deleteAll":true,"confirm":false}`),
	})
	if noConfirmResp.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm:true, got %d", noConfirmResp.Status)
	}

	// 执行一键清理
	delResp := routes["POST /novaforge/api/orphan-files/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body:    []byte(`{"deleteAll":true,"confirm":true}`),
	})
	if delResp.Status != http.StatusOK {
		t.Fatalf("delete orphans status=%d body=%s", delResp.Status, string(delResp.Body))
	}
	var delOut struct {
		DeletedCount int `json:"deletedCount"`
		SkippedCount int `json:"skippedCount"`
		FailedCount  int `json:"failedCount"`
	}
	if err := json.Unmarshal(delResp.Body, &delOut); err != nil {
		t.Fatalf("decode delete result: %v", err)
	}
	if delOut.DeletedCount != 2 || delOut.SkippedCount != 1 || delOut.FailedCount != 0 {
		t.Fatalf("unexpected delete result: %+v", delOut)
	}

	// 验证磁盘状态：orphan1/orphan2 已删除，validStrm/validNFO/orphanRestored 完好无损
	if _, err := os.Stat(orphan1); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", orphan1)
	}
	if _, err := os.Stat(orphan2); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", orphan2)
	}
	for _, keep := range []string{validStrm, validNFO, orphanRestored} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain intact, err=%v", keep, err)
		}
	}
}

func TestFastScanAndDetect_01794Alignment(t *testing.T) {
	// 0.17.94 内联预告与花絮过滤
	if isVideoOrStrm("Show.S01E01-trailer.strm") {
		t.Fatalf("expected inline trailer strm ignored")
	}
	if isVideoOrStrm("Show.S01E01-featurette.mkv") {
		t.Fatalf("expected inline featurette mkv ignored")
	}
	if !isVideoOrStrm("Show.S01E01.2160p.strm") {
		t.Fatalf("expected normal episode strm accepted")
	}

	// 0.17.94 1x01 与带剧名前缀季目录 & 日期集
	k1, skip1 := episodeDuplicateKey(MediaItem{SeriesID: "s1", Path: "/media/tv/Show/Show Season 2/Show.2x05.1080p.strm"})
	k2, skip2 := episodeDuplicateKey(MediaItem{SeriesID: "s1", Path: "/media/tv/Show/Season 2/Show.S02E05.2160p.strm"})
	if skip1 || skip2 || k1 != "series:s1:S2E5" || k1 != k2 {
		t.Fatalf("expected 2x05 and S02E05 to match, got k1=%q k2=%q", k1, k2)
	}
	kd, skipd := episodeDuplicateKey(MediaItem{SeriesID: "s2", Path: "/media/tv/Daily/Season 2026/Daily.2026-12-23.1080p.strm"})
	if skipd || kd != "series:s2:D2026-12-23" {
		t.Fatalf("expected date episode key, got %q skip=%v", kd, skipd)
	}

	// SA / Symedia 常见 [tmdbid=xxx] / {tmdbid-xxx} 标签识别
	name1, id1 := extractSeriesMeta("/media/国漫/诛仙 (2022) [tmdbid=196114]")
	if name1 != "诛仙" || id1 != "196114" {
		t.Fatalf("expected 诛仙 / 196114, got %q / %q", name1, id1)
	}
	name2, id2 := extractSeriesMeta("/media/国漫/大主宰 (2023) {tmdbid-223344}")
	if name2 != "大主宰" || id2 != "223344" {
		t.Fatalf("expected 大主宰 / 223344, got %q / %q", name2, id2)
	}

	// seriesLookupIndex 路径与 TMDB 内存 O(1) 命中
	idx := newSeriesLookupIndex()
	idx.add("sr-1", "/media/国漫/诛仙 (2022) [tmdbid=196114]", "196114")
	gotIDs := idx.match(map[string]struct{}{"/media/国漫/诛仙 (2022) [tmdbid=196114]": {}}, "196114")
	if len(gotIDs) != 1 || gotIDs[0] != "sr-1" {
		t.Fatalf("expected [sr-1], got %v", gotIDs)
	}
}
