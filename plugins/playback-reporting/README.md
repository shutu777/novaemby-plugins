# Playback Reporting

NovaEmby 插件，按 **Emby「Playback Reporting」** 的数据模型与统计口径记录播放行为：每一次播放一行记录，
播放次数按行数统计，播放时长按 `PlayDuration − PauseDuration`（净观看秒数）统计。

- 插件 ID：`playback-reporting`（页面路由 `/playback-reporting`）
- 版本：1.0.3，协议 1（`minServerVersion` 0.17.7），平台 linux/amd64、linux/arm64
- 作者：shutu736

## 安装

1. 让 NovaEmby 具备插件能力（16g 起需要激活）。本插件的页面依赖 NovaEmby 的 `page` 能力。
2. 二选一：
   - **自定义仓库**：在 NovaEmby 的插件商店添加本仓库的 `index.json` 地址，
     `https://raw.githubusercontent.com/shutu777/novaemby-plugins/main/index.json`，然后安装 Playback Reporting。
   - **本地包**：把 `playback-reporting-1.0.0.zip` 安装到插件（插件目录结构：`manifest.json`、`bin/`、`assets/`）。
3. 启用插件，管理员在左侧「插件 → Playback Reporting」打开页面。

> 旧版「历史播放记录」（`playback-history`）的数据格式与统计口径不同，本插件不复用它。
> 如需保留旧数据，请先导出，再按下方「导入」把旧记录转成 TSV 后导入。

## 统计口径（与 Emby 一致）

`PlaybackActivity` 表与 Emby 插件同构：

| 列 | 含义 |
|---|---|
| `DateCreated` | 播放开始时间（宿主时区的墙钟时间，`YYYY-MM-DD HH:MM:SS`） |
| `UserId` / `ItemId` / `ItemType` / `ItemName` | 用户与媒体标识；剧集名称按 Emby 的 `剧名 - s01e02 - 集名` 存库，页面展示为「剧名 + 第 1 季 第 2 集」 |
| `PlaybackMethod` / `ClientName` / `DeviceName` | 播放方式、客户端、设备 |
| `PlayDuration` | 从开始到当前事件的墙钟秒数（包含暂停） |
| `PauseDuration` | 累计暂停秒数 |
| `RemoteAddress` / `TranscodeReasons` | 客户端地址、转码原因（宿主事件提供时） |

- **播放次数** = 时间窗口内的记录条数（`COUNT(1)`）。
- **播放时长** = `SUM(PlayDuration - PauseDuration)`，即扣除暂停后的净播放秒数。
- 报表的自然日按**宿主时区**切分（`app.TimeZone`），跨小时的记录按分钟拆分到 7×24 热力图。
- 排除名单（`UserList`）中的用户不计入任何报表，但明细与导出仍保留。
- 配置项「忽略短播放」对应 Emby 的 `IgnoreSmallerThan`：只影响报表与图表，不影响明细。

记录的时机与 Emby 的 20 秒心跳一致：`playback.started` 落库 → `playback.progress` / `playback.paused` 更新
`PlayDuration`、`PauseDuration` → `playback.stopped` 写入最终值并结束会话。
同一「设备 + 用户 + 媒体 + 播放方式」视为同一会话；会话结束（或 15 分钟没有任何事件）后再次播放会新建一行。

## 页面

| 视图 | 内容 |
|---|---|
| 总览 | 播放次数、净播放时长、活跃用户、观看内容；每日趋势（次数/时长切换）；内容类型、客户端、设备分布；用户与内容排行；最近播放；进行中的会话 |
| 用户 | 用户维度的次数/时长/最近活动，可排除/恢复统计；点击进入用户详情（趋势、常看内容、客户端、设备、时段热力图、最近记录） |
| 内容 | 电影 / 剧集 / 全部；剧集按剧名聚合（与 `TvShowsReport` 一致）；条目级次数、时长、用户数 |
| 时段 | 一周 7×24 小时净播放时长热力图与峰值时段 |
| 播放明细 | 日期、类型、关键词、排序、分页；删除单条记录；导出 TSV |
| 自定义查询 | 对 `PlaybackActivity` 执行只读 SQL（只允许单条 SELECT/WITH/EXPLAIN） |
| 设置与备份 | 采集配置（只读，改配置请到 NovaEmby 插件设置）、运行状态、生成/导入备份、参与统计的用户、清空数据 |

页面为单页应用，同源 Cookie 登录，所有接口要求管理员；写操作自动携带 `X-Nova-CSRF`。
支持浅色/深色主题与移动端布局。

## 配置项

