import { create } from "zustand";
import { api } from "../api/client";
import type {
  EmbedRDPBounds,
  EmbedRDPOpenRequest,
  EmbedRDPSessionInfo,
  EmbedRDPStatusEvent,
  EmbedRDPWindowMode,
} from "../api/types";
import { sseUrl } from "../runtime/desktop";

export interface AutoReturnedNotice {
  id: number;
  panelId: string;
  hostName: string;
  reason: string;
}

interface RdpState {
  embedPanels: Record<string, EmbedRDPSessionInfo>;
  embedLaunchingPanels: Record<string, boolean>;
  embedVisiblePanels: Record<string, boolean>;
  occluded: boolean;
  occlusionReasons: Record<string, boolean>;
  mainOcclusionReasons: Record<string, boolean>;
  panelOcclusionReasons: Record<string, Record<string, boolean>>;
  autoReturnedNotice: AutoReturnedNotice | null;

  openEmbedded: (req: EmbedRDPOpenRequest) => Promise<EmbedRDPSessionInfo>;
  updateEmbeddedBounds: (
    panelId: string,
    bounds: EmbedRDPBounds
  ) => Promise<void>;
  setWindowMode: (
    panelId: string,
    mode: EmbedRDPWindowMode
  ) => Promise<EmbedRDPSessionInfo | undefined>;
  focusPopout: (panelId: string) => Promise<void>;
  closeEmbedded: (panelId: string) => Promise<void>;
  setOcclusionReason: (reason: string, active: boolean) => void;
  setPanelOcclusionReason: (
    panelId: string,
    reason: string,
    active: boolean
  ) => void;
  dismissAutoReturnedNotice: () => void;
  connectEmbedEvents: () => () => void;
}

let lastSentOccluded: boolean | null = null;
let occlusionSeq = 0;
let nextLaunchGen = 0;
let nextAutoReturnId = 0;
const latestLaunchGenByPanel = new Map<string, number>();
const latestModeSeqByPanel = new Map<string, number>();
const panelSeqMap = new Map<string, number>();
const lastSentPanelOccluded = new Map<string, boolean>();
const panelOcclusionSeq = new Map<string, number>();

export function nextPanelSeq(panelId: string): number {
  const next = (panelSeqMap.get(panelId) ?? 0) + 1;
  panelSeqMap.set(panelId, next);
  return next;
}

