package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

// newHostStub 模拟宿主 /Users：token 不匹配返回 401；prefix 控制只认 /Users 还是只认 /emby/Users。
func newHostStub(t *testing.T, token, usersJSON string, onlyEmbyPath bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Users":
			if onlyEmbyPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		case "/emby/Users":
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(usersJSON))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResolveUserViaHostUsers(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	if got := a.resolveUserID(nil, "ext-9f2"); got != "u-nova-1" {
		t.Fatalf("应把宿主对外 ID 映射到账号主键，得到 %q", got)
	}
	if uid, ok, err := a.store.LookupAlias("ext-9f2"); err != nil || !ok || uid != "u-nova-1" {
		t.Fatalf("别名未落库: uid=%q ok=%v err=%v", uid, ok, err)
	}
}

func TestResolveUserViaEmbyPrefixedUsers(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, true)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	if got := a.resolveUserID(nil, "ext-9f2"); got != "u-nova-1" {
		t.Fatalf("/Users 404 时应回退到 /emby/Users，得到 %q", got)
	}
}

func TestResolveUserWithoutKeyKeepsUnknown(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	// 不配置密钥：不访问宿主，未知 ID 原样返回。
	a.setHostAccess(sdk.Config{"serverUrl": srv.URL})

	if got := a.resolveUserID(nil, "ext-9f2"); got != "ext-9f2" {
		t.Fatalf("没配密钥时不应映射，得到 %q", got)
	}
}

