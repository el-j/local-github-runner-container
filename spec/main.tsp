import "@typespec/http";
import "@typespec/rest";
import "@typespec/openapi3";

using TypeSpec.Http;
using TypeSpec.Rest;

/**
 * RunZero Autoscaler & Cloud-Native CI Control Plane API.
 * Single source of truth for the RunZero fleet management, queue dispatch,
 * workflow execution, fullstack cache control, and live dynamic settings.
 */
@service(#{
  title: "RunZero API"
})
namespace RunZero;

// =============================================================================
// Domain Models
// =============================================================================

/** Information about an ephemeral runner instance */
model RunnerInfo {
  id: string;
  name: string;
  status: string;
  state: string;
  target_repo: string;
  target_arch: string;
  backend: string;
  platform?: string;
  created_at?: string;
  job_id?: int64;
  run_id?: int64;
  job_url?: string;
  run_url?: string;
  job_name?: string;
  workflow_name?: string;
  stages_done?: int32;
  stages_total?: int32;
  steps_completed?: int32;
  steps_total?: int32;
  current_step?: string;
  progress_pct?: int32;
  steps?: StepInfo[];
  provider?: "github" | "gitlab" | string;
  provider_instance?: string;
  origin?: "local" | "cloud" | "external";
  is_cloud?: boolean;
  tags?: string[];
}

/** One step (stage) of a workflow job */
model StepInfo {
  number: int32;
  name: string;
  status: string;
}

/** Information about a queued or running workflow job */
model QueuedJob {
  id: int64;
  run_id: int64;
  name: string;
  workflow_name?: string;
  head_branch?: string;
  run_attempt?: int32;
  status: "queued" | "in_progress" | string;
  created_at?: string;
  started_at?: string;
  labels: string[];
  html_url: string;
  repo: string;
  queue_position?: int32 | null;
  waiting_reason?: string;
  run_url?: string;
  runner_name?: string;
  stages_done?: int32;
  stages_total?: int32;
  steps_completed?: int32;
  steps_total?: int32;
  current_step?: string;
  progress_pct?: int32;
  steps?: StepInfo[];
}

/** GitHub Actions billing summary */
model ActionsBilling {
  included_minutes?: int32;
  total_minutes_used?: int32;
  total_paid_minutes_used?: int32;
}

/** Complete snapshot of the fleet, runner slots, and job queues */
model FleetState {
  runners: RunnerInfo[];
  queued_jobs: QueuedJob[];
  busy_runners: int32;
  max_runners: int32;
  max_runners_macos?: int32;
  max_runners_windows?: int32;
  platform_drivers?: Record<string>;
  free_slots: int32;
  repo_priority: string[];
  paused_repos: string[];
  rate_limit_remaining?: int32;
  rate_limit_limit?: int32;
  actions_billing?: ActionsBilling;
}

/** Update payload for repository priority ordering and pause states */
model RepoPriorityAction {
  priority: string[];
  paused: string[];
}

/** Workflow run action request (cancel, re-run, or re-run failed) */
model WorkflowActionRequest {
  repo: string;
  run_id: int64;
  action: "cancel" | "rerun" | "rerun-failed";
}

/** Manual runner control action */
model RunnerControlAction {
  runner_id?: string;
  action: "start" | "stop" | "drain" | "pause" | "resume";
  repo?: string;
  arch?: string;
  backend?: string;
  cpus?: int32;
  memory_mb?: int32;
}

/** Live runtime system configuration */
model SystemSettings {
  access_token_configured?: boolean;
  access_token?: string;
  owner?: string;
  org?: string;
  auto_discover?: boolean;
  active_days?: int32;
  runner_backend?: string;
  auto_route_vm?: boolean;
  vm_trigger_labels?: string[];
  docker_network?: string;
  runner_arch?: string;
  min_runners?: int32;
  max_runners?: int32;
  max_runners_macos?: int32;
  max_runners_windows?: int32;
  runner_cpus?: int32;
  runner_memory?: string;
  poll_interval?: int32;
  discovery_interval?: int32;
  proxies_enabled?: boolean;
  cache_enabled?: boolean;
  host_cache_dir?: string;
  native_arch_override?: string;
}

/** Storage usage for a specific cache category */
model CacheCategoryUsage {
  category: string;
  bytes: int64;
  human_readable: string;
}

/** Overall cache statistics */
model CacheStats {
  total_bytes: int64;
  total_human: string;
  categories: CacheCategoryUsage[];
}

/** Cache purge request */
model CachePurgeRequest {
  category?: string;
  repo?: string;
  all?: boolean;
}

/** Generic success response */
model SuccessResponse {
  ok: boolean;
  message?: string;
}

/** Log line entry */
model LogEntry {
  timestamp: string;
  message: string;
}

/** Logs response payload */
model LogsResponse {
  logs: LogEntry[];
}

/** Retained log tail of a runner that has already been removed */
model RunnerLogResponse {
  name: string;
  log: string;
}

/** Result of pruning finished runners */
model PruneResponse {
  ok: boolean;
  message: string;
  pruned: int32;
}

/** Legacy clean-cache request */
model CleanCacheRequest {
  category?: string;
}

/** Legacy clean-cache response */
model CleanCacheResponse {
  status: string;
  cleared: string[];
}

/** Generic error response */
@error
model ErrorResponse {
  error: string;
  details?: string;
}

