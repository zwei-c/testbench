import { create } from "zustand";
import { ApiError, UploadAbortedError, api } from "../api/client";
import { eventHub } from "../api/eventHub";
import type {
  BatchDownloadItem,
  DownloadEvent,
  DownloadTask,
  RemoteTransferEvent,
  RemoteTransferRequest,
  RemoteTransferTask,
  LocalUploadEntry,
  SFTPEntry,
  UploadTask,
} from "../api/types";
import {
  EMPTY_SFTP_ENTRIES,
  type SftpHostView,
  type SftpViewsByHost,
  applyHostListError,
  applyHostListSuccess,
  applyHostUnsupported,
  createEmptyHostView,
  getSftpUnsupportedReason,
  hostSupportsSftp,
  isLatestHostRequestSeq,
  nextHostRequestSeq,
  releaseSurfaceFromConflict,
  resolveConflictTargetSurface,
  setHostViewLoading,
  shouldRefreshDirOnUploadFinish,
} from "../utils/sftpHelpers";
import { capUploadHistory } from "../utils/uploadQueueHelpers";
import { useInventoryStore } from "./inventoryStore";
import { isLocalTerminalHostId } from "../utils/localTerminal";

export type SidebarMode = "hosts" | "sftp" | "snippets";
export type SFTPSortBy = "name" | "size" | "mod_time";
export type ConflictChoice = "overwrite" | "overwrite_all" | "skip";
export type { SftpHostView, SftpViewsByHost };

export const MIN_SIDEBAR_WIDTH = 260;
export const MAX_SIDEBAR_WIDTH = 560;
const DEFAULT_SIDEBAR_WIDTH = 340;

const SIDEBAR_WIDTH_KEY = "testbench.sidebarWidth.v1";
const SHOW_HIDDEN_KEY = "testbench.sftpShowHidden.v1";
const LAST_TRANSFER_TARGET_KEY = "testbench.sftpLastTransferTarget.v1";
const UPLOAD_CONCURRENCY = 4;

export interface LastTransferTarget {
  destHostId: string;
  destDir: string;
}

function loadLastTransferTarget(): LastTransferTarget | null {
  try {
    const raw = localStorage.getItem(LAST_TRANSFER_TARGET_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<LastTransferTarget>;
    if (typeof parsed?.destHostId === "string" && parsed.destHostId) {
      return {
        destHostId: parsed.destHostId,
        destDir: typeof parsed.destDir === "string" ? parsed.destDir : "",
      };
    }
  } catch {
    // Ignore localStorage errors.
  }
  return null;
}

function saveLastTransferTarget(target: LastTransferTarget) {
  try {
    localStorage.setItem(LAST_TRANSFER_TARGET_KEY, JSON.stringify(target));
  } catch {
    // Ignore localStorage errors.
  }
}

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
  surfaceId: string;
  resolve: (choice: ConflictChoice) => void;
}

interface SFTPStoreState {
  sidebarMode: SidebarMode;
  sidebarWidth: number;
  sidebarCollapsed: boolean;

  activeHostId: string | null;
  pinned: boolean;
  viewsByHost: SftpViewsByHost;

  // Projected view fields for activeHostId (kept in sync for backward compatibility).
  currentPath: string;
  entries: SFTPEntry[];
  loading: boolean;
  error: string | null;
  unsupported: boolean;
  unsupportedReason: string | null;

  showHidden: boolean;
  sortBy: SFTPSortBy;
  sortAsc: boolean;

  uploads: UploadTask[];
  downloads: DownloadTask[];
  transfers: RemoteTransferTask[];
  lastTransferTarget: LastTransferTarget | null;
  lastCompletedTransfer: { hostId: string; destDir: string; at: number } | null;
  conflictPrompt: ConflictPromptState | null;
  mountedSurfaces: Set<string>;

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
  refresh: (hostId?: string) => Promise<void>;
  setShowHidden: (show: boolean) => void;
  setSort: (by: SFTPSortBy) => void;

  enqueueUploadEntries: (
    hostId: string,
    dir: string,
    items: LocalUploadEntry[],
    surfaceId?: string
  ) => void;
  cancelUpload: (taskId: string) => void;
  retryUpload: (taskId: string) => void;
  clearCompletedUploads: () => void;
  connectDownloadEvents: () => () => void;
  startDownload: (
    hostId: string,
    remotePath: string,
    defaultName: string,
    isDir: boolean,
    ownerDoc?: Document
  ) => Promise<{ canceled: boolean; started: boolean; fileName: string }>;
  startBatchDownload: (
    hostId: string,
    items: BatchDownloadItem[],
    ownerDoc?: Document
  ) => Promise<{ canceled: boolean; count: number; dirName?: string }>;
  cancelDownload: (taskId: string) => void;
  retryDownload: (taskId: string) => void;
  startRemoteTransfer: (req: RemoteTransferRequest) => Promise<RemoteTransferTask>;
  cancelRemoteTransfer: (taskId: string) => void;
  retryRemoteTransfer: (taskId: string) => void;
  clearCompletedTransfers: () => void;
  resolveConflict: (choice: ConflictChoice) => void;
  registerSurface: (surfaceId: string) => void;
  unregisterSurface: (surfaceId: string) => void;
  disconnectHost: (hostId: string) => Promise<void>;
  clearHostState: (hostId: string) => void;
}

