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
	"sync"
	"testing"

	"github.com/jenley/novaemby-plugins/sdk"
)

func TestValidateLoopbackServerURL_SSRFProtection(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", "http://127.0.0.1:8098"},
		{"  ", "http://127.0.0.1:8098"},
		{"http://127.0.0.1:8098", "http://127.0.0.1:8098"},
		{"http://127.0.0.1:8098/", "http://127.0.0.1:8098"},
		{"http://localhost:8098", "http://localhost:8098"},
		{"https://[::1]:8443", "https://[::1]:8443"},
	}
	for _, tc := range valid {
		got, err := validateLoopbackServerURL(tc.in)
		if err != nil {
			t.Fatalf("expected valid %q, got error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("validateLoopbackServerURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"http://192.168.1.10:8096",
		"https://evil.example.com",
		"http://169.254.169.254/latest/meta-data",
		"http://user:pass@127.0.0.1:8096",
		"http://127.0.0.1:8096/emby",
		"http://127.0.0.1:8096?x=1",
		"ftp://127.0.0.1:8096",
		"http://127.0.0.1.evil.com:8096",
	}
	for _, raw := range invalid {
		if _, err := validateLoopbackServerURL(raw); err == nil {
			t.Fatalf("expected SSRF/invalid URL %q to be rejected", raw)
		}
	}
}

func TestValidateItemID(t *testing.T) {
	for _, okID := range []string{"64706", "abc_123-XYZ", "e1f774e0dc7c"} {
		if err := validateItemID(okID); err != nil {
			t.Fatalf("expected %q valid, got %v", okID, err)
		}
	}
	for _, badID := range []string{"", "../etc/passwd", "123?api_key=x", "123/456", "123 456", strings.Repeat("a", 129)} {
		if err := validateItemID(badID); err == nil {
			t.Fatalf("expected %q invalid", badID)
		}
	}
}

func TestDetectScrapeAnomalies(t *testing.T) {
	items := []MediaItem{
		{ItemID: "1", Name: "正常电影", Type: "Movie", HasPoster: true, ProviderIDs: map[string]string{"Tmdb": "100"}},
		{ItemID: "2", Name: "缺封面电影", Type: "Movie", HasPoster: false, ProviderIDs: map[string]string{"tmdb": "101"}},
		{ItemID: "3", Name: "缺ID剧集", Type: "Series", HasPoster: true, ProviderIDs: map[string]string{}},
		{ItemID: "4", Name: "两者都缺", Type: "Movie", HasPoster: false, ProviderIDs: map[string]string{"Tmdb": "0"}},
		{ItemID: "5", Name: "单集不检查", Type: "Episode", HasPoster: false, ProviderIDs: map[string]string{}},
	}
	got := DetectScrapeAnomalies(items, "2026-12-07 10:00:00")
	if len(got) != 3 {
		t.Fatalf("got %d anomalies, want 3", len(got))
	}
	if got[0].ItemID != "2" || !got[0].MissingPoster || got[0].MissingProvider {
		t.Fatalf("unexpected anomaly[0]: %+v", got[0])
	}
	if got[1].ItemID != "3" || got[1].MissingPoster || !got[1].MissingProvider {
		t.Fatalf("unexpected anomaly[1]: %+v", got[1])
	}
	if got[2].ItemID != "4" || !got[2].MissingPoster || !got[2].MissingProvider {
		t.Fatalf("unexpected anomaly[2]: %+v", got[2])
	}
}

func TestDetectDuplicateMedia(t *testing.T) {
	items := []MediaItem{
		// 同库同 TMDB 电影 -> 重复
		{ItemID: "m1", Name: "流浪地球2", Type: "Movie", LibraryName: "华语电影", ProviderIDs: map[string]string{"Tmdb": "842675"}, FileSize: 10 << 30},
		{ItemID: "m2", Name: "流浪地球2", Type: "Movie", LibraryName: "华语电影", ProviderIDs: map[string]string{"Tmdb": "842675"}, FileSize: 20 << 30},
		// 不同库同 TMDB 电影 -> 不重复
		{ItemID: "m3", Name: "流浪地球2", Type: "Movie", LibraryName: "4K电影", ProviderIDs: map[string]string{"Tmdb": "842675"}, FileSize: 40 << 30},
		// 同剧同季同集 -> 重复（验证 Season 路径优先于错误的 ParentIndexNumber）
		{ItemID: "s1", Name: "测试剧集", Type: "Series"},
		{ItemID: "e1", Name: "第5集", Type: "Episode", SeriesID: "s1", ParentIndexNumber: 20, Path: "/media/tv/Show/Season 400/Show.S400E05.1080p.strm", FileSize: 1 << 30},
		{ItemID: "e2", Name: "第5集", Type: "Episode", SeriesID: "s1", ParentIndexNumber: 20, Path: "/media/tv/Show/Season 400/Show.S400E05.2160p.strm", FileSize: 3 << 30},
		// 多集合并文件与单集不碰撞
		{ItemID: "e3", Name: "第13-18集", Type: "Episode", SeriesID: "s1", ParentIndexNumber: 4, Path: "/media/tv/Show/Season 4/Show.S04E13-E18.strm"},
		{ItemID: "e4", Name: "第13集", Type: "Episode", SeriesID: "s1", ParentIndexNumber: 4, Path: "/media/tv/Show/Season 4/Show.S04E13.strm"},
	}

	dups := DetectDuplicateMedia(items, "2026-12-07 10:00:00")
	if len(dups) != 4 {
		t.Fatalf("got %d duplicate rows, want 4: %+v", len(dups), dups)
	}
	ids := map[string]bool{}
	for _, d := range dups {
		ids[d.ItemID] = true
	}
	for _, want := range []string{"m1", "m2", "e1", "e2"} {
		if !ids[want] {
			t.Fatalf("missing expected duplicate item %s", want)
		}
	}
	if ids["m3"] || ids["e3"] || ids["e4"] {
		t.Fatalf("unexpected false-positive duplicate in %+v", ids)
	}
}

func TestEndToEndSyncSecurityAndCleanup(t *testing.T) {
	const secretKey = "super-secret-nova-admin-key-9999"

	var mu sync.Mutex
	deletedItems := []string{}
	downloadedPosters := map[string]string{}

	mockNova := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 安全断言：API Key 只能放在 Header，绝对不能出现在 Query 中
		if r.URL.Query().Get("api_key") != "" || r.URL.Query().Get("X-Emby-Token") != "" {
			t.Errorf("SECURITY VIOLATION: token leaked in URL query: %s", r.URL.String())
		}
		if r.Header.Get("X-Emby-Token") != secretKey {
			// 模拟 NovaEmby 鉴权错误返回纯文本（文档 5.1 节）
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Invalid API key"))
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/emby/System/Info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ServerName": "MockNova", "Version": "4.10.3.0", "Id": "srv-1",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/emby/Items/Counts":
			// NovaEmby 0.17.73 行为：ItemCount 为 0，使用分类计数
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MovieCount": 3, "SeriesCount": 1, "EpisodeCount": 2, "ItemCount": 0,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/emby/Library/VirtualFolders":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"ItemId": "lib-mv", "Name": "电影库", "Locations": []string{"/media/movies"}},
				{"ItemId": "lib-tv", "Name": "剧集库", "Locations": []string{"/media/tv"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/emby/Items":
			// Stage 2: 按 Ids 查 MediaSources 精准大小
			if ids := r.URL.Query().Get("Ids"); ids != "" {
				respItems := []map[string]any{
					{"Id": "m-small", "MediaSources": []map[string]any{{"Size": 2_000_000_000}}},
					{"Id": "m-large", "MediaSources": []map[string]any{{"Size": 12_000_000_000}}},
					{"Id": "e-small", "MediaSources": []map[string]any{{"Size": 800_000_000}}},
					{"Id": "e-large", "MediaSources": []map[string]any{{"Size": 3_500_000_000}}},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": respItems, "TotalRecordCount": len(respItems)})
				return
			}
			pid := r.URL.Query().Get("ParentId")
			if pid == "lib-mv" {
				items := []map[string]any{
					{"Id": "m-small", "Name": "星际穿越", "Type": "Movie", "Path": "/media/movies/interstellar.1080p.strm", "ProviderIds": map[string]string{"Tmdb": "157336"}, "ImageTags": map[string]string{"Primary": "p1"}},
					{"Id": "m-large", "Name": "星际穿越", "Type": "Movie", "Path": "/media/movies/interstellar.4k.strm", "ProviderIds": map[string]string{"Tmdb": "157336"}, "ImageTags": map[string]string{"Primary": "p2"}},
					{"Id": "m-bad", "Name": "未刮削电影", "Type": "Movie", "Path": "/media/movies/unknown.strm", "ProviderIds": map[string]string{"Tmdb": "999"}, "ImageTags": map[string]string{}},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": items, "TotalRecordCount": len(items)})
				return
			}
			if pid == "lib-tv" {
				items := []map[string]any{
					{"Id": "s-1", "Name": "三体", "Type": "Series", "Path": "/media/tv/santi", "ProviderIds": map[string]string{"Tmdb": "108545"}, "ImageTags": map[string]string{"Primary": "p3"}},
					{"Id": "e-small", "Name": "第1集", "Type": "Episode", "SeriesId": "s-1", "SeriesName": "三体", "ParentIndexNumber": 1, "IndexNumber": 1, "Path": "/media/tv/santi/Season 1/S01E01.1080p.strm", "ImageTags": map[string]string{}},
					{"Id": "e-large", "Name": "第1集", "Type": "Episode", "SeriesId": "s-1", "SeriesName": "三体", "ParentIndexNumber": 1, "IndexNumber": 1, "Path": "/media/tv/santi/Season 1/S01E01.2160p.strm", "ImageTags": map[string]string{}},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": items, "TotalRecordCount": len(items)})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}, "TotalRecordCount": 0})
		case r.Method == http.MethodGet && r.URL.Path == "/emby/Items/m-bad/RemoteImages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Images": []map[string]any{
					{"ProviderName": "TheMovieDb", "Url": "https://image.tmdb.org/t/p/original/poster.jpg", "Type": "Primary"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/emby/Items/m-bad/RemoteImages/Download":
			mu.Lock()
			downloadedPosters["m-bad"] = r.URL.Query().Get("ImageUrl")
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/DeleteVersion"):
			// NovaEmby 未实现 DeleteVersion 接口，绝不应被调用
			w.WriteHeader(http.StatusNotImplemented)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/emby/Items/"):
			id := strings.TrimPrefix(r.URL.Path, "/emby/Items/")
			mu.Lock()
			deletedItems = append(deletedItems, id)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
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
	app.version = "1.0.0"
	app.setConfig(sdk.Config{
		"serverUrl":          mockNova.URL,
		"serverApiKey":       secretKey,
		"defaultVersionMode": "single",
		"deleteConcurrency":  int64(2),
	})
	routes := app.routes()
	adminUser := &sdk.User{ID: "u-admin", Name: "shutu", IsAdmin: true}
	normalUser := &sdk.User{ID: "u-guest", Name: "guest", IsAdmin: false}

	// 1. 权限安全测试：未登录 401，普通用户 403
	for routeKey, handler := range routes {
		respUnauth := handler(nil, &sdk.Request{Context: context.Background(), User: nil})
		if respUnauth.Status != http.StatusUnauthorized {
			t.Fatalf("route %s unauth status = %d, want 401", routeKey, respUnauth.Status)
		}
		respUser := handler(nil, &sdk.Request{Context: context.Background(), User: normalUser})
		if respUser.Status != http.StatusForbidden {
			t.Fatalf("route %s non-admin status = %d, want 403", routeKey, respUser.Status)
		}
	}

	// 2. 执行完整极速直扫（API 回退模式）
	if _, err := app.executeFastScan(context.Background(), nil, "all", nil); err != nil {
		t.Fatalf("executeFastScan failed: %v", err)
	}

	// 3. 安全测试：bootstrap 响应绝不能泄漏 serverApiKey
	bootResp := routes["GET /novaforge/api/bootstrap"](nil, &sdk.Request{Context: context.Background(), User: adminUser})
	if bootResp.Status != http.StatusOK {
		t.Fatalf("bootstrap status = %d", bootResp.Status)
	}
	if strings.Contains(string(bootResp.Body), secretKey) {
		t.Fatalf("SECURITY VIOLATION: bootstrap leaked serverApiKey")
	}
	if bootResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	// 4. 验证页面 CSP、安全头、静态资源版本号防缓存及子视图 URI 路由 base href
	pageResp := routes["GET /novaforge"](nil, &sdk.Request{Context: context.Background(), Path: "/novaforge", User: adminUser})
	if pageResp.Status != http.StatusOK || !strings.Contains(pageResp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("missing or invalid CSP header: %q", pageResp.Header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(string(pageResp.Body), `./styles.css?v=1.0.0`) {
		t.Fatalf("expected versioned styles.css link for cache busting")
	}
	subPageResp := routes["GET /novaforge/duplicates"](nil, &sdk.Request{Context: context.Background(), OriginalPath: "/novaforge/duplicates", Path: "/novaforge/duplicates", User: adminUser})
	if subPageResp.Status != http.StatusOK || !strings.Contains(string(subPageResp.Body), `<base href="/novaforge/">`) {
		t.Fatalf("expected sub-view page to strip view suffix in base href, status=%d", subPageResp.Status)
	}

	// 5. 安全测试：越权删除不在异常白名单中的正常条目必须被拒绝
	badDel := routes["POST /novaforge/api/scrape-anomalies/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    adminUser,
		Body:    []byte(`{"items":["m-large"],"confirm":true}`),
	})
	if badDel.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 when trying to delete non-anomaly item, got %d: %s", badDel.Status, string(badDel.Body))
	}
	if len(deletedItems) != 0 {
		t.Fatalf("SECURITY VIOLATION: non-anomaly item was deleted: %v", deletedItems)
	}

	// 6. 安全测试：缺少 confirm:true 必须拒绝删除
	noConfirm := routes["POST /novaforge/api/scrape-anomalies/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    adminUser,
		Body:    []byte(`{"items":["m-bad"],"confirm":false}`),
	})
	if noConfirm.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm:true, got %d", noConfirm.Status)
	}

	// 7. 单条补封面：应下载远程封面并将 m-bad 移出异常表
	posterResp := routes["POST /novaforge/api/scrape-anomalies/find-poster"](nil, &sdk.Request{
		Context: context.Background(),
		User:    adminUser,
		Body:    []byte(`{"itemId":"m-bad"}`),
	})
	if posterResp.Status != http.StatusOK {
		t.Fatalf("find-poster status = %d: %s", posterResp.Status, string(posterResp.Body))
	}
	if downloadedPosters["m-bad"] != "https://image.tmdb.org/t/p/original/poster.jpg" {
		t.Fatalf("unexpected downloaded poster: %+v", downloadedPosters)
	}
	sumAfterPoster, _ := st.ScrapeAnomalySummary()
	if sumAfterPoster.Total != 0 {
		t.Fatalf("expected 0 remaining anomalies after fixing poster, got %d", sumAfterPoster.Total)
	}

	// 8. 重复媒体预览与自动清理（保留最大文件 m-large / e-large，删除 m-small / e-small）
	prevResp := routes["GET /novaforge/api/duplicate-media/preview"](nil, &sdk.Request{
		Context: context.Background(),
		User:    adminUser,
		Query:   url.Values{"minCount": {"2"}},
	})
	if prevResp.Status != http.StatusOK {
		t.Fatalf("preview status = %d", prevResp.Status)
	}
	var prevBody struct {
		TotalGroups      int   `json:"totalGroups"`
		TotalDeleteCount int   `json:"totalDeleteCount"`
		TotalFreedSize   int64 `json:"totalFreedSize"`
	}
	if err := json.Unmarshal(prevResp.Body, &prevBody); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prevBody.TotalGroups != 2 || prevBody.TotalDeleteCount != 2 || prevBody.TotalFreedSize != 2_800_000_000 {
		t.Fatalf("unexpected preview stats: %+v", prevBody)
	}

	cleanResp := routes["POST /novaforge/api/duplicate-media/cleanup"](nil, &sdk.Request{
		Context: context.Background(),
		User:    adminUser,
		Body:    []byte(`{"deleteAll":true,"minCount":2,"confirm":true}`),
	})
	if cleanResp.Status != http.StatusOK {
		t.Fatalf("cleanup status = %d: %s", cleanResp.Status, string(cleanResp.Body))
	}
	delSet := map[string]bool{}
	for _, id := range deletedItems {
		delSet[id] = true
	}
	if !delSet["m-small"] || !delSet["e-small"] || delSet["m-large"] || delSet["e-large"] {
		t.Fatalf("expected only smaller versions deleted, got %v", deletedItems)
	}

	// 9. 验证删除后重复组自动清空
	dupSumAfter, _ := st.DuplicateSummary(2)
	if dupSumAfter.TotalGroups != 0 {
		t.Fatalf("expected 0 duplicate groups after cleanup, got %d", dupSumAfter.TotalGroups)
	}

	// 10. 验证 library.items_deleted 事件自动清理本地记录
	app.onEvent(nil, sdk.Event{
		Name: "library.items_deleted",
		Data: json.RawMessage(`{"LibraryID":"lib-mv","Items":[{"ID":"m-large","Type":"Movie","Name":"星际穿越"}]}`),
	})
	dupAfterEvt, _ := st.DuplicateSummary(2)
	if dupAfterEvt.TotalGroups != 0 {
		t.Fatalf("expected 0 duplicate groups after event deletion, got %d", dupAfterEvt.TotalGroups)
	}

	// 11. 验证宿主 401 纯文本鉴权错误处理（不崩溃、不泄漏密钥）
	badClient, err := newNovaClient(mockNova.URL, "wrong-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	if _, err := badClient.TestConnection(context.Background()); err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong-key") {
		t.Fatalf("unexpected 401 error handling: %v", err)
	}
}

func TestResolutionTieBreakerAndSafeSyncFailure(t *testing.T) {
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	// 写入两条 file_size 均为 0 但分辨率不同的重复电影（1080p vs 4K）
	items := []MediaItem{
		{ItemID: "mv-1080", Name: "沙丘", Type: "Movie", LibraryName: "电影", ProviderIDs: map[string]string{"Tmdb": "438631"}, Width: 1920, Height: 1080, FileSize: 0, CachedAt: "2026-12-07 10:00:00"},
		{ItemID: "mv-4k", Name: "沙丘", Type: "Movie", LibraryName: "电影", ProviderIDs: map[string]string{"Tmdb": "438631"}, Width: 3840, Height: 2160, FileSize: 0, CachedAt: "2026-12-07 10:00:00"},
	}
	if err := st.UpsertMediaBatch(items); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, _, err := st.AnalyzeDuplicateMediaFromCache("2026-12-07 10:00:00"); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	// 验证预览中 4K 版本被保留（ShouldDelete=false），1080p 版本标记为删除
	groups, _, _, err := st.PreviewDuplicateCleanup(2, 1, 20)
	if err != nil || len(groups) != 1 || len(groups[0].Items) != 2 {
		t.Fatalf("unexpected preview: err=%v groups=%+v", err, groups)
	}
	if groups[0].Items[0].ItemID != "mv-4k" || groups[0].Items[0].ShouldDelete {
		t.Fatalf("expected mv-4k kept, got %+v", groups[0].Items[0])
	}
	if groups[0].Items[1].ItemID != "mv-1080" || !groups[0].Items[1].ShouldDelete {
		t.Fatalf("expected mv-1080 deleted, got %+v", groups[0].Items[1])
	}

	// 验证同步中途失败不会清空既有缓存
	app := newApplication()
	app.store = st
	app.setConfig(sdk.Config{
		"serverUrl":    "http://127.0.0.1:1", // 必然连接失败
		"serverApiKey": "dummy",
	})
	if _, err := app.executeFastScan(context.Background(), nil, "all", nil); err == nil {
		t.Fatalf("expected sync error")
	}
	stats, err := st.CacheStats()
	if err != nil || stats.TotalItems != 2 {
		t.Fatalf("expected existing 2 cached items preserved after failed sync, got %d (err=%v)", stats.TotalItems, err)
	}
}

func TestFastScanMountedSTRMFiles(t *testing.T) {
	root := t.TempDir()
	// 同 TMDB 剧集分布在两个不同目录 + 深层 Season 1/4K 嵌套，均应归并检出重复
	s1 := filepath.Join(root, "三体 (2023) {tmdb-108545}", "Season 1")
	s2 := filepath.Join(root, "三体 4K (2023) {tmdb-108545}", "Season 1", "4K")
	for _, dir := range []string{s1, s2} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	f1 := filepath.Join(s1, "三体.S01E01.1080p.strm")
	f2 := filepath.Join(s2, "三体.S01E01.2160p.strm")
	f3 := filepath.Join(s1, "三体.S01E02.2160p.strm")
	for _, f := range []string{f1, f2, f3} {
		if err := os.WriteFile(f, []byte("http://example.invalid/video"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	scanned, groups, err := scanLibraryEpisodesFS(context.Background(), []string{root}, "国产剧")
	if err != nil {
		t.Fatalf("scanLibraryEpisodesFS: %v", err)
	}
	if scanned != 3 {
		t.Fatalf("scanned = %d, want 3", scanned)
	}
	if len(groups) != 1 {
		t.Fatalf("dup groups = %d, want 1: %+v", len(groups), groups)
	}
	for _, list := range groups {
		if len(list) != 2 || list[0].SeriesTMDB != "108545" {
			t.Fatalf("unexpected fs duplicate group: %+v", list)
		}
	}

	// 验证跨媒体库查重开关：同一 TMDB 分布在两个不同媒体库时，crossLibrary=true 检出，false 不检出
	crossFiles := []fsMediaFile{
		{Path: "/libA/三体 (2023) {tmdb-108545}/Season 1/S01E01.strm", SeriesKey: "tmdb:108545", SeriesTMDB: "108545", LibraryName: "国产剧"},
		{Path: "/libB/三体 (2023) {tmdb-108545}/Season 1/S01E01.strm", SeriesKey: "tmdb:108545", SeriesTMDB: "108545", LibraryName: "4K剧集"},
	}
	if g := groupFSDuplicateEpisodes(crossFiles, false); len(g) != 0 {
		t.Fatalf("expected 0 cross-lib groups when disabled, got %d", len(g))
	}
	if g := groupFSDuplicateEpisodes(crossFiles, true); len(g) != 1 {
		t.Fatalf("expected 1 cross-lib group when enabled, got %d", len(g))
	}

	crossMovies := []MediaItem{
		{ItemID: "m1", Name: "流浪地球2", Type: "Movie", LibraryName: "华语电影", ProviderIDs: map[string]string{"Tmdb": "842675"}},
		{ItemID: "m2", Name: "流浪地球2", Type: "Movie", LibraryName: "4K电影", ProviderIDs: map[string]string{"Tmdb": "842675"}},
	}
	if d := detectDuplicateMovies(crossMovies, "2026-12-07 10:00:00", false); len(d) != 0 {
		t.Fatalf("expected 0 cross-lib movies when disabled, got %d", len(d))
	}
	if d := detectDuplicateMovies(crossMovies, "2026-12-07 10:00:00", true); len(d) != 2 {
		t.Fatalf("expected 2 cross-lib movie rows when enabled, got %d", len(d))
	}
}

func TestSettingsAPIAndExcludedLibraries(t *testing.T) {
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	routes := app.routes()
	admin := &sdk.User{ID: "u1", Name: "shutu", IsAdmin: true}

	resp := routes["POST /novaforge/api/settings"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body: []byte(`{
			"defaultVersionMode": "dual",
			"crossLibraryDedup": true,
			"autoAnalyzeOnScan": true,
			"deleteConcurrency": 1,
			"excludedLibraries": ["虚拟库", "4K原盘", "虚拟库"],
			"scrapeExcludedLibraries": ["自制视频", "纪录片", "自制视频"]
		}`),
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("save settings status=%d body=%s", resp.Status, string(resp.Body))
	}
	prefs := app.effectivePrefs()
	if prefs.DefaultVersionMode != "dual" || !prefs.CrossLibraryDedup || !prefs.AutoAnalyzeOnScan || prefs.DeleteConcurrency != 1 {
		t.Fatalf("unexpected saved prefs: %+v", prefs)
	}
	if len(prefs.ExcludedLibraries) != 2 {
		t.Fatalf("expected deduplicated 2 excluded libs, got %+v", prefs.ExcludedLibraries)
	}
	if len(prefs.ScrapeExcludedLibraries) != 2 {
		t.Fatalf("expected deduplicated 2 scrape excluded libs, got %+v", prefs.ScrapeExcludedLibraries)
	}
	exSet := app.excludedLibrariesSet()
	if !exSet["虚拟库"] || !exSet["4K原盘"] {
		t.Fatalf("unexpected excluded set: %+v", exSet)
	}
	scrapeExSet := app.scrapeExcludedLibrariesSet()
	if !scrapeExSet["自制视频"] || !scrapeExSet["纪录片"] {
		t.Fatalf("unexpected scrape excluded set: %+v", scrapeExSet)
	}

	bootResp := routes["GET /novaforge/api/bootstrap"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
	})
	if bootResp.Status != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", bootResp.Status, string(bootResp.Body))
	}
	var bootBody struct {
		Config struct {
			ExcludedLibraries       []string `json:"excludedLibraries"`
			ScrapeExcludedLibraries []string `json:"scrapeExcludedLibraries"`
		} `json:"config"`
	}
	if err := json.Unmarshal(bootResp.Body, &bootBody); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if len(bootBody.Config.ScrapeExcludedLibraries) != 2 {
		t.Fatalf("expected 2 scrapeExcludedLibraries in bootstrap, got %+v", bootBody.Config.ScrapeExcludedLibraries)
	}

	// 向后兼容：省略 scrapeExcludedLibraries 字段时不误清空已有配置
	partialResp := routes["POST /novaforge/api/settings"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body: []byte(`{
			"defaultVersionMode": "single",
			"crossLibraryDedup": false,
			"autoAnalyzeOnScan": false,
			"deleteConcurrency": 2,
			"excludedLibraries": ["4K原盘"]
		}`),
	})
	if partialResp.Status != http.StatusOK {
		t.Fatalf("partial save settings status=%d body=%s", partialResp.Status, string(partialResp.Body))
	}
	afterPartial := app.effectivePrefs()
	if len(afterPartial.ScrapeExcludedLibraries) != 2 {
		t.Fatalf("expected scrapeExcludedLibraries preserved when omitted, got %+v", afterPartial.ScrapeExcludedLibraries)
	}
	if len(afterPartial.ExcludedLibraries) != 1 || afterPartial.ExcludedLibraries[0] != "4K原盘" {
		t.Fatalf("expected excludedLibraries updated to [4K原盘], got %+v", afterPartial.ExcludedLibraries)
	}

	// 显式传空数组时允许清空
	clearResp := routes["POST /novaforge/api/settings"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body: []byte(`{
			"defaultVersionMode": "single",
			"crossLibraryDedup": false,
			"autoAnalyzeOnScan": false,
			"deleteConcurrency": 2,
			"excludedLibraries": [],
			"scrapeExcludedLibraries": []
		}`),
	})
	if clearResp.Status != http.StatusOK {
		t.Fatalf("clear settings status=%d body=%s", clearResp.Status, string(clearResp.Body))
	}
	afterClear := app.effectivePrefs()
	if len(afterClear.ExcludedLibraries) != 0 || len(afterClear.ScrapeExcludedLibraries) != 0 {
		t.Fatalf("expected both excluded lists cleared, got %+v", afterClear)
	}
}

func TestScrapeExcludedLibrariesIndependentFromDedup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/emby/Items/Counts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MovieCount":   3,
				"SeriesCount":  0,
				"EpisodeCount": 0,
			})
		case "/emby/Library/VirtualFolders":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Name": "自制库", "ItemId": "libA", "CollectionType": "movies"},
				{"Name": "电影库", "ItemId": "libB", "CollectionType": "movies"},
			})
		case "/emby/Items":
			parentID := r.URL.Query().Get("ParentId")
			var items []map[string]any
			if parentID == "libA" {
				items = []map[string]any{
					{
						"Id":          "mA1",
						"Name":        "自制缺封面电影",
						"Type":        "Movie",
						"Path":        "/a/mA1.mkv",
						"ProviderIds": map[string]string{"Tmdb": "999"},
						"ImageTags":   map[string]string{},
					},
				}
			} else if parentID == "libB" {
				items = []map[string]any{
					{
						"Id":          "mB1",
						"Name":        "正常库缺封面电影",
						"Type":        "Movie",
						"Path":        "/b/mB1.mkv",
						"ProviderIds": map[string]string{"Tmdb": "999"},
						"ImageTags":   map[string]string{},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items":            items,
				"TotalRecordCount": len(items),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	app.setConfig(sdk.Config{
		"serverUrl":         srv.URL,
		"serverApiKey":      "test-key",
		"crossLibraryDedup": true,
	})
	if err := st.SavePrefs(PluginPrefs{
		DefaultVersionMode:      "single",
		CrossLibraryDedup:       true,
		DeleteConcurrency:       1,
		ExcludedLibraries:       []string{},
		ScrapeExcludedLibraries: []string{"自制库"},
	}, app.clk.nowStamp()); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}

	if _, err := app.executeFastScan(context.Background(), nil, "all", nil); err != nil {
		t.Fatalf("executeFastScan(all): %v", err)
	}

	anoms, totalAnom, err := st.ListScrapeAnomalies(anomalyFilter{Page: 1, Size: 20})
	if err != nil {
		t.Fatalf("ListScrapeAnomalies: %v", err)
	}
	if totalAnom != 1 || len(anoms) != 1 || anoms[0].ItemID != "mB1" {
		t.Fatalf("expected only mB1 anomaly (libA excluded), got total=%d items=%+v", totalAnom, anoms)
	}

	groups, totalGroups, err := st.ListDuplicateGroups(duplicateFilter{MinCount: 2, Page: 1, Size: 20})
	if err != nil {
		t.Fatalf("ListDuplicateGroups: %v", err)
	}
	if totalGroups != 1 || len(groups) != 1 || groups[0].Count != 2 {
		t.Fatalf("expected 1 cross-library duplicate group (libA still included in dedup), got total=%d groups=%+v", totalGroups, groups)
	}
}

func TestProbeFailuresAPIAndSettings(t *testing.T) {
	var savedDays int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/admin/metadata/probe/failures":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("scope") != "history" ||
				r.URL.Query().Get("kind") != "strm" ||
				r.URL.Query().Get("libraryId") != "lib1" ||
				r.URL.Query().Get("category") != "timeout" ||
				r.URL.Query().Get("after") != "cursor-1" {
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"itemId":      "item-99",
						"name":        "测试电影.strm",
						"kind":        "strm",
						"libraryId":   "lib1",
						"libraryName": "网盘电影",
						"category":    "timeout",
						"message":     "probe timeout",
					},
				},
				"next": "cursor-2",
			})
		case "/api/v1/admin/metadata/probe/failures/export":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			if r.URL.Query().Get("includePath") == "true" {
				_, _ = w.Write([]byte("name,kind,path\n测试电影.strm,strm,/media/test.strm\n"))
			} else {
				_, _ = w.Write([]byte("name,kind\n测试电影.strm,strm\n"))
			}
		case "/api/v1/admin/metadata/settings":
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				days := 7
				if savedDays > 0 {
					days = savedDays
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"probeHistoryDays": days})
				return
			}
			if r.Method == http.MethodPut {
				var body struct {
					ProbeHistoryDays int `json:"probeHistoryDays"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, "bad body", http.StatusBadRequest)
					return
				}
				savedDays = body.ProbeHistoryDays
				_ = json.NewEncoder(w).Encode(map[string]any{"probeHistoryDays": savedDays})
				return
			}
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	app.setConfig(sdk.Config{"serverUrl": srv.URL, "serverApiKey": "test-key"})
	routes := app.routes()
	admin := &sdk.User{ID: "u1", Name: "admin", IsAdmin: true}

	// 1. 正常查询 + 游标透传
	resp := routes["GET /novaforge/api/probe-failures"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query: url.Values{
			"scope":     {"history"},
			"kind":      {"strm"},
			"libraryId": {"lib1"},
			"category":  {"timeout"},
			"after":     {"cursor-1"},
		},
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("probe-failures status=%d body=%s", resp.Status, string(resp.Body))
	}
	var listRes struct {
		Supported bool             `json:"supported"`
		Items     []map[string]any `json:"items"`
		Next      string           `json:"next"`
	}
	if err := json.Unmarshal(resp.Body, &listRes); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !listRes.Supported || len(listRes.Items) != 1 || listRes.Next != "cursor-2" {
		t.Fatalf("unexpected probe-failures result: %+v", listRes)
	}

	// 2. 非法 scope 拦截
	badResp := routes["GET /novaforge/api/probe-failures"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"scope": {"invalid"}},
	})
	if badResp.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid scope, got %d", badResp.Status)
	}

	// 3. CSV 导出（不含路径 vs 含路径）
	expNoPath := routes["GET /novaforge/api/probe-failures/export"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"scope": {"current"}, "kind": {"strm"}},
	})
	if expNoPath.Status != http.StatusOK || strings.Contains(string(expNoPath.Body), "/media/test.strm") {
		t.Fatalf("export without path unexpected: status=%d body=%s", expNoPath.Status, string(expNoPath.Body))
	}
	expWithPath := routes["GET /novaforge/api/probe-failures/export"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"scope": {"current"}, "kind": {"strm"}, "includePath": {"true"}},
	})
	if expWithPath.Status != http.StatusOK || !strings.Contains(string(expWithPath.Body), "/media/test.strm") {
		t.Fatalf("export with path unexpected: status=%d body=%s", expWithPath.Status, string(expWithPath.Body))
	}

	// 4. 读取与修改 probeHistoryDays
	getSet := routes["GET /novaforge/api/probe-failures/settings"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
	})
	if getSet.Status != http.StatusOK || !strings.Contains(string(getSet.Body), `"probeHistoryDays":7`) {
		t.Fatalf("get settings unexpected: status=%d body=%s", getSet.Status, string(getSet.Body))
	}
	saveSet := routes["POST /novaforge/api/probe-failures/settings"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body:    []byte(`{"probeHistoryDays":14}`),
	})
	if saveSet.Status != http.StatusOK || savedDays != 14 {
		t.Fatalf("save settings unexpected: status=%d savedDays=%d body=%s", saveSet.Status, savedDays, string(saveSet.Body))
	}
}

func TestProbeFailuresUnsupportedHostGracefulDegrade(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	app.setConfig(sdk.Config{"serverUrl": srv.URL, "serverApiKey": "test-key"})
	routes := app.routes()
	admin := &sdk.User{ID: "u1", Name: "admin", IsAdmin: true}

	resp := routes["GET /novaforge/api/probe-failures"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Query:   url.Values{"scope": {"current"}},
	})
	if resp.Status != http.StatusOK || !strings.Contains(string(resp.Body), `"supported":false`) {
		t.Fatalf("expected graceful degrade supported=false, got status=%d body=%s", resp.Status, string(resp.Body))
	}
}

func TestDeleteProbeFailuresAPI(t *testing.T) {
	var deletedMu sync.Mutex
	deleted := make([]string, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/emby/Items/") {
			id := strings.TrimPrefix(r.URL.Path, "/emby/Items/")
			deletedMu.Lock()
			deleted = append(deleted, id)
			deletedMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.Close()

	app := newApplication()
	app.store = st
	app.setConfig(sdk.Config{"serverUrl": srv.URL, "serverApiKey": "test-key"})
	routes := app.routes()
	admin := &sdk.User{ID: "u1", Name: "admin", IsAdmin: true}

	// 1. 缺少 confirm 应返回 400
	noConfirm := routes["POST /novaforge/api/probe-failures/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body:    []byte(`{"items":["item1"]}`),
	})
	if noConfirm.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm, got %d", noConfirm.Status)
	}

	// 2. 正常批量删除（自动去重 + 过滤非法 ID）
	okResp := routes["POST /novaforge/api/probe-failures/delete"](nil, &sdk.Request{
		Context: context.Background(),
		User:    admin,
		Body:    []byte(`{"items":["item1","item2","item1","../bad"],"confirm":true}`),
	})
	if okResp.Status != http.StatusOK {
		t.Fatalf("delete probe failures status=%d body=%s", okResp.Status, string(okResp.Body))
	}
	var res struct {
		DeletedCount int `json:"deletedCount"`
		FailedCount  int `json:"failedCount"`
	}
	if err := json.Unmarshal(okResp.Body, &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if res.DeletedCount != 2 || res.FailedCount != 0 {
		t.Fatalf("unexpected delete result: %+v", res)
	}
	if len(deleted) != 2 {
		t.Fatalf("expected 2 host delete calls, got %v", deleted)
	}
}

func TestDeleteItemSmart_409FallbackToMediaSource(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/emby/Items/mv100":
			if r.URL.Query().Get("MediaSourceId") == "ms_1080p" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// 模拟 NovaEmby 0.17.79 同目录多版本深度删除 409 防误删
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte("同目录多版本请指定 MediaSourceId"))
		case r.Method == http.MethodGet && r.URL.Path == "/emby/Items":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{
						"Id": "mv100",
						"MediaSources": []map[string]any{
							{"Id": "ms_4k", "Path": "/media/movies/Dune/Dune.2160p.mkv", "Size": 40_000_000_000},
							{"Id": "ms_1080p", "Path": "/media/movies/Dune/Dune.1080p.mkv", "Size": 8_000_000_000},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := newNovaClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	if err := client.DeleteItemSmart(context.Background(), "mv100", "/media/movies/Dune/Dune.1080p.mkv"); err != nil {
		t.Fatalf("expected 409 to recover via MediaSourceId, got err: %v (calls=%v)", err, calls)
	}
	foundMediaSourceDelete := false
	for _, c := range calls {
		if strings.Contains(c, "DELETE /emby/Items/mv100?MediaSourceId=ms_1080p") {
			foundMediaSourceDelete = true
		}
	}
	if !foundMediaSourceDelete {
		t.Fatalf("expected MediaSourceId delete call, got %v", calls)
	}
}

func TestDeleteItemsSmart_BatchAndFallback(t *testing.T) {
	// 1. 0.17.79 批量 JSON 删除直接成功
	var batchGot []string
	srvBatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/emby/Items/Delete" {
			var body struct {
				Ids []string `json:"Ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			batchGot = body.Ids
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srvBatch.Close()

	c1, err := newNovaClient(srvBatch.URL, "test-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	ok1, fail1, det1 := deleteItemsSmart(context.Background(), c1, []string{"a1", "a2", "a3"}, nil, 1)
	if len(ok1) != 3 || len(fail1) != 0 || len(det1) != 0 {
		t.Fatalf("unexpected batch result: ok=%v fail=%v det=%v", ok1, fail1, det1)
	}
	if len(batchGot) != 3 {
		t.Fatalf("expected 3 IDs in batch body, got %v", batchGot)
	}

	// 2. 批量返回 409 时自动降级逐条智能删除，并收集失败详情
	srvFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/emby/Items/Delete":
			w.WriteHeader(http.StatusConflict)
		case r.Method == http.MethodDelete && r.URL.Path == "/emby/Items/ok1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/emby/Items/bad1":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("disk io error"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvFallback.Close()

	c2, err := newNovaClient(srvFallback.URL, "test-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	ok2, fail2, det2 := deleteItemsSmart(context.Background(), c2, []string{"ok1", "bad1"}, nil, 1)
	if len(ok2) != 1 || ok2[0] != "ok1" || len(fail2) != 1 || fail2[0] != "bad1" {
		t.Fatalf("unexpected fallback result: ok=%v fail=%v", ok2, fail2)
	}
	if len(det2) != 1 || det2[0].ItemID != "bad1" || !strings.Contains(det2[0].Error, "500") {
		t.Fatalf("unexpected failure detail: %+v", det2)
	}

	// 3. 批量返回 403 鉴权/权限错误时直接快速失败，不应降级逐条打爆宿主
	var authCalls int
	srvAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCalls++
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srvAuth.Close()

	c3, err := newNovaClient(srvAuth.URL, "test-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	ok3, fail3, det3 := deleteItemsSmart(context.Background(), c3, []string{"x1", "x2", "x3"}, nil, 1)
	if len(ok3) != 0 || len(fail3) != 3 || len(det3) != 3 {
		t.Fatalf("unexpected 403 result: ok=%v fail=%v det=%v", ok3, fail3, det3)
	}
	if authCalls != 1 {
		t.Fatalf("expected 403 batch to fail fast with 1 host call, got %d", authCalls)
	}
}

func TestDeleteInfo_BatchAndGracefulDowngrade(t *testing.T) {
	// 1. 0.17.79 正常返回
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/emby/Items/DeleteInfo" && r.URL.Query().Get("Ids") == "id1,id2" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"PathsToDelete": []string{"/media/a.mkv", "/media/b.mkv"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c, err := newNovaClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("newNovaClient: %v", err)
	}
	info, err := c.DeleteInfo(context.Background(), []string{"id1", "id2"})
	if err != nil {
		t.Fatalf("DeleteInfo error: %v", err)
	}
	if !info.Supported || len(info.PathsToDelete) != 2 {
		t.Fatalf("unexpected DeleteInfo: %+v", info)
	}

	// 2. 低版本 404 优雅降级
	srvOld := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srvOld.Close()

	cOld, _ := newNovaClient(srvOld.URL, "test-key")
	if _, err := cOld.DeleteInfo(context.Background(), []string{"id1"}); err != errDeleteInfoNotSupported {
		t.Fatalf("expected errDeleteInfoNotSupported, got %v", err)
	}
}
