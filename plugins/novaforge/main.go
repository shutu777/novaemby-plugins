package main

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jenley/novaemby-plugins/sdk"
)

type application struct {
	mu      sync.RWMutex
	config  sdk.Config
	server  sdk.ServerInfo
	version string
	clk     clock

	store   *store
	syncMgr syncManager
}

func newApplication() *application {
	return &application{
		config: sdk.Config{},
		clk:    newClock("UTC"),
	}
}

func (a *application) cfg() sdk.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := sdk.Config{}
	for k, v := range a.config {
		out[k] = v
	}
	return out
}

func (a *application) setConfig(c sdk.Config) {
	a.mu.Lock()
	a.config = c
	a.mu.Unlock()
}

func (a *application) effectivePrefs() PluginPrefs {
	c := a.cfg()
	mode := c.String("defaultVersionMode")
	if mode != "dual" {
		mode = "single"
	}
	cross := true
	if _, exists := c["crossLibraryDedup"]; exists {
		cross = c.Bool("crossLibraryDedup")
	}
	conc := int(c.Int("deleteConcurrency"))
	if conc < 1 || conc > 5 {
		conc = 1
	}
	def := PluginPrefs{
		DefaultVersionMode:      mode,
		CrossLibraryDedup:       cross,
		AutoAnalyzeOnScan:       c.Bool("autoAnalyzeOnScan"),
		DeleteConcurrency:       conc,
		ExcludedLibraries:       []string{},
		ScrapeExcludedLibraries: []string{},
		OrphanExcludedLibraries: []string{},
	}
	if a.store != nil {
		if saved, ok, err := a.store.LoadPrefs(); err == nil && ok {
			if saved.DefaultVersionMode == "single" || saved.DefaultVersionMode == "dual" {
				def.DefaultVersionMode = saved.DefaultVersionMode
			}
			def.CrossLibraryDedup = saved.CrossLibraryDedup
			def.AutoAnalyzeOnScan = saved.AutoAnalyzeOnScan
			if saved.DeleteConcurrency >= 1 && saved.DeleteConcurrency <= 5 {
				def.DeleteConcurrency = saved.DeleteConcurrency
			}
			if saved.ExcludedLibraries != nil {
				def.ExcludedLibraries = saved.ExcludedLibraries
			}
			if saved.ScrapeExcludedLibraries != nil {
				def.ScrapeExcludedLibraries = saved.ScrapeExcludedLibraries
			}
			if saved.OrphanExcludedLibraries != nil {
				def.OrphanExcludedLibraries = saved.OrphanExcludedLibraries
			}
		}
	}
	return def
}

func (a *application) deleteConcurrency() int {
	return a.effectivePrefs().DeleteConcurrency
}

func (a *application) crossLibraryDedup() bool {
	return a.effectivePrefs().CrossLibraryDedup
}

func (a *application) excludedLibrariesSet() map[string]bool {
	out := map[string]bool{}
	for _, name := range a.effectivePrefs().ExcludedLibraries {
		if n := strings.TrimSpace(name); n != "" {
			out[n] = true
		}
	}
	return out
}

func (a *application) scrapeExcludedLibrariesSet() map[string]bool {
	out := map[string]bool{}
	for _, name := range a.effectivePrefs().ScrapeExcludedLibraries {
		if n := strings.TrimSpace(name); n != "" {
			out[n] = true
		}
	}
	return out
}

func (a *application) orphanExcludedLibrariesSet() map[string]bool {
	out := map[string]bool{}
	for _, name := range a.effectivePrefs().OrphanExcludedLibraries {
		if n := strings.TrimSpace(name); n != "" {
			out[n] = true
		}
	}
	return out
}

func (a *application) novaClient() (*novaClient, error) {
	c := a.cfg()
	return newNovaClient(c.String("serverUrl"), c.String("serverApiKey"))
}

func (a *application) onInit(h *sdk.Host) error {
	st, err := openStore(h.DataDir())
	if err != nil {
		return err
	}
	a.store = st
	a.mu.Lock()
	a.config = h.Config()
	a.server = h.Server()
	a.version = h.Version()
	a.clk = newClock(h.TimeZone())
	a.mu.Unlock()

	if _, err := validateLoopbackServerURL(h.Config().String("serverUrl")); err != nil {
		h.Warn("宿主回环地址配置不符合安全策略，已忽略并等待管理员修正", "error", err.Error())
	}
	h.Info("NovaForge 已启动", "version", h.Version(), "timeZone", a.clk.zone.String())
	return nil
}

func (a *application) onConfigure(h *sdk.Host, cfg sdk.Config) error {
	if _, err := validateLoopbackServerURL(cfg.String("serverUrl")); err != nil {
		return err
	}
	mode := cfg.String("defaultVersionMode")
	if mode != "" && mode != "single" && mode != "dual" {
		return fmt.Errorf("defaultVersionMode 仅支持 single 或 dual")
	}
	conc := cfg.Int("deleteConcurrency")
	if conc < 1 || conc > 5 {
		return fmt.Errorf("deleteConcurrency 必须在 1 到 5 之间")
	}
	a.setConfig(cfg)
	h.Info("NovaForge 配置已更新")
	return nil
}

func (a *application) onShutdown(h *sdk.Host) {
	a.syncMgr.stop()
	if a.store != nil {
		_ = a.store.Close()
	}
	h.Info("NovaForge 已停止")
}

func main() {
	app := newApplication()
	sdk.Run(&sdk.Plugin{
		OnInit:      app.onInit,
		OnConfigure: app.onConfigure,
		OnEvent:     app.onEvent,
		OnShutdown:  app.onShutdown,
		Routes:      app.routes(),
		Tasks: map[string]sdk.TaskFunc{
			"SyncAndAnalyze": func(h *sdk.Host, t *sdk.Task) (string, error) {
				return app.runSyncTask(t.Context, h, t.Progress)
			},
		},
	})
}
