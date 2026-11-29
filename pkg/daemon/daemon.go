package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/el-j/run-zero/pkg/api"
	"github.com/el-j/run-zero/pkg/builder"
	"github.com/el-j/run-zero/pkg/config"
	"github.com/el-j/run-zero/pkg/driver"
	"github.com/el-j/run-zero/pkg/github"
	"github.com/el-j/run-zero/pkg/gitlab"
	"github.com/el-j/run-zero/pkg/provider"
	"github.com/el-j/run-zero/pkg/reaper"
	"github.com/el-j/run-zero/pkg/settings"
	"github.com/el-j/run-zero/pkg/state"
)

// Daemon coordinates the RunZero background engine, autoscaler loops, and HTTP control plane.
type Daemon struct {
	cfg           *config.Config
	state         *state.State
	server        *api.Server
	version       string
	priorityMgr   *github.PriorityManager
	poller        *github.Poller
	instanceStore *driver.InstanceStore
	driver        driver.RunnerDriver
	settingsMgr   *settings.Manager
	reaper        *reaper.Reaper
	scaler        *Scaler
	buildMgr      *builder.BuildManager
	inspector     *builder.ImageInspector
}

// startupReconcile builds missing/stale runner images in the background once the
// daemon is up (a package var so tests can observe it).
var startupReconcile = func(ctx context.Context, m *builder.BuildManager, ins *builder.ImageInspector, runnerArch string) {
	_, _ = m.ReconcileOnStartup(ctx, ins, runnerArch)
}

// NewDaemon initializes a new daemon instance.
func NewDaemon(cfg *config.Config, version string, distDir, staticDir string) *Daemon {
	st := state.NewState(cfg.MaxRunners, version, nil)
	pm := initPriorityManager(cfg)
	prio, paused := pm.GetState()
	st.SetRepoPriority(prio, paused)

	poller := initPoller(cfg, pm, st)
	instStore := driver.NewInstanceStore(filepath.Join(stateDir(), "instances.json"))
	runnerDriver := initDriver(cfg, instStore)
	ghClient := github.NewClient(cfg.AccessToken, "", nil)

	var srv *api.Server
	if cfg.DashboardEnabled {
		allowedHosts := []string{cfg.DashboardHost, "localhost", "127.0.0.1"}
		srv = api.NewServerWithDeps(cfg, st, distDir, staticDir, allowedHosts, dashboardHeartbeat, ghClient, runnerDriver, pm)
	}

	rec := github.NewReconciler(pm)
	reaperInst := initReaper(cfg, runnerDriver, ghClient)
	reaperInst.Logf = func(format string, args ...any) { st.AppendLog(fmt.Sprintf(format, args...)) }
	scaler := NewScaler(cfg, st, runnerDriver, ghClient, pm, rec, poller, reaperInst)
	// One build manager per process: builds started by the scaler, the startup
	// check or the dashboard all show up in the dashboard and never overlap.
	var buildMgr *builder.BuildManager
	var inspector *builder.ImageInspector
	if srv != nil {
		buildMgr, inspector = srv.BuildManager(), srv.ImageInspector()
	} else {
		buildMgr = builder.NewBuildManager(nil, nil, st.AppendLog, nil)
		inspector = builder.NewImageInspector(nil, nil)
	}
	scaler.SetImageBuilder(buildMgr)

	providerMgr := provider.NewManager()
	if cfg.ProvidersConfigFile != "" {
		if fileCfg, err := provider.LoadConfigFile(cfg.ProvidersConfigFile); err == nil {
			for _, p := range fileCfg.Providers {
				switch strings.ToLower(p.Type) {
				case "gitlab":
					glClient := gitlab.NewClient(p.Token, p.URL, nil)
					glAdapter := gitlab.NewProviderAdapter(p.ID, p.Name, glClient, p.Group, p.Projects)
					providerMgr.Register(glAdapter)
				case "github":
					ghProvClient := github.NewClient(p.Token, p.URL, nil)
					ghAdapter := github.NewProviderAdapter(ghProvClient, p.Owner, p.Org, poller.Repos())
					providerMgr.Register(ghAdapter)
				}
			}
		}
	}
	if _, exists := providerMgr.Get("github"); cfg.AccessToken != "" && !exists {
		ghAdapter := github.NewProviderAdapter(ghClient, cfg.Owner, cfg.Org, poller.Repos())
		providerMgr.Register(ghAdapter)
	}
	if _, exists := providerMgr.Get("gitlab"); cfg.GitLabToken != "" && !exists {
		glClient := gitlab.NewClient(cfg.GitLabToken, cfg.GitLabURL, nil)
		glProjects := splitList(cfg.GitLabProjects)
		glAdapter := gitlab.NewProviderAdapter("gitlab", "", glClient, cfg.GitLabGroup, glProjects)
		providerMgr.Register(glAdapter)
	}
	scaler.SetProviderManager(providerMgr)

	return &Daemon{
		cfg:           cfg,
		state:         st,
		server:        srv,
		version:       version,
		priorityMgr:   pm,
		poller:        poller,
		instanceStore: instStore,
		driver:        runnerDriver,
		settingsMgr:   initSettings(cfg),
		reaper:        reaperInst,
		scaler:        scaler,
		buildMgr:      buildMgr,
		inspector:     inspector,
	}
}