| 键 | 默认 | 说明 |
|---|---|---|
| `recordMovies` | 开 | 记录电影 |
| `recordEpisodes` | 开 | 记录剧集 |
| `recordOther` | 开 | 记录音乐、家庭视频、直播等其他类型 |
| `retentionDays` | 365 | 保留天数，0 = 不按时间清理 |
| `maxRows` | 200000 | 最大记录数，超出删除最早的记录 |
| `ignoreShorterThan` | 0 | 报表忽略净时长不超过该秒数的记录（Emby `IgnoreSmallerThan`） |
| `serverApiKey` | 空 | 宿主管理员 API 密钥（可选）。只用于把外部传入的 Emby `User.Id` 反查成账号主键，见下节 |
| `serverUrl` | 空 | 回环访问宿主用的地址，默认 `http://127.0.0.1:8096`；宿主换过 Emby 端口时改这里 |

计划任务：**清理过期播放记录**（默认每天 04:20）、**备份播放统计数据库**（默认每天 03:40，TSV 保存到插件
数据目录 `backups/`，保留最近 20 份）。

## HTTP 接口

### A. Emby 兼容接口（与 Emby 插件同路径、同参数、同响应字段）

宿主会同时响应 `/emby`、`/mediabrowser` 前缀，例如
`GET /emby/user_usage_stats/PlayActivity?days=30&end_date=2026-11-30&data_type=time`。

| 方法 | 路由 | 说明 |
|---|---|---|
| GET | `/user_usage_stats/PlayActivity` | `days`、`end_date`、`filter`（逗号分隔的 ItemType）、`data_type=count\|time`；返回每用户每日数值，末尾附 `labels_user` |
| GET | `/user_usage_stats/{UserID}/{Date}/GetItems` | 某用户某天的播放明细；`Filter` 为 ItemType 过滤 |
| GET | `/user_usage_stats/UserPlaylist` | `user_id`、`aggregate_data`、`filter_name`、`days`、`end_date` |
| GET | `/user_usage_stats/HourlyReport` | `user_id`、`days`、`end_date`、`filter`；返回 168 个 `星期-小时` 键（星期 0 = 周日） |
| GET | `/user_usage_stats/{BreakdownType}/BreakdownReport` | `BreakdownType`：`UserId`、`ItemType`、`PlaybackMethod`、`ClientName`、`DeviceName`；返回 `label/count/time` |
| GET | `/user_usage_stats/TvShowsReport` | 按剧名聚合的 `label/count/time`（`ItemName` 第一个 ` - ` 之前） |
| GET | `/user_usage_stats/MoviesReport` | 按电影名聚合 |
| GET | `/user_usage_stats/user_activity` | 每用户最新记录、播放次数、总时长、最近内容 |
| GET | `/user_usage_stats/user_list` | 用户与是否在排除名单 |
| GET | `/user_usage_stats/type_filter_list` | 出现过的 ItemType |
| GET | `/user_usage_stats/user_manage/{Action}/{Id}` | `add` 加入排除名单，其他动作移除 |
| GET | `/user_usage_stats/session_list` | 正在记录的播放会话（来自插件内存） |
| GET | `/user_usage_stats/get_items` | 历史中出现过的内容（`filter`、`item_type`、`parent`） |
| GET | `/user_usage_stats/get_item_stats` | 某内容按用户的播放次数/时长（`id`） |
| GET | `/user_usage_stats/get_item_path` | 固定返回 `[]`（宿主 SDK 不提供媒体库路径接口） |
| GET | `/user_usage_stats/save_backup` | 生成 TSV 备份 |
| GET | `/user_usage_stats/load_backup` | `backupfile`（只接受 `backups/` 下的文件名） |
| POST | `/user_usage_stats/import_backup` | 请求体为 TSV 文本，可直接贴 Emby 的 `ExportRawData` 结果 |
| POST | `/user_usage_stats/submit_custom_query` | `{CustomQueryString, ReplaceUserId}` → `{colums, results, message}`；只读 |

### B. 页面接口

| 方法 | 路由 | 说明 |
|---|---|---|
| GET | `/playback-reporting` | 页面 |
| GET | `/playback-reporting/api/bootstrap` | 版本、时区、用户目录、配置、会话、备份、计数 |
| GET | `/playback-reporting/api/overview` | `days`、`end_date`、`user`；KPI、每日序列、类型/客户端/设备、排行、最近播放、峰值 |
| GET | `/playback-reporting/api/activity` | `page`、`size`、`user`、`type`、`q`、`from`、`to`、`sort` |
| GET | `/playback-reporting/api/users` | 用户维度汇总 |
| GET | `/playback-reporting/api/user-ids` | 用户 ID 对照：插件库的账号主键 vs 宿主对外 `User.Id`，以及已有的别名映射 |
| GET | `/playback-reporting/api/user/{id}` | 用户详情 |
| GET | `/playback-reporting/api/items` | `type`、`q`、`user`、`days`；条目聚合 + 剧集聚合 |
| GET | `/playback-reporting/api/hourly` | 7×24 网格与峰值 |
| GET | `/playback-reporting/api/breakdown` | 维度分项 |
| GET | `/playback-reporting/api/sessions` | 进行中的会话 |
| GET | `/playback-reporting/api/backups` | 备份文件列表 |
| GET | `/playback-reporting/api/export` | 下载全部记录（TSV） |
| POST | `/playback-reporting/api/backup` | 生成备份 |
| POST | `/playback-reporting/api/import` | `{tsv}` 或原始 TSV |
| POST | `/playback-reporting/api/clear` | `{confirm:true, userId?, before?}` |
| DELETE | `/playback-reporting/api/activity/{rowId}` | 删除单条记录 |
| POST | `/playback-reporting/api/users/{id}/exclude` · `/include` | 排除 / 恢复统计 |

