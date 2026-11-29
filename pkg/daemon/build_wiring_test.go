package daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/el-j/run-zero/pkg/builder"
	"github.com/el-j/run-zero/pkg/config"
)

func TestNewDaemon_SharesBuildManager(t *testing.T) {
	cfg, _ := config.LoadConfig(config.MapEnv{"DASHBOARD_PORT": "0", "DASHBOARD_HOST": "127.0.0.1"})
	d := NewDaemon(cfg, "v1", "", "")
	if d.buildMgr == nil || d.inspector == nil {
		t.Fatal("daemon must own a build manager and inspector")
	}
	if d.Server().BuildManager() != d.buildMgr {
		t.Error("API server must use the daemon's build manager")
	}
	if d.Server().ImageInspector() != d.inspector {
		t.Error("API server must use the daemon's image inspector")
	}
	if got, ok := d.scaler.imageBuilder.(*builder.BuildManager); !ok || got != d.buildMgr {
		t.Errorf("scaler must use the shared build manager, got %T", d.scaler.imageBuilder)
	}
}

func TestNewDaemon_NoDashboardStillHasBuildManager(t *testing.T) {
	cfg, _ := config.LoadConfig(config.MapEnv{"DASHBOARD_ENABLED": "false"})
	d := NewDaemon(cfg, "v1", "", "")
	if d.Server() != nil {
		t.Fatal("expected no server")
	}
	if d.buildMgr == nil || d.inspector == nil {
		t.Fatal("expected own build manager and inspector")
	}
	if got, ok := d.scaler.imageBuilder.(*builder.BuildManager); !ok || got != d.buildMgr {
		t.Error("scaler must use the daemon's build manager")
	}
}

func TestDaemonRun_TriggersStartupReconcile(t *testing.T) {
	cfg, _ := config.LoadConfig(config.MapEnv{"DASHBOARD_PORT": "0", "DASHBOARD_HOST": "127.0.0.1", "RUNNER_ARCH": "amd64"})
	d := NewDaemon(cfg, "v1", "", "")
	d.driver = &mockDriver{}

	var mu sync.Mutex
	var calls []string
	old := startupReconcile
	startupReconcile = func(ctx context.Context, m *builder.BuildManager, ins *builder.ImageInspector, arch string) {
		mu.Lock()
		defer mu.Unlock()
		if m != d.buildMgr || ins != d.inspector {
			t.Error("reconcile got foreign manager/inspector")
		}
		calls = append(calls, arch)
	}
	t.Cleanup(func() { startupReconcile = old })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- d.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0] != "amd64" {
		t.Errorf("expected one reconcile with arch amd64, got %v", calls)
	}
}
