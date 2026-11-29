import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { jsonResponse, mountDashboard, stubFetch } from "../../test/helpers";
import { BuildBanner, describeBuild, retryRequest } from "./BuildBanner";
import type { ImageBuildProgress } from "../api/client";

type Any = Record<string, unknown>;

const progress = (o: Any = {}): ImageBuildProgress =>
  ({
    build_id: "b1",
    target: "all",
    arch: "all",
    status: "building",
    progress_pct: 41,
    current_step: "Installing Node via nvm…",
    started_at: "",
    current_index: 1,
    trigger: "startup",
    items: [
      { kind: "container", arch: "arm64", reason: "stale" },
      { kind: "vm", arch: "amd64", reason: "missing" },
    ],
    ...o,
  }) as ImageBuildProgress;

describe("describeBuild", () => {
  it("is hidden without a build", () => {
    expect(describeBuild(null).tone).toBe("hidden");
    expect(describeBuild(progress({ status: "idle" })).tone).toBe("hidden");
  });

  it("describes the running item with position, step and percent", () => {
    const v = describeBuild(progress());
    expect(v.tone).toBe("progress");
    expect(v.text).toContain("2 of 2");
    expect(v.text).toContain("golden VM amd64");
    expect(v.text).toContain("Installing Node via nvm…");
    expect(v.text).toContain("41%");
    expect(v.jobsWaiting).toBe(true);
    expect(v.text).toContain("wait");
  });

  it("says jobs keep running when every remaining item is only stale", () => {
    const v = describeBuild(
      progress({
        current_index: 0,
        items: [
          { kind: "container", arch: "arm64", reason: "stale" },
          { kind: "vm", arch: "arm64", reason: "stale" },
        ],
      }),
    );
    expect(v.jobsWaiting).toBe(false);
    expect(v.text).toContain("1 of 2");
    expect(v.text).toContain("runner image arm64");
    expect(v.text).toContain("keep running on the current images");
  });

  it("ignores missing items that are already built", () => {
    const v = describeBuild(
      progress({
        current_index: 1,
        items: [
          { kind: "container", arch: "arm64", reason: "missing" },
          { kind: "vm", arch: "arm64", reason: "stale" },
        ],
      }),
    );
    expect(v.jobsWaiting).toBe(false);
  });

  it("describes a failure with the failed item and error", () => {
    const v = describeBuild(
      progress({ status: "failed", error: "orbctl create timed out after 10m0s" }),
    );
    expect(v.tone).toBe("error");
    expect(v.text).toContain("golden VM amd64");
    expect(v.text).toContain("orbctl create timed out after 10m0s");
  });

  it("reports success", () => {
    const v = describeBuild(progress({ status: "ready", progress_pct: 100 }));
    expect(v.tone).toBe("ok");
    expect(v.text).toBe("✓ Runner images built");
  });

  it("falls back to the step text for builds without items", () => {
    const v = describeBuild(progress({ items: undefined, current_index: 0 }));
    expect(v.tone).toBe("progress");
    expect(v.text).toContain("Installing Node via nvm…");
  });
});

describe("retryRequest", () => {
  it("retryRequest resumes at current_index", () => {
    const items = [
      { kind: "container", arch: "arm64", reason: "stale" },
      { kind: "vm", arch: "arm64", reason: "missing" },
      { kind: "vm", arch: "amd64", reason: "stale" },
    ];
    const r = retryRequest(progress({ status: "failed", current_index: 1, items }));
    expect(r.items).toHaveLength(2);
    expect(r.items![0]).toEqual(items[1]);
    expect(r.trigger).toBe("manual");
  });

  it("retries every item when current_index is absent", () => {
    const r = retryRequest(progress({ current_index: undefined }));
    expect(r.items).toHaveLength(2);
  });

  it("falls back to target/arch without items", () => {
    const r = retryRequest(progress({ items: undefined, target: "vm", arch: "arm64" }));
    expect(r).toEqual({ target: "vm", arch: "arm64", trigger: "manual" });
  });
});

