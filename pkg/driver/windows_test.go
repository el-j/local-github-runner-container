package driver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/el-j/run-zero/pkg/state"
)

func TestNewWindowsDriver_Defaults(t *testing.T) {
	d := NewWindowsDriver(nil, nil, "", "")
	if d.Backend() != HypervisorUTM {
		t.Fatalf("expected backend %s, got %s", HypervisorUTM, d.Backend())
	}
	if d.baseImage != "runzero-windows-base" {
		t.Fatalf("expected baseImage runzero-windows-base, got %s", d.baseImage)
	}
	if _, ok := d.executor.(*OSExecutor); !ok {
		t.Fatalf("expected default OSExecutor")
	}

	dEmptyBackend := &WindowsDriver{}
	if dEmptyBackend.Backend() != "windows-vm" {
		t.Fatalf("expected windows-vm, got %s", dEmptyBackend.Backend())
	}
}

func TestDetectWindowsHypervisor(t *testing.T) {
	if got := detectWindowsHypervisor(nil); got != HypervisorUTM {
		t.Fatalf("expected utmctl for nil executor, got %s", got)
	}

	mockPrl := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "prlctl" {
				return "/usr/local/bin/prlctl", nil
			}
			return "", fmt.Errorf("not found")
		},
	}
	if got := detectWindowsHypervisor(mockPrl); got != HypervisorParallels {
		t.Fatalf("expected prlctl, got %s", got)
	}

	mockUTM := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "utmctl" {
				return "/usr/local/bin/utmctl", nil
			}
			return "", fmt.Errorf("not found")
		},
	}
	if got := detectWindowsHypervisor(mockUTM); got != HypervisorUTM {
		t.Fatalf("expected utmctl, got %s", got)
	}

	mockNone := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			return "", fmt.Errorf("not found")
		},
	}
	if got := detectWindowsHypervisor(mockNone); got != HypervisorUTM {
		t.Fatalf("expected utmctl fallback, got %s", got)
	}
}

func TestWindowsDriver_Supports(t *testing.T) {
	d := NewWindowsDriver(nil, nil, "", "")
	if !d.Supports("windows", "arm64") || !d.Supports("windows", "x64") || !d.Supports("windows", "amd64") || !d.Supports("", "both") {
		t.Fatal("expected support for windows arm64 and x64/amd64")
	}
	if d.Supports("linux", "arm64") {
		t.Fatal("must not support linux")
	}
	if d.Supports("windows", "mips") {
		t.Fatal("must not support unsupported arch")
	}
	p := d.SupportedPlatforms()
	if len(p) != 1 || p[0] != "windows" {
		t.Fatalf("unexpected platforms: %v", p)
	}
}

func TestWindowsDriver_SpawnRunner_Validation(t *testing.T) {
	ctx := context.Background()
	d := NewWindowsDriver(&mockExecutor{}, nil, "", "")

	// Platform error
	if _, err := d.SpawnRunner(ctx, RunnerSpec{Platform: "linux"}); err == nil || !strings.Contains(err.Error(), "only runs Windows guests") {
		t.Fatalf("expected windows guests error, got %v", err)
	}

	// Arch error
	if _, err := d.SpawnRunner(ctx, RunnerSpec{Platform: "windows", Arch: "mips"}); err == nil || !strings.Contains(err.Error(), "only supports arm64 and amd64/x64") {
		t.Fatalf("expected arch error, got %v", err)
	}
}