const listRequestSeqByHost = new Map<string, number>();
let activeUploadWorkers = 0;
const pendingSources = new Map<string, LocalUploadEntry>();
const taskSurfaceIds = new Map<string, string>();
const activeAborts = new Map<string, () => void>();
const canceledUploadIds = new Set<string>();
const overwriteAllBatchKeys = new Set<string>();
const ensuredRemoteDirs = new Map<string, Promise<void>>();
const uploadDirsToRefresh = new Map<string, { hostId: string; dir: string }>();
// Conflict prompts are serialized through conflictPromptChain. Track tasks that
// still have a queued/running chain callback and their worker-facing resolvers
// so cancellation can settle a waiting worker immediately without allowing the
// later chain callback to create a ghost prompt.
const conflictChainPendingIds = new Set<string>();
const pendingConflictResolvers = new Map<string, (choice: ConflictChoice) => void>();
const inFlightUploadIds = new Set<string>();
let conflictPromptChain: Promise<void> = Promise.resolve();

function joinPosixSubdir(baseDir: string, relDir?: string): string {
  const cleanBase = baseDir === "/" ? "/" : baseDir.replace(/\/+$/, "");
  const cleanRel = (relDir ?? "").replace(/^\/+|\/+$/g, "");
  if (!cleanRel) return cleanBase || "/";
  return cleanBase === "/" ? `/${cleanRel}` : `${cleanBase}/${cleanRel}`;
}

