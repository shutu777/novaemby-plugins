# NovaForge

面向 **NovaEmby（0.17.73+）** 的媒体库质量巡检与治理插件，移植自 EmbyForge（`ef-pro`）的「刮削异常」与「重复媒体」两大核心能力，全面适配 NovaEmby 插件协议 1 与宿主回环接口。

- 插件 ID：`novaforge`（页面路由 `/novaforge`）
- 版本：`1.1.1`，协议 `1`，最低宿主版本：`0.17.73`（探测失败明细需 `0.17.75+`，低版本自动优雅降级）
- 平台：`linux/amd64`、`linux/arm64`（纯 Go，零 CGO）
- 作者：殊途

## 核心功能

1. **总览与低内存流式同步**
   - 通过宿主回环接口（`Items/Counts`、`Library/VirtualFolders`、按库分页 `Items`）将电影、剧集、单集流式同步至插件数据目录的本地 SQLite（`novaforge.db`），支持数十万级大库低内存运行。
   - 订阅 `library.scan_finished`、`metadata.item_ready`、`library.items_deleted` 等事件，自动感知变更并在删除后即时清理本地记录。
   - 注册计划任务 `SyncAndAnalyze`（支持在 NovaEmby 计划任务中按需开启或手动运行，实时上报进度）。
2. **刮削异常检测**
   - 检出 `Movie` 和 `Series` 中**缺少封面（Primary）**或**缺少外部 ID（TMDB/IMDB）**的条目。
   - 支持按问题类型（缺封面 / 缺外部 ID / 两者都缺）、媒体类型、媒体库、关键词筛选与分页。
   - 支持单条 / 批量查找并下载远程封面，以及带白名单校验与二次确认的批量删除。
3. **重复媒体检测与智能清理**
   - **电影**：按「TMDB ID + 媒体库」分组，不同媒体库（如 1080P 库与 4K 库）互不误报。
   - **剧集**：按「剧集 + 季号 + 集号」分组，优先从路径提取 `Season N`，支持 `SxxEyy`、`EPxx`、`第N集`、纯数字文件名，并独立识别多集合并文件（如 `S04E13-E18`）避免与单集碰撞。
   - 支持**单版本库（2+ 重复）**与**双版本库（3+ 重复）**模式切换。
   - 仅对重复条目按需补查 `MediaSources` 获取精准文件大小，预览清理时默认保留每组最大版本，支持单选与跨页批量清理。
4. **探测失败明细巡检（NovaEmby 0.17.75+）**
   - 零额外扫库与同步开销，按需直连宿主管理接口（同源会话优先 + 后端代理回退）排查失效 `.strm` 与损坏本地文件。
   - 支持「当前失败 / 失败历史」切换、「全部 / STRM / 本地文件」来源筛选、按媒体库与失败分类筛选、游标分页、CSV 导出（可选含容器路径，不返回 STRM 目标地址）以及在线配置历史保留天数（`probeHistoryDays`）。

## 安全加固

- **全路由管理员鉴权**：`manifest.json` 全部路由声明 `auth: admin`，服务端中间件对每次请求再次校验 `r.User != nil && r.User.IsAdmin`（未登录 401，非管理员 403）。
- **零凭据泄漏**：`serverApiKey` 使用 `secret` 类型，仅通过回环请求头 `X-Emby-Token` 发送，绝不放 URL 查询参数、绝不落日志、绝不返回给前端；彻底移除明文账号密码登录。
- **防 SSRF 与代理外泄**：`serverUrl` 严格限制仅允许本机回环地址（`127.0.0.1` / `localhost` / `[::1]`），禁用代理（`Proxy: nil`）与自动重定向，防止管理员 API Key 外泄。
- **防越权删除与 CSRF/XSS**：写请求校验宿主 `X-Nova-CSRF`，删除操作强制 `confirm: true` 且仅允许删除当前异常/重复表中的白名单 `itemId`，并写入宿主活动日志审计；页面启用严格 CSP 与全量 HTML 转义。

## 开发与校验

```sh
cd ~/code/nova/plugins/novaemby-plugins
go test -race ./...
go run ./tools/mkrepo check -plugin plugins/novaforge
go run ./tools/mkrepo build -plugin plugins/novaforge -out dist
node --check plugins/novaforge/assets/core.js
node --check plugins/novaforge/assets/app.js
```
