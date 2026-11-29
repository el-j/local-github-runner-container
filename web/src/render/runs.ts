import { type CompletedJob, type QueuedJob } from "../api/client";
import { escapeHtml, formatDuration } from "../format";

/** A workflow run grouping containing multiple jobs. */
export interface GroupedRun<T> {
  runId: number;
  repo: string;
  workflowName: string;
  headBranch?: string;
  runUrl: string;
  jobs: T[];
  isGitHubHosted: boolean;
}

/**
 * Detects whether a job is executed on GitHub-hosted runners rather than self-hosted runners.
 */
export function isGitHubHostedJob(job: { labels?: string[]; runner_name?: string }): boolean {
  if (job.runner_name && /github actions|hosted/i.test(job.runner_name)) {
    return true;
  }
  const labels = job.labels ?? [];
  return labels.some(
    (l) =>
      /^(ubuntu|macos|windows)-(latest|\d+)/i.test(l) ||
      l.toLowerCase() === "github-hosted",
  );
}

/**
 * Groups a flat array of jobs by their workflow run (`run_id` + `repo`).
 */
export function groupJobsByRun<
  T extends {
    run_id?: number;
    repo: string;
    workflow_name?: string;
    head_branch?: string;
    labels?: string[];
    runner_name?: string;
    run_url?: string;
  },
>(jobs: T[]): GroupedRun<T>[] {
  const groups: GroupedRun<T>[] = [];
  const map = new Map<string, GroupedRun<T>>();

  for (const job of jobs) {
    const runId = job.run_id ?? 0;
    const key = `${job.repo}:${runId}`;
    let group = map.get(key);
    if (!group) {
      group = {
        runId,
        repo: job.repo,
        workflowName: job.workflow_name || "Workflow",
        headBranch: job.head_branch,
        runUrl:
          job.run_url ||
          (runId && job.repo ? `https://github.com/${job.repo}/actions/runs/${runId}` : ""),
        jobs: [],
        isGitHubHosted: isGitHubHostedJob(job),
      };
      map.set(key, group);
      groups.push(group);
    } else {
      if ((!group.workflowName || group.workflowName === "Workflow") && job.workflow_name) {
        group.workflowName = job.workflow_name;
      }
      if (!group.headBranch && job.head_branch) group.headBranch = job.head_branch;
      if (job.run_url) group.runUrl = job.run_url;
      if (isGitHubHostedJob(job)) group.isGitHubHosted = true;
    }
    group.jobs.push(job);
  }

  return groups;
}

/**
 * Renders a list of grouped queued runs as cards.
 */
