package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jenley/novaemby-plugins/sdk"
)

// 用户 ID 解析。
//
// NovaEmby 给插件的事件里，Session.UserID / UserID 是 nova 的账号主键；而外部
// Emby API 的 User.Id 有可能是另一个对外 ID（插件开发教程 v1.8 第 6 节）。外部脚本
// （例如 RT 的播放榜单）通常先调 /Users 拿对外 ID，再用它查
// /user_usage_stats/{UserID}/{Date}/GetItems，两边 ID 不一致时就会查不到数据。
//
// 这里的解析顺序（每一步都不命中就继续，全不命中按原值返回，行为与之前一致）：
//  1. 本地 Users.UserId 直接命中；
//  2. UserAlias 表里已有的映射；
//  3. 传入值本身就是某个用户名（外部系统把名字当 ID 用）；
//  4. 配置了 serverApiKey 时反查宿主 /Users，把对外 ID 换成用户名，再映射回账号主键，
//     结果写进 UserAlias 表，之后不再访问宿主。
const (
	defaultServerURL  = "http://127.0.0.1:8096"
	hostUsersCacheTTL = 5 * time.Minute
	hostUsersTimeout  = 5 * time.Second
	hostUsersMaxBody  = 8 << 20
	userWarnInterval  = 10 * time.Minute
)

type userCache struct {
	resolved  map[string]string    // 外部 ID → 本地 UserId
	hostUsers map[string]string    // 宿主 UserId → 用户名
	warned    map[string]time.Time // 已经提示过的不认识 ID
	fetched   time.Time
	fetchErr  error
}

// resolveUserID 把外部传入的用户 ID 解析成插件库里的 UserId；解析不了原样返回。
func (a *application) resolveUserID(h *sdk.Host, raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" || a == nil || a.store == nil {
		return id
	}
	if got := a.cachedUser(id); got != "" {
		return got
	}
	if ok, err := a.store.HasUser(id); err == nil && ok {
		a.cacheUser(id, id)
		return id
	}
	if mapped, ok, err := a.store.LookupAlias(id); err == nil && ok && mapped != "" {
		a.cacheUser(id, mapped)
		return mapped
	}
	if uid, ok, err := a.store.FindUserIDByName(id); err == nil && ok {
		a.linkAlias(id, uid)
		return uid
	}
	if name, ok := a.hostUserName(id); ok && name != "" {
		if uid, ok, err := a.store.FindUserIDByName(name); err == nil && ok {
			a.linkAlias(id, uid)
			if h != nil {
				h.Info("用户 ID 已映射到账号主键", "external", id, "userId", uid, "name", name)
			}
			return uid
		}
	}
	a.warnUnknownUser(h, id)
	return id
}

// linkAlias 记录外部 ID → 账号主键，失败只当缓存未命中，不影响本次查询。
func (a *application) linkAlias(external, uid string) {
	if a == nil || a.store == nil || external == "" || uid == "" {
		return
	}
	a.cacheUser(external, uid)
	_ = a.store.AliasUser(external, uid)
}

func (a *application) cachedUser(id string) string {
	a.userMu.Lock()
	defer a.userMu.Unlock()
	return a.users.resolved[id]
}

func (a *application) cacheUser(external, uid string) {
	a.userMu.Lock()
	defer a.userMu.Unlock()
	if a.users.resolved == nil {
		a.users.resolved = map[string]string{}
	}
	a.users.resolved[external] = uid
}

func (a *application) warnUnknownUser(h *sdk.Host, id string) {
	if h == nil {
		return
	}
	a.userMu.Lock()
	if a.users.warned == nil {
		a.users.warned = map[string]time.Time{}
	}
	now := time.Now()
	last, seen := a.users.warned[id]
	if seen && now.Sub(last) < userWarnInterval {
		a.userMu.Unlock()
		return
	}
	a.users.warned[id] = now
	a.userMu.Unlock()
	h.Warn("请求里的用户 ID 在本地没有对应账号；如果外部接口传的是宿主对外 ID，请在插件设置里填管理员 API 密钥以便自动映射",
		"userId", id)
}

// hostUserName 用管理员 API 密钥反查宿主 /Users，返回该对外 ID 对应的用户名。
// 没配密钥、宿主不可达或找不到该 ID 时返回 false，调用方按原逻辑走。
func (a *application) hostUserName(id string) (string, bool) {
	users, err := a.hostUsers()
	if err != nil || len(users) == 0 {
		return "", false
	}
	name := strings.TrimSpace(users[id])
	if name == "" {
		// 宿主可能大小写或空白不一致，再做一次宽松匹配。
		for uid, uname := range users {
			if strings.EqualFold(strings.TrimSpace(uid), id) {
				return strings.TrimSpace(uname), uname != ""
			}
		}
		return "", false
	}
	return name, true
}

