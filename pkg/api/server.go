package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/el-j/run-zero/pkg/builder"
	"github.com/el-j/run-zero/pkg/config"
	"github.com/el-j/run-zero/pkg/driver"
	"github.com/el-j/run-zero/pkg/github"
	"github.com/el-j/run-zero/pkg/state"
)

// Server implements the HTTP and SSE control plane daemon.
type Server struct {
	httpServer *http.Server
	listener   net.Listener
	cfg        *config.Config
	state      *state.State
	routes     []string
	buildMgr   *builder.BuildManager
	inspector  *builder.ImageInspector
}

// BuildManager returns the image build manager behind the dashboard's build
// endpoints, so the daemon can share it with the scaler and startup check.
func (s *Server) BuildManager() *builder.BuildManager { return s.buildMgr }

// ImageInspector returns the inspector behind /api/images.
func (s *Server) ImageInspector() *builder.ImageInspector { return s.inspector }

// routeMux is an http.ServeMux that remembers every registered pattern.
type routeMux struct {
	*http.ServeMux
	patterns []string
}

func newRouteMux() *routeMux { return &routeMux{ServeMux: http.NewServeMux()} }

// HandleFunc registers handler for pattern and records the pattern.
func (m *routeMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, handler)
}

// Routes returns every URL pattern registered on the server's mux.
func (s *Server) Routes() []string {
	return append([]string(nil), s.routes...)
}

// NewServer configures an HTTP control plane matching the TypeSpec specification.
func NewServer(
	cfg *config.Config,
	st *state.State,
	distDir string,
	staticDir string,
	allowedHosts []string,
	heartbeatInterval time.Duration,
) *Server {
	return NewServerWithDeps(cfg, st, distDir, staticDir, allowedHosts, heartbeatInterval, nil, nil)
}

// NewServerWithDeps configures the HTTP control plane with active driver and GitHub client.
func NewServerWithDeps(
	cfg *config.Config,
	st *state.State,
	distDir string,
	staticDir string,
	allowedHosts []string,
	heartbeatInterval time.Duration,
	ghClient *github.Client,
	runnerDriver driver.RunnerDriver,
	pm ...*github.PriorityManager,
) *Server {
	mux := newRouteMux()

	// Fleet & logs
	mux.HandleFunc("/api/status", handleStatusAndFleet(st))
	mux.HandleFunc("/api/fleet", handleStatusAndFleet(st))
	mux.HandleFunc("/api/logs", handleLogs(st))
	mux.HandleFunc("/api/runner-log", handleRunnerLog(st))

	// Settings & Cache
	mux.HandleFunc("/api/settings", handleSettings(cfg, st))
	mux.HandleFunc("/api/cache", handleCache(cfg, st))
	mux.HandleFunc("/api/cache/purge", handleCachePurge(cfg, st))
	mux.HandleFunc("/api/actions/clean-cache", handleCleanCacheLegacy(st))

	// Actions
	var prioMgr *github.PriorityManager
	if len(pm) > 0 {
		prioMgr = pm[0]
	}
	mux.HandleFunc("/api/actions/repo-priority", handleRepoPriority(st, prioMgr))
	mux.HandleFunc("/api/actions/workflow", handleWorkflowAction(st, ghClient))
	mux.HandleFunc("/api/actions/runner", handleRunnerActionWithDeps(st, cfg, ghClient, runnerDriver, prioMgr))
	mux.HandleFunc("/api/actions/prune", handlePrune(st, runnerDriver))

	// Real-time SSE
	sseHandler := handleSSEStream(st, heartbeatInterval)
	mux.HandleFunc("/api/events", sseHandler)
	mux.HandleFunc("/api/stream", sseHandler)

	// Infrastructure Images & Golden Builder
	logHook := func(line string) {
		st.AppendLog(line)
	}
	progressHook := func(p builder.ImageBuildProgress) {
		st.Broker().Broadcast(state.Event{
			Type: "build_progress",
			Data: p,
		})
	}
	buildMgr := builder.NewBuildManager(nil, nil, logHook, progressHook)
	inspector := builder.NewImageInspector(nil, nil)

	mux.HandleFunc("/api/images", handleGetImages(inspector, buildMgr))
	mux.HandleFunc("/api/actions/build-image", handleTriggerBuild(buildMgr))
	mux.HandleFunc("/api/actions/build-image/cancel", handleCancelBuild(buildMgr))
	mux.HandleFunc("/api/images/build/", handleGetBuildProgress(buildMgr))

	// Static UI assets
	mux.HandleFunc("/", handleStatic(distDir, staticDir))

	handler := CORSOptions(CheckHostHeader(allowedHosts)(mux))

	addr := fmt.Sprintf("%s:%d", cfg.DashboardHost, cfg.DashboardPort)
	srv := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	return &Server{
		httpServer: srv,
		cfg:        cfg,
		state:      st,
		routes:     mux.patterns,
		buildMgr:   buildMgr,
		inspector:  inspector,
	}
}

// Start begins listening and serving HTTP traffic.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return err
	}
	s.listener = ln
	go func() {
		_ = s.httpServer.Serve(ln)
	}()
	return nil
}

// Addr returns the actual bound network address.
func (s *Server) Addr() string {
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.httpServer.Addr
}

// Shutdown gracefully terminates HTTP connections within ctx deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
