import { dom } from "./dom";
import { updateSortHeaderIndicators } from "./sorting";
import { filterStorageKeys, state } from "./state";

/**
 * Restores each tab's persisted search filter into its input.
 */
export function restoreTabFilters() {
  const { runnersSearchInput, queueSearchInput, jobsSearchInput, repoSearchInput } = dom;
  if (runnersSearchInput)
    runnersSearchInput.value = localStorage.getItem(filterStorageKeys.runners) || "";
  if (queueSearchInput)
    queueSearchInput.value = localStorage.getItem(filterStorageKeys.queue) || "";
  if (jobsSearchInput) jobsSearchInput.value = localStorage.getItem(filterStorageKeys.jobs) || "";
  if (repoSearchInput) repoSearchInput.value = localStorage.getItem(filterStorageKeys.repos) || "";
}

/**
 * Switches between the card and table presentation, persisting the choice and toggling every list's views.
 */
export function setViewMode(mode: "cards" | "table") {
  const {
    viewModeCards,
    viewModeTable,
    selectViewModeSetting,
    runnersCardsView,
    runnersTableView,
    queueCardsView,
    queueTableView,
    reposCardsView,
    reposTableView,
    jobsCardsView,
    jobsTableView,
  } = dom;
  state.currentViewMode = mode;
  localStorage.setItem("runzero_display_mode", mode);
  const dashboard = document.querySelector<HTMLElement>(".dashboard-container");
  dashboard?.classList.toggle("view-mode-cards", mode === "cards");
  dashboard?.classList.toggle("view-mode-table", mode === "table");

  if (viewModeCards && viewModeTable) {
    viewModeCards.classList.toggle("active", mode === "cards");
    viewModeTable.classList.toggle("active", mode === "table");
  }

  if (selectViewModeSetting) {
    selectViewModeSetting.value = mode;
  }

  // Each list shows either its cards or its table.
  for (const [cards, table] of [
    [runnersCardsView, runnersTableView],
    [queueCardsView, queueTableView],
    [reposCardsView, reposTableView],
    [jobsCardsView, jobsTableView],
  ]) {
    if (cards && table) {
      cards.classList.toggle("hidden", mode !== "cards");
      table.classList.toggle("hidden", mode !== "table");
    }
  }
  updateSortHeaderIndicators();
}

/**
 * Switches between Grouped Runs and Individual Flat Jobs display mode.
 */
export function setGroupingMode(mode: "runs" | "jobs") {
  const { groupingModeRuns, groupingModeJobs } = dom;
  state.currentGroupingMode = mode;
  localStorage.setItem("runzero_grouping_mode", mode);

  if (groupingModeRuns && groupingModeJobs) {
    groupingModeRuns.classList.toggle("active", mode === "runs");
    groupingModeJobs.classList.toggle("active", mode === "jobs");
  }
}

/**
 * Turns project (repo) sections on or off; independent of the Jobs/Runs mode.
 */
export function toggleGroupByProject() {
  state.groupByProject = !state.groupByProject;
  localStorage.setItem("runzero_group_by_project", String(state.groupByProject));
  syncGroupByProjectButton();
}

/** Shows the project-grouping state on its toggle button. */
export function syncGroupByProjectButton() {
  const { groupByProjectToggle } = dom;
  if (!groupByProjectToggle) return;
  groupByProjectToggle.classList.toggle("active", state.groupByProject);
  groupByProjectToggle.setAttribute("aria-pressed", String(state.groupByProject));
}

/**
 * Toggles the visibility of GitHub-hosted workflow runs.
 */
export function toggleGitHubHosted() {
  const { btnToggleGithubHosted } = dom;
  state.showGitHubHosted = !state.showGitHubHosted;
  localStorage.setItem("runzero_show_github_hosted", String(state.showGitHubHosted));

  if (btnToggleGithubHosted) {
    btnToggleGithubHosted.textContent = state.showGitHubHosted
      ? "☁️ GitHub-Hosted: On"
      : "☁️ GitHub-Hosted: Off";
    btnToggleGithubHosted.classList.toggle("btn-crimson", state.showGitHubHosted);
    btnToggleGithubHosted.classList.toggle("btn-outline", !state.showGitHubHosted);
  }
}

/**
 * Activates one of the fleet control tabs and hides the others.
 */
export function setActiveTab(tab: "runners" | "queue" | "jobs" | "repos") {
  const {
    tabBtnRunners,
    tabBtnQueue,
    tabBtnJobs,
    tabBtnRepos,
    tabContentRunners,
    tabContentQueue,
    tabContentJobs,
    tabContentRepos,
    tabActionsRunners,
    tabActionsQueue,
    tabActionsJobs,
    tabActionsRepos,
  } = dom;
  state.currentTab = tab;

  const tabs = [
    { name: "runners", btn: tabBtnRunners, pane: tabContentRunners, actions: tabActionsRunners },
    { name: "queue", btn: tabBtnQueue, pane: tabContentQueue, actions: tabActionsQueue },
    { name: "jobs", btn: tabBtnJobs, pane: tabContentJobs, actions: tabActionsJobs },
    { name: "repos", btn: tabBtnRepos, pane: tabContentRepos, actions: tabActionsRepos },
  ];

  tabs.forEach((t) => {
    if (t.name === tab) {
      t.btn?.classList.add("active");
      t.pane?.classList.remove("hidden");
      t.actions?.classList.remove("hidden");
    } else {
      t.btn?.classList.remove("active");
      t.pane?.classList.add("hidden");
      t.actions?.classList.add("hidden");
    }
  });
}
