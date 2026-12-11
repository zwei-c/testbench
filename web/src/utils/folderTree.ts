import type { Folder } from "../api/types";

export interface FolderTreeOption {
  folder: Folder;
  depth: number;
  pathLabel: string;
  hasChildren: boolean;
  isLastSibling: boolean;
  ancestorLines: boolean[];
}

function compareFolders(a: Folder, b: Folder): number {
  if (a.sort_order !== b.sort_order) {
    return a.sort_order - b.sort_order;
  }
  return a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
}

/**
 * Computes the folder ID itself plus all of its descendant folder IDs,
 * guarded against cycles so folder parenting cannot form loops.
 */
export function collectFolderSubtreeIds(folders: Folder[], rootId: string): Set<string> {
  const childrenByParent = new Map<string, string[]>();
  for (const f of folders) {
    if (!f.parent_id) continue;
    const list = childrenByParent.get(f.parent_id);
    if (list) {
      list.push(f.id);
    } else {
      childrenByParent.set(f.parent_id, [f.id]);
    }
  }
  const result = new Set<string>();
  const stack = [rootId];
  while (stack.length > 0) {
    const cur = stack.pop()!;
    if (result.has(cur)) continue;
    result.add(cur);
    const kids = childrenByParent.get(cur);
    if (kids) {
      for (const kid of kids) {
        if (!result.has(kid)) stack.push(kid);
      }
    }
  }
  return result;
}

/**
 * Builds a depth-first ordered flat list of tree nodes for hierarchical dropdowns.
 * - Preserves `sort_order` + alphabetical tie-breaking (matching HostTree).
 * - Treats orphan folders (whose `parent_id` does not exist) as top-level roots.
 * - Guards against malformed cycles via a visited set.
 * - Omits excluded IDs (e.g. a folder and its descendants when editing parent_id).
 */
export function buildFolderTreeOptions(
  folders: Folder[],
  excludeIds?: ReadonlySet<string>
): FolderTreeOption[] {
  const byId = new Map<string, Folder>();
  for (const f of folders) {
    if (excludeIds?.has(f.id)) continue;
    byId.set(f.id, f);
  }

  const childrenMap = new Map<string, Folder[]>();
  const roots: Folder[] = [];

  for (const f of byId.values()) {
    const parentId = f.parent_id && byId.has(f.parent_id) && f.parent_id !== f.id ? f.parent_id : "";
    if (!parentId) {
      roots.push(f);
    } else {
      const list = childrenMap.get(parentId);
      if (list) {
        list.push(f);
      } else {
        childrenMap.set(parentId, [f]);
      }
    }
  }

  roots.sort(compareFolders);
  for (const list of childrenMap.values()) {
    list.sort(compareFolders);
  }

  const out: FolderTreeOption[] = [];
  const visited = new Set<string>();

  function visit(list: Folder[], depth: number, pathParts: string[], ancestorLines: boolean[]) {
    for (let i = 0; i < list.length; i++) {
      const node = list[i];
      if (visited.has(node.id)) continue;
      visited.add(node.id);

      const children = (childrenMap.get(node.id) ?? []).filter((c) => !visited.has(c.id));
      const nextParts = [...pathParts, node.name];
      const isLastSibling = i === list.length - 1;

      out.push({
        folder: node,
        depth,
        pathLabel: nextParts.join(" / "),
        hasChildren: children.length > 0,
        isLastSibling,
        ancestorLines,
      });

      if (children.length > 0) {
        visit(children, depth + 1, nextParts, [...ancestorLines, !isLastSibling]);
      }
    }
  }

  visit(roots, 0, [], []);

  // Defensive pass for any isolated cycle component left unvisited.
  const leftovers = Array.from(byId.values())
    .filter((f) => !visited.has(f.id))
    .sort(compareFolders);
  if (leftovers.length > 0) {
    visit(leftovers, 0, [], []);
  }

  return out;
}