function upsertRemoteTransferTask(
  list: RemoteTransferTask[],
  next: RemoteTransferTask
): RemoteTransferTask[] {
  const idx = list.findIndex((t) => t.id === next.id);
  if (idx === -1) return [next, ...list];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

function isRemoteTransferActive(status: RemoteTransferTask["status"]): boolean {
  return status === "queued" || status === "probing" || status === "running";
}

function upsertDownloadTask(list: DownloadTask[], next: DownloadTask): DownloadTask[] {
  const idx = list.findIndex((d) => d.id === next.id);
  if (idx === -1) return [next, ...list];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}


function projectActiveView(
  activeHostId: string | null,
  viewsByHost: SftpViewsByHost
): Pick<
  SFTPStoreState,
  "currentPath" | "entries" | "loading" | "error" | "unsupported" | "unsupportedReason"
> {
  const view = activeHostId ? viewsByHost[activeHostId] : undefined;
  if (!view) {
    return {
      currentPath: "",
      entries: EMPTY_SFTP_ENTRIES,
      loading: false,
      error: null,
      unsupported: false,
      unsupportedReason: null,
    };
  }
  return {
    currentPath: view.currentPath,
    entries: view.entries,
    loading: view.loading,
    error: view.error,
    unsupported: view.unsupported,
    unsupportedReason: view.unsupportedReason,
  };
}

export const useSftpStore = create<SFTPStoreState>((set, get) => ({
  sidebarMode: "hosts",
  sidebarWidth: loadWidth(SIDEBAR_WIDTH_KEY, DEFAULT_SIDEBAR_WIDTH),
  sidebarCollapsed: false,

  activeHostId: null,
  pinned: false,
  viewsByHost: {},

  currentPath: "",
  entries: EMPTY_SFTP_ENTRIES,
  loading: false,
  error: null,
  unsupported: false,
  unsupportedReason: null,

  showHidden: loadShowHidden(),
  sortBy: "name",
  sortAsc: true,

  uploads: [],
  downloads: [],
  transfers: [],
  lastTransferTarget: loadLastTransferTarget(),
  lastCompletedTransfer: null,
  conflictPrompt: null,
  mountedSurfaces: new Set<string>(),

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
    const cachedPath = get().viewsByHost[hostId]?.currentPath || undefined;
    set((s) => {
      const prev = s.viewsByHost[hostId] ?? createEmptyHostView();
      const nextViews: SftpViewsByHost = {
        ...s.viewsByHost,
        [hostId]: {
          ...prev,
          error: null,
          unsupported: false,
          unsupportedReason: null,
        },
      };
      return {
        activeHostId: hostId,
        pinned: true,
        viewsByHost: nextViews,
        ...projectActiveView(hostId, nextViews),
      };
    });
    void get().fetchDir(hostId, cachedPath);
  },

  openStandalone: (hostId) => {
    const cachedPath = get().viewsByHost[hostId]?.currentPath || undefined;
    set((s) => {
      const prev = s.viewsByHost[hostId] ?? createEmptyHostView();
      const nextViews: SftpViewsByHost = {
        ...s.viewsByHost,
        [hostId]: {
          ...prev,
          error: null,
          unsupported: false,
          unsupportedReason: null,
        },
      };
      return {
        sidebarMode: "sftp",
        activeHostId: hostId,
        pinned: true,
        viewsByHost: nextViews,
        ...projectActiveView(hostId, nextViews),
      };
    });
    void get().fetchDir(hostId, cachedPath);
  },

  onTerminalConnected: (hostId) => {
    if (isLocalTerminalHostId(hostId)) return;
    const state = get();
    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host && !hostSupportsSftp(host)) {
      const reason = getSftpUnsupportedReason(host);
      set((s) => {
        const nextViews = applyHostUnsupported(s.viewsByHost, hostId, reason);
        const nextActive = s.pinned ? s.activeHostId : hostId;
        return {
          activeHostId: nextActive,
          viewsByHost: nextViews,
          ...projectActiveView(nextActive, nextViews),
        };
      });
      return;
    }

    const targetView = state.viewsByHost[hostId];
    if (state.pinned && state.activeHostId && state.activeHostId !== hostId) {
      return;
    }

    if (targetView?.unsupported) {
      set((s) => ({
        activeHostId: hostId,
        ...projectActiveView(hostId, s.viewsByHost),
      }));
      void get().fetchDir(hostId, targetView.currentPath || undefined);
      return;
    }

    const alreadyActiveOrLoading =
      state.activeHostId === hostId &&
      Boolean(targetView && (targetView.entries.length > 0 || targetView.loading));
    const cachedPath = targetView?.currentPath || undefined;
    set((s) => ({
      activeHostId: hostId,
      ...projectActiveView(hostId, s.viewsByHost),
    }));
    if (!alreadyActiveOrLoading) {
      void get().fetchDir(hostId, cachedPath);
    }
  },

  onActiveTerminalChanged: (hostId) => {
    if (!hostId || isLocalTerminalHostId(hostId)) return;
    const state = get();
    if (state.pinned) return;

    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host && !hostSupportsSftp(host)) {
      const reason = getSftpUnsupportedReason(host);
      set((s) => {
        const nextViews = applyHostUnsupported(s.viewsByHost, hostId, reason);
        return {
          activeHostId: hostId,
          viewsByHost: nextViews,
          ...projectActiveView(hostId, nextViews),
        };
      });
      return;
    }

    const existing = state.viewsByHost[hostId];
    if (
      state.activeHostId === hostId &&
      existing &&
      (existing.entries.length > 0 || existing.loading || existing.unsupported)
    ) {
      return;
    }

    const cachedPath = existing?.currentPath || undefined;
    set((s) => ({
      activeHostId: hostId,
      ...projectActiveView(hostId, s.viewsByHost),
    }));
    void get().fetchDir(hostId, cachedPath);
  },

  onAllTerminalsClosed: () => {
    const state = get();
    if (state.pinned) return;
    set((s) => ({
      sidebarMode: "hosts",
      activeHostId: null,
      ...projectActiveView(null, s.viewsByHost),
    }));
  },

  fetchDir: async (hostId, remotePath) => {
    const host = useInventoryStore.getState().hosts.find((h) => h.id === hostId);
    if (host && !hostSupportsSftp(host)) {
      const reason = getSftpUnsupportedReason(host);
      nextHostRequestSeq(listRequestSeqByHost, hostId);
      set((s) => {
        const nextViews = applyHostUnsupported(s.viewsByHost, hostId, reason);
        return {
          viewsByHost: nextViews,
          ...projectActiveView(s.activeHostId, nextViews),
        };
      });
      return;
    }

    const seq = nextHostRequestSeq(listRequestSeqByHost, hostId);
    set((s) => {
      const nextViews = setHostViewLoading(s.viewsByHost, hostId, remotePath);
      return {
        viewsByHost: nextViews,
        ...projectActiveView(s.activeHostId, nextViews),
      };
    });

    try {
      const res = await api.sftp.list(hostId, remotePath);
      if (!isLatestHostRequestSeq(listRequestSeqByHost, hostId, seq)) return;

      set((s) => {
        const nextViews = applyHostListSuccess(s.viewsByHost, hostId, res);
        return {
          viewsByHost: nextViews,
          ...projectActiveView(s.activeHostId, nextViews),
        };
      });
    } catch (err) {
      if (!isLatestHostRequestSeq(listRequestSeqByHost, hostId, seq)) return;
      const message = err instanceof Error ? err.message : "讀取遠端目錄失敗";
      set((s) => {
        const nextViews = applyHostListError(s.viewsByHost, hostId, message);
        return {
          viewsByHost: nextViews,
          ...projectActiveView(s.activeHostId, nextViews),
        };
      });
    }
  },

  refresh: async (targetHostId) => {
    const s = get();
    const hostId = targetHostId ?? s.activeHostId;
    if (!hostId) return;
    const currentPath = s.viewsByHost[hostId]?.currentPath;
    await s.fetchDir(hostId, currentPath || undefined);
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

  enqueueUploadEntries: (hostId, dir, items, surfaceId = "sidebar") => {
    if (!items.length || !dir) return;
    const newTasks: UploadTask[] = items.map((entry) => {
      const id = `up-${crypto.randomUUID().slice(0, 8)}`;
      pendingSources.set(id, entry);
      taskSurfaceIds.set(id, surfaceId);
      const relativeDir = entry.relative_dir || "";
      const displayName = relativeDir ? `${relativeDir}/${entry.name}` : entry.name;
      return {
        id,
        hostId,
        dir,
        relativeDir: relativeDir || undefined,
        fileName: displayName,
        totalBytes: entry.size,
        loadedBytes: 0,
        percent: 0,
        status: "queued",
      };
    });

    set((s) => {
      const { kept, droppedIds } = capUploadHistory([...newTasks, ...s.uploads]);
      for (const id of droppedIds) {
        pendingSources.delete(id);
        taskSurfaceIds.delete(id);
        if (!conflictChainPendingIds.has(id) && !inFlightUploadIds.has(id)) {
          canceledUploadIds.delete(id);
        }
      }
      return { uploads: kept };
    });
    scheduleUploadWorkers();
  },

  cancelUpload: (taskId) => {
    // Only track ids that can still observe the marker. Unknown ids would
    // otherwise leave a permanent entry in canceledUploadIds.
    const taskExists = get().uploads.some((u) => u.id === taskId);
    if (
      taskExists ||
      conflictChainPendingIds.has(taskId) ||
      inFlightUploadIds.has(taskId)
    ) {
      canceledUploadIds.add(taskId);
    }
    const abortFn = activeAborts.get(taskId);
    if (abortFn) {
      abortFn();
      activeAborts.delete(taskId);
    }
    pendingSources.delete(taskId);
    taskSurfaceIds.delete(taskId);

    let promptToDismiss: ConflictPromptState | null = null;
    set((s) => {
      if (s.conflictPrompt?.taskId === taskId) {
        promptToDismiss = s.conflictPrompt;
      }
      return {
        conflictPrompt:
          s.conflictPrompt?.taskId === taskId ? null : s.conflictPrompt,
        uploads: s.uploads.map((u) =>
          u.id === taskId &&
          (u.status === "queued" ||
            u.status === "uploading" ||
            u.status === "conflict")
            ? { ...u, status: "canceled" }
            : u
        ),
      };
    });
    if (promptToDismiss) {
      (promptToDismiss as ConflictPromptState).resolve("skip");
    }
    // The task may still be waiting for its turn in conflictPromptChain. Its
    // worker is awaiting this resolver, so settle it now instead of leaving it
    // blocked behind an earlier prompt.
    const pendingResolve = pendingConflictResolvers.get(taskId);
    if (pendingResolve) {
      pendingResolve("skip");
    }
  },

  retryUpload: (taskId) => {
    const file = pendingSources.get(taskId);
    if (!file) return;
    canceledUploadIds.delete(taskId);
    set((s) => ({
      uploads: s.uploads.map((u) =>
        u.id === taskId
          ? { ...u, status: "queued", loadedBytes: 0, percent: 0, error: undefined }
          : u
      ),
    }));
    scheduleUploadWorkers();
  },

  clearCompletedUploads: () =>
    set((s) => {
      const kept: UploadTask[] = [];
      for (const u of s.uploads) {
        if (
          u.status === "queued" ||
          u.status === "uploading" ||
          u.status === "conflict"
        ) {
          kept.push(u);
        } else {
          pendingSources.delete(u.id);
          taskSurfaceIds.delete(u.id);
          // A canceled task may still be queued in conflictPromptChain. Keep
          // its marker until the chain callback has run, otherwise the callback
          // would no longer know it was canceled and would show a ghost prompt.
          if (!conflictChainPendingIds.has(u.id) && !inFlightUploadIds.has(u.id)) {
            canceledUploadIds.delete(u.id);
          }
        }
      }
      return { uploads: kept };
    }),

  connectDownloadEvents: () =>
    eventHub.subscribe("sftp", (env) => {
      if (env.type === "upload_progress") {
        const progress = env.data as {
          task_id?: string;
          loaded?: number;
          total?: number;
        };
        if (!progress?.task_id) return;
        const loaded = Number(progress.loaded ?? 0);
        const total = Number(progress.total ?? 0);
        set((s) => ({
          uploads: s.uploads.map((u) =>
            u.id === progress.task_id
              ? {
                  ...u,
                  loadedBytes: loaded,
                  totalBytes: total > 0 ? total : u.totalBytes,
                  percent:
                    total > 0 ? Math.min(100, Math.round((loaded / total) * 100)) : 0,
                }
              : u
          ),
        }));
        return;
      }
      if (env.type === "files_dropped") {
        const dropped = env.data as {
          files?: string[];
          host_id?: string;
          path?: string;
          surface_id?: string;
        };
        if (!dropped?.files?.length || !dropped.host_id || !dropped.path) return;
        if (
          dropped.surface_id &&
          !get().mountedSurfaces.has(dropped.surface_id)
        ) {
          return;
        }
        void api.desktop
          .expandUploadPaths(dropped.files)
          .then((entries) => {
            if (entries.length > 0) {
              get().enqueueUploadEntries(
                dropped.host_id!,
                dropped.path!,
                entries,
                dropped.surface_id || "sidebar"
              );
            }
          })
          .catch(() => {});
        return;
      }
      if (env.type === "snapshot") {
        const parsed = env.data as {
          downloads?: DownloadTask[];
          transfers?: RemoteTransferTask[];
        };
        set(() => {
          const next: Partial<SFTPStoreState> = {};
          if (Array.isArray(parsed?.downloads)) {
            next.downloads = parsed.downloads;
          }
          if (Array.isArray(parsed?.transfers)) {
            next.transfers = parsed.transfers;
          }
          return next;
        });
        return;
      }
      if (env.type === "transfer") {
        const parsed = env.data as RemoteTransferEvent;
        if (!parsed?.task?.id) return;
        if (parsed.type === "removed") {
          set((s) => ({
            transfers: s.transfers.filter((t) => t.id !== parsed.task.id),
          }));
          return;
        }
        const prev = get().transfers.find((t) => t.id === parsed.task.id);
        const justFinished =
          parsed.task.status === "done" && prev?.status !== "done";
        set((s) => ({
          transfers: upsertRemoteTransferTask(s.transfers, parsed.task),
          ...(justFinished
            ? {
                lastCompletedTransfer: {
                  hostId: parsed.task.dest_host_id,
                  destDir: parsed.task.dest_dir,
                  at: Date.now(),
                },
              }
            : {}),
        }));
        if (justFinished) {
          const cur = get();
          if (
            shouldRefreshDirOnUploadFinish(
              cur.viewsByHost,
              parsed.task.dest_host_id,
              parsed.task.dest_dir
            )
          ) {
            void cur.fetchDir(parsed.task.dest_host_id, parsed.task.dest_dir);
          }
        }
        return;
      }
      const parsed = env.data as DownloadEvent;
      if (!parsed?.task?.id) return;
      if (parsed.type === "removed") {
        set((s) => ({
          downloads: s.downloads.filter((d) => d.id !== parsed.task.id),
        }));
        return;
      }
      set((s) => ({
        downloads: upsertDownloadTask(s.downloads, parsed.task),
      }));
    }),

  startDownload: async (hostId, remotePath, defaultName, isDir) => {
    const fileName = defaultName || (isDir ? "archive.zip" : "download");
    const picked = await api.sftp.pickSavePath(fileName, isDir);
    if (picked.canceled || !picked.save_token) {
      return { canceled: true, started: false, fileName };
    }
    const task = await api.sftp.startDownload(hostId, remotePath, picked.save_token);
    set((s) => {
      if (s.downloads.some((d) => d.id === task.id)) {
        return s;
      }
      return { downloads: [task, ...s.downloads] };
    });
    return { canceled: false, started: true, fileName: task.file_name };
  },

  cancelDownload: (taskId) => {
    void api.sftp
      .cancelDownload(taskId)
      .then((updated) => {
        if (updated.status === "downloading") {
          return;
        }
        set((s) => ({
          downloads: upsertDownloadTask(s.downloads, updated),
        }));
      })
      .catch(() => {});
  },

  retryDownload: (taskId) => {
    const existing = get().downloads.find((d) => d.id === taskId);
    if (!existing) return;
    const prevCompletedAt = existing.completed_at;
    void api.sftp
      .retryDownload(taskId)
      .then((updated) => {
        set((s) => {
          const cur = s.downloads.find((d) => d.id === taskId);
          // Skip applying a stale service response if an event already delivered progress or a newer terminal state.
          if (
            cur &&
            (cur.status === "downloading" ||
              (cur.completed_at && cur.completed_at !== prevCompletedAt))
          ) {
            return s;
          }
          return {
            downloads: upsertDownloadTask(s.downloads, updated),
          };
        });
      })
      .catch(() => {});
  },

  startBatchDownload: async (hostId, items) => {
    if (!items.length) {
      return { canceled: true, count: 0 };
    }
    const picked = await api.sftp.pickSaveDir(`選擇 ${items.length} 個項目的下載資料夾`);
    if (picked.canceled || !picked.save_dir_token) {
      return { canceled: true, count: 0 };
    }
    const tasks = await api.sftp.startBatchDownload(
      hostId,
      picked.save_dir_token,
      items
    );
    set((s) => {
      let next = s.downloads;
      for (const task of tasks) {
        if (!next.some((d) => d.id === task.id)) {
          next = [task, ...next];
        }
      }
      return { downloads: next };
    });
    return { canceled: false, count: tasks.length, dirName: picked.dir_name };
  },

  startRemoteTransfer: async (req) => {
    const task = await api.sftp.startTransfer(req);
    const target: LastTransferTarget = {
      destHostId: req.dest_host_id,
      destDir: req.dest_dir,
    };
    saveLastTransferTarget(target);
    set((s) => ({
      lastTransferTarget: target,
      transfers: s.transfers.some((t) => t.id === task.id)
        ? s.transfers
        : [task, ...s.transfers],
    }));
    return task;
  },

  cancelRemoteTransfer: (taskId) => {
    void api.sftp
      .cancelTransfer(taskId)
      .then((updated) => {
        set((s) => ({
          transfers: upsertRemoteTransferTask(s.transfers, updated),
        }));
      })
      .catch(() => {});
  },

  retryRemoteTransfer: (taskId) => {
    void api.sftp
      .retryTransfer(taskId)
      .then((updated) => {
        set((s) => ({
          transfers: upsertRemoteTransferTask(s.transfers, updated),
        }));
      })
      .catch(() => {});
  },

  clearCompletedTransfers: () => {
    get().clearCompletedUploads();
    set((s) => ({
      downloads: s.downloads.filter((d) => d.status === "downloading"),
      transfers: s.transfers.filter((t) => isRemoteTransferActive(t.status)),
    }));
    void api.sftp.clearDownloads().catch(() => {});
    void api.sftp.clearTransfers().catch(() => {});
  },

  resolveConflict: (choice) => {
    const prompt = get().conflictPrompt;
    if (!prompt) return;
    set({ conflictPrompt: null });
    prompt.resolve(choice);
  },

  registerSurface: (surfaceId) =>
    set((s) => {
      if (s.mountedSurfaces.has(surfaceId)) return s;
      const next = new Set(s.mountedSurfaces);
      next.add(surfaceId);
      return { mountedSurfaces: next };
    }),

  unregisterSurface: (surfaceId) => {
    let toResolve: ConflictPromptState | null = null;
    set((s) => {
      const { nextMountedSurfaces, nextConflictPrompt, fallbackResolvePrompt } =
        releaseSurfaceFromConflict(s.mountedSurfaces, surfaceId, s.conflictPrompt);
      toResolve = fallbackResolvePrompt;
      return {
        mountedSurfaces: nextMountedSurfaces,
        conflictPrompt: nextConflictPrompt,
      };
    });
    if (toResolve) {
      (toResolve as ConflictPromptState).resolve("skip");
    }
  },

  disconnectHost: async (hostId) => {
    set((s) => {
      const prev = s.viewsByHost[hostId];
      if (!prev) return s;
      const nextViews: SftpViewsByHost = {
        ...s.viewsByHost,
        [hostId]: {
          ...prev,
          unsupported: false,
          unsupportedReason: null,
        },
      };
      return {
        viewsByHost: nextViews,
        ...projectActiveView(s.activeHostId, nextViews),
      };
    });
    try {
      await api.sftp.disconnect(hostId);
    } finally {
      const cur = get();
      if (cur.activeHostId === hostId || cur.viewsByHost[hostId]) {
        await cur.fetchDir(hostId, cur.viewsByHost[hostId]?.currentPath || undefined);
      }
    }
  },

  clearHostState: (hostId) =>
    set((s) => {
      const nextViews = { ...s.viewsByHost };
      delete nextViews[hostId];
      const nextActive = s.activeHostId === hostId ? null : s.activeHostId;
      return {
        activeHostId: nextActive,
        viewsByHost: nextViews,
        ...projectActiveView(nextActive, nextViews),
      };
    }),
}));

