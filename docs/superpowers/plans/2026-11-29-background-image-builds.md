# Background Image Builds on Start — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `make start` brings the dashboard up immediately; missing/stale runner images and golden VMs are then built by the autoscaler in the background, visibly in the dashboard. This must keep working on hosts without OrbStack.

**Architecture:** One `builder.BuildManager` per autoscaler process (shared by scaler and API). On boot, a reconcile inspects images, plans an ordered list of build items (skipping VMs that are `unavailable`), and runs them as one build whose progress carries the item list. Container images gain a content-hash label for staleness. The web UI adds a banner driven by the existing `build_progress` SSE events.

**Tech Stack:** Go (pkg/builder, pkg/daemon, pkg/api), TypeSpec → openapi-typescript (`make build-spec`), TypeScript + Vitest (web/), Make.

**Spec:** `docs/superpowers/specs/2026-11-29-background-image-builds-design.md`

## Global Constraints

- Jobs keep running on existing (stale) images during a rebuild. Only missing images make jobs wait (decision A).
- Runner image label key: `runzero.context-hash`. Value: 12-hex-char SHA-256 prefix (same length as `stampValue`).
- New VM status string: `unavailable`. It never triggers a build and never makes `all_ready` false.
- `orbctl create` timeout: default `10m`, env `RUNZERO_ORBCTL_CREATE_TIMEOUT` (Go duration). Provisioning gets no overall timeout.
- Reconcile order: missing before stale → container before vm → host arch (`runtime.GOARCH`) before the other arch. Filtered by `cfg.RunnerArch` (`both`/`arm64`/`amd64`).
- Any change to API models goes through `spec/main.tsp` and then `make build-spec`, and the regenerated `web/src/types/api.ts` is committed (CI `check-spec`).
- Mutation testing runs on `pkg/builder` and `web/`, so every test asserts exact values, not just "no error".
- Commit locally after each task. Never push without asking the user.

## Review Focus

1. **Host without OrbStack and without a bridge:** VMs report `unavailable`, the reconcile queues only containers, and no error banner appears. → Task 1 test `TestInspect_NoOrbStack_VMsUnavailable`, Task 4 test `TestPlanStartupBuilds_SkipsUnavailable`.
2. **Bridge not up yet when the autoscaler boots:** the reconcile retries VM inspection before treating VMs as unavailable. → Task 4 test `TestReconcile_RetriesUnavailableVMs`.
3. **A build already running when the reconcile fires** (the scaler's missing-image trigger, or the user): the reconcile must not error-loop or start a second build. → Task 4 test `TestReconcile_SkipsWhenBuildActive`.
4. **Docker context dir missing inside the container:** the hash can't be computed, so images are treated as fresh (today's behaviour), not stale on every boot. → Task 2 test `TestInspectContainers_NoContextDir_NotStale`.
5. **The user cancels a reconcile build:** the remaining items don't run, and Retry resumes from the failed item. → Task 3 test `TestRunBuild_ItemsCancelStopsRemaining`, Task 7 test `retryRequest resumes at current_index`.

---

### Task 1: `unavailable` VM status (no OrbStack)

**Files:**
- Modify: `pkg/builder/types.go`, `pkg/builder/inspector.go` (`inspectVMs`, `allImagesReady`)
- Test: `pkg/builder/manager_test.go` (or new `pkg/builder/inspector_test.go`)

**Interfaces:**
- Produces: `const StatusUnavailable ImageStatus = "unavailable"`. `func (ins *ImageInspector) inspectVMs(ctx) (imgs []InfrastructureImageStatus, known bool)`: `known == false` means status came from neither local orbctl nor bridge data. `Inspect` is unchanged externally. Also `func (ins *ImageInspector) InspectWithVMKnown(ctx context.Context) (ImagesStatusResponse, bool)` for Task 4.

- [ ] **Step 1: Write failing tests**
  - `TestInspect_NoOrbStack_VMsUnavailable`: mock exec returns an error for `orbctl` and `t.Setenv("HOST_VM_BRIDGE_URL", "")`. Expect both `VMImages[i].Status == "unavailable"`, `Exists == false`, and `InspectWithVMKnown` returning `false`. Containers mocked ready, so expect `AllReady == true`.
  - `TestInspect_BridgeUnreachable_VMsUnavailable`: `HOST_VM_BRIDGE_URL` points at a closed `httptest` server. Same expectations.
  - `TestAllImagesReady_IgnoresUnavailable`: `[{ready},{unavailable}]` → `true`. `[{ready},{missing}]` → `false`.
  - The existing `TestImageInspector_Inspect` keeps passing (orbctl works → `missing` for amd64).
