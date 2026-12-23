package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultServerURL    = "http://127.0.0.1:8098"
	defaultPageSize     = 2000
	enrichBatchSize     = 50
	maxResponseBodySize = 32 << 20 // 32 MiB 防内存放大
	httpConnectTimeout  = 10 * time.Second
	httpRequestTimeout  = 120 * time.Second // 兼容剧集深度删除（deep=true）较长耗时
)

var validItemIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// validateItemID 严格校验条目 ID，防止路径穿越、查询参数注入或异常字符。
func validateItemID(id string) error {
	if !validItemIDRe.MatchString(id) {
		return fmt.Errorf("无效的条目 ID")
	}
	return nil
}

// validateLoopbackServerURL 严格校验宿主地址，仅允许本机回环地址，防止 SSRF 与管理员 API Key 外泄。
// 允许留空（默认 http://127.0.0.1:8098）。
func validateLoopbackServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultServerURL, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("宿主地址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("宿主地址仅支持 http 或 https 协议")
	}
	if u.User != nil {
		return "", fmt.Errorf("宿主地址不允许包含用户名或密码")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("宿主地址不允许包含查询参数或片段")
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("宿主地址只填协议、主机和端口，不要包含路径")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", fmt.Errorf("宿主地址缺少主机名")
	}
	if !isLoopbackHost(host) {
		return "", fmt.Errorf("出于安全策略，宿主地址仅允许本机回环地址（127.0.0.1 / localhost / [::1]）")
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host, "/"), nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// novaClient 封装对 NovaEmby 宿主回环接口的安全访问。
// 安全保证：
//   - 仅允许回环地址（测试可通过 allowCustomBaseForTest 注入 httptest 回环地址，本身也是 127.0.0.1）；
//   - 禁用 HTTP 代理（Proxy: nil），避免 HTTP_PROXY 将管理员 API Key 转发给外部代理；
//   - 禁用自动重定向（CheckRedirect 返回 http.ErrUseLastResponse），避免跨主机重定向泄漏 X-Emby-Token；
//   - API Key 仅通过 X-Emby-Token 请求头传递，绝不出现在 URL 查询参数、错误消息或日志中；
//   - 解析 JSON 前先检查状态码与 Content-Type，正确处理宿主鉴权错误返回的纯文本（文档 5.1 节）。
type novaClient struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func newNovaClient(serverURL, apiKey string) (*novaClient, error) {
	base, err := validateLoopbackServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, errors.New("未配置宿主管理员 API 密钥，请在 NovaEmby 插件设置中填写 serverApiKey")
	}
	return &novaClient{
		baseURL: base,
		apiKey:  key,
		http: &http.Client{
			Timeout: httpRequestTimeout,
			Transport: &http.Transport{
				Proxy:                 nil, // 回环访问绝不走代理，防止 API Key 外泄
				DialContext:           (&net.Dialer{Timeout: httpConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:          8,
				MaxIdleConnsPerHost:   8,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: 45 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type hostHTTPError struct {
	Status int
	Detail string
}

func (e *hostHTTPError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "宿主返回 401：管理员 API 密钥无效或已失效，请在插件设置中检查"
	case http.StatusForbidden:
		return "宿主返回 403：该 API 密钥缺少管理员权限"
	case http.StatusNotFound:
		return "宿主返回 404：目标条目或接口不存在"
	case http.StatusConflict:
		if e.Detail != "" {
			return fmt.Sprintf("宿主返回 409 冲突（多版本深度删除保护）：%s", e.Detail)
		}
		return "宿主返回 409 冲突：同目录多版本在深度删除模式下需按 MediaSourceId 单删，避免误删共享目录"
	default:
		if e.Detail != "" {
			return fmt.Sprintf("宿主接口返回 %d：%s", e.Status, e.Detail)
		}
		return fmt.Sprintf("宿主接口返回 %d", e.Status)
	}
}

// do 执行对宿主的 HTTP 请求。path 必须以 "/" 开头。
// 返回响应体字节；绝不在错误消息中暴露 API Key。
func (c *novaClient) do(ctx context.Context, method, reqPath string) ([]byte, int, string, error) {
	return c.doWithBody(ctx, method, reqPath, nil, "")
}

func (c *novaClient) doWithBody(ctx context.Context, method, reqPath string, reqBody []byte, contentType string) ([]byte, int, string, error) {
	return c.doWithHeaders(ctx, method, reqPath, reqBody, contentType, "application/json")
}

func (c *novaClient) doWithHeaders(ctx context.Context, method, reqPath string, reqBody []byte, contentType, accept string) ([]byte, int, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return c.doOnce(ctx, c.baseURL, method, reqPath, reqBody, contentType, accept)
}

func (c *novaClient) doOnce(ctx context.Context, base, method, reqPath string, reqBody []byte, contentType, accept string) ([]byte, int, string, error) {
	var bodyReader io.Reader
	if len(reqBody) > 0 {
		bodyReader = strings.NewReader(string(reqBody))
	}
	req, err := http.NewRequestWithContext(ctx, method, base+reqPath, bodyReader)
	if err != nil {
		return nil, 0, "", fmt.Errorf("构造宿主请求失败: %w", err)
	}
	req.Header.Set("X-Emby-Token", c.apiKey)
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, "", fmt.Errorf("连接 NovaEmby 宿主失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize))
	if err != nil {
		return nil, resp.StatusCode, resp.Header.Get("Content-Type"), fmt.Errorf("读取宿主响应失败: %w", err)
	}

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := sanitizeErrorBody(body)
		return body, resp.StatusCode, ct, &hostHTTPError{Status: resp.StatusCode, Detail: snippet}
	}
	return body, resp.StatusCode, ct, nil
}

func (c *novaClient) getJSON(ctx context.Context, reqPath string, out any) error {
	body, status, ct, err := c.do(ctx, http.MethodGet, reqPath)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return fmt.Errorf("宿主接口返回空响应（状态 %d）", status)
	}
	if ct != "" && !strings.Contains(ct, "json") {
		return fmt.Errorf("宿主接口返回了非 JSON 响应（%s）", ct)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("解析宿主 JSON 响应失败: %w", err)
	}
	return nil
}

func sanitizeErrorBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return s
}

// HostServerInfo 宿主基本信息。
type HostServerInfo struct {
	ServerName  string `json:"ServerName"`
	Version     string `json:"Version"`
	ProductName string `json:"ProductName"`
	ID          string `json:"Id"`
}

// TestConnection 校验与 NovaEmby 宿主的回环连接及管理员密钥有效性。
func (c *novaClient) TestConnection(ctx context.Context) (*HostServerInfo, error) {
	var info HostServerInfo
	if err := c.getJSON(ctx, "/emby/System/Info", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ItemCounts 读取 NovaEmby 宿主媒体总数（文档 5.1 节：使用 MovieCount/SeriesCount/EpisodeCount）。
func (c *novaClient) ItemCounts(ctx context.Context) (ItemCounts, error) {
	var counts ItemCounts
	if err := c.getJSON(ctx, "/emby/Items/Counts", &counts); err != nil {
		return ItemCounts{}, err
	}
	return counts, nil
}

// VirtualFolder 宿主媒体库信息（仅在插件服务端内部用于分库同步与归属库名，不向前端暴露物理路径配置）。
type VirtualFolder struct {
	ItemID         string   `json:"ItemId"`
	ID             string   `json:"Id"`
	Name           string   `json:"Name"`
	CollectionType string   `json:"CollectionType"`
	Locations      []string `json:"Locations"`
}

func (vf VirtualFolder) EffectiveID() string {
	if strings.TrimSpace(vf.ItemID) != "" {
		return strings.TrimSpace(vf.ItemID)
	}
	return strings.TrimSpace(vf.ID)
}

// VirtualFolders 获取宿主媒体库列表。
func (c *novaClient) VirtualFolders(ctx context.Context) ([]VirtualFolder, error) {
	var folders []VirtualFolder
	if err := c.getJSON(ctx, "/emby/Library/VirtualFolders", &folders); err != nil {
		return nil, err
	}
	return folders, nil
}

// hostMediaItem 对应 NovaEmby /emby/Items 返回的条目结构。
type hostMediaItem struct {
	ID                string            `json:"Id"`
	Name              string            `json:"Name"`
	Type              string            `json:"Type"`
	ImageTags         map[string]string `json:"ImageTags"`
	Path              string            `json:"Path"`
	ProviderIDs       map[string]string `json:"ProviderIds"`
	SeriesID          string            `json:"SeriesId"`
	SeriesName        string            `json:"SeriesName"`
	Size              int64             `json:"Size"`
	Width             int               `json:"Width"`
	Height            int               `json:"Height"`
	IndexNumber       int               `json:"IndexNumber"`
	ParentIndexNumber int               `json:"ParentIndexNumber"`
	DateLastSaved     string            `json:"DateLastSaved"`
	MediaSources      []struct {
		ID      string `json:"Id"`
		Path    string `json:"Path"`
		Size    int64  `json:"Size"`
		Bitrate int64  `json:"Bitrate"`
	} `json:"MediaSources"`
}

func (m hostMediaItem) effectiveSize() int64 {
	if m.Size > 0 {
		return m.Size
	}
	var best int64
	for _, ms := range m.MediaSources {
		if ms.Size > best {
			best = ms.Size
		}
	}
	return best
}

func (m hostMediaItem) toMediaItem(libraryID, libraryName, cachedAt string) MediaItem {
	hasPrimary := strings.TrimSpace(m.ImageTags["Primary"]) != ""
	providers := m.ProviderIDs
	if providers == nil {
		providers = map[string]string{}
	}
	return MediaItem{
		ItemID:            m.ID,
		Name:              m.Name,
		Type:              m.Type,
		HasPoster:         hasPrimary,
		Path:              m.Path,
		ProviderIDs:       providers,
		FileSize:          m.effectiveSize(),
		Width:             m.Width,
		Height:            m.Height,
		IndexNumber:       m.IndexNumber,
		ParentIndexNumber: m.ParentIndexNumber,
		SeriesID:          m.SeriesID,
		SeriesName:        m.SeriesName,
		LibraryID:         libraryID,
		LibraryName:       libraryName,
		DateLastSaved:     m.DateLastSaved,
		CachedAt:          cachedAt,
	}
}

type hostItemsResponse struct {
	Items            []hostMediaItem `json:"Items"`
	TotalRecordCount int             `json:"TotalRecordCount"`
}

// StreamItems 分页流式拉取媒体条目（不含 MediaSources 以降低内存和网络开销）。
// parentID 为空时全库拉取；非空时只拉取该媒体库。
func (c *novaClient) StreamItems(ctx context.Context, parentID, itemTypes string, onPage func(items []hostMediaItem, total int) error) error {
	startIndex := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := url.Values{}
		q.Set("StartIndex", fmt.Sprintf("%d", startIndex))
		q.Set("Limit", fmt.Sprintf("%d", defaultPageSize))
		q.Set("Recursive", "true")
		if startIndex > 0 {
			q.Set("EnableTotalRecordCount", "false")
		}
		if strings.Contains(itemTypes, "Episode") || itemTypes == "" {
			q.Set("Fields", "Path,ProviderIds,ImageTags,ParentIndexNumber,IndexNumber,SeriesId,SeriesName,DateLastSaved")
		} else {
			q.Set("Fields", "Path,ProviderIds,ImageTags,DateLastSaved")
		}
		if itemTypes != "" {
			q.Set("IncludeItemTypes", itemTypes)
		}
		if parentID != "" {
			q.Set("ParentId", parentID)
		}

		var resp hostItemsResponse
		if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
			return err
		}
		if len(resp.Items) == 0 {
			break
		}
		if err := onPage(resp.Items, resp.TotalRecordCount); err != nil {
			return err
		}
		startIndex += len(resp.Items)
		if resp.TotalRecordCount > 0 && startIndex >= resp.TotalRecordCount {
			break
		}
		if len(resp.Items) < defaultPageSize {
			break
		}
	}
	return nil
}

// FetchItemSizes 仅针对指定的一批条目拉取 MediaSources 以获取精准文件大小（用于重复媒体对比）。
func (c *novaClient) FetchItemSizes(ctx context.Context, itemIDs []string) (map[string]int64, error) {
	sizes := make(map[string]int64, len(itemIDs))
	if len(itemIDs) == 0 {
		return sizes, nil
	}
	for i := 0; i < len(itemIDs); i += enrichBatchSize {
		if err := ctx.Err(); err != nil {
			return sizes, err
		}
		end := i + enrichBatchSize
		if end > len(itemIDs) {
			end = len(itemIDs)
		}
		batch := make([]string, 0, end-i)
		for _, id := range itemIDs[i:end] {
			if validateItemID(id) == nil {
				batch = append(batch, id)
			}
		}
		if len(batch) == 0 {
			continue
		}
		q := url.Values{}
		q.Set("Ids", strings.Join(batch, ","))
		q.Set("Fields", "MediaSources")
		var resp hostItemsResponse
		if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
			return sizes, err
		}
		for _, it := range resp.Items {
			if sz := it.effectiveSize(); sz > 0 {
				sizes[it.ID] = sz
			}
		}
	}
	return sizes, nil
}

// FindSeriesByTMDB 按 NovaEmby 0.17.73 文档 5.1 节使用 AnyProviderIdEquals 反查剧集。
func (c *novaClient) FindSeriesByTMDB(ctx context.Context, tmdbID string) ([]hostMediaItem, error) {
	q := url.Values{}
	q.Set("AnyProviderIdEquals", "tmdb."+tmdbID)
	q.Set("IncludeItemTypes", "Series")
	q.Set("Recursive", "true")
	q.Set("Fields", "Path")
	q.Set("Limit", "10")
	var resp hostItemsResponse
	if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// FindSeriesByName 按剧名反查剧集（无 {tmdb-xxx} 目录名时的兜底）。
func (c *novaClient) FindSeriesByName(ctx context.Context, name string) ([]hostMediaItem, error) {
	q := url.Values{}
	q.Set("SearchTerm", name)
	q.Set("IncludeItemTypes", "Series")
	q.Set("Recursive", "true")
	q.Set("Fields", "Path")
	q.Set("Limit", "10")
	var resp hostItemsResponse
	if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// SeriesEpisodesWithSize 获取指定剧集下的全部单集（含 Path 和 MediaSources 文件大小），用于文件系统直扫后的精准反查。
func (c *novaClient) SeriesEpisodesWithSize(ctx context.Context, seriesID string) ([]hostMediaItem, error) {
	if err := validateItemID(seriesID); err != nil {
		return nil, err
	}
	var all []hostMediaItem
	start := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("ParentId", seriesID)
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Episode")
		q.Set("Fields", "Path,MediaSources")
		q.Set("StartIndex", fmt.Sprintf("%d", start))
		q.Set("Limit", "1000")
		var resp hostItemsResponse
		if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
			return nil, err
		}
		if len(resp.Items) == 0 {
			break
		}
		all = append(all, resp.Items...)
		start += len(resp.Items)
		if resp.TotalRecordCount > 0 && start >= resp.TotalRecordCount {
			break
		}
		if len(resp.Items) < 1000 {
			break
		}
	}
	return all, nil
}

// DeleteItem 删除宿主媒体条目（NovaEmby 自动按媒体库设置执行深度删除 deep=true）。
// 优先使用 RESTful DELETE /emby/Items/{id}，若宿主返回 404/405/501 再回退 POST /emby/Items/Delete?Ids={id}。
// 遇到 503（宿主深度删除锁忙）或 429（限流）时自动指数退避重试。
// 所有凭据均只放 X-Emby-Token 请求头，不放 URL。
func (c *novaClient) DeleteItem(ctx context.Context, itemID string) error {
	if err := validateItemID(itemID); err != nil {
		return err
	}
	return c.doDeleteWithRetry(ctx, func() (int, error) {
		_, status, _, err := c.do(ctx, http.MethodDelete, "/emby/Items/"+url.PathEscape(itemID))
		if err == nil {
			return status, nil
		}
		if status == http.StatusMethodNotAllowed || status == http.StatusNotFound || status == http.StatusNotImplemented {
			q := url.Values{}
			q.Set("Ids", itemID)
			_, status2, _, err2 := c.do(ctx, http.MethodPost, "/emby/Items/Delete?"+q.Encode())
			return status2, err2
		}
		return status, err
	})
}

// DeleteMediaSource 按 MediaSourceId 精准单删多版本条目中的指定版本（NovaEmby 0.17.79 起支持）。
// 优先使用 DELETE /emby/Items/{itemID}?MediaSourceId={mediaSourceID}，若不支持再尝试 DELETE /emby/Items/{mediaSourceID}。
func (c *novaClient) DeleteMediaSource(ctx context.Context, itemID, mediaSourceID string) error {
	if err := validateItemID(itemID); err != nil {
		return err
	}
	if err := validateItemID(mediaSourceID); err != nil {
		return fmt.Errorf("无效的 MediaSourceId")
	}
	return c.doDeleteWithRetry(ctx, func() (int, error) {
		q := url.Values{}
		q.Set("MediaSourceId", mediaSourceID)
		_, status, _, err := c.do(ctx, http.MethodDelete, "/emby/Items/"+url.PathEscape(itemID)+"?"+q.Encode())
		if err == nil {
			return status, nil
		}
		if mediaSourceID != itemID && (status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented) {
			_, status2, _, err2 := c.do(ctx, http.MethodDelete, "/emby/Items/"+url.PathEscape(mediaSourceID))
			return status2, err2
		}
		return status, err
	})
}

// resolveMediaSourceID 查询宿主的 MediaSources 并按目标文件路径匹配对应的 MediaSourceId（用于同目录多版本 409 精准单删）。
func (c *novaClient) resolveMediaSourceID(ctx context.Context, itemID, targetPath string) (string, error) {
	if err := validateItemID(itemID); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("Ids", itemID)
	q.Set("Fields", "MediaSources,Path")
	var resp hostItemsResponse
	if err := c.getJSON(ctx, "/emby/Items?"+q.Encode(), &resp); err != nil {
		return "", err
	}
	wantPath := normalizeMatchPath(targetPath)
	for _, it := range resp.Items {
		if it.ID != itemID {
			continue
		}
		if len(it.MediaSources) == 0 {
			return "", nil
		}
		// 1. 优先按完整路径精确匹配
		if wantPath != "" {
			for _, ms := range it.MediaSources {
				msID := strings.TrimSpace(ms.ID)
				if msID == "" || validateItemID(msID) != nil {
					continue
				}
				if normalizeMatchPath(ms.Path) == wantPath {
					return msID, nil
				}
			}
			// 2. 次选按文件名唯一匹配（兼容容器路径前缀差异）
			wantBase := pathBaseLower(wantPath)
			matched := ""
			hits := 0
			for _, ms := range it.MediaSources {
				msID := strings.TrimSpace(ms.ID)
				if msID == "" || validateItemID(msID) != nil {
					continue
				}
				if wantBase != "" && pathBaseLower(ms.Path) == wantBase {
					matched = msID
					hits++
				}
			}
			if hits == 1 {
				return matched, nil
			}
		}
		// 3. 若该条目自身仅挂了单个 MediaSource，且其 ID 与条目 ID 不同，可直接用它精准单删
		if len(it.MediaSources) == 1 {
			msID := strings.TrimSpace(it.MediaSources[0].ID)
			if msID != "" && validateItemID(msID) == nil {
				return msID, nil
			}
		}
	}
	return "", nil
}

func normalizeMatchPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return strings.ReplaceAll(p, "\\", "/")
}