export function renderGroupedQueueCards(runs: GroupedRun<QueuedJob>[]): string {
  return runs
    .map((run) => {
      const anyRunning = run.jobs.some((j) => j.status === "in_progress");
      const statusBadge = anyRunning
        ? '<span class="badge badge-pulse" style="font-size: 11px;">RUNNING</span>'
        : '<span class="badge badge-queued font-mono" style="font-size: 11px;">QUEUED</span>';

      const hostedBadge = run.isGitHubHosted
        ? '<span class="tech-chip cyan font-mono" style="font-size: 10px;">☁️ GITHUB-HOSTED</span>'
        : "";

      const minPos = Math.min(
        ...run.jobs.map((j) => j.queue_position ?? Number.MAX_SAFE_INTEGER),
      );
      const posTag =
        minPos !== Number.MAX_SAFE_INTEGER
          ? `<span class="priority-rank-badge font-mono" style="margin-right: 0.5rem;">Rank #${minPos}</span>`
          : "";

      const runLink = run.runUrl
        ? `<a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" style="color: var(--solar); text-decoration: none; font-weight: 700;">Run #${run.runId} ↗</a>`
        : `<span style="color: var(--solar); font-weight: 700;">Run #${run.runId}</span>`;

      const stackedJobsHtml = run.jobs
        .map((j) => {
          const isRunning = j.status === "in_progress";
          const jobBadge = isRunning
            ? '<span class="badge badge-pulse" style="font-size: 10px;">RUNNING</span>'
            : '<span class="badge badge-queued font-mono" style="font-size: 10px;">QUEUED</span>';

          const labels = (j.labels ?? [])
            .filter((l) => l !== "self-hosted")
            .map(
              (l) =>
                `<span class="tech-chip ${l === "arm64" ? "solar" : "cyan"} font-mono" style="font-size: 9px;">${escapeHtml(l.toUpperCase())}</span>`,
            )
            .join(" ");

          const duration = formatDuration(j.started_at || j.created_at);

          return `
            <div class="stacked-job-item" style="padding: 6px 10px; background: rgba(255,255,255,0.03); border: 1px solid rgba(255,255,255,0.05); border-radius: 4px; display: flex; justify-content: space-between; align-items: center; gap: 8px;">
              <div style="display: flex; align-items: center; gap: 8px; min-width: 0; flex-wrap: wrap;">
                ${jobBadge}
                <a href="${escapeHtml(j.html_url)}" target="_blank" rel="noopener noreferrer" style="font-size: 13px; font-weight: 600; color: var(--text-main); text-decoration: none;">
                  ${escapeHtml(j.name)} ↗
                </a>
                ${j.queue_position ? `<span class="priority-rank-badge font-mono" style="font-size: 10px;">#${j.queue_position}</span>` : ""}
                ${j.waiting_reason ? `<span style="font-size: 10px; color: var(--solar); font-family: var(--font-mono);">⏱ ${escapeHtml(j.waiting_reason)}</span>` : ""}
              </div>
              <div style="display: flex; align-items: center; gap: 8px;">
                ${labels ? `<div>${labels}</div>` : ""}
                <span class="font-mono" style="font-size: 11px; color: ${isRunning ? "var(--emerald)" : "var(--text-muted)"};">${duration}</span>
                <button class="btn btn-xs btn-outline action-btn" data-action="prioritize" data-repo="${escapeHtml(j.repo)}" data-run-id="${j.run_id}" title="Prioritize job directly">⚡</button>
              </div>
            </div>
          `;
        })
        .join("");

      return `
        <div class="job-queue-card run-group-card" data-run-id="${run.runId}" style="background: rgba(255,255,255,0.02); border: 1px solid var(--border-subtle); border-radius: var(--radius-sm); padding: 12px 16px; margin-bottom: 8px;">
          <div style="display: flex; justify-content: space-between; align-items: flex-start; gap: 12px;">
            <div style="display: flex; flex-direction: column; gap: 4px;">
              <div style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap;">
                ${posTag}
                ${statusBadge}
                ${hostedBadge}
                <span style="font-weight: 700; font-size: 14px; color: var(--text-main);">
                  ${escapeHtml(run.workflowName)}
                </span>
              </div>
              <div style="font-size: 12px; color: var(--text-muted); display: flex; align-items: center; gap: 8px; flex-wrap: wrap;">
                <span class="font-mono" style="color: var(--text-main); font-weight: 600;">${escapeHtml(run.repo)}</span>
                <span>•</span>
                ${runLink}
                ${run.headBranch ? `<span>•</span><span class="font-mono" style="color: var(--cyan);">${escapeHtml(run.headBranch)}</span>` : ""}
                <span>•</span>
                <span class="font-mono">${run.jobs.length} ${run.jobs.length === 1 ? "job" : "jobs"}</span>
              </div>
            </div>
          </div>
          <div class="run-jobs-stack" style="margin-top: 10px; display: flex; flex-direction: column; gap: 6px;">
            ${stackedJobsHtml}
          </div>
          <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 10px; padding-top: 8px; border-top: 1px solid rgba(255,255,255,0.04);">
            <button class="btn btn-xs btn-outline action-btn" data-action="prioritize" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">⚡ Run Now</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="cancel" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">✕ Cancel Run</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="rerun" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">↺ Re-run All</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="rerun-failed" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">↻ Re-run Failed</button>
          </div>
        </div>
      `;
    })
    .join("");
}

/**
 * Renders a list of grouped queued runs as table rows.
 */
export function renderGroupedQueueTable(runs: GroupedRun<QueuedJob>[]): string {
  return runs
    .map((run) => {
      const anyRunning = run.jobs.some((j) => j.status === "in_progress");
      const minPos = Math.min(
        ...run.jobs.map((j) => j.queue_position ?? Number.MAX_SAFE_INTEGER),
      );
      const posLabel = minPos !== Number.MAX_SAFE_INTEGER ? `#${minPos}` : "—";
      const duration = formatDuration(run.jobs[0]?.started_at || run.jobs[0]?.created_at);

      const stackedJobRows = run.jobs
        .map(
          (j) => `
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: 11px;">
              <div style="display: flex; align-items: center; gap: 6px;">
                <span class="badge ${j.status === "in_progress" ? "badge-pulse" : "badge-queued"} font-mono" style="font-size: 9px; padding: 1px 4px;">
                  ${j.status === "in_progress" ? "RUN" : "Q"}
                </span>
                <a href="${escapeHtml(j.html_url)}" target="_blank" rel="noopener noreferrer" style="color: var(--text-main); font-weight: 500;">
                  ${escapeHtml(j.name)} ↗
                </a>
              </div>
              <button class="btn btn-xs btn-outline action-btn" data-action="prioritize" data-repo="${escapeHtml(j.repo)}" data-run-id="${j.run_id}" title="Prioritize job" style="padding: 1px 5px; font-size: 10px;">⚡</button>
            </div>
          `,
        )
        .join("");

      return `
        <tr class="stacked-run-row">
          <td>
            <span class="priority-rank-badge font-mono">${posLabel}</span>
          </td>
          <td>
            <span class="badge ${anyRunning ? "badge-pulse" : "badge-queued"} font-mono" style="font-size: 10px;">
              ${anyRunning ? "RUNNING" : "QUEUED"}
            </span>
            ${run.isGitHubHosted ? `<div style="margin-top: 2px;"><span class="tech-chip cyan font-mono" style="font-size: 9px;">☁️ GITHUB</span></div>` : ""}
          </td>
          <td>
            <div style="font-weight: 700; font-size: 13px;">${escapeHtml(run.workflowName)}</div>
            <div class="stacked-jobs-list" style="margin-top: 4px; display: flex; flex-direction: column; gap: 3px;">
              ${stackedJobRows}
            </div>
          </td>
          <td>
            ${
              run.runUrl
                ? `<a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" style="color: var(--solar); font-weight: 700;">Run #${run.runId} ↗</a>`
                : `<span style="color: var(--solar); font-weight: 700;">Run #${run.runId}</span>`
            }
            <div style="font-size: 10px; color: var(--text-muted);">${run.jobs.length} ${run.jobs.length === 1 ? "job" : "jobs"}</div>
          </td>
          <td>
            <div class="font-mono" style="font-weight: 600;">${escapeHtml(run.repo)}</div>
            ${run.headBranch ? `<div class="font-mono" style="font-size: 10px; color: var(--cyan);">${escapeHtml(run.headBranch)}</div>` : ""}
          </td>
          <td>
            <span class="font-mono" style="font-size: 11px;">${run.jobs.length} stacked</span>
          </td>
          <td>
            <span class="font-mono" style="font-size: 11px;">${duration}</span>
          </td>
          <td style="text-align: right; white-space: nowrap;">
            <button class="btn btn-xs btn-outline action-btn" data-action="prioritize" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}" title="Run Now">⚡</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="cancel" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}" title="Cancel Run">✕</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="rerun" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}" title="Re-run All">↺</button>
            <button class="btn btn-xs btn-outline action-btn" data-action="rerun-failed" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}" title="Re-run Failed">↻</button>
          </td>
        </tr>
      `;
    })
    .join("");
}

/**
 * Renders a list of grouped completed runs as cards.
 */
export function renderGroupedCompletedCards(runs: GroupedRun<CompletedJob>[]): string {
  return runs
    .map((run) => {
      const allSuccess = run.jobs.every((j) => (j.conclusion || "").toLowerCase() === "success");
      const anyFailure = run.jobs.some((j) => (j.conclusion || "").toLowerCase() === "failure");
      const statusText = allSuccess ? "SUCCESS" : anyFailure ? "FAILURE" : "COMPLETED";
      const headerKind = allSuccess ? "badge-live" : "badge-danger";
      const completedTime = run.jobs[0]?.completed_at
        ? new Date(run.jobs[0].completed_at).toLocaleString()
        : "—";

      const stackedJobsHtml = run.jobs
        .map((j) => {
          const isSuccess = (j.conclusion || "").toLowerCase() === "success";
          const jobKind = isSuccess ? "badge-live" : "badge-danger";
          const conclusionText = (j.conclusion || "unknown").toUpperCase();
          const reason = j.failure_reason || j.failed_step;

          return `
            <div class="stacked-job-item" style="padding: 6px 10px; background: rgba(255,255,255,0.03); border-left: 3px solid ${isSuccess ? "var(--emerald)" : "var(--crimson)"}; border-radius: 4px; display: flex; flex-direction: column; gap: 4px;">
              <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
                <div style="display: flex; align-items: center; gap: 6px;">
                  <span class="badge ${jobKind} font-mono" style="font-size: 9px;">${conclusionText}</span>
                  <a href="${escapeHtml(j.html_url || run.runUrl)}" target="_blank" rel="noopener noreferrer" style="font-size: 13px; font-weight: 600; color: var(--text-main); text-decoration: none;">
                    ${escapeHtml(j.name)} ↗
                  </a>
                </div>
                ${j.duration_sec !== undefined ? `<span class="font-mono" style="font-size: 11px; color: var(--text-muted);">${j.duration_sec}s</span>` : ""}
              </div>
              ${reason ? `<div style="font-size: 11px; color: var(--solar);">${escapeHtml(reason)}</div>` : ""}
            </div>
          `;
        })
        .join("");

      return `
        <article class="glass-panel run-group-card" style="padding: 1rem 1.1rem; display: flex; flex-direction: column; gap: 0.7rem; border-left: 3px solid ${allSuccess ? "var(--emerald)" : "var(--crimson)"};">
          <div style="display: flex; justify-content: space-between; align-items: flex-start; gap: 1rem; flex-wrap: wrap;">
            <div style="display: flex; flex-direction: column; gap: 0.2rem; min-width: 0;">
              <div style="display: flex; align-items: center; gap: 0.5rem; flex-wrap: wrap;">
                <span class="badge ${headerKind} font-mono" style="font-size: 10px;">${statusText}</span>
                ${run.isGitHubHosted ? '<span class="tech-chip cyan font-mono" style="font-size: 10px;">☁️ GITHUB-HOSTED</span>' : ""}
                <a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" style="font-weight: 700; color: var(--text-main); text-decoration: none;">
                  ${escapeHtml(run.workflowName)} #${run.runId}
                </a>
              </div>
              <div style="font-size: 0.82rem; color: var(--text-muted); display: flex; flex-wrap: wrap; gap: 0.5rem;">
                <span class="font-mono">${escapeHtml(run.repo)}</span>
                ${run.headBranch ? `<span>•</span><span class="font-mono">${escapeHtml(run.headBranch)}</span>` : ""}
                <span>•</span>
                <span class="font-mono">${run.jobs.length} ${run.jobs.length === 1 ? "job" : "jobs"}</span>
              </div>
            </div>
            <div style="font-size: 0.8rem; color: var(--text-muted); text-align: right;">
              <div class="font-mono">${completedTime}</div>
            </div>
          </div>
          <div class="run-jobs-stack" style="display: flex; flex-direction: column; gap: 6px;">
            ${stackedJobsHtml}
          </div>
          <div style="display: flex; justify-content: flex-end; gap: 0.5rem; align-items: center; flex-wrap: wrap;">
            <a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" class="btn btn-xs btn-outline font-mono">Open Run in GitHub</a>
            ${
              !allSuccess
                ? `<button class="btn btn-xs btn-outline job-rerun-btn font-mono" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">↻ Retry failed jobs</button>`
                : ""
            }
          </div>
        </article>
      `;
    })
    .join("");
}

/**
 * Renders a list of grouped completed runs as table rows.
 */
export function renderGroupedCompletedTable(runs: GroupedRun<CompletedJob>[]): string {
  return runs
    .map((run) => {
      const allSuccess = run.jobs.every((j) => (j.conclusion || "").toLowerCase() === "success");
      const statusClass = allSuccess ? "jobs-status-success" : "jobs-status-failed";
      const statusText = allSuccess ? "SUCCESS" : "FAILED";
      const completedTime = run.jobs[0]?.completed_at
        ? new Date(run.jobs[0].completed_at).toLocaleString()
        : "—";

      const stackedJobRows = run.jobs
        .map((j) => {
          const isSuccess = (j.conclusion || "").toLowerCase() === "success";
          const pillClass = isSuccess ? "jobs-status-success" : "jobs-status-failed";
          return `
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 6px; font-size: 11px;">
              <div style="display: flex; align-items: center; gap: 4px;">
                <span class="jobs-status-pill ${pillClass} font-mono" style="font-size: 8px; padding: 1px 4px;">${(j.conclusion || "unknown").toUpperCase()}</span>
                <a href="${escapeHtml(j.html_url || run.runUrl)}" target="_blank" rel="noopener noreferrer" style="color: var(--text-main);">
                  ${escapeHtml(j.name)} ↗
                </a>
              </div>
              ${j.duration_sec !== undefined ? `<span class="font-mono" style="font-size: 10px; color: var(--text-muted);">${j.duration_sec}s</span>` : ""}
            </div>
          `;
        })
        .join("");

      return `
        <tr class="stacked-completed-row">
          <td><span class="jobs-status-pill ${statusClass} font-mono">${statusText}</span></td>
          <td>
            <div class="jobs-table-job">
              <a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" class="jobs-table-job-link">${escapeHtml(run.workflowName)} #${run.runId}</a>
              <div class="jobs-table-repo font-mono">${escapeHtml(run.repo)}</div>
              <div class="stacked-jobs-list" style="margin-top: 4px; display: flex; flex-direction: column; gap: 3px;">
                ${stackedJobRows}
              </div>
            </div>
          </td>
          <td>
            <div class="jobs-table-reason">${run.jobs.length} jobs in run</div>
          </td>
          <td class="font-mono">—</td>
          <td class="font-mono">${completedTime}</td>
          <td>
            <div class="jobs-table-actions">
              <a href="${escapeHtml(run.runUrl)}" target="_blank" rel="noopener noreferrer" class="btn btn-xs btn-outline font-mono jobs-action-btn">
                <span class="jobs-action-icon">↗</span><span class="jobs-action-text">GitHub</span>
              </a>
              ${
                !allSuccess
                  ? `<button class="btn btn-xs btn-outline job-rerun-btn font-mono jobs-action-btn" data-repo="${escapeHtml(run.repo)}" data-run-id="${run.runId}">
                      <span class="jobs-action-icon">↻</span><span class="jobs-action-text">Retry failed</span>
                    </button>`
                  : ""
              }
            </div>
          </td>
        </tr>
      `;
    })
    .join("");
}