- [ ] **Step 2: Run** `go test ./pkg/builder/ -run 'Unavailable|AllImagesReady'`. Expect FAIL.
- [ ] **Step 3: Implement.** When `ListVMs` errors and the bridge yields nothing, return both arches as `unavailable` with `known=false`. `allImagesReady` skips `unavailable`. The bridge uses the same inspector, so on a host without OrbStack it now reports `unavailable` too.
- [ ] **Step 4: Update the TypeSpec docs** in `spec/main.tsp` (`InfrastructureImageStatus.status` comment/union adds `"unavailable"`), run `make build-spec`, and confirm `git diff web/src/types/api.ts` changes.
- [ ] **Step 5: Run** `go test ./pkg/builder/ ./pkg/bridge/ ./pkg/api/`. Expect PASS.
- [ ] **Step 6: Commit** `feat(builder): report golden VMs as unavailable when OrbStack is absent`

### Task 2: Runner-image staleness via context hash

**Files:**
- Create: `pkg/builder/contexthash.go`, `pkg/builder/contexthash_test.go`
- Modify: `pkg/builder/manager.go` (`buildContainerImage`, docker-dir lookup), `pkg/builder/inspector.go` (`inspectContainers`, `ImageInspector` gets `dockerDir string`)

**Interfaces:**
- Produces: `const ContextHashLabel = "runzero.context-hash"`. `func ContextHash(dir string) (string, error)`: SHA-256 over every regular file under `dir` (recursive, skip dot-directories), sorted by slash-separated relative path, feeding `path + "\x00" + content + "\x00"`. Returns the first 12 hex chars. `func findDockerDir() string`: the existing candidate loop from `NewBuildManager`, moved here and used by both manager and inspector.

- [ ] **Step 1: Write failing tests**
  - `TestContextHash_StableAndSensitive`: in a temp dir with `Dockerfile` and `start.sh`, the hash is 12 chars and identical across two calls. Editing `start.sh` changes it. Renaming a file changes it. Adding `.git/x` does not.
  - `TestInspectContainers_LabelMismatch_Stale`: mock `docker images` returns arm64. Mock `docker image inspect` returns `"oldhash\n"`. Expect arm64 `Status == "stale"` and `IsStale == true`.
  - `TestInspectContainers_LabelMatch_Ready`: inspect returns the real `ContextHash(dir)`, so expect `ready`.
  - `TestInspectContainers_NoLabel_Stale`: inspect returns an empty line, so expect `stale`.
  - `TestInspectContainers_NoContextDir_NotStale`: the inspector's dockerDir doesn't exist, so expect `ready` and no `image inspect` call.
  - `TestBuildContainerImage_AddsLabel`: assert the docker args contain `--label` `runzero.context-hash=<hash>`. If `exec.Command` makes this hard, factor out `containerBuildArgs(arch, dir, hash string) []string` and test that.
- [ ] **Step 2: Run** `go test ./pkg/builder/ -run 'ContextHash|InspectContainers|AddsLabel'`. Expect FAIL.
- [ ] **Step 3: Implement.** Inspect labels with `docker image inspect --format '{{ index .Config.Labels "runzero.context-hash" }}' local-github-runner:<arch>` (one call per existing tag).
- [ ] **Step 4: Run** `go test ./pkg/builder/`. Expect PASS.
- [ ] **Step 5: Commit** `feat(builder): detect stale runner images via build-context hash label`

### Task 3: Item-list builds + `orbctl create` timeout

**Files:**
- Modify: `pkg/builder/types.go`, `pkg/builder/manager.go` (`TriggerBuild`, `runBuild`), `pkg/builder/rebuild.go`, `spec/main.tsp`, `web/src/types/api.ts` (generated)
- Test: `pkg/builder/manager_test.go`, `pkg/builder/rebuild_test.go`

