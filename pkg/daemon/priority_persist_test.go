package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/el-j/run-zero/pkg/config"
)

// #137: the autoscaler container's working dir is not persistent, so the repo
// priority must live in RUNZERO_STATE_DIR (a named volume in docker-compose).
func TestInitPriorityManager_PersistsInStateDir(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("RUNZERO_STATE_DIR", stateDir)
	t.Chdir(t.TempDir())
	cfg, _ := config.LoadConfig(config.MapEnv{})

	pm := initPriorityManager(cfg)
	if err := pm.Update([]string{"o/b", "o/a"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "repo_priority.json")); err != nil {
		t.Fatalf("priority not saved in RUNZERO_STATE_DIR: %v", err)
	}

	// A restart (new manager on the same state dir) keeps the order.
	prio, _ := initPriorityManager(cfg).GetState()
	if !slices.Equal(prio, []string{"o/b", "o/a"}) {
		t.Errorf("order after restart %v", prio)
	}
}

// Existing installs saved repo_priority.json in the working directory; keep
// their order on the first start with the new location.
func TestInitPriorityManager_MigratesLegacyFile(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("RUNZERO_STATE_DIR", stateDir)
	cwd := t.TempDir()
	t.Chdir(cwd)
	legacy := `{"priority":["o/z","o/y"],"paused":["o/y"]}`
	if err := os.WriteFile(filepath.Join(cwd, "repo_priority.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.LoadConfig(config.MapEnv{})

	prio, paused := initPriorityManager(cfg).GetState()
	if !slices.Equal(prio, []string{"o/z", "o/y"}) || !slices.Equal(paused, []string{"o/y"}) {
		t.Errorf("legacy order not migrated: %v paused %v", prio, paused)
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "repo_priority.json"))
	if err != nil || string(data) != legacy {
		t.Errorf("legacy file not copied into the state dir: %q, %v", data, err)
	}
}
