package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/el-j/run-zero/pkg/scheduling"
	"github.com/el-j/run-zero/pkg/state"
)

// TartDriver manages ephemeral macOS runners using Cirrus Labs' Tart VM hypervisor on Apple Silicon.
// Apple's Virtualization framework imposes a hard limit of 2 concurrent macOS VMs per Mac.
type TartDriver struct {
	executor  CmdExecutor
	store     *InstanceStore
	baseImage string
	hostArch  string
}

// NewTartDriver creates a Tart macOS VM driver.
func NewTartDriver(executor CmdExecutor, store *InstanceStore, baseImage string) *TartDriver {
	if executor == nil {
		executor = &OSExecutor{}
	}
	if baseImage == "" {
		baseImage = "runzero-macos-base"
	}
	return &TartDriver{
		executor:  executor,
		store:     store,
		baseImage: baseImage,
		hostArch:  hostArch(),
	}
}

// Backend returns KindTart ("tart").
func (t *TartDriver) Backend() string {
	return KindTart
}

// Supports reports whether Tart can serve the requested platform and arch.
func (t *TartDriver) Supports(platform, arch string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p != "" && p != scheduling.PlatformMacOS {
		return false
	}
	if arch != "" && arch != "both" && normalizeArch(arch) != "arm64" {
		return false
	}
	return t.hostArch == "arm64"
}

// SupportedPlatforms returns the platforms Tart supports.
func (t *TartDriver) SupportedPlatforms() []string {
	if t.hostArch == "arm64" {
		return []string{scheduling.PlatformMacOS}
	}
	return nil
}

// validateSpec checks architecture and platform requirements for Tart.
func (t *TartDriver) validateSpec(spec RunnerSpec) (string, error) {
	if t.hostArch != "arm64" {
		return "", fmt.Errorf("tart requires Apple Silicon (arm64), but host is %s", t.hostArch)
	}
	platform := strings.ToLower(strings.TrimSpace(spec.Platform))
	if platform != "" && platform != scheduling.PlatformMacOS {
		return "", fmt.Errorf("tart only runs macOS guests, requested %s", platform)
	}
	arch := "arm64"
	if spec.Arch != "" && spec.Arch != "both" {
		arch = normalizeArch(spec.Arch)
	}
	if arch != "arm64" {
		return "", fmt.Errorf("tart only runs arm64 macOS guests on Apple Silicon, not %s", arch)
	}
	return arch, nil
}

// buildRunArgs builds the tart run command flags including mounts and headless mode.
func buildTartRunArgs(name string, mounts map[string]string) []string {
	var runArgs []string
	for hostPath, guestPath := range mounts {
		mountName := sanitizeMountName(guestPath)
		runArgs = append(runArgs, fmt.Sprintf("--dir=%s:%s", mountName, hostPath))
	}
	runArgs = append(runArgs, "--no-graphics", name)
	return runArgs
}

// SpawnRunner creates, sizes, boots, and registers a fresh Tart macOS runner VM.
func (t *TartDriver) SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error) {
	arch, err := t.validateSpec(spec)
	if err != nil {
		return nil, err
	}

	name := spec.Name
	if name == "" {
		name = fmt.Sprintf("runzero-%s", spec.ID)
	}
	name = orbstackMachineName(name)

	base := t.baseImage
	if spec.ImageName != "" {
		base = spec.ImageName
	}

	// 1. Clone base VM image
	if out, err := t.executor.Run(ctx, "tart", "clone", base, name); err != nil {
		return nil, fmt.Errorf("tart clone failed (%w): %s", err, strings.TrimSpace(string(out)))
	}

	// 2. Configure CPUs and memory
	cpus, mem := spec.CPUs, spec.MemoryMB
	if cpus <= 0 {
		cpus = 4
	}
	if mem <= 0 {
		mem = 8192
	}
	if out, err := t.executor.Run(ctx, "tart", "set", name, "--cpu", fmt.Sprintf("%d", cpus), "--memory", fmt.Sprintf("%d", mem)); err != nil {
		_, _ = t.executor.Run(ctx, "tart", "delete", name)
		return nil, fmt.Errorf("tart set failed (%w): %s", err, strings.TrimSpace(string(out)))
	}

	// 3. Detached headless launch
	runArgs := buildTartRunArgs(name, spec.Mounts)
	launchCmd := fmt.Sprintf("nohup tart run %s >/dev/null 2>&1 &", strings.Join(runArgs, " "))
	if out, err := t.executor.Run(ctx, "sh", "-c", launchCmd); err != nil {
		_, _ = t.executor.Run(ctx, "tart", "delete", name)
		return nil, fmt.Errorf("tart run failed (%w): %s", err, strings.TrimSpace(string(out)))
	}

	// 4. Bootstrap runner via tart exec
	spec.Arch = arch
	spec.Platform = scheduling.PlatformMacOS
	g := macGuestScript{
		Name:   name,
		Home:   "/Users/admin",
		Spec:   spec,
		Finish: "sudo shutdown -h now || true",
	}
	if out, err := t.executor.Run(ctx, "tart", "exec", name, "bash", "-c", g.detached()); err != nil {
		_, _ = t.executor.Run(ctx, "tart", "stop", name)
		_, _ = t.executor.Run(ctx, "tart", "delete", name)
		return nil, fmt.Errorf("runner bootstrap failed in Tart VM %s (%w): %s", name, err, strings.TrimSpace(string(out)))
	}

	now := time.Now().UTC().Format(time.RFC3339)
	info := state.RunnerInfo{
		ID:         name,
		Name:       name,
		Status:     "running",
		State:      "running",
		TargetRepo: spec.Repo,
		TargetArch: arch,
		Backend:    KindTart,
		Platform:   scheduling.PlatformMacOS,
		CreatedAt:  &now,
	}
	if t.store != nil {
		t.store.Register(info)
	}
	return &info, nil
}

