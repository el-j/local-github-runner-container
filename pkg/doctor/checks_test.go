package doctor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/el-j/run-zero/pkg/github"
)

type mockExecutor struct {
	runFunc      func(ctx context.Context, name string, args ...string) ([]byte, error)
	lookPathFunc func(file string) (string, error)
}

func (m *mockExecutor) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if m.runFunc != nil {
		return m.runFunc(ctx, name, args...)
	}
	return nil, nil
}

func (m *mockExecutor) LookPath(file string) (string, error) {
	if m.lookPathFunc != nil {
		return m.lookPathFunc(file)
	}
	return file, nil
}

func TestCheckDocker(t *testing.T) {
	ctx := context.Background()
	mock := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("27.0.3\n"), nil
		},
	}
	res := CheckDocker(ctx, mock)
	if res.Status != StatusOK || !strings.Contains(res.Detail, "27.0.3") {
		t.Fatalf("expected ok with version, got: %+v", res)
	}

	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, errors.New("command not found")
		},
	}
	resErr := CheckDocker(ctx, mockErr)
	if resErr.Status != StatusFail {
		t.Fatalf("expected fail, got: %+v", resErr)
	}
}

func TestCheckOrbStack(t *testing.T) {
	ctx := context.Background()
	mock := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("OrbStack is running\n"), nil
		},
	}
	res := CheckOrbStack(ctx, mock)
	if res.Status != StatusOK {
		t.Fatalf("expected ok, got: %+v", res)
	}

	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, errors.New("orbctl not found")
		},
	}
	resErr := CheckOrbStack(ctx, mockErr)
	if resErr.Status != StatusWarn {
		t.Fatalf("expected warn, got: %+v", resErr)
	}
}

func TestCheckTart(t *testing.T) {
	ctx := context.Background()
	mockOK := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(`[{"Name":"runzero-macos-base"}]`), nil
		},
	}
	resOK := CheckTart(ctx, mockOK)
	if resOK.Status != StatusOK || !strings.Contains(resOK.Detail, "runzero-macos-base available") {
		t.Fatalf("expected ok with base image, got: %+v", resOK)
	}

	mockMissing := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte(`[]`), nil
		},
	}
	resMissing := CheckTart(ctx, mockMissing)
	if resMissing.Status != StatusWarn || !strings.Contains(resMissing.Detail, "image missing") {
		t.Fatalf("expected warn when base missing, got: %+v", resMissing)
	}

	mockErr := &mockExecutor{
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, errors.New("tart not found")
		},
	}
	resErr := CheckTart(ctx, mockErr)
	if resErr.Status != StatusWarn || !strings.Contains(resErr.Detail, "not installed") {
		t.Fatalf("expected warn when tart error, got: %+v", resErr)
	}

	// Nil executor defaults to OSExecutor
	resNil := CheckTart(ctx, nil)
	if resNil.Name != "tart CLI" {
		t.Fatalf("unexpected check name: %s", resNil.Name)
	}
}