func pathBaseLower(p string) string {
	n := normalizeMatchPath(p)
	if n == "" {
		return ""
	}
	if idx := strings.LastIndex(n, "/"); idx >= 0 {
		n = n[idx+1:]
	}
	return strings.ToLower(strings.TrimSpace(n))
}

func isHostConflict(err error) bool {
	var he *hostHTTPError
	return errors.As(err, &he) && he.Status == http.StatusConflict
}

func isHostAuthError(err error) bool {
	var he *hostHTTPError
	return errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden)
}

// DeleteItemSmart 删除宿主条目；当 NovaEmby 0.17.79 因同目录多版本深度删除保护返回 409 时，
// 自动按路径反查 MediaSourceId 并尝试精准单删该版本。
func (c *novaClient) DeleteItemSmart(ctx context.Context, itemID, targetPath string) error {
	err := c.DeleteItem(ctx, itemID)
	if err == nil || !isHostConflict(err) {
		return err
	}
	msID, rerr := c.resolveMediaSourceID(ctx, itemID, targetPath)
	if rerr != nil || msID == "" {
		return err
	}
	return c.DeleteMediaSource(ctx, itemID, msID)
}

// DeleteItemsBatch 调用 NovaEmby 0.17.79 增强的批量删除接口（POST /emby/Items/Delete JSON 体，单次上限 500，缺失 ID 幂等跳过）。
// 若宿主不支持或批内触发冲突/权限错误，返回错误以便调用方回退到逐条精准删除。
func (c *novaClient) DeleteItemsBatch(ctx context.Context, itemIDs []string) error {
	if len(itemIDs) == 0 {
		return nil
	}
	clean := make([]string, 0, len(itemIDs))
	for _, id := range itemIDs {
		if err := validateItemID(id); err != nil {
			return err
		}
		clean = append(clean, id)
	}
	payload, err := json.Marshal(map[string][]string{"Ids": clean})
	if err != nil {
		return err
	}
	return c.doDeleteWithRetry(ctx, func() (int, error) {
		_, status, _, err := c.doWithBody(ctx, http.MethodPost, "/emby/Items/Delete", payload, "application/json")
		return status, err
	})
}

