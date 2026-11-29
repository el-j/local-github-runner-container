import { describe, expect, it, vi } from "vitest";

const m = vi.hoisted(() => ({
  order: [] as string[],
  onDetails: (() => {}) as () => void,
}));
const track = (name: string) => vi.fn(() => void m.order.push(name));

vi.mock("./layout/renderDashboardShell", () => ({ renderDashboardShell: track("shell") }));
vi.mock("./dom", () => ({ initDom: track("dom"), dom: {} }));
vi.mock("./view", () => ({
  restoreTabFilters: track("filters"),
  setViewMode: track("viewMode"),
  setGroupingMode: track("groupingMode"),
  syncGroupByProjectButton: track("projectButton"),
  setActiveTab: track("tab"),
}));
vi.mock("./handlers", () => ({ initHandlers: track("handlers") }));
vi.mock("./ui", () => ({ setConnectionStatus: track("status") }));
vi.mock("./data", () => ({
  refreshState: track("refresh"),
  loadSettings: track("settings"),
  loadCacheStats: track("cache"),
}));
vi.mock("./stream", () => ({
  loadInitialLogs: vi.fn(async () => void m.order.push("logs")),
  startStreams: track("streams"),
}));
vi.mock("./components/BuildImagesModal", () => ({
  BuildImagesModal: class {
    constructor() {
      m.order.push("modal");
    }
    open() {
      m.order.push("modal-open");
    }
  },
}));
vi.mock("./components/BuildBanner", () => ({
  BuildBanner: class {
    constructor(onDetails: () => void) {
      m.order.push("banner");
      m.onDetails = onDetails;
    }
  },
}));
vi.mock("./styles/theme.css", () => ({}));

import { hooks } from "./hooks";

describe("startApp", () => {
  it("bootstraps the dashboard in order and binds hooks", async () => {
    const { startApp } = await import("./app");
    await startApp();
    expect(m.order).toEqual([
      "shell",
      "dom",
      "filters",
      "handlers",
      "viewMode",
      "groupingMode",
      "projectButton",
      "tab",
      "status",
      "refresh",
      "settings",
      "cache",
      "logs",
      "modal",
      "banner",
      "streams",
    ]);
    m.onDetails();
    expect(m.order.at(-1)).toBe("modal-open");
    const { setConnectionStatus } = await import("./ui");
    const { setViewMode, setGroupingMode, setActiveTab } = await import("./view");
    const { state } = await import("./state");
    expect(setConnectionStatus).toHaveBeenCalledWith("connecting", "CONNECTING...");
    expect(setViewMode).toHaveBeenCalledWith(state.currentViewMode);
    expect(setGroupingMode).toHaveBeenCalledWith(state.currentGroupingMode);
    expect(setActiveTab).toHaveBeenCalledWith(state.currentTab);
    hooks.refreshState();
    hooks.loadCacheStats();
    expect(m.order.filter((x) => x === "refresh").length).toBeGreaterThan(1);
  });

  it("is invoked by main", async () => {
    m.order.length = 0;
    await import("./main");
    await vi.waitFor(() => expect(m.order).toContain("streams"));
  });
});