// dashboardHeartbeat is the SSE keep-alive interval; shutdownTimeout bounds the
// dashboard server's graceful shutdown.
const (
	dashboardHeartbeat = 5 * time.Second
	shutdownTimeout    = 3 * time.Second
)

// stateDir is where the daemon keeps runner metadata (RUNZERO_STATE_DIR).
func stateDir() string {
	if dir := os.Getenv("RUNZERO_STATE_DIR"); dir != "" {
		return dir
	}
	return ".runzero-state"
}

// Config returns the active daemon configuration.
func (d *Daemon) Config() *config.Config { return d.cfg }

// State returns the live daemon runtime state.
func (d *Daemon) State() *state.State { return d.state }

// Server returns the control plane HTTP server, if enabled.
func (d *Daemon) Server() *api.Server { return d.server }

// PriorityManager returns the priority manager instance.
func (d *Daemon) PriorityManager() *github.PriorityManager { return d.priorityMgr }

// Poller returns the GitHub actions poller instance.
func (d *Daemon) Poller() *github.Poller { return d.poller }

// InstanceStore returns the instance metadata store.
func (d *Daemon) InstanceStore() *driver.InstanceStore { return d.instanceStore }

// Driver returns the runner driver router.
func (d *Daemon) Driver() driver.RunnerDriver { return d.driver }

// SettingsManager returns the dynamic settings manager.
func (d *Daemon) SettingsManager() *settings.Manager { return d.settingsMgr }

// Reaper returns the runner reaper instance.
func (d *Daemon) Reaper() *reaper.Reaper { return d.reaper }

// Scaler returns the background autoscaler engine.
func (d *Daemon) Scaler() *Scaler { return d.scaler }

// Start boots the control plane server and daemon components.
func (d *Daemon) Start() error {
	d.state.AppendLog(fmt.Sprintf("[Go Engine] 🚀 RunZero daemon v%s starting...", d.version))
	if d.server != nil {
		if err := d.server.Start(); err != nil {
			return fmt.Errorf("failed to start control plane: %w", err)
		}
		d.state.AppendLog(fmt.Sprintf("[Go Engine] 📊 Real-Time Web UI running at http://%s", d.server.Addr()))
	}
	return nil
}

// Run executes the daemon blocking until ctx is cancelled, then initiates graceful shutdown.
func (d *Daemon) Run(ctx context.Context) error {
	if err := d.Start(); err != nil {
		return err
	}
	if d.buildMgr != nil && d.inspector != nil {
		go startupReconcile(ctx, d.buildMgr, d.inspector, d.cfg.RunnerArch)
	}
	if d.scaler != nil {
		go d.scaler.Start(ctx)
	} else if d.poller != nil {
		go d.poller.Start(ctx)
	}
	<-ctx.Done()
	return d.Stop()
}

// Stop gracefully terminates the daemon and its control plane server.
func (d *Daemon) Stop() error {
	d.state.AppendLog("[Go Engine] 🛑 Stopping RunZero daemon...")
	d.state.SetAutoscalerStatus("stopped")

	if d.cfg.CleanupOnShutdown && d.driver != nil {
		_ = d.driver.CleanupAll(context.Background())
	}
	if d.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := d.server.Shutdown(ctx); err != nil {
			return err
		}
	}
	d.state.AppendLog("[Go Engine] Daemon stopped cleanly.")
	return nil
}
