import { create } from "zustand";
import { ApiError, UploadAbortedError, api } from "../api/client";
import type { SFTPEntry, UploadTask } from "../api/types";
import { capUploadHistory } from "../utils/uploadQueueHelpers";
import { useInventoryStore } from "./inventoryStore";

export type SidebarMode = "hosts" | "sftp";
export type SFTPSortBy = "name" | "size" | "mod_time";
export type ConflictChoice = "overwrite" | "overwrite_all" | "skip";

export const MIN_SIDEBAR_WIDTH = 260;
export const MAX_SIDEBAR_WIDTH = 560;
const DEFAULT_SIDEBAR_WIDTH = 340;

const SIDEBAR_WIDTH_KEY = "testbench.sidebarWidth.v1";
const SHOW_HIDDEN_KEY = "testbench.sftpShowHidden.v1";

function clampWidth(w: number): number {
  const maxAllowed =
    typeof window !== "undefined"
      ? Math.max(MIN_SIDEBAR_WIDTH, Math.min(MAX_SIDEBAR_WIDTH, Math.floor(window.innerWidth * 0.5)))
      : MAX_SIDEBAR_WIDTH;
  return Math.max(MIN_SIDEBAR_WIDTH, Math.min(maxAllowed, Math.round(w)));
}

function loadWidth(key: string, fallback: number): number {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return fallback;
    const n = Number(raw);
    if (Number.isFinite(n)) return clampWidth(n);
  } catch {
    // Ignore localStorage errors.
  }
  return fallback;
}

function loadShowHidden(): boolean {
  try {
    return localStorage.getItem(SHOW_HIDDEN_KEY) === "1";
  } catch {
    return false;
  }
}

export interface ConflictPromptState {
  taskId: string;
  fileName: string;
  dir: string;
  remainingCount: number;
  resolve: (choice: ConflictChoice) => void;
}

interface SFTPStoreState {
  sidebarMode: SidebarMode;
  sidebarWidth: number;
  sidebarCollapsed: boolean;

  activeHostId: string | null;
  pinned: boolean;
  pathByHost: Record<string, string>;
  homeByHost: Record<string, string>;

  currentPath: string;
  entries: SFTPEntry[];
  loading: boolean;
  error: string | null;
  unsupported: boolean;
  unsupportedReason: string | null;
  unsupportedByHost: Record<string, boolean>;

  showHidden: boolean;
  sortBy: SFTPSortBy;
  sortAsc: boolean;

  uploads: UploadTask[];
  conflictPrompt: ConflictPromptState | null;

  setSidebarMode: (mode: SidebarMode) => void;
  setSidebarWidth: (width: number) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  togglePinned: () => void;
  selectHost: (hostId: string) => void;
  openStandalone: (hostId: string) => void;

  onTerminalConnected: (hostId: string, sidebarExpanded?: boolean) => void;
  onActiveTerminalChanged: (hostId: string | null) => void;
  onAllTerminalsClosed: () => void;

  fetchDir: (hostId: string, remotePath?: string) => Promise<void>;
  refresh: () => Promise<void>;
  setShowHidden: (show: boolean) => void;
  setSort: (by: SFTPSortBy) => void;

  enqueueUploads: (hostId: string, dir: string, files: File[]) => void;
  cancelUpload: (taskId: string) => void;
  retryUpload: (taskId: string) => void;
  clearCompletedUploads: () => void;
  resolveConflict: (choice: ConflictChoice) => void;
  disconnectHost: (hostId: string) => Promise<void>;
}

let listRequestSeq = 0;
let queueRunning = false;
const pendingFiles = new Map<string, File>();
const activeAborts = new Map<string, () => void>();

