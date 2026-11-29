package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/el-j/run-zero/pkg/builder"
	"github.com/el-j/run-zero/pkg/config"
	"github.com/el-j/run-zero/pkg/driver"
	"github.com/el-j/run-zero/pkg/github"
	"github.com/el-j/run-zero/pkg/state"
)

func do(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, rd))
	return rec
}

func expectCode(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, want, rec.Body.String())
	}
}

// ---- images ----

type fakeInspector struct{}

func (fakeInspector) Inspect(context.Context) builder.ImagesStatusResponse {
	return builder.ImagesStatusResponse{}
}

type fakeBuilds struct {
	active    *builder.ImageBuildProgress
	byID      map[string]*builder.ImageBuildProgress
	triggerEr error
	cancelErr error
}

func (f *fakeBuilds) GetActiveBuild() *builder.ImageBuildProgress { return f.active }
func (f *fakeBuilds) GetBuildByID(id string) (*builder.ImageBuildProgress, bool) {
	p, ok := f.byID[id]
	return p, ok
}
func (f *fakeBuilds) TriggerBuild(context.Context, builder.ImageBuildRequest) (*builder.ImageBuildProgress, error) {
	if f.triggerEr != nil {
		return nil, f.triggerEr
	}
	return &builder.ImageBuildProgress{BuildID: "b1"}, nil
}
func (f *fakeBuilds) CancelBuild() error { return f.cancelErr }

