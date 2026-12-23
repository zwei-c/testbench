import { create } from "zustand";
import { api } from "../api/client";
import type { VNCAuthMode, VNCSessionState } from "../api/types";

export interface VncPanelMeta {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId?: string;
  state: VNCSessionState;
  targetAddr?: string;
  rfbVersion?: string;
  securityType?: string;
  desktopName?: string;
  tunneled?: boolean;
  tunnelViaSSH?: boolean;
  jumpCount?: number;
  sftpAvailable?: boolean;
  error?: string;
  authMode?: VNCAuthMode;
  autoReconnectActive?: boolean;
  autoReconnectAttempt?: number;
  autoReconnectNextAt?: number | null;
}

interface VncStoreState {
  panels: Record<string, VncPanelMeta>;
  upsertPanel: (panelId: string, meta: VncPanelMeta) => void;
  patchPanel: (panelId: string, patch: Partial<VncPanelMeta>) => void;
  removePanel: (panelId: string) => void;
  closePanelSession: (panelId: string) => Promise<void>;
}

export const useVncStore = create<VncStoreState>((set, get) => ({
  panels: {},

  upsertPanel: (panelId, meta) =>
    set((s) => ({
      panels: {
        ...s.panels,
        [panelId]: meta,
      },
    })),

  patchPanel: (panelId, patch) =>
    set((s) => {
      const existing = s.panels[panelId];
      if (!existing) return s;
      return {
        panels: {
          ...s.panels,
          [panelId]: {
            ...existing,
            ...patch,
          },
        },
      };
    }),

  removePanel: (panelId) =>
    set((s) => {
      if (!(panelId in s.panels)) return s;
      const next = { ...s.panels };
      delete next[panelId];
      return { panels: next };
    }),

  closePanelSession: async (panelId) => {
    const existing = get().panels[panelId];
    get().removePanel(panelId);
    if (existing?.sessionId) {
      try {
        await api.vnc.deleteSession(existing.sessionId);
      } catch {
        // Ignore already-closed session errors.
      }
    }
  },
}));
