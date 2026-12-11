export type SplitDirection = "within" | "left" | "right" | "above" | "below";

export interface GridPreset {
  cols: number;
  rows: number;
  label: string;
}

export const GRID_PRESETS: GridPreset[] = [
  { cols: 1, rows: 1, label: "1×1 單格" },
  { cols: 2, rows: 1, label: "2×1 左右" },
  { cols: 1, rows: 2, label: "1×2 上下" },
  { cols: 2, rows: 2, label: "2×2 四格" },
  { cols: 3, rows: 1, label: "3×1 三欄" },
  { cols: 3, rows: 2, label: "3×2 六格" },
  { cols: 2, rows: 3, label: "2×3 六格" },
  { cols: 3, rows: 3, label: "3×3 九格" },
];

export const MAX_GRID_COLS = 3;
export const MAX_GRID_ROWS = 3;

/**
 * Minimal structural interfaces matching Dockview 4.4's DockviewApi so layout helpers
 * work cleanly with both the live Dockview component and lightweight test mocks.
 */
export interface LayoutGroupLike<TPanel = any> {
  id: string;
  panels: ReadonlyArray<TPanel>;
  api: {
    setSize: (size: { width?: number; height?: number }) => void;
    close?: () => void;
  };
}

export interface LayoutPanelLike<TGroup = any> {
  id: string;
  group?: TGroup | null;
  api: {
    setActive: () => void;
    moveTo: (options: { group?: TGroup; index?: number; skipSetActive?: boolean }) => void;
  };
}

export interface LayoutDockApiLike<
  TGroup extends LayoutGroupLike<TPanel> = LayoutGroupLike<any>,
  TPanel extends LayoutPanelLike<TGroup> = LayoutPanelLike<any>,
> {
  width: number;
  height: number;
  panels: ReadonlyArray<TPanel>;
  groups: ReadonlyArray<TGroup>;
  activePanel?: TPanel;
  activeGroup?: TGroup;
  getPanel: (id: string) => TPanel | undefined;
  addGroup: (
    options?:
      | {
          referenceGroup: TGroup | string;
          direction?: "left" | "right" | "above" | "below";
          skipSetActive?: boolean;
        }
      | {
          direction: "left" | "right" | "above" | "below";
          skipSetActive?: boolean;
        }
  ) => TGroup;
  removeGroup: (group: TGroup) => void;
}

export function clampGridCount(value: number, max: number): number {
  if (!Number.isFinite(value)) return 1;
  return Math.max(1, Math.min(max, Math.round(value)));
}

/**
 * Rearranges the workspace into a `cols × rows` grid (up to 3×3) while preserving all live
 * panels/sessions without disposing or reconnecting them.
 */
export function applyGridLayout<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(
  api: LayoutDockApiLike<TGroup, TPanel>,
  rawCols: number,
  rawRows: number
): { cols: number; rows: number } {
  const cols = clampGridCount(rawCols, MAX_GRID_COLS);
  const rows = clampGridCount(rawRows, MAX_GRID_ROWS);

  const existingPanels = [...api.panels];
  const prevActiveId = api.activePanel?.id;

  // Pick or create a stable anchor group and gather all existing panels there first so
  // old asymmetric splits tear down cleanly before building the fresh rows × cols grid.
  const anchor = api.groups[0] ?? api.addGroup();

  for (const panel of existingPanels) {
    if (panel.group?.id !== anchor.id) {
      panel.api.moveTo({ group: anchor, skipSetActive: true });
    }
  }

  for (const g of [...api.groups]) {
    if (g.id !== anchor.id && api.groups.some((cur) => cur.id === g.id)) {
      api.removeGroup(g);
    }
  }

  // Build top row left-to-right, then extend each column downward.
  const grid: TGroup[][] = Array.from({ length: rows }, () => []);
  grid[0][0] = anchor;

  for (let c = 1; c < cols; c++) {
    grid[0][c] = api.addGroup({
      referenceGroup: grid[0][c - 1],
      direction: "right",
      skipSetActive: true,
    });
  }

  for (let c = 0; c < cols; c++) {
    for (let r = 1; r < rows; r++) {
      grid[r][c] = api.addGroup({
        referenceGroup: grid[r - 1][c],
        direction: "below",
        skipSetActive: true,
      });
    }
  }

  // Distribute panels row-major across cells. Panel 0 always targets anchor (cells[0]),
  // ensuring anchor never becomes empty while redistributing.
  const cells: TGroup[] = [];
  for (let r = 0; r < rows; r++) {
    for (let c = 0; c < cols; c++) {
      cells.push(grid[r][c]);
    }
  }

  for (let i = 0; i < existingPanels.length; i++) {
    const panel = existingPanels[i];
    const target = cells[i % cells.length];
    if (panel.group?.id !== target.id) {
      panel.api.moveTo({ group: target, skipSetActive: true });
    }
  }

  equalizeGridMatrix(api, grid, cols, rows);

  if (prevActiveId) {
    api.getPanel(prevActiveId)?.api.setActive();
  }

  return { cols, rows };
}

