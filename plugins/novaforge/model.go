package main

import "time"

// MediaItem 表示从 NovaEmby 宿主接口同步到本地缓存的媒体条目。
type MediaItem struct {
	ItemID            string            `json:"itemId"`
	Name              string            `json:"name"`
	Type              string            `json:"type"` // Movie / Series / Episode
	HasPoster         bool              `json:"hasPoster"`
	Path              string            `json:"path"`
	ProviderIDs       map[string]string `json:"providerIds"`
	FileSize          int64             `json:"fileSize"`
	Width             int               `json:"width"`
	Height            int               `json:"height"`
	IndexNumber       int               `json:"indexNumber"`
	ParentIndexNumber int               `json:"parentIndexNumber"`
	SeriesID          string            `json:"seriesId"`
	SeriesName        string            `json:"seriesName"`
	LibraryID         string            `json:"libraryId"`
	LibraryName       string            `json:"libraryName"`
	DateLastSaved     string            `json:"dateLastSaved"`
	CachedAt          string            `json:"cachedAt"`
}

// ScrapeAnomaly 表示一条刮削异常记录（Movie / Series 缺少封面或外部 ID）。
type ScrapeAnomaly struct {
	ID              int64  `json:"id"`
	ItemID          string `json:"itemId"`
	Name            string `json:"name"`
	Type            string `json:"type"` // Movie / Series
	MissingPoster   bool   `json:"missingPoster"`
	MissingProvider bool   `json:"missingProvider"`
	Path            string `json:"path"`
	LibraryName     string `json:"libraryName"`
	CreatedAt       string `json:"createdAt"`
}

