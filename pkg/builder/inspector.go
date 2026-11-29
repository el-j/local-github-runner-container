package builder

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/el-j/run-zero/pkg/driver"
)

// ImageInspector inspects infrastructure readiness for VMs and runner containers.
type ImageInspector struct {
	gb        *GoldenBuilder
	exec      driver.CmdExecutor
	dockerDir string
}

// NewImageInspector creates a new inspector instance.
func NewImageInspector(gb *GoldenBuilder, exec driver.CmdExecutor) *ImageInspector {
	if exec == nil {
		exec = &driver.OSExecutor{}
	}
	if gb == nil {
		stateDir := os.Getenv("RUNZERO_STATE_DIR")
		if stateDir == "" {
			stateDir = ".runzero-state"
		}
		if _, err := os.Stat(stateDir); err != nil {
			_ = os.MkdirAll(stateDir, 0755)
		}
		provisionScript := os.Getenv("PROVISION_SCRIPT")
		if provisionScript == "" {
			provisionScript = "docker/provision-toolchain.sh"
		}
		gb = NewGoldenBuilder(Config{
			Distro:              "ubuntu:noble",
			RunnerVersion:       DefaultRunnerVersion,
			StateDir:            stateDir,
			ProvisionScriptPath: provisionScript,
		}, exec)
	}
	return &ImageInspector{
		gb:        gb,
		exec:      exec,
		dockerDir: findDockerDir(),
	}
}

// allImagesReady reports whether every image in every group is ready.
func allImagesReady(groups ...[]InfrastructureImageStatus) bool {
	for _, group := range groups {
		for _, img := range group {
			if img.Status != string(StatusReady) && img.Status != string(StatusUnavailable) {
				return false
			}
		}
	}
	return true
}

// Inspect collects readiness information for both VM bases and Docker runner containers.
func (ins *ImageInspector) Inspect(ctx context.Context) ImagesStatusResponse {
	resp, _ := ins.InspectWithVMKnown(ctx)
	return resp
}

// InspectWithVMKnown is Inspect plus whether the VM status came from a real
// source (local orbctl or the host bridge). When it is false the VMs are
// reported as unavailable: OrbStack is absent or the bridge is unreachable.
func (ins *ImageInspector) InspectWithVMKnown(ctx context.Context) (ImagesStatusResponse, bool) {
	vmImages, known := ins.inspectVMs(ctx)
	containerImages := ins.inspectContainers(ctx)

	return ImagesStatusResponse{
		VMImages:        vmImages,
		ContainerImages: containerImages,
		AllReady:        allImagesReady(vmImages, containerImages),
	}, known
}

func (ins *ImageInspector) inspectVMs(ctx context.Context) ([]InfrastructureImageStatus, bool) {
	arches := []string{"arm64", "amd64"}
	vms, err := ins.gb.ListVMs(ctx)
	if err != nil {
		if bridgeURL := os.Getenv("HOST_VM_BRIDGE_URL"); bridgeURL != "" && bridgeURL != "none" {
			if bridgeVMs := ins.fetchVMsFromBridge(ctx, bridgeURL); len(bridgeVMs) > 0 {
				return bridgeVMs, !allUnavailable(bridgeVMs)
			}
		}
		return unavailableVMs(ins.gb, arches), false
	}
	vmSet := make(map[string]bool)
	for _, v := range vms {
		vmSet[v] = true
	}

	results := make([]InfrastructureImageStatus, 0, len(arches))
	for _, arch := range arches {
		name := ins.gb.BaseImageName(arch)
		exists := vmSet[name]
		isStale := false
		status := "missing"
		version := ""

		if exists {
			isStale = ins.gb.IsStale(arch)
			if isStale {
				status = string(StatusStale)
			} else {
				status = string(StatusReady)
			}
			if data, err := os.ReadFile(ins.gb.StampPath(arch)); err == nil {
				version = strings.TrimSpace(string(data))
			}
		}

		results = append(results, InfrastructureImageStatus{
			ID:      name,
			Name:    name,
			Kind:    "orbstack-vm",
			Arch:    arch,
			Exists:  exists,
			IsStale: isStale,
			Version: version,
			Status:  status,
		})
	}
	return results, true
}

