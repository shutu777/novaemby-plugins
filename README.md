# NovaEmby 插件：Playback Reporting

本仓库是 NovaEmby 插件仓库（模板来自官方 `novaemby-plugins`），目前包含一个插件：

| 插件 | 说明 |
|---|---|
| [`playback-reporting`](plugins/playback-reporting) | 与 Emby「Playback Reporting」一致口径的播放统计：播放次数、净播放时长、用户/内容/客户端/时段报表、明细查询、备份与自定义 SQL |

## 安装

### 方式一：作为自定义插件仓库

在 NovaEmby 的插件商店中添加本仓库的清单地址：

```
https://raw.githubusercontent.com/shutu777/novaemby-plugins/main/index.json
```

然后在插件列表里安装 **Playback Reporting**。NovaEmby 需要 16g 或更新版本（插件页面能力），并已激活插件功能。

### 方式二：本地安装包

`dist/playback-reporting-<版本>.zip` 是可直接安装的插件包（linux/amd64 + linux/arm64）：

```
manifest.json
bin/playback-reporting-linux-amd64
bin/playback-reporting-linux-arm64
assets/…
```

## 发布

推送 `main` 后 GitHub Actions 会：`go vet` / `go test` → 检查 manifest → 交叉编译 amd64/arm64 →
打 zip → 建 Release（标签 `playback-reporting-v<版本>`）→ 更新 `index.json`（配置了
`NOVA_PLUGIN_SIGN_KEY` 时会签名，并把 `index.json` / `index.json.sig` 提交回 `main`）。

修改插件后记得把 `plugins/playback-reporting/manifest.json` 的 `version` 加一，并在
`plugins/playback-reporting/CHANGELOG/<版本>.md` 写发版说明（Actions 会把它作为 Release notes）。

发布后的自查（三处必须一致）：

```bash
gh release view playback-reporting-v<版本> --json tagName,assets
curl -sL -o /dev/null -w '%{http_code}\n' \
  https://github.com/shutu777/novaemby-plugins/releases/download/playback-reporting-v<版本>/playback-reporting-<版本>.zip
curl -s https://raw.githubusercontent.com/shutu777/novaemby-plugins/main/index.json | \
  python3 -c "import sys,json;print([v['version'] for v in json.load(sys.stdin)['plugins'][0]['versions']])"
```

### 发布与安装的坑（踩过的）

- **不要手动往 `index.json` 里加新版本**：Actions 用 `mkrepo has` 判断"是否已发布"，看到版本已存在就直接跳过，Release 不会创建 —— 结果商店里版本号变了、下载却 404。改完 `git checkout -- index.json` 让 CI 自己写。
- **GitHub raw 有约 5 分钟 CDN 缓存**：发布后 NovaEmby 立刻"刷新商店"可能还看到旧版本，等几分钟再刷（用 `curl` 看 raw 是新的，不代表宿主那边拿到的也是新的）。
- **上传安装的插件不能走商店"更新"**：NovaEmby 会返回 `PLUGIN_INVALID`（"这个插件是上传安装的，请上传新的插件包来更新"）。要换回商店更新，需要卸载（勾选保留数据）后从商店重装。
- 未签名（没有 `NOVA_PLUGIN_SIGN_KEY`）时，安装/上传要带 `confirmUnsigned=true`，管理界面会要求确认风险。

### 直接装到运行中的 NovaEmby（不用进网页）

管理员 API 密钥可以当 `X-Emby-Token` 用（ResourceTool 里 `emby302_configs.api_key` 那串就行）：

```bash
KEY=<API 密钥>
curl -s -H "X-Emby-Token: $KEY" http://HOST:8098/api/v1/admin/plugins/playback-reporting
curl -s -X POST "http://HOST:8098/api/v1/admin/plugin/upload?confirmUnsigned=true" \
  -H "X-Emby-Token: $KEY" -H "Content-Type: application/zip" \
  --data-binary @dist/playback-reporting-<版本>.zip
curl -s -X POST -H "X-Emby-Token: $KEY" \
  http://HOST:8098/api/v1/admin/plugins/playback-reporting/restart
curl -s "http://HOST:8098/api/v1/admin/plugin/catalog?refresh=1" -H "X-Emby-Token: $KEY"
```

装完用 `/user_usage_stats/user_activity?days=0&end_date=…&api_key=$KEY` 抽查一次窗口口径。

## 目录

| 路径 | 内容 |
|---|---|
| `plugins/playback-reporting/` | 插件源码、页面资源、README、CHANGELOG |
| `sdk/` | NovaEmby 插件 Go SDK（协议 1） |
| `tools/mkrepo/` | 打包、维护 `index.json`、签名 |
| `docs/` | 官方插件开发教程 |
| `dist/` | 本地构建产物（不提交时可删除） |

## 开发

```bash
go test ./...                                      # 单元测试
go run ./tools/mkrepo check -plugin plugins/playback-reporting
go run ./tools/mkrepo build -plugin plugins/playback-reporting -out dist
node --check plugins/playback-reporting/assets/app.js
node --check plugins/playback-reporting/assets/core.js
```

插件实现与接口说明见 [`plugins/playback-reporting/README.md`](plugins/playback-reporting/README.md)。
