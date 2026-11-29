import { describe, expect, it } from "vitest";
import { type QueuedJob } from "../api/client";
import {
  groupJobsByRun,
  isGitHubHostedJob,
  renderGroupedCompletedCards,
  renderGroupedCompletedTable,
  renderGroupedQueueCards,
  renderGroupedQueueTable,
} from "./runs";

describe("isGitHubHostedJob", () => {
  it("detects GitHub-hosted runners by runner_name", () => {
    expect(isGitHubHostedJob({ runner_name: "GitHub Actions 2" })).toBe(true);
    expect(isGitHubHostedJob({ runner_name: "hosted-agent-1" })).toBe(true);
    expect(isGitHubHostedJob({ runner_name: "runzero-j123-amd64" })).toBe(false);
  });

  it("detects GitHub-hosted runners by labels", () => {
    expect(isGitHubHostedJob({ labels: ["ubuntu-latest"] })).toBe(true);
    expect(isGitHubHostedJob({ labels: ["macos-14"] })).toBe(true);
    expect(isGitHubHostedJob({ labels: ["windows-latest"] })).toBe(true);
    expect(isGitHubHostedJob({ labels: ["github-hosted"] })).toBe(true);
    expect(isGitHubHostedJob({ labels: ["self-hosted", "arm64", "linux"] })).toBe(false);
    expect(isGitHubHostedJob({ labels: ["linux", "arm64"] })).toBe(false);
    expect(isGitHubHostedJob({})).toBe(false);
  });
});

describe("groupJobsByRun", () => {
  it("groups jobs by repo and run_id, filling group metadata", () => {
    const j1: QueuedJob = {
      id: 1,
      run_id: 100,
      name: "job-1",
      repo: "org/repo-a",
      status: "queued",
      labels: ["self-hosted"],
      html_url: "http://job1",
    };
    const j2: QueuedJob = {
      id: 2,
      run_id: 100,
      name: "job-2",
      repo: "org/repo-a",
      workflow_name: "CI Workflow",
      head_branch: "feature-x",
      run_url: "http://run100",
      status: "in_progress",
      labels: ["ubuntu-latest"],
      html_url: "http://job2",
    };
    const j3: QueuedJob = {
      id: 3,
      run_id: 200,
      name: "job-3",
      repo: "org/repo-b",
      status: "queued",
      labels: [],
      html_url: "http://job3",
    };
    const j4: QueuedJob = {
      id: 4,
      run_id: 0,
      name: "job-4",
      repo: "",
      status: "queued",
      labels: [],
      html_url: "http://job4",
    };

    const grouped = groupJobsByRun([j1, j2, j3, j4]);
    expect(grouped).toHaveLength(3);

    expect(grouped[0].runId).toBe(100);
    expect(grouped[0].workflowName).toBe("CI Workflow");
    expect(grouped[0].headBranch).toBe("feature-x");
    expect(grouped[0].runUrl).toBe("http://run100");
    expect(grouped[0].isGitHubHosted).toBe(true);
    expect(grouped[0].jobs).toHaveLength(2);

    expect(grouped[1].runId).toBe(200);
    expect(grouped[1].workflowName).toBe("Workflow");
    expect(grouped[1].runUrl).toBe("https://github.com/org/repo-b/actions/runs/200");
    expect(grouped[1].isGitHubHosted).toBe(false);

    expect(grouped[2].runId).toBe(0);
    expect(grouped[2].runUrl).toBe("");
  });
});