function updateTask(taskId: string, patch: Partial<UploadTask>) {
  useSftpStore.setState((s) => ({
    uploads: s.uploads.map((u) => {
      if (u.id !== taskId) return u;
      // Never resurrect a canceled task, even if its cancellation marker has
      // already been cleaned up.
      if (u.status === "canceled" && patch.status !== "canceled") return u;
      if (canceledUploadIds.has(taskId) && patch.status !== "canceled") {
        return { ...u, status: "canceled" };
      }
      return { ...u, ...patch };
    }),
  }));
}

function ensureRemoteDirectory(hostId: string, remoteDir: string): Promise<void> {
  const key = `${hostId}::${remoteDir}`;
  const existing = ensuredRemoteDirs.get(key);
  if (existing) return existing;
  const p = api.sftp
    .mkdir(hostId, remoteDir, true)
    .then(() => undefined)
    .catch((err) => {
      // 409 means the directory already exists.
      if (err instanceof ApiError && err.status === 409) {
        return;
      }
      ensuredRemoteDirs.delete(key);
      throw err;
    });
  ensuredRemoteDirs.set(key, p);
  return p;
}

function claimNextQueuedUpload(): UploadTask | null {
  let claimed: UploadTask | null = null;
  useSftpStore.setState((s) => {
    for (let i = s.uploads.length - 1; i >= 0; i--) {
      if (s.uploads[i].status === "queued") {
        const target = s.uploads[i];
        claimed = target;
        inFlightUploadIds.add(target.id);
        const copy = [...s.uploads];
        copy[i] = {
          ...target,
          status: "uploading",
          loadedBytes: 0,
          percent: 0,
          error: undefined,
        };
        return { uploads: copy };
      }
    }
    return s;
  });
  return claimed;
}