所有路由 `auth: admin`，代码再次校验 `r.User.IsAdmin`。

## 用户 ID 与外部接口

NovaEmby 给插件的事件里，`Session.UserID` / `UserID` 是**账号主键**；而宿主对外 Emby API 的 `User.Id`
有可能是**另一个 ID**（插件开发教程 v1.8 第 6 节）。外部脚本（例如 RT 的观影榜单）通常先调 `/Users`
拿对外 ID，再用它调 `/user_usage_stats/{UserID}/{Date}/GetItems`，两边不一致时就会查不到数据。

插件按下面的顺序解析请求里的用户 ID，全部不命中时按原值处理（行为与旧版一致）：

1. 本地 `Users.UserId` 直接命中；
2. `UserAlias` 表里已有的映射（外部 ID → 账号主键，落库后重启仍有效）；
3. 传入值其实是某个用户名（忽略大小写与首尾空白，重名不映射）；
4. 配置了 `serverApiKey` 时回环请求宿主 `/Users`（失败回退 `/emby/Users`），把对外 ID 换成用户名，
   再映射回账号主键，并写进 `UserAlias`；宿主用户表缓存 5 分钟。

先确认到底需不需要映射：

```bash
KEY=<管理员 API 密钥>
curl -s -H "X-Emby-Token: $KEY"   http://HOST:8098/playback-reporting/api/user-ids | python3 -m json.tool
```

`match: true` 表示宿主对外 ID 与插件账号主键一致，不用做任何事；`match: false` 时把 `serverApiKey`
填上，插件会对后续请求自动映射（日志里有「用户 ID 已映射到账号主键」）。

## 数据与边界

- 数据文件：插件 DataDir 下 `playback_reporting.db`（SQLite），`backups/` 下为 TSV 备份。
- 事件驱动：NovaEmby 没有「查询当前会话」的插件接口，因此本插件不轮询宿主会话；时长由
  `playback.progress` / `playback.paused` / `playback.stopped` 事件驱动，停止事件缺失时在 15 分钟无事件后结束会话。
- 插件重启时正在播放的会话没有 tracker，之后的事件不会补建记录（停机会丢失该次播放的开始时间）。
  启用前与停机期间的播放不会补录。
- 会话时长是墙钟时间，净时长扣除暂停；**不是**媒体实际播放位置。用户拖动进度不会改变时长。
- 与 Emby 的差异：
  - `save_backup` 固定写入插件 DataDir 的 `backups/`（不读取 Emby 的备份路径配置）；
  - `load_backup` 只接受该目录下的文件名（防止任意路径读取）；
  - `get_item_path` 返回空数组；
  - `get_item_stats` 的 `played/play_count` 由历史记录推断，不读取宿主 UserData；
  - `session_list` 只包含本插件正在跟踪的会话。
- 时区：使用宿主 `app.TimeZone`，无效时回退 UTC；修改宿主时区后新记录按新时区写入，历史记录保持原样。

## 开发

```bash
go test ./...                       # 单元测试（统计口径、导入导出、事件解析）
go run ./tools/mkrepo check -plugin plugins/playback-reporting
go run ./tools/mkrepo build -plugin plugins/playback-reporting -out dist
node --check plugins/playback-reporting/assets/app.js
node --check plugins/playback-reporting/assets/core.js
```

CI（`.github/workflows/release.yml`）会执行 `go vet`、`go test`、manifest 检查，交叉编译
linux/amd64 与 linux/arm64，打 zip、建 Release 并更新 `index.json`。

## 验证记录

- `go test -race ./...`：通过。
- 模拟宿主端到端（JSON-RPC `initialize` / `event` / `http`）：两条播放（一条 30 分钟含 8 分钟暂停、一条 30 分钟无暂停），
  `PlayActivity` 次数 1/1、时长 1320s/1800s，`GetItems`、`HourlyReport`（168 键）、`BreakdownReport`、
  `TvShowsReport`、`MoviesReport`、`user_activity`、`user_list`、`type_filter_list`、自定义查询、页面与静态资源、
  删除、备份、排除名单、非管理员 403、写 SQL 拒绝等 45 项断言全部通过。

