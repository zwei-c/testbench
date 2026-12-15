import type { TransferItem } from "../api/types";

export const TESTBENCH_SFTP_DRAG_MIME = "application/x-testbench-sftp-items";

export interface SftpDragPayload {
  sourceHostId: string;
  sourcePaneId: string;
  items: TransferItem[];
}

export function serializeSftpDragPayload(payload: SftpDragPayload): string {
  return JSON.stringify(payload);
}

export function parseSftpDragPayload(raw: string): SftpDragPayload | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as Partial<SftpDragPayload>;
    if (
      typeof parsed?.sourceHostId !== "string" ||
      !parsed.sourceHostId ||
      typeof parsed?.sourcePaneId !== "string" ||
      !Array.isArray(parsed?.items) ||
      parsed.items.length === 0
    ) {
      return null;
    }
    const items: TransferItem[] = [];
    for (const item of parsed.items) {
      if (item && typeof item.path === "string" && item.path.length > 0) {
        items.push({
          path: item.path,
          name: typeof item.name === "string" ? item.name : undefined,
          is_dir: Boolean(item.is_dir),
          size: typeof item.size === "number" ? item.size : undefined,
        });
      }
    }
    if (items.length === 0) return null;
    return {
      sourceHostId: parsed.sourceHostId,
      sourcePaneId: parsed.sourcePaneId,
      items,
    };
  } catch {
    return null;
  }
}

export interface SelectionStateResult {
  selected: Set<string>;
  anchor: string | null;
}

export function computeNextSelection(
  orderedPaths: string[],
  currentSelected: ReadonlySet<string>,
  anchorPath: string | null,
  targetPath: string,
  modifiers: { ctrlOrMeta: boolean; shift: boolean }
): SelectionStateResult {
  if (!orderedPaths.includes(targetPath)) {
    return { selected: new Set(currentSelected), anchor: anchorPath };
  }

  if (modifiers.shift && anchorPath && orderedPaths.includes(anchorPath)) {
    const startIdx = orderedPaths.indexOf(anchorPath);
    const endIdx = orderedPaths.indexOf(targetPath);
    const [lo, hi] = startIdx <= endIdx ? [startIdx, endIdx] : [endIdx, startIdx];
    const next = modifiers.ctrlOrMeta ? new Set(currentSelected) : new Set<string>();
    for (let i = lo; i <= hi; i++) {
      next.add(orderedPaths[i]);
    }
    return { selected: next, anchor: anchorPath };
  }

  if (modifiers.ctrlOrMeta) {
    const next = new Set(currentSelected);
    if (next.has(targetPath)) {
      next.delete(targetPath);
    } else {
      next.add(targetPath);
    }
    return { selected: next, anchor: targetPath };
  }

  return { selected: new Set([targetPath]), anchor: targetPath };
}

export function toggleSelectionItem(
  currentSelected: ReadonlySet<string>,
  targetPath: string
): SelectionStateResult {
  const next = new Set(currentSelected);
  if (next.has(targetPath)) {
    next.delete(targetPath);
  } else {
    next.add(targetPath);
  }
  return { selected: next, anchor: targetPath };
}

export function pruneSelection(
  currentSelected: ReadonlySet<string>,
  validPaths: readonly string[]
): Set<string> {
  if (currentSelected.size === 0) return new Set();
  const validSet = new Set(validPaths);
  const next = new Set<string>();
  for (const p of currentSelected) {
    if (validSet.has(p)) {
      next.add(p);
    }
  }
  return next;
}