function promptUploadConflictSerialized(
  task: UploadTask,
  batchKey: string
): Promise<ConflictChoice> {
  let resolveOuter!: (choice: ConflictChoice) => void;
  const resultPromise = new Promise<ConflictChoice>((resolve) => {
    resolveOuter = resolve;
  });

  // Register a resolver for the whole lifetime of this chain entry so
  // cancelUpload can settle the worker immediately even while the task is
  // still waiting behind another conflict prompt.
  conflictChainPendingIds.add(task.id);
  pendingConflictResolvers.set(task.id, (choice) => resolveOuter(choice));

  const run = conflictPromptChain.then(async () => {
    try {
      if (canceledUploadIds.has(task.id)) {
        resolveOuter("skip");
        return;
      }
      if (overwriteAllBatchKeys.has(batchKey)) {
        resolveOuter("overwrite_all");
        return;
      }
      updateTask(task.id, { status: "conflict" });
      const curState = useSftpStore.getState();
      const remaining = curState.uploads.filter(
        (u) => u.status === "queued" || u.status === "conflict"
      ).length;
      const requestedSurfaceId = taskSurfaceIds.get(task.id) ?? "sidebar";
      const targetSurfaceId = resolveConflictTargetSurface(
        requestedSurfaceId,
        curState.mountedSurfaces
      );
      const choice: ConflictChoice = targetSurfaceId
        ? await new Promise<ConflictChoice>((resolve) => {
            useSftpStore.setState({
              conflictPrompt: {
                taskId: task.id,
                fileName: task.fileName,
                dir: task.dir,
                remainingCount: Math.max(0, remaining - 1),
                surfaceId: targetSurfaceId,
                resolve,
              },
            });
          })
        : "skip";
      resolveOuter(choice);
    } catch {
      // Never leave the worker awaiting a prompt that can no longer appear.
      resolveOuter("skip");
    } finally {
      conflictChainPendingIds.delete(task.id);
      pendingConflictResolvers.delete(task.id);
      // The worker may already have consumed the cancellation while this
      // chain entry was still queued. Only drop the marker once both sides
      // are done with it.
      if (!inFlightUploadIds.has(task.id)) {
        canceledUploadIds.delete(task.id);
      }
    }
  });

  // Keep the serialization chain usable even if a callback fails.
  conflictPromptChain = run.then(
    () => undefined,
    () => undefined
  );

  return resultPromise;
}

