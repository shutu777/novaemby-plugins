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

`dist/playback-reporting-1.0.0.zip` 是可直接安装的插件包（linux/amd64 + linux/arm64）：

```
manifest.json
bin/playback-reporting-linux-amd64
bin/playback-reporting-linux-arm64
assets/…
```

## 发布

推送 `main` 后 GitHub Actions 会：`go vet` / `go test` → 检查 manifest → 交叉编译 amd64/arm64 →
打 zip → 建 Release（标签 `playback-reporting-v<版本>`）→ 更新 `index.json`（配置了
`NOVA_PLUGIN_SIGN_KEY` 时会签名）。

修改插件后记得把 `plugins/playback-reporting/manifest.json` 的 `version` 加一。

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
