# Background image builds on start — design

Date: 2026-11-29 · Status: draft for approval

## Intent

`make start` / `make restart` currently block until both runner container images
(`local-github-runner:{arm64,amd64}`) and both golden OrbStack VMs
(`runzero-vm-base-{arm64,amd64}`) are built. A toolchain change (e.g. the Node 26
bump) means 20+ minutes of "cannot reach" in the browser with no idea what is
happening — and when a step hangs (the `orbctl create -a amd64` stall seen on
2026-11-29) there is no feedback at all.

Goal: the dashboard comes up as fast as the autoscaler image builds, and all
long image/VM work happens afterwards, **visibly, in the dashboard**.

## Goals

- `make start` returns once the stack is up; it no longer builds runner images or golden VMs.
- On boot the autoscaler checks every runner image/VM and builds what is missing or stale, on its own.
- The dashboard shows that work prominently (not only inside the images modal): what is building, the current step, progress, the log, and failures.
- Runner container images get a real staleness check, same as VMs already have.
- A hung build step fails with an error after a timeout instead of hanging forever.

## Non-goals

- Showing the build of the autoscaler image itself in the browser (the dashboard *is* that image; this stays in the terminal and takes ~1–2 min).
- Changing how golden VMs are provisioned or how runners are scheduled.
- Building images for arches excluded by `RUNNER_ARCH`.

## Anti-goals

- Jobs stalling just because a rebuild is running while a usable (older) image exists.
- Two build paths (Makefile vs dashboard) that drift apart.
- A rebuild on every boot when nothing changed (a cached build lasting seconds is acceptable; a full rebuild is not).

## Decisions (made by el-j)

- **Jobs during a rebuild — option A:** keep running jobs on the existing, outdated image/VM; switch to the new one when it is ready. Jobs only wait when no image exists at all. This already works: `docker build` replaces the tag atomically, and VM builds use staging → promote.
- **Approach 1:** the autoscaler starts the builds itself on boot through the existing `BuildManager` (runner images over the Docker socket, VMs handed to the host bridge). Rejected alternatives:
  - backgrounding `make ensure-images` and tailing its log: two build paths, no cancel, no structured progress, lost on restart;
  - having the host bridge own all startup builds: the dashboard is blind whenever the bridge is down, and it moves working code for no gain.
- **Add a staleness check for runner images**, provided it can be done safely (it can; see below).

## Design

### 1. Makefile (`mk/stack.mk`)

- `start` no longer depends on `ensure-images`: `start: check-env init-cache bridge-start` → `docker compose up -d --build`.
- `ensure-images` stays as an explicit target (CI, offline/manual use, `make build`), unchanged.
- The "stack is running" banner adds one line: image/VM builds continue in the dashboard.
- The bridge still has to start before compose (VM status/builds go through it), which is already the case.

### 2. One build manager per process

- Create the `BuildManager` once in the autoscaler process and pass it to both the scaler (`daemon.go`) and the API server (`api.NewServerWithDeps`), with the API's log and progress hooks. Every build, whoever triggers it, then shows in the dashboard, and the existing "one active build" guard covers everything.

### 3. Startup reconcile (new, in `pkg/builder` or `pkg/daemon`)

- Shortly after boot (once the API is serving), run `ImageInspector.Inspect` and collect each target that is `missing` or `stale`, filtered by `RUNNER_ARCH`.
- Build them **one at a time** through the shared manager, in this order: missing before stale, container before VM (minutes vs. tens of minutes), host arch before the other arch.
- This needs either a request that carries an explicit target list or a small queue in front of `TriggerBuild`; the builder chooses. The UI must be able to show "2 of 4" and what comes next.
- When the user triggers or cancels a build in the dashboard, that takes precedence: cancelling a reconcile build stops the remaining queue for this boot.
- Failures are logged and shown. They don't crash anything and aren't retried in a tight loop. The scaler's existing missing-image backoff still applies.

### 4. Runner-image staleness check

