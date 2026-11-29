package driver

import (
	"context"

	"github.com/el-j/run-zero/pkg/state"
)

// RunnerSpec defines configuration for launching an ephemeral runner instance.
type RunnerSpec struct {
	ID           string
	Name         string
	Repo         string
	Platform     string
	Arch         string
	Backend      string
	JobName      string
	JobID        *int64
	RunID        *int64
	WorkflowName *string
	CPUs         int
	MemoryMB     int
	Labels       []string
	Token        string
	CacheDir     string
	Mounts       map[string]string
	Env          map[string]string
	Network      string
	ImageName    string
	// Proxies points the runner's package managers at the host's caching
	// proxies (PROXIES_ENABLED); used by stock VM guests.
	Proxies bool
}

// PlatformProvider reports which platforms and architectures a driver can serve.
type PlatformProvider interface {
	Supports(platform, arch string) bool
	SupportedPlatforms() []string
}

// RunnerDriver abstracts ephemeral runner lifecycle across container and hypervisor backends.
type RunnerDriver interface {
	Backend() string
	SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error)
	ListRunners(ctx context.Context) ([]state.RunnerInfo, error)
	StopRunner(ctx context.Context, runnerID string) error
	CleanupAll(ctx context.Context) error
}
