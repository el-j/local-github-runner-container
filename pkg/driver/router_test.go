package driver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/el-j/run-zero/pkg/state"
)

type dummyDriver struct {
	backend   string
	spawnFunc func(spec RunnerSpec) (*state.RunnerInfo, error)
	listFunc  func() ([]state.RunnerInfo, error)
	stopFunc  func(id string) error
	cleanFunc func() error
}

func (d *dummyDriver) Backend() string { return d.backend }
func (d *dummyDriver) SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error) {
	if d.spawnFunc != nil {
		return d.spawnFunc(spec)
	}
	return &state.RunnerInfo{ID: spec.ID, Backend: d.backend}, nil
}
func (d *dummyDriver) ListRunners(ctx context.Context) ([]state.RunnerInfo, error) {
	if d.listFunc != nil {
		return d.listFunc()
	}
	return []state.RunnerInfo{{ID: "r-" + d.backend, Backend: d.backend}}, nil
}
func (d *dummyDriver) StopRunner(ctx context.Context, id string) error {
	if d.stopFunc != nil {
		return d.stopFunc(id)
	}
	return nil
}
func (d *dummyDriver) CleanupAll(ctx context.Context) error {
	if d.cleanFunc != nil {
		return d.cleanFunc()
	}
	return nil
}

type dummyPlatformDriver struct {
	dummyDriver
	supportedPlatform string
	supportedArch     string
}

func (d *dummyPlatformDriver) Supports(platform, arch string) bool {
	return (platform == "" || platform == d.supportedPlatform) && (arch == "" || arch == d.supportedArch)
}

func (d *dummyPlatformDriver) SupportedPlatforms() []string {
	return []string{d.supportedPlatform}
}

func TestNewRouter_Defaults(t *testing.T) {
	r := NewRouter(nil, nil, "", false, nil)
	if r.Backend() != "auto" {
		t.Errorf("expected auto default mode, got %s", r.Backend())
	}
}

func TestRouter_SelectDriver(t *testing.T) {
	docker := &dummyDriver{backend: "docker"}
	orb := &dummyDriver{backend: "orbstack"}
	store := NewInstanceStore("")

	router := NewRouter(docker, orb, "auto", true, store)
	if router.Backend() != "auto" {
		t.Errorf("expected auto backend, got %s", router.Backend())
	}

	// 1. Explicit backend in spec
	d1 := router.SelectDriver(RunnerSpec{Backend: "orbstack"})
	if d1.Backend() != "orbstack" {
		t.Errorf("expected orbstack, got %s", d1.Backend())
	}
	d2 := router.SelectDriver(RunnerSpec{Backend: "docker"})
	if d2.Backend() != "docker" {
		t.Errorf("expected docker, got %s", d2.Backend())
	}

	// 2. Auto-route by label
	d3 := router.SelectDriver(RunnerSpec{Labels: []string{"self-hosted", "vm"}})
	if d3.Backend() != "orbstack" {
		t.Errorf("expected orbstack by label vm, got %s", d3.Backend())
	}
	d3b := router.SelectDriver(RunnerSpec{Labels: []string{"self-hosted", "e2e"}})
	if d3b.Backend() != "orbstack" {
		t.Errorf("expected orbstack by label e2e, got %s", d3b.Backend())
	}
	d3c := router.SelectDriver(RunnerSpec{Labels: []string{"self-hosted", "postgres"}})
	if d3c.Backend() != "orbstack" {
		t.Errorf("expected orbstack by label postgres, got %s", d3c.Backend())
	}
	d3d := router.SelectDriver(RunnerSpec{Labels: []string{"self-hosted", "android-emulator"}})
	if d3d.Backend() != "orbstack" {
		t.Errorf("expected orbstack by label android-emulator, got %s", d3d.Backend())
	}

	// 3. Default fallback
	d4 := router.SelectDriver(RunnerSpec{Labels: []string{"ubuntu-latest"}})
	if d4.Backend() != "docker" {
		t.Errorf("expected docker fallback, got %s", d4.Backend())
	}

	// 4. Default mode orbstack
	routerVM := NewRouter(docker, orb, "orbstack", false, store)
	d5 := routerVM.SelectDriver(RunnerSpec{})
	if d5.Backend() != "orbstack" {
		t.Errorf("expected orbstack default mode, got %s", d5.Backend())
	}
}