func TestImageHandlers(t *testing.T) {
	fb := &fakeBuilds{byID: map[string]*builder.ImageBuildProgress{"b1": {BuildID: "b1"}}}

	expectCode(t, do(handleGetImages(fakeInspector{}, nil), http.MethodPost, "/api/images", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(handleGetImages(fakeInspector{}, nil), http.MethodGet, "/api/images", ""), http.StatusOK)
	expectCode(t, do(handleGetImages(fakeInspector{}, fb), http.MethodGet, "/api/images", ""), http.StatusOK)

	expectCode(t, do(handleTriggerBuild(fb), http.MethodGet, "/", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(handleTriggerBuild(fb), http.MethodPost, "/", "{bad"), http.StatusBadRequest)
	expectCode(t, do(handleTriggerBuild(fb), http.MethodPost, "/", ""), http.StatusAccepted)
	fb.triggerEr = errors.New("busy")
	expectCode(t, do(handleTriggerBuild(fb), http.MethodPost, "/", `{}`), http.StatusConflict)
	fb.triggerEr = fmt.Errorf("%w: unsupported item", builder.ErrInvalidBuildRequest)
	expectCode(t, do(handleTriggerBuild(fb), http.MethodPost, "/", `{}`), http.StatusBadRequest)
	fb.triggerEr = nil

	expectCode(t, do(handleCancelBuild(fb), http.MethodGet, "/", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(handleCancelBuild(fb), http.MethodPost, "/", ""), http.StatusOK)
	fb.cancelErr = errors.New("boom")
	expectCode(t, do(handleCancelBuild(fb), http.MethodPost, "/", ""), http.StatusInternalServerError)

	prog := handleGetBuildProgress(fb)
	expectCode(t, do(prog, http.MethodPost, "/api/images/build/", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(prog, http.MethodGet, "/api/images/build/", ""), http.StatusNotFound)
	fb.active = &builder.ImageBuildProgress{BuildID: "act"}
	expectCode(t, do(prog, http.MethodGet, "/api/images/build/", ""), http.StatusOK)
	expectCode(t, do(prog, http.MethodGet, "/elsewhere", ""), http.StatusOK)
	expectCode(t, do(prog, http.MethodGet, "/api/images/build/b1", ""), http.StatusOK)
	expectCode(t, do(prog, http.MethodGet, "/api/images/build/nope", ""), http.StatusNotFound)
}

// ---- static ----

type fakeFS map[string]string

func (f fakeFS) ReadFile(name string) ([]byte, error) {
	if v, ok := f[name]; ok {
		return []byte(v), nil
	}
	return nil, os.ErrNotExist
}

func withEmbedded(t *testing.T, fs fakeFS) {
	t.Helper()
	old := embeddedFS
	embeddedFS = fs
	t.Cleanup(func() { embeddedFS = old })
}

func TestStatic_EmbeddedFallbacks(t *testing.T) {
	withEmbedded(t, fakeFS{
		"dist/index.html":                "<emb index>",
		"dist/assets/app.css":            "css",
		"dist/assets/app.js":             "js",
		"dist/assets/data.bin":           "bin",
		"dist/fonts/f.woff2":             "font",
		"dist/logo.png":                  "png",
		"dist/site.webmanifest":          "{}",
		"dist/favicon.ico":               "ico",
		"dist/only-embedded-icon.svg":    "svg",
		"dist/only-embedded-nothing.ico": "x",
	})
	empty := t.TempDir()
	h := handleStatic("", empty)

	for path, want := range map[string]string{
		"/":                       "<emb index>",
		"/assets/app.css":         "css",
		"/assets/app.js":          "js",
		"/assets/data.bin":        "bin",
		"/fonts/f.woff2":          "font",
		"/logo.png":               "png",
		"/site.webmanifest":       "{}",
		"/only-embedded-icon.svg": "svg",
	} {
		rec := do(h, http.MethodGet, path, "")
		expectCode(t, rec, http.StatusOK)
		if rec.Body.String() != want {
			t.Errorf("%s body = %q, want %q", path, rec.Body.String(), want)
		}
	}

	expectCode(t, do(h, http.MethodGet, "/assets/missing.css", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/fonts/missing.woff2", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/missing.svg", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/unknown.txt", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/dashboard.css", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/a/b.svg", ""), http.StatusNotFound)
}

func TestStatic_NoEmbeddedAndCustomDist(t *testing.T) {
	withEmbedded(t, fakeFS{})
	dist, static := t.TempDir(), t.TempDir()

	// Not eligible for the embedded fallback: custom dist dir, nothing on disk.
	h := handleStatic(dist, static)
	expectCode(t, do(h, http.MethodGet, "/", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/assets/x.css", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/fonts/x.woff2", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/x.svg", ""), http.StatusNotFound)

	// Eligible but the embedded bundle is empty.
	he := handleStatic("web/dist", static)
	expectCode(t, do(he, http.MethodGet, "/", ""), http.StatusNotFound)
	expectCode(t, do(he, http.MethodGet, "/assets/x.css", ""), http.StatusNotFound)
	expectCode(t, do(he, http.MethodGet, "/fonts/x.woff2", ""), http.StatusNotFound)
	expectCode(t, do(he, http.MethodGet, "/x.ico", ""), http.StatusNotFound)

	// Traversal is rejected.
	expectCode(t, do(h, http.MethodGet, "/assets/a..b", ""), http.StatusNotFound)
}

func TestStatic_StaticDirFallbacks(t *testing.T) {
	withEmbedded(t, fakeFS{})
	dist, static := t.TempDir(), t.TempDir()
	write := func(p, c string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(static, "index.html"), "static index")
	write(filepath.Join(static, "fonts", "s.woff2"), "sfont")
	write(filepath.Join(static, "s.png"), "spng")
	write(filepath.Join(dist, "assets", "plain.txt"), "plain")
	h := handleStatic(dist, static)

	for path, want := range map[string]string{
		"/index.html":       "static index",
		"/fonts/s.woff2":    "sfont",
		"/s.png":            "spng",
		"/assets/plain.txt": "plain",
	} {
		rec := do(h, http.MethodGet, path, "")
		expectCode(t, rec, http.StatusOK)
		if rec.Body.String() != want {
			t.Errorf("%s body = %q, want %q", path, rec.Body.String(), want)
		}
	}
}

// ---- runner actions ----

type actDriver struct {
	stopErr  error
	listErr  error
	spawnErr error
	spawned  []driver.RunnerSpec
	stopFunc func(string) error
}

func (d *actDriver) Backend() string { return "mock" }
func (d *actDriver) SpawnRunner(_ context.Context, s driver.RunnerSpec) (*state.RunnerInfo, error) {
	if d.spawnErr != nil {
		return nil, d.spawnErr
	}
	d.spawned = append(d.spawned, s)
	return &state.RunnerInfo{ID: s.ID, Name: s.Name}, nil
}
func (d *actDriver) ListRunners(context.Context) ([]state.RunnerInfo, error) { return nil, d.listErr }
func (d *actDriver) StopRunner(_ context.Context, id string) error {
	if d.stopFunc != nil {
		return d.stopFunc(id)
	}
	return d.stopErr
}
func (d *actDriver) CleanupAll(context.Context) error { return nil }

func fakeGitHub(t *testing.T, status int, body string) *github.Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return github.NewClient("tok", ts.URL, ts.Client())
}

func TestRunnerAction_Basics(t *testing.T) {
	st := state.NewState(3, "t", nil)
	h := handleRunnerActionWithDeps(st, nil, nil, nil)
	expectCode(t, do(h, http.MethodGet, "/", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(h, http.MethodPost, "/", "{bad"), http.StatusBadRequest)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"nuke"}`), http.StatusBadRequest)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"pause"}`), http.StatusOK)
	if st.GetSnapshot().AutoscalerStatus != "paused" {
		t.Errorf("expected paused, got %q", st.GetSnapshot().AutoscalerStatus)
	}
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"resume"}`), http.StatusOK)
	if st.GetSnapshot().AutoscalerStatus != "running" {
		t.Errorf("expected running, got %q", st.GetSnapshot().AutoscalerStatus)
	}
	// start/stop/drain without deps are accepted no-ops.
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start"}`), http.StatusOK)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"drain"}`), http.StatusOK)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"stop","runner_id":"x"}`), http.StatusOK)

	var nilDriver driver.RunnerDriver
	if firstDriver([]driver.RunnerDriver{nilDriver}) != nil {
		t.Fatal("expected nil driver")
	}
	if firstDriver(nil) != nil {
		t.Fatal("expected nil driver")
	}
}