function scheduleUploadWorkers() {
  while (activeUploadWorkers < UPLOAD_CONCURRENCY) {
    const next = claimNextQueuedUpload();
    if (!next) break;
    activeUploadWorkers += 1;
    void runUploadWorker(next);
  }
}

async function runUploadWorker(initialTask: UploadTask) {
  let current: UploadTask | null = initialTask;
  try {
    while (current) {
      const finishedTaskId = current.id;
      try {
        await processSingleUploadTask(current);
      } finally {
        inFlightUploadIds.delete(finishedTaskId);
        if (
          canceledUploadIds.has(finishedTaskId) &&
          !conflictChainPendingIds.has(finishedTaskId)
        ) {
          canceledUploadIds.delete(finishedTaskId);
        }
      }
      current = claimNextQueuedUpload();
    }
  } finally {
    activeUploadWorkers -= 1;
    if (activeUploadWorkers === 0) {
      overwriteAllBatchKeys.clear();
      ensuredRemoteDirs.clear();
      const cur = useSftpStore.getState();
      const targets = Array.from(uploadDirsToRefresh.values());
      uploadDirsToRefresh.clear();
      for (const target of targets) {
        if (shouldRefreshDirOnUploadFinish(cur.viewsByHost, target.hostId, target.dir)) {
          void cur.fetchDir(target.hostId, target.dir);
        }
      }
      // In case a new upload was queued right as the last worker exited.
      if (cur.uploads.some((u) => u.status === "queued")) {
        scheduleUploadWorkers();
      }
    }
  }
}

