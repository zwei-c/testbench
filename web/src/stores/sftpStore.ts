import { create } from "zustand";
import { ApiError, UploadAbortedError, api } from "../api/client";
import { eventHub } from "../api/eventHub";
import type { DownloadEvent, DownloadTask, SFTPEntry, UploadTask } from "../api/types";
import { isDesktop } from "../runtime/desktop";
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

export type SidebarMode = "hosts" | "sftp";
export type SFTPSortBy = "name" | "size" | "mod_time";
export type ConflictChoice = "overwrite" | "overwrite_all" | "skip";
export type { SftpHostView, SftpViewsByHost };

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

  enqueueUploads: (hostId: string, dir: string, files: File[], surfaceId?: string) => void;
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
  cancelDownload: (taskId: string) => void;
  retryDownload: (taskId: string) => void;
  clearCompletedTransfers: () => void;
  resolveConflict: (choice: ConflictChoice) => void;
  registerSurface: (surfaceId: string) => void;
  unregisterSurface: (surfaceId: string) => void;
  disconnectHost: (hostId: string) => Promise<void>;
  clearHostState: (hostId: string) => void;
}

const listRequestSeqByHost = new Map<string, number>();
let queueRunning = false;
const pendingFiles = new Map<string, File>();
const taskSurfaceIds = new Map<string, string>();
const activeAborts = new Map<string, () => void>();
const browserDownloadAborts = new Map<string, AbortController>();