export const useRdpStore = create<RdpState>((set, get) => ({
  embedPanels: {},
  embedLaunchingPanels: {},
  embedVisiblePanels: {},
  occluded: false,
  occlusionReasons: {},
  mainOcclusionReasons: {},
  panelOcclusionReasons: {},
  autoReturnedNotice: null,

  openEmbedded: async (req) => {
    const gen = ++nextLaunchGen;
    latestLaunchGenByPanel.set(req.panel_id, gen);
    const seq = req.bounds.seq ?? nextPanelSeq(req.panel_id);
    const reqWithSeq: EmbedRDPOpenRequest = {
      ...req,
      bounds: { ...req.bounds, seq },
    };

    set((s) => ({
      embedLaunchingPanels: { ...s.embedLaunchingPanels, [req.panel_id]: true },
      embedVisiblePanels: {
        ...s.embedVisiblePanels,
        [req.panel_id]: req.bounds.visible,
      },
      autoReturnedNotice:
        s.autoReturnedNotice?.panelId === req.panel_id
          ? null
          : s.autoReturnedNotice,
      embedPanels: {
        ...s.embedPanels,
        [req.panel_id]: {
          panel_id: req.panel_id,
          host_id: req.host_id,
          host_name: s.embedPanels[req.panel_id]?.host_name ?? "",
          target_addr: s.embedPanels[req.panel_id]?.target_addr ?? "",
          local_addr: "",
          state: "connecting",
          window_mode: "embedded",
          sftp_available: s.embedPanels[req.panel_id]?.sftp_available,
          tunneled: false,
          jump_count: 0,
          started_at: new Date().toISOString(),
        },
      },
    }));

    try {
      const info = await api.embedRdp.open(reqWithSeq);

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
        const merged: EmbedRDPSessionInfo = keepCurState
          ? {
              ...info,
              // Preserve newer SSE state if already received before HTTP response resolved.
              state: cur.state,
              window_mode: cur.window_mode ?? info.window_mode ?? "embedded",
              sftp_available: info.sftp_available ?? cur.sftp_available,
              error: cur.error ?? info.error,
              disconnect_code: cur.disconnect_code ?? info.disconnect_code,
            }
          : {
              ...info,
              window_mode: info.window_mode ?? "embedded",
            };
        return {
          embedPanels: {
            ...s.embedPanels,
            [req.panel_id]: merged,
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
              window_mode: "embedded",
              sftp_available: s.embedPanels[req.panel_id]?.sftp_available,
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
    if (info.window_mode === "native-popout") {
      if (get().embedVisiblePanels[panelId]) {
        set((s) => ({
          embedVisiblePanels: { ...s.embedVisiblePanels, [panelId]: false },
        }));
      }
      return;
    }
    if (get().embedVisiblePanels[panelId] !== bounds.visible) {
      set((s) => ({
        embedVisiblePanels: { ...s.embedVisiblePanels, [panelId]: bounds.visible },
      }));
    }
    const seq = bounds.seq ?? nextPanelSeq(panelId);
    try {
      await api.embedRdp.updateBounds(panelId, { ...bounds, seq });
    } catch {
      // Ignore transient resize races while closing/connecting.
    }
  },

  setWindowMode: async (panelId, mode) => {
    const cur = get().embedPanels[panelId];
    if (!cur) return undefined;
    const seq = nextPanelSeq(panelId);
    latestModeSeqByPanel.set(panelId, seq);

    const info = await api.embedRdp.setWindowMode(panelId, mode, seq);
    if (latestModeSeqByPanel.get(panelId) !== seq || !get().embedPanels[panelId]) {
      return info;
    }

    set((s) => {
      const latest = s.embedPanels[panelId];
      if (!latest) return s;
      const keepEnded =
        (latest.state === "disconnected" || latest.state === "error") &&
        info.state !== "disconnected" &&
        info.state !== "error";
      const nextMode = keepEnded
        ? latest.window_mode ?? "embedded"
        : info.window_mode ?? mode;
      const nextVis = { ...s.embedVisiblePanels };
      if (nextMode === "native-popout" || keepEnded) {
        nextVis[panelId] = false;
      }
      return {
        embedVisiblePanels: nextVis,
        embedPanels: {
          ...s.embedPanels,
          [panelId]: {
            ...latest,
            ...info,
            state: keepEnded ? latest.state : info.state,
            window_mode: nextMode,
            sftp_available: info.sftp_available ?? latest.sftp_available,
            error: keepEnded ? latest.error : info.error,
            disconnect_code: keepEnded
              ? latest.disconnect_code
              : info.disconnect_code,
          },
        },
      };
    });
    return info;
  },

  focusPopout: async (panelId) => {
    await api.embedRdp.focus(panelId);
  },

  closeEmbedded: async (panelId) => {
    const hadPanel =
      Boolean(get().embedPanels[panelId]) ||
      Boolean(get().embedLaunchingPanels[panelId]) ||
      latestLaunchGenByPanel.has(panelId);
    latestLaunchGenByPanel.delete(panelId);
    latestModeSeqByPanel.delete(panelId);
    panelSeqMap.delete(panelId);
    lastSentPanelOccluded.delete(panelId);
    panelOcclusionSeq.delete(panelId);

    set((s) => {
      const next = { ...s.embedPanels };
      delete next[panelId];
      const nextLaunch = { ...s.embedLaunchingPanels };
      delete nextLaunch[panelId];
      const nextVis = { ...s.embedVisiblePanels };
      delete nextVis[panelId];
      const nextPanelOcc = { ...s.panelOcclusionReasons };
      delete nextPanelOcc[panelId];
      return {
        embedPanels: next,
        embedLaunchingPanels: nextLaunch,
        embedVisiblePanels: nextVis,
        panelOcclusionReasons: nextPanelOcc,
        autoReturnedNotice:
          s.autoReturnedNotice?.panelId === panelId
            ? null
            : s.autoReturnedNotice,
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
    const prev = get().mainOcclusionReasons;
    const prevVal = Boolean(prev[reason]);
    if (prevVal === active) return;

    const nextReasons = { ...prev };
    if (active) nextReasons[reason] = true;
    else delete nextReasons[reason];

    const nextOccluded = Object.keys(nextReasons).length > 0;
    set({
      mainOcclusionReasons: nextReasons,
      occlusionReasons: nextReasons,
      occluded: nextOccluded,
    });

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

  setPanelOcclusionReason: (panelId, reason, active) => {
    const allPrev = get().panelOcclusionReasons;
    const prev = allPrev[panelId] ?? {};
    const prevVal = Boolean(prev[reason]);
    if (prevVal === active) return;

    const nextPanelReasons = { ...prev };
    if (active) nextPanelReasons[reason] = true;
    else delete nextPanelReasons[reason];

    const nextOccluded = Object.keys(nextPanelReasons).length > 0;
    const nextAll = { ...allPrev };
    if (nextOccluded) nextAll[panelId] = nextPanelReasons;
    else delete nextAll[panelId];

    set({ panelOcclusionReasons: nextAll });

    const prevSent = lastSentPanelOccluded.get(panelId);
    if (prevSent !== nextOccluded) {
      const seq = (panelOcclusionSeq.get(panelId) ?? 0) + 1;
      panelOcclusionSeq.set(panelId, seq);
      lastSentPanelOccluded.set(panelId, nextOccluded);
      void api.embedRdp.setPanelOccluded(panelId, nextOccluded).catch(() => {
        if (panelOcclusionSeq.get(panelId) === seq) {
          if (prevSent === undefined) {
            lastSentPanelOccluded.delete(panelId);
          } else {
            lastSentPanelOccluded.set(panelId, prevSent);
          }
        }
      });
    }
  },

  dismissAutoReturnedNotice: () => set({ autoReturnedNotice: null }),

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
          backendMap.set(item.panel_id, {
            ...item,
            window_mode: item.window_mode ?? "embedded",
          });
        }
        set((s) => {
          const next: Record<string, EmbedRDPSessionInfo> = {};
          const nextVis: Record<string, boolean> = {};
          for (const [panelId, item] of backendMap) {
            next[panelId] = item;
            if (item.window_mode === "native-popout") {
              nextVis[panelId] = false;
            } else if (panelId in s.embedVisiblePanels) {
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
          const wasNativePopout = cur.window_mode === "native-popout";
          const nextWindowMode: EmbedRDPWindowMode =
            event.window_mode ??
            (wasNativePopout && isEnded
              ? "embedded"
              : cur.window_mode ?? "embedded");
          const autoReturned =
            wasNativePopout && isEnded && nextWindowMode === "embedded";

          let nextVis = s.embedVisiblePanels;
          if (isEnded) {
            if (event.panel_id in s.embedVisiblePanels) {
              nextVis = { ...s.embedVisiblePanels };
              delete nextVis[event.panel_id];
            }
          } else if (nextWindowMode === "native-popout") {
            if (s.embedVisiblePanels[event.panel_id] !== false) {
              nextVis = {
                ...s.embedVisiblePanels,
                [event.panel_id]: false,
              };
            }
          }

          const nextNotice: AutoReturnedNotice | null = autoReturned
            ? {
                id: ++nextAutoReturnId,
                panelId: event.panel_id,
                hostName: cur.host_name || "RDP 主機",
                reason:
                  event.error?.trim() ||
                  (event.state === "disconnected"
                    ? "遠端桌面連線已中斷"
                    : "RDP 連線發生錯誤"),
              }
            : s.autoReturnedNotice;

          return {
            embedVisiblePanels: nextVis,
            autoReturnedNotice: nextNotice,
            embedPanels: {
              ...s.embedPanels,
              [event.panel_id]: {
                ...cur,
                state: event.state,
                window_mode: nextWindowMode,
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
