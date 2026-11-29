package github

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/el-j/run-zero/pkg/state"
)

func TestPriorityManager_Lifecycle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "runzero-prio-*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	filePath := filepath.Join(tmpDir, "sub", "repo_priority.json")
	pm, err := NewPriorityManager(filePath, []string{"repo-a", "repo-b"}, []string{"repo-paused"})
	if err != nil {
		t.Fatalf("failed creating priority manager: %v", err)
	}

	if !pm.IsPaused("repo-paused") {
		t.Errorf("expected repo-paused to be paused")
	}
	if pm.IsPaused("repo-a") {
		t.Errorf("expected repo-a to not be paused")
	}

	repos := []string{"repo-z", "repo-b", "repo-x", "repo-a"}
	sorted := pm.SortRepos(repos)
	if sorted[0] != "repo-a" || sorted[1] != "repo-b" {
		t.Fatalf("unexpected sorted repos: %v", sorted)
	}

	// Persist
	if err := pm.Save(); err != nil {
		t.Fatalf("failed saving priority: %v", err)
	}

	// Reload from new instance
	pm2, err := NewPriorityManager(filePath, nil, nil)
	if err != nil {
		t.Fatalf("failed loading manager: %v", err)
	}
	prio, paused := pm2.GetState()
	if len(prio) != 2 || prio[0] != "repo-a" || prio[1] != "repo-b" {
		t.Fatalf("unexpected loaded priority: %v", prio)
	}
	if len(paused) != 1 || paused[0] != "repo-paused" {
		t.Fatalf("unexpected loaded paused: %v", paused)
	}

	// Update
	if err := pm2.Update([]string{"repo-c"}, []string{"repo-d"}); err != nil {
		t.Fatalf("failed updating manager: %v", err)
	}
	if !pm2.IsPaused("repo-d") {
		t.Errorf("expected repo-d to be paused after update")
	}
}

func TestPriorityManager_EmptyFileAndMalformed(t *testing.T) {
	pm, _ := NewPriorityManager("", []string{"repo-1"}, nil)
	if err := pm.Save(); err != nil {
		t.Fatalf("save on empty path should succeed with nil: %v", err)
	}
	if err := pm.Load(); err != nil {
		t.Fatalf("load on empty path should succeed with nil: %v", err)
	}

	tmpFile, _ := os.CreateTemp("", "bad-prio-*.json")
	defer func() { _ = os.Remove(tmpFile.Name()) }()
	_, _ = tmpFile.WriteString("not json")
	_ = tmpFile.Close()

	pmBad, _ := NewPriorityManager(tmpFile.Name(), nil, nil)
	if err := pmBad.Load(); err == nil {
		t.Fatal("expected error on malformed JSON")
	}
}

func TestPriorityOrderingAmongPrioritizedRepositories(t *testing.T) {
	pm, _ := NewPriorityManager("", []string{"First-Repo", "second-repo"}, []string{"Paused-Repo"})
	jobs := NewReconciler(pm).Reconcile([]state.QueuedJob{{ID: 1, Repo: "second-repo"}, {ID: 2, Repo: "first-repo"}}, 0, 2)
	if len(jobs) != 2 || jobs[0].Repo != "first-repo" || jobs[1].Repo != "second-repo" {
		t.Fatalf("order=%+v", jobs)
	}

	// Verify case-insensitive SortRepos and IsPaused
	repos := []string{"untracked", "SECOND-REPO", "first-repo"}
	sorted := pm.SortRepos(repos)
	if sorted[0] != "first-repo" || sorted[1] != "SECOND-REPO" || sorted[2] != "untracked" {
		t.Fatalf("unexpected case-insensitive sort: %v", sorted)
	}
	if !pm.IsPaused("paused-repo") || !pm.IsPaused("PAUSED-REPO") {
		t.Fatalf("expected case-insensitive pause detection")
	}
}

func TestPriorityManager_Boost(t *testing.T) {
	pm, _ := NewPriorityManager("", []string{"repo-a", "repo-b"}, []string{"repo-b"})
	if err := pm.Boost(""); err != nil {
		t.Fatal(err)
	}
	if err := pm.Boost("repo-b"); err != nil {
		t.Fatal(err)
	}
	prio, _ := pm.GetState()
	if prio[0] != "repo-b" || prio[1] != "repo-a" {
		t.Fatalf("unexpected order after boost: %v", prio)
	}
	if pm.IsPaused("repo-b") {
		t.Fatalf("expected boosted repo to be unpaused")
	}
}
