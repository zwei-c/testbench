export interface SnippetVariable {
  name: string;
  defaultValue: string;
}

export type SnippetSortMode = "default" | "recent" | "frequent";

export interface SnippetLike {
  id: string;
  name: string;
  category: string;
  command: string;
  description: string;
  tags: string[];
  send_enter: boolean;
  pinned: boolean;
  sort_order: number;
  use_count: number;
  last_used_at: string | null;
}

const VARIABLE_PATTERN = /\{\{\s*([a-zA-Z0-9_.\-\u4e00-\u9fff]+)(?::([^}]*))?\s*\}\}/g;

/**
 * Extracts unique ordered template variables from a command string.
 * Supports `{{name}}` and `{{name:default value}}`.
 */
export function extractSnippetVariables(command: string): SnippetVariable[] {
  const vars: SnippetVariable[] = [];
  const indexByName = new Map<string, number>();

  for (const match of command.matchAll(VARIABLE_PATTERN)) {
    const name = match[1]?.trim();
    if (!name) continue;
    const defaultValue = match[2] ?? "";
    const existingIdx = indexByName.get(name);
    if (existingIdx !== undefined) {
      if (!vars[existingIdx].defaultValue && defaultValue) {
        vars[existingIdx] = { name, defaultValue };
      }
      continue;
    }
    indexByName.set(name, vars.length);
    vars.push({ name, defaultValue });
  }
  return vars;
}

/**
 * Renders a command template by substituting `{{name}}` / `{{name:default}}` placeholders.
 */
export function renderSnippetCommand(
  command: string,
  values: Record<string, string>
): string {
  return command.replace(
    VARIABLE_PATTERN,
    (_full, rawName: string, rawDefault: string | undefined) => {
      const name = rawName.trim();
      if (Object.prototype.hasOwnProperty.call(values, name)) {
        return values[name] ?? "";
      }
      return rawDefault ?? "";
    }
  );
}

/**
 * Normalizes line endings to LF and strips trailing newlines so terminal dispatch
 * can consistently control whether an Enter (`\r`) is appended.
 */
export function normalizeSnippetCommand(command: string): string {
  return command.replace(/\r\n/g, "\n").replace(/\r/g, "\n").replace(/\n+$/g, "");
}

export function isMultilineCommand(command: string): boolean {
  return normalizeSnippetCommand(command).includes("\n");
}

export interface SnippetCategorySummary {
  name: string;
  count: number;
}

export const UNCATEGORIZED_KEY = "__uncategorized__";

export function extractSnippetCategories<T extends Pick<SnippetLike, "category">>(
  snippets: readonly T[]
): { categories: SnippetCategorySummary[]; uncategorizedCount: number } {
  const counts = new Map<string, number>();
  let uncategorizedCount = 0;

  for (const sn of snippets) {
    const cat = sn.category.trim();
    if (!cat) {
      uncategorizedCount += 1;
      continue;
    }
    counts.set(cat, (counts.get(cat) ?? 0) + 1);
  }

  const categories: SnippetCategorySummary[] = [...counts.entries()]
    .sort((a, b) => a[0].localeCompare(b[0], "zh-Hant"))
    .map(([name, count]) => ({ name, count }));

  return { categories, uncategorizedCount };
}

export interface FilterSnippetsOptions {
  query?: string;
  category?: string; // "" = all, UNCATEGORIZED_KEY = empty category, otherwise exact category
  pinnedOnly?: boolean;
  sortBy?: SnippetSortMode;
}

export function filterAndSortSnippets<T extends SnippetLike>(
  snippets: readonly T[],
  opts: FilterSnippetsOptions = {}
): T[] {
  const q = (opts.query ?? "").trim().toLowerCase();
  const cat = opts.category ?? "";
  const pinnedOnly = Boolean(opts.pinnedOnly);
  const sortBy: SnippetSortMode = opts.sortBy ?? "default";

  const filtered = snippets.filter((sn) => {
    if (pinnedOnly && !sn.pinned) return false;
    if (cat === UNCATEGORIZED_KEY) {
      if (sn.category.trim() !== "") return false;
    } else if (cat !== "" && sn.category.trim() !== cat) {
      return false;
    }
    if (!q) return true;
    const haystack = [
      sn.name,
      sn.category,
      sn.command,
      sn.description,
      ...(sn.tags ?? []),
    ]
      .join(" ")
      .toLowerCase();
    return haystack.includes(q);
  });

  return [...filtered].sort((a, b) => {
    if (sortBy === "recent") {
      const aTime = a.last_used_at ? Date.parse(a.last_used_at) : 0;
      const bTime = b.last_used_at ? Date.parse(b.last_used_at) : 0;
      if (aTime !== bTime) return bTime - aTime;
      if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
      return a.name.localeCompare(b.name, "zh-Hant");
    }
    if (sortBy === "frequent") {
      if (a.use_count !== b.use_count) return b.use_count - a.use_count;
      if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
      return a.name.localeCompare(b.name, "zh-Hant");
    }
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
    if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order;
    return a.name.localeCompare(b.name, "zh-Hant");
  });
}
