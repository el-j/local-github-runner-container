package driver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/el-j/run-zero/pkg/scheduling"
	"github.com/el-j/run-zero/pkg/state"
)

type mockExecutor struct {
	runFunc      func(ctx context.Context, name string, args ...string) ([]byte, error)
	lookPathFunc func(file string) (string, error)
	calls        [][]string
}

func (m *mockExecutor) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	m.calls = append(m.calls, call)
	if m.runFunc != nil {
		return m.runFunc(ctx, name, args...)
	}
	return nil, nil
}

func (m *mockExecutor) LookPath(file string) (string, error) {
	if m.lookPathFunc != nil {
		return m.lookPathFunc(file)
	}
	return "/usr/local/bin/" + file, nil
}

func TestNewTartDriver_Defaults(t *testing.T) {
	d := NewTartDriver(nil, nil, "")
	if d.Backend() != "tart" {
		t.Fatalf("expected backend tart, got %s", d.Backend())
	}
	if d.baseImage != "runzero-macos-base" {
		t.Fatalf("expected baseImage runzero-macos-base, got %s", d.baseImage)
	}
	if _, ok := d.executor.(*OSExecutor); !ok {
		t.Fatalf("expected default OSExecutor")
	}
}

func TestTartDriver_Supports(t *testing.T) {
	d := NewTartDriver(nil, nil, "")
	d.hostArch = "arm64"

	if !d.Supports("macos", "arm64") {
		t.Fatal("expected support for macos arm64")
	}
	if !d.Supports("", "") {
		t.Fatal("expected support for empty platform and arch")
	}
	if !d.Supports("macos", "both") {
		t.Fatal("expected support for macos both")
	}
	if d.Supports("linux", "arm64") {
		t.Fatal("must not support linux")
	}
	if d.Supports("macos", "amd64") {
		t.Fatal("must not support amd64")
	}
	plats := d.SupportedPlatforms()
	if len(plats) != 1 || plats[0] != scheduling.PlatformMacOS {
		t.Fatalf("unexpected platforms: %v", plats)
	}

	// Non-arm64 host
	dNonArm := NewTartDriver(nil, nil, "")
	dNonArm.hostArch = "amd64"
	if dNonArm.Supports("macos", "arm64") {
		t.Fatal("non-arm64 host must not support tart")
	}
	if dNonArm.SupportedPlatforms() != nil {
		t.Fatal("expected nil platforms on non-arm64")
	}
}

func TestTartDriver_SpawnRunner_Validation(t *testing.T) {
	ctx := context.Background()
	d := NewTartDriver(&mockExecutor{}, nil, "")
	d.hostArch = "amd64"

	// Host arch failure
	_, err := d.SpawnRunner(ctx, RunnerSpec{Platform: "macos"})
	if err == nil || !strings.Contains(err.Error(), "requires Apple Silicon") {
		t.Fatalf("expected Apple Silicon error, got %v", err)
	}

	d.hostArch = "arm64"
	// Platform mismatch
	_, err = d.SpawnRunner(ctx, RunnerSpec{Platform: "linux"})
	if err == nil || !strings.Contains(err.Error(), "only runs macOS guests") {
		t.Fatalf("expected macos guests error, got %v", err)
	}

	// Arch mismatch
	_, err = d.SpawnRunner(ctx, RunnerSpec{Platform: "macos", Arch: "amd64"})
	if err == nil || !strings.Contains(err.Error(), "only runs arm64 macOS guests") {
		t.Fatalf("expected arm64 error, got %v", err)
	}
}

