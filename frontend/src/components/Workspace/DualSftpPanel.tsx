import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import {
  ArrowLeft,
  ArrowLeftRight,
  ArrowRight,
  ArrowUp,
  CheckSquare,
  Download,
  Eye,
  EyeOff,
  File as FileIcon,
  Folder as FolderIcon,
  FolderPlus,
  FolderUp,
  GitBranch,
  Home,
  Link2,
  Loader2,
  Pencil,
  Plug,
  RefreshCw,
  Search,
  Square,
  Trash2,
  Upload,
  X,
  Zap,
} from "lucide-react";
import { api } from "../../api/client";
import type {
  LocalUploadEntry,
  SFTPEntry,
  SSHHost,
  TransferConflict,
  TransferItem,
  TransferMode,
  TransferPlan,
} from "../../api/types";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSftpStore } from "../../stores/sftpStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { useVncStore } from "../../stores/vncStore";
import {
  hostSupportsSftp,
  joinPosixPath,
  parentPosixPath,
} from "../../utils/sftpHelpers";
import {
  TESTBENCH_SFTP_DRAG_MIME,
  computeNextSelection,
  parseSftpDragPayload,
  pruneSelection,
  serializeSftpDragPayload,
  toggleSelectionItem,
} from "../../utils/sftpSelectionHelpers";
import { ConfirmActionModal } from "../Modals/ConfirmActionModal";
import { UploadConflictModal } from "../Modals/UploadConflictModal";
import { NameInputModal } from "../Modals/NameInputModal";
import {
  TransferQueueBar,
  formatTransferBytes,
  getRouteBadgeMeta,
} from "../Sftp/TransferQueueBar";

export interface DualSftpPanelParams {
  panelId: string;
  initialLeftHostId?: string;
  initialRightHostId?: string;
}

interface PaneBrowserState {
  hostId: string;
  connected: boolean;
  currentPath: string;
  homeDir: string;
  entries: SFTPEntry[];
  loading: boolean;
  error: string | null;
  unsupported: boolean;
  unsupportedReason: string | null;
}

const EMPTY_PANE_STATE: PaneBrowserState = {
  hostId: "",
  connected: false,
  currentPath: "",
  homeDir: "",
  entries: [],
  loading: false,
  error: null,
  unsupported: false,
  unsupportedReason: null,
};

const modTimeFormatter = new Intl.DateTimeFormat(undefined, {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});

function formatShortTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return modTimeFormatter.format(d);
}

interface SingleSidePaneProps {
  side: "left" | "right";
  paneId: string;
  state: PaneBrowserState;
  connectedHosts: SSHHost[];
  otherHosts: SSHHost[];
  showHidden: boolean;
  selectedPaths: Set<string>;
  onSelectHost: (hostId: string) => void;
  onNavigate: (remotePath?: string) => void;
  onRefresh: () => void;
  onToggleHidden: () => void;
  onSelectionChange: (next: Set<string>, anchor: string | null) => void;
  anchorPath: string | null;
  onRemoteDrop: (
    sourceHostId: string,
    items: TransferItem[],
    destDir: string
  ) => void;
  onUploadEntries: (
    hostId: string,
    dir: string,
    items: LocalUploadEntry[]
  ) => void;
  onBatchDownload: (hostId: string, entries: SFTPEntry[]) => void;
  onRequestBatchDelete: (hostId: string, entries: SFTPEntry[]) => void;
  onRequestMkdir: (hostId: string, basePath: string) => void;
}

