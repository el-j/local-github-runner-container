package builder

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// Review #1: a scaler "auto" build running at boot must not drop the rest of
// the startup plan; reconcile waits for it, then plans what is still needed.
func TestReconcile_WaitsForActiveBuildThenPlansRest(t *testing.T) {
	oldPoll := reconcilePollInterval
	reconcilePollInterval = time.Millisecond
	t.Cleanup(func() { reconcilePollInterval = oldPoll })

	m, ins := reconcileFixture(t, func(int32) ([]byte, error) {
		return []byte(`[{"name":"runzero-vm-base-arm64"}]`), nil // amd64 VM missing
	})
	_ = ins.gb.WriteStamp("arm64")

	release := make(chan struct{})
	m.runItem = func(ctx context.Context, it ImageBuildItem) error {
		if it.Kind == "container" {
			<-release
		}
		return nil
	}
	if _, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "amd64", Trigger: "auto"}); err != nil {
		t.Fatal(err)
	}

	type result struct {
		p   *ImageBuildProgress
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, err := m.ReconcileOnStartup(context.Background(), ins, "both")
		done <- result{p, err}
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)

	select {
	case r := <-done:
		if r.err != nil || r.p == nil {
			t.Fatalf("expected a startup build after the auto build, got %+v, %v", r.p, r.err)
		}
		want := []ImageBuildItem{{Kind: "vm", Arch: "amd64", Reason: "missing"}}
		if !slices.Equal(r.p.Items, want) || r.p.Trigger != "startup" {
			t.Errorf("got items %v trigger %q", r.p.Items, r.p.Trigger)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reconcile did not resume after the active build finished")
	}
}

// Review #1: an operator cancel of the running build still ends the boot's plan.
func TestReconcile_SkipsAfterOperatorCancel(t *testing.T) {
	oldPoll := reconcilePollInterval
	reconcilePollInterval = time.Millisecond
	t.Cleanup(func() { reconcilePollInterval = oldPoll })

	m, ins := reconcileFixture(t, func(int32) ([]byte, error) { return []byte(`[]`), nil })
	started := make(chan struct{})
	m.runItem = func(ctx context.Context, it ImageBuildItem) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	_, _ = m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "arm64"})
	<-started

	done := make(chan *ImageBuildProgress, 1)
	go func() {
		p, _ := m.ReconcileOnStartup(context.Background(), ins, "both")
		done <- p
	}()
	time.Sleep(10 * time.Millisecond)
	_ = m.CancelBuild()

	select {
	case p := <-done:
		if p != nil {
			t.Errorf("operator cancel must end the startup plan, got %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reconcile hung after cancel")
	}
}

