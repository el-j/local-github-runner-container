package builder

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newContextDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Dockerfile"), "FROM ubuntu:24.04\n")
	writeFile(t, filepath.Join(dir, "start.sh"), "#!/bin/sh\necho hi\n")
	return dir
}

func mustHash(t *testing.T, dir string) string {
	t.Helper()
	h, err := ContextHash(dir)
	if err != nil {
		t.Fatalf("ContextHash: %v", err)
	}
	return h
}

func TestContextHash_StableAndSensitive(t *testing.T) {
	dir := newContextDir(t)
	h1 := mustHash(t, dir)
	if len(h1) != 12 {
		t.Fatalf("expected 12-char hash, got %q", h1)
	}
	if h2 := mustHash(t, dir); h2 != h1 {
		t.Errorf("hash not stable: %s vs %s", h1, h2)
	}

	writeFile(t, filepath.Join(dir, ".git", "x"), "ignored")
	if h := mustHash(t, dir); h != h1 {
		t.Errorf("dot-directory content changed the hash")
	}

	writeFile(t, filepath.Join(dir, "start.sh"), "#!/bin/sh\necho changed\n")
	edited := mustHash(t, dir)
	if edited == h1 {
		t.Error("editing start.sh did not change the hash")
	}

	if err := os.Rename(filepath.Join(dir, "start.sh"), filepath.Join(dir, "boot.sh")); err != nil {
		t.Fatal(err)
	}
	if h := mustHash(t, dir); h == edited {
		t.Error("renaming a file did not change the hash")
	}
}

func TestContextHash_MissingDir(t *testing.T) {
	if _, err := ContextHash(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("expected error for missing dir")
	}
}

// labelExec reports arm64 as present and answers `docker image inspect` with label.
func labelExec(label string, inspected *int) *mockExecutor {
	return &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "docker" && len(args) > 0 && args[0] == "images" {
			return []byte("local-github-runner:arm64|img1|1GB|2026-10-10\n"), nil
		}
		if name == "docker" && len(args) > 1 && args[0] == "image" && args[1] == "inspect" {
			*inspected++
			return []byte(label + "\n"), nil
		}
		return nil, nil
	}}
}

func inspectArm64(t *testing.T, dir, label string) (InfrastructureImageStatus, int) {
	t.Helper()
	var inspected int
	mock := labelExec(label, &inspected)
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	ins := NewImageInspector(gb, mock)
	ins.dockerDir = dir
	return ins.inspectContainers(context.Background())[0], inspected
}

func TestInspectContainers_LabelMismatch_Stale(t *testing.T) {
	img, _ := inspectArm64(t, newContextDir(t), "oldhash")
	if img.Status != string(StatusStale) || !img.IsStale {
		t.Errorf("expected stale, got %+v", img)
	}
}

func TestInspectContainers_LabelMatch_Ready(t *testing.T) {
	dir := newContextDir(t)
	img, _ := inspectArm64(t, dir, mustHash(t, dir))
	if img.Status != string(StatusReady) || img.IsStale {
		t.Errorf("expected ready, got %+v", img)
	}
}

func TestInspectContainers_NoLabel_Stale(t *testing.T) {
	img, _ := inspectArm64(t, newContextDir(t), "")
	if img.Status != string(StatusStale) || !img.IsStale {
		t.Errorf("expected stale for unlabelled image, got %+v", img)
	}
}

func TestInspectContainers_NoContextDir_NotStale(t *testing.T) {
	img, inspected := inspectArm64(t, filepath.Join(t.TempDir(), "absent"), "oldhash")
	if img.Status != string(StatusReady) || img.IsStale {
		t.Errorf("expected ready when context hash unknown, got %+v", img)
	}
	if inspected != 0 {
		t.Errorf("expected no docker image inspect call, got %d", inspected)
	}
}

func TestBuildContainerImage_AddsLabel(t *testing.T) {
	args := containerBuildArgs("amd64", "/ctx", "abc123def456")
	want := []string{"build", "--platform", "linux/amd64", "-t", "local-github-runner:amd64",
		"--label", "runzero.context-hash=abc123def456", "/ctx"}
	if !slices.Equal(args, want) {
		t.Errorf("got %v, want %v", args, want)
	}
	if noHash := containerBuildArgs("arm64", "/ctx", ""); slices.Contains(noHash, "--label") {
		t.Errorf("expected no label without hash, got %v", noHash)
	}
}
