import { create } from "zustand";
import { api } from "../api/client";
import type { PopoutEvent, PopoutInfo, PopoutOpenRequest } from "../api/types";
import { terminalRegistry } from "../terminal/terminalRegistry";

interface PopoutState {
  popouts: Record<string, PopoutInfo>;
  openingPanels: Record<string, boolean>;

  connectEvents: () => () => void;
  openPopout: (req: PopoutOpenRequest) => Promise<PopoutInfo>;
  focusPopout: (panelId: string) => Promise<void>;
  closePopout: (panelId: string) => Promise<void>;
}

export const usePopoutStore = create<PopoutState>((set) => ({
  popouts: {},
  openingPanels: {},

  connectEvents: () => {
    const es = new EventSource(api.popout.eventsUrl());

    const onSessions = (ev: MessageEvent) => {
      try {
        const parsed = JSON.parse(String(ev.data)) as
          | { sessions?: PopoutInfo[] }
          | PopoutInfo[];
        const list = Array.isArray(parsed)
          ? parsed
          : Array.isArray(parsed?.sessions)
            ? parsed.sessions
            : null;
        if (!list) return;
        const next: Record<string, PopoutInfo> = {};
        for (const item of list) {
          if (item?.panel_id) {
            next[item.panel_id] = item;
          }
        }
        set({ popouts: next });
      } catch {
        // Ignore malformed payloads.
      }
    };

    const onPopoutEvent = (ev: MessageEvent) => {
      try {
        const event = JSON.parse(String(ev.data)) as PopoutEvent;
        if (!event?.panel_id) return;

        if (event.type === "opened") {
          set((s) => {
            if (s.popouts[event.panel_id]) return s;
            return {
              popouts: {
                ...s.popouts,
                [event.panel_id]: {
                  panel_id: event.panel_id,
                  kind: event.kind,
                  host_id: event.host_id,
                  host_name: "",
                  host_address: "",
                  session_id: event.session_id,
                  title: "",
                  started_at: new Date().toISOString(),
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
            terminalRegistry.reattachFromPopout(event.panel_id);
          }
        }
      } catch {
        // Ignore malformed payloads.
      }
    };

    es.addEventListener("sessions", onSessions as EventListener);
    es.addEventListener("event", onPopoutEvent as EventListener);
    es.onmessage = onPopoutEvent;

    return () => {
      es.removeEventListener("sessions", onSessions as EventListener);
      es.removeEventListener("event", onPopoutEvent as EventListener);
      es.onmessage = null;
      es.close();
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

  focusPopout: async (panelId) => {
    await api.popout.focus(panelId);
  },

  closePopout: async (panelId) => {
    await api.popout.close(panelId);
  },
}));