function upsertDownloadTask(list: DownloadTask[], next: DownloadTask): DownloadTask[] {
  const idx = list.findIndex((d) => d.id === next.id);
  if (idx === -1) return [next, ...list];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

function saveBlobInBrowser(blob: Blob, fileName: string, ownerDoc: Document = document) {
  const url = URL.createObjectURL(blob);
  const a = ownerDoc.createElement("a");
  a.href = url;
  a.download = fileName;
  a.style.display = "none";
  ownerDoc.body.appendChild(a);
  a.click();
  ownerDoc.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 10000);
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
    if (!hostId) return;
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

  enqueueUploads: (hostId, dir, files, surfaceId = "sidebar") => {
    if (!files.length || !dir) return;
    const newTasks: UploadTask[] = files.map((file) => {
      const id = `up-${crypto.randomUUID().slice(0, 8)}`;
      pendingFiles.set(id, file);
      taskSurfaceIds.set(id, surfaceId);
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
        taskSurfaceIds.delete(id);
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
    taskSurfaceIds.delete(taskId);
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
        if (
          u.status === "queued" ||
          u.status === "uploading" ||
          u.status === "conflict"
        ) {
          kept.push(u);
        } else {
          pendingFiles.delete(u.id);
          taskSurfaceIds.delete(u.id);
        }
      }
      return { uploads: kept };
    }),

  connectDownloadEvents: () =>
    eventHub.subscribe("sftp", (env) => {
      if (env.type === "snapshot") {
        const parsed = env.data as { downloads?: DownloadTask[] };
        if (Array.isArray(parsed?.downloads)) {
          const remoteDownloads = parsed.downloads;
          set((s) => {
            const localWeb = s.downloads.filter((d) => d.id.startsWith("dl-web-"));
            return { downloads: [...localWeb, ...remoteDownloads] };
          });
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

  startDownload: async (hostId, remotePath, defaultName, isDir, ownerDoc = document) => {
    const fileName = defaultName || (isDir ? "archive.zip" : "download");
    if (isDesktop()) {
      try {
        const picked = await api.sftp.pickSavePath(fileName, isDir);
        if (picked.canceled || !picked.save_token) {
          return { canceled: true, started: false, fileName };
        }
        const task = await api.sftp.startDownload(hostId, remotePath, picked.save_token);
        set((s) => {
          // Do not clobber newer WS events (e.g. fast completion or progress) that arrived before the HTTP 202 response.
          if (s.downloads.some((d) => d.id === task.id)) {
            return s;
          }
          return {
            downloads: [task, ...s.downloads],
          };
        });
        return { canceled: false, started: true, fileName: task.file_name };
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 501)) {
          throw err;
        }
      }
    }

    // Browser dev mode / non-Wails fallback with streamed progress tracking.
    const id = `dl-web-${crypto.randomUUID().slice(0, 8)}`;
    const controller = new AbortController();
    browserDownloadAborts.set(id, controller);
    const initialTask: DownloadTask = {
      id,
      host_id: hostId,
      remote_path: remotePath,
      file_name: fileName,
      is_dir: isDir,
      total_bytes: -1,
      transferred_bytes: 0,
      speed_bps: 0,
      status: "downloading",
      created_at: new Date().toISOString(),
    };
    set((s) => ({ downloads: upsertDownloadTask(s.downloads, initialTask) }));

    void (async () => {
      try {
        const url = isDir
          ? api.sftp.downloadZipUrl(hostId, remotePath)
          : api.sftp.downloadUrl(hostId, remotePath);
        const resp = await fetch(url, { signal: controller.signal });
        if (!resp.ok) {
          throw new ApiError(resp.status, `HTTP ${resp.status}`);
        }
        const lenHeader = resp.headers.get("Content-Length");
        const totalBytes = lenHeader ? Number(lenHeader) : -1;
        set((s) => ({
          downloads: s.downloads.map((d) =>
            d.id === id ? { ...d, total_bytes: Number.isFinite(totalBytes) ? totalBytes : -1 } : d
          ),
        }));

        if (!resp.body) {
          const blob = await resp.blob();
          saveBlobInBrowser(blob, fileName, ownerDoc);
          set((s) => ({
            downloads: s.downloads.map((d) =>
              d.id === id
                ? {
                    ...d,
                    total_bytes: blob.size,
                    transferred_bytes: blob.size,
                    speed_bps: 0,
                    status: "done",
                    completed_at: new Date().toISOString(),
                  }
                : d
            ),
          }));
          return;
        }

        const reader = resp.body.getReader();
        const chunks: BlobPart[] = [];
        let received = 0;
        let lastTime = Date.now();
        let lastBytes = 0;

        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          if (value && value.byteLength > 0) {
            chunks.push(value);
            received += value.byteLength;
            const now = Date.now();
            const dt = (now - lastTime) / 1000;
            if (dt >= 0.1) {
              const speed = (received - lastBytes) / dt;
              lastTime = now;
              lastBytes = received;
              set((s) => ({
                downloads: s.downloads.map((d) =>
                  d.id === id ? { ...d, transferred_bytes: received, speed_bps: speed } : d
                ),
              }));
            }
          }
        }

        const blob = new Blob(chunks);
        saveBlobInBrowser(blob, fileName, ownerDoc);
        set((s) => ({
          downloads: s.downloads.map((d) =>
            d.id === id
              ? {
                  ...d,
                  total_bytes: d.total_bytes > 0 ? d.total_bytes : received,
                  transferred_bytes: received,
                  speed_bps: 0,
                  status: "done",
                  completed_at: new Date().toISOString(),
                }
              : d
          ),
        }));
      } catch (err) {
        if (controller.signal.aborted || (err instanceof DOMException && err.name === "AbortError")) {
          set((s) => ({
            downloads: s.downloads.map((d) =>
              d.id === id ? { ...d, speed_bps: 0, status: "canceled" } : d
            ),
          }));
        } else {
          set((s) => ({
            downloads: s.downloads.map((d) =>
              d.id === id
                ? {
                    ...d,
                    speed_bps: 0,
                    status: "error",
                    error: err instanceof Error ? err.message : "下載失敗",
                  }
                : d
            ),
          }));
        }
      } finally {
        browserDownloadAborts.delete(id);
      }
    })();

    return { canceled: false, started: true, fileName };
  },

  cancelDownload: (taskId) => {
    const aborter = browserDownloadAborts.get(taskId);
    if (aborter) {
      aborter.abort();
      return;
    }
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
    if (taskId.startsWith("dl-web-")) {
      set((s) => ({
        downloads: s.downloads.filter((d) => d.id !== taskId),
      }));
      void get()
        .startDownload(
          existing.host_id,
          existing.remote_path,
          existing.file_name,
          existing.is_dir
        )
        .catch(() => {});
      return;
    }
    const prevCompletedAt = existing.completed_at;
    void api.sftp
      .retryDownload(taskId)
      .then((updated) => {
        set((s) => {
          const cur = s.downloads.find((d) => d.id === taskId);
          // Skip applying the REST 202 snapshot if WS already delivered progress or a newer terminal state.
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

  clearCompletedTransfers: () => {
    get().clearCompletedUploads();
    set((s) => ({
      downloads: s.downloads.filter((d) => d.status === "downloading"),
    }));
    void api.sftp.clearDownloads().catch(() => {});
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
        taskSurfaceIds.delete(next.id);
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
          taskSurfaceIds.delete(next.id);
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
            taskSurfaceIds.delete(next.id);
            updateTask(next.id, { status: "canceled" });
            finished = true;
            continue;
          }

          if (err instanceof ApiError && err.status === 409 && !useOverwrite) {
            updateTask(next.id, { status: "conflict" });
            const curState = useSftpStore.getState();
            const remaining = curState.uploads.filter((u) => u.status === "queued").length;
            const requestedSurfaceId = taskSurfaceIds.get(next.id) ?? "sidebar";
            const targetSurfaceId = resolveConflictTargetSurface(
              requestedSurfaceId,
              curState.mountedSurfaces
            );

            const choice: ConflictChoice = targetSurfaceId
              ? await new Promise<ConflictChoice>((resolve) => {
                  useSftpStore.setState({
                    conflictPrompt: {
                      taskId: next.id,
                      fileName: next.fileName,
                      dir: next.dir,
                      remainingCount: remaining,
                      surfaceId: targetSurfaceId,
                      resolve,
                    },
                  });
                })
              : "skip";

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
            taskSurfaceIds.delete(next.id);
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
      if (shouldRefreshDirOnUploadFinish(cur.viewsByHost, target.hostId, target.dir)) {
        void cur.fetchDir(target.hostId, target.dir);
      }
    }
  }
}
