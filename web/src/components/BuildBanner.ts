import type { ImageBuildProgress, ImageBuildRequest, ImagesStatusResponse } from "../api/client";

type BuildItem = NonNullable<ImageBuildProgress["items"]>[number];

/** What the banner shows for a build snapshot. */
export type BannerView = {
  tone: "hidden" | "progress" | "error" | "ok";
  text: string;
  /** A still-pending item is missing entirely, so jobs needing it wait. */
  jobsWaiting: boolean;
};

/** How long the success banner stays before hiding itself. */
const OK_HIDE_MS = 5000;

/**
 * Human label for a build item.
 *
 * @param it - Build item.
 * @returns e.g. "golden VM amd64" or "runner image arm64".
 */
function itemLabel(it: BuildItem): string {
  return `${it.kind === "vm" ? "golden VM" : "runner image"} ${it.arch}`;
}

/**
 * Turns a build snapshot into banner tone and text.
 *
 * @param p - Build progress, or null when there is none.
 * @returns The banner view.
 */
export function describeBuild(p: ImageBuildProgress | null): BannerView {
  if (!p || p.status === "idle") return { tone: "hidden", text: "", jobsWaiting: false };

  const items = p.items ?? [];
  const idx = Math.min(p.current_index ?? 0, Math.max(items.length - 1, 0));
  const current = items[idx];
  const jobsWaiting = items.slice(idx).some((it) => it.reason === "missing");

  if (p.status === "building") {
    const what = current
      ? `${idx + 1} of ${items.length}: ${itemLabel(current)} · ${p.current_step}`
      : p.current_step;
    const jobs = jobsWaiting
      ? "Jobs needing a missing image wait until it is built."
      : "Jobs keep running on the current images.";
    return {
      tone: "progress",
      text: `⟳ Preparing runner images — ${what} ${p.progress_pct}% · ${jobs}`,
      jobsWaiting,
    };
  }
  if (p.status === "failed") {
    const which = current ? `${itemLabel(current)} — ` : "";
    return {
      tone: "error",
      text: `⚠ Build failed: ${which}${p.error ?? "unknown error"}`,
      jobsWaiting,
    };
  }
  return { tone: "ok", text: "✓ All runner images up to date", jobsWaiting: false };
}

/**
 * Request that retries a build from the item that failed.
 *
 * @param p - The failed build.
 * @returns Build request for the remaining items (or the original target/arch).
 */
export function retryRequest(p: ImageBuildProgress): ImageBuildRequest {
  if (p.items && p.items.length > 0) {
    return { items: p.items.slice(p.current_index ?? 0), trigger: "manual" } as ImageBuildRequest;
  }
  return { target: p.target, arch: p.arch, trigger: "manual" } as ImageBuildRequest;
}

/** Page-wide banner showing background image/VM builds (startup check or manual). */
export class BuildBanner {
  private el: HTMLElement | null;
  private textEl: HTMLElement | null;
  private btnCancel: HTMLElement | null;
  private btnRetry: HTMLElement | null;
  private last: ImageBuildProgress | null = null;
  private hideTimer: number | null = null;

  /**
   * Binds to #build-banner and shows any build already running or failed.
   *
   * @param onDetails - Opens the build details (images modal).
   */
  constructor(onDetails: () => void) {
    this.el = document.getElementById("build-banner");
    this.textEl = document.getElementById("build-banner-text");
    this.btnCancel = document.getElementById("build-banner-cancel");
    this.btnRetry = document.getElementById("build-banner-retry");
    document.getElementById("build-banner-details")?.addEventListener("click", onDetails);
    this.btnCancel?.addEventListener("click", () => void this.cancel());
    this.btnRetry?.addEventListener("click", () => void this.retry());
    void this.seed();
  }

  /**
   * Applies a pushed build progress snapshot.
   *
   * @param p - Build progress.
   */
  public handleProgress(p: ImageBuildProgress): void {
    this.last = p;
    this.render(describeBuild(p));
  }

  /** Loads the current build once so a reload mid-build still shows it. */
  private async seed(): Promise<void> {
    try {
      const res = await fetch("/api/images");
      if (!res.ok) return;
      const data: ImagesStatusResponse = await res.json();
      const p = data.active_build;
      if (p && (p.status === "building" || p.status === "failed")) this.handleProgress(p);
    } catch (err) {
      console.warn("Failed loading build status:", err);
    }
  }

  private render(v: BannerView): void {
    if (!this.el) return;
    if (this.hideTimer !== null) {
      window.clearTimeout(this.hideTimer);
      this.hideTimer = null;
    }
    this.el.hidden = v.tone === "hidden";
    this.el.dataset.tone = v.tone;
    if (this.textEl) this.textEl.textContent = v.text;
    if (this.btnCancel) this.btnCancel.hidden = v.tone !== "progress";
    if (this.btnRetry) this.btnRetry.hidden = v.tone !== "error";
    if (v.tone === "ok") {
      this.hideTimer = window.setTimeout(() => {
        if (this.el) this.el.hidden = true;
        this.hideTimer = null;
      }, OK_HIDE_MS);
    }
  }

  private async cancel(): Promise<void> {
    try {
      await fetch("/api/actions/build-image/cancel", { method: "POST" });
    } catch (err) {
      console.warn("Cancel build error:", err);
    }
  }

  private async retry(): Promise<void> {
    if (!this.last) return;
    try {
      await fetch("/api/actions/build-image", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(retryRequest(this.last)),
      });
    } catch (err) {
      console.warn("Retry build error:", err);
    }
  }
}