// unavailableVMs reports every golden VM as unavailable on this host.
func unavailableVMs(gb *GoldenBuilder, arches []string) []InfrastructureImageStatus {
	results := make([]InfrastructureImageStatus, 0, len(arches))
	for _, arch := range arches {
		name := gb.BaseImageName(arch)
		results = append(results, InfrastructureImageStatus{
			ID:     name,
			Name:   name,
			Kind:   "orbstack-vm",
			Arch:   arch,
			Status: string(StatusUnavailable),
		})
	}
	return results
}

// allUnavailable reports whether every image is unavailable (a bridge on a host
// without OrbStack).
func allUnavailable(imgs []InfrastructureImageStatus) bool {
	for _, img := range imgs {
		if img.Status != string(StatusUnavailable) {
			return false
		}
	}
	return true
}

func (ins *ImageInspector) inspectContainers(ctx context.Context) []InfrastructureImageStatus {
	arches := []string{"arm64", "amd64"}
	out, err := ins.exec.Run(ctx, "docker", "images", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}|{{.Size}}|{{.CreatedAt}}")
	if err != nil {
		// Docker unreachable: the images' state is unknown, not "missing".
		results := make([]InfrastructureImageStatus, 0, len(arches))
		for _, arch := range arches {
			tag := "local-github-runner:" + arch
			results = append(results, InfrastructureImageStatus{
				ID: tag, Name: tag, Kind: "docker-container", Arch: arch, Status: string(StatusUnavailable),
			})
		}
		return results
	}
	found := make(map[string]struct {
		id        string
		sizeHuman string
		createdAt string
	})

	if err == nil {
		lines := strings.Split(string(out), "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.Split(line, "|")
			if len(parts) >= 4 {
				repoTag := parts[0]
				found[repoTag] = struct {
					id        string
					sizeHuman string
					createdAt string
				}{
					id:        parts[1],
					sizeHuman: parts[2],
					createdAt: parts[3],
				}
			}
		}
	}

	// An unknown context hash (build context not reachable) keeps today's
	// behaviour: existing images count as fresh rather than stale on every boot.
	wantHash, hashErr := ContextHash(ins.dockerDir)

	results := make([]InfrastructureImageStatus, 0, len(arches))
	for _, arch := range arches {
		tag := "local-github-runner:" + arch
		data, exists := found[tag]
		status := "missing"
		isStale := false
		if exists {
			status = string(StatusReady)
			if hashErr == nil && ins.imageContextHash(ctx, tag) != wantHash {
				isStale = true
				status = string(StatusStale)
			}
		}

		results = append(results, InfrastructureImageStatus{
			ID:        tag,
			Name:      tag,
			Kind:      "docker-container",
			Arch:      arch,
			Exists:    exists,
			IsStale:   isStale,
			SizeHuman: data.sizeHuman,
			CreatedAt: data.createdAt,
			Status:    status,
		})
	}
	return results
}

// imageContextHash returns the context-hash label of a local image ("" when
// absent or on error).
func (ins *ImageInspector) imageContextHash(ctx context.Context, tag string) string {
	out, err := ins.exec.Run(ctx, "docker", "image", "inspect", "--format",
		`{{ index .Config.Labels "`+ContextHashLabel+`" }}`, tag)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// bridgeStatusTimeout bounds the VM image status request to the host bridge.
var bridgeStatusTimeout = 5 * time.Second

func (ins *ImageInspector) fetchVMsFromBridge(ctx context.Context, bridgeURL string) []InfrastructureImageStatus {
	reqURL := strings.TrimSuffix(bridgeURL, "/") + "/api/images"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil
	}
	if token := os.Getenv("RUNZERO_BRIDGE_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: bridgeStatusTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var data ImagesStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil
	}
	return data.VMImages
}