function equalizeGridMatrix<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(
  api: LayoutDockApiLike<TGroup, TPanel>,
  grid: TGroup[][],
  cols: number,
  rows: number
): void {
  const colWidth = api.width > 0 ? Math.floor(api.width / cols) : 0;
  const rowHeight = api.height > 0 ? Math.floor(api.height / rows) : 0;
  if (colWidth <= 0 && rowHeight <= 0) return;

  for (let r = 0; r < rows; r++) {
    for (let c = 0; c < cols; c++) {
      const size: { width?: number; height?: number } = {};
      if (colWidth > 0 && cols > 1) size.width = colWidth;
      if (rowHeight > 0 && rows > 1) size.height = rowHeight;
      if (size.width !== undefined || size.height !== undefined) {
        grid[r][c].api.setSize(size);
      }
    }
  }
}

/**
 * Re-equalizes widths/heights across the current groups based on the active grid shape.
 */
export function equalizeGridGroups<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(
  api: LayoutDockApiLike<TGroup, TPanel>,
  rawCols: number,
  rawRows: number
): void {
  const groups = [...api.groups];
  if (groups.length <= 1) return;

  const cols = clampGridCount(rawCols, MAX_GRID_COLS);
  const rows = clampGridCount(rawRows, MAX_GRID_ROWS);
  const colWidth = api.width > 0 ? Math.floor(api.width / cols) : 0;
  const rowHeight = api.height > 0 ? Math.floor(api.height / rows) : 0;
  if (colWidth <= 0 && rowHeight <= 0) return;

  for (const g of groups) {
    const size: { width?: number; height?: number } = {};
    if (colWidth > 0 && cols > 1) size.width = colWidth;
    if (rowHeight > 0 && rows > 1) size.height = rowHeight;
    if (size.width !== undefined || size.height !== undefined) {
      g.api.setSize(size);
    }
  }
}

/**
 * Collapses all groups back into a single 1×1 pane without disconnecting live tabs.
 */
export function mergeAllToSingleGroup<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(api: LayoutDockApiLike<TGroup, TPanel>): { cols: number; rows: number } {
  return applyGridLayout(api, 1, 1);
}

/**
 * Moves a specific panel to the next group in round-robin order when >= 2 groups exist.
 */
export function movePanelToNextGroup<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(api: LayoutDockApiLike<TGroup, TPanel>, panelId: string): boolean {
  const groups = api.groups;
  if (groups.length <= 1) return false;
  const panel = api.getPanel(panelId);
  if (!panel) return false;

  const currentGroup = panel.group;
  const currentIdx = groups.findIndex((g) => g.id === currentGroup?.id);
  const nextGroup = groups[(currentIdx + 1) % groups.length];
  if (!currentGroup || !nextGroup || nextGroup.id === currentGroup.id) return false;

  // Prefer Dockview's internal moveGroupOrPanel(..., keepEmptyGroups: true) when available
  // so moving the sole tab out of a grid cell preserves the empty cell instead of collapsing the layout.
  const panelAccessor = (
    panel.api as unknown as {
      accessor?: {
        moveGroupOrPanel?: (opts: {
          from: { groupId: string; panelId: string };
          to: { group: TGroup; position: "center" };
          keepEmptyGroups?: boolean;
        }) => void;
      };
    }
  ).accessor;
  if (panelAccessor?.moveGroupOrPanel) {
    panelAccessor.moveGroupOrPanel({
      from: { groupId: currentGroup.id, panelId: panel.id },
      to: { group: nextGroup, position: "center" },
      keepEmptyGroups: true,
    });
  } else {
    panel.api.moveTo({ group: nextGroup });
  }
  panel.api.setActive();
  return true;
}

/**
 * Chooses the best target group when opening a new session tab: prefers the first
 * empty grid cell (so opening hosts populates a 2×2 / 3×3 grid naturally), falling back
 * to the currently active group.
 */
export function resolveTargetGroupForNewPanel<
  TGroup extends LayoutGroupLike<TPanel>,
  TPanel extends LayoutPanelLike<TGroup>,
>(api: LayoutDockApiLike<TGroup, TPanel>): TGroup | undefined {
  const emptyGroup = api.groups.find((g) => g.panels.length === 0);
  if (emptyGroup) return emptyGroup;
  return api.activeGroup ?? api.groups[0];
}