// errDeleteInfoNotSupported 表示宿主版本低于 0.17.79，未提供批量 DeleteInfo 接口。
var errDeleteInfoNotSupported = errors.New("当前 NovaEmby 宿主版本不支持批量 DeleteInfo 预览接口（需 0.17.79 或更新版本）")

// DeleteInfoResult 封装宿主 GET /emby/Items/DeleteInfo?Ids=... 的返回结果。
type DeleteInfoResult struct {
	PathsToDelete []string `json:"PathsToDelete"`
	Supported     bool     `json:"supported"`
}

// DeleteInfo 查询宿主批量删除预览（NovaEmby 0.17.79 起提供）。
// 低版本宿主返回 404/405/501 时返回 errDeleteInfoNotSupported，调用方可优雅降级。
func (c *novaClient) DeleteInfo(ctx context.Context, itemIDs []string) (*DeleteInfoResult, error) {
	if len(itemIDs) == 0 {
		return &DeleteInfoResult{PathsToDelete: []string{}, Supported: true}, nil
	}
	clean := make([]string, 0, len(itemIDs))
	for _, id := range itemIDs {
		if validateItemID(id) == nil {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return &DeleteInfoResult{PathsToDelete: []string{}, Supported: true}, nil
	}
	if len(clean) > 500 {
		clean = clean[:500]
	}
	q := url.Values{}
	q.Set("Ids", strings.Join(clean, ","))
	var raw struct {
		PathsToDelete []string `json:"PathsToDelete"`
	}
	if err := c.getJSON(ctx, "/emby/Items/DeleteInfo?"+q.Encode(), &raw); err != nil {
		var he *hostHTTPError
		if errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Status == http.StatusMethodNotAllowed || he.Status == http.StatusNotImplemented) {
			return nil, errDeleteInfoNotSupported
		}
		return nil, err
	}
	paths := raw.PathsToDelete
	if paths == nil {
		paths = []string{}
	}
	return &DeleteInfoResult{PathsToDelete: paths, Supported: true}, nil
}