func TestResolveUserHostErrorKeepsUnknown(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	srv := newHostStub(t, "k", `[]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "wrong", "serverUrl": srv.URL})

	if got := a.resolveUserID(nil, "ext-9f2"); got != "ext-9f2" {
		t.Fatalf("宿主鉴权失败时应原样返回，得到 %q", got)
	}
}

func TestSetHostAccessClearsCache(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})
	if _, err := a.hostUsers(); err != nil {
		t.Fatalf("hostUsers: %v", err)
	}
	a.setHostAccess(sdk.Config{"serverApiKey": "k2", "serverUrl": srv.URL})
	a.userMu.Lock()
	cached := a.users.hostUsers
	a.userMu.Unlock()
	if len(cached) != 0 {
		t.Fatalf("换密钥后应清掉宿主用户缓存，仍有 %d 条", len(cached))
	}
}

func TestGetItemsForDayAcceptsExternalUserID(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	zone := a.clk.zone
	at, err := time.ParseInLocation(dateLayout, "2026-11-01 10:00:00", zone)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := a.store.InsertActivity(&Activity{
		Date: at, UserID: "u-nova-1", ItemID: "item-1", ItemType: "Movie", ItemName: "Movie One",
		PlayDuration: 3600, PauseDuration: 600,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	resp := a.embyGetItemsForDay(nil, &sdk.Request{
		Params: map[string]string{"UserID": "ext-9f2", "Date": "2026-11-01"},
		Query:  url.Values{},
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("状态 %d: %s", resp.Status, resp.Body)
	}
	var payload struct {
		UserID   string           `json:"user_id"`
		UserName string           `json:"user_name"`
		Activity []map[string]any `json:"activity"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(payload.Activity) != 1 {
		t.Fatalf("用对外 ID 查询应拿到 1 条记录，得到 %d：%s", len(payload.Activity), resp.Body)
	}
	if payload.UserID != "ext-9f2" {
		t.Fatalf("响应里的 user_id 应回显请求值，得到 %q", payload.UserID)
	}
	if payload.UserName != "Alice" {
		t.Fatalf("用户名为 %q", payload.UserName)
	}
}

func TestUserIDReportFlagsMismatch(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// 宿主对外 ID 与账号主键不同 → match=false
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	report := a.userIDReport(nil)
	if report["match"] != false {
		t.Fatalf("应判定不一致: %v", report)
	}
	if report["serverUsers"] != 1 {
		t.Fatalf("宿主用户数 %v", report["serverUsers"])
	}
	// 一致时 match=true
	srv2 := newHostStub(t, "k", `[{"Id":"u-nova-1","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv2.URL})
	if report := a.userIDReport(nil); report["match"] != true {
		t.Fatalf("应判定一致: %v", report)
	}
}

func TestEmbyReportsAcceptExternalUserID(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	at, err := time.ParseInLocation(dateLayout, "2026-11-01 10:00:00", a.clk.zone)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, act := range []*Activity{
		{Date: at, UserID: "u-nova-1", ItemID: "m-1", ItemType: "Movie", ItemName: "Movie One", ClientName: "Infuse", PlayDuration: 1800, PauseDuration: 0},
		{Date: at, UserID: "u-nova-1", ItemID: "e-1", ItemType: "Episode", ItemName: "Show - s01e01 - Ep1", ClientName: "Infuse", PlayDuration: 1200, PauseDuration: 0},
	} {
		if _, err := a.store.InsertActivity(act); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	srv := newHostStub(t, "k", `[{"Id":"ext-9f2","Name":"Alice"}]`, false)
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	q := url.Values{"user_id": {"ext-9f2"}, "days": {"7"}, "end_date": {"2026-11-01"}}

	moviesResp := a.embyMovies(nil, &sdk.Request{Query: q})
	var movies []ranking
	if err := json.Unmarshal(moviesResp.Body, &movies); err != nil || len(movies) != 1 {
		t.Fatalf("MoviesReport 应返回 1 条，得到 len=%d err=%v body=%s", len(movies), err, moviesResp.Body)
	}

	tvResp := a.embyTvShows(nil, &sdk.Request{Query: q})
	var shows []ranking
	if err := json.Unmarshal(tvResp.Body, &shows); err != nil || len(shows) != 1 {
		t.Fatalf("TvShowsReport 应返回 1 条，得到 len=%d err=%v body=%s", len(shows), err, tvResp.Body)
	}

	hourlyResp := a.embyHourly(nil, &sdk.Request{Query: q})
	var hourly map[string]int64
	if err := json.Unmarshal(hourlyResp.Body, &hourly); err != nil {
		t.Fatalf("HourlyReport 解析失败: %v", err)
	}
	var sum int64
	for _, v := range hourly {
		sum += v
	}
	if sum != 3000 {
		t.Fatalf("HourlyReport 总时长应为 3000，得到 %d", sum)
	}

	bdResp := a.embyBreakdown(nil, &sdk.Request{
		Params: map[string]string{"BreakdownType": "ClientName"},
		Query:  q,
	})
	var bd []ranking
	if err := json.Unmarshal(bdResp.Body, &bd); err != nil || len(bd) != 1 || bd[0].Count != 2 {
		t.Fatalf("BreakdownReport 应返回 1 组且 count=2，得到 %+v err=%v", bd, err)
	}
}

func TestSetHostAccessAndInvalidateClearsResolvedCache(t *testing.T) {
	a := testApp(t)
	a.cacheUser("ext-1", "u-1")
	a.setHostAccess(sdk.Config{"serverApiKey": "k1", "serverUrl": "http://127.0.0.1:8096"})
	if got := a.cachedUser("ext-1"); got != "" {
		t.Fatalf("变更宿主配置后应清空 resolved 缓存，得到 %q", got)
	}
	a.cacheUser("ext-2", "u-2")
	a.invalidateUserCache()
	if got := a.cachedUser("ext-2"); got != "" {
		t.Fatalf("invalidateUserCache 应清空 resolved 缓存，得到 %q", got)
	}
}

func TestHostUsersConcurrentSingleFetch(t *testing.T) {
	a := testApp(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(30 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"Id":"ext-9f2","Name":"Alice"}]`))
	}))
	defer srv.Close()
	a.setHostAccess(sdk.Config{"serverApiKey": "k", "serverUrl": srv.URL})

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.hostUsers(); err != nil {
				t.Errorf("hostUsers: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("并发拉取宿主用户表应合并为 1 次请求，实际 %d 次", got)
	}
}