func TestWindowsDriver_SpawnRunner_Lifecycle(t *testing.T) {
	ctx := context.Background()

	// 1. Parallels (prlctl) lifecycle
	mockPrl := &mockExecutor{}
	storePrl := NewInstanceStore("")
	dPrl := NewWindowsDriver(mockPrl, storePrl, "win-base", HypervisorParallels)

	specPrl := RunnerSpec{
		ID:        "job-win-1",
		Name:      "runzero-win-job1",
		Repo:      "owner/win-repo",
		Arch:      "x64",
		Token:     "tok-win",
		ImageName: "override-win-base",
		CPUs:      4,
		MemoryMB:  8192,
		Env:       map[string]string{"WIN_ENV": "active", "INVALID VAR": "skip"},
	}

	infoPrl, err := dPrl.SpawnRunner(ctx, specPrl)
	if err != nil || infoPrl == nil || infoPrl.Backend != HypervisorParallels || infoPrl.Platform != "windows" {
		t.Fatalf("prl spawn failed: info=%+v err=%v", infoPrl, err)
	}
	if len(storePrl.List()) != 1 {
		t.Fatal("expected runner in store")
	}
	// Verify calls:
	// 0: prlctl clone override-win-base --name runzero-win-job1
	// 1: prlctl set runzero-win-job1 --cpus 4 --memsize 8192
	// 2: prlctl start runzero-win-job1
	// 3: prlctl exec runzero-win-job1 powershell ...
	if len(mockPrl.calls) != 4 {
		t.Fatalf("expected 4 prl calls, got %d", len(mockPrl.calls))
	}
	if mockPrl.calls[0][0] != "prlctl" || mockPrl.calls[0][1] != "clone" {
		t.Fatalf("unexpected clone call: %v", mockPrl.calls[0])
	}
	if mockPrl.calls[1][1] != "set" || mockPrl.calls[1][4] != "4" || mockPrl.calls[1][6] != "8192" {
		t.Fatalf("unexpected set call: %v", mockPrl.calls[1])
	}
	if mockPrl.calls[2][1] != "start" {
		t.Fatalf("unexpected start call: %v", mockPrl.calls[2])
	}
	if mockPrl.calls[3][1] != "exec" {
		t.Fatalf("unexpected exec call: %v", mockPrl.calls[3])
	}

	// 2. UTM (utmctl) lifecycle with defaults
	mockUTM := &mockExecutor{}
	dUTM := NewWindowsDriver(mockUTM, nil, "", HypervisorUTM)

	infoUTM, err := dUTM.SpawnRunner(ctx, RunnerSpec{ID: "w2"})
	if err != nil || infoUTM == nil || infoUTM.Backend != HypervisorUTM {
		t.Fatalf("utm spawn failed: info=%+v err=%v", infoUTM, err)
	}
	// Verify UTM calls: clone and start
	if len(mockUTM.calls) != 2 {
		t.Fatalf("expected 2 utm calls, got %d", len(mockUTM.calls))
	}
	if mockUTM.calls[0][0] != "utmctl" || mockUTM.calls[0][1] != "clone" {
		t.Fatalf("unexpected clone call: %v", mockUTM.calls[0])
	}
	if mockUTM.calls[1][0] != "utmctl" || mockUTM.calls[1][1] != "start" {
		t.Fatalf("unexpected start call: %v", mockUTM.calls[1])
	}
}