var deleteRetryBackoffs = []time.Duration{
	1500 * time.Millisecond,
	3 * time.Second,
	5 * time.Second,
	8 * time.Second,
}

func (c *novaClient) doDeleteWithRetry(ctx context.Context, attempt func() (int, error)) error {
	var lastErr error
	for i := 0; i <= len(deleteRetryBackoffs); i++ {
		status, err := attempt()
		if err == nil {
			return nil
		}
		lastErr = err
		if status != http.StatusServiceUnavailable && status != http.StatusTooManyRequests {
			return err
		}
		if i == len(deleteRetryBackoffs) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(deleteRetryBackoffs[i]):
		}
	}
	return lastErr
}

// RemoteImageInfo 宿主返回的远程封面候选。
type RemoteImageInfo struct {
	ProviderName    string  `json:"ProviderName"`
	URL             string  `json:"Url"`
	ThumbnailURL    string  `json:"ThumbnailUrl"`
	Height          int     `json:"Height"`
	Width           int     `json:"Width"`
	Language        string  `json:"Language"`
	Type            string  `json:"Type"`
	CommunityRating float64 `json:"CommunityRating"`
}

type remoteImagesResponse struct {
	Images           []RemoteImageInfo `json:"Images"`
	TotalRecordCount int               `json:"TotalRecordCount"`
}

