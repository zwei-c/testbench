import { create } from "zustand";
import type { SessionState } from "../api/types";
import type { TerminalSizeMode } from "../utils/terminalSizing";

export interface TerminalPanelMeta {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string | null;
  status: SessionState;
  banner: string;
  errorMessage: string;
  sizeMode: TerminalSizeMode;
  cols: number;
  rows: number;
  autoReconnectActive?: boolean;
  autoReconnectAttempt?: number;
  autoReconnectNextAt?: number | null;
  passthrough?: boolean;
  autoScaled?: boolean;
  /** True while the remote program has enabled terminal mouse reporting. */
  mouseMode?: boolean;
  /** True while the user has temporarily suppressed application mouse reporting. */
  selectionMode?: boolean;
  /** Transient panel-level hint (for example copy guidance in mouse-capturing TUIs). */
  notice?: string;
}

interface TerminalStoreState {
  panels: Record<string, TerminalPanelMeta>;
  activePanelId: string | null;

  upsertPanel: (meta: TerminalPanelMeta) => void;
  updatePanel: (panelId: string, patch: Partial<TerminalPanelMeta>) => void;
  removePanel: (panelId: string) => void;
  setActivePanel: (panelId: string | null) => void;
}

const STORAGE_KEY = "testbench.openPanels.v1";

export interface PersistedPanel {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string | null;
}

export function loadPersistedPanels(): PersistedPanel[] {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (p): p is PersistedPanel =>
        typeof p === "object" &&
        p !== null &&
        typeof p.panelId === "string" &&
        typeof p.hostId === "string" &&
        typeof p.hostName === "string"
    );
  } catch {
    return [];
  }
}

function persistPanels(panels: Record<string, TerminalPanelMeta>) {
  try {
    const list: PersistedPanel[] = Object.values(panels).map((p) => ({
      panelId: p.panelId,
      hostId: p.hostId,
      hostName: p.hostName,
      hostAddress: p.hostAddress,
      sessionId: p.sessionId,
    }));
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify(list));
  } catch {
    // Ignore sessionStorage quota or availability errors.
  }
}

export const useTerminalStore = create<TerminalStoreState>((set) => ({
  panels: {},
  activePanelId: null,

  upsertPanel: (meta) =>
    set((state) => {
      const panels = { ...state.panels, [meta.panelId]: meta };
      persistPanels(panels);
      return { panels };
    }),

  updatePanel: (panelId, patch) =>
    set((state) => {
      const existing = state.panels[panelId];
      if (!existing) return state;
      const panels = {
        ...state.panels,
        [panelId]: { ...existing, ...patch },
      };
      persistPanels(panels);
      return { panels };
    }),

  removePanel: (panelId) =>
    set((state) => {
      if (!(panelId in state.panels)) return state;
      const next = { ...state.panels };
      delete next[panelId];
      persistPanels(next);
      return {
        panels: next,
        activePanelId:
          state.activePanelId === panelId ? null : state.activePanelId,
      };
    }),

  setActivePanel: (panelId) => set({ activePanelId: panelId }),
}));
