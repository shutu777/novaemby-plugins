package main

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/jenley/novaemby-plugins/sdk"
)

type application struct {
	host   *sdk.Host
	store  *Store
	engine *engine
	clk    clock

	server    string
	version   string
	backupDir string

	// 用户 ID 解析缓存：外部对外的 Emby User.Id 与 nova 账号主键可能不同，
	// 见 resolve.go。
	userMu      sync.Mutex
	hostFetchMu sync.Mutex
	users       userCache
	hostKey     string
	hostBase    string
}

func validateConfig(c sdk.Config) error {
	for _, rule := range []struct {
		key       string
		low, high int64
	}{
		{"retentionDays", 0, 3650},
		{"maxRows", 1000, 500000},
		{"ignoreShorterThan", 0, 86400},
	} {
		raw, ok := c[rule.key]
		if !ok {
			continue
		}
		switch v := raw.(type) {
		case int64:
		case float64:
			if v != float64(int64(v)) {
				return fmt.Errorf("%s 必须是整数", rule.key)
			}
		default:
			return fmt.Errorf("%s 必须是整数", rule.key)
		}
		n := c.Int(rule.key)
		if n < rule.low || n > rule.high {
			return fmt.Errorf("%s 必须在 %d 到 %d 之间", rule.key, rule.low, rule.high)
		}
	}
	return nil
}

func main() {
	a := &application{}

	sdk.Run(&sdk.Plugin{
		OnInit: func(h *sdk.Host) error {
			if err := validateConfig(h.Config()); err != nil {
				return err
			}
			a.host = h
			a.clk = newClock(h.TimeZone())
			a.setHostAccess(h.Config())
			a.server = h.Server().Name
			a.version = h.Version()
			a.backupDir = filepath.Join(h.DataDir(), "backups")

			store, err := OpenStore(filepath.Join(h.DataDir(), "playback_reporting.db"), a.clk.zone)
			if err != nil {
				return err
			}
			a.store = store
			a.engine = newEngine(store, a.clk, h, h.Config(), a.backupDir)
			a.engine.onUserChange = a.invalidateUserCache

			// 启动时按配置做一次轻量清理，避免长时间停机后数据文件无限增长。
			if removed, err := store.Cleanup(int(cfgInt(h.Config(), "retentionDays", 365)), int(cfgInt(h.Config(), "maxRows", defaultLimit)), a.clk.now()); err != nil {
				h.Warn("启动清理失败，历史记录保留", "error", err.Error())
			} else if removed > 0 {
				h.Info("启动清理完成", "removed", removed)
			}
			h.Info("Playback Reporting 已启动", "version", a.version, "timeZone", a.clk.zone.String(), "data", h.DataDir())
			return nil
		},
		OnConfigure: func(h *sdk.Host, c sdk.Config) error {
			if err := validateConfig(c); err != nil {
				return err
			}
			a.setHostAccess(c)
			if a.engine != nil {
				a.engine.setConfig(c)
			}
			return nil
		},
		OnEvent: func(h *sdk.Host, ev sdk.Event) {
			a.engine.OnEvent(h, ev)
		},
		Routes: a.routes(),
		Tasks: map[string]sdk.TaskFunc{
			"Cleanup": func(h *sdk.Host, t *sdk.Task) (string, error) {
				if a.store == nil {
					return "", sdk.Skip("插件尚未就绪")
				}
				if err := t.Context.Err(); err != nil {
					return "", err
				}
				t.Progress(20)
				days := int(cfgInt(h.Config(), "retentionDays", 365))
				limit := int(cfgInt(h.Config(), "maxRows", defaultLimit))
				removed, err := a.store.Cleanup(days, limit, a.clk.now())
				t.Progress(100)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("清理 %d 条播放记录（保留 %d 天，最多 %d 条）", removed, days, limit), nil
			},
			"Backup": func(h *sdk.Host, t *sdk.Task) (string, error) {
				if a.store == nil {
					return "", sdk.Skip("插件尚未就绪")
				}
				name, err := a.store.SaveBackup(a.backupDir, a.clk.now())
				if err != nil {
					return "", err
				}
				return "已生成备份 " + name, nil
			},
		},
		OnShutdown: func(h *sdk.Host) {
			if a.engine != nil {
				a.engine.close()
			}
			if a.store != nil {
				if err := a.store.Close(); err != nil {
					h.Error("关闭数据库失败", "error", err.Error())
				}
			}
		},
	})
}