func TestRunnerAction_Stop(t *testing.T) {
	st := state.NewState(3, "t", nil)
	d := &actDriver{}
	h := handleRunnerActionWithDeps(st, nil, nil, d)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"stop","runner_id":"r1"}`), http.StatusOK)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"stop"}`), http.StatusOK)
	d.stopErr = errors.New("nope")
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"stop","runner_id":"r1"}`), http.StatusInternalServerError)

	// Fallback to name when ID fails
	st.UpdateFleet([]state.RunnerInfo{{ID: "r1", Name: "vm-r1"}}, nil)
	d.stopFunc = func(target string) error {
		if target == "r1" {
			return errors.New("id failed")
		}
		if target == "vm-r1" {
			return nil
		}
		return errors.New("unexpected")
	}
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"stop","runner_id":"r1"}`), http.StatusOK)
	if len(st.GetSnapshot().Runners) != 0 {
		t.Fatalf("expected runner to be removed from state, got %d", len(st.GetSnapshot().Runners))
	}
}

func TestRunnerAction_Start(t *testing.T) {
	st := state.NewState(3, "t", nil)
	d := &actDriver{}
	gh := fakeGitHub(t, http.StatusOK, `{"token":"reg"}`)
	cfg := &config.Config{RunnerBackend: "orbstack", RunnerCPUs: 5, HostCacheDir: "/cache"}

	pm, _ := github.NewPriorityManager("", []string{"o/other", "o/r"}, nil)
	h := handleRunnerActionWithDeps(st, cfg, gh, d, pm)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start"}`), http.StatusBadRequest)

	st.SetRepoPriority([]string{"o/prio"}, nil)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start"}`), http.StatusOK)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start","repo":"o/r","arch":"arm64","backend":"docker","cpus":8,"memory_mb":16384}`), http.StatusOK)
	if len(d.spawned) != 2 {
		t.Fatalf("spawned = %d", len(d.spawned))
	}
	if s := d.spawned[0]; s.Repo != "o/prio" || s.Arch != "amd64" || s.Backend != "orbstack" || s.CPUs != 5 || s.CacheDir != "/cache" {
		t.Errorf("unexpected spec %+v", s)
	}
	if s := d.spawned[1]; s.Backend != "docker" || s.Arch != "arm64" || s.CPUs != 8 || s.MemoryMB != 16384 {
		t.Errorf("unexpected spec %+v", s)
	}
	prio, _ := pm.GetState()
	if len(prio) < 1 || prio[0] != "o/r" {
		t.Errorf("expected o/r to be boosted to top, got %+v", prio)
	}

	// nil config and "auto" backend fall back to docker with default sizing.
	h = handleRunnerActionWithDeps(st, nil, gh, d)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start","repo":"o/r"}`), http.StatusOK)
	if s := d.spawned[2]; s.Backend != "docker" || s.CPUs != 3 {
		t.Errorf("unexpected spec %+v", s)
	}
	auto := buildManualSpec(&config.Config{RunnerBackend: "auto"}, RunnerActionPayload{}, "o/r", "amd64", "t")
	if auto.Backend != "docker" || auto.CPUs != 3 {
		t.Errorf("auto spec %+v", auto)
	}

	d.spawnErr = errors.New("spawn fail")
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start","repo":"o/r"}`), http.StatusInternalServerError)

	bad := fakeGitHub(t, http.StatusInternalServerError, `{}`)
	h = handleRunnerActionWithDeps(st, cfg, bad, d)
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"start","repo":"o/r"}`), http.StatusInternalServerError)
}

func TestRunnerAction_OpenTerminal(t *testing.T) {
	st := state.NewState(3, "t", nil)
	st.UpdateFleet([]state.RunnerInfo{
		{ID: "id1", Name: "runzero-j1", Backend: "docker"},
		{ID: "id2", Name: "other"},
	}, nil)
	h := handleRunnerActionWithDeps(st, nil, nil, nil)

	t.Setenv("HOST_VM_BRIDGE_URL", "")
	rec := do(h, http.MethodPost, "/", `{"action":"open-terminal","runner_id":"id1"}`)
	expectCode(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "docker exec -it runzero-j1 bash") {
		t.Errorf("unexpected body %s", rec.Body.String())
	}
	rec = do(h, http.MethodPost, "/", `{"action":"open-terminal","runner_id":"runzero-vm9"}`)
	if !strings.Contains(rec.Body.String(), "orb -m runzero-vm9 -u runner bash") {
		t.Errorf("unexpected body %s", rec.Body.String())
	}
	rec = do(h, http.MethodPost, "/", `{"action":"open-terminal","runner_id":"id2","backend":"orbstack"}`)
	if !strings.Contains(rec.Body.String(), "orb -m other") {
		t.Errorf("unexpected body %s", rec.Body.String())
	}
	t.Setenv("HOST_VM_BRIDGE_URL", "none")
	expectCode(t, do(h, http.MethodPost, "/", `{"action":"open-terminal","runner_id":"id1"}`), http.StatusOK)
}

func TestLaunchBridgeTerminal(t *testing.T) {
	var gotAuth string
	respond := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	}
	p := RunnerActionPayload{RunnerID: "x"}
	req := httptest.NewRequest(http.MethodPost, "/", nil)

	t.Setenv("RUNZERO_BRIDGE_TOKEN", "secret")
	ok := respond(http.StatusOK, `{"terminal_launched":true}`)
	defer ok.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", ok.URL+"/")
	if !launchBridgeTerminal(req, p, "n", "docker") || gotAuth != "Bearer secret" {
		t.Errorf("expected launch with bearer token, auth=%q", gotAuth)
	}

	h := handleRunnerActionWithDeps(state.NewState(1, "t", nil), nil, nil, nil)
	rec := do(h, http.MethodPost, "/", `{"action":"open-terminal","runner_id":"n"}`)
	if !strings.Contains(rec.Body.String(), "Terminal opened for n") {
		t.Errorf("unexpected body %s", rec.Body.String())
	}

	t.Setenv("RUNZERO_BRIDGE_TOKEN", "")
	gotAuth = "unset"
	launchBridgeTerminal(req, p, "n", "docker")
	if gotAuth != "" {
		t.Errorf("expected no auth header, got %q", gotAuth)
	}

	fail := respond(http.StatusInternalServerError, `{}`)
	defer fail.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", fail.URL)
	if launchBridgeTerminal(req, p, "n", "docker") {
		t.Error("expected false on 500")
	}

	junk := respond(http.StatusOK, `not json`)
	defer junk.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", junk.URL)
	if launchBridgeTerminal(req, p, "n", "docker") {
		t.Error("expected false on bad JSON")
	}

	dead := respond(http.StatusOK, `{}`)
	dead.Close()
	t.Setenv("HOST_VM_BRIDGE_URL", dead.URL)
	if launchBridgeTerminal(req, p, "n", "docker") {
		t.Error("expected false on connection error")
	}

	t.Setenv("HOST_VM_BRIDGE_URL", "http://bad host\x7f")
	if launchBridgeTerminal(req, p, "n", "docker") {
		t.Error("expected false on bad URL")
	}
}

func TestRandomHexFallback(t *testing.T) {
	old := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	defer func() { randRead = old }()
	if got := randomHex(3); got == "" {
		t.Error("expected fallback value")
	}
}

func TestHandlePrune_ErrorsAndNoDriver(t *testing.T) {
	st := state.NewState(3, "t", nil)
	expectCode(t, do(handlePrune(st), http.MethodPost, "/", ""), http.StatusOK)
	expectCode(t, do(handlePrune(st, nil), http.MethodPost, "/", ""), http.StatusOK)
	expectCode(t, do(handlePrune(st, &actDriver{listErr: errors.New("x")}), http.MethodPost, "/", ""), http.StatusInternalServerError)
}

// ---- settings / status / workflow ----

func TestSettingsValidation(t *testing.T) {
	cfg := &config.Config{MaxRunners: 4}
	st := state.NewState(4, "t", nil)
	i := func(v int) *int { return &v }
	for name, p := range map[string]SettingsPayload{
		"max<1":     {MaxRunners: i(0)},
		"min<0":     {MinRunners: i(-1)},
		"min>max":   {MaxRunners: i(2), MinRunners: i(3)},
		"poll low":  {PollInterval: i(0)},
		"poll high": {PollInterval: i(3601)},
		"mac<0":     {MaxRunnersMacOS: i(-1)},
		"mac>2":     {MaxRunnersMacOS: i(3)},
		"win<0":     {MaxRunnersWindows: i(-1)},
	} {
		if _, err := validateAndApplySettings(cfg, st, &p); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSettingsApplyAll(t *testing.T) {
	cfg := &config.Config{MaxRunners: 4, MaxRunnersMacOS: 2, MaxRunnersWindows: 2}
	st := state.NewState(4, "t", nil)
	i, s, b := func(v int) *int { return &v }, func(v string) *string { return &v }, func(v bool) *bool { return &v }
	p := SettingsPayload{
		MaxRunners: i(6), MinRunners: i(1), RunnerCPUs: i(2), RunnerMemory: s("8G"), PollInterval: i(30),
		MaxRunnersMacOS: i(1), MaxRunnersWindows: i(3),
		AutoDiscover: b(true), AutoRouteVM: b(true), ProxiesEnabled: b(true), CacheEnabled: b(true),
		RunnerBackend: s("docker"), RunnerArch: s("arm64"), NativeArchOverride: s("amd64"),
		HostCacheDir: s("/c"), AccessToken: s("tok"),
	}
	u, err := validateAndApplySettings(cfg, st, &p)
	if err != nil || len(u) != 16 || cfg.AccessToken != "tok" || cfg.MaxRunners != 6 || cfg.MaxRunnersMacOS != 1 || cfg.MaxRunnersWindows != 3 {
		t.Fatalf("u=%v err=%v cfg=%+v", u, err, cfg)
	}

	// Partial platform limits: mac only and win only
	pMacOnly := SettingsPayload{MaxRunnersMacOS: i(2)}
	if _, err := validateAndApplySettings(cfg, st, &pMacOnly); err != nil {
		t.Fatalf("mac only err: %v", err)
	}
	pWinOnly := SettingsPayload{MaxRunnersWindows: i(4)}
	if _, err := validateAndApplySettings(cfg, st, &pWinOnly); err != nil {
		t.Fatalf("win only err: %v", err)
	}
}

func TestSettingsHandler_Errors(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := &config.Config{MaxRunners: 4}
	st := state.NewState(4, "t", nil)
	h := handleSettings(cfg, st)
	expectCode(t, do(h, http.MethodPost, "/", "{bad"), http.StatusBadRequest)
	expectCode(t, do(h, http.MethodPost, "/", `{"max_runners":0}`), http.StatusBadRequest)
	expectCode(t, do(h, http.MethodPut, "/", ""), http.StatusMethodNotAllowed)
}

func TestRunnerLogHandler(t *testing.T) {
	st := state.NewState(1, "t", nil)
	st.SetRunnerLog("r1", "tail")
	h := handleRunnerLog(st)
	expectCode(t, do(h, http.MethodPost, "/", ""), http.StatusMethodNotAllowed)
	expectCode(t, do(h, http.MethodGet, "/api/runner-log", ""), http.StatusBadRequest)
	expectCode(t, do(h, http.MethodGet, "/api/runner-log?name=zz", ""), http.StatusNotFound)
	expectCode(t, do(h, http.MethodGet, "/api/runner-log?name=r1", ""), http.StatusOK)
}

func TestWorkflowAction_GitHubFailure(t *testing.T) {
	st := state.NewState(1, "t", nil)
	gh := fakeGitHub(t, http.StatusInternalServerError, `{}`)
	h := handleWorkflowAction(st, gh)
	expectCode(t, do(h, http.MethodPost, "/", `{"repo":"o/r","run_id":1,"action":"cancel"}`), http.StatusBadGateway)
	ok := handleWorkflowAction(st, fakeGitHub(t, http.StatusOK, `{}`))
	expectCode(t, do(ok, http.MethodPost, "/", `{"repo":"o/r","run_id":1,"action":"rerun"}`), http.StatusOK)
	expectCode(t, do(handleWorkflowAction(st, nil), http.MethodPost, "/", `{"repo":"o/r","run_id":1,"action":"rerun"}`), http.StatusOK)
}

// ---- SSE ----

type sseWriter struct {
	mu     sync.Mutex
	hdr    http.Header
	buf    strings.Builder
	failed bool
}

func newSSEWriter(failed bool) *sseWriter { return &sseWriter{hdr: http.Header{}, failed: failed} }

func (w *sseWriter) Header() http.Header { return w.hdr }
func (w *sseWriter) WriteHeader(int)     {}
func (w *sseWriter) Flush()              {}
func (w *sseWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed {
		return 0, errors.New("closed")
	}
	return w.buf.Write(b)
}
func (w *sseWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func runSSE(st *state.State, w http.ResponseWriter, hb time.Duration, ctx context.Context) chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		handleSSEStream(st, hb).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/stream", nil).WithContext(ctx))
	}()
	return done
}

func waitDone(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return")
	}
}

func TestSSE_Branches(t *testing.T) {
	// Broker closed: subscription channel is closed, handler returns.
	st := state.NewState(1, "t", nil)
	st.Broker().Close()
	waitDone(t, runSSE(st, newSSEWriter(false), 0, context.Background()))

	// Ping write failure ends the stream.
	st = state.NewState(1, "t", nil)
	waitDone(t, runSSE(st, newSSEWriter(true), 5*time.Millisecond, context.Background()))

	// Event write failure ends the stream.
	st = state.NewState(1, "t", nil)
	w := newSSEWriter(true)
	done := runSSE(st, w, time.Hour, context.Background())
	deadline := time.Now().Add(3 * time.Second)
	for {
		select {
		case <-done:
			goto failedDone
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("handler did not return on write failure")
		}
		st.Broker().Broadcast(state.Event{Type: "x", Data: 1})
		time.Sleep(5 * time.Millisecond)
	}
failedDone:

	// Unformattable events are skipped; later ones are delivered.
	st = state.NewState(1, "t", nil)
	good := newSSEWriter(false)
	ctx, cancel := context.WithCancel(context.Background())
	done = runSSE(st, good, time.Hour, ctx)
	deadline = time.Now().Add(3 * time.Second)
	for !strings.Contains(good.String(), "event: good") {
		if time.Now().After(deadline) {
			t.Fatal("good event not delivered")
		}
		st.Broker().Broadcast(state.Event{Type: "bad", Data: make(chan int)})
		st.Broker().Broadcast(state.Event{Type: "good", Data: 1})
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	waitDone(t, done)

	// Verify NewServerWithDeps with explicit PriorityManager
	pm, _ := github.NewPriorityManager("", []string{"repo1"}, nil)
	sDeps := NewServerWithDeps(&config.Config{}, state.NewState(1, "t", nil), "", "", nil, time.Second, nil, nil, pm)
	if sDeps == nil {
		t.Fatal("expected non-nil server with deps")
	}
}

func TestServer_ExposesBuildManagerAndInspector(t *testing.T) {
	s := NewServer(&config.Config{}, state.NewState(1, "t", nil), "", "", nil, time.Second)
	if s.BuildManager() == nil || s.ImageInspector() == nil {
		t.Fatal("server must expose its build manager and image inspector")
	}
}

// The heartbeat path must be covered deterministically: CI coverage flipped
// below 100% when no ping happened to fire in other tests.
func TestSSE_HeartbeatPing(t *testing.T) {
	st := state.NewState(1, "t", nil)
	w := newSSEWriter(false)
	ctx, cancel := context.WithCancel(context.Background())
	done := runSSE(st, w, 2*time.Millisecond, ctx)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(w.String(), ": ping") {
		if time.Now().After(deadline) {
			t.Fatal("no heartbeat ping written")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	waitDone(t, done)
}

// #137: a priority change that cannot be saved must not be reported as saved.
func TestRepoPriority_SaveFailureIsReported(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pm, _ := github.NewPriorityManager(filepath.Join(blocker, "repo_priority.json"), nil, nil)
	st := state.NewState(1, "t", nil)
	rec := do(handleRepoPriority(st, pm), http.MethodPost, "/", `{"priority":["o/a"],"paused":[]}`)
	expectCode(t, rec, http.StatusInternalServerError)
	if !strings.Contains(rec.Body.String(), "save") {
		t.Errorf("error should say the priority could not be saved: %s", rec.Body.String())
	}
}

// #140: dashboard settings must survive a restart: they go to the persistent
// state dir, not to a .env in the (throw-away) working dir.
func TestSettingsHandler_PersistsToStateDir(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("RUNZERO_STATE_DIR", stateDir)
	cwd := t.TempDir()
	t.Chdir(cwd)
	h := handleSettings(&config.Config{MaxRunners: 4}, state.NewState(4, "t", nil))

	expectCode(t, do(h, http.MethodPost, "/", `{"max_runners":3}`), http.StatusOK)

	data, err := os.ReadFile(filepath.Join(stateDir, "settings-overrides.env"))
	if err != nil || !strings.Contains(string(data), "MAX_RUNNERS=3") {
		t.Fatalf("override not saved in the state dir: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".env")); err == nil {
		t.Error("settings must no longer be written to ./.env")
	}
}

func TestSettingsHandler_SaveFailureIsReported(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNZERO_STATE_DIR", blocker)
	st := state.NewState(4, "t", nil)
	rec := do(handleSettings(&config.Config{MaxRunners: 4}, st), http.MethodPost, "/", `{"max_runners":3}`)
	expectCode(t, rec, http.StatusInternalServerError)
	if !strings.Contains(rec.Body.String(), "not be saved") {
		t.Errorf("unexpected body %s", rec.Body.String())
	}
	if st.GetSnapshot().MaxRunners != 3 {
		t.Error("the change still applies at runtime")
	}
}