// RemoteImages 查询条目可用的远程封面列表。
func (c *novaClient) RemoteImages(ctx context.Context, itemID, imageType string) ([]RemoteImageInfo, error) {
	if err := validateItemID(itemID); err != nil {
		return nil, err
	}
	if imageType == "" {
		imageType = "Primary"
	}
	q := url.Values{}
	q.Set("Type", imageType)
	var resp remoteImagesResponse
	if err := c.getJSON(ctx, "/emby/Items/"+url.PathEscape(itemID)+"/RemoteImages?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	return resp.Images, nil
}

// DownloadRemoteImage 让宿主下载并设置远程封面。
// 严格校验 imageURL 必须为 http/https 并对查询参数做 URL 编码，防止参数注入。
func (c *novaClient) DownloadRemoteImage(ctx context.Context, itemID, imageType, imageURL, providerName string) error {
	if err := validateItemID(itemID); err != nil {
		return err
	}
	u, err := url.Parse(strings.TrimSpace(imageURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("无效的远程图片地址")
	}
	if imageType == "" {
		imageType = "Primary"
	}
	q := url.Values{}
	q.Set("Type", imageType)
	q.Set("ImageUrl", u.String())
	if providerName != "" {
		q.Set("ProviderName", providerName)
	}
	_, _, _, err = c.do(ctx, http.MethodPost, "/emby/Items/"+url.PathEscape(itemID)+"/RemoteImages/Download?"+q.Encode())
	return err
}

// errProbeNotSupported 表示当前 NovaEmby 宿主版本低于 0.17.75，未提供探测失败明细管理接口。
var errProbeNotSupported = errors.New("当前 NovaEmby 宿主版本不支持探测失败明细接口（需 0.17.75 或更新版本）")

func isProbeUnsupportedStatus(err error) bool {
	var he *hostHTTPError
	if errors.As(err, &he) {
		return he.Status == http.StatusNotFound || he.Status == http.StatusNotImplemented
	}
	return false
}

// ProbeFailuresQuery 对应 NovaEmby 0.17.75+ /api/v1/admin/metadata/probe/failures 的查询参数。
type ProbeFailuresQuery struct {
	Scope     string
	LibraryID string
	Kind      string
	Category  string
	After     string
	Limit     int
}

func (q ProbeFailuresQuery) values(includePath *bool) (url.Values, error) {
	v := url.Values{}
	scope := strings.TrimSpace(q.Scope)
	if scope == "" {
		scope = "current"
	}
	if scope != "current" && scope != "history" {
		return nil, errors.New("scope 仅支持 current 或 history")
	}
	v.Set("scope", scope)

	if lib := strings.TrimSpace(q.LibraryID); lib != "" {
		if len(lib) > 128 {
			return nil, errors.New("libraryId 长度超出限制")
		}
		v.Set("libraryId", lib)
	}
	if kind := strings.TrimSpace(q.Kind); kind != "" {
		if kind != "file" && kind != "strm" {
			return nil, errors.New("kind 仅支持 file 或 strm")
		}
		v.Set("kind", kind)
	}
	if cat := strings.TrimSpace(q.Category); cat != "" {
		if len(cat) > 128 {
			return nil, errors.New("category 长度超出限制")
		}
		v.Set("category", cat)
	}
	if after := q.After; after != "" {
		if len(after) > 512 {
			return nil, errors.New("after 游标长度超出限制")
		}
		v.Set("after", after)
	}
	if q.Limit > 0 {
		limit := q.Limit
		if limit > 200 {
			limit = 200
		}
		v.Set("limit", fmt.Sprintf("%d", limit))
	}
	if includePath != nil && *includePath {
		v.Set("includePath", "true")
	}
	return v, nil
}

// ProbeFailuresResult 透传宿主的 items、可选 next 游标与可选 total 总数，保持对宿主字段演进的兼容性。
type ProbeFailuresResult struct {
	Items []map[string]any `json:"items"`
	Next  string           `json:"next,omitempty"`
	Total *int             `json:"total,omitempty"`
}

// ProbeFailures 查询宿主探测失败明细（NovaEmby 0.17.75 起，插件开发教程 5.2 节）。
func (c *novaClient) ProbeFailures(ctx context.Context, q ProbeFailuresQuery) (*ProbeFailuresResult, error) {
	vals, err := q.values(nil)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Items      []map[string]any `json:"items"`
		Next       any              `json:"next"`
		Total      *int             `json:"total"`
		TotalCount *int             `json:"totalCount"`
	}
	if err := c.getJSON(ctx, "/api/v1/admin/metadata/probe/failures?"+vals.Encode(), &raw); err != nil {
		if isProbeUnsupportedStatus(err) {
			return nil, errProbeNotSupported
		}
		return nil, err
	}
	items := raw.Items
	if items == nil {
		items = []map[string]any{}
	}
	nextStr := ""
	switch nv := raw.Next.(type) {
	case string:
		nextStr = nv
	case float64:
		nextStr = fmt.Sprintf("%.0f", nv)
	}
	total := raw.Total
	if total == nil {
		total = raw.TotalCount
	}
	return &ProbeFailuresResult{
		Items: items,
		Next:  nextStr,
		Total: total,
	}, nil
}

// ExportProbeFailuresCSV 导出全部符合筛选条件的探测失败 CSV（默认不含容器路径，仅显式传 includePath=true 才包含）。
func (c *novaClient) ExportProbeFailuresCSV(ctx context.Context, q ProbeFailuresQuery, includePath bool) ([]byte, string, error) {
	q.After = ""
	q.Limit = 0
	vals, err := q.values(&includePath)
	if err != nil {
		return nil, "", err
	}
	body, _, ct, err := c.doWithHeaders(ctx, http.MethodGet, "/api/v1/admin/metadata/probe/failures/export?"+vals.Encode(), nil, "", "text/csv, */*")
	if err != nil {
		if isProbeUnsupportedStatus(err) {
			return nil, "", errProbeNotSupported
		}
		return nil, "", err
	}
	if ct == "" {
		ct = "text/csv; charset=utf-8"
	}
	return body, ct, nil
}

// MetadataSettings 读取宿主元数据设置（含 probeHistoryDays，默认 7 天）。
func (c *novaClient) MetadataSettings(ctx context.Context) (map[string]any, error) {
	var raw map[string]any
	if err := c.getJSON(ctx, "/api/v1/admin/metadata/settings", &raw); err != nil {
		if isProbeUnsupportedStatus(err) {
			return nil, errProbeNotSupported
		}
		return nil, err
	}
	if raw == nil {
		raw = map[string]any{}
	}
	return raw, nil
}

// UpdateProbeHistoryDays 部分修改宿主的探测失败历史保留天数（PUT /api/v1/admin/metadata/settings）。
func (c *novaClient) UpdateProbeHistoryDays(ctx context.Context, days int) (map[string]any, error) {
	if days < 1 || days > 365 {
		return nil, errors.New("失败历史保留天数必须在 1 到 365 之间")
	}
	payload, err := json.Marshal(map[string]int{"probeHistoryDays": days})
	if err != nil {
		return nil, err
	}
	body, status, ct, err := c.doWithBody(ctx, http.MethodPut, "/api/v1/admin/metadata/settings", payload, "application/json")
	if err != nil {
		if isProbeUnsupportedStatus(err) {
			return nil, errProbeNotSupported
		}
		return nil, err
	}
	if len(body) == 0 {
		return map[string]any{"probeHistoryDays": days}, nil
	}
	if ct != "" && !strings.Contains(ct, "json") {
		return nil, fmt.Errorf("宿主接口返回了非 JSON 响应（状态 %d，%s）", status, ct)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return map[string]any{"probeHistoryDays": days}, nil
	}
	return out, nil
}
