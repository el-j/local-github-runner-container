package driver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/el-j/run-zero/pkg/scheduling"
	"github.com/el-j/run-zero/pkg/state"
)

// Windows hypervisor CLI constants.
const (
	HypervisorUTM       = "utmctl"
	HypervisorParallels = "prlctl"
)

// WindowsDriver manages ephemeral Windows runners (Windows 11 ARM64 on Apple Silicon,
// x64 on x64 hosts) using utmctl or prlctl.
type WindowsDriver struct {
	executor   CmdExecutor
	store      *InstanceStore
	baseImage  string
	hypervisor string
	hostArch   string
}

// NewWindowsDriver creates a Windows VM runner driver.
func NewWindowsDriver(executor CmdExecutor, store *InstanceStore, baseImage, hypervisor string) *WindowsDriver {
	if executor == nil {
		executor = &OSExecutor{}
	}
	if baseImage == "" {
		baseImage = "runzero-windows-base"
	}
	if hypervisor == "" {
		hypervisor = detectWindowsHypervisor(executor)
	}
	return &WindowsDriver{
		executor:   executor,
		store:      store,
		baseImage:  baseImage,
		hypervisor: hypervisor,
		hostArch:   hostArch(),
	}
}

// detectWindowsHypervisor inspects PATH to determine which Windows hypervisor CLI is available.
func detectWindowsHypervisor(executor CmdExecutor) string {
	if executor != nil {
		if _, err := executor.LookPath("prlctl"); err == nil {
			return HypervisorParallels
		}
		if _, err := executor.LookPath("utmctl"); err == nil {
			return HypervisorUTM
		}
	}
	return HypervisorUTM
}

// Backend returns the hypervisor backend name.
func (w *WindowsDriver) Backend() string {
	if w.hypervisor != "" {
		return w.hypervisor
	}
	return "windows-vm"
}

// Supports reports whether the Windows driver supports the target platform and arch.
// On Apple Silicon hosts, Windows 11 ARM64 builds both arm64 and x64 (via MSVC cross tools).
func (w *WindowsDriver) Supports(platform, arch string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p != "" && p != scheduling.PlatformWindows {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(arch))
	if a != "" && a != "both" && a != "arm64" && a != "aarch64" && a != "amd64" && a != "x64" && a != "x86_64" {
		return false
	}
	return true
}

// SupportedPlatforms returns the platforms Windows driver supports.
func (w *WindowsDriver) SupportedPlatforms() []string {
	return []string{scheduling.PlatformWindows}
}

// validateSpec checks architecture and platform requirements for Windows VMs.
func (w *WindowsDriver) validateSpec(spec RunnerSpec) (string, error) {
	platform := strings.ToLower(strings.TrimSpace(spec.Platform))
	if platform != "" && platform != scheduling.PlatformWindows {
		return "", fmt.Errorf("windows driver only runs Windows guests, requested %s", platform)
	}
	rawArch := strings.ToLower(strings.TrimSpace(spec.Arch))
	if rawArch != "" && rawArch != "both" && rawArch != "arm64" && rawArch != "aarch64" && rawArch != "amd64" && rawArch != "x64" && rawArch != "x86_64" {
		return "", fmt.Errorf("windows driver only supports arm64 and amd64/x64, not %s", spec.Arch)
	}
	arch := "arm64"
	if rawArch != "" && rawArch != "both" {
		arch = normalizeArch(rawArch)
	}
	return arch, nil
}

