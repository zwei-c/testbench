import { create } from "zustand";
import type { BroadcastGroupId, BroadcastMode } from "../utils/broadcast";

interface BroadcastState {
  mode: BroadcastMode;
  lastActiveMode: "group" | "all";
  visibleOnly: boolean;
  panelGroups: Record<string, BroadcastGroupId>;

  setMode: (mode: BroadcastMode) => void;
  toggleBroadcast: (activePanelId?: string | null) => void;
  setVisibleOnly: (visibleOnly: boolean) => void;
  setPanelGroup: (
    panelId: string,
    groupId: BroadcastGroupId | null,
    autoEnableGroupMode?: boolean
  ) => void;
  setPanelsGroup: (
    panelIds: string[],
    groupId: BroadcastGroupId | null,
    autoEnableGroupMode?: boolean
  ) => void;
  clearAllGroups: () => void;
  removePanel: (panelId: string) => void;
}

export const useBroadcastStore = create<BroadcastState>((set) => ({
  mode: "off",
  lastActiveMode: "all",
  visibleOnly: false,
  panelGroups: {},

  setMode: (mode) =>
    set((s) => ({
      mode,
      lastActiveMode: mode === "off" ? s.lastActiveMode : mode,
    })),

  toggleBroadcast: (activePanelId) =>
    set((s) => {
      if (s.mode !== "off") {
        return { mode: "off" };
      }
      const hasGroup =
        Boolean(activePanelId && s.panelGroups[activePanelId]) ||
        Object.keys(s.panelGroups).length > 0;
      const nextMode: "group" | "all" = hasGroup ? "group" : s.lastActiveMode;
      return {
        mode: nextMode,
        lastActiveMode: nextMode,
      };
    }),

  setVisibleOnly: (visibleOnly) => set({ visibleOnly }),

  setPanelGroup: (panelId, groupId, autoEnableGroupMode = false) =>
    set((s) => {
      const nextGroups = { ...s.panelGroups };
      if (groupId) {
        nextGroups[panelId] = groupId;
      } else {
        delete nextGroups[panelId];
      }
      const shouldEnable = groupId && autoEnableGroupMode && s.mode === "off";
      return {
        panelGroups: nextGroups,
        mode: shouldEnable ? "group" : s.mode,
        lastActiveMode: shouldEnable ? "group" : s.lastActiveMode,
      };
    }),

  setPanelsGroup: (panelIds, groupId, autoEnableGroupMode = false) =>
    set((s) => {
      if (panelIds.length === 0) return s;
      const nextGroups = { ...s.panelGroups };
      for (const panelId of panelIds) {
        if (groupId) {
          nextGroups[panelId] = groupId;
        } else {
          delete nextGroups[panelId];
        }
      }
      const shouldEnable = groupId && autoEnableGroupMode && s.mode === "off";
      return {
        panelGroups: nextGroups,
        mode: shouldEnable ? "group" : s.mode,
        lastActiveMode: shouldEnable ? "group" : s.lastActiveMode,
      };
    }),

  clearAllGroups: () =>
    set((s) => ({
      panelGroups: {},
      mode: s.mode === "group" ? "off" : s.mode,
    })),

  removePanel: (panelId) =>
    set((s) => {
      if (!(panelId in s.panelGroups)) return s;
      const nextGroups = { ...s.panelGroups };
      delete nextGroups[panelId];
      return { panelGroups: nextGroups };
    }),
}));