/** Status of a golden base image or runner container */
model InfrastructureImageStatus {
  id: string;
  name: string;
  kind: "orbstack-vm" | "docker-container" | string;
  arch: "arm64" | "amd64" | string;
  exists: boolean;
  is_stale: boolean;
  version?: string;
  size_bytes?: int64;
  size_human?: string;
  created_at?: string;
  /** "unavailable": this image kind cannot exist on this host (golden VMs without OrbStack) */
  status: "ready" | "missing" | "stale" | "building" | "failed" | "unavailable" | string;
}

/** Real-time progress of an in-flight image build */
model ImageBuildProgress {
  build_id: string;
  target: "all" | "vm" | "container" | string;
  arch: string;
  status: "idle" | "building" | "success" | "failed" | string;
  progress_pct: int32;
  current_step: string;
  started_at: string;
  completed_at?: string;
  error?: string;
  log_lines?: string[];
  /** Ordered images this build covers */
  items?: ImageBuildItem[];
  /** Index into items of the image being built (or the one that failed) */
  current_index: int32;
  /** Who started the build */
  trigger?: "startup" | "manual" | "auto" | string;
}

/** One image a build covers */
model ImageBuildItem {
  kind: "container" | "vm" | string;
  arch: "arm64" | "amd64" | string;
  /** Why it is built: missing or stale (startup check), or requested by hand */
  reason: "missing" | "stale" | "requested" | string;
}

/** Overall status of all required infrastructure images */
model ImagesStatusResponse {
  vm_images: InfrastructureImageStatus[];
  container_images: InfrastructureImageStatus[];
  all_ready: boolean;
  active_build?: ImageBuildProgress | null;
}

/** Request payload to trigger image builds */
model ImageBuildRequest {
  target: "all" | "vm" | "container" | string;
  arch?: "all" | "arm64" | "amd64" | string;
  force?: boolean;
  /** Explicit images to build; replaces the target/arch expansion when set */
  items?: ImageBuildItem[];
  trigger?: "startup" | "manual" | "auto" | string;
}

// =============================================================================
// API Operations
// =============================================================================

@route("/api")
namespace Api {
  /** Get current system and autoscaler status (alias of getFleet) */
  @get
  @route("/status")
  op getStatus(): FleetState | ErrorResponse;

  /** Get current fleet state, active runners, and queued workflow jobs */
  @get
  @route("/fleet")
  op getFleet(): FleetState | ErrorResponse;

  /** Get in-memory daemon circular log lines */
  @get
  @route("/logs")
  op getLogs(): LogsResponse | ErrorResponse;

  /** Get the log tail retained from a runner after its container/VM was removed */
  @get
  @route("/runner-log")
  op getRunnerLog(@query name: string): RunnerLogResponse | ErrorResponse;

  /** Server-Sent Events real-time event stream */
  @get
  @route("/stream")
  op streamEvents(): string;

  /** Server-Sent Events real-time event stream (alias of /stream) */
  @get
  @route("/events")
  op streamEventsAlias(): string;

  /** Remove finished runners, retaining their log tails */
  @post
  @route("/actions/prune")
  op pruneRunners(): PruneResponse | ErrorResponse;

  /** Legacy cache clean action */
  @post
  @route("/actions/clean-cache")
  op cleanCache(@body payload: CleanCacheRequest): CleanCacheResponse | ErrorResponse;

  /** Update repository priority order and pause states */
  @post
  @route("/actions/repo-priority")
  op updateRepoPriority(@body payload: RepoPriorityAction): SuccessResponse | ErrorResponse;

  /** Cancel, re-run, or re-run failed workflow runs via GitHub API */
  @post
  @route("/actions/workflow")
  op triggerWorkflowAction(@body payload: WorkflowActionRequest): SuccessResponse | ErrorResponse;

  /** Manual runner controls: stop a runner, spawn an extra runner, or pause dispatch */
  @post
  @route("/actions/runner")
  op controlRunner(@body payload: RunnerControlAction): SuccessResponse | ErrorResponse;

  /** Get live effective system settings and origins */
  @get
  @route("/settings")
  op getSettings(): SystemSettings | ErrorResponse;

  /** Mutate system settings dynamically at runtime without requiring restart */
  @post
  @route("/settings")
  op updateSettings(@body payload: SystemSettings): SuccessResponse | ErrorResponse;

  /** Get multi-tier host and package cache usage statistics */
  @get
  @route("/cache")
  op getCacheStats(): CacheStats | ErrorResponse;

  /** Evict specific cache categories or purge entire host cache */
  @post
  @route("/cache/purge")
  op purgeCache(@body payload: CachePurgeRequest): SuccessResponse | ErrorResponse;

  /** Inspect infrastructure image readiness for VMs and runner containers */
  @get
  @route("/images")
  op getImages(): ImagesStatusResponse | ErrorResponse;

  /** Trigger asynchronous build for golden VMs, container runners, or both */
  @post
  @route("/actions/build-image")
  op triggerImageBuild(@body payload: ImageBuildRequest): ImageBuildProgress | ErrorResponse;

  /** Cancel currently in-flight image build job */
  @post
  @route("/actions/build-image/cancel")
  op cancelImageBuild(): SuccessResponse | ErrorResponse;

  /** Get active or specific image build progress */
  @get
  @route("/images/build/{id}")
  op getImageBuildProgress(@path id: string): ImageBuildProgress | ErrorResponse;
}