func TestWindowsDriver_SpawnRunner_Errors(t *testing.T) {
	ctx := context.Background()

	// 1. prlctl clone error
	mockPrlCloneErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "clone" {
				return []byte("clone failed"), fmt.Errorf("clone err")
			}
			return nil, nil
		},
	}
	dPrlClone := NewWindowsDriver(mockPrlCloneErr, nil, "", HypervisorParallels)
	if _, err := dPrlClone.SpawnRunner(ctx, RunnerSpec{ID: "err1"}); err == nil || !strings.Contains(err.Error(), "prlctl clone failed") {
		t.Fatalf("expected prlctl clone error, got %v", err)
	}

	// 2. utmctl clone error
	mockUTMCloneErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "clone" {
				return []byte("utm clone fail"), fmt.Errorf("clone err")
			}
			return nil, nil
		},
	}
	dUTMClone := NewWindowsDriver(mockUTMCloneErr, nil, "", HypervisorUTM)
	if _, err := dUTMClone.SpawnRunner(ctx, RunnerSpec{ID: "err2"}); err == nil || !strings.Contains(err.Error(), "utmctl clone failed") {
		t.Fatalf("expected utmctl clone error, got %v", err)
	}

	// 3. prlctl set error (triggers delete)
	mockPrlSetErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "set" {
				return []byte("set failed"), fmt.Errorf("set err")
			}
			return nil, nil
		},
	}
	dPrlSet := NewWindowsDriver(mockPrlSetErr, nil, "", HypervisorParallels)
	if _, err := dPrlSet.SpawnRunner(ctx, RunnerSpec{ID: "err3"}); err == nil || !strings.Contains(err.Error(), "prlctl set failed") {
		t.Fatalf("expected prlctl set error, got %v", err)
	}

	// 4. prlctl start error (triggers delete)
	mockPrlStartErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "start" {
				return []byte("start failed"), fmt.Errorf("start err")
			}
			return nil, nil
		},
	}
	dPrlStart := NewWindowsDriver(mockPrlStartErr, nil, "", HypervisorParallels)
	if _, err := dPrlStart.SpawnRunner(ctx, RunnerSpec{ID: "err4"}); err == nil || !strings.Contains(err.Error(), "prlctl start failed") {
		t.Fatalf("expected prlctl start error, got %v", err)
	}

	// 5. utmctl start error (triggers delete)
	mockUTMStartErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "start" {
				return []byte("utm start fail"), fmt.Errorf("start err")
			}
			return nil, nil
		},
	}
	dUTMStart := NewWindowsDriver(mockUTMStartErr, nil, "", HypervisorUTM)
	if _, err := dUTMStart.SpawnRunner(ctx, RunnerSpec{ID: "err5"}); err == nil || !strings.Contains(err.Error(), "utmctl start failed") {
		t.Fatalf("expected utmctl start error, got %v", err)
	}

	// 6. prlctl exec error (triggers stop & delete)
	mockPrlExecErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "exec" {
				return []byte("exec failed"), fmt.Errorf("exec err")
			}
			return nil, nil
		},
	}
	dPrlExec := NewWindowsDriver(mockPrlExecErr, nil, "", HypervisorParallels)
	if _, err := dPrlExec.SpawnRunner(ctx, RunnerSpec{ID: "err6"}); err == nil || !strings.Contains(err.Error(), "runner bootstrap failed in Windows VM") {
		t.Fatalf("expected prlctl exec error, got %v", err)
	}
}

func TestWindowsDriver_ListRunners(t *testing.T) {
	ctx := context.Background()

	// prlctl error
	mockPrlErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("prl list failed"), fmt.Errorf("prl list err")
		},
	}
	dPrlErr := NewWindowsDriver(mockPrlErr, nil, "", HypervisorParallels)
	if _, err := dPrlErr.ListRunners(ctx); err == nil || !strings.Contains(err.Error(), "prlctl list failed") {
		t.Fatalf("expected prlctl list error, got %v", err)
	}

	// utmctl error
	mockUTMErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("utm list failed"), fmt.Errorf("utm list err")
		},
	}
	dUTMErr := NewWindowsDriver(mockUTMErr, nil, "", HypervisorUTM)
	if _, err := dUTMErr.ListRunners(ctx); err == nil || !strings.Contains(err.Error(), "utmctl list failed") {
		t.Fatalf("expected utmctl list error, got %v", err)
	}

	// Success listing
	prlOutput := `{1234} running 192.168.1.5 runzero-win-1
{5678} stopped - runzero-win-2
{7777} running mid-runzero-notprefix
{9999} running 192.168.1.6 other-vm
`
	store := NewInstanceStore("")
	store.Register(state.RunnerInfo{Name: "runzero-win-1", TargetRepo: "owner/win"})

	mockPrlOK := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(prlOutput), nil
		},
	}
	dPrlOK := NewWindowsDriver(mockPrlOK, store, "", HypervisorParallels)
	runners, err := dPrlOK.ListRunners(ctx)
	if err != nil {
		t.Fatalf("unexpected list error: %v", err)
	}
	if len(runners) != 2 {
		t.Fatalf("expected 2 runners, got %d", len(runners))
	}
	if runners[0].Name != "runzero-win-1" || runners[0].Status != "running" || runners[0].TargetRepo != "owner/win" {
		t.Fatalf("unexpected runner 0: %+v", runners[0])
	}
	if runners[1].Name != "runzero-win-2" || runners[1].Status != "stopped" {
		t.Fatalf("unexpected runner 1: %+v", runners[1])
	}
}