**Interfaces:**
- Produces:
  ```go
  type ImageBuildItem struct {
      Kind   string `json:"kind"`   // "container" | "vm"
      Arch   string `json:"arch"`   // "arm64" | "amd64"
      Reason string `json:"reason"` // "missing" | "stale" | "requested"
  }
  // ImageBuildRequest += Items []ImageBuildItem `json:"items,omitempty"`; Trigger string `json:"trigger,omitempty"` // "startup" | "manual" | "auto"
  // ImageBuildProgress += Items []ImageBuildItem `json:"items,omitempty"`; CurrentIndex int `json:"current_index"`; Trigger string `json:"trigger,omitempty"`
  ```
  When `req.Items` is non-empty it replaces `buildTargets(target, arch)` expansion. Without items, `Items` is filled from `buildTargets` with Reason `"requested"`, so the UI always gets a list. `Trigger` defaults to `"manual"`. The scaler's call in `autoscaler.go` sets `"auto"`.
  `var orbctlCreateTimeout = 10 * time.Minute` (overridden by env `RUNZERO_ORBCTL_CREATE_TIMEOUT`, read in `NewGoldenBuilder`; invalid values are ignored).

- [ ] **Step 1: Write failing tests**
  - `TestTriggerBuild_ItemsOverrideTarget`: trigger `{Items: [{vm, amd64, stale}], Trigger: "startup"}`. Progress has `Items` of length 1, `Trigger == "startup"`, and only the vm-amd64 builder path is called (mock exec / bridge stub).
  - `TestTriggerBuild_NoItemsFillsList`: `{Target: "container", Arch: "all"}` → `Items == [{container,arm64,requested},{container,amd64,requested}]`, `Trigger == "manual"`.
  - `TestRunBuild_CurrentIndexAdvances`: with a progress hook recording `CurrentIndex` values over two items, the recorded values include 0 then 1.
  - `TestRunBuild_ItemsCancelStopsRemaining`: the first item blocks until ctx is done, then `CancelBuild()`. The second item's builder is never invoked, final `Status == "failed"`, and `CurrentIndex == 0`.
  - `TestBuildBaseImage_CreateTimeout`: set `orbctlCreateTimeout = 50*time.Millisecond`. The mock `orbctl create` blocks until ctx is done. Expect an error containing `"orbctl create timed out"`, and a `orbctl delete -f runzero-vm-base-amd64-building` call recorded after the create.
- [ ] **Step 2: Run** `go test ./pkg/builder/ -run 'Items|CurrentIndex|CreateTimeout'`. Expect FAIL.
- [ ] **Step 3: Implement.** In `BuildBaseImage`, wrap only the create call in `context.WithTimeout(ctx, orbctlCreateTimeout)`. On `context.DeadlineExceeded` (and parent ctx not done), delete the staging VM and return `fmt.Errorf("orbctl create timed out after %s (OrbStack image fetch stalled?)", ...)`.
- [ ] **Step 4: Add the TypeSpec models** (`ImageBuildItem`, the new optional fields) and run `make build-spec`.
- [ ] **Step 5: Run** `go test ./pkg/builder/ ./pkg/daemon/ ./pkg/api/ && cd web && pnpm test --run`. Expect PASS.
- [ ] **Step 6: Commit** `feat(builder): item-list builds with progress index; time out stalled orbctl create`

### Task 4: Startup reconcile

**Files:**
- Create: `pkg/builder/reconcile.go`, `pkg/builder/reconcile_test.go`

**Interfaces:**
- Consumes: `InspectWithVMKnown` (Task 1), `ImageBuildItem` / `Trigger` (Task 3).
- Produces:
  ```go
  // PlanStartupBuilds returns the ordered items to build. Pure function.
  func PlanStartupBuilds(st ImagesStatusResponse, runnerArch, hostArch string) []ImageBuildItem
  // ReconcileOnStartup inspects, plans and triggers one build (Trigger "startup").
  // Returns (nil, nil) when nothing needs building or a build is already active.
  func (m *BuildManager) ReconcileOnStartup(ctx context.Context, ins *ImageInspector, runnerArch string) (*ImageBuildProgress, error)
  var reconcileVMRetries, reconcileVMRetryDelay = 3, 5 * time.Second
  ```

