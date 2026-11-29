package builder

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func img(kind, arch, status string) InfrastructureImageStatus {
	k := "docker-container"
	if kind == "vm" {
		k = "orbstack-vm"
	}
	return InfrastructureImageStatus{Kind: k, Arch: arch, Status: status}
}

func TestPlanStartupBuilds_Order(t *testing.T) {
	st := ImagesStatusResponse{
		VMImages:        []InfrastructureImageStatus{img("vm", "arm64", "missing"), img("vm", "amd64", "stale")},
		ContainerImages: []InfrastructureImageStatus{img("container", "arm64", "stale"), img("container", "amd64", "missing")},
	}
	got := PlanStartupBuilds(st, "both", "arm64")
	want := []ImageBuildItem{
		{Kind: "container", Arch: "amd64", Reason: "missing"},
		{Kind: "vm", Arch: "arm64", Reason: "missing"},
		{Kind: "container", Arch: "arm64", Reason: "stale"},
		{Kind: "vm", Arch: "amd64", Reason: "stale"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestPlanStartupBuilds_HostArchFirst(t *testing.T) {
	st := ImagesStatusResponse{
		ContainerImages: []InfrastructureImageStatus{img("container", "arm64", "stale"), img("container", "amd64", "stale")},
	}
	got := PlanStartupBuilds(st, "both", "amd64")
	if len(got) != 2 || got[0].Arch != "amd64" || got[1].Arch != "arm64" {
		t.Errorf("host arch amd64 must come first, got %v", got)
	}
}

func TestPlanStartupBuilds_RunnerArchFilter(t *testing.T) {
	st := ImagesStatusResponse{
		VMImages:        []InfrastructureImageStatus{img("vm", "arm64", "missing"), img("vm", "amd64", "missing")},
		ContainerImages: []InfrastructureImageStatus{img("container", "arm64", "missing"), img("container", "amd64", "stale")},
	}
	got := PlanStartupBuilds(st, "amd64", "arm64")
	want := []ImageBuildItem{
		{Kind: "vm", Arch: "amd64", Reason: "missing"},
		{Kind: "container", Arch: "amd64", Reason: "stale"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestPlanStartupBuilds_SkipsUnavailable(t *testing.T) {
	st := ImagesStatusResponse{
		VMImages:        []InfrastructureImageStatus{img("vm", "arm64", "unavailable"), img("vm", "amd64", "unavailable")},
		ContainerImages: []InfrastructureImageStatus{img("container", "arm64", "missing"), img("container", "amd64", "ready")},
	}
	got := PlanStartupBuilds(st, "both", "arm64")
	want := []ImageBuildItem{{Kind: "container", Arch: "arm64", Reason: "missing"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestPlanStartupBuilds_AllReady(t *testing.T) {
	st := ImagesStatusResponse{
		VMImages:        []InfrastructureImageStatus{img("vm", "arm64", "ready")},
		ContainerImages: []InfrastructureImageStatus{img("container", "arm64", "ready")},
	}
	if got := PlanStartupBuilds(st, "both", "arm64"); len(got) != 0 {
		t.Errorf("expected nothing to build, got %v", got)
	}
}

// reconcileFixture: containers are reported via `docker images`, VMs via orbctl.
func reconcileFixture(t *testing.T, orbctl func(call int32) ([]byte, error)) (*BuildManager, *ImageInspector) {
	t.Helper()
	t.Setenv("HOST_VM_BRIDGE_URL", "")
	var calls atomic.Int32
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "orbctl" {
			return orbctl(calls.Add(1))
		}
		if name == "docker" && len(args) > 0 && args[0] == "images" {
			return []byte("local-github-runner:arm64|i|1GB|x\nlocal-github-runner:amd64|i|1GB|x\n"), nil
		}
		return nil, nil
	}}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	ins := NewImageInspector(gb, mock)
	ins.dockerDir = t.TempDir() + "/absent" // containers count as ready
	m := NewBuildManager(gb, mock, nil, nil)
	m.runItem = func(ctx context.Context, it ImageBuildItem) error { return nil }
	return m, ins
}

func TestReconcile_SkipsWhenBuildActive(t *testing.T) {
	m, ins := reconcileFixture(t, func(int32) ([]byte, error) { return []byte(`[]`), nil })
	block := make(chan struct{})
	m.runItem = func(ctx context.Context, it ImageBuildItem) error { <-block; return nil }
	defer close(block)
	active, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}

	// Reconcile waits for the active build (review #1) and never starts a second
	// one meanwhile; give up waiting via ctx.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	p, err := m.ReconcileOnStartup(ctx, ins, "both")
	if p != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected (nil, deadline exceeded) while a build is active, got %+v, %v", p, err)
	}
	if cur := m.GetActiveBuild(); cur.BuildID != active.BuildID {
		t.Errorf("active build replaced: %s", cur.BuildID)
	}
}

func TestReconcile_NothingToBuild(t *testing.T) {
	m, ins := reconcileFixture(t, func(int32) ([]byte, error) {
		return []byte(`[{"name":"runzero-vm-base-arm64"},{"name":"runzero-vm-base-amd64"}]`), nil
	})
	_ = ins.gb.WriteStamp("arm64")
	_ = ins.gb.WriteStamp("amd64")
	p, err := m.ReconcileOnStartup(context.Background(), ins, "both")
	if p != nil || err != nil {
		t.Errorf("expected (nil, nil), got %+v, %v", p, err)
	}
	if m.GetActiveBuild() != nil {
		t.Error("no build should have been triggered")
	}
}

func TestReconcile_RetriesUnavailableVMs(t *testing.T) {
	oldDelay := reconcileVMRetryDelay
	reconcileVMRetryDelay = time.Millisecond
	t.Cleanup(func() { reconcileVMRetryDelay = oldDelay })

	m, ins := reconcileFixture(t, func(call int32) ([]byte, error) {
		if call == 1 {
			return nil, errors.New("bridge not up yet")
		}
		return []byte(`[{"name":"runzero-vm-base-arm64"}]`), nil
	})
	_ = ins.gb.WriteStamp("arm64")
	// A bridge is configured but not up yet.
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", down.URL)

	p, err := m.ReconcileOnStartup(context.Background(), ins, "both")
	if err != nil || p == nil {
		t.Fatalf("expected a build, got %+v, %v", p, err)
	}
	want := []ImageBuildItem{{Kind: "vm", Arch: "amd64", Reason: "missing"}}
	if !slices.Equal(p.Items, want) || p.Trigger != "startup" {
		t.Errorf("got items %v trigger %q", p.Items, p.Trigger)
	}
}

func TestReconcile_NoOrbStackBuildsOnlyContainers(t *testing.T) {
	oldDelay := reconcileVMRetryDelay
	reconcileVMRetryDelay = time.Millisecond
	t.Cleanup(func() { reconcileVMRetryDelay = oldDelay })

	m, ins := reconcileFixture(t, func(int32) ([]byte, error) { return nil, errors.New("orbctl: not found") })
	p, err := m.ReconcileOnStartup(context.Background(), ins, "both")
	if p != nil || err != nil {
		t.Errorf("containers ready + no OrbStack: expected (nil, nil), got %+v, %v", p, err)
	}
}