func TestWindowsDriver_StopRunner(t *testing.T) {
	ctx := context.Background()

	// Parallels stop success
	storePrl := NewInstanceStore("")
	storePrl.Register(state.RunnerInfo{ID: "w1", Name: "runzero-w1"})
	mockPrl := &mockExecutor{}
	dPrl := NewWindowsDriver(mockPrl, storePrl, "", HypervisorParallels)
	if err := dPrl.StopRunner(ctx, "w1"); err != nil {
		t.Fatalf("unexpected prl stop error: %v", err)
	}
	if len(storePrl.List()) != 0 {
		t.Fatal("expected runner unregistered from store")
	}

	// Parallels delete error
	mockPrlErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "delete" {
				return []byte("delete fail"), fmt.Errorf("del err")
			}
			return nil, nil
		},
	}
	dPrlErr := NewWindowsDriver(mockPrlErr, nil, "", HypervisorParallels)
	if err := dPrlErr.StopRunner(ctx, "w1"); err == nil || !strings.Contains(err.Error(), "prlctl delete failed") {
		t.Fatalf("expected prlctl delete error, got %v", err)
	}

	// UTM stop success
	storeUTM := NewInstanceStore("")
	storeUTM.Register(state.RunnerInfo{ID: "w2", Name: "runzero-w2"})
	mockUTM := &mockExecutor{}
	dUTM := NewWindowsDriver(mockUTM, storeUTM, "", HypervisorUTM)
	if err := dUTM.StopRunner(ctx, "w2"); err != nil {
		t.Fatalf("unexpected utm stop error: %v", err)
	}
	if len(storeUTM.List()) != 0 {
		t.Fatal("expected runner unregistered from store")
	}

	// UTM delete error
	mockUTMErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "delete" {
				return []byte("utm delete fail"), fmt.Errorf("del err")
			}
			return nil, nil
		},
	}
	dUTMErr := NewWindowsDriver(mockUTMErr, nil, "", HypervisorUTM)
	if err := dUTMErr.StopRunner(ctx, "w2"); err == nil || !strings.Contains(err.Error(), "utmctl delete failed") {
		t.Fatalf("expected utmctl delete error, got %v", err)
	}
}

func TestWindowsDriver_RunnerLogs(t *testing.T) {
	ctx := context.Background()

	// Parallels logs success
	mockPrl := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("win runner log line"), nil
		},
	}
	dPrl := NewWindowsDriver(mockPrl, nil, "", HypervisorParallels)
	logs, err := dPrl.RunnerLogs(ctx, "w1", 100)
	if err != nil || logs != "win runner log line" {
		t.Fatalf("unexpected logs: %q err: %v", logs, err)
	}

	// Default tail
	logsDef, err := dPrl.RunnerLogs(ctx, "w1", 0)
	if err != nil || logsDef != "win runner log line" {
		t.Fatalf("unexpected default logs: %q err: %v", logsDef, err)
	}

	// Parallels logs error
	mockPrlErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, fmt.Errorf("vm dead")
		},
	}
	dPrlErr := NewWindowsDriver(mockPrlErr, nil, "", HypervisorParallels)
	if _, err := dPrlErr.RunnerLogs(ctx, "w1", 50); err == nil {
		t.Fatal("expected logs error")
	}

	// UTM logs returns empty string
	dUTM := NewWindowsDriver(nil, nil, "", HypervisorUTM)
	if logs, err := dUTM.RunnerLogs(ctx, "w2", 50); err != nil || logs != "" {
		t.Fatalf("expected empty logs on utm, got: %q err: %v", logs, err)
	}
}

func TestWindowsDriver_CleanupAll(t *testing.T) {
	ctx := context.Background()
	mock := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "list" {
				return []byte("{1} stopped runzero-w1\n"), nil
			}
			return nil, nil
		},
	}
	d := NewWindowsDriver(mock, nil, "", HypervisorUTM)
	if err := d.CleanupAll(ctx); err != nil {
		t.Fatalf("unexpected cleanup error: %v", err)
	}
}