describe("renderGroupedQueueCards and renderGroupedQueueTable", () => {
  const queuedRuns = groupJobsByRun([
    {
      id: 10,
      run_id: 50,
      name: "build",
      workflow_name: "Build & Test",
      repo: "my-org/core",
      head_branch: "main",
      run_url: "http://run50",
      status: "in_progress",
      queue_position: 1,
      started_at: "2026-01-01T00:00:00Z",
      labels: ["arm64"],
      html_url: "http://job10",
    },
    {
      id: 11,
      run_id: 50,
      name: "test",
      repo: "my-org/core",
      status: "queued",
      queue_position: 2,
      waiting_reason: "slot limit",
      created_at: "2026-01-01T00:01:00Z",
      labels: ["linux"],
      html_url: "http://job11",
    },
    {
      id: 20,
      run_id: 60,
      name: "lint",
      workflow_name: "Linting",
      repo: "my-org/docs",
      status: "queued",
      labels: ["ubuntu-latest"],
      html_url: "http://job20",
    },
    {
      id: 30,
      run_id: undefined as unknown as number,
      name: "orphan",
      repo: "",
      status: "queued",
      labels: undefined as unknown as string[],
      html_url: "http://orphan",
    },
  ]);

  it("renders queue cards with status, rank, labels and buttons", () => {
    const html = renderGroupedQueueCards(queuedRuns);
    expect(html).toContain("Build &amp; Test");
    expect(html).toContain("Rank #1");
    expect(html).toContain("RUNNING");
    expect(html).toContain("ARM64");
    expect(html).toContain("slot limit");
    expect(html).toContain("☁️ GITHUB-HOSTED");
    expect(html).toContain("⚡ Run Now");
    expect(html).toContain("✕ Cancel Run");
  });

  it("renders queue table rows with stacked entries", () => {
    const html = renderGroupedQueueTable(queuedRuns);
    expect(html).toContain("stacked-run-row");
    expect(html).toContain("#1");
    expect(html).toContain("Build &amp; Test");
    expect(html).toContain("RUNNING");
    expect(html).toContain("☁️ GITHUB");
    expect(html).toContain("Run #50 ↗");
    expect(html).toContain("2 jobs");
    expect(html).toContain("Cancel Run");
  });
});

describe("renderGroupedCompletedCards and renderGroupedCompletedTable", () => {
  const completedRuns = groupJobsByRun([
    {
      id: 101,
      run_id: 70,
      name: "build",
      workflow_name: "Release Pipeline",
      repo: "my-org/app",
      head_branch: "release-v1",
      run_url: "http://run70",
      conclusion: "success",
      duration_sec: 120,
      completed_at: "2026-01-02T12:00:00Z",
      labels: ["self-hosted"],
      html_url: "http://job101",
    },
    {
      id: 102,
      run_id: 70,
      name: "test",
      repo: "my-org/app",
      conclusion: "success",
      duration_sec: 45,
      completed_at: "2026-01-02T12:01:00Z",
      labels: ["self-hosted"],
      html_url: "http://job102",
    },
    {
      id: 201,
      run_id: 80,
      name: "deploy",
      workflow_name: "Production Deploy",
      repo: "my-org/app",
      conclusion: "failure",
      failure_reason: "Timed out connecting to registry",
      duration_sec: 60,
      completed_at: "2026-01-02T13:00:00Z",
      labels: ["ubuntu-latest"],
      html_url: "http://job201",
    },
    {
      id: 301,
      run_id: 90,
      name: "custom",
      workflow_name: "Custom Run",
      repo: "my-org/app",
      conclusion: "cancelled",
      failed_step: "step-lint",
      labels: [],
      html_url: "",
    },
    {
      id: 401,
      run_id: 110,
      name: "empty",
      repo: "my-org/app",
      conclusion: "",
      labels: [],
      html_url: "",
    },
  ]);

  it("renders completed cards with success, failure reasons, and retry buttons", () => {
    const html = renderGroupedCompletedCards(completedRuns);
    expect(html).toContain("Release Pipeline");
    expect(html).toContain("SUCCESS");
    expect(html).toContain("Production Deploy");
    expect(html).toContain("FAILURE");
    expect(html).toContain("Timed out connecting to registry");
    expect(html).toContain("☁️ GITHUB-HOSTED");
    expect(html).toContain("COMPLETED");
    expect(html).toContain("Retry failed jobs");
  });

  it("renders completed table rows with stacked entries and links", () => {
    const html = renderGroupedCompletedTable(completedRuns);
    expect(html).toContain("stacked-completed-row");
    expect(html).toContain("SUCCESS");
    expect(html).toContain("FAILED");
    expect(html).toContain("Release Pipeline #70");
    expect(html).toContain("2 jobs in run");
    expect(html).toContain("Retry failed");
  });
});