- **Hash:** SHA-256 over the runner build context (`docker/` files used by `docker/Dockerfile`: the Dockerfile, `start.sh`, `provision-toolchain.sh`, and anything else it `COPY`s), sorted by path, path + content. Short-hash it like `stampValue`.
- **Record:** builds made by `BuildManager.buildContainerImage` add `--label runzero.context-hash=<hash>`.
- **Check:** `inspectContainers` reads the label (`docker image inspect --format '{{ index .Config.Labels "runzero.context-hash" }}'`) and sets `IsStale` / `status: stale` when it differs or is absent.
- **Why it's safe:** a false "stale" only triggers a cached `docker build` (seconds when nothing really changed); a false "fresh" is no worse than today. Images built by `make build` / compose have no label and get rebuilt once on the next boot, which is cached and harmless. Optional: also set the label from `ensure-images` (the builder decides).
- The context lives at `/workspace/docker` (already mounted read-only into the autoscaler) and at `./docker` on the host, so both sides hash the same bytes.

### 5. Stall timeouts

- Wrap `orbctl create` in `BuildBaseImage` (`pkg/builder/rebuild.go`) in its own context timeout (proposal: 10 min, configurable via env). On timeout: delete the staging VM, emit `StatusFailed` with "orbctl create timed out (OrbStack image fetch stalled?)".
- No overall timeout on provisioning (the amd64 toolchain under emulation is legitimately slow). Optionally fail when no log output has appeared for N minutes; the builder decides whether that's cheap with the current executor.

### 5b. Hosts without OrbStack (Linux, macOS without OrbStack, Docker-only setups)

Golden VMs are OrbStack-only, but run-zero must work fully without OrbStack.

- Today, when neither the local `orbctl` nor the bridge can list VMs, the inspector reports
  both VMs as `missing`, and the bridge on a host without OrbStack reports the same. A startup
  reconcile would then try to build them, fail, and leave a permanent error banner.
- New VM status **`unavailable`**: used when `orbctl` can't be run locally and the bridge
  can't be reached or itself has no `orbctl`. The bridge's own inspector returns it as well.
- `unavailable` images are never queued by the reconcile, don't count against `all_ready`, and
  the modal/badge show them as "Not available — OrbStack or the host bridge is not reachable" (neutral, not an error); runner images report `unavailable` too when Docker cannot be reached.
- Container images are unaffected: they only need Docker, so a Docker-only host gets the
  full background build plus staleness behaviour.
- `make start` keeps working without OrbStack: it never calls `build-vm-base` (the existing
  `command -v orbctl` guard stays in `ensure-images`), and the bridge already falls back to `nohup` off macOS.

### 6. Dashboard

- A **build banner** under the header, visible on every view while any build runs or the most recent startup reconcile failed:

  ```
  ⟳ Preparing runner images — 2 of 4: golden VM amd64 · Installing Node via nvm… 41%   [Details] [Cancel]
  ⚠ Build failed: golden VM amd64 — orbctl create timed out                            [Details] [Retry]
  ✓ Runner images built                                                (auto-hides after a few seconds)
  ```

- [Details] opens the existing `BuildImagesModal` (live log, step, %). The banner listens to the same `build_progress` SSE events and needs a queue/plan field so it can show "2 of 4".
- If any queued target is **missing** (not just stale), the banner says that jobs needing it are waiting. Otherwise it says jobs keep running on the current image.
- The existing header image badge stays and should agree with the banner.

## Constraints

- Keep the TypeSpec/API types in sync (`check-spec` fails CI on stale committed types) when adding queue/plan fields to `ImageBuildProgress`.
- The bridge can be running older code than the autoscaler (#72). VM builds through the bridge must keep working against the current bridge API.
- Tests: the builder and dashboard packages have mutation testing (gremlins, Stryker). New logic needs real assertions, not only coverage.

## Left to the builder

- Where the reconcile lives (`daemon` vs `builder`), and whether to use a queue or an extended request.
- The exact timeout values and env var names.
- Whether `ensure-images` also stamps the label.
- Banner styling (follow the existing theme in `web/src/styles/theme.css`).
