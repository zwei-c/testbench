import { create } from "zustand";
import { api } from "../api/client";
import { eventHub } from "../api/eventHub";
import type {
  PopoutDropAtCursorResult,
  PopoutEvent,
  PopoutInfo,
  PopoutOpenRequest,
} from "../api/types";
import { terminalRegistry } from "../terminal/terminalRegistry";
import { useTerminalStore } from "./terminalStore";

export interface PopoutEventCallbacks {
  onDetachMainPanel?: (panelId: string) => void;
  onReturnPopoutTab?: (ev: PopoutEvent) => void;
  onDisposeMainPanel?: (panelId: string) => void;
}

let activeCallbacks: PopoutEventCallbacks | undefined;

interface PopoutState {
  popouts: Record<string, PopoutInfo>;
  openingPanels: Record<string, boolean>;

  connectEvents: (callbacks?: PopoutEventCallbacks) => () => void;
  openPopout: (req: PopoutOpenRequest) => Promise<PopoutInfo>;
  dropAtCursor: (req: PopoutOpenRequest) => Promise<PopoutDropAtCursorResult>;
  focusPopout: (panelId: string) => Promise<void>;
  closePopout: (panelId: string, dispose?: boolean) => Promise<void>;
  closePopoutWindow: (windowId: string, dispose?: boolean) => Promise<void>;
}

export const usePopoutStore = create<PopoutState>((set, get) => ({
  popouts: {},
  openingPanels: {},

  connectEvents: (callbacks) => {
    activeCallbacks = callbacks;

    const applySessions = (parsed: { sessions?: PopoutInfo[] } | PopoutInfo[]) => {
      const list = Array.isArray(parsed)
        ? parsed
        : Array.isArray(parsed?.sessions)
          ? parsed.sessions
          : null;
      if (!list) return;
      const prev = get().popouts;
      const next: Record<string, PopoutInfo> = {};
      for (const item of list) {
        if (item?.panel_id) {
          next[item.panel_id] = item;
        }
      }
      set({ popouts: next });
      for (const [panelId, oldInfo] of Object.entries(prev)) {
        if (oldInfo.kind === "ssh" && !(panelId in next) && oldInfo.session_id) {
          if (useTerminalStore.getState().panels[panelId]) {
            terminalRegistry.reattachFromPopout(panelId, oldInfo.session_id);
          } else {
            activeCallbacks?.onReturnPopoutTab?.({
              type: "closed",
              panel_id: oldInfo.panel_id,
              window_id: oldInfo.window_id,
              kind: oldInfo.kind,
              host_id: oldInfo.host_id,
              host_name: oldInfo.host_name,
              host_address: oldInfo.host_address,
              session_id: oldInfo.session_id,
              title: oldInfo.title,
              origin: oldInfo.origin,
              started_at: oldInfo.started_at,
            });
          }
        }
      }
    };

    const applyPopoutEvent = (event: PopoutEvent) => {
      if (!event?.panel_id) return;

      if (event.type === "opened") {
        set((s) => {
          const existing = s.popouts[event.panel_id];
          return {
            popouts: {
              ...s.popouts,
              [event.panel_id]: {
                panel_id: event.panel_id,
                window_id: event.window_id || existing?.window_id || event.panel_id,
                kind: event.kind,
                host_id: event.host_id,
                host_name: event.host_name || existing?.host_name || "",
                host_address: event.host_address || existing?.host_address || "",
                session_id: event.session_id ?? existing?.session_id,
                title: event.title || existing?.title || "",
                origin: event.origin ?? existing?.origin,
                started_at:
                  event.started_at || existing?.started_at || new Date().toISOString(),
              },
            },
          };
        });
        if (
          event.kind === "ssh" &&
          useTerminalStore.getState().panels[event.panel_id]
        ) {
          activeCallbacks?.onDetachMainPanel?.(event.panel_id);
        }
        return;
      }

      if (event.type === "updated") {
        set((s) => {
          const existing = s.popouts[event.panel_id];
          if (!existing) return s;
          return {
            popouts: {
              ...s.popouts,
              [event.panel_id]: {
                ...existing,
                session_id: event.session_id ?? existing.session_id,
                window_id: event.window_id || existing.window_id,
                title: event.title || existing.title,
              },
            },
          };
        });
        return;
      }

      if (event.type === "closed") {
        set((s) => {
          if (!(event.panel_id in s.popouts)) return s;
          const next = { ...s.popouts };
          delete next[event.panel_id];
          return { popouts: next };
        });
        if (event.kind === "ssh") {
          if (event.dispose) {
            activeCallbacks?.onDisposeMainPanel?.(event.panel_id);
          } else if (useTerminalStore.getState().panels[event.panel_id]) {
            terminalRegistry.reattachFromPopout(event.panel_id, event.session_id);
          } else {
            activeCallbacks?.onReturnPopoutTab?.(event);
          }
        }
      }
    };

    const unsub = eventHub.subscribe("popout", (env) => {
      if (env.type === "snapshot") {
        applySessions(env.data as { sessions?: PopoutInfo[] } | PopoutInfo[]);
        return;
      }
      applyPopoutEvent(env.data as PopoutEvent);
    });

    return () => {
      if (activeCallbacks === callbacks) {
        activeCallbacks = undefined;
      }
      unsub();
    };
  },

  openPopout: async (req) => {
    set((s) => ({
      openingPanels: { ...s.openingPanels, [req.panel_id]: true },
    }));
    try {
      const info = await api.popout.open(req);
      set((s) => ({
        popouts: {
          ...s.popouts,
          [req.panel_id]: info,
        },
      }));
      if (info.kind === "ssh") {
        activeCallbacks?.onDetachMainPanel?.(info.panel_id);
      }
      return info;
    } finally {
      set((s) => {
        if (!s.openingPanels[req.panel_id]) return s;
        const next = { ...s.openingPanels };
        delete next[req.panel_id];
        return { openingPanels: next };
      });
    }
  },

  dropAtCursor: async (req) => {
    set((s) => ({
      openingPanels: { ...s.openingPanels, [req.panel_id]: true },
    }));
    try {
      const res = await api.popout.dropAtCursor(req);
      if (res.info) {
        const info = res.info;
        set((s) => ({
          popouts: {
            ...s.popouts,
            [info.panel_id]: info,
          },
        }));
        if (
          (res.action === "opened" || res.action === "attached") &&
          info.kind === "ssh"
        ) {
          activeCallbacks?.onDetachMainPanel?.(info.panel_id);
        }
      }
      return res;
    } finally {
      set((s) => {
        if (!s.openingPanels[req.panel_id]) return s;
        const next = { ...s.openingPanels };
        delete next[req.panel_id];
        return { openingPanels: next };
      });
    }
  },

  focusPopout: async (panelId) => {
    await api.popout.focus(panelId);
  },

  closePopout: async (panelId, dispose = false) => {
    await api.popout.close(panelId, dispose);
  },

  closePopoutWindow: async (windowId, dispose = false) => {
    await api.popout.closeWindow(windowId, dispose);
  },
}));