func TestTartDriver_SpawnRunner_Lifecycle(t *testing.T) {
	mock := &mockExecutor{}
	store := NewInstanceStore("")
	d := NewTartDriver(mock, store, "custom-base")
	d.hostArch = "arm64"

	ctx := context.Background()
	spec := RunnerSpec{
		ID:        "job123",
		Name:      "runzero-macos-job123",
		Repo:      "owner/repo",
		Token:     "tok456",
		ImageName: "override-base",
		CPUs:      8,
		MemoryMB:  16384,
		Mounts:    map[string]string{"/host/cache": "/Users/admin/cache"},
		Env:       map[string]string{"FOO": "bar", "INVALID-VAR": "skip"},
	}

	info, err := d.SpawnRunner(ctx, spec)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.Backend != KindTart || info.Platform != "macos" || info.TargetArch != "arm64" {
		t.Fatalf("unexpected info: %+v", info)
	}

	// Check that it was registered in store
	if len(store.List()) != 1 {
		t.Fatalf("expected 1 runner in store")
	}

	// Verify executor calls:
	// 1: tart clone override-base runzero-macos-job123
	// 2: tart set runzero-macos-job123 --cpu 8 --memory 16384
	// 3: sh -c nohup tart run --dir=Users-admin-cache:/host/cache --no-graphics runzero-macos-job123 >/dev/null 2>&1 &
	// 4: tart exec runzero-macos-job123 bash -c ...
	if len(mock.calls) != 4 {
		t.Fatalf("expected 4 calls, got %d", len(mock.calls))
	}
	if mock.calls[0][0] != "tart" || mock.calls[0][1] != "clone" || mock.calls[0][2] != "override-base" {
		t.Fatalf("unexpected clone call: %v", mock.calls[0])
	}
	if mock.calls[1][0] != "tart" || mock.calls[1][1] != "set" || mock.calls[1][4] != "8" || mock.calls[1][6] != "16384" {
		t.Fatalf("unexpected set call: %v", mock.calls[1])
	}

	// Test with default sizes and auto-naming without store
	mock2 := &mockExecutor{}
	d2 := NewTartDriver(mock2, nil, "")
	d2.hostArch = "arm64"
	info2, err := d2.SpawnRunner(ctx, RunnerSpec{ID: "xyz"})
	if err != nil || info2 == nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mock2.calls[1][4] != "4" || mock2.calls[1][6] != "8192" {
		t.Fatalf("expected default cpu 4 and memory 8192, got %v", mock2.calls[1])
	}
}

func TestTartDriver_SpawnRunner_Errors(t *testing.T) {
	ctx := context.Background()

	// Clone error
	mockCloneErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "clone" {
				return []byte("base not found"), fmt.Errorf("clone failed")
			}
			return nil, nil
		},
	}
	dClone := NewTartDriver(mockCloneErr, nil, "")
	dClone.hostArch = "arm64"
	if _, err := dClone.SpawnRunner(ctx, RunnerSpec{ID: "err1"}); err == nil || !strings.Contains(err.Error(), "tart clone failed") {
		t.Fatalf("expected clone error, got %v", err)
	}

	// Set error (triggers delete)
	mockSetErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "set" {
				return []byte("invalid cpu"), fmt.Errorf("set failed")
			}
			return nil, nil
		},
	}
	dSet := NewTartDriver(mockSetErr, nil, "")
	dSet.hostArch = "arm64"
	if _, err := dSet.SpawnRunner(ctx, RunnerSpec{ID: "err2"}); err == nil || !strings.Contains(err.Error(), "tart set failed") {
		t.Fatalf("expected set error, got %v", err)
	}

	// Run error (triggers delete)
	mockRunErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "sh" {
				return []byte("cannot spawn"), fmt.Errorf("run failed")
			}
			return nil, nil
		},
	}
	dRun := NewTartDriver(mockRunErr, nil, "")
	dRun.hostArch = "arm64"
	if _, err := dRun.SpawnRunner(ctx, RunnerSpec{ID: "err3"}); err == nil || !strings.Contains(err.Error(), "tart run failed") {
		t.Fatalf("expected run error, got %v", err)
	}

	// Exec error (triggers stop and delete)
	mockExecErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "exec" {
				return []byte("agent not responding"), fmt.Errorf("exec failed")
			}
			return nil, nil
		},
	}
	dExec := NewTartDriver(mockExecErr, nil, "")
	dExec.hostArch = "arm64"
	if _, err := dExec.SpawnRunner(ctx, RunnerSpec{ID: "err4"}); err == nil || !strings.Contains(err.Error(), "runner bootstrap failed in Tart VM") {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestTartDriver_ListRunners(t *testing.T) {
	ctx := context.Background()

	// Error running tart list
	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("cmd failed"), fmt.Errorf("list fail")
		},
	}
	dErr := NewTartDriver(mockErr, nil, "")
	if _, err := dErr.ListRunners(ctx); err == nil || !strings.Contains(err.Error(), "tart list failed") {
		t.Fatalf("expected list failed error, got %v", err)
	}

	// Malformed JSON
	mockBadJSON := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("{not-json"), nil
		},
	}
	dBadJSON := NewTartDriver(mockBadJSON, nil, "")
	if _, err := dBadJSON.ListRunners(ctx); err == nil || !strings.Contains(err.Error(), "failed parsing tart list") {
		t.Fatalf("expected json error, got %v", err)
	}

	// Valid listing
	jsonOutput := `[
		{"Name": "runzero-vm-1", "Running": true, "State": "running"},
		{"Name": "runzero-vm-2", "Running": false, "State": "stopped"},
		{"Name": "ignored-vm", "Running": true, "State": "running"}
	]`
	store := NewInstanceStore("")
	store.Register(state.RunnerInfo{Name: "runzero-vm-1", TargetRepo: "owner/repo1"})

	mockOK := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(jsonOutput), nil
		},
	}
	dOK := NewTartDriver(mockOK, store, "")
	runners, err := dOK.ListRunners(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(runners) != 2 {
		t.Fatalf("expected 2 runners, got %d", len(runners))
	}
	if runners[0].Name != "runzero-vm-1" || runners[0].Status != "running" || runners[0].TargetRepo != "owner/repo1" {
		t.Fatalf("unexpected runner 0: %+v", runners[0])
	}
	if runners[1].Name != "runzero-vm-2" || runners[1].Status != "stopped" {
		t.Fatalf("unexpected runner 1: %+v", runners[1])
	}
}