func TestRouter_Lifecycle(t *testing.T) {
	docker := &dummyDriver{backend: "docker"}
	orb := &dummyDriver{backend: "orbstack"}
	store := NewInstanceStore("")
	store.Register(state.RunnerInfo{ID: "r-orb", Backend: "orbstack"})
	store.Register(state.RunnerInfo{ID: "r-dock", Backend: "docker"})

	router := NewRouter(docker, orb, "auto", true, store)

	info, err := router.SpawnRunner(context.Background(), RunnerSpec{ID: "new-runner"})
	if err != nil || info.ID != "new-runner" {
		t.Fatalf("unexpected spawn: %v, %+v", err, info)
	}

	runners, err := router.ListRunners(context.Background())
	if err != nil || len(runners) != 2 {
		t.Fatalf("expected 2 merged runners, got %d (err: %v)", len(runners), err)
	}

	if err := router.StopRunner(context.Background(), "r-orb"); err != nil {
		t.Fatalf("unexpected stop r-orb: %v", err)
	}
	if err := router.StopRunner(context.Background(), "r-dock"); err != nil {
		t.Fatalf("unexpected stop r-dock: %v", err)
	}
	if err := router.StopRunner(context.Background(), "r-unknown"); err != nil {
		t.Fatalf("unexpected stop unknown: %v", err)
	}

	if err := router.CleanupAll(context.Background()); err != nil {
		t.Fatalf("unexpected cleanup: %v", err)
	}

	// Test StopRunner when docker fails and falls back to vm
	failingDocker := &dummyDriver{
		backend:  "docker",
		stopFunc: func(id string) error { return fmt.Errorf("fail") },
	}
	routerFallback := NewRouter(failingDocker, orb, "auto", false, nil)
	if err := routerFallback.StopRunner(context.Background(), "any"); err != nil {
		t.Errorf("expected fallback to vm to succeed: %v", err)
	}
}

func TestRouter_Errors(t *testing.T) {
	dockerErr := &dummyDriver{
		backend:   "docker",
		cleanFunc: func() error { return fmt.Errorf("docker clean err") },
	}
	router := NewRouter(dockerErr, nil, "docker", false, nil)
	if err := router.CleanupAll(context.Background()); err == nil {
		t.Fatal("expected cleanup error")
	}
}

// loggingDriver is a dummyDriver that can also return a runner's output.
type loggingDriver struct {
	dummyDriver
	logs map[string]string
}

func (d *loggingDriver) RunnerLogs(ctx context.Context, id string, tail int) (string, error) {
	if out, ok := d.logs[id]; ok {
		return out, nil
	}
	return "", fmt.Errorf("no such runner %s", id)
}

// The daemon always prunes through the Router, so the Router must expose its
// drivers' logs or no finished runner's output is ever retained.
func TestRouter_PruneFinishedRetainsDockerRunnerLogs(t *testing.T) {
	docker := &loggingDriver{
		dummyDriver: dummyDriver{backend: "docker", listFunc: func() ([]state.RunnerInfo, error) {
			return []state.RunnerInfo{{ID: "c1", Name: "runner-c1", State: "exited", Backend: "docker"}}, nil
		}},
		logs: map[string]string{"c1": "Running job: Detect changed workspaces"},
	}
	vm := &dummyDriver{backend: "orbstack", listFunc: func() ([]state.RunnerInfo, error) { return nil, nil }}
	r := NewRouter(docker, vm, "docker", false, NewInstanceStore(""))

	got := map[string]string{}
	if _, err := PruneFinished(context.Background(), r, func(ri state.RunnerInfo, tail string) {
		got[ri.Name] = tail
	}); err != nil {
		t.Fatalf("PruneFinished: %v", err)
	}
	if got["runner-c1"] != "Running job: Detect changed workspaces" {
		t.Errorf("retained log = %q, want the docker driver's output", got["runner-c1"])
	}
}