async function processSingleUploadTask(task: UploadTask) {
  if (canceledUploadIds.has(task.id)) {
    pendingSources.delete(task.id);
    taskSurfaceIds.delete(task.id);
    updateTask(task.id, { status: "canceled" });
    return;
  }

  const source = pendingSources.get(task.id);
  if (!source) {
    taskSurfaceIds.delete(task.id);
    if (canceledUploadIds.has(task.id)) {
      updateTask(task.id, { status: "canceled" });
    } else {
      updateTask(task.id, { status: "error", error: "找不到本地檔案參考" });
    }
    return;
  }

  const targetDir = joinPosixSubdir(task.dir, task.relativeDir);
  const batchKey = `${task.hostId}::${task.dir}`;

  if (task.relativeDir) {
    try {
      await ensureRemoteDirectory(task.hostId, targetDir);
    } catch (err) {
      if (canceledUploadIds.has(task.id)) {
        updateTask(task.id, { status: "canceled" });
        return;
      }
      updateTask(task.id, {
        status: "error",
        error: err instanceof Error ? `建立子目錄失敗：${err.message}` : "建立子目錄失敗",
      });
      return;
    }
    if (canceledUploadIds.has(task.id)) {
      pendingSources.delete(task.id);
      taskSurfaceIds.delete(task.id);
      updateTask(task.id, { status: "canceled" });
      return;
    }
  }

  let useOverwrite = overwriteAllBatchKeys.has(batchKey);
  let finished = false;

  while (!finished) {
    if (canceledUploadIds.has(task.id)) {
      pendingSources.delete(task.id);
      taskSurfaceIds.delete(task.id);
      updateTask(task.id, { status: "canceled" });
      return;
    }

    updateTask(task.id, {
      status: "uploading",
      loadedBytes: 0,
      percent: 0,
      error: undefined,
    });

    const req = api.sftp.uploadLocalFile(
      task.id,
      task.hostId,
      targetDir,
      source.path,
      useOverwrite
    );

    activeAborts.set(task.id, req.abort);
    if (canceledUploadIds.has(task.id)) {
      req.abort();
    }
    try {
      await req.promise;
      activeAborts.delete(task.id);
      pendingSources.delete(task.id);
      taskSurfaceIds.delete(task.id);
      if (canceledUploadIds.has(task.id)) {
        updateTask(task.id, { status: "canceled" });
        finished = true;
        continue;
      }
      updateTask(task.id, {
        status: "done",
        loadedBytes: source.size,
        totalBytes: source.size,
        percent: 100,
      });
      uploadDirsToRefresh.set(`${task.hostId}::${task.dir}`, {
        hostId: task.hostId,
        dir: task.dir,
      });
      finished = true;
    } catch (err) {
      activeAborts.delete(task.id);

      if (err instanceof UploadAbortedError || canceledUploadIds.has(task.id)) {
        pendingSources.delete(task.id);
        taskSurfaceIds.delete(task.id);
        updateTask(task.id, { status: "canceled" });
        finished = true;
        continue;
      }

      if (err instanceof ApiError && err.status === 409 && !useOverwrite) {
        const choice = await promptUploadConflictSerialized(task, batchKey);
        if (canceledUploadIds.has(task.id)) {
          pendingSources.delete(task.id);
          taskSurfaceIds.delete(task.id);
          updateTask(task.id, { status: "canceled" });
          finished = true;
          continue;
        }

        if (choice === "overwrite_all") {
          overwriteAllBatchKeys.add(batchKey);
          useOverwrite = true;
          continue;
        }
        if (choice === "overwrite") {
          useOverwrite = true;
          continue;
        }

        pendingSources.delete(task.id);
        taskSurfaceIds.delete(task.id);
        updateTask(task.id, { status: "skipped" });
        finished = true;
        continue;
      }

      updateTask(task.id, {
        status: "error",
        error: err instanceof Error ? err.message : "上傳失敗",
      });
      finished = true;
    }
  }
}