- [ ] **Step 1: Write failing tests**
  - `TestPlanStartupBuilds_Order`: hostArch `arm64`, both arches. vm-amd64 is stale, container-amd64 is missing, container-arm64 is stale, vm-arm64 is missing. Expect exactly `[{container,amd64,missing},{vm,arm64,missing},{container,arm64,stale},{vm,amd64,stale}]`. That is missing before stale, then container before vm, then host arch first.
  - `TestPlanStartupBuilds_RunnerArchFilter`: `runnerArch="amd64"` → only amd64 items.
  - `TestPlanStartupBuilds_SkipsUnavailable`: VMs `unavailable`, container arm64 `missing` → `[{container,arm64,missing}]`.
  - `TestPlanStartupBuilds_AllReady`: → empty slice.
  - `TestReconcile_SkipsWhenBuildActive`: the manager already has an active `building` build. Returns `(nil, nil)` and only one build exists.
  - `TestReconcile_RetriesUnavailableVMs`: set the retry delay to `1ms`. The first inspect has orbctl failing, the second succeeds with vm-amd64 missing. The triggered progress `Items` contains `{vm,amd64,missing}`.
- [ ] **Step 2: Run** `go test ./pkg/builder/ -run 'PlanStartup|Reconcile'`. Expect FAIL.
- [ ] **Step 3: Implement.** Retry inspection only while `known == false`, up to `reconcileVMRetries`, sleeping `reconcileVMRetryDelay` and respecting ctx. Log `[BUILD] Startup check: N image(s) to build: ...` or `[BUILD] Startup check: all runner images up to date` via `appendLog`.
- [ ] **Step 4: Run** `go test ./pkg/builder/`. Expect PASS.
- [ ] **Step 5: Commit** `feat(builder): plan and trigger startup builds for missing/stale images`

### Task 5: Share one BuildManager and run the reconcile on boot

**Files:**
- Modify: `pkg/api/server.go` (keep `buildMgr` and `inspector` on `Server`, add accessors), `pkg/daemon/daemon.go` (`NewDaemon`, `Run`), `pkg/daemon/autoscaler.go` (Trigger `"auto"`)
- Test: `pkg/daemon/daemon_test.go` (or the existing daemon tests), `pkg/api/coverage_test.go`

**Interfaces:**
- Consumes: `ReconcileOnStartup` (Task 4).
- Produces: `func (s *Server) BuildManager() *builder.BuildManager` and `func (s *Server) ImageInspector() *builder.ImageInspector`. `Daemon` gains fields `buildMgr *builder.BuildManager` and `inspector *builder.ImageInspector`. When the dashboard is disabled, `NewDaemon` builds its own pair with `st.AppendLog` as the log hook.

- [ ] **Step 1: Write failing tests**
  - `TestNewDaemon_SharesBuildManager`: with the dashboard enabled, `d.Server().BuildManager() == d.buildMgr`, and the scaler's `imageBuilder` is that same pointer.
  - `TestDaemonRun_TriggersStartupReconcile`: inject a stub (e.g. `var startupReconcile = func(ctx, m, ins, arch) {...}` package var in daemon). Assert it is called once with `cfg.RunnerArch` after `Run` starts. Cancel ctx to stop.
  - `TestNewServer_ExposesBuildManager`: non-nil accessors.
- [ ] **Step 2: Run** `go test ./pkg/daemon/ ./pkg/api/ -run 'BuildManager|StartupReconcile'`. Expect FAIL.
- [ ] **Step 3: Implement.** In `Run`, after `Start()`, do `go startupReconcile(ctx, d.buildMgr, d.inspector, d.cfg.RunnerArch)`. Errors are logged via `d.state.AppendLog`.
- [ ] **Step 4: Run** `go test ./...` (repo root). Expect PASS.
- [ ] **Step 5: Commit** `feat(daemon): single shared build manager; reconcile images on startup`

### Task 6: Makefile — `start` no longer blocks on images

**Files:**
- Modify: `mk/stack.mk`

- [ ] **Step 1:** Change `start: check-env init-cache ensure-images bridge-start` to `start: check-env init-cache bridge-start`. Keep the `ensure-images` target and its `command -v orbctl` guard unchanged. After the dashboard URL line, add: `@echo "  • 🔨 Runner images & golden VMs build in the background — progress shows in the dashboard."`
- [ ] **Step 2: Verify** `make -n start | grep -c 'build-vm-base\|github-runner-'` prints `0`, and `make -n ensure-images` still lists both.
- [ ] **Step 3: Commit** `build(make): start no longer waits for runner images and golden VMs`

### Task 7: Dashboard build banner + `unavailable` rendering

**Files:**
- Create: `web/src/components/BuildBanner.ts`, `web/src/components/BuildBanner.test.ts`
- Modify: `web/src/layout/fragments/ambient-and-header.html` (banner container directly after `</header>`), `web/src/stream.ts` (`startStreams(imagesModal, banner)`), `web/src/app.ts`, `web/src/stream.test.ts`, `web/src/app.test.ts` (mock), `web/src/components/BuildImagesModal.ts` (`unavailable` card + ready count), `web/src/styles/theme.css`

