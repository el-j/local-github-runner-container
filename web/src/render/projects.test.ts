import { beforeEach, describe, expect, it } from "vitest";
import { mountDashboard } from "../../test/helpers";
import { state } from "../state";
import { groupByProject, projectCardsHtml, projectTableHtml } from "./projects";

beforeEach(() => {
  mountDashboard();
});

type Item = { id: string; repo?: string };
const items: Item[] = [
  { id: "1", repo: "org/zeta" },
  { id: "2" },
  { id: "3", repo: "org/alpha" },
  { id: "4", repo: "org/zeta" },
];
const repoOf = (i: Item) => i.repo;
const ids = (list: Item[]) => list.map((i) => `[${i.id}]`).join("");

describe("groupByProject", () => {
  it("groups by repo alphabetically, keeps item order, and puts items without a repo last", () => {
    expect(groupByProject(items, repoOf)).toEqual([
      { repo: "org/alpha", items: [items[2]] },
      { repo: "org/zeta", items: [items[0], items[3]] },
      { repo: "", items: [items[1]] },
    ]);
  });
});

describe("projectCardsHtml", () => {
  it("renders the list unchanged when project grouping is off", () => {
    state.groupByProject = false;
    expect(projectCardsHtml(items, repoOf, ids, "job")).toBe("[1][2][3][4]");
  });

  it("wraps each project's items in a section with a header and count", () => {
    state.groupByProject = true;
    const html = projectCardsHtml(items, repoOf, ids, "runner", "inner-grid");
    const doc = document.createElement("div");
    doc.innerHTML = html;
    const sections = [...doc.querySelectorAll<HTMLElement>(".project-group")];
    expect(sections.map((s) => s.dataset.repo)).toEqual(["org/alpha", "org/zeta", ""]);
    expect(sections[1].querySelector(".project-group-header")!.textContent).toContain("org/zeta");
    expect(sections[1].querySelector(".project-group-header")!.textContent).toContain("2 runners");
    expect(sections[0].querySelector(".project-group-header")!.textContent).toContain("1 runner");
    expect(sections[2].querySelector(".project-group-header")!.textContent).toContain("No project");
    expect(sections[1].querySelector(".project-group-body.inner-grid")!.innerHTML).toBe("[1][4]");
  });

  it("escapes the repo name", () => {
    state.groupByProject = true;
    const html = projectCardsHtml([{ id: "x", repo: "<script>" }], repoOf, ids, "job");
    expect(html).toContain("&lt;script&gt;");
    expect(html).not.toContain("<script>");
  });
});

describe("projectTableHtml", () => {
  it("renders rows unchanged when project grouping is off", () => {
    state.groupByProject = false;
    expect(projectTableHtml(items, repoOf, ids, "job", 6)).toBe("[1][2][3][4]");
  });

  it("puts a full-width header row before each project's rows", () => {
    state.groupByProject = true;
    const html = projectTableHtml(items, repoOf, ids, "job", 6);
    expect(html).toMatch(
      /<tr class="project-group-row" data-repo="org\/alpha">\s*<td colspan="6">/,
    );
    expect(html.indexOf("org/alpha")).toBeLessThan(html.indexOf("[3]"));
    expect(html.indexOf("[3]")).toBeLessThan(html.indexOf("org/zeta"));
    expect(html).toContain("2 jobs");
    expect(html.indexOf("No project")).toBeLessThan(html.indexOf("[2]"));
  });
});