func TestTartDriver_StopRunner(t *testing.T) {
	ctx := context.Background()
	store := NewInstanceStore("")
	store.Register(state.RunnerInfo{ID: "m1", Name: "runzero-m1"})

	mock := &mockExecutor{}
	d := NewTartDriver(mock, store, "")
	if err := d.StopRunner(ctx, "m1"); err != nil {
		t.Fatalf("unexpected stop error: %v", err)
	}
	if len(store.List()) != 0 {
		t.Fatal("expected runner unregistered from store")
	}
	// Check delete error
	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "delete" {
				return []byte("permission denied"), fmt.Errorf("del fail")
			}
			return nil, nil
		},
	}
	dErr := NewTartDriver(mockErr, nil, "")
	if err := dErr.StopRunner(ctx, "m1"); err == nil || !strings.Contains(err.Error(), "tart delete failed") {
		t.Fatalf("expected delete failed error, got %v", err)
	}
}

func TestTartDriver_RunnerLogs(t *testing.T) {
	ctx := context.Background()
	mock := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 2 && args[2] == "tail" {
				return []byte("log tail content"), nil
			}
			return nil, fmt.Errorf("exec error")
		},
	}
	d := NewTartDriver(mock, nil, "")
	logs, err := d.RunnerLogs(ctx, "vm1", 100)
	if err != nil || logs != "log tail content" {
		t.Fatalf("unexpected logs: %q, err: %v", logs, err)
	}

	// Default tail
	logsDef, err := d.RunnerLogs(ctx, "vm1", 0)
	if err != nil || logsDef != "log tail content" {
		t.Fatalf("unexpected default logs: %q, err: %v", logsDef, err)
	}

	// Error case
	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, fmt.Errorf("vm dead")
		},
	}
	dErr := NewTartDriver(mockErr, nil, "")
	if _, err := dErr.RunnerLogs(ctx, "vm1", 50); err == nil {
		t.Fatal("expected logs error")
	}
}

func TestTartDriver_CleanupAll(t *testing.T) {
	ctx := context.Background()
	mock := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "list" {
				return []byte(`[{"Name": "runzero-t1", "Running": true}]`), nil
			}
			return nil, nil
		},
	}
	d := NewTartDriver(mock, nil, "")
	if err := d.CleanupAll(ctx); err != nil {
		t.Fatalf("unexpected cleanup error: %v", err)
	}
}

func TestSanitizeMountName(t *testing.T) {
	if got := sanitizeMountName(""); got != "data" {
		t.Errorf("expected data, got %s", got)
	}
	if got := sanitizeMountName("/"); got != "data" {
		t.Errorf("expected data for root slash, got %s", got)
	}
	if got := sanitizeMountName("/Users/admin/cache"); got != "Users-admin-cache" {
		t.Errorf("expected Users-admin-cache, got %s", got)
	}
}