**Interfaces:**
- Consumes: `ImageBuildProgress` with `items`, `current_index`, `trigger` (Task 3). `InfrastructureImageStatus.status` adds `"unavailable"` (Task 1).
- Produces:
  ```ts
  export type BannerView = { tone: "hidden" | "progress" | "error" | "ok"; text: string; jobsWaiting: boolean };
  export function describeBuild(p: ImageBuildProgress | null): BannerView;
  export function retryRequest(p: ImageBuildProgress): ImageBuildRequest; // {items: items.slice(current_index), trigger: "manual"}; no items → {target, arch}
  export class BuildBanner { constructor(onDetails: () => void); handleProgress(p: ImageBuildProgress): void; }
  ```
  The element id is `build-banner`. Buttons are `[Details]` (calls `onDetails` → `imagesModal.open()`), `[Cancel]` while building, and `[Retry]` on error (POST `/api/actions/build-image` with `retryRequest`). The `ok` tone auto-hides after 5 s.

- [ ] **Step 1: Write failing tests** (`BuildBanner.test.ts`)
  - `describeBuild(null)` → `tone "hidden"`.
  - Building, items `[{container,arm64,stale},{vm,amd64,missing}]`, `current_index: 1`, `current_step: "Installing Node via nvm…"`, `progress_pct: 41` → `tone "progress"`, text contains `"2 of 2"`, `"golden VM amd64"`, `"41%"`, and `jobsWaiting === true` (a missing item is not yet done).
  - All items stale, building → `jobsWaiting === false`, and the text says jobs keep running on the current image.
  - Failed with `error: "orbctl create timed out…"`, `current_index: 1` → `tone "error"`, text contains `"golden VM amd64"` and the error.
  - Status `ready` → `tone "ok"`.
  - `retryRequest resumes at current_index`: failed at index 1 of 3 → `items.length === 2`, first item equals the original `items[1]`.
  - `BuildImagesModal`: a test that an `unavailable` VM card renders the text "Not available — OrbStack not installed", and that the ready count denominator excludes it.
  - `stream.test.ts`: a `build_progress` event reaches both `modal.handleProgressEvent` and `banner.handleProgress`.
- [ ] **Step 2: Run** `cd web && pnpm test --run BuildBanner stream BuildImagesModal`. Expect FAIL.
- [ ] **Step 3: Implement.** On construction, the banner seeds itself from `GET /api/images` `active_build` (same client call the modal uses) so a reload mid-build shows it. Styling uses the existing theme variables (`--solar`, `--crimson`, `--accent-emerald`). Labels: kind `vm` → "golden VM", `container` → "runner image".
- [ ] **Step 4: Run** `cd web && pnpm test --run && pnpm build`. Expect PASS. Update snapshots in `__snapshots__` only where the banner container legitimately changed the shell.
- [ ] **Step 5: Commit** `feat(webui): build banner with live startup build progress; show unavailable VMs`

### Task 8: End-to-end verification (manual, no commit unless fixes)

- [ ] **Step 1:** `touch docker/start.sh && echo '# probe' >> docker/start.sh` (revert afterwards), then `make restart`. Expect the terminal to finish once the autoscaler container is up, with no runner-image or VM build output.
- [ ] **Step 2:** Open http://localhost:49505 within seconds. Expect the banner "Preparing runner images — 1 of 2: runner image arm64 …" (both container images stale because of the hash change). Details opens the modal with the live log.
- [ ] **Step 3:** Revert `docker/start.sh`, run `make restart`, and confirm the banner rebuilds once (hash back to the old value, so cached) and then shows "All runner images up to date".
- [ ] **Step 4 (no-OrbStack path):** `RUNZERO_BRIDGE_NO_LAUNCHD=1 make bridge-stop`, then restart only the autoscaler with `HOST_VM_BRIDGE_URL=none docker compose up -d autoscaler`. Expect VM cards to show "Not available — OrbStack not installed", no VM items in the banner, and `all_ready` to depend only on containers (`curl -s localhost:49505/api/images | jq .all_ready`). Restore with `make restart`.
- [ ] **Step 5:** Run `make test` (or `go test ./... && cd web && pnpm test --run`). Expect all PASS.