// Review #2: the bridge is already building (autoscaler restarted mid-build):
// adopt the bridge's build instead of failing.
func TestBuildVMImageViaBridge_AdoptsRunningBridgeBuild(t *testing.T) {
	fastPoll(t)
	t.Setenv("RUNZERO_BRIDGE_TOKEN", "")
	var polled atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"a build is already in progress (id: build-42)"}`))
			return
		}
		polled.Store(r.URL.Path)
		_ = json.NewEncoder(w).Encode(ImageBuildProgress{BuildID: "build-42", Status: "ready"})
	}))
	defer srv.Close()

	m, _ := newTestManager(t, nil)
	m.activeBuild = &ImageBuildProgress{}
	if err := m.buildVMImageViaBridge(context.Background(), srv.URL, "amd64"); err != nil {
		t.Fatalf("expected to adopt the running bridge build, got %v", err)
	}
	if p, _ := polled.Load().(string); p != "/api/images/build/build-42" {
		t.Errorf("polled %q, want /api/images/build/build-42", p)
	}
}

func TestParseInProgressID(t *testing.T) {
	for msg, want := range map[string]string{
		"a build is already in progress (id: build-42)": "build-42",
		"busy":                                  "",
		"a build is already in progress (id: )": "",
		"a build is already in progress (id: x": "",
	} {
		if got := parseInProgressID(msg); got != want {
			t.Errorf("%q: got %q want %q", msg, got, want)
		}
	}
}

// Review #3: request items are validated.
func TestTriggerBuild_RejectsInvalidItems(t *testing.T) {
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error { return nil })
	for _, it := range []ImageBuildItem{
		{Kind: "rm", Arch: "arm64"},
		{Kind: "vm", Arch: "x86; reboot"},
		{Kind: "", Arch: "amd64"},
	} {
		_, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Items: []ImageBuildItem{it}})
		if !errors.Is(err, ErrInvalidBuildRequest) {
			t.Errorf("%+v: expected ErrInvalidBuildRequest, got %v", it, err)
		}
	}
	if m.GetActiveBuild() != nil {
		t.Error("no build may start for invalid items")
	}
}

// Review #9: docker unreachable means containers are unknown, not missing.
func TestInspectContainers_DockerUnreachable_Unavailable(t *testing.T) {
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "docker" {
			return nil, errors.New("Cannot connect to the Docker daemon")
		}
		return nil, nil
	}}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir()}, mock)
	ins := NewImageInspector(gb, mock)
	for _, c := range ins.inspectContainers(context.Background()) {
		if c.Status != string(StatusUnavailable) {
			t.Errorf("%s: expected unavailable, got %q", c.Arch, c.Status)
		}
	}
}

// Review #7: without a configured bridge, retrying VM inspection cannot help.
func TestReconcile_NoBridgeConfigured_NoRetryWait(t *testing.T) {
	oldDelay := reconcileVMRetryDelay
	reconcileVMRetryDelay = time.Hour
	t.Cleanup(func() { reconcileVMRetryDelay = oldDelay })

	m, ins := reconcileFixture(t, func(int32) ([]byte, error) { return nil, errors.New("orbctl: not found") })
	t.Setenv("HOST_VM_BRIDGE_URL", "none")
	done := make(chan struct{})
	go func() {
		_, _ = m.ReconcileOnStartup(context.Background(), ins, "both")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconcile waited for VM retries although no bridge is configured")
	}
}

// Another build starts between reconcile's wait and its trigger: reconcile
// waits again and re-plans instead of dropping the plan.
func TestReconcile_RetriesWhenBuildStartsMeanwhile(t *testing.T) {
	oldPoll := reconcilePollInterval
	reconcilePollInterval = time.Millisecond
	t.Cleanup(func() { reconcilePollInterval = oldPoll })

	var m *BuildManager
	var raced atomic.Bool
	t.Setenv("HOST_VM_BRIDGE_URL", "")
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "orbctl" {
			return []byte(`[{"name":"runzero-vm-base-arm64"},{"name":"runzero-vm-base-amd64"}]`), nil
		}
		if name == "docker" && len(args) > 0 && args[0] == "images" {
			// The scaler starts its own build while reconcile is inspecting.
			if raced.CompareAndSwap(false, true) {
				if _, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "arm64", Trigger: "auto"}); err != nil {
					t.Errorf("auto trigger: %v", err)
				}
			}
			return []byte("local-github-runner:arm64|i|1GB|x\n"), nil // amd64 container missing
		}
		return nil, nil
	}}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	_ = gb.WriteStamp("arm64")
	_ = gb.WriteStamp("amd64")
	ins := NewImageInspector(gb, mock)
	ins.dockerDir = t.TempDir() + "/absent"
	m = NewBuildManager(gb, mock, nil, nil)
	m.runItem = func(ctx context.Context, it ImageBuildItem) error { time.Sleep(5 * time.Millisecond); return nil }

	p, err := m.ReconcileOnStartup(context.Background(), ins, "both")
	if err != nil || p == nil {
		t.Fatalf("expected the startup build after the racing build, got %+v, %v", p, err)
	}
	if !slices.Equal(p.Items, []ImageBuildItem{{Kind: "container", Arch: "amd64", Reason: "missing"}}) || p.Trigger != "startup" {
		t.Errorf("got %v %q", p.Items, p.Trigger)
	}
}

func TestReconcile_CancelledDuringVMRetry(t *testing.T) {
	oldDelay := reconcileVMRetryDelay
	reconcileVMRetryDelay = time.Hour
	t.Cleanup(func() { reconcileVMRetryDelay = oldDelay })

	m, ins := reconcileFixture(t, func(int32) ([]byte, error) { return nil, errors.New("down") })
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", down.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if p, err := m.ReconcileOnStartup(ctx, ins, "both"); p != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %+v, %v", p, err)
	}
}

func TestTriggerBuild_InProgressIsSentinel(t *testing.T) {
	m, _ := recordingManager(t, func(ctx context.Context, it ImageBuildItem) error { <-ctx.Done(); return ctx.Err() })
	p, _ := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "arm64"})
	defer func() { _ = m.CancelBuild() }()
	_, err := m.TriggerBuild(context.Background(), ImageBuildRequest{Target: "container", Arch: "arm64"})
	if !errors.Is(err, ErrBuildInProgress) {
		t.Fatalf("expected ErrBuildInProgress, got %v", err)
	}
	// The bridge 409 body carries this text; parseInProgressID depends on it.
	if parseInProgressID(err.Error()) != p.BuildID {
		t.Errorf("message %q does not carry build id %s", err, p.BuildID)
	}
}

func TestContextHash_Errors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	writeFile(t, file, "x")
	if _, err := ContextHash(file); err == nil {
		t.Error("expected error for a file instead of a dir")
	}

	dir := newContextDir(t)
	sub := filepath.Join(dir, "locked")
	writeFile(t, filepath.Join(sub, "a"), "a")
	if err := os.Chmod(sub, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	if _, err := ContextHash(dir); err == nil {
		t.Error("expected error for an unreadable subdirectory")
	}
	_ = os.Chmod(sub, 0o755)

	unreadable := filepath.Join(dir, "secret")
	writeFile(t, unreadable, "s")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
	if _, err := ContextHash(dir); err == nil {
		t.Error("expected error for an unreadable file")
	}
}

func TestInspect_BridgeReportsUnavailable_Unknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ImagesStatusResponse{VMImages: []InfrastructureImageStatus{
			{ID: "runzero-vm-base-arm64", Arch: "arm64", Status: "unavailable"},
		}})
	}))
	defer srv.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", srv.URL)
	mock := noOrbStackExec()
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir()}, mock)
	ins := NewImageInspector(gb, mock)
	if _, known := ins.InspectWithVMKnown(context.Background()); known {
		t.Error("a bridge without OrbStack must leave the VM state unknown")
	}
}

func TestImageContextHash_InspectError(t *testing.T) {
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, errors.New("no such image")
	}}
	ins := NewImageInspector(NewGoldenBuilder(Config{StateDir: t.TempDir()}, mock), mock)
	if got := ins.imageContextHash(context.Background(), "local-github-runner:arm64"); got != "" {
		t.Errorf("got %q", got)
	}
}