export const useSftpStore = create<SFTPStoreState>((set, get) => ({
  sidebarMode: "hosts",
  sidebarWidth: loadWidth(SIDEBAR_WIDTH_KEY, DEFAULT_SIDEBAR_WIDTH),
  sidebarCollapsed: false,

  activeHostId: null,
  pinned: false,
  pathByHost: {},
  homeByHost: {},

  currentPath: "",
  entries: [],
  loading: false,
  error: null,
  unsupported: false,
  unsupportedReason: null,
  unsupportedByHost: {},

  showHidden: loadShowHidden(),
  sortBy: "name",
  sortAsc: true,

  uploads: [],
  conflictPrompt: null,

  setSidebarMode: (mode) => set({ sidebarMode: mode }),

  setSidebarWidth: (width) => {
    const clamped = clampWidth(width);
    try {
      localStorage.setItem(SIDEBAR_WIDTH_KEY, String(clamped));
    } catch {
      // Ignore localStorage errors.
    }
    set({ sidebarWidth: clamped });
  },

  setSidebarCollapsed: (collapsed) => set({ sidebarCollapsed: collapsed }),

  togglePinned: () => set((s) => ({ pinned: !s.pinned })),

  selectHost: (hostId) => {
    const cachedPath = get().pathByHost[hostId];
    set({
      activeHostId: hostId,
      pinned: true,
      currentPath: cachedPath ?? "",
      entries: [],
      error: null,
      unsupported: false,
      unsupportedReason: null,
    });
    void get().fetchDir(hostId, cachedPath);
  },

  openStandalone: (hostId) => {
    const cachedPath = get().pathByHost[hostId];
    set({
      sidebarMode: "sftp",
      activeHostId: hostId,
      pinned: true,
      currentPath: cachedPath ?? "",
      entries: [],
      error: null,
      unsupported: false,
      unsupportedReason: null,
    });
    void get().fetchDir(hostId, cachedPath);
  },

  onTerminalConnected: (hostId, sidebarExpanded) => {
    const state = get();
    const expanded = sidebarExpanded ?? !state.sidebarCollapsed;
    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host?.disable_sftp || (host?.protocol === "vnc" && (!host.username || !host.credential_id))) {
      const reason = host?.disable_sftp
        ? "此主機已設定停用 SFTP（可在主機設定重新啟用）"
        : "此 VNC 主機未設定 SSH 連線資訊，無法開啟 SFTP";
      if (!state.pinned) {
        set({
          activeHostId: hostId,
          currentPath: "",
          entries: [],
          loading: false,
          error: null,
          unsupported: true,
          unsupportedReason: reason,
        });
      }
      return;
    }

    if (state.pinned && state.activeHostId && state.activeHostId !== hostId) {
      if (expanded && !state.unsupportedByHost[hostId]) {
        set({ sidebarMode: "sftp" });
      }
      return;
    }
    if (state.unsupportedByHost[hostId]) {
      set({ activeHostId: hostId });
      void get().fetchDir(hostId, state.pathByHost[hostId]);
      return;
    }
    const alreadyActiveOrLoading =
      state.activeHostId === hostId && (state.entries.length > 0 || state.loading);
    const cachedPath = state.pathByHost[hostId];
    set({
      activeHostId: hostId,
      ...(expanded ? { sidebarMode: "sftp" as const } : {}),
    });
    if (!alreadyActiveOrLoading) {
      void get().fetchDir(hostId, cachedPath);
    }
  },

  onActiveTerminalChanged: (hostId) => {
    if (!hostId) return;
    const state = get();
    if (state.pinned) return;

    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host?.disable_sftp || (host?.protocol === "vnc" && (!host.username || !host.credential_id))) {
      const reason = host?.disable_sftp
        ? "此主機已設定停用 SFTP（可在主機設定重新啟用）"
        : "此 VNC 主機未設定 SSH 連線資訊，無法開啟 SFTP";
      set({
        activeHostId: hostId,
        currentPath: "",
        entries: [],
        loading: false,
        error: null,
        unsupported: true,
        unsupportedReason: reason,
      });
      return;
    }

    if (
      state.activeHostId === hostId &&
      (state.entries.length > 0 || state.loading || state.unsupported)
    ) {
      return;
    }
    const cachedPath = state.pathByHost[hostId];
    set({
      activeHostId: hostId,
      currentPath: cachedPath ?? "",
      entries: [],
      error: null,
      unsupported: false,
      unsupportedReason: null,
    });
    void get().fetchDir(hostId, cachedPath);
  },

  onAllTerminalsClosed: () => {
    const state = get();
    if (state.pinned) return;
    set({
      sidebarMode: "hosts",
      activeHostId: null,
      currentPath: "",
      entries: [],
      error: null,
      unsupported: false,
      unsupportedReason: null,
    });
  },

  fetchDir: async (hostId, remotePath) => {
    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host?.disable_sftp || (host?.protocol === "vnc" && (!host.username || !host.credential_id))) {
      const reason = host?.disable_sftp
        ? "此主機已設定停用 SFTP（可在主機設定重新啟用）"
        : "此 VNC 主機未設定 SSH 連線資訊，無法開啟 SFTP";
      ++listRequestSeq;
      set({
        currentPath: "",
        entries: [],
        loading: false,
        error: null,
        unsupported: true,
        unsupportedReason: reason,
      });
      return;
    }

    const seq = ++listRequestSeq;
    set({ loading: true, error: null, unsupported: false, unsupportedReason: null });
    try {
      const res = await api.sftp.list(hostId, remotePath);
      if (seq !== listRequestSeq) return;
      if (get().activeHostId !== hostId) return;

      if (res.supported === false) {
        set((s) => ({
          currentPath: "",
          entries: [],
          loading: false,
          error: null,
          unsupported: true,
          unsupportedReason:
            res.unsupported_reason ?? "此主機未啟用 SFTP 子系統，僅支援終端機連線",
          unsupportedByHost: { ...s.unsupportedByHost, [hostId]: true },
        }));
        return;
      }

      set((s) => {
        const nextUnsupported = { ...s.unsupportedByHost };
        delete nextUnsupported[hostId];
        return {
          currentPath: res.path,
          entries: res.entries,
          loading: false,
          error: null,
          unsupported: false,
          unsupportedReason: null,
          unsupportedByHost: nextUnsupported,
          pathByHost: { ...s.pathByHost, [hostId]: res.path },
          homeByHost: { ...s.homeByHost, [hostId]: res.home_dir },
        };
      });
    } catch (err) {
      if (seq !== listRequestSeq) return;
      if (get().activeHostId !== hostId) return;
      set({
        loading: false,
        unsupported: false,
        unsupportedReason: null,
        error: err instanceof Error ? err.message : "讀取遠端目錄失敗",
      });
    }
  },

  refresh: async () => {
    const { activeHostId, currentPath } = get();
    if (!activeHostId) return;
    await get().fetchDir(activeHostId, currentPath || undefined);
  },

  setShowHidden: (show) => {
    try {
      localStorage.setItem(SHOW_HIDDEN_KEY, show ? "1" : "0");
    } catch {
      // Ignore localStorage errors.
    }
    set({ showHidden: show });
  },

  setSort: (by) =>
    set((s) => ({
      sortBy: by,
      sortAsc: s.sortBy === by ? !s.sortAsc : true,
    })),

  enqueueUploads: (hostId, dir, files) => {
    if (!files.length || !dir) return;
    const newTasks: UploadTask[] = files.map((file) => {
      const id = `up-${crypto.randomUUID().slice(0, 8)}`;
      pendingFiles.set(id, file);
      return {
        id,
        hostId,
        dir,
        fileName: file.name,
        totalBytes: file.size,
        loadedBytes: 0,
        percent: 0,
        status: "queued",
      };
    });

    set((s) => {
      const { kept, droppedIds } = capUploadHistory([...newTasks, ...s.uploads]);
      for (const id of droppedIds) {
        pendingFiles.delete(id);
      }
      return { uploads: kept };
    });
    void runUploadQueue();
  },

  cancelUpload: (taskId) => {
    const abortFn = activeAborts.get(taskId);
    if (abortFn) {
      abortFn();
      activeAborts.delete(taskId);
    }
    pendingFiles.delete(taskId);
    set((s) => ({
      uploads: s.uploads.map((u) =>
        u.id === taskId && (u.status === "queued" || u.status === "uploading")
          ? { ...u, status: "canceled" }
          : u
      ),
    }));
  },

  retryUpload: (taskId) => {
    const file = pendingFiles.get(taskId);
    if (!file) return;
    set((s) => ({
      uploads: s.uploads.map((u) =>
        u.id === taskId
          ? { ...u, status: "queued", loadedBytes: 0, percent: 0, error: undefined }
          : u
      ),
    }));
    void runUploadQueue();
  },

  clearCompletedUploads: () =>
    set((s) => {
      const kept: UploadTask[] = [];
      for (const u of s.uploads) {
        if (u.status === "queued" || u.status === "uploading" || u.status === "conflict") {
          kept.push(u);
        } else {
          pendingFiles.delete(u.id);
        }
      }
      return { uploads: kept };
    }),

  resolveConflict: (choice) => {
    const prompt = get().conflictPrompt;
    if (!prompt) return;
    set({ conflictPrompt: null });
    prompt.resolve(choice);
  },

  disconnectHost: async (hostId) => {
    set((s) => {
      const nextUnsupported = { ...s.unsupportedByHost };
      delete nextUnsupported[hostId];
      return {
        unsupportedByHost: nextUnsupported,
        ...(s.activeHostId === hostId
          ? { unsupported: false, unsupportedReason: null }
          : {}),
      };
    });
    try {
      await api.sftp.disconnect(hostId);
    } finally {
      if (get().activeHostId === hostId) {
        await get().fetchDir(hostId, get().pathByHost[hostId]);
      }
    }
  },
}));

