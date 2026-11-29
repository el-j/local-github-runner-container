package driver

import (
	"context"
	"fmt"
	"strings"

	"github.com/el-j/run-zero/pkg/scheduling"
	"github.com/el-j/run-zero/pkg/state"
)

// Router delegates runner provisioning to platform-specific drivers (Linux, macOS, Windows).
type Router struct {
	dockerDriver  RunnerDriver
	vmDriver      RunnerDriver
	macosDriver   RunnerDriver
	windowsDriver RunnerDriver
	defaultMode   string
	autoRouteVM   bool
	store         *InstanceStore
}

// NewRouter creates a hybrid backend driver router for Linux.
func NewRouter(dockerDriver, vmDriver RunnerDriver, defaultMode string, autoRouteVM bool, store *InstanceStore) *Router {
	if defaultMode == "" {
		defaultMode = "auto"
	}
	return &Router{
		dockerDriver: dockerDriver,
		vmDriver:     vmDriver,
		defaultMode:  strings.ToLower(defaultMode),
		autoRouteVM:  autoRouteVM,
		store:        store,
	}
}

// NewPlatformRouter creates a router with drivers per operating system platform.
func NewPlatformRouter(dockerDriver, vmDriver, macosDriver, windowsDriver RunnerDriver, defaultMode string, autoRouteVM bool, store *InstanceStore) *Router {
	r := NewRouter(dockerDriver, vmDriver, defaultMode, autoRouteVM, store)
	r.macosDriver = macosDriver
	r.windowsDriver = windowsDriver
	return r
}

// SetMacOSDriver sets the driver for macOS jobs.
func (r *Router) SetMacOSDriver(d RunnerDriver) {
	r.macosDriver = d
}

// SetWindowsDriver sets the driver for Windows jobs.
func (r *Router) SetWindowsDriver(d RunnerDriver) {
	r.windowsDriver = d
}

// MacOSDriver returns the driver for macOS jobs, or nil if none.
func (r *Router) MacOSDriver() RunnerDriver {
	return r.macosDriver
}

// WindowsDriver returns the driver for Windows jobs, or nil if none.
func (r *Router) WindowsDriver() RunnerDriver {
	return r.windowsDriver
}

// PlatformDrivers returns a map of platforms to their configured driver names.
func (r *Router) PlatformDrivers() map[string]string {
	res := make(map[string]string)
	if r.dockerDriver != nil || r.vmDriver != nil {
		var parts []string
		if r.dockerDriver != nil {
			parts = append(parts, r.dockerDriver.Backend())
		}
		if r.vmDriver != nil {
			parts = append(parts, r.vmDriver.Backend())
		}
		res[scheduling.PlatformLinux] = strings.Join(parts, ",")
	}
	if r.macosDriver != nil {
		res[scheduling.PlatformMacOS] = r.macosDriver.Backend()
	}
	if r.windowsDriver != nil {
		res[scheduling.PlatformWindows] = r.windowsDriver.Backend()
	}
	return res
}

func driverSupports(d RunnerDriver, platform, arch string) bool {
	if d == nil {
		return false
	}
	if pp, ok := d.(PlatformProvider); ok {
		return pp.Supports(platform, arch)
	}
	return true
}

// Supports reports whether the router has a configured driver capable of serving the platform and arch.
func (r *Router) Supports(platform, arch string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p == "" {
		p = scheduling.PlatformLinux
	}
	switch p {
	case scheduling.PlatformMacOS:
		return driverSupports(r.macosDriver, platform, arch)
	case scheduling.PlatformWindows:
		return driverSupports(r.windowsDriver, platform, arch)
	case scheduling.PlatformLinux:
		return driverSupports(r.dockerDriver, platform, arch) || driverSupports(r.vmDriver, platform, arch)
	default:
		return false
	}
}

// SupportedPlatforms returns the list of platforms for which drivers are configured.
func (r *Router) SupportedPlatforms() []string {
	var list []string
	if r.dockerDriver != nil || r.vmDriver != nil {
		list = append(list, scheduling.PlatformLinux)
	}
	if r.macosDriver != nil {
		list = append(list, scheduling.PlatformMacOS)
	}
	if r.windowsDriver != nil {
		list = append(list, scheduling.PlatformWindows)
	}
	return list
}

// Backend returns the router mode.
func (r *Router) Backend() string {
	return r.defaultMode
}

func isVMTriggerLabel(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	switch l {
	case "vm", "orb", "orbstack", "linux-vm", "e2e", "browser", "playwright", "cypress",
		"selenium", "lighthouse", "systemd", "gui", "unconfined", "postgres", "mysql",
		"redis", "db", "database", "integration", "service", "services", "dind",
		"android", "android-emulator":
		return true
	}
	return false
}

// SelectDriver chooses the appropriate driver for a given runner spec.
func (r *Router) SelectDriver(spec RunnerSpec) RunnerDriver {
	platform := strings.ToLower(strings.TrimSpace(spec.Platform))
	if platform == "" {
		platform = scheduling.JobPlatform(spec.Labels)
	}

	switch platform {
	case scheduling.PlatformMacOS:
		return r.macosDriver
	case scheduling.PlatformWindows:
		return r.windowsDriver
	case scheduling.PlatformLinux:
		return r.selectLinuxDriver(spec)
	default:
		return nil
	}
}

func (r *Router) selectLinuxDriver(spec RunnerSpec) RunnerDriver {
	switch BackendKind(spec.Backend) {
	case KindOrbStack, KindWSL2, KindMultipass, "vm":
		if r.vmDriver != nil {
			return r.vmDriver
		}
	case KindDocker:
		if r.dockerDriver != nil {
			return r.dockerDriver
		}
	}

	if r.autoRouteVM && r.vmDriver != nil {
		for _, lbl := range spec.Labels {
			if isVMTriggerLabel(lbl) {
				return r.vmDriver
			}
		}
	}

	if IsVMBackend(r.defaultMode) && r.vmDriver != nil {
		return r.vmDriver
	}

	if r.dockerDriver != nil {
		return r.dockerDriver
	}
	return r.vmDriver
}