// ListRunners lists RunZero Tart VMs from `tart list --format json`.
func (t *TartDriver) ListRunners(ctx context.Context) ([]state.RunnerInfo, error) {
	out, err := t.executor.Run(ctx, "tart", "list", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("tart list failed (%w): %s", err, strings.TrimSpace(string(out)))
	}
	var listing []struct {
		Name    string `json:"Name"`
		Running bool   `json:"Running"`
		State   string `json:"State"`
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		return nil, fmt.Errorf("failed parsing tart list: %w", err)
	}

	known := storeByName(t.store)
	var runners []state.RunnerInfo
	for _, vm := range listing {
		if !strings.HasPrefix(vm.Name, "runzero-") {
			continue
		}
		status := "stopped"
		if vm.Running || strings.ToLower(vm.State) == "running" {
			status = "running"
		}
		r := orbstackRunnerFromName(vm.Name)
		r.Backend = KindTart
		r.Platform = scheduling.PlatformMacOS
		r.Status = status
		r.State = status
		applyKnown(&r, known)
		runners = append(runners, r)
	}
	return runners, nil
}

// StopRunner stops and deletes a Tart runner VM.
func (t *TartDriver) StopRunner(ctx context.Context, runnerID string) error {
	name := resolveMachineName(t.store, runnerID)
	_, _ = t.executor.Run(ctx, "tart", "stop", name)
	if out, err := t.executor.Run(ctx, "tart", "delete", name); err != nil {
		return fmt.Errorf("tart delete failed (%w): %s", err, strings.TrimSpace(string(out)))
	}
	if t.store != nil {
		t.store.Unregister(runnerID)
		t.store.Unregister(name)
	}
	return nil
}

// RunnerLogs retrieves log output from the VM's setup log.
func (t *TartDriver) RunnerLogs(ctx context.Context, id string, tail int) (string, error) {
	name := resolveMachineName(t.store, id)
	if tail <= 0 {
		tail = 50
	}
	out, err := t.executor.Run(ctx, "tart", "exec", name, "tail", "-n", fmt.Sprintf("%d", tail), "/Users/admin/runzero-setup.log")
	if err != nil {
		return "", fmt.Errorf("failed getting tart logs for %s: %w", name, err)
	}
	return string(out), nil
}

// CleanupAll stops and deletes every RunZero Tart VM.
func (t *TartDriver) CleanupAll(ctx context.Context) error {
	return cleanupAll(ctx, t)
}

// macGuestScript formats the runner bootstrap commands for a macOS guest.
type macGuestScript struct {
	Name   string
	Home   string
	Spec   RunnerSpec
	Finish string
}

func (g macGuestScript) script() string {
	tarball := fmt.Sprintf("actions-runner-osx-arm64-%s.tar.gz", RunnerVersion)
	var b strings.Builder
	fmt.Fprintf(&b, "set -e\nexport HOME=%s\n", shellQuote(g.Home))
	keys := make([]string, 0, len(g.Spec.Env))
	for k := range g.Spec.Env {
		if envName.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(g.Spec.Env[k]))
	}
	fmt.Fprintf(&b, `mkdir -p %[1]s/actions-runner && cd %[1]s/actions-runner
if [ ! -f ./config.sh ]; then
  curl -fsSL -O %[2]s
  tar xzf %[3]s && rm %[3]s
fi
./config.sh --unattended --ephemeral --replace --url %[4]s --token %[5]s --name %[6]s --labels %[7]s --work _work
timeout 6h ./run.sh || true
%[8]s
`,
		shellQuote(g.Home),
		shellQuote(fmt.Sprintf("https://github.com/actions/runner/releases/download/v%s/%s", RunnerVersion, tarball)),
		shellQuote(tarball),
		shellQuote("https://github.com/"+g.Spec.Repo),
		shellQuote(g.Spec.Token),
		shellQuote(g.Name),
		shellQuote(runnerLabels(g.Spec)),
		g.Finish)
	return b.String()
}

func (g macGuestScript) detached() string {
	return fmt.Sprintf("mkdir -p %[1]s && setsid nohup bash -c %[2]s > %[1]s/runzero-setup.log 2>&1 < /dev/null &",
		shellQuote(g.Home), shellQuote(g.script()))
}

func sanitizeMountName(guestPath string) string {
	p := strings.Trim(guestPath, "/")
	p = strings.ReplaceAll(p, "/", "-")
	if p == "" {
		return "data"
	}
	return p
}