function DualSftpBrowserPane({
  side,
  paneId,
  state,
  connectedHosts,
  otherHosts,
  showHidden,
  selectedPaths,
  anchorPath,
  onSelectHost,
  onNavigate,
  onRefresh,
  onToggleHidden,
  onSelectionChange,
  onRemoteDrop,
  onUploadEntries,
  onBatchDownload,
  onRequestBatchDelete,
  onRequestMkdir,
}: SingleSidePaneProps) {
  const [filterQuery, setFilterQuery] = useState("");
  const [editingPath, setEditingPath] = useState(false);
  const [pathDraft, setPathDraft] = useState("");
  const [dragOver, setDragOver] = useState<"upload" | "remote" | null>(null);
  const [hoverFolderPath, setHoverFolderPath] = useState<string | null>(null);

  const paneRef = useRef<HTMLDivElement>(null);
  const dragCounterRef = useRef(0);
  const draggingOutRef = useRef(false);

  useEffect(() => {
    setFilterQuery("");
    setEditingPath(false);
  }, [state.hostId, state.currentPath]);

  const visibleEntries = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    const filtered = state.entries.filter((e) => {
      if (!showHidden && e.name.startsWith(".")) return false;
      if (q && !e.name.toLowerCase().includes(q)) return false;
      return true;
    });
    return [...filtered].sort((a, b) => {
      const aDir = a.is_dir || a.link_is_dir;
      const bDir = b.is_dir || b.link_is_dir;
      if (aDir !== bDir) return aDir ? -1 : 1;
      return a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
    });
  }, [state.entries, showHidden, filterQuery]);

  const orderedPaths = useMemo(
    () => visibleEntries.map((e) => e.path),
    [visibleEntries]
  );

  const selectedEntries = useMemo(
    () => visibleEntries.filter((e) => selectedPaths.has(e.path)),
    [visibleEntries, selectedPaths]
  );

  const selectedHost = useMemo(
    () => [...connectedHosts, ...otherHosts].find((h) => h.id === state.hostId),
    [connectedHosts, otherHosts, state.hostId]
  );
  const showConnectPrompt =
    Boolean(state.hostId) &&
    !state.connected &&
    !state.loading &&
    !state.error &&
    !state.unsupported;

  const breadcrumbs = useMemo(() => {
    if (!state.currentPath || state.currentPath === "/") {
      return [{ label: "/", path: "/" }];
    }
    const parts = state.currentPath.split("/").filter(Boolean);
    const items = [{ label: "/", path: "/" }];
    let acc = "";
    for (const part of parts) {
      acc += `/${part}`;
      items.push({ label: part, path: acc });
    }
    return items;
  }, [state.currentPath]);

  function toTransferItems(list: SFTPEntry[]): TransferItem[] {
    return list.map((e) => ({
      path: e.path,
      name: e.name,
      is_dir: e.is_dir || e.link_is_dir,
      size: e.size,
    }));
  }

  function handleEntryDragStart(e: React.DragEvent, entry: SFTPEntry) {
    if (!state.hostId) return;
    draggingOutRef.current = true;
    const dragEntries =
      selectedPaths.has(entry.path) && selectedEntries.length > 0
        ? selectedEntries
        : [entry];
    e.dataTransfer.effectAllowed = "copy";
    e.dataTransfer.setData(
      TESTBENCH_SFTP_DRAG_MIME,
      serializeSftpDragPayload({
        sourceHostId: state.hostId,
        sourcePaneId: paneId,
        items: toTransferItems(dragEntries),
      })
    );
  }

  function isRemoteDrag(e: React.DragEvent): boolean {
    return (
      !draggingOutRef.current &&
      Array.from(e.dataTransfer.types).includes(TESTBENCH_SFTP_DRAG_MIME)
    );
  }

  function isFileDrag(e: React.DragEvent): boolean {
    return (
      !draggingOutRef.current &&
      Array.from(e.dataTransfer.types).includes("Files")
    );
  }

  function handleDragEnter(e: React.DragEvent) {
    if (!state.hostId || !state.currentPath) return;
    const remote = isRemoteDrag(e);
    const local = !remote && isFileDrag(e);
    if (!remote && !local) return;
    if (remote) {
      e.preventDefault();
      e.stopPropagation();
    }
    dragCounterRef.current += 1;
    setDragOver(remote ? "remote" : "upload");
  }

  function handleDragOver(e: React.DragEvent) {
    if (!state.hostId || !state.currentPath) return;
    const remote = isRemoteDrag(e);
    if (!remote && !isFileDrag(e)) return;
    if (remote) {
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = "copy";
    }
  }

  function handleDragLeave(e: React.DragEvent) {
    const remote = isRemoteDrag(e);
    if (!remote && !isFileDrag(e)) return;
    if (remote) {
      e.preventDefault();
      e.stopPropagation();
    }
    dragCounterRef.current = Math.max(0, dragCounterRef.current - 1);
    if (dragCounterRef.current === 0) {
      setDragOver(null);
      setHoverFolderPath(null);
    }
  }

  async function handlePickUploadFiles() {
    if (!state.hostId || !state.currentPath) return;
    try {
      const entries = await api.desktop.pickUploadFiles();
      if (entries.length > 0) {
        onUploadEntries(state.hostId, state.currentPath, entries);
      }
    } catch {
      // The pane shows upload errors through the shared transfer queue.
    }
  }

  async function handlePickUploadFolder() {
    if (!state.hostId || !state.currentPath) return;
    try {
      const entries = await api.desktop.pickUploadFolder();
      if (entries.length > 0) {
        onUploadEntries(state.hostId, state.currentPath, entries);
      }
    } catch {
      // The pane shows upload errors through the shared transfer queue.
    }
  }

  function handleDrop(e: React.DragEvent, overrideDir?: string) {
    if (!state.hostId || !state.currentPath) return;
    const remote = isRemoteDrag(e);
    const local = !remote && isFileDrag(e);
    if (!remote && !local) return;
    dragCounterRef.current = 0;
    setDragOver(null);
    setHoverFolderPath(null);
    if (local) {
      // Let the Wails runtime resolve native paths and emit sftp/files_dropped.
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    const targetDir = overrideDir || state.currentPath;

    if (remote) {
      const payload = parseSftpDragPayload(
        e.dataTransfer.getData(TESTBENCH_SFTP_DRAG_MIME)
      );
      if (payload && payload.sourcePaneId !== paneId) {
        onRemoteDrop(payload.sourceHostId, payload.items, targetDir);
      }
      return;
    }

    // Native Windows file drops arrive through the sftp/files_dropped event.
  }

  function handlePaneKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    const target = e.target as HTMLElement | null;
    const inInput =
      target instanceof HTMLInputElement ||
      target instanceof HTMLTextAreaElement ||
      target instanceof HTMLSelectElement;
    if (inInput) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "a") {
      if (orderedPaths.length > 0) {
        e.preventDefault();
        onSelectionChange(new Set(orderedPaths), orderedPaths[0]);
      }
    } else if (e.key === "Escape" && selectedPaths.size > 0) {
      e.preventDefault();
      onSelectionChange(new Set(), null);
    }
  }

  const sideLabel = side === "left" ? "左側主機" : "右側主機";

  return (
    <div
      ref={paneRef}
      tabIndex={-1}
      onKeyDown={handlePaneKeyDown}
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={(e) => handleDrop(e)}
      data-file-drop-target=""
      data-sftp-drop-host={state.hostId}
      data-sftp-drop-path={state.currentPath}
      data-sftp-drop-surface={paneId}
      className="relative flex min-h-0 min-w-0 flex-1 flex-col bg-[var(--bg-surface)] outline-none"
    >
      {/* Host + Path + Toolbar */}
      <div className="space-y-1.5 border-b border-[var(--border-subtle)] p-2">
        <div className="flex items-center gap-1.5">
          <span className="shrink-0 rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--text-muted)]">
            {side === "left" ? "A" : "B"}
          </span>
          <select
            aria-label={`選擇${sideLabel}`}
            value={state.hostId}
            onChange={(e) => {
              if (e.target.value) onSelectHost(e.target.value);
            }}
            className="min-w-0 flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
          >
            <option value="" disabled>
              選擇{sideLabel}…
            </option>
            {connectedHosts.length > 0 && (
              <optgroup label="已連線主機">
                {connectedHosts.map((h) => (
                  <option key={h.id} value={h.id}>
                    ● {h.name} ({h.address})
                  </option>
                ))}
              </optgroup>
            )}
            {otherHosts.length > 0 && (
              <optgroup label="其他主機">
                {otherHosts.map((h) => (
                  <option key={h.id} value={h.id}>
                    {h.name} ({h.address})
                  </option>
                ))}
              </optgroup>
            )}
          </select>
        </div>

        {/* Path Bar */}
        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={!state.hostId || !state.connected}
            onClick={() => onNavigate(state.homeDir || undefined)}
            title="回到家目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <Home className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            disabled={
              !state.hostId ||
              !state.connected ||
              !state.currentPath ||
              state.currentPath === "/"
            }
            onClick={() => onNavigate(parentPosixPath(state.currentPath))}
            title="上一層目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <ArrowUp className="h-3.5 w-3.5" />
          </button>

          {editingPath ? (
            <form
              className="min-w-0 flex-1"
              onSubmit={(e) => {
                e.preventDefault();
                setEditingPath(false);
                if (pathDraft.trim()) onNavigate(pathDraft.trim());
              }}
            >
              <input
                type="text"
                autoFocus
                spellCheck={false}
                value={pathDraft}
                onChange={(e) => setPathDraft(e.target.value)}
                onBlur={() => setEditingPath(false)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") setEditingPath(false);
                }}
                className="font-mono-tech w-full rounded border border-[var(--accent)] bg-[var(--bg-canvas)] px-2 py-0.5 text-xs text-[var(--text-primary)] focus-visible:outline-none"
              />
            </form>
          ) : (
            <div className="flex min-w-0 flex-1 items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5">
              <div
                onClick={() => {
                  if (!state.hostId || !state.connected) return;
                  setPathDraft(state.currentPath || "/");
                  setEditingPath(true);
                }}
                className="font-mono-tech flex min-w-0 flex-1 cursor-text items-center overflow-x-auto text-xs text-[var(--text-secondary)]"
              >
                {!state.hostId ? (
                  <span className="text-[var(--text-muted)]">尚未選擇主機</span>
                ) : !state.connected ? (
                  <span className="text-[var(--text-muted)]">尚未連線</span>
                ) : (
                  breadcrumbs.map((bc, idx) => (
                    <span key={bc.path} className="flex shrink-0 items-center">
                      {idx > 1 && <span className="mx-0.5 text-[var(--text-muted)]">/</span>}
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          onNavigate(bc.path);
                        }}
                        className="rounded px-0.5 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        {bc.label}
                      </button>
                    </span>
                  ))
                )}
              </div>
              {state.hostId && state.connected && (
                <button
                  type="button"
                  onClick={() => {
                    setPathDraft(state.currentPath || "/");
                    setEditingPath(true);
                  }}
                  title="編輯路徑"
                  className="shrink-0 rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                >
                  <Pencil className="h-3 w-3" />
                </button>
              )}
            </div>
          )}
        </div>

        {/* Filter & Actions */}
        <div className="flex items-center gap-1">
          <div className="relative flex min-w-0 flex-1 items-center">
            <Search className="pointer-events-none absolute left-2 h-3 w-3 text-[var(--text-muted)]" />
            <input
              type="text"
              value={filterQuery}
              onChange={(e) => setFilterQuery(e.target.value)}
              placeholder="過濾檔案…"
              disabled={!state.hostId || !state.connected}
              className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] py-0.5 pr-5 pl-6 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:outline-none disabled:opacity-40"
            />
            {filterQuery && (
              <button
                type="button"
                onClick={() => setFilterQuery("")}
                className="absolute right-1 rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>

          {!state.connected && (
            <button
              type="button"
              disabled={!state.hostId || state.loading}
              onClick={onRefresh}
              title="連線並載入目錄"
              className="flex items-center gap-1 rounded border border-[var(--accent)]/50 bg-[var(--accent)]/10 px-1.5 py-1 text-[11px] font-medium text-[var(--accent)] hover:bg-[var(--accent)]/20 disabled:opacity-40"
            >
              <Plug className="h-3 w-3" />
              連線
            </button>
          )}
          <button
            type="button"
            disabled={!state.hostId || state.loading}
            onClick={onRefresh}
            title={state.connected ? "重新整理" : "連線並載入目錄"}
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${state.loading ? "animate-spin" : ""}`} />
          </button>
          <button
            type="button"
            onClick={onToggleHidden}
            title={showHidden ? "隱藏 .dotfiles" : "顯示 .dotfiles"}
            className={`rounded border p-1 ${
              showHidden
                ? "border-[var(--accent)] bg-[var(--accent)]/15 text-[var(--accent)]"
                : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
            }`}
          >
            {showHidden ? <Eye className="h-3.5 w-3.5" /> : <EyeOff className="h-3.5 w-3.5" />}
          </button>
          <button
            type="button"
            disabled={!state.hostId || !state.connected || !state.currentPath}
            onClick={() => void handlePickUploadFiles()}
            title="上傳檔案至此目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <Upload className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            disabled={!state.hostId || !state.connected || !state.currentPath}
            onClick={() => void handlePickUploadFolder()}
            title="上傳資料夾至此目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <FolderUp className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            disabled={!state.hostId || !state.connected || !state.currentPath}
            onClick={() => state.hostId && state.currentPath && onRequestMkdir(state.hostId, state.currentPath)}
            title="新建資料夾"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <FolderPlus className="h-3.5 w-3.5" />
          </button>
        </div>

      </div>

      {/* Mini Selection Bar */}
      {state.hostId && selectedEntries.length > 0 && (
        <div className="flex items-center justify-between gap-1.5 border-b border-[var(--accent)]/30 bg-[var(--accent)]/10 px-2.5 py-1 text-[11px]">
          <span className="font-medium text-[var(--accent)]">
            已選 {selectedEntries.length} 項
          </span>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => onBatchDownload(state.hostId, selectedEntries)}
              title="下載已選項目到本機"
              className="inline-flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Download className="h-3 w-3" />
              下載
            </button>
            <button
              type="button"
              onClick={() => onRequestBatchDelete(state.hostId, selectedEntries)}
              title="刪除已選項目"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-1 text-[var(--status-error)] hover:bg-[var(--status-error)]/20"
            >
              <Trash2 className="h-3 w-3" />
            </button>
            <button
              type="button"
              onClick={() => onSelectionChange(new Set(), null)}
              title="取消選取"
              className="rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
            >
              <X className="h-3 w-3" />
            </button>
          </div>
        </div>
      )}

      {/* Entries List */}
      <div className="min-h-0 flex-1 overflow-y-auto px-1.5 py-1">
        {!state.hostId ? (
          <div className="p-6 text-center text-xs text-[var(--text-muted)]">
            請在上方選擇{sideLabel}以瀏覽遠端檔案
          </div>
        ) : state.unsupported ? (
          <div className="m-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3 text-xs text-[var(--text-muted)]">
            {state.unsupportedReason || "此主機未啟用 SFTP"}
          </div>
        ) : state.error ? (
          <div className="m-2 space-y-2 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-3 text-xs text-[var(--status-error)]">
            <div>{state.error}</div>
            <button
              type="button"
              onClick={onRefresh}
              className="rounded border border-[var(--status-error)]/50 px-2 py-0.5 text-[11px]"
            >
              重試
            </button>
          </div>
        ) : showConnectPrompt ? (
          <div className="flex flex-col items-center gap-2 p-6 text-center text-xs text-[var(--text-muted)]">
            <div>
              已選擇{" "}
              <span className="text-[var(--text-secondary)]">
                {selectedHost?.name || "主機"}
              </span>
              ，尚未連線
            </div>
            <button
              type="button"
              onClick={onRefresh}
              className="flex items-center gap-1 rounded border border-[var(--accent)]/50 bg-[var(--accent)]/10 px-2.5 py-1 text-[11px] font-medium text-[var(--accent)] hover:bg-[var(--accent)]/20"
            >
              <Plug className="h-3 w-3" />
              連線並載入目錄
            </button>
          </div>
        ) : state.loading && state.entries.length === 0 ? (
          <div className="flex items-center justify-center gap-1.5 p-6 text-xs text-[var(--text-muted)]">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            載入目錄中…
          </div>
        ) : visibleEntries.length === 0 ? (
          <div className="p-6 text-center text-xs text-[var(--text-muted)]">
            {filterQuery ? `找不到符合「${filterQuery}」的項目` : "此目錄目前沒有檔案"}
          </div>
        ) : (
          <div>
            <div className="grid grid-cols-[minmax(0,1fr)_66px_84px] items-center gap-2 border-b border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-muted)]">
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => {
                    if (selectedEntries.length === visibleEntries.length) {
                      onSelectionChange(new Set(), null);
                    } else {
                      onSelectionChange(new Set(orderedPaths), orderedPaths[0] ?? null);
                    }
                  }}
                  title="全選 / 取消全選"
                  className="rounded p-0.5 hover:text-[var(--text-primary)]"
                >
                  {selectedEntries.length > 0 &&
                  selectedEntries.length === visibleEntries.length ? (
                    <CheckSquare className="h-3 w-3 text-[var(--accent)]" />
                  ) : (
                    <Square className="h-3 w-3" />
                  )}
                </button>
                <span>名稱</span>
              </div>
              <span className="text-right">大小</span>
              <span className="text-right">修改時間</span>
            </div>

            {visibleEntries.map((entry) => {
              const isDirLike = entry.is_dir || entry.link_is_dir;
              const isSelected = selectedPaths.has(entry.path);
              const isFolderDropTarget = isDirLike && hoverFolderPath === entry.path;

              return (
                <div
                  key={entry.path}
                  tabIndex={0}
                  draggable
                  onClick={(e) => {
                    const res = computeNextSelection(
                      orderedPaths,
                      selectedPaths,
                      anchorPath,
                      entry.path,
                      { ctrlOrMeta: e.ctrlKey || e.metaKey, shift: e.shiftKey }
                    );
                    onSelectionChange(res.selected, res.anchor);
                  }}
                  onDoubleClick={() => {
                    if (isDirLike) {
                      onNavigate(entry.path);
                    }
                  }}
                  onDragStart={(e) => handleEntryDragStart(e, entry)}
                  onDragEnd={() => {
                    draggingOutRef.current = false;
                  }}
                  data-file-drop-target={isDirLike ? "" : undefined}
                  data-sftp-drop-host={isDirLike ? state.hostId : undefined}
                  data-sftp-drop-path={isDirLike ? entry.path : undefined}
                  data-sftp-drop-surface={isDirLike ? paneId : undefined}
                  onDragOver={(e) => {
                    if (!isDirLike) return;
                    const remote = isRemoteDrag(e);
                    if (!remote && !isFileDrag(e)) return;
                    if (remote) {
                      e.preventDefault();
                      e.stopPropagation();
                    }
                    setHoverFolderPath(entry.path);
                  }}
                  onDragLeave={() => {
                    if (hoverFolderPath === entry.path) {
                      setHoverFolderPath(null);
                    }
                  }}
                  onDrop={(e) => {
                    if (isDirLike && (isRemoteDrag(e) || isFileDrag(e))) {
                      handleDrop(e, entry.path);
                    }
                  }}
                  title={entry.is_symlink ? `${entry.path} -> ${entry.link_target}` : entry.path}
                  className={`group grid cursor-pointer grid-cols-[minmax(0,1fr)_66px_84px] items-center gap-2 rounded px-2 py-1 text-xs select-none ${
                    isFolderDropTarget
                      ? "bg-[var(--status-active)]/20 ring-1 ring-[var(--status-active)]"
                      : isSelected
                        ? "bg-[var(--accent)]/15 ring-1 ring-inset ring-[var(--accent)]/40"
                        : "hover:bg-[var(--bg-hover)]"
                  }`}
                >
                  <div className="flex min-w-0 items-center gap-1.5">
                    <button
                      type="button"
                      tabIndex={-1}
                      onClick={(e) => {
                        e.stopPropagation();
                        const toggled = toggleSelectionItem(selectedPaths, entry.path);
                        onSelectionChange(toggled.selected, toggled.anchor);
                      }}
                      className={`shrink-0 rounded p-0.5 transition-opacity ${
                        isSelected
                          ? "text-[var(--accent)] opacity-100"
                          : selectedPaths.size > 0
                            ? "text-[var(--text-muted)] opacity-75 hover:opacity-100"
                            : "text-[var(--text-muted)] opacity-0 group-hover:opacity-75 hover:opacity-100"
                      }`}
                    >
                      {isSelected ? (
                        <CheckSquare className="h-3.5 w-3.5" />
                      ) : (
                        <Square className="h-3.5 w-3.5" />
                      )}
                    </button>
                    {entry.is_symlink ? (
                      <Link2 className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" />
                    ) : entry.is_dir ? (
                      <FolderIcon className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                    ) : (
                      <FileIcon className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
                    )}
                    <span className="truncate text-[var(--text-primary)]">{entry.name}</span>
                  </div>
                  <span className="font-mono-tech text-right text-[11px] tabular-nums text-[var(--text-muted)]">
                    {isDirLike ? "—" : formatTransferBytes(entry.size)}
                  </span>
                  <span className="font-mono-tech text-right text-[11px] tabular-nums text-[var(--text-muted)]">
                    {formatShortTime(entry.mod_time)}
                  </span>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Drag Overlay */}
      {dragOver && state.hostId && state.currentPath && !hoverFolderPath && (
        <div className="pointer-events-none absolute inset-2 z-20 flex flex-col items-center justify-center rounded-md border-2 border-dashed border-[var(--accent)] bg-[var(--bg-canvas)]/90 p-4 text-center backdrop-blur-xs">
          {dragOver === "remote" ? (
            <ArrowLeftRight className="mb-1.5 h-6 w-6 text-[var(--accent)]" />
          ) : (
            <Upload className="mb-1.5 h-6 w-6 text-[var(--accent)]" />
          )}
          <div className="text-xs font-medium text-[var(--text-primary)]">
            {dragOver === "remote"
              ? "放開以直接傳送至此遠端目錄"
              : "放開以上傳本地檔案 / 資料夾至"}
          </div>
          <div className="font-mono-tech mt-1 max-w-full truncate text-[11px] text-[var(--accent)]">
            {state.currentPath}
          </div>
        </div>
      )}
    </div>
  );
}

export function DualSftpPanel({ params }: IDockviewPanelProps<DualSftpPanelParams>) {
  const hosts = useInventoryStore((s) => s.hosts);
  const termPanels = useTerminalStore((s) => s.panels);
  const vncPanels = useVncStore((s) => s.panels);
  const embedPanels = useRdpStore((s) => s.embedPanels);
  const lastTransferTarget = useSftpStore((s) => s.lastTransferTarget);
  const lastCompletedTransfer = useSftpStore((s) => s.lastCompletedTransfer);
  const startRemoteTransfer = useSftpStore((s) => s.startRemoteTransfer);
  const enqueueUploadEntries = useSftpStore((s) => s.enqueueUploadEntries);
  const startBatchDownload = useSftpStore((s) => s.startBatchDownload);
  const conflictPrompt = useSftpStore((s) => s.conflictPrompt);
  const resolveConflict = useSftpStore((s) => s.resolveConflict);
  const leftSurface = `${params.panelId}-left`;
  const rightSurface = `${params.panelId}-right`;
  const dualConflict =
    conflictPrompt?.surfaceId === leftSurface ||
    conflictPrompt?.surfaceId === rightSurface
      ? conflictPrompt
      : null;

  useEffect(() => {
    const store = useSftpStore.getState();
    store.registerSurface(leftSurface);
    store.registerSurface(rightSurface);
    return () => {
      store.unregisterSurface(leftSurface);
      store.unregisterSurface(rightSurface);
    };
  }, [leftSurface, rightSurface]);

  const { sftpHosts, connectedHosts, otherHosts } = useMemo(() => {
    const openIds = new Set<string>();
    for (const p of Object.values(termPanels)) {
      if (p.status === "active" || p.status === "connecting" || p.status === "detached") {
        openIds.add(p.hostId);
      }
    }
    for (const p of Object.values(vncPanels)) {
      if (p.state === "active" || p.state === "connecting") {
        openIds.add(p.hostId);
      }
    }
    for (const p of Object.values(embedPanels)) {
      if (p.state === "active" || p.state === "connected" || p.state === "connecting") {
        openIds.add(p.host_id);
      }
    }
    const all: SSHHost[] = [];
    const conn: SSHHost[] = [];
    const rest: SSHHost[] = [];
    for (const h of hosts) {
      if (!hostSupportsSftp(h)) continue;
      all.push(h);
      if (openIds.has(h.id)) conn.push(h);
      else rest.push(h);
    }
    return { sftpHosts: all, connectedHosts: conn, otherHosts: rest };
  }, [hosts, termPanels, vncPanels, embedPanels]);

  const [left, setLeft] = useState<PaneBrowserState>(EMPTY_PANE_STATE);
  const [right, setRight] = useState<PaneBrowserState>(EMPTY_PANE_STATE);
  const [showHidden, setShowHidden] = useState(false);

  const [leftSel, setLeftSel] = useState<Set<string>>(() => new Set());
  const [leftAnchor, setLeftAnchor] = useState<string | null>(null);
  const [rightSel, setRightSel] = useState<Set<string>>(() => new Set());
  const [rightAnchor, setRightAnchor] = useState<string | null>(null);

  const [mode, setMode] = useState<TransferMode>("auto");
  const [relayHostId, setRelayHostId] = useState("");
  const [conflict, setConflict] = useState<TransferConflict>("overwrite");
  const [compress, setCompress] = useState(false);
  const [plan, setPlan] = useState<TransferPlan | null>(null);
  const [planError, setPlanError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: "info" | "error"; text: string } | null>(
    null
  );

  const [mkdirModal, setMkdirModal] = useState<{
    side: "left" | "right";
    hostId: string;
    basePath: string;
  } | null>(null);
  const [deleteModal, setDeleteModal] = useState<{
    side: "left" | "right";
    hostId: string;
    entries: SFTPEntry[];
  } | null>(null);

  const leftSeqRef = useRef(0);
  const rightSeqRef = useRef(0);
  const initializedRef = useRef(false);

  const fetchSideDir = useCallback(
    async (side: "left" | "right", hostId: string, remotePath?: string) => {
      if (!hostId) return;
      const seqRef = side === "left" ? leftSeqRef : rightSeqRef;
      const setState = side === "left" ? setLeft : setRight;
      const seq = ++seqRef.current;

      setState((prev) => ({
        ...prev,
        hostId,
        connected: prev.hostId === hostId ? prev.connected : false,
        loading: true,
        error: null,
        unsupported: false,
        unsupportedReason: null,
        ...(prev.hostId !== hostId ? { currentPath: "", homeDir: "", entries: [] } : {}),
      }));

      try {
        const res = await api.sftp.list(hostId, remotePath);
        if (seq !== seqRef.current) return;
        if (!res.supported) {
          setState((prev) => ({
            ...prev,
            hostId,
            connected: false,
            loading: false,
            entries: [],
            unsupported: true,
            unsupportedReason: res.unsupported_reason || "此主機不支援 SFTP",
          }));
          return;
        }
        setState({
          hostId,
          connected: true,
          currentPath: res.path,
          homeDir: res.home_dir || res.path,
          entries: res.entries ?? [],
          loading: false,
          error: null,
          unsupported: false,
          unsupportedReason: null,
        });
        const validPaths = (res.entries ?? []).map((e) => e.path);
        if (side === "left") {
          setLeftSel((prev) => pruneSelection(prev, validPaths));
        } else {
          setRightSel((prev) => pruneSelection(prev, validPaths));
        }
      } catch (err) {
        if (seq !== seqRef.current) return;
        setState((prev) => ({
          ...prev,
          hostId,
          connected: false,
          loading: false,
          error: err instanceof Error ? err.message : "無法載入目錄",
        }));
      }
    },
    []
  );

  // Initialize default Left & Right hosts on first mount.
  useEffect(() => {
    if (initializedRef.current || sftpHosts.length === 0) return;
    initializedRef.current = true;
    const initLeft =
      params.initialLeftHostId ||
      useSftpStore.getState().activeHostId ||
      connectedHosts[0]?.id ||
      sftpHosts[0]?.id ||
      "";
    const initRight =
      params.initialRightHostId ||
      (lastTransferTarget?.destHostId &&
      lastTransferTarget.destHostId !== initLeft &&
      sftpHosts.some((h) => h.id === lastTransferTarget.destHostId)
        ? lastTransferTarget.destHostId
        : connectedHosts.find((h) => h.id !== initLeft)?.id ||
          sftpHosts.find((h) => h.id !== initLeft)?.id ||
          "");

    // Opening the dual-pane tab must not create SFTP/SSH connections.
    // Preselect hosts only; each pane connects after an explicit user action.
    if (initLeft) {
      setLeft((prev) => ({ ...prev, hostId: initLeft }));
    }
    if (initRight) {
      setRight((prev) => ({ ...prev, hostId: initRight }));
    }
  }, [
    sftpHosts,
    connectedHosts,
    params.initialLeftHostId,
    params.initialRightHostId,
    lastTransferTarget,
    fetchSideDir,
  ]);

  // Auto-refresh either pane when a remote transfer finishes targeting it.
  useEffect(() => {
    if (!lastCompletedTransfer) return;
    const { hostId, destDir } = lastCompletedTransfer;
    if (left.connected && left.hostId === hostId && left.currentPath === destDir) {
      void fetchSideDir("left", left.hostId, left.currentPath);
    }
    if (right.connected && right.hostId === hostId && right.currentPath === destDir) {
      void fetchSideDir("right", right.hostId, right.currentPath);
    }
  }, [lastCompletedTransfer, left.connected, left.hostId, left.currentPath, right.connected, right.hostId, right.currentPath, fetchSideDir]);

  // Live jump-host route preview between Left and Right.
  useEffect(() => {
    if (!left.hostId || !right.hostId) {
      setPlan(null);
      setPlanError(null);
      return;
    }
    let canceled = false;
    void api.sftp
      .planTransfer({
        source_host_id: left.hostId,
        dest_host_id: right.hostId,
        mode,
        relay_host_id: mode === "relay" ? relayHostId || undefined : undefined,
      })
      .then((res) => {
        if (!canceled) {
          setPlan(res);
          setPlanError(null);
        }
      })
      .catch((err) => {
        if (!canceled) {
          setPlan(null);
          setPlanError(err instanceof Error ? err.message : "無法分析路由");
        }
      });
    return () => {
      canceled = true;
    };
  }, [left.hostId, right.hostId, mode, relayHostId]);

  useEffect(() => {
    if (!notice) return;
    const t = window.setTimeout(() => setNotice(null), 4500);
    return () => window.clearTimeout(t);
  }, [notice]);

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason("dualSftpModal", Boolean(mkdirModal || deleteModal));
    return () => {
      useRdpStore.getState().setOcclusionReason("dualSftpModal", false);
    };
  }, [mkdirModal, deleteModal]);

  const leftSelectedEntries = useMemo(
    () => left.entries.filter((e) => leftSel.has(e.path)),
    [left.entries, leftSel]
  );
  const rightSelectedEntries = useMemo(
    () => right.entries.filter((e) => rightSel.has(e.path)),
    [right.entries, rightSel]
  );

  async function triggerTransfer(
    sourceHostId: string,
    destHostId: string,
    items: TransferItem[],
    destDir: string,
    clearSide?: "left" | "right"
  ) {
    if (!sourceHostId || !destHostId || !destDir || items.length === 0) return;
    try {
      const task = await startRemoteTransfer({
        source_host_id: sourceHostId,
        dest_host_id: destHostId,
        items,
        dest_dir: destDir,
        mode,
        relay_host_id: mode === "relay" ? relayHostId || undefined : undefined,
        conflict,
        compress,
      });
      if (clearSide === "left") {
        setLeftSel(new Set());
        setLeftAnchor(null);
      } else if (clearSide === "right") {
        setRightSel(new Set());
        setRightAnchor(null);
      }
      setNotice({
        kind: "info",
        text: `已啟動遠端傳輸：${task.label} (${task.route_label})`,
      });
    } catch (err) {
      setNotice({
        kind: "error",
        text: err instanceof Error ? err.message : "啟動遠端傳輸失敗",
      });
    }
  }

  function handleSwapSides() {
    // Invalidate any in-flight directory requests for both panes before
    // swapping their state so a slow response cannot overwrite the new host.
    leftSeqRef.current += 1;
    rightSeqRef.current += 1;
    const prevLeft = left;
    const prevRight = right;
    setLeft({ ...prevRight, loading: false });
    setRight({ ...prevLeft, loading: false });
    setLeftSel(new Set());
    setLeftAnchor(null);
    setRightSel(new Set());
    setRightAnchor(null);
  }

  async function handleBatchDownloadSide(hostId: string, entries: SFTPEntry[]) {
    if (!hostId || entries.length === 0) return;
    try {
      const res = await startBatchDownload(
        hostId,
        entries.map((e) => ({
          path: e.path,
          name: e.name,
          is_dir: e.is_dir || e.link_is_dir,
        }))
      );
      if (!res.canceled && res.count > 0) {
        setNotice({
          kind: "info",
          text: `已加入 ${res.count} 個下載任務`,
        });
      }
    } catch (err) {
      setNotice({
        kind: "error",
        text: err instanceof Error ? err.message : "下載失敗",
      });
    }
  }

  const routeMeta = plan ? getRouteBadgeMeta(plan.recommended.kind) : null;

  return (
    <div className="flex h-full w-full flex-col overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Top Route & Options Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)]/70 px-3 py-2 text-xs">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5 font-medium text-[var(--text-primary)]">
            <ArrowLeftRight className="h-3.5 w-3.5 text-[var(--accent)]" />
            <span>雙欄跨機傳輸</span>
          </div>

          {plan && routeMeta ? (
            <div
              className="flex items-center gap-1.5"
              title={plan.recommended.description}
            >
              <span
                className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium ${routeMeta.className}`}
              >
                {plan.recommended.kind === "direct" ? (
                  <Zap className="h-2.5 w-2.5" />
                ) : (
                  <GitBranch className="h-2.5 w-2.5" />
                )}
                {routeMeta.label}
              </span>
              <span className="font-mono-tech truncate text-[11px] text-[var(--text-secondary)]">
                {plan.recommended.label}
              </span>
            </div>
          ) : planError ? (
            <span className="text-[11px] text-[var(--status-error)]">{planError}</span>
          ) : (
            <span className="text-[11px] text-[var(--text-muted)]">
              選取檔案後直接拖曳至對面窗格，或點中間箭頭批次傳輸
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
          <select
            aria-label="傳輸路由模式"
            value={mode}
            onChange={(e) => {
              const next = e.target.value as TransferMode;
              setMode(next);
              if (next !== "relay") setRelayHostId("");
            }}
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-0.5 text-[11px] text-[var(--text-primary)]"
          >
            <option value="auto">路由：自動 (推薦)</option>
            <option value="direct">路由：強制直傳</option>
            <option value="relay">路由：透過中繼機</option>
            <option value="stream">路由：本機串流</option>
          </select>

          {mode === "relay" && (
            <select
              aria-label="選擇中繼主機"
              value={relayHostId}
              onChange={(e) => setRelayHostId(e.target.value)}
              className="max-w-44 rounded border border-[var(--accent)]/60 bg-[var(--bg-canvas)] px-2 py-0.5 text-[11px] text-[var(--text-primary)]"
            >
              <option value="">
                {plan?.common_jump_name
                  ? `共同跳板：${plan.common_jump_name}`
                  : "選擇中繼主機…"}
              </option>
              {sftpHosts.map((h) => (
                <option key={h.id} value={h.id}>
                  {h.name} ({h.address})
                </option>
              ))}
            </select>
          )}

          <select
            aria-label="同名檔案處理"
            value={conflict}
            onChange={(e) => setConflict(e.target.value as TransferConflict)}
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-0.5 text-[11px] text-[var(--text-primary)]"
          >
            <option value="overwrite">同名：覆蓋</option>
            <option value="skip">同名：略過</option>
            <option value="sync">同名：增量同步</option>
          </select>

          <label className="flex cursor-pointer items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-0.5 text-[var(--text-secondary)]">
            <input
              type="checkbox"
              checked={compress}
              onChange={(e) => setCompress(e.target.checked)}
            />
            <span>壓縮</span>
          </label>
        </div>
      </div>

      {notice && (
        <div
          role={notice.kind === "error" ? "alert" : "status"}
          className={`flex items-center justify-between border-b px-3 py-1 text-xs ${
            notice.kind === "error"
              ? "border-[var(--status-error)]/40 bg-[var(--status-error)]/10 text-[var(--status-error)]"
              : "border-[var(--accent)]/30 bg-[var(--accent)]/10 text-[var(--text-primary)]"
          }`}
        >
          <span className="truncate">{notice.text}</span>
          <button
            type="button"
            onClick={() => setNotice(null)}
            className="ml-2 rounded p-0.5 opacity-70 hover:opacity-100"
          >
            <X className="h-3 w-3" />
          </button>
        </div>
      )}

      {/* Dual Panes + Center Action Bridge */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        <DualSftpBrowserPane
          side="left"
          paneId={`${params.panelId}-left`}
          state={left}
          connectedHosts={connectedHosts}
          otherHosts={otherHosts}
          showHidden={showHidden}
          selectedPaths={leftSel}
          anchorPath={leftAnchor}
          onSelectHost={(hostId) => {
            leftSeqRef.current += 1;
            setLeft((prev) => ({
              ...prev,
              hostId,
              connected: false,
              currentPath: "",
              homeDir: "",
              entries: [],
              loading: false,
              error: null,
              unsupported: false,
              unsupportedReason: null,
            }));
            setLeftSel(new Set());
            setLeftAnchor(null);
          }}
          onNavigate={(p) => left.hostId && void fetchSideDir("left", left.hostId, p)}
          onRefresh={() =>
            left.hostId &&
            void fetchSideDir(
              "left",
              left.hostId,
              left.connected ? left.currentPath || undefined : undefined
            )
          }
          onToggleHidden={() => setShowHidden((v) => !v)}
          onSelectionChange={(next, anchor) => {
            setLeftSel(next);
            setLeftAnchor(anchor);
          }}
          onRemoteDrop={(srcHostId, items, destDir) =>
            void triggerTransfer(srcHostId, left.hostId, items, destDir, "right")
          }
          onUploadEntries={(hostId, dir, items) => {
            enqueueUploadEntries(hostId, dir, items, `${params.panelId}-left`);
          }}
          onBatchDownload={(hostId, entries) => void handleBatchDownloadSide(hostId, entries)}
          onRequestBatchDelete={(hostId, entries) =>
            setDeleteModal({ side: "left", hostId, entries })
          }
          onRequestMkdir={(hostId, basePath) =>
            setMkdirModal({ side: "left", hostId, basePath })
          }
        />

        {/* Center Bridge Controls */}
        <div className="flex w-12 shrink-0 flex-col items-center justify-center gap-2 border-x border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1">
          <button
            type="button"
            disabled={
              !left.hostId ||
              !right.hostId ||
              !right.currentPath ||
              leftSelectedEntries.length === 0
            }
            onClick={() =>
              void triggerTransfer(
                left.hostId,
                right.hostId,
                leftSelectedEntries.map((e) => ({
                  path: e.path,
                  name: e.name,
                  is_dir: e.is_dir || e.link_is_dir,
                  size: e.size,
                })),
                right.currentPath,
                "left"
              )
            }
            title={
              leftSelectedEntries.length > 0
                ? `將左側已選 ${leftSelectedEntries.length} 項傳送到右側`
                : "請先在左側選取檔案或資料夾"
            }
            className="flex flex-col items-center gap-0.5 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-2 py-2 text-[10px] font-medium text-[var(--accent)] hover:border-[var(--accent)] hover:bg-[var(--accent)]/15 disabled:opacity-35"
          >
            <ArrowRight className="h-4 w-4" />
            {leftSelectedEntries.length > 0 && <span>{leftSelectedEntries.length}</span>}
          </button>

          <button
            type="button"
            onClick={handleSwapSides}
            title="交換左右兩側主機"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-1.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <ArrowLeftRight className="h-3.5 w-3.5" />
          </button>

          <button
            type="button"
            disabled={
              !right.hostId ||
              !left.hostId ||
              !left.currentPath ||
              rightSelectedEntries.length === 0
            }
            onClick={() =>
              void triggerTransfer(
                right.hostId,
                left.hostId,
                rightSelectedEntries.map((e) => ({
                  path: e.path,
                  name: e.name,
                  is_dir: e.is_dir || e.link_is_dir,
                  size: e.size,
                })),
                left.currentPath,
                "right"
              )
            }
            title={
              rightSelectedEntries.length > 0
                ? `將右側已選 ${rightSelectedEntries.length} 項傳送到左側`
                : "請先在右側選取檔案或資料夾"
            }
            className="flex flex-col items-center gap-0.5 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-2 py-2 text-[10px] font-medium text-[var(--accent)] hover:border-[var(--accent)] hover:bg-[var(--accent)]/15 disabled:opacity-35"
          >
            <ArrowLeft className="h-4 w-4" />
            {rightSelectedEntries.length > 0 && <span>{rightSelectedEntries.length}</span>}
          </button>
        </div>

        <DualSftpBrowserPane
          side="right"
          paneId={`${params.panelId}-right`}
          state={right}
          connectedHosts={connectedHosts}
          otherHosts={otherHosts}
          showHidden={showHidden}
          selectedPaths={rightSel}
          anchorPath={rightAnchor}
          onSelectHost={(hostId) => {
            rightSeqRef.current += 1;
            setRight((prev) => ({
              ...prev,
              hostId,
              connected: false,
              currentPath: "",
              homeDir: "",
              entries: [],
              loading: false,
              error: null,
              unsupported: false,
              unsupportedReason: null,
            }));
            setRightSel(new Set());
            setRightAnchor(null);
          }}
          onNavigate={(p) => right.hostId && void fetchSideDir("right", right.hostId, p)}
          onRefresh={() =>
            right.hostId &&
            void fetchSideDir(
              "right",
              right.hostId,
              right.connected ? right.currentPath || undefined : undefined
            )
          }
          onToggleHidden={() => setShowHidden((v) => !v)}
          onSelectionChange={(next, anchor) => {
            setRightSel(next);
            setRightAnchor(anchor);
          }}
          onRemoteDrop={(srcHostId, items, destDir) =>
            void triggerTransfer(srcHostId, right.hostId, items, destDir, "left")
          }
          onUploadEntries={(hostId, dir, items) => {
            enqueueUploadEntries(hostId, dir, items, `${params.panelId}-right`);
          }}
          onBatchDownload={(hostId, entries) => void handleBatchDownloadSide(hostId, entries)}
          onRequestBatchDelete={(hostId, entries) =>
            setDeleteModal({ side: "right", hostId, entries })
          }
          onRequestMkdir={(hostId, basePath) =>
            setMkdirModal({ side: "right", hostId, basePath })
          }
        />
      </div>

      {/* Bottom Unified Transfer Queue */}
      <TransferQueueBar maxHeightClass="max-h-44" />

      {/* Modals */}
      <UploadConflictModal
        open={Boolean(dualConflict)}
        fileName={dualConflict?.fileName ?? ""}
        dir={dualConflict?.dir ?? ""}
        remainingCount={dualConflict?.remainingCount ?? 0}
        onResolve={resolveConflict}
      />

      <NameInputModal
        open={Boolean(mkdirModal)}
        mode="mkdir"
        initialValue=""
        onClose={() => setMkdirModal(null)}
        onSubmit={async (val) => {
          if (!mkdirModal) return;
          const target = joinPosixPath(mkdirModal.basePath || "/", val);
          await api.sftp.mkdir(mkdirModal.hostId, target, true);
          await fetchSideDir(mkdirModal.side, mkdirModal.hostId, mkdirModal.basePath);
        }}
      />

      <ConfirmActionModal
        open={Boolean(deleteModal)}
        title="刪除遠端項目"
        description={`確定要永久刪除已選取的 ${deleteModal?.entries.length ?? 0} 個遠端項目嗎？`}
        targetLabel={
          deleteModal
            ? deleteModal.entries
                .slice(0, 5)
                .map((e) => e.name)
                .join(", ") +
              (deleteModal.entries.length > 5
                ? ` 等 ${deleteModal.entries.length} 項`
                : "")
            : ""
        }
        warning="包含的資料夾將會遞迴刪除，此操作無法復原。"
        confirmLabel="確定刪除"
        confirmingLabel="刪除中…"
        onClose={() => setDeleteModal(null)}
        onConfirm={async () => {
          if (!deleteModal) return;
          for (const entry of deleteModal.entries) {
            const recursive = entry.is_dir && !entry.is_symlink;
            await api.sftp.remove(deleteModal.hostId, entry.path, recursive);
          }
          if (deleteModal.side === "left") {
            setLeftSel(new Set());
            setLeftAnchor(null);
            await fetchSideDir("left", left.hostId, left.currentPath);
          } else {
            setRightSel(new Set());
            setRightAnchor(null);
            await fetchSideDir("right", right.hostId, right.currentPath);
          }
        }}
      />
    </div>
  );
}