// cloneBase clones the base image for the given hypervisor.
func (w *WindowsDriver) cloneBase(ctx context.Context, base, name string) error {
	if w.hypervisor == HypervisorParallels {
		if out, err := w.executor.Run(ctx, "prlctl", "clone", base, "--name", name); err != nil {
			return fmt.Errorf("prlctl clone failed (%w): %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if out, err := w.executor.Run(ctx, "utmctl", "clone", base, "--name", name); err != nil {
		return fmt.Errorf("utmctl clone failed (%w): %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startVM boots the cloned VM.
func (w *WindowsDriver) startVM(ctx context.Context, name string) error {
	if w.hypervisor == HypervisorParallels {
		if out, err := w.executor.Run(ctx, "prlctl", "start", name); err != nil {
			_, _ = w.executor.Run(ctx, "prlctl", "delete", name)
			return fmt.Errorf("prlctl start failed (%w): %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if out, err := w.executor.Run(ctx, "utmctl", "start", name); err != nil {
		_, _ = w.executor.Run(ctx, "utmctl", "delete", name)
		return fmt.Errorf("utmctl start failed (%w): %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// setHardware configures CPU and RAM for Parallels VMs.
func (w *WindowsDriver) setHardware(ctx context.Context, name string, cpus, mem int) error {
	if w.hypervisor != HypervisorParallels {
		return nil
	}
	if out, err := w.executor.Run(ctx, "prlctl", "set", name, "--cpus", fmt.Sprintf("%d", cpus), "--memsize", fmt.Sprintf("%d", mem)); err != nil {
		_, _ = w.executor.Run(ctx, "prlctl", "delete", name)
		return fmt.Errorf("prlctl set failed (%w): %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SpawnRunner clones, sizes, boots, and registers an ephemeral Windows runner.
func (w *WindowsDriver) SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error) {
	arch, err := w.validateSpec(spec)
	if err != nil {
		return nil, err
	}

	name := spec.Name
	if name == "" {
		name = fmt.Sprintf("runzero-%s", spec.ID)
	}
	name = orbstackMachineName(name)

	base := w.baseImage
	if spec.ImageName != "" {
		base = spec.ImageName
	}

	// 1. Clone base VM
	if err := w.cloneBase(ctx, base, name); err != nil {
		return nil, err
	}

	// 2. Hardware sizing
	cpus, mem := spec.CPUs, spec.MemoryMB
	if cpus <= 0 {
		cpus = 4
	}
	if mem <= 0 {
		mem = 8192
	}
	if err := w.setHardware(ctx, name, cpus, mem); err != nil {
		return nil, err
	}

	// 3. Start VM
	if err := w.startVM(ctx, name); err != nil {
		return nil, err
	}

	// 4. Bootstrap runner in Windows guest if prlctl exec is available
	spec.Arch = arch
	spec.Platform = scheduling.PlatformWindows
	if w.hypervisor == HypervisorParallels {
		script := winGuestScript(spec, name)
		if out, err := w.executor.Run(ctx, "prlctl", "exec", name, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script); err != nil {
			_, _ = w.executor.Run(ctx, "prlctl", "stop", name, "--kill")
			_, _ = w.executor.Run(ctx, "prlctl", "delete", name)
			return nil, fmt.Errorf("runner bootstrap failed in Windows VM %s (%w): %s", name, err, strings.TrimSpace(string(out)))
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	info := state.RunnerInfo{
		ID:         name,
		Name:       name,
		Status:     "running",
		State:      "running",
		TargetRepo: spec.Repo,
		TargetArch: arch,
		Backend:    w.Backend(),
		Platform:   scheduling.PlatformWindows,
		CreatedAt:  &now,
	}
	if w.store != nil {
		w.store.Register(info)
	}
	return &info, nil
}

// ListRunners lists RunZero Windows VMs.
func (w *WindowsDriver) ListRunners(ctx context.Context) ([]state.RunnerInfo, error) {
	var (
		out []byte
		err error
	)
	if w.hypervisor == HypervisorParallels {
		out, err = w.executor.Run(ctx, "prlctl", "list", "-a")
	} else {
		out, err = w.executor.Run(ctx, "utmctl", "list")
	}
	if err != nil {
		return nil, fmt.Errorf("%s list failed (%w): %s", w.hypervisor, err, strings.TrimSpace(string(out)))
	}

	known := storeByName(w.store)
	var runners []state.RunnerInfo
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.Contains(trimmed, "runzero-") {
			continue
		}
		fields := strings.Fields(trimmed)
		var vmName string
		status := "running"
		for _, f := range fields {
			if strings.HasPrefix(f, "runzero-") {
				vmName = f
			}
			if strings.EqualFold(f, "stopped") || strings.EqualFold(f, "suspended") {
				status = "stopped"
			}
		}
		if vmName == "" {
			continue
		}
		r := orbstackRunnerFromName(vmName)
		r.Backend = w.Backend()
		r.Platform = scheduling.PlatformWindows
		r.Status = status
		r.State = status
		applyKnown(&r, known)
		runners = append(runners, r)
	}
	return runners, nil
}

// StopRunner stops and deletes a Windows VM runner.
func (w *WindowsDriver) StopRunner(ctx context.Context, runnerID string) error {
	name := resolveMachineName(w.store, runnerID)
	if w.hypervisor == HypervisorParallels {
		_, _ = w.executor.Run(ctx, "prlctl", "stop", name, "--kill")
		if out, err := w.executor.Run(ctx, "prlctl", "delete", name); err != nil {
			return fmt.Errorf("prlctl delete failed (%w): %s", err, strings.TrimSpace(string(out)))
		}
	} else {
		_, _ = w.executor.Run(ctx, "utmctl", "stop", name)
		if out, err := w.executor.Run(ctx, "utmctl", "delete", name); err != nil {
			return fmt.Errorf("utmctl delete failed (%w): %s", err, strings.TrimSpace(string(out)))
		}
	}
	if w.store != nil {
		w.store.Unregister(runnerID)
		w.store.Unregister(name)
	}
	return nil
}

// RunnerLogs fetches runner log output from Windows guest.
func (w *WindowsDriver) RunnerLogs(ctx context.Context, id string, tail int) (string, error) {
	name := resolveMachineName(w.store, id)
	if tail <= 0 {
		tail = 50
	}
	if w.hypervisor == HypervisorParallels {
		cmd := fmt.Sprintf("Get-Content C:\\actions-runner\\_diag\\Runner_*.log -Tail %d -ErrorAction SilentlyContinue", tail)
		out, err := w.executor.Run(ctx, "prlctl", "exec", name, "powershell", "-NoProfile", "-Command", cmd)
		if err != nil {
			return "", fmt.Errorf("failed getting windows runner logs for %s: %w", name, err)
		}
		return string(out), nil
	}
	return "", nil
}

// CleanupAll stops and removes all RunZero Windows VMs.
func (w *WindowsDriver) CleanupAll(ctx context.Context) error {
	return cleanupAll(ctx, w)
}

// winGuestScript formats the PowerShell runner registration and execution script.
func winGuestScript(spec RunnerSpec, name string) string {
	var b strings.Builder
	keys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		if envName.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "$env:%s=\"%s\"; ", k, spec.Env[k])
	}
	labels := runnerLabels(spec)
	fmt.Fprintf(&b, "Set-Location C:\\actions-runner; .\\config.cmd --unattended --ephemeral --replace --url https://github.com/%s --token %s --name %s --labels %s --work _work; .\\run.cmd; Stop-Computer -Force",
		spec.Repo, spec.Token, name, labels)
	return b.String()
}
