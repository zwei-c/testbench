import { create } from "zustand";
import type { DockviewApi } from "dockview-react";
import {
  applyGridLayout,
  clampGridCount,
  equalizeGridGroups,
  MAX_GRID_COLS,
  MAX_GRID_ROWS,
  mergeAllToSingleGroup,
} from "../utils/dockLayout";

interface WorkspaceLayoutState {
  cols: number;
  rows: number;
  groupCount: number;
  dockApi: DockviewApi | null;
  setDockApi: (api: DockviewApi | null) => void;
  syncFromGroupCount: (groupCount: number) => void;
  applyLayout: (cols: number, rows: number) => void;
  equalize: () => void;
  mergeAll: () => void;
}

export const useWorkspaceLayoutStore = create<WorkspaceLayoutState>((set, get) => ({
  cols: 1,
  rows: 1,
  groupCount: 1,
  dockApi: null,

  setDockApi: (dockApi) => set({ dockApi }),

  syncFromGroupCount: (groupCount) => {
    const safeCount = Math.max(1, groupCount);
    if (safeCount <= 1) {
      set({ cols: 1, rows: 1, groupCount: 1 });
    } else {
      set({ groupCount: safeCount });
    }
  },

  applyLayout: (rawCols, rawRows) => {
    const cols = clampGridCount(rawCols, MAX_GRID_COLS);
    const rows = clampGridCount(rawRows, MAX_GRID_ROWS);
    const api = get().dockApi;
    if (!api) {
      set({ cols, rows });
      return;
    }
    const next = applyGridLayout(api, cols, rows);
    set({ ...next, groupCount: Math.max(1, api.groups.length) });
  },

  equalize: () => {
    const { dockApi, cols, rows } = get();
    if (!dockApi) return;
    const count = dockApi.groups.length;
    if (count <= 1) return;
    const effCols = cols * rows > 1 ? cols : Math.min(MAX_GRID_COLS, count);
    const effRows = cols * rows > 1 ? rows : 1;
    equalizeGridGroups(dockApi, effCols, effRows);
  },

  mergeAll: () => {
    const api = get().dockApi;
    if (!api) {
      set({ cols: 1, rows: 1, groupCount: 1 });
      return;
    }
    const next = mergeAllToSingleGroup(api);
    set({ ...next, groupCount: Math.max(1, api.groups.length) });
  },
}));
