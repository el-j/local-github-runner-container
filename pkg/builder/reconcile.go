package builder

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"
)

// The bridge may still be starting when the autoscaler boots; VM status is
// re-inspected this many times before golden VMs are treated as unavailable.
var (
	reconcileVMRetries    = 3
	reconcileVMRetryDelay = 5 * time.Second
)

// PlanStartupBuilds returns the images that need building, in order: missing
// before stale, containers before VMs (minutes vs. tens of minutes), host arch
// before the other. Unavailable images (golden VMs without OrbStack) and arches
// excluded by runnerArch ("both", "arm64", "amd64") are skipped.
func PlanStartupBuilds(st ImagesStatusResponse, runnerArch, hostArch string) []ImageBuildItem {
	var items []ImageBuildItem
	add := func(imgs []InfrastructureImageStatus, kind string) {
		for _, im := range imgs {
			if runnerArch != "" && runnerArch != "both" && runnerArch != "all" && im.Arch != runnerArch {
				continue
			}
			switch im.Status {
			case "missing", string(StatusStale):
				items = append(items, ImageBuildItem{Kind: kind, Arch: im.Arch, Reason: im.Status})
			}
		}
	}
	add(st.ContainerImages, "container")
	add(st.VMImages, "vm")

	rank := func(it ImageBuildItem) int {
		r := 0
		if it.Reason != "missing" {
			r += 4
		}
		if it.Kind != "container" {
			r += 2
		}
		if it.Arch != hostArch {
			r++
		}
		return r
	}
	sort.SliceStable(items, func(i, j int) bool { return rank(items[i]) < rank(items[j]) })
	return items
}

// ReconcileOnStartup inspects all runner images and starts one build (trigger
// "startup") for those missing or stale. It returns (nil, nil) when nothing
// needs building or a build is already running.
func (m *BuildManager) ReconcileOnStartup(ctx context.Context, ins *ImageInspector, runnerArch string) (*ImageBuildProgress, error) {
	if active := m.GetActiveBuild(); active != nil && active.Status == string(StatusBuilding) {
		return nil, nil
	}

	st, known := ins.InspectWithVMKnown(ctx)
	for i := 0; !known && i < reconcileVMRetries; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(reconcileVMRetryDelay):
		}
		st, known = ins.InspectWithVMKnown(ctx)
	}

	items := PlanStartupBuilds(st, runnerArch, runtime.GOARCH)
	if len(items) == 0 {
		m.appendLog("[BUILD] Startup check: all runner images up to date")
		return nil, nil
	}
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = fmt.Sprintf("%s/%s (%s)", it.Kind, it.Arch, it.Reason)
	}
	m.appendLog(fmt.Sprintf("[BUILD] Startup check: %d image(s) to build: %s", len(items), strings.Join(names, ", ")))

	p, err := m.TriggerBuild(ctx, ImageBuildRequest{Items: items, Trigger: "startup"})
	if err != nil && strings.Contains(err.Error(), "already in progress") {
		return nil, nil
	}
	return p, err
}