func TestCheckWindowsVM(t *testing.T) {
	ctx := context.Background()

	// 1. prlctl with base
	mockPrlOK := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "prlctl" {
				return "/usr/local/bin/prlctl", nil
			}
			return "", errors.New("not found")
		},
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("runzero-windows-base running"), nil
		},
	}
	res := CheckWindowsVM(ctx, mockPrlOK)
	if res.Status != StatusOK || !strings.Contains(res.Detail, "runzero-windows-base available") {
		t.Fatalf("expected prlctl ok, got: %+v", res)
	}

	// 2. prlctl without base
	mockPrlMissing := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "prlctl" {
				return "/usr/local/bin/prlctl", nil
			}
			return "", errors.New("not found")
		},
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("other-vm running"), nil
		},
	}
	res = CheckWindowsVM(ctx, mockPrlMissing)
	if res.Status != StatusWarn || !strings.Contains(res.Detail, "runzero-windows-base missing") {
		t.Fatalf("expected prlctl warn, got: %+v", res)
	}

	// 3. prlctl error, utmctl with base
	mockUTMOK := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "utmctl" {
				return "/usr/local/bin/utmctl", nil
			}
			return "", errors.New("not found")
		},
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("runzero-windows-base running"), nil
		},
	}
	res = CheckWindowsVM(ctx, mockUTMOK)
	if res.Status != StatusOK || !strings.Contains(res.Detail, "utmctl (runzero-windows-base available)") {
		t.Fatalf("expected utmctl ok, got: %+v", res)
	}

	// 4. utmctl without base
	mockUTMMissing := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			if file == "utmctl" {
				return "/usr/local/bin/utmctl", nil
			}
			return "", errors.New("not found")
		},
		runFunc: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return []byte("other-vm running"), nil
		},
	}
	res = CheckWindowsVM(ctx, mockUTMMissing)
	if res.Status != StatusWarn || !strings.Contains(res.Detail, "utmctl installed (runzero-windows-base missing)") {
		t.Fatalf("expected utmctl warn, got: %+v", res)
	}

	// 5. neither found / run fails
	mockNone := &mockExecutor{
		lookPathFunc: func(file string) (string, error) {
			return "", errors.New("not found")
		},
	}
	res = CheckWindowsVM(ctx, mockNone)
	if res.Status != StatusWarn || !strings.Contains(res.Detail, "neither utmctl nor prlctl found") {
		t.Fatalf("expected neither found warn, got: %+v", res)
	}

	// 6. nil executor defaults
	resNil := CheckWindowsVM(ctx, nil)
	if resNil.Name != "windows hypervisor" {
		t.Fatalf("expected windows hypervisor check name, got: %s", resNil.Name)
	}
}

func TestCheckGitHub(t *testing.T) {
	ctx := context.Background()
	if res := CheckGitHub(ctx, nil); res.Status != StatusWarn {
		t.Fatalf("expected warn for nil client, got: %+v", res)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-ratelimit-limit", "5000")
		w.Header().Set("x-ratelimit-remaining", "4990")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"login":"octocat"}`))
	}))
	defer srv.Close()

	client := github.NewClient("fake-token", srv.URL, srv.Client())
	res := CheckGitHub(ctx, client)
	if res.Status != StatusOK || !strings.Contains(res.Detail, "@octocat") {
		t.Fatalf("expected ok for octocat, got: %+v", res)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer failSrv.Close()

	failClient := github.NewClient("fake-token", failSrv.URL, failSrv.Client())
	resFail := CheckGitHub(ctx, failClient)
	if resFail.Status != StatusFail {
		t.Fatalf("expected fail, got: %+v", resFail)
	}
}

func TestCheckHostCache(t *testing.T) {
	resDis := CheckHostCache("/tmp", false)
	if len(resDis) != 1 || resDis[0].Status != StatusSkip {
		t.Fatalf("expected skip, got: %+v", resDis)
	}

	resEmp := CheckHostCache("", true)
	if len(resEmp) != 1 || resEmp[0].Status != StatusWarn {
		t.Fatalf("expected warn, got: %+v", resEmp)
	}

	resNon := CheckHostCache("/non/existent/dir/12345", true)
	if len(resNon) != 1 || resNon[0].Status != StatusFail {
		t.Fatalf("expected fail, got: %+v", resNon)
	}

	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, "toolcache"), 0755)
	_ = os.WriteFile(filepath.Join(tmp, "toolcache", "node.tar"), []byte("data"), 0644)
	resVal := CheckHostCache(tmp, true)
	if len(resVal) == 0 || resVal[0].Status != StatusOK {
		t.Fatalf("expected ok, got: %+v", resVal)
	}
}

func TestCheckDefaultExecutorsAndRunAllGitHub(t *testing.T) {
	_ = CheckDocker(context.Background(), nil)
	_ = CheckOrbStack(context.Background(), nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"login":"x"}`))
	}))
	defer srv.Close()
	res := RunAll(context.Background(), Options{
		Exec:     &mockExecutor{},
		GHClient: github.NewClient("t", srv.URL, srv.Client()),
	})
	found := false
	for _, r := range res {
		if strings.Contains(strings.ToLower(r.Name), "github") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected github check in %v", res)
	}
}
