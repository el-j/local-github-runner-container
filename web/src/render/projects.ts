import { escapeHtml } from "../format";
import { state } from "../state";

/** The items of one project (repo); `repo` is empty for items without one. */
export interface ProjectGroup<T> {
  repo: string;
  items: T[];
}

/**
 * Groups items by project, projects sorted by name, items without a repo last.
 * Items keep their order inside each project.
 */
export function groupByProject<T>(
  items: T[],
  repoOf: (item: T) => string | undefined,
): ProjectGroup<T>[] {
  const groups = new Map<string, T[]>();
  for (const item of items) {
    const repo = repoOf(item) || "";
    const list = groups.get(repo);
    if (list) list.push(item);
    else groups.set(repo, [item]);
  }
  return [...groups.entries()]
    .map(([repo, list]) => ({ repo, items: list }))
    .sort((a, b) => (!a.repo ? 1 : !b.repo ? -1 : a.repo.localeCompare(b.repo)));
}

/** Header of a project section: repo name and item count. */
function headerHtml<T>(g: ProjectGroup<T>, noun: string): string {
  const count = `${g.items.length} ${noun}${g.items.length === 1 ? "" : "s"}`;
  const name = g.repo ? escapeHtml(g.repo) : "No project";
  return `<div class="project-group-header font-mono">📁 <b>${name}</b> <span>• ${count}</span></div>`;
}

/**
 * Card markup for a list, split into one section per project when project
 * grouping is on. `render` draws a list the way the current Jobs/Runs mode does.
 *
 * @param noun - What an item is called in the count ("job", "runner").
 * @param bodyClass - Extra class for each section body (e.g. a card grid).
 */
export function projectCardsHtml<T>(
  items: T[],
  repoOf: (item: T) => string | undefined,
  render: (items: T[]) => string,
  noun: string,
  bodyClass = "",
): string {
  if (!state.groupByProject) return render(items);
  return groupByProject(items, repoOf)
    .map(
      (g) => `
      <section class="project-group" data-repo="${escapeHtml(g.repo)}">
        ${headerHtml(g, noun)}
        <div class="project-group-body ${bodyClass}">${render(g.items)}</div>
      </section>`,
    )
    .join("");
}

/**
 * Table rows for a list, with a full-width header row before each project's
 * rows when project grouping is on.
 *
 * @param colspan - Number of columns in the table.
 */
export function projectTableHtml<T>(
  items: T[],
  repoOf: (item: T) => string | undefined,
  render: (items: T[]) => string,
  noun: string,
  colspan: number,
): string {
  if (!state.groupByProject) return render(items);
  return groupByProject(items, repoOf)
    .map(
      (g) => `
      <tr class="project-group-row" data-repo="${escapeHtml(g.repo)}">
        <td colspan="${colspan}">${headerHtml(g, noun)}</td>
      </tr>${render(g.items)}`,
    )
    .join("");
}