// hostUsers 取宿主用户表（对外 ID → 用户名），成功结果缓存 5 分钟；失败不清空旧值。
// 通过 hostFetchMu 串行化缓存未命中时的回环请求，避免批量并发查询瞬间重复打宿主 /Users。
func (a *application) hostUsers() (map[string]string, error) {
	a.userMu.Lock()
	if len(a.users.hostUsers) > 0 && time.Since(a.users.fetched) < hostUsersCacheTTL {
		users := a.users.hostUsers
		a.userMu.Unlock()
		return users, nil
	}
	a.userMu.Unlock()

	a.hostFetchMu.Lock()
	defer a.hostFetchMu.Unlock()

	key, base := a.hostAccess()
	a.userMu.Lock()
	if len(a.users.hostUsers) > 0 && time.Since(a.users.fetched) < hostUsersCacheTTL {
		users := a.users.hostUsers
		a.userMu.Unlock()
		return users, nil
	}
	a.userMu.Unlock()
	if key == "" {
		return nil, errors.New("未配置 serverApiKey")
	}
	users, err := fetchHostUsers(base, key)
	a.userMu.Lock()
	if err != nil {
		a.users.fetchErr = err
	} else {
		a.users.hostUsers, a.users.fetched, a.users.fetchErr = users, time.Now(), nil
	}
	a.userMu.Unlock()
	return users, err
}

func (a *application) hostAccess() (key, base string) {
	a.userMu.Lock()
	key, base = a.hostKey, a.hostBase
	a.userMu.Unlock()
	if base == "" {
		base = defaultServerURL
	}
	return key, base
}

// invalidateUserCache 清空内存中的用户 ID 映射与宿主用户表缓存。
func (a *application) invalidateUserCache() {
	if a == nil {
		return
	}
	a.userMu.Lock()
	a.users.resolved = nil
	a.users.hostUsers = nil
	a.users.fetched = time.Time{}
	a.users.fetchErr = nil
	a.userMu.Unlock()
}

// setHostAccess 在 OnInit / OnConfigure 时把宿主访问参数收进来；参数变化时丢掉缓存的用户表与映射缓存。
func (a *application) setHostAccess(c sdk.Config) {
	key := strings.TrimSpace(c.String("serverApiKey"))
	base := strings.TrimRight(strings.TrimSpace(c.String("serverUrl")), "/")
	a.userMu.Lock()
	defer a.userMu.Unlock()
	if key != a.hostKey || base != a.hostBase {
		a.users.resolved = nil
		a.users.hostUsers = nil
		a.users.fetched = time.Time{}
		a.users.fetchErr = nil
	}
	a.hostKey, a.hostBase = key, base
}

// fetchHostUsers 读宿主 /Users（Emby 兼容接口）。插件与宿主在同一个网络命名空间，
// 所以默认访问回环地址；不走代理，避免 HTTP_PROXY 把本地请求带出去。
func fetchHostUsers(base, key string) (map[string]string, error) {
	client := &http.Client{
		Timeout:   hostUsersTimeout,
		Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: hostUsersTimeout}).DialContext},
	}
	var lastErr error
	for _, path := range []string{"/Users", "/emby/Users"} {
		users, err := readHostUsers(client, strings.TrimRight(base, "/")+path, key)
		if err == nil {
			return users, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("宿主 /Users 不可用")
	}
	return nil, lastErr
}

func readHostUsers(client *http.Client, endpoint, key string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hostUsersTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Emby-Token", key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, hostUsersMaxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("宿主 /Users 返回 %d", resp.StatusCode)
	}
	var list []struct {
		ID   string `json:"Id"`
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("宿主 /Users 响应不是用户列表：%w", err)
	}
	out := make(map[string]string, len(list))
	for _, u := range list {
		id := strings.TrimSpace(u.ID)
		if id == "" {
			continue
		}
		out[id] = strings.TrimSpace(u.Name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("宿主 /Users 返回空列表")
	}
	return out, nil
}

// userIDReport 给管理员看的对照表：插件库里的账号主键、宿主对外 ID，以及两者是否一致。
func (a *application) userIDReport(h *sdk.Host) map[string]any {
	dir, _ := a.store.Users()
	index := make(map[string]struct{}, len(dir))
	local := make([]map[string]any, 0, len(dir))
	for _, u := range dir {
		index[u.ID] = struct{}{}
		local = append(local, map[string]any{"userId": u.ID, "userName": u.Name})
	}
	sort.Slice(local, func(i, j int) bool {
		return strings.ToLower(fmt.Sprint(local[i]["userName"])) < strings.ToLower(fmt.Sprint(local[j]["userName"]))
	})
	key, base := a.hostAccess()
	out := map[string]any{"local": local, "serverUrl": base, "configured": key != ""}
	users, err := a.hostUsers()
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	rows := make([]map[string]any, 0, len(users))
	matched := 0
	for id, name := range users {
		_, known := index[id]
		if known {
			matched++
		}
		rows = append(rows, map[string]any{"serverUserId": id, "userName": name, "sameAsPluginKey": known})
	}
	sort.Slice(rows, func(i, j int) bool {
		return strings.ToLower(fmt.Sprint(rows[i]["userName"])) < strings.ToLower(fmt.Sprint(rows[j]["userName"]))
	})
	out["matched"] = matched
	out["serverUsers"] = len(rows)
	out["match"] = matched == len(rows) && len(rows) > 0
	out["users"] = rows
	return out
}
