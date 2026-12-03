import { create } from "zustand";
import { api } from "../api/client";
import type {
  EmbedRDPBounds,
  EmbedRDPOpenRequest,
  EmbedRDPSessionInfo,
  EmbedRDPStatusEvent,
} from "../api/types";
import { sseUrl } from "../runtime/desktop";

interface RdpState {
  embedPanels: Record<string, EmbedRDPSessionInfo>;
  embedLaunchingPanels: Record<string, boolean>;
  embedVisiblePanels: Record<string, boolean>;
  occluded: boolean;
  occlusionReasons: Record<string, boolean>;

  openEmbedded: (req: EmbedRDPOpenRequest) => Promise<EmbedRDPSessionInfo>;
  updateEmbeddedBounds: (
    panelId: string,
    bounds: EmbedRDPBounds
  ) => Promise<void>;
  closeEmbedded: (panelId: string) => Promise<void>;
  setOcclusionReason: (reason: string, active: boolean) => void;
  connectEmbedEvents: () => () => void;
}

let lastSentOccluded: boolean | null = null;
let occlusionSeq = 0;
let nextLaunchGen = 0;
const latestLaunchGenByPanel = new Map<string, number>();

export const useRdpStore = create<RdpState>((set, get) => ({
  embedPanels: {},
  embedLaunchingPanels: {},
  embedVisiblePanels: {},
  occluded: false,
  occlusionReasons: {},

  openEmbedded: async (req) => {
    const gen = ++nextLaunchGen;
    latestLaunchGenByPanel.set(req.panel_id, gen);

    set((s) => ({
      embedLaunchingPanels: { ...s.embedLaunchingPanels, [req.panel_id]: true },
      embedVisiblePanels: {
        ...s.embedVisiblePanels,
        [req.panel_id]: req.bounds.visible,
      },
      embedPanels: {
        ...s.embedPanels,
        [req.panel_id]: {
          panel_id: req.panel_id,
          host_id: req.host_id,
          host_name: s.embedPanels[req.panel_id]?.host_name ?? "",
          target_addr: s.embedPanels[req.panel_id]?.target_addr ?? "",
          local_addr: "",
          state: "connecting",
          tunneled: false,
          jump_count: 0,
          started_at: new Date().toISOString(),
        },
      },
    }));

    try {
      const info = await api.embedRdp.open(req);

      if (latestLaunchGenByPanel.get(req.panel_id) !== gen) {
        // Panel was closed (or superseded) while open() was in flight.
        if (!latestLaunchGenByPanel.has(req.panel_id)) {
          void api.embedRdp.close(req.panel_id).catch(() => {});
        }
        return info;
      }

      set((s) => {
        const cur = s.embedPanels[req.panel_id];
        const keepCurState = cur && cur.state !== "connecting";
        return {
          embedPanels: {
            ...s.embedPanels,
            [req.panel_id]: keepCurState
              ? {
                  ...info,
                  // Preserve newer SSE state if already received before HTTP response resolved.
                  state: cur.state,
                  error: cur.error ?? info.error,
                  disconnect_code: cur.disconnect_code ?? info.disconnect_code,
                }
              : info,
          },
        };
      });
      return info;
    } catch (err) {
      if (latestLaunchGenByPanel.get(req.panel_id) !== gen) {
        throw err;
      }
      const msg = err instanceof Error ? err.message : "無法開啟內嵌 RDP";
      set((s) => {
        const nextVis = { ...s.embedVisiblePanels };
        delete nextVis[req.panel_id];
        return {
          embedVisiblePanels: nextVis,
          embedPanels: {
            ...s.embedPanels,
            [req.panel_id]: {
              panel_id: req.panel_id,
              host_id: req.host_id,
              host_name: s.embedPanels[req.panel_id]?.host_name ?? "",
              target_addr: s.embedPanels[req.panel_id]?.target_addr ?? "",
              local_addr: "",
              state: "error",
              error: msg,
              tunneled: false,
              jump_count: 0,
              started_at: new Date().toISOString(),
            },
          },
        };
      });
      throw err;
    } finally {
      if (
        latestLaunchGenByPanel.get(req.panel_id) === gen ||
        !latestLaunchGenByPanel.has(req.panel_id)
      ) {
        set((s) => {
          if (!s.embedLaunchingPanels[req.panel_id]) return s;
          const next = { ...s.embedLaunchingPanels };
          delete next[req.panel_id];
          return { embedLaunchingPanels: next };
        });
      }
    }
  },

  updateEmbeddedBounds: async (panelId, bounds) => {
    const info = get().embedPanels[panelId];
    if (!info || info.state === "disconnected" || info.state === "error") {
      if (get().embedVisiblePanels[panelId]) {
        set((s) => {
          const nextVis = { ...s.embedVisiblePanels };
          delete nextVis[panelId];
          return { embedVisiblePanels: nextVis };
        });
      }
      return;
    }
    if (get().embedVisiblePanels[panelId] !== bounds.visible) {
      set((s) => ({
        embedVisiblePanels: { ...s.embedVisiblePanels, [panelId]: bounds.visible },
      }));
    }
    try {
      await api.embedRdp.updateBounds(panelId, bounds);
    } catch {
      // Ignore transient resize races while closing/connecting.
    }
  },

  closeEmbedded: async (panelId) => {
    const hadPanel =
      Boolean(get().embedPanels[panelId]) ||
      Boolean(get().embedLaunchingPanels[panelId]) ||
      latestLaunchGenByPanel.has(panelId);
    latestLaunchGenByPanel.delete(panelId);

    set((s) => {
      const next = { ...s.embedPanels };
      delete next[panelId];
      const nextLaunch = { ...s.embedLaunchingPanels };
      delete nextLaunch[panelId];
      const nextVis = { ...s.embedVisiblePanels };
      delete nextVis[panelId];
      return {
        embedPanels: next,
        embedLaunchingPanels: nextLaunch,
        embedVisiblePanels: nextVis,
      };
    });
    if (!hadPanel) return;
    try {
      await api.embedRdp.close(panelId);
    } catch {
      // Already closed on backend.
    }
  },

  setOcclusionReason: (reason, active) => {
    const prev = get().occlusionReasons;
    const prevVal = Boolean(prev[reason]);
    if (prevVal === active) return;

    const nextReasons = { ...prev };
    if (active) nextReasons[reason] = true;
    else delete nextReasons[reason];

    const nextOccluded = Object.keys(nextReasons).length > 0;
    set({ occlusionReasons: nextReasons, occluded: nextOccluded });

    if (lastSentOccluded !== nextOccluded) {
      const prevSent = lastSentOccluded;
      const seq = ++occlusionSeq;
      lastSentOccluded = nextOccluded;
      void api.embedRdp.setOccluded(nextOccluded).catch(() => {
        if (occlusionSeq === seq) {
          lastSentOccluded = prevSent;
        }
      });
    }
  },

  connectEmbedEvents: () => {
    const es = new EventSource(sseUrl("/api/rdp/embed/events"));

    const onSnapshot = (ev: MessageEvent) => {
      try {
        const parsed = JSON.parse(String(ev.data)) as {
          sessions?: EmbedRDPSessionInfo[];
        };
        if (!Array.isArray(parsed.sessions)) return;
        const backendMap = new Map<string, EmbedRDPSessionInfo>();
        for (const item of parsed.sessions) {
          backendMap.set(item.panel_id, item);
        }
        set((s) => {
          const next: Record<string, EmbedRDPSessionInfo> = {};
          const nextVis: Record<string, boolean> = {};
          for (const [panelId, item] of backendMap) {
            next[panelId] = item;
            if (panelId in s.embedVisiblePanels) {
              nextVis[panelId] = s.embedVisiblePanels[panelId];
            }
          }
          for (const [panelId, cur] of Object.entries(s.embedPanels)) {
            if (!backendMap.has(panelId) && s.embedLaunchingPanels[panelId]) {
              next[panelId] = cur;
              if (panelId in s.embedVisiblePanels) {
                nextVis[panelId] = s.embedVisiblePanels[panelId];
              }
            }
          }
          return { embedPanels: next, embedVisiblePanels: nextVis };
        });
      } catch {
        // Ignore malformed payloads.
      }
    };

    const onState = (ev: MessageEvent) => {
      try {
        const event = JSON.parse(String(ev.data)) as EmbedRDPStatusEvent;
        set((s) => {
          const cur = s.embedPanels[event.panel_id];
          if (!cur) return s;
          const isEnded =
            event.state === "disconnected" || event.state === "error";
          const nextVis = isEnded
            ? (() => {
                const copy = { ...s.embedVisiblePanels };
                delete copy[event.panel_id];
                return copy;
              })()
            : s.embedVisiblePanels;
          return {
            embedVisiblePanels: nextVis,
            embedPanels: {
              ...s.embedPanels,
              [event.panel_id]: {
                ...cur,
                state: event.state,
                error: event.error,
                disconnect_code: event.disconnect_code,
              },
            },
          };
        });
      } catch {
        // Ignore malformed payloads.
      }
    };

    es.addEventListener("sessions", onSnapshot as EventListener);
    es.addEventListener("state", onState as EventListener);
    return () => {
      es.removeEventListener("sessions", onSnapshot as EventListener);
      es.removeEventListener("state", onState as EventListener);
      es.close();
    };
  },
}));