// SpawnRunner delegates execution to the selected driver.
func (r *Router) SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error) {
	d := r.SelectDriver(spec)
	if d == nil {
		platform := spec.Platform
		if platform == "" {
			platform = scheduling.JobPlatform(spec.Labels)
		}
		return nil, fmt.Errorf("no driver configured for platform %s", platform)
	}
	info, err := d.SpawnRunner(ctx, spec)
	if err == nil && info != nil {
		if info.Platform == "" {
			info.Platform = spec.Platform
			if info.Platform == "" {
				info.Platform = scheduling.JobPlatform(spec.Labels)
			}
		}
		if r.store != nil {
			r.store.Register(*info)
		}
	}
	return info, err
}

// ListRunners combines runners discovered across all configured drivers.
func (r *Router) ListRunners(ctx context.Context) ([]state.RunnerInfo, error) {
	var results []state.RunnerInfo

	for _, d := range []RunnerDriver{r.dockerDriver, r.vmDriver, r.macosDriver, r.windowsDriver} {
		if d == nil {
			continue
		}
		runners, err := d.ListRunners(ctx)
		if err == nil {
			for _, dr := range runners {
				if r.store != nil {
					r.store.Register(dr)
				}
			}
			results = append(results, runners...)
		}
	}

	return results, nil
}

// StopRunner attempts stopping the runner in the corresponding driver.
func (r *Router) StopRunner(ctx context.Context, runnerID string) error {
	if owner := r.ownerFromStore(runnerID); owner != nil {
		return owner.StopRunner(ctx, runnerID)
	}

	var dErr error
	if r.dockerDriver != nil {
		if dErr = r.dockerDriver.StopRunner(ctx, runnerID); dErr == nil {
			return nil
		}
	}
	if r.vmDriver != nil {
		if vErr := r.vmDriver.StopRunner(ctx, runnerID); vErr == nil {
			return nil
		} else if dErr != nil {
			return fmt.Errorf("docker stop failed (%w); vm stop failed: %v", dErr, vErr)
		} else {
			return vErr
		}
	}
	if r.macosDriver != nil {
		if mErr := r.macosDriver.StopRunner(ctx, runnerID); mErr == nil {
			return nil
		} else if dErr != nil {
			return fmt.Errorf("docker stop failed (%w); macos stop failed: %v", dErr, mErr)
		} else {
			return mErr
		}
	}
	if r.windowsDriver != nil {
		if wErr := r.windowsDriver.StopRunner(ctx, runnerID); wErr == nil {
			return nil
		} else if dErr != nil {
			return fmt.Errorf("docker stop failed (%w); windows stop failed: %v", dErr, wErr)
		} else {
			return wErr
		}
	}
	return dErr
}

func containsDriver(list []RunnerDriver, target RunnerDriver) bool {
	for _, d := range list {
		if d == target {
			return true
		}
	}
	return false
}

// RunnerLogs returns a runner's recent output from whichever driver owns it, so
// PruneFinished can retain logs when the daemon runs through the Router. It
// tries the backend recorded in the store first, then every driver that can
// return logs.
func (r *Router) RunnerLogs(ctx context.Context, runnerID string, tail int) (string, error) {
	var ordered []RunnerDriver
	if r.store != nil {
		if info, ok := r.store.Get(runnerID); ok {
			if d := r.driverFor(info.Backend); d != nil {
				ordered = append(ordered, d)
			}
		}
	}
	for _, d := range []RunnerDriver{r.dockerDriver, r.vmDriver, r.macosDriver, r.windowsDriver} {
		if d != nil && !containsDriver(ordered, d) {
			ordered = append(ordered, d)
		}
	}

	lastErr := fmt.Errorf("no driver can return logs for runner %s", runnerID)
	for _, d := range ordered {
		provider, ok := d.(LogProvider)
		if !ok || d == nil {
			continue
		}
		out, err := provider.RunnerLogs(ctx, runnerID, tail)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	return "", lastErr
}

// CleanupAll cleans up runners in all configured drivers.
func (r *Router) CleanupAll(ctx context.Context) error {
	var firstErr error
	for _, d := range []RunnerDriver{r.dockerDriver, r.vmDriver, r.macosDriver, r.windowsDriver} {
		if d == nil {
			continue
		}
		if err := d.CleanupAll(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ownerFromStore returns the driver recorded for runnerID (matched by ID or
// name), or nil when the store does not know it.
func (r *Router) ownerFromStore(runnerID string) RunnerDriver {
	if r.store == nil {
		return nil
	}
	for _, info := range r.store.List() {
		if info.Name != runnerID && info.ID != runnerID {
			continue
		}
		if d := r.driverFor(info.Backend); d != nil {
			return d
		}
	}
	return nil
}

func (r *Router) driverFor(backend string) RunnerDriver {
	b := strings.ToLower(backend)
	switch {
	case (b == "orbstack" || b == "wsl2" || b == "multipass" || b == "vm") && r.vmDriver != nil:
		return r.vmDriver
	case (b == "docker" || b == "container") && r.dockerDriver != nil:
		return r.dockerDriver
	case (b == "tart" || b == "macos" || b == "macos-vm") && r.macosDriver != nil:
		return r.macosDriver
	case (b == "windows" || b == "windows-vm" || b == "utm" || b == "qemu") && r.windowsDriver != nil:
		return r.windowsDriver
	}
	return nil
}
