import { create } from "zustand";
import { api, ApiError } from "../api/client";
import { eventHub } from "../api/eventHub";
import type { UpdaterEvent, UpdaterStatus } from "../api/types";
import { getRuntimeConfig } from "../runtime/desktop";

interface UpdaterStoreState {
  status: UpdaterStatus;
  checking: boolean;
  silentError: boolean;

  fetchStatus: () => Promise<UpdaterStatus | null>;
  connectEvents: () => () => void;
  checkForUpdates: (options?: { silent?: boolean }) => Promise<UpdaterStatus | null>;
  startDownload: () => Promise<UpdaterStatus | null>;
  applyUpdate: () => Promise<UpdaterStatus | null>;
}

const initialStatus: UpdaterStatus = {
  current_version: getRuntimeConfig().version || "",
  state: "idle",
  can_self_update: false,
  downloaded_bytes: 0,
  total_bytes: 0,
  percent: 0,
};

export const useUpdaterStore = create<UpdaterStoreState>((set, get) => ({
  status: initialStatus,
  checking: false,
  silentError: false,

  fetchStatus: async () => {
    try {
      const status = await api.updater.status();
      set({ status });
      return status;
    } catch {
      return null;
    }
  },

  connectEvents: () => {
    return eventHub.subscribe("updater", (env) => {
      const parsed = env.data as UpdaterEvent | { status?: UpdaterStatus };
      if (!parsed?.status) return;
      // A silent background check must not surface an error after the catch
      // block already restored the previous clean UI state.
      if (get().silentError && parsed.status.state === "error") return;
      set({
        status: parsed.status,
        checking: parsed.status.state === "checking",
      });
    });
  },

  checkForUpdates: async (options) => {
    const silent = Boolean(options?.silent);
    const prev = get().status;
    set({ checking: true, silentError: silent });
    try {
      const status = await api.updater.check();
      set({ status, checking: false, silentError: false });
      return status;
    } catch (err) {
      if (silent) {
        // Silent background checks must never replace clean UI state with an error banner.
        set({ status: prev, checking: false, silentError: true });
        return null;
      }
      const message =
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "檢查更新失敗";
      set((s) => ({
        checking: false,
        silentError: false,
        status: {
          ...s.status,
          state: "error",
          error: message,
        },
      }));
      return null;
    }
  },

  startDownload: async () => {
    set({ silentError: false });
    const status = await api.updater.download();
    set({ status });
    return status;
  },

  applyUpdate: async () => {
    set({ silentError: false });
    const status = await api.updater.apply();
    set({ status });
    return status;
  },
}));