func TestRouter_StopRunnerFallsBackWhenRecordedBackendHasNoDriver(t *testing.T) {
	var stoppedBy string
	docker := &dummyDriver{backend: "docker", stopFunc: func(id string) error { stoppedBy = "docker"; return nil }}
	store := NewInstanceStore("")
	store.Register(state.RunnerInfo{ID: "r-vm", Name: "vm-name", Backend: "orbstack"})

	router := NewRouter(docker, nil, "auto", false, store)
	if err := router.StopRunner(context.Background(), "vm-name"); err != nil {
		t.Fatalf("unexpected stop error: %v", err)
	}
	if stoppedBy != "docker" {
		t.Fatalf("expected fallback to the docker driver, got %q", stoppedBy)
	}
}

func TestRouter_PlatformRoutingAndDrivers(t *testing.T) {
	docker := &dummyDriver{backend: "docker"}
	vm := &dummyDriver{backend: "orbstack"}
	macos := &dummyDriver{backend: "tart"}
	windows := &dummyDriver{backend: "utm"}
	store := NewInstanceStore("")

	r := NewPlatformRouter(docker, vm, macos, windows, "auto", false, store)
	if r.MacOSDriver() != macos || r.WindowsDriver() != windows {
		t.Fatalf("expected macos and windows drivers preserved")
	}

	// SelectDriver
	if got := r.SelectDriver(RunnerSpec{Platform: "macos"}); got != macos {
		t.Fatalf("expected macos driver, got %v", got)
	}
	if got := r.SelectDriver(RunnerSpec{Platform: "windows"}); got != windows {
		t.Fatalf("expected windows driver, got %v", got)
	}
	if got := r.SelectDriver(RunnerSpec{Platform: "linux"}); got != docker {
		t.Fatalf("expected docker driver for linux, got %v", got)
	}
	if got := r.SelectDriver(RunnerSpec{Labels: []string{"macos"}}); got != macos {
		t.Fatalf("expected macos driver derived from labels, got %v", got)
	}
	if got := r.SelectDriver(RunnerSpec{Platform: "solaris"}); got != nil {
		t.Fatalf("expected nil for unsupported platform, got %v", got)
	}

	// Missing driver returns nil
	rNoMac := NewRouter(docker, vm, "auto", false, store)
	if got := rNoMac.SelectDriver(RunnerSpec{Platform: "macos"}); got != nil {
		t.Fatalf("expected nil when macos driver missing, got %v", got)
	}
	if got := rNoMac.SelectDriver(RunnerSpec{Platform: "windows"}); got != nil {
		t.Fatalf("expected nil when windows driver missing, got %v", got)
	}

	// Setters
	rNoMac.SetMacOSDriver(macos)
	rNoMac.SetWindowsDriver(windows)
	if rNoMac.MacOSDriver() != macos || rNoMac.WindowsDriver() != windows {
		t.Fatal("expected setters to set drivers")
	}

	// PlatformDrivers map
	driversMap := r.PlatformDrivers()
	if driversMap["linux"] != "docker,orbstack" || driversMap["macos"] != "tart" || driversMap["windows"] != "utm" {
		t.Fatalf("unexpected platform drivers map: %+v", driversMap)
	}

	// Supports and SupportedPlatforms with PlatformProvider
	platDriver := &dummyPlatformDriver{dummyDriver: dummyDriver{backend: "docker"}, supportedPlatform: "linux", supportedArch: "amd64"}
	rPlat := NewPlatformRouter(platDriver, nil, nil, nil, "auto", false, nil)
	if !rPlat.Supports("linux", "amd64") || rPlat.Supports("linux", "arm64") {
		t.Fatal("expected PlatformProvider Supports to be respected")
	}

	if !r.Supports("macos", "arm64") || !r.Supports("windows", "x64") || !r.Supports("linux", "amd64") {
		t.Fatal("expected router to support configured platforms")
	}
	if r.Supports("unknown", "amd64") {
		t.Fatal("router must not support unknown platform")
	}

	platforms := r.SupportedPlatforms()
	if len(platforms) != 3 {
		t.Fatalf("expected 3 platforms, got %v", platforms)
	}

	// Supports with empty platform defaults to linux
	if !r.Supports("", "amd64") {
		t.Fatal("empty platform must default to linux")
	}

	// Test Supports on empty router
	emptyRouter := NewRouter(nil, nil, "auto", false, nil)
	if emptyRouter.Supports("linux", "amd64") || emptyRouter.Supports("macos", "arm64") || emptyRouter.Supports("windows", "x64") {
		t.Fatal("empty router must support no platforms")
	}
	if len(emptyRouter.SupportedPlatforms()) != 0 {
		t.Fatal("empty router must have no supported platforms")
	}

	// SpawnRunner success and error
	ctx := context.Background()
	info, err := r.SpawnRunner(ctx, RunnerSpec{Platform: "macos", ID: "m1", Labels: []string{"macos"}})
	if err != nil || info == nil || info.Platform != "macos" {
		t.Fatalf("expected macos runner spawned with platform set, got info=%+v, err=%v", info, err)
	}
	infoLabel, err := r.SpawnRunner(ctx, RunnerSpec{ID: "m2", Labels: []string{"macos"}})
	if err != nil || infoLabel == nil || infoLabel.Platform != "macos" {
		t.Fatalf("expected macos runner spawned from labels, got info=%+v, err=%v", infoLabel, err)
	}

	_, err = emptyRouter.SpawnRunner(ctx, RunnerSpec{Platform: "macos"})
	if err == nil || !strings.Contains(err.Error(), "no driver configured for platform macos") {
		t.Fatalf("expected error when no driver for platform, got %v", err)
	}
	_, err = emptyRouter.SpawnRunner(ctx, RunnerSpec{})
	if err == nil || !strings.Contains(err.Error(), "no driver configured for platform linux") {
		t.Fatalf("expected error when no driver for platform linux, got %v", err)
	}

	// StopRunner with macos / windows errors
	errMac := fmt.Errorf("mac fail")
	failingMac := &dummyDriver{backend: "tart", stopFunc: func(id string) error { return errMac }}
	rErrMac := NewPlatformRouter(docker, nil, failingMac, nil, "auto", false, nil)
	if err := rErrMac.StopRunner(ctx, "m-id"); err != nil {
		t.Fatalf("expected docker fallback to succeed, got %v", err)
	}

	rMacOnly := NewPlatformRouter(nil, nil, macos, nil, "auto", false, nil)
	if err := rMacOnly.StopRunner(ctx, "m1"); err != nil {
		t.Fatal(err)
	}
	rMacOnlyFail := NewPlatformRouter(nil, nil, failingMac, nil, "auto", false, nil)
	if err := rMacOnlyFail.StopRunner(ctx, "m1"); err != errMac {
		t.Fatalf("expected mac err, got %v", err)
	}

	rWinOnly := NewPlatformRouter(nil, nil, nil, windows, "auto", false, nil)
	if err := rWinOnly.StopRunner(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	errWin := fmt.Errorf("win fail")
	failingWin := &dummyDriver{backend: "utm", stopFunc: func(id string) error { return errWin }}
	rWinOnlyFail := NewPlatformRouter(nil, nil, nil, failingWin, "auto", false, nil)
	if err := rWinOnlyFail.StopRunner(ctx, "w1"); err != errWin {
		t.Fatalf("expected win err, got %v", err)
	}

	failingDocker := &dummyDriver{backend: "docker", stopFunc: func(id string) error { return fmt.Errorf("d-fail") }}
	rBothErr := NewPlatformRouter(failingDocker, nil, failingMac, nil, "auto", false, nil)
	if err := rBothErr.StopRunner(ctx, "m-id"); err == nil || !strings.Contains(err.Error(), "macos stop failed") {
		t.Fatalf("expected combined error with macos stop failed, got %v", err)
	}

	rWinErr := NewPlatformRouter(failingDocker, nil, nil, failingWin, "auto", false, nil)
	if err := rWinErr.StopRunner(ctx, "w-id"); err == nil || !strings.Contains(err.Error(), "windows stop failed") {
		t.Fatalf("expected combined error with windows stop failed, got %v", err)
	}

	rDockerOnlyFail := NewPlatformRouter(failingDocker, nil, nil, nil, "auto", false, nil)
	if err := rDockerOnlyFail.StopRunner(ctx, "d-id"); err == nil {
		t.Fatal("expected docker only error")
	}

	if err := emptyRouter.StopRunner(ctx, "none"); err != nil {
		t.Fatalf("expected nil when no drivers, got %v", err)
	}

	// driverFor backends
	for _, b := range []string{"tart", "macos", "macos-vm"} {
		if r.driverFor(b) != macos {
			t.Fatalf("expected macos driver for %s, got %v", b, r.driverFor(b))
		}
	}
	for _, b := range []string{"windows", "windows-vm", "utm", "qemu"} {
		if r.driverFor(b) != windows {
			t.Fatalf("expected windows driver for %s, got %v", b, r.driverFor(b))
		}
	}
	if r.driverFor("unknown") != nil {
		t.Fatal("expected nil for unknown driver")
	}
}

func TestIndividualDrivers_PlatformProvider(t *testing.T) {
	// Docker
	d := NewDockerDriver(nil, nil, "", "")
	if !d.Supports("linux", "amd64") || !d.Supports("", "arm64") || d.Supports("macos", "arm64") {
		t.Fatal("unexpected Docker Supports result")
	}
	if p := d.SupportedPlatforms(); len(p) != 1 || p[0] != "linux" {
		t.Fatalf("unexpected Docker platforms: %v", p)
	}

	// OrbStack
	orb := NewOrbStackDriver(nil, nil, "")
	if !orb.Supports("linux", "arm64") || orb.Supports("windows", "x64") {
		t.Fatal("unexpected OrbStack Supports result")
	}
	if p := orb.SupportedPlatforms(); len(p) != 1 || p[0] != "linux" {
		t.Fatalf("unexpected OrbStack platforms: %v", p)
	}

	// WSL2
	wsl := NewWSLDriver(nil, nil, "", "", "")
	if !wsl.Supports("linux", "amd64") || wsl.Supports("macos", "arm64") {
		t.Fatal("unexpected WSL Supports result")
	}
	if p := wsl.SupportedPlatforms(); len(p) != 1 || p[0] != "linux" {
		t.Fatalf("unexpected WSL platforms: %v", p)
	}

	// Multipass
	mp := NewMultipassDriver(nil, nil, "")
	if !mp.Supports("linux", mp.hostArch) || !mp.Supports("", "both") || mp.Supports("macos", "arm64") {
		t.Fatal("unexpected Multipass Supports result")
	}
	otherArch := "amd64"
	if mp.hostArch == "amd64" {
		otherArch = "arm64"
	}
	if mp.Supports("linux", otherArch) {
		t.Fatal("Multipass must not support cross-arch on this host")
	}
	if p := mp.SupportedPlatforms(); len(p) != 1 || p[0] != "linux" {
		t.Fatalf("unexpected Multipass platforms: %v", p)
	}

	// Bridge
	br := NewBridgeDriver("http://localhost:8080", "orbstack", "", nil, nil)
	if !br.Supports("linux", "amd64") || br.Supports("windows", "x64") {
		t.Fatal("unexpected Bridge Supports result")
	}
	if p := br.SupportedPlatforms(); len(p) != 1 || p[0] != "linux" {
		t.Fatalf("unexpected Bridge platforms: %v", p)
	}
}
