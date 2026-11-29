package builder

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

// noOrbStackExec fails every orbctl call (OrbStack not installed) and reports
// both runner container images as present.
func noOrbStackExec() *mockExecutor {
	return &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "orbctl" {
				return nil, errors.New("exec: \"orbctl\": executable file not found in $PATH")
			}
			if name == "docker" && len(args) > 0 && args[0] == "images" {
				return []byte("local-github-runner:arm64|img1|1GB|2026-10-10\nlocal-github-runner:amd64|img2|1GB|2026-10-10\n"), nil
			}
			return nil, nil
		},
	}
}

func assertVMsUnavailable(t *testing.T, resp ImagesStatusResponse, known bool) {
	t.Helper()
	if known {
		t.Error("expected VM status to be unknown (known=false)")
	}
	if len(resp.VMImages) != 2 {
		t.Fatalf("expected 2 VM images, got %d", len(resp.VMImages))
	}
	for _, vm := range resp.VMImages {
		if vm.Status != string(StatusUnavailable) {
			t.Errorf("VM %s: expected status %q, got %q", vm.Arch, StatusUnavailable, vm.Status)
		}
		if vm.Exists {
			t.Errorf("VM %s: expected Exists=false", vm.Arch)
		}
	}
	if !resp.AllReady {
		t.Error("expected AllReady=true: unavailable VMs must not block readiness")
	}
}

func TestInspect_NoOrbStack_VMsUnavailable(t *testing.T) {
	t.Setenv("HOST_VM_BRIDGE_URL", "")
	mock := noOrbStackExec()
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	ins := NewImageInspector(gb, mock)

	resp, known := ins.InspectWithVMKnown(context.Background())
	assertVMsUnavailable(t, resp, known)

	if plain := ins.Inspect(context.Background()); plain.VMImages[0].Status != string(StatusUnavailable) {
		t.Errorf("Inspect: expected unavailable, got %q", plain.VMImages[0].Status)
	}
}

func TestInspect_BridgeUnreachable_VMsUnavailable(t *testing.T) {
	srv := httptest.NewServer(nil)
	url := srv.URL
	srv.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", url)

	mock := noOrbStackExec()
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	ins := NewImageInspector(gb, mock)

	resp, known := ins.InspectWithVMKnown(context.Background())
	assertVMsUnavailable(t, resp, known)
}

func TestInspect_OrbStackPresent_VMKnown(t *testing.T) {
	mock := &mockExecutor{runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "orbctl" {
			return []byte(`[]`), nil
		}
		return nil, nil
	}}
	gb := NewGoldenBuilder(Config{StateDir: t.TempDir(), RunnerVersion: DefaultRunnerVersion}, mock)
	ins := NewImageInspector(gb, mock)
	resp, known := ins.InspectWithVMKnown(context.Background())
	if !known {
		t.Error("expected known=true when orbctl works")
	}
	if resp.VMImages[0].Status != "missing" {
		t.Errorf("expected missing, got %q", resp.VMImages[0].Status)
	}
}

func TestAllImagesReady_IgnoresUnavailable(t *testing.T) {
	ready := InfrastructureImageStatus{Status: string(StatusReady)}
	unavailable := InfrastructureImageStatus{Status: string(StatusUnavailable)}
	missing := InfrastructureImageStatus{Status: "missing"}

	if !allImagesReady([]InfrastructureImageStatus{ready, unavailable}) {
		t.Error("ready+unavailable should be all ready")
	}
	if allImagesReady([]InfrastructureImageStatus{ready, missing}) {
		t.Error("ready+missing should not be all ready")
	}
}