// DuplicateMedia 表示一条重复媒体条目记录。
type DuplicateMedia struct {
	ID          int64  `json:"id"`
	GroupKey    string `json:"groupKey"`
	GroupName   string `json:"groupName"`
	ItemID      string `json:"itemId"`
	Name        string `json:"name"`
	Type        string `json:"type"` // Movie / Episode
	Path        string `json:"path"`
	LibraryName string `json:"libraryName"`
	FileSize    int64  `json:"fileSize"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	CreatedAt   string `json:"createdAt"`
}

// DuplicateGroup 是按 GroupKey 聚合后的重复组。
type DuplicateGroup struct {
	GroupKey    string           `json:"groupKey"`
	GroupName   string           `json:"groupName"`
	MediaType   string           `json:"mediaType"` // Movie / Episode
	LibraryName string           `json:"libraryName"`
	Count       int              `json:"count"`
	TotalSize   int64            `json:"totalSize"`
	FreedSize   int64            `json:"freedSize"`
	Items       []DuplicateMedia `json:"items"`
}

// PreviewItem 是重复媒体清理预览中的单条记录。
type PreviewItem struct {
	ItemID       string `json:"itemId"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Path         string `json:"path"`
	LibraryName  string `json:"libraryName"`
	FileSize     int64  `json:"fileSize"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	ShouldDelete bool   `json:"shouldDelete"`
}

// PreviewGroup 是重复媒体清理预览中的分组记录。
type PreviewGroup struct {
	GroupKey    string        `json:"groupKey"`
	GroupName   string        `json:"groupName"`
	MediaType   string        `json:"mediaType"`
	LibraryName string        `json:"libraryName"`
	Items       []PreviewItem `json:"items"`
}

// AnalysisResult 表示一次分析任务的统计摘要。
type AnalysisResult struct {
	TotalScanned int `json:"totalScanned"`
	AnomalyCount int `json:"anomalyCount"`
	GroupCount   int `json:"groupCount,omitempty"`
}

// SyncState 表示当前后台极速扫描任务的实时状态。
type SyncState struct {
	Running         bool   `json:"running"`
	Mode            string `json:"mode,omitempty"`       // all / scrape / duplicate
	Engine          string `json:"engine,omitempty"`     // fs+api / api
	Phase           string `json:"phase"`                // idle / libraries / scrape / duplicate / resolve / done / error
	CurrentLibrary  string `json:"currentLibrary"`
	ProcessedItems  int    `json:"processedItems"`
	TotalEstimate   int    `json:"totalEstimate"`
	DurationMs      int64  `json:"durationMs,omitempty"`
	StartedAt       string `json:"startedAt,omitempty"`
	FinishedAt      string `json:"finishedAt,omitempty"`
	LastError       string `json:"lastError,omitempty"`
	DirtySinceEvent bool   `json:"dirtySinceEvent"`
}

// CacheStats 汇总缓存条目与媒体库分布。
type CacheStats struct {
	TotalItems    int64          `json:"totalItems"`
	MovieCount    int64          `json:"movieCount"`
	SeriesCount   int64          `json:"seriesCount"`
	EpisodeCount  int64          `json:"episodeCount"`
	LastSyncAt    string         `json:"lastSyncAt"`
	Libraries     []LibraryCount `json:"libraries"`
}

// LibraryCount 表示单个媒体库的统计计数。
type LibraryCount struct {
	Name         string `json:"name"`
	Total        int64  `json:"total"`
	Movies       int64  `json:"movies"`
	Series       int64  `json:"series"`
	Episodes     int64  `json:"episodes"`
	AnomalyCount int64  `json:"anomalyCount"`
	DupGroups    int64  `json:"dupGroups"`
}

// FreshnessInfo 表示本地缓存与宿主条目总数的新鲜度对比。
type FreshnessInfo struct {
	Checked    bool  `json:"checked"`
	IsStale    bool  `json:"isStale"`
	LocalCount int64 `json:"localCount"`
	HostCount  int64 `json:"hostCount"`
}

// ScanLog 记录同步与分析操作历史。
type ScanLog struct {
	ID           int64  `json:"id"`
	Module       string `json:"module"` // sync / scrape_anomaly / duplicate_media
	Status       string `json:"status"` // ok / error
	TotalScanned int    `json:"totalScanned"`
	AnomalyCount int    `json:"anomalyCount"`
	Message      string `json:"message"`
	FinishedAt   string `json:"finishedAt"`
}

// ItemCounts 对应 NovaEmby GET /emby/Items/Counts 响应。
// 注意：按 NovaEmby 0.17.73 规范，ItemCount 为 0，分类总数使用 MovieCount/SeriesCount/EpisodeCount。
type ItemCounts struct {
	MovieCount   int64 `json:"MovieCount"`
	SeriesCount  int64 `json:"SeriesCount"`
	EpisodeCount int64 `json:"EpisodeCount"`
}

func (c ItemCounts) TotalMedia() int64 {
	return c.MovieCount + c.SeriesCount + c.EpisodeCount
}

// PluginPrefs 持久化在插件本地 SQLite 中的可编辑偏好设置（可在「连接与维护」页面直接修改）。
type PluginPrefs struct {
	DefaultVersionMode      string   `json:"defaultVersionMode"` // single / dual
	CrossLibraryDedup       bool     `json:"crossLibraryDedup"`
	AutoAnalyzeOnScan       bool     `json:"autoAnalyzeOnScan"`
	DeleteConcurrency       int      `json:"deleteConcurrency"`
	ExcludedLibraries       []string `json:"excludedLibraries"`
	ScrapeExcludedLibraries []string `json:"scrapeExcludedLibraries"`
}

// LibraryInfo 返回给前端的媒体库基础信息（不包含物理路径）。
type LibraryInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	CollectionType string `json:"collectionType"`
	IsVirtual      bool   `json:"isVirtual"`
}

// clock 封装宿主时区与时间格式化。
type clock struct {
	zone *time.Location
}

const stampLayout = "2006-01-02 15:04:05"

func newClock(tzName string) clock {
	if tzName != "" {
		if loc, err := time.LoadLocation(tzName); err == nil {
			return clock{zone: loc}
		}
	}
	return clock{zone: time.UTC}
}

func (c clock) now() time.Time {
	loc := c.zone
	if loc == nil {
		loc = time.UTC
	}
	return time.Now().In(loc)
}

func (c clock) nowStamp() string {
	return c.now().Format(stampLayout)
}
