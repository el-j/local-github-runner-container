package builder

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordingManager returns a manager whose items are executed by run, plus a
// thread-safe log of progress snapshots.
func recordingManager(t *testing.T, run func(ctx context.Context, it ImageBuildItem) error) (*BuildManager, func() []ImageBuildProgress) {
	t.Helper()
	var mu sync.Mutex
	var snaps []ImageBuildProgress
	mock := &mockExecutor{}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	m := NewBuildManager(gb, mock, nil, func(p ImageBuildProgress) {
		mu.Lock()
		snaps = append(snaps, p)
		mu.Unlock()
	})
	m.runItem = run
	return m, func() []ImageBuildProgress {
		mu.Lock()
		defer mu.Unlock()
		return append([]ImageBuildProgress(nil), snaps...)
	}
}

func waitDone(t *testing.T, m *BuildManager) ImageBuildProgress {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := m.GetActiveBuild(); p != nil && p.Status != string(StatusBuilding) {
			return *p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("build did not finish")
	return ImageBuildProgress{}
}

func TestTriggerBuild_ItemsOverrideTarget(t *testing.T) {
	var mu sync.Mutex
	var ran []ImageBuildItem
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error {
		mu.Lock()
		ran = append(ran, it)
		mu.Unlock()
		return nil
	})
	item := ImageBuildItem{Kind: "vm", Arch: "amd64", Reason: "stale"}
	p, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "all", Items: []ImageBuildItem{item}, Trigger: "startup"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Trigger != "startup" || len(p.Items) != 1 || p.Items[0] != item {
		t.Errorf("unexpected progress %+v", p)
	}
	final := waitDone(t, m)
	if final.Status != string(StatusReady) {
		t.Errorf("expected ready, got %s (%s)", final.Status, final.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(ran, []ImageBuildItem{item}) {
		t.Errorf("ran %v, want only %v", ran, item)
	}
}

func TestTriggerBuild_NoItemsFillsList(t *testing.T) {
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error { return nil })
	p, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "all"})
	if err != nil {
		t.Fatal(err)
	}
	want := []ImageBuildItem{
		{Kind: "container", Arch: "arm64", Reason: "requested"},
		{Kind: "container", Arch: "amd64", Reason: "requested"},
	}
	if !slices.Equal(p.Items, want) {
		t.Errorf("items %v, want %v", p.Items, want)
	}
	if p.Trigger != "manual" {
		t.Errorf("trigger %q, want manual", p.Trigger)
	}
	waitDone(t, m)
}

func TestRunBuild_CurrentIndexAdvances(t *testing.T) {
	m, snaps := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error { return nil })
	_, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Items: []ImageBuildItem{
		{Kind: "container", Arch: "arm64", Reason: "missing"},
		{Kind: "vm", Arch: "arm64", Reason: "stale"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m)
	var idx []int
	for _, s := range snaps() {
		if s.Status == string(StatusBuilding) {
			idx = append(idx, s.CurrentIndex)
		}
	}
	if !slices.Contains(idx, 0) || !slices.Contains(idx, 1) {
		t.Errorf("expected building snapshots at index 0 and 1, got %v", idx)
	}
	if !strings.Contains(snaps()[len(snaps())-1].Status, string(StatusReady)) {
		t.Errorf("final snapshot not ready: %+v", snaps()[len(snaps())-1])
	}
}

func TestRunBuild_ItemsCancelStopsRemaining(t *testing.T) {
	started := make(chan struct{})
	var mu sync.Mutex
	var ran []ImageBuildItem
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error {
		mu.Lock()
		ran = append(ran, it)
		mu.Unlock()
		if it.Kind == "container" {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	_, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Items: []ImageBuildItem{
		{Kind: "container", Arch: "arm64", Reason: "stale"},
		{Kind: "vm", Arch: "arm64", Reason: "stale"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := m.CancelBuild(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	final := m.GetActiveBuild()
	if final.Status != string(StatusFailed) || final.CurrentIndex != 0 {
		t.Errorf("expected failed at index 0, got status=%s index=%d", final.Status, final.CurrentIndex)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 1 {
		t.Errorf("second item must not run after cancel, ran %v", ran)
	}
}

func TestRunBuild_FailureKeepsIndex(t *testing.T) {
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error {
		if it.Kind == "vm" {
			return errors.New("boom")
		}
		return nil
	})
	_, _ = m.TriggerBuild(context.Background(), ImageBuildRequest{Items: []ImageBuildItem{
		{Kind: "container", Arch: "arm64", Reason: "stale"},
		{Kind: "vm", Arch: "amd64", Reason: "missing"},
	}})
	final := waitDone(t, m)
	if final.Status != string(StatusFailed) || final.CurrentIndex != 1 || !strings.Contains(final.Error, "boom") {
		t.Errorf("unexpected final %+v", final)
	}
}

func TestBuildBaseImage_CreateTimeout(t *testing.T) {
	old := orbctlCreateTimeout
	orbctlCreateTimeout = 50 * time.Millisecond
	t.Cleanup(func() { orbctlCreateTimeout = old })

	var mu sync.Mutex
	var calls []string
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, name+" "+strings.Join(args, " "))
		mu.Unlock()
		if name == "orbctl" && len(args) > 0 && args[0] == "list" {
			return []byte(`[]`), nil
		}
		if name == "orbctl" && len(args) > 0 && args[0] == "create" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, nil
	}}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion, Distro: "ubuntu:24.04"}, mock)

	_, err := gb.BuildBaseImage(context.Background(), "amd64")
	if err == nil || !strings.Contains(err.Error(), "orbctl create timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	createAt, deleteAfter := -1, -1
	for i, c := range calls {
		if strings.HasPrefix(c, "orbctl create") {
			createAt = i
		}
		if createAt >= 0 && i > createAt && c == "orbctl delete -f runzero-vm-base-amd64-building" {
			deleteAfter = i
		}
	}
	if createAt < 0 || deleteAfter < 0 {
		t.Errorf("expected staging delete after create, calls: %v", calls)
	}
}

func TestOrbctlCreateTimeoutFromEnv(t *testing.T) {
	old := orbctlCreateTimeout
	t.Cleanup(func() { orbctlCreateTimeout = old })

	t.Setenv("RUNZERO_ORBCTL_CREATE_TIMEOUT", "90s")
	NewGoldenBuilder(Config{StateDir: t.TempDir()}, &mockExecutor{})
	if orbctlCreateTimeout != 90*time.Second {
		t.Errorf("got %s, want 90s", orbctlCreateTimeout)
	}
	t.Setenv("RUNZERO_ORBCTL_CREATE_TIMEOUT", "garbage")
	NewGoldenBuilder(Config{StateDir: t.TempDir()}, &mockExecutor{})
	if orbctlCreateTimeout != 90*time.Second {
		t.Errorf("invalid value must be ignored, got %s", orbctlCreateTimeout)
	}
}