function updateTask(taskId: string, patch: Partial<UploadTask>) {
  useSftpStore.setState((s) => ({
    uploads: s.uploads.map((u) => (u.id === taskId ? { ...u, ...patch } : u)),
  }));
}

async function runUploadQueue() {
  if (queueRunning) return;
  queueRunning = true;
  const overwriteAllBatchKeys = new Set<string>();
  const dirsToRefresh = new Map<string, { hostId: string; dir: string }>();

  try {
    for (;;) {
      const state = useSftpStore.getState();
      // Process oldest queued task first (uploads are prepended newest-first).
      const queuedList = state.uploads.filter((u) => u.status === "queued");
      const next = queuedList[queuedList.length - 1];
      if (!next) {
        break;
      }

      const file = pendingFiles.get(next.id);
      if (!file) {
        updateTask(next.id, { status: "error", error: "找不到本地檔案參考" });
        continue;
      }

      const batchKey = `${next.hostId}::${next.dir}`;
      let useOverwrite = overwriteAllBatchKeys.has(batchKey);
      let finished = false;

      while (!finished) {
        updateTask(next.id, {
          status: "uploading",
          loadedBytes: 0,
          percent: 0,
          error: undefined,
        });

        let lastPercent = -1;
        let lastTime = 0;

        const req = api.sftp.uploadFile(
          next.hostId,
          next.dir,
          file,
          useOverwrite,
          (loaded, total) => {
            const pct = total > 0 ? Math.min(100, Math.round((loaded / total) * 100)) : 100;
            const now = Date.now();
            if (pct !== lastPercent || now - lastTime >= 80 || pct === 100) {
              lastPercent = pct;
              lastTime = now;
              updateTask(next.id, {
                loadedBytes: loaded,
                totalBytes: total || file.size,
                percent: pct,
              });
            }
          }
        );

        activeAborts.set(next.id, req.abort);
        try {
          await req.promise;
          activeAborts.delete(next.id);
          pendingFiles.delete(next.id);
          updateTask(next.id, {
            status: "done",
            loadedBytes: file.size,
            percent: 100,
          });
          dirsToRefresh.set(`${next.hostId}::${next.dir}`, {
            hostId: next.hostId,
            dir: next.dir,
          });
          finished = true;
        } catch (err) {
          activeAborts.delete(next.id);

          if (err instanceof UploadAbortedError) {
            pendingFiles.delete(next.id);
            updateTask(next.id, { status: "canceled" });
            finished = true;
            continue;
          }

          if (err instanceof ApiError && err.status === 409 && !useOverwrite) {
            updateTask(next.id, { status: "conflict" });
            const remaining = useSftpStore
              .getState()
              .uploads.filter((u) => u.status === "queued").length;

            const choice = await new Promise<ConflictChoice>((resolve) => {
              useSftpStore.setState({
                conflictPrompt: {
                  taskId: next.id,
                  fileName: next.fileName,
                  dir: next.dir,
                  remainingCount: remaining,
                  resolve,
                },
              });
            });

            if (choice === "overwrite_all") {
              overwriteAllBatchKeys.add(batchKey);
              useOverwrite = true;
              continue;
            }
            if (choice === "overwrite") {
              useOverwrite = true;
              continue;
            }

            pendingFiles.delete(next.id);
            updateTask(next.id, { status: "skipped" });
            finished = true;
            continue;
          }

          updateTask(next.id, {
            status: "error",
            error: err instanceof Error ? err.message : "上傳失敗",
          });
          finished = true;
        }
      }
    }
  } finally {
    queueRunning = false;
    const cur = useSftpStore.getState();
    for (const target of dirsToRefresh.values()) {
      if (cur.activeHostId === target.hostId && cur.currentPath === target.dir) {
        void cur.fetchDir(target.hostId, target.dir);
      }
    }
  }
}