describe("BuildBanner", () => {
  const $ = (id: string) => document.getElementById(id)!;

  beforeEach(() => {
    vi.useFakeTimers();
    document.body.innerHTML = "";
    delete document.body.dataset.shellRendered;
    mountDashboard();
  });
  afterEach(() => vi.useRealTimers());

  it("seeds from an active build on load", async () => {
    stubFetch(() =>
      jsonResponse({
        vm_images: [],
        container_images: [],
        all_ready: false,
        active_build: progress(),
      }),
    );
    new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect($("build-banner").hidden).toBe(false);
    expect($("build-banner").textContent).toContain("2 of 2");
  });

  it("does not flash a success banner on load", async () => {
    stubFetch(() =>
      jsonResponse({
        vm_images: [],
        container_images: [],
        all_ready: true,
        active_build: progress({ status: "ready" }),
      }),
    );
    new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect($("build-banner").hidden).toBe(true);
  });

  it("shows progress, opens details and cancels", async () => {
    const f = stubFetch(() =>
      jsonResponse({ vm_images: [], container_images: [], all_ready: true }),
    );
    const onDetails = vi.fn();
    const b = new BuildBanner(onDetails);
    await vi.advanceTimersByTimeAsync(0);
    b.handleProgress(progress());
    expect($("build-banner").hidden).toBe(false);
    expect($("build-banner").dataset.tone).toBe("progress");
    expect($("build-banner-retry").hidden).toBe(true);
    $("build-banner-details").click();
    expect(onDetails).toHaveBeenCalledOnce();
    $("build-banner-cancel").click();
    expect(f).toHaveBeenCalledWith(
      "/api/actions/build-image/cancel",
      expect.objectContaining({ method: "POST" }),
    );
  });

  it("retries from the failed item", async () => {
    const f = stubFetch(() =>
      jsonResponse({ vm_images: [], container_images: [], all_ready: true }),
    );
    const b = new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    b.handleProgress(progress({ status: "failed", error: "boom" }));
    expect($("build-banner").dataset.tone).toBe("error");
    expect($("build-banner-cancel").hidden).toBe(true);
    $("build-banner-retry").click();
    const call = f.mock.calls.find((c) => c[0] === "/api/actions/build-image")!;
    expect(JSON.parse(String(call[1]!.body))).toEqual({
      items: [{ kind: "vm", arch: "amd64", reason: "missing" }],
      trigger: "manual",
    });
  });

  it("auto-hides the success banner", async () => {
    stubFetch(() => jsonResponse({ vm_images: [], container_images: [], all_ready: true }));
    const b = new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    b.handleProgress(progress({ status: "ready" }));
    expect($("build-banner").hidden).toBe(false);
    await vi.advanceTimersByTimeAsync(5000);
    expect($("build-banner").hidden).toBe(true);
  });

  it("keeps showing a new build that arrives before the success banner hides", async () => {
    stubFetch(() => jsonResponse({ vm_images: [], container_images: [], all_ready: true }));
    const b = new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    b.handleProgress(progress({ status: "ready" }));
    b.handleProgress(progress());
    await vi.advanceTimersByTimeAsync(5000);
    expect($("build-banner").hidden).toBe(false);
    expect($("build-banner").dataset.tone).toBe("progress");
  });

  it("stays hidden when the status request fails", async () => {
    stubFetch(() => jsonResponse({}, { ok: false, status: 500 }));
    new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect($("build-banner").hidden).toBe(true);
  });

  it("warns when requests throw", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    stubFetch(() => Promise.reject(new Error("offline")));
    const b = new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect(warn).toHaveBeenCalledWith("Failed loading build status:", expect.any(Error));
    b.handleProgress(progress({ status: "failed", error: "x" }));
    $("build-banner-cancel").click();
    await vi.advanceTimersByTimeAsync(0);
    expect(warn).toHaveBeenCalledWith("Cancel build error:", expect.any(Error));
    $("build-banner-retry").click();
    await vi.advanceTimersByTimeAsync(0);
    expect(warn).toHaveBeenCalledWith("Retry build error:", expect.any(Error));
  });

  it("does not retry before any build is known", async () => {
    const f = stubFetch(() =>
      jsonResponse({ vm_images: [], container_images: [], all_ready: true }),
    );
    new BuildBanner(() => {});
    await vi.advanceTimersByTimeAsync(0);
    $("build-banner-retry").click();
    await vi.advanceTimersByTimeAsync(0);
    expect(f.mock.calls.some((c) => c[0] === "/api/actions/build-image")).toBe(false);
  });

  it("tolerates a missing or partial DOM", async () => {
    stubFetch(() => jsonResponse({ vm_images: [], container_images: [], all_ready: true }));
    for (const id of [
      "build-banner-text",
      "build-banner-cancel",
      "build-banner-retry",
      "build-banner-details",
    ]) {
      document.getElementById(id)?.remove();
    }
    const partial = new BuildBanner(() => {});
    partial.handleProgress(progress());
    expect($("build-banner").hidden).toBe(false);

    document.getElementById("build-banner")?.remove();
    const none = new BuildBanner(() => {});
    expect(() => none.handleProgress(progress({ status: "ready" }))).not.toThrow();
    await vi.advanceTimersByTimeAsync(5000);
  });
});

describe("describeBuild edge cases", () => {
  it("reports a failure without items or error text", () => {
    const v = describeBuild(progress({ status: "failed", items: undefined, error: undefined }));
    expect(v).toEqual({ tone: "error", text: "⚠ Build failed: unknown error", jobsWaiting: false });
  });

  it("defaults a missing current_index to the first item", () => {
    const v = describeBuild(progress({ current_index: undefined }));
    expect(v.text).toContain("1 of 2");
  });
});
