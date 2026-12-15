import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeftRight,
  ArrowUp,
  CheckSquare,
  Columns2,
  Copy,
  Download,
  Eye,
  EyeOff,
  File as FileIcon,
  FileEdit,
  FilePlus,
  Folder as FolderIcon,
  FolderPlus,
  FolderUp,
  Home,
  Link2,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  RefreshCw,
  Search,
  Send,
  Shield,
  Square,
  Terminal,
  Trash2,
  Unplug,
  Upload,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import type { SFTPEntry, SSHHost, TransferItem } from "../../api/types";
import { isDesktop } from "../../runtime/desktop";
import { useEditStore } from "../../stores/editStore";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSftpStore } from "../../stores/sftpStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { useVncStore } from "../../stores/vncStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  extractDroppedFiles,
  extractFolderInputFiles,
} from "../../utils/sftpDropHelpers";
import {
  EMPTY_SFTP_ENTRIES,
  clampMenuPosition,
  hostSupportsSftp,
  joinPosixPath,
  parentPosixPath,
  posixSingleQuote,
} from "../../utils/sftpHelpers";
import {
  TESTBENCH_SFTP_DRAG_MIME,
  computeNextSelection,
  parseSftpDragPayload,
  pruneSelection,
  serializeSftpDragPayload,
  toggleSelectionItem,
} from "../../utils/sftpSelectionHelpers";
import { ChmodModal } from "../Modals/ChmodModal";
import { ConfirmActionModal } from "../Modals/ConfirmActionModal";
import { ConfirmDeleteModal } from "../Modals/ConfirmDeleteModal";
import { NameInputModal } from "../Modals/NameInputModal";
import { RemoteTransferModal } from "../Modals/RemoteTransferModal";
import { UploadConflictModal } from "../Modals/UploadConflictModal";
import { TransferQueueBar } from "../Sftp/TransferQueueBar";

export interface SftpPaneProps {
  hostId?: string;
  terminalPanelId?: string;
  rdpPanelId?: string;
  surfaceId: string;
  mode: "sidebar" | "popout";
  width: number;
  onOpenTerminal?: (host: SSHHost) => void;
  onOpenDualSftp?: (hostId?: string) => void;
  onNotice: (kind: "success" | "error" | "info", title: string, detail?: string) => void;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let val = bytes / 1024;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

const modTimeFormatter = new Intl.DateTimeFormat(undefined, {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});

function formatModTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return modTimeFormatter.format(d);
}

export function SftpPane({
  hostId,
  terminalPanelId,
  rdpPanelId,
  surfaceId,
  mode,
  width,
  onOpenTerminal,
  onOpenDualSftp,
  onNotice,
}: SftpPaneProps) {
  const hosts = useInventoryStore((s) => s.hosts);
  const panels = useTerminalStore((s) => s.panels);
  const activePanelId = useTerminalStore((s) => s.activePanelId);

  const activeHostId = useSftpStore((s) => s.activeHostId);
  const effectiveHostId = mode === "popout" ? (hostId ?? null) : activeHostId;

  const pinned = useSftpStore((s) => s.pinned);
  const hostView = useSftpStore((s) =>
    effectiveHostId ? s.viewsByHost[effectiveHostId] : undefined
  );
  const currentPath = hostView?.currentPath ?? "";
  const homePath = hostView?.homeDir || "~";
  const entries = hostView?.entries ?? EMPTY_SFTP_ENTRIES;
  const loading = hostView?.loading ?? false;
  const error = hostView?.error ?? null;
  const unsupported = hostView?.unsupported ?? false;
  const unsupportedReason = hostView?.unsupportedReason ?? null;

  const showHidden = useSftpStore((s) => s.showHidden);
  const sortBy = useSftpStore((s) => s.sortBy);
  const sortAsc = useSftpStore((s) => s.sortAsc);
  const conflictPrompt = useSftpStore((s) => s.conflictPrompt);
  const isMyConflict = Boolean(conflictPrompt && conflictPrompt.surfaceId === surfaceId);

  const editSessions = useEditStore((s) => s.sessions);
  const doubleClickToEdit = useEditStore((s) => s.doubleClickToEdit);
  const openExternalEdit = useEditStore((s) => s.openFile);
  const desktopMode = isDesktop();

  const setSidebarMode = useSftpStore((s) => s.setSidebarMode);
  const togglePinned = useSftpStore((s) => s.togglePinned);
  const selectHost = useSftpStore((s) => s.selectHost);
  const fetchDir = useSftpStore((s) => s.fetchDir);
  const refresh = useSftpStore((s) => s.refresh);
  const setShowHidden = useSftpStore((s) => s.setShowHidden);
  const setSort = useSftpStore((s) => s.setSort);
  const enqueueUploads = useSftpStore((s) => s.enqueueUploads);
  const enqueueUploadEntries = useSftpStore((s) => s.enqueueUploadEntries);
  const resolveConflict = useSftpStore((s) => s.resolveConflict);
  const disconnectHost = useSftpStore((s) => s.disconnectHost);

  const [filterQuery, setFilterQuery] = useState("");
  const [editingPath, setEditingPath] = useState(false);
  const [pathDraft, setPathDraft] = useState("");
  const [dragOver, setDragOver] = useState(false);
  const [dragOverlayMode, setDragOverlayMode] = useState<"upload" | "remote">("upload");
  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set());
  const [anchorPath, setAnchorPath] = useState<string | null>(null);

  const [ctxMenu, setCtxMenu] = useState<
    | {
        kind: "entry";
        hostId: string;
        entry: SFTPEntry;
        x: number;
        y: number;
      }
    | {
        kind: "empty";
        hostId: string;
        dirPath: string;
        x: number;
        y: number;
      }
    | null
  >(null);
  const [nameModal, setNameModal] = useState<{
    mode: "mkdir" | "touch" | "rename";
    hostId: string;
    basePath: string;
    entry?: SFTPEntry;
  } | null>(null);
  const [chmodEntry, setChmodEntry] = useState<{
    hostId: string;
    entry: SFTPEntry;
  } | null>(null);
  const [deleteEntry, setDeleteEntry] = useState<{
    hostId: string;
    entry: SFTPEntry;
  } | null>(null);
  const [batchDeleteEntries, setBatchDeleteEntries] = useState<{
    hostId: string;
    entries: SFTPEntry[];
  } | null>(null);
  const [transferModal, setTransferModal] = useState<{
    sourceHostId: string;
    items: TransferItem[];
    initialDestHostId?: string;
    initialDestDir?: string;
  } | null>(null);

  const paneRef = useRef<HTMLDivElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const folderInputRef = useRef<HTMLInputElement>(null);
  const dragCounterRef = useRef(0);
  const draggingOutRef = useRef(false);
  const ctxMenuRef = useRef<HTMLDivElement>(null);

  const activeHost = useMemo(
    () => hosts.find((h) => h.id === effectiveHostId) ?? null,
    [hosts, effectiveHostId]
  );

  const activeEditPaths = useMemo(() => {
    const set = new Set<string>();
    if (!effectiveHostId) return set;
    for (const s of editSessions) {
      if (s.host_id === effectiveHostId) {
        set.add(s.remote_path);
      }
    }
    return set;
  }, [editSessions, effectiveHostId]);

  // Group hosts with open terminal, VNC, or xRDP panels first in the dropdown.
  const vncPanels = useVncStore((s) => s.panels);
  const embedPanels = useRdpStore((s) => s.embedPanels);
  const { connectedHosts, otherHosts } = useMemo(() => {
    const openHostIds = new Set<string>();
    for (const p of Object.values(panels)) {
      if (p.status === "active" || p.status === "connecting" || p.status === "detached") {
        openHostIds.add(p.hostId);
      }
    }
    for (const p of Object.values(vncPanels)) {
      if (p.state === "active" || p.state === "connecting") {
        openHostIds.add(p.hostId);
      }
    }
    for (const p of Object.values(embedPanels)) {
      if (p.state === "active" || p.state === "connected" || p.state === "connecting") {
        openHostIds.add(p.host_id);
      }
    }
    const conn: SSHHost[] = [];
    const rest: SSHHost[] = [];
    for (const h of hosts) {
      if (!hostSupportsSftp(h)) continue;
      if (openHostIds.has(h.id)) conn.push(h);
      else rest.push(h);
    }
    return { connectedHosts: conn, otherHosts: rest };
  }, [hosts, panels, vncPanels, embedPanels]);

  const visibleEntries = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    const filtered = entries.filter((e) => {
      if (!showHidden && e.name.startsWith(".")) return false;
      if (q && !e.name.toLowerCase().includes(q)) return false;
      return true;
    });

    const sorted = [...filtered];
    sorted.sort((a, b) => {
      const aDir = a.is_dir || a.link_is_dir;
      const bDir = b.is_dir || b.link_is_dir;
      if (aDir !== bDir) return aDir ? -1 : 1;

      let cmp = 0;
      if (sortBy === "size") {
        cmp = a.size - b.size;
      } else if (sortBy === "mod_time") {
        cmp = a.mod_time.localeCompare(b.mod_time);
      } else {
        cmp = a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
      }
      return sortAsc ? cmp : -cmp;
    });
    return sorted;
  }, [entries, showHidden, filterQuery, sortBy, sortAsc]);

  const breadcrumbs = useMemo(() => {
    if (!currentPath || currentPath === "/") {
      return [{ label: "/", path: "/" }];
    }
    const parts = currentPath.split("/").filter(Boolean);
    const items = [{ label: "/", path: "/" }];
    let acc = "";
    for (const part of parts) {
      acc += `/${part}`;
      items.push({ label: part, path: acc });
    }
    return items;
  }, [currentPath]);

  useEffect(() => {
    useSftpStore.getState().registerSurface(surfaceId);
    return () => {
      useSftpStore.getState().unregisterSurface(surfaceId);
    };
  }, [surfaceId]);

  useEffect(() => {
    if (mode !== "popout" || !hostId) return;
    const existing = useSftpStore.getState().viewsByHost[hostId];
    if (!existing) {
      void useSftpStore.getState().fetchDir(hostId);
    }
  }, [mode, hostId]);

  useEffect(() => {
    setFilterQuery("");
    setEditingPath(false);
    setSelectedPaths(new Set());
    setAnchorPath(null);
  }, [effectiveHostId, currentPath]);

  const orderedVisiblePaths = useMemo(
    () => visibleEntries.map((e) => e.path),
    [visibleEntries]
  );

  useEffect(() => {
    setSelectedPaths((prev) => pruneSelection(prev, orderedVisiblePaths));
  }, [orderedVisiblePaths]);

  const selectedEntries = useMemo(
    () => visibleEntries.filter((e) => selectedPaths.has(e.path)),
    [visibleEntries, selectedPaths]
  );

  useEffect(() => {
    const anyOverlay = Boolean(
      ctxMenu ||
        nameModal ||
        chmodEntry ||
        deleteEntry ||
        batchDeleteEntries ||
        transferModal ||
        isMyConflict
    );
    if (mode === "sidebar") {
      useRdpStore.getState().setOcclusionReason("sftpOverlay", anyOverlay);
      return () => {
        useRdpStore.getState().setOcclusionReason("sftpOverlay", false);
      };
    }
    if (mode === "popout" && rdpPanelId) {
      useRdpStore
        .getState()
        .setPanelOcclusionReason(rdpPanelId, "sftpOverlay", anyOverlay);
      return () => {
        useRdpStore
          .getState()
          .setPanelOcclusionReason(rdpPanelId, "sftpOverlay", false);
      };
    }
  }, [
    mode,
    rdpPanelId,
    ctxMenu,
    nameModal,
    chmodEntry,
    deleteEntry,
    batchDeleteEntries,
    transferModal,
    isMyConflict,
  ]);

  useEffect(() => {
    if (!ctxMenu) return;
    const ownerDoc = paneRef.current?.ownerDocument ?? document;
    const ownerWin = ownerDoc.defaultView ?? window;
    const prevActive = ownerDoc.activeElement instanceof HTMLElement ? ownerDoc.activeElement : null;
    const rafId = ownerWin.requestAnimationFrame(() => {
      const first = ctxMenuRef.current?.querySelector<HTMLElement>('[role="menuitem"]');
      first?.focus();
    });

    function onOutside(e: MouseEvent) {
      if (ctxMenuRef.current && !ctxMenuRef.current.contains(e.target as Node)) {
        setCtxMenu(null);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        setCtxMenu(null);
        return;
      }
      if (!ctxMenuRef.current) return;
      const items = Array.from(ctxMenuRef.current.querySelectorAll<HTMLElement>('[role="menuitem"]'));
      if (items.length === 0) return;
      const idx = items.indexOf(ownerDoc.activeElement as HTMLElement);
      if (e.key === "ArrowDown") {
        e.preventDefault();
        items[(idx + 1) % items.length].focus();
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        items[(idx - 1 + items.length) % items.length].focus();
      } else if (e.key === "Home") {
        e.preventDefault();
        items[0].focus();
      } else if (e.key === "End") {
        e.preventDefault();
        items[items.length - 1].focus();
      }
    }
    ownerWin.addEventListener("mousedown", onOutside);
    ownerWin.addEventListener("keydown", onKeyDown);
    return () => {
      ownerWin.cancelAnimationFrame(rafId);
      ownerWin.removeEventListener("mousedown", onOutside);
      ownerWin.removeEventListener("keydown", onKeyDown);
      if (prevActive && ownerDoc.contains(prevActive)) {
        ownerWin.requestAnimationFrame(() => {
          if (ownerDoc.contains(prevActive)) {
            prevActive.focus();
          }
        });
      }
    };
  }, [ctxMenu]);

  // Ctrl+L edits path; Ctrl+A selects all visible entries; Escape clears selection.
  useEffect(() => {
    const ownerDoc = paneRef.current?.ownerDocument ?? document;
    const ownerWin = ownerDoc.defaultView ?? window;
    function onKeyDown(e: KeyboardEvent) {
      if (!paneRef.current || !paneRef.current.contains(ownerDoc.activeElement)) {
        return;
      }
      const target = e.target as HTMLElement | null;
      const inInput =
        target instanceof HTMLInputElement ||
        target instanceof HTMLTextAreaElement ||
        target instanceof HTMLSelectElement;

      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "l") {
        e.preventDefault();
        if (effectiveHostId) {
          setPathDraft(currentPath || "/");
          setEditingPath(true);
        }
        return;
      }
      if (!inInput && (e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "a") {
        if (orderedVisiblePaths.length > 0) {
          e.preventDefault();
          setSelectedPaths(new Set(orderedVisiblePaths));
          setAnchorPath(orderedVisiblePaths[0]);
        }
        return;
      }
      if (!inInput && e.key === "Escape" && selectedPaths.size > 0) {
        e.preventDefault();
        setSelectedPaths(new Set());
        setAnchorPath(null);
      }
    }
    ownerWin.addEventListener("keydown", onKeyDown);
    return () => ownerWin.removeEventListener("keydown", onKeyDown);
  }, [effectiveHostId, currentPath, orderedVisiblePaths, selectedPaths.size]);

  const isWide = width >= 440;

  function handleNavigate(targetPath: string) {
    if (!effectiveHostId) return;
    void fetchDir(effectiveHostId, targetPath);
  }

  function handleEntryDoubleClick(entry: SFTPEntry) {
    if (!effectiveHostId) return;
    if (entry.is_dir || entry.link_is_dir) {
      void fetchDir(effectiveHostId, entry.path);
      return;
    }
    if (desktopMode && doubleClickToEdit) {
      void handleExternalEdit(effectiveHostId, entry.path, entry.name);
      return;
    }
    void handleDownloadFile(effectiveHostId, entry.path, entry.name);
  }

  async function handleExternalEdit(targetHostId: string, remotePath: string, fileName: string) {
    onNotice("info", `正在開啟外部編輯：${fileName}`, remotePath);
    try {
      await openExternalEdit(targetHostId, remotePath);
      onNotice("success", `已開啟外部編輯：${fileName}`, "存檔後會提示確認再上傳遠端");
    } catch (err) {
      onNotice("error", `無法開啟外部編輯：${fileName}`, err instanceof Error ? err.message : String(err));
    }
  }

  async function handleDownloadFile(targetHostId: string, remotePath: string, fileName: string) {
    try {
      const res = await useSftpStore
        .getState()
        .startDownload(
          targetHostId,
          remotePath,
          fileName,
          false,
          paneRef.current?.ownerDocument ?? document
        );
      if (res.started) {
        onNotice("info", "已加入下載佇列", res.fileName);
      }
    } catch (err) {
      onNotice("error", "下載失敗", err instanceof Error ? err.message : String(err));
    }
  }

  async function handleDownloadZip(targetHostId: string, remotePath: string, dirName: string) {
    try {
      const res = await useSftpStore
        .getState()
        .startDownload(
          targetHostId,
          remotePath,
          `${dirName}.zip`,
          true,
          paneRef.current?.ownerDocument ?? document
        );
      if (res.started) {
        onNotice("info", "已加入打包下載佇列", res.fileName);
      }
    } catch (err) {
      onNotice("error", "打包下載失敗", err instanceof Error ? err.message : String(err));
    }
  }

  async function handleCopyPath(p: string) {
    const ownerWin = paneRef.current?.ownerDocument.defaultView ?? window;
    try {
      await ownerWin.navigator.clipboard.writeText(p);
      onNotice("success", "已複製遠端路徑", p);
    } catch {
      onNotice("error", "複製失敗", "瀏覽器未授權剪貼簿存取");
    }
  }

  function handleCdInTerminal(targetDir: string) {
    if (!effectiveHostId) return;
    const allPanels = Object.values(panels);
    const boundPanel = terminalPanelId ? panels[terminalPanelId] : undefined;
    const activePanel = activePanelId ? panels[activePanelId] : undefined;
    const targetPanel =
      boundPanel && boundPanel.status === "active"
        ? boundPanel
        : activePanel && activePanel.hostId === effectiveHostId && activePanel.status === "active"
          ? activePanel
          : allPanels.find((p) => p.hostId === effectiveHostId && p.status === "active");

    if (!targetPanel) {
      onNotice("info", "沒有作用中的終端分頁", "請先開啟此主機的終端連線後再執行 cd");
      return;
    }

    const cmd = `cd ${posixSingleQuote(targetDir)}\n`;
    if (terminalRegistry.sendCommand(targetPanel.panelId, cmd)) {
      onNotice("success", "已於終端切換目錄", targetDir);
    } else {
      onNotice("error", "無法傳送指令", "終端 WebSocket 尚未就緒");
    }
  }

  function toTransferItems(list: SFTPEntry[]): TransferItem[] {
    return list.map((e) => ({
      path: e.path,
      name: e.name,
      is_dir: e.is_dir || e.link_is_dir,
      size: e.size,
    }));
  }

  function handleOpenTransferModal(targetHostId: string, list: SFTPEntry[]) {
    if (!targetHostId || list.length === 0) return;
    setTransferModal({
      sourceHostId: targetHostId,
      items: toTransferItems(list),
    });
  }

  async function handleBatchDownload(targetHostId: string, list: SFTPEntry[]) {
    if (!targetHostId || list.length === 0) return;
    if (list.length === 1) {
      const only = list[0];
      if (only.is_dir || only.link_is_dir) {
        await handleDownloadZip(targetHostId, only.path, only.name);
      } else {
        await handleDownloadFile(targetHostId, only.path, only.name);
      }
      return;
    }
    try {
      const res = await useSftpStore.getState().startBatchDownload(
        targetHostId,
        list.map((e) => ({
          path: e.path,
          name: e.name,
          is_dir: e.is_dir || e.link_is_dir,
        })),
        paneRef.current?.ownerDocument ?? document
      );
      if (!res.canceled && res.count > 0) {
        onNotice(
          "info",
          `已加入 ${res.count} 個批次下載項目`,
          res.dirName ? `目標資料夾：${res.dirName}` : undefined
        );
      }
    } catch (err) {
      onNotice("error", "批次下載失敗", err instanceof Error ? err.message : String(err));
    }
  }

  function handleRowClick(e: React.MouseEvent, entry: SFTPEntry) {
    const res = computeNextSelection(
      orderedVisiblePaths,
      selectedPaths,
      anchorPath,
      entry.path,
      { ctrlOrMeta: e.ctrlKey || e.metaKey, shift: e.shiftKey }
    );
    setSelectedPaths(res.selected);
    setAnchorPath(res.anchor);
  }

  function isSftpItemDrag(e: React.DragEvent): boolean {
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

  function handleEntryDragStart(e: React.DragEvent, entry: SFTPEntry) {
    if (!effectiveHostId) return;
    const ownerWin = paneRef.current?.ownerDocument.defaultView ?? window;
    draggingOutRef.current = true;
    const isDirLike = entry.is_dir || entry.link_is_dir;
    const safeName = (isDirLike ? `${entry.name}.zip` : entry.name).replace(/:/g, "_");
    const mime = isDirLike ? "application/zip" : "application/octet-stream";
    const relUrl = isDirLike
      ? api.sftp.downloadZipUrl(effectiveHostId, entry.path)
      : api.sftp.downloadUrl(effectiveHostId, entry.path);
    const absUrl =
      relUrl.startsWith("http://") || relUrl.startsWith("https://")
        ? relUrl
        : `${ownerWin.location.origin}${relUrl}`;

    const dragEntries =
      selectedPaths.has(entry.path) && selectedEntries.length > 0
        ? selectedEntries
        : [entry];

    e.dataTransfer.effectAllowed = "copy";
    e.dataTransfer.setData("DownloadURL", `${mime}:${safeName}:${absUrl}`);
    e.dataTransfer.setData(
      TESTBENCH_SFTP_DRAG_MIME,
      serializeSftpDragPayload({
        sourceHostId: effectiveHostId,
        sourcePaneId: surfaceId,
        items: toTransferItems(dragEntries),
      })
    );
  }

  function handleEntryDragEnd() {
    draggingOutRef.current = false;
  }

  function handleDragEnter(e: React.DragEvent) {
    if (!effectiveHostId || !currentPath) return;
    const remoteDrag = isSftpItemDrag(e);
    const localDrag = !remoteDrag && isFileDrag(e);
    if (!remoteDrag && !localDrag) return;
    e.preventDefault();
    e.stopPropagation();
    dragCounterRef.current += 1;
    setDragOverlayMode(remoteDrag ? "remote" : "upload");
    setDragOver(true);
  }

  function handleDragOver(e: React.DragEvent) {
    if (!effectiveHostId || !currentPath) return;
    if (!isSftpItemDrag(e) && !isFileDrag(e)) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = "copy";
  }

  function handleDragLeave(e: React.DragEvent) {
    if (!isSftpItemDrag(e) && !isFileDrag(e)) return;
    e.preventDefault();
    e.stopPropagation();
    dragCounterRef.current = Math.max(0, dragCounterRef.current - 1);
    if (dragCounterRef.current === 0) {
      setDragOver(false);
    }
  }

  function handleDrop(e: React.DragEvent) {
    if (!effectiveHostId || !currentPath) return;
    const remoteDrag = isSftpItemDrag(e);
    const localDrag = !remoteDrag && isFileDrag(e);
    if (!remoteDrag && !localDrag) return;
    e.preventDefault();
    e.stopPropagation();
    dragCounterRef.current = 0;
    setDragOver(false);

    if (remoteDrag) {
      const payload = parseSftpDragPayload(
        e.dataTransfer.getData(TESTBENCH_SFTP_DRAG_MIME)
      );
      if (payload && payload.sourcePaneId !== surfaceId) {
        setTransferModal({
          sourceHostId: payload.sourceHostId,
          items: payload.items,
          initialDestHostId: effectiveHostId,
          initialDestDir: currentPath,
        });
      }
      return;
    }

    void extractDroppedFiles(e.dataTransfer).then((items) => {
      if (items.length > 0) {
        enqueueUploadEntries(effectiveHostId, currentPath, items, surfaceId);
      }
    });
  }

  return (
    <div
      ref={paneRef}
      tabIndex={-1}
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      className="relative flex min-h-0 flex-1 flex-col outline-none"
    >
      {/* Host Selector & Pin Controls (sidebar mode only) */}
      <div className="space-y-2 border-b border-[var(--border-subtle)] p-2.5">
        {mode === "sidebar" && (
          <div className="flex items-center gap-1.5">
            <select
              aria-label="選擇 SFTP 主機"
              value={effectiveHostId ?? ""}
              onChange={(e) => {
                if (e.target.value) selectHost(e.target.value);
              }}
              className="min-w-0 flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
            >
              <option value="" disabled>
                選擇 SFTP 主機…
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

            <button
              type="button"
              onClick={togglePinned}
              title={
                pinned
                  ? "已釘選此 SFTP 視窗（點擊恢復跟隨作用中終端）"
                  : "跟隨作用中終端（點擊釘選鎖定目前主機）"
              }
              aria-label={pinned ? "解除釘選 SFTP 視窗" : "釘選 SFTP 視窗"}
              aria-pressed={pinned}
              className={`rounded border p-1.5 ${
                pinned
                  ? "border-[var(--accent)] bg-[var(--accent)]/15 text-[var(--accent)]"
                  : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              }`}
            >
              {pinned ? <Pin aria-hidden="true" className="h-3.5 w-3.5" /> : <PinOff aria-hidden="true" className="h-3.5 w-3.5" />}
            </button>

            {activeHost && onOpenTerminal && (
              <button
                type="button"
                onClick={() => onOpenTerminal(activeHost)}
                title={`開啟 ${activeHost.name} 的終端分頁`}
                aria-label={`開啟 ${activeHost.name} 的終端分頁`}
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <Terminal aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            )}

            {onOpenDualSftp && (
              <button
                type="button"
                onClick={() => onOpenDualSftp(effectiveHostId ?? undefined)}
                title="開啟雙欄 SFTP 跨機傳輸分頁"
                aria-label="開啟雙欄 SFTP 跨機傳輸分頁"
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--accent)] hover:bg-[var(--bg-hover)]"
              >
                <Columns2 aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        )}

        {/* Path Bar (Breadcrumb or Direct Edit) */}
        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={!effectiveHostId}
            onClick={() => handleNavigate(homePath)}
            title="回到家目錄 (~)"
            aria-label="回到家目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <Home aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            disabled={!effectiveHostId || !currentPath || currentPath === "/"}
            onClick={() => handleNavigate(parentPosixPath(currentPath))}
            title="上一層目錄 (..)"
            aria-label="上一層目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          {editingPath ? (
            <form
              className="min-w-0 flex-1"
              onSubmit={(e) => {
                e.preventDefault();
                setEditingPath(false);
                if (pathDraft.trim()) handleNavigate(pathDraft.trim());
              }}
            >
              <input
                type="text"
                name="sftp-path"
                aria-label="遠端路徑"
                autoComplete="off"
                spellCheck={false}
                autoFocus
                value={pathDraft}
                onChange={(e) => setPathDraft(e.target.value)}
                onBlur={() => setEditingPath(false)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    setEditingPath(false);
                  }
                }}
                className="font-mono-tech w-full rounded border border-[var(--accent)] bg-[var(--bg-canvas)] px-2 py-1 text-xs text-[var(--text-primary)] focus-visible:outline-none"
              />
            </form>
          ) : (
            <div className="flex min-w-0 flex-1 items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5">
              <div
                onClick={() => {
                  if (!effectiveHostId) return;
                  setPathDraft(currentPath || "/");
                  setEditingPath(true);
                }}
                title="點擊編輯遠端路徑 (Ctrl+L)"
                className="font-mono-tech flex min-w-0 flex-1 cursor-text items-center overflow-x-auto py-0.5 text-xs text-[var(--text-secondary)]"
              >
                {!effectiveHostId ? (
                  <span className="text-[var(--text-muted)]">尚未選擇主機</span>
                ) : (
                  breadcrumbs.map((bc, idx) => (
                    <span key={bc.path} className="flex shrink-0 items-center">
                      {idx > 1 && <span className="mx-0.5 text-[var(--text-muted)]">/</span>}
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          handleNavigate(bc.path);
                        }}
                        className="rounded px-0.5 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        {bc.label}
                      </button>
                    </span>
                  ))
                )}
              </div>
              {effectiveHostId && (
                <button
                  type="button"
                  onClick={() => {
                    setPathDraft(currentPath || "/");
                    setEditingPath(true);
                  }}
                  title="編輯遠端路徑 (Ctrl+L)"
                  aria-label="編輯遠端路徑"
                  className="shrink-0 rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                >
                  <Pencil aria-hidden="true" className="h-3 w-3" />
                </button>
              )}
            </div>
          )}
        </div>

        {/* Filter + Action Buttons */}
        <div className="flex items-center gap-1">
          <div className="relative flex min-w-0 flex-1 items-center">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute left-2 h-3 w-3 text-[var(--text-muted)]"
            />
            <input
              type="text"
              name="sftp-filter"
              aria-label="過濾目前目錄"
              autoComplete="off"
              spellCheck={false}
              value={filterQuery}
              onChange={(e) => setFilterQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  setFilterQuery("");
                  e.currentTarget.blur();
                }
              }}
              placeholder="過濾目前目錄…"
              disabled={!effectiveHostId}
              className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] py-1 pr-6 pl-6 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none disabled:opacity-50"
            />
            {filterQuery && (
              <button
                type="button"
                onClick={() => setFilterQuery("")}
                aria-label="清除過濾"
                className="absolute right-1.5 rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                <X aria-hidden="true" className="h-3 w-3" />
              </button>
            )}
          </div>

          <button
            type="button"
            disabled={!effectiveHostId || loading}
            onClick={() => void refresh(effectiveHostId ?? undefined)}
            title="重新整理"
            aria-label="重新整理目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <RefreshCw aria-hidden="true" className={`h-3.5 w-3.5 ${loading ? "animate-spin motion-reduce:animate-none" : ""}`} />
          </button>

          <button
            type="button"
            onClick={() => setShowHidden(!showHidden)}
            title={showHidden ? "隱藏 .dotfiles" : "顯示 .dotfiles"}
            aria-label={showHidden ? "隱藏 .dotfiles" : "顯示 .dotfiles"}
            aria-pressed={showHidden}
            className={`rounded border p-1.5 ${
              showHidden
                ? "border-[var(--accent)] bg-[var(--accent)]/15 text-[var(--accent)]"
                : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
            }`}
          >
            {showHidden ? <Eye aria-hidden="true" className="h-3.5 w-3.5" /> : <EyeOff aria-hidden="true" className="h-3.5 w-3.5" />}
          </button>

          <button
            type="button"
            disabled={!effectiveHostId || !currentPath}
            onClick={() => fileInputRef.current?.click()}
            title="上傳檔案至此目錄（支援多選並發）"
            aria-label="上傳檔案至此目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <Upload aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          <button
            type="button"
            disabled={!effectiveHostId || !currentPath}
            onClick={() => folderInputRef.current?.click()}
            title="上傳整個資料夾至此目錄"
            aria-label="上傳整個資料夾至此目錄"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <FolderUp aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          <button
            type="button"
            disabled={!effectiveHostId || !currentPath}
            onClick={() =>
              effectiveHostId &&
              setNameModal({
                mode: "touch",
                hostId: effectiveHostId,
                basePath: currentPath || "/",
              })
            }
            title="新建空白檔案"
            aria-label="新建空白檔案"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <FilePlus aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          <button
            type="button"
            disabled={!effectiveHostId || !currentPath}
            onClick={() =>
              effectiveHostId &&
              setNameModal({
                mode: "mkdir",
                hostId: effectiveHostId,
                basePath: currentPath || "/",
              })
            }
            title="新建資料夾"
            aria-label="新建資料夾"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
          >
            <FolderPlus aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          {effectiveHostId && (
            <button
              type="button"
              onClick={() => void disconnectHost(effectiveHostId)}
              title="重設 / 中斷並重新建立 SFTP 連線"
              aria-label="重設 SFTP 連線"
              className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Unplug aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="hidden"
          onChange={(e) => {
            const list = e.target.files ? Array.from(e.target.files) : [];
            if (list.length > 0 && effectiveHostId && currentPath) {
              enqueueUploads(effectiveHostId, currentPath, list, surfaceId);
            }
            e.target.value = "";
          }}
        />
        <input
          ref={folderInputRef}
          type="file"
          multiple
          webkitdirectory=""
          className="hidden"
          onChange={(e) => {
            if (e.target.files && e.target.files.length > 0 && effectiveHostId && currentPath) {
              const items = extractFolderInputFiles(e.target.files);
              if (items.length > 0) {
                enqueueUploadEntries(effectiveHostId, currentPath, items, surfaceId);
              }
            }
            e.target.value = "";
          }}
        />
      </div>

      {/* Multi-Select Batch Action Bar */}
      {effectiveHostId && selectedEntries.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-1.5 border-b border-[var(--accent)]/30 bg-[var(--accent)]/10 px-2.5 py-1.5 text-[11px]">
          <div className="flex items-center gap-1.5 font-medium text-[var(--accent)]">
            <button
              type="button"
              onClick={() => {
                if (selectedEntries.length === visibleEntries.length) {
                  setSelectedPaths(new Set());
                  setAnchorPath(null);
                } else {
                  setSelectedPaths(new Set(orderedVisiblePaths));
                  setAnchorPath(orderedVisiblePaths[0] ?? null);
                }
              }}
              title={
                selectedEntries.length === visibleEntries.length
                  ? "取消全選"
                  : "全選目前目錄"
              }
              className="rounded p-0.5 hover:bg-[var(--accent)]/15"
            >
              <CheckSquare className="h-3.5 w-3.5" />
            </button>
            <span>已選 {selectedEntries.length} 項</span>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => handleOpenTransferModal(effectiveHostId, selectedEntries)}
              title="傳送已選項目到其他主機（支援內網直傳與跳板機）"
              className="inline-flex items-center gap-1 rounded border border-[var(--accent)]/50 bg-[var(--accent)]/20 px-2 py-0.5 font-medium text-[var(--text-primary)] hover:bg-[var(--accent)]/30"
            >
              <Send className="h-3 w-3 text-[var(--accent)]" />
              傳送到主機
            </button>
            <button
              type="button"
              onClick={() => void handleBatchDownload(effectiveHostId, selectedEntries)}
              title="批次下載已選項目"
              className="inline-flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Download className="h-3 w-3" />
              下載
            </button>
            <button
              type="button"
              onClick={() =>
                setBatchDeleteEntries({
                  hostId: effectiveHostId,
                  entries: selectedEntries,
                })
              }
              title="刪除已選項目"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-1 text-[var(--status-error)] hover:bg-[var(--status-error)]/20"
            >
              <Trash2 className="h-3 w-3" />
            </button>
            <button
              type="button"
              onClick={() => {
                setSelectedPaths(new Set());
                setAnchorPath(null);
              }}
              title="取消選取 (Esc)"
              aria-label="取消選取"
              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <X className="h-3 w-3" />
            </button>
          </div>
        </div>
      )}

      {/* Directory Listing */}
      <div
        className="min-h-0 flex-1 overflow-y-auto px-1.5 py-1"
        onContextMenu={(e) => {
          if (!effectiveHostId || !currentPath || unsupported || error) return;
          e.preventDefault();
          setCtxMenu({
            kind: "empty",
            hostId: effectiveHostId,
            dirPath: currentPath,
            x: e.clientX,
            y: e.clientY,
          });
        }}
      >
        {!effectiveHostId ? (
          <div className="space-y-3 p-4 text-center text-xs leading-relaxed text-[var(--text-muted)]">
            <p>
              開啟任意 SSH 終端連線，或從「主機清單」右鍵選擇「開啟 SFTP 檔案瀏覽」即可檢視遠端檔案。
            </p>
            {mode === "sidebar" && (
              <button
                type="button"
                onClick={() => setSidebarMode("hosts")}
                className="inline-flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-1.5 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
              >
                前往主機清單
              </button>
            )}
          </div>
        ) : unsupported ? (
          <div className="m-2 space-y-2.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3.5 text-xs text-[var(--text-secondary)]">
            <div className="font-medium text-[var(--text-primary)]">
              此主機未啟用 SFTP
            </div>
            <div className="text-[11px] leading-relaxed text-[var(--text-muted)]">
              {unsupportedReason || "終端機連線可正常使用；此主機未提供 SFTP 檔案傳輸功能。"}
            </div>
            <div className="flex flex-wrap gap-2 pt-0.5">
              {mode === "sidebar" && (
                <button
                  type="button"
                  onClick={() => setSidebarMode("hosts")}
                  className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1 text-[11px] text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                >
                  切回主機清單
                </button>
              )}
              <button
                type="button"
                onClick={() => void disconnectHost(effectiveHostId)}
                className="rounded border border-[var(--border-subtle)] px-2.5 py-1 text-[11px] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                重新偵測
              </button>
            </div>
          </div>
        ) : error ? (
          <div className="m-2 space-y-2 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-3 text-xs text-[var(--status-error)]">
            <div className="font-medium">無法載入遠端目錄</div>
            <div className="font-mono-tech break-all text-[11px] opacity-90">{error}</div>
            <button
              type="button"
              onClick={() => void refresh(effectiveHostId)}
              className="rounded border border-[var(--status-error)]/50 px-2.5 py-1 text-[11px] hover:bg-[var(--status-error)]/15"
            >
              重試連線
            </button>
          </div>
        ) : (
          <div>
            {isWide && visibleEntries.length > 0 && (
              <div className="grid grid-cols-[minmax(0,1fr)_68px_74px_108px_68px] items-center gap-2 border-b border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-muted)]">
                <button
                  type="button"
                  aria-sort={sortBy === "name" ? (sortAsc ? "ascending" : "descending") : "none"}
                  onClick={() => setSort("name")}
                  className="text-left hover:text-[var(--text-primary)]"
                >
                  名稱 {sortBy === "name" ? (sortAsc ? "↑" : "↓") : ""}
                </button>
                <button
                  type="button"
                  aria-sort={sortBy === "size" ? (sortAsc ? "ascending" : "descending") : "none"}
                  onClick={() => setSort("size")}
                  className="text-right hover:text-[var(--text-primary)]"
                >
                  大小 {sortBy === "size" ? (sortAsc ? "↑" : "↓") : ""}
                </button>
                <span>權限</span>
                <button
                  type="button"
                  aria-sort={sortBy === "mod_time" ? (sortAsc ? "ascending" : "descending") : "none"}
                  onClick={() => setSort("mod_time")}
                  className="text-right hover:text-[var(--text-primary)]"
                >
                  修改時間 {sortBy === "mod_time" ? (sortAsc ? "↑" : "↓") : ""}
                </button>
                <span className="sr-only">操作</span>
              </div>
            )}

            {loading && entries.length === 0 ? (
              <div role="status" aria-live="polite" className="p-4 text-center text-xs text-[var(--text-muted)]">
                載入目錄中…
              </div>
            ) : visibleEntries.length === 0 ? (
              <div className="p-4 text-center text-xs text-[var(--text-muted)]">
                {filterQuery ? `找不到符合「${filterQuery}」的項目` : "此目錄目前沒有檔案"}
              </div>
            ) : (
              visibleEntries.map((entry) => {
                const isDirLike = entry.is_dir || entry.link_is_dir;
                const isEditing = activeEditPaths.has(entry.path);
                const isSelected = selectedPaths.has(entry.path);
                const icon = entry.is_symlink ? (
                  <Link2
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 shrink-0 ${
                      isDirLike ? "text-[var(--accent)]" : "text-[var(--status-warn)]"
                    }`}
                  />
                ) : entry.is_dir ? (
                  <FolderIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                ) : (
                  <FileIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
                );

                const handleRowKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === "Enter") {
                    e.preventDefault();
                    handleEntryDoubleClick(entry);
                  } else if (e.key === " ") {
                    e.preventDefault();
                    const toggled = toggleSelectionItem(selectedPaths, entry.path);
                    setSelectedPaths(toggled.selected);
                    setAnchorPath(toggled.anchor);
                  } else if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
                    e.preventDefault();
                    if (!effectiveHostId) return;
                    const rect = e.currentTarget.getBoundingClientRect();
                    setCtxMenu({
                      kind: "entry",
                      hostId: effectiveHostId,
                      entry,
                      x: rect.left + 24,
                      y: rect.bottom,
                    });
                  }
                };

                const selectCheckbox = (
                  <button
                    type="button"
                    tabIndex={-1}
                    onClick={(e) => {
                      e.stopPropagation();
                      const toggled = toggleSelectionItem(selectedPaths, entry.path);
                      setSelectedPaths(toggled.selected);
                      setAnchorPath(toggled.anchor);
                    }}
                    aria-label={isSelected ? `取消選取 ${entry.name}` : `選取 ${entry.name}`}
                    className={`shrink-0 rounded p-0.5 transition-opacity ${
                      isSelected
                        ? "text-[var(--accent)] opacity-100"
                        : selectedPaths.size > 0
                          ? "text-[var(--text-muted)] opacity-75 hover:opacity-100"
                          : "text-[var(--text-muted)] opacity-0 group-hover:opacity-75 hover:opacity-100"
                    }`}
                  >
                    {isSelected ? (
                      <CheckSquare aria-hidden="true" className="h-3.5 w-3.5" />
                    ) : (
                      <Square aria-hidden="true" className="h-3.5 w-3.5" />
                    )}
                  </button>
                );

                if (isWide) {
                  return (
                    <div
                      key={entry.path}
                      tabIndex={0}
                      draggable
                      onClick={(e) => handleRowClick(e, entry)}
                      onDragStart={(e) => handleEntryDragStart(e, entry)}
                      onDragEnd={handleEntryDragEnd}
                      onDoubleClick={() => handleEntryDoubleClick(entry)}
                      onKeyDown={handleRowKeyDown}
                      onContextMenu={(e) => {
                        e.preventDefault();
                        e.stopPropagation();
                        if (!effectiveHostId) return;
                        if (!selectedPaths.has(entry.path)) {
                          setSelectedPaths(new Set([entry.path]));
                          setAnchorPath(entry.path);
                        }
                        setCtxMenu({
                          kind: "entry",
                          hostId: effectiveHostId,
                          entry,
                          x: e.clientX,
                          y: e.clientY,
                        });
                      }}
                      title={
                        entry.is_symlink
                          ? `${entry.path} -> ${entry.link_target}`
                          : entry.path
                      }
                      className={`sftp-row-cv group grid cursor-pointer grid-cols-[minmax(0,1fr)_68px_74px_108px_68px] items-center gap-2 rounded px-2 py-1 text-xs select-none ${
                        isSelected
                          ? "bg-[var(--accent)]/15 ring-1 ring-inset ring-[var(--accent)]/40"
                          : "hover:bg-[var(--bg-hover)]"
                      }`}
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        {selectCheckbox}
                        {icon}
                        <span className="truncate text-[var(--text-primary)]">
                          {entry.name}
                        </span>
                      </div>
                      <span className="font-mono-tech text-right text-[11px] tabular-nums text-[var(--text-muted)]">
                        {isDirLike ? "—" : formatBytes(entry.size)}
                      </span>
                      <span className="font-mono-tech truncate text-[11px] text-[var(--text-muted)]">
                        {entry.mode}
                      </span>
                      <span className="font-mono-tech text-right text-[11px] tabular-nums text-[var(--text-muted)]">
                        {formatModTime(entry.mod_time)}
                      </span>
                      <div className="flex items-center justify-end opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100">
                        {desktopMode && !isDirLike && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              if (!effectiveHostId) return;
                              void handleExternalEdit(effectiveHostId, entry.path, entry.name);
                            }}
                            title="用外部編輯器開啟"
                            aria-label={`用外部編輯器開啟 ${entry.name}`}
                            className={`rounded p-1 hover:bg-[var(--bg-elevated)] ${
                              isEditing
                                ? "text-[var(--accent)]"
                                : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                            }`}
                          >
                            <FileEdit aria-hidden="true" className="h-3.5 w-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!effectiveHostId) return;
                            if (isDirLike) {
                              void handleDownloadZip(effectiveHostId, entry.path, entry.name);
                            } else {
                              void handleDownloadFile(effectiveHostId, entry.path, entry.name);
                            }
                          }}
                          title={isDirLike ? "打包下載 (.zip)" : "下載"}
                          aria-label={isDirLike ? `打包下載 ${entry.name}` : `下載 ${entry.name}`}
                          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
                        >
                          <Download aria-hidden="true" className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!effectiveHostId) return;
                            const rect = e.currentTarget.getBoundingClientRect();
                            setCtxMenu({
                              kind: "entry",
                              hostId: effectiveHostId,
                              entry,
                              x: rect.right,
                              y: rect.bottom,
                            });
                          }}
                          title="檔案操作"
                          aria-label={`${entry.name} 檔案操作`}
                          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
                        >
                          <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                }

                return (
                  <div
                    key={entry.path}
                    tabIndex={0}
                    draggable
                    onClick={(e) => handleRowClick(e, entry)}
                    onDragStart={(e) => handleEntryDragStart(e, entry)}
                    onDragEnd={handleEntryDragEnd}
                    onDoubleClick={() => handleEntryDoubleClick(entry)}
                    onKeyDown={handleRowKeyDown}
                    onContextMenu={(e) => {
                      e.preventDefault();
                      e.stopPropagation();
                      if (!effectiveHostId) return;
                      if (!selectedPaths.has(entry.path)) {
                        setSelectedPaths(new Set([entry.path]));
                        setAnchorPath(entry.path);
                      }
                      setCtxMenu({
                        kind: "entry",
                        hostId: effectiveHostId,
                        entry,
                        x: e.clientX,
                        y: e.clientY,
                      });
                    }}
                    title={
                      entry.is_symlink
                        ? `${entry.path} -> ${entry.link_target}`
                        : entry.path
                    }
                    className={`sftp-row-cv-narrow group flex cursor-pointer items-center justify-between gap-1.5 rounded px-2 py-1.5 select-none ${
                      isSelected
                        ? "bg-[var(--accent)]/15 ring-1 ring-inset ring-[var(--accent)]/40"
                        : "hover:bg-[var(--bg-hover)]"
                    }`}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        {selectCheckbox}
                        {icon}
                        <span className="truncate text-xs font-medium text-[var(--text-primary)]">
                          {entry.name}
                        </span>
                        {!isDirLike && (
                          <span className="font-mono-tech ml-auto shrink-0 text-[11px] tabular-nums text-[var(--text-muted)]">
                            {formatBytes(entry.size)}
                          </span>
                        )}
                      </div>
                      <div className="font-mono-tech ml-5 flex items-center gap-2 truncate text-[11px] text-[var(--text-muted)]">
                        <span>{entry.mode}</span>
                        <span className="tabular-nums">{formatModTime(entry.mod_time)}</span>
                        {entry.is_symlink && entry.link_target && (
                          <span className="truncate opacity-80">→ {entry.link_target}</span>
                        )}
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100">
                      {desktopMode && !isDirLike && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!effectiveHostId) return;
                            void handleExternalEdit(effectiveHostId, entry.path, entry.name);
                          }}
                          title="用外部編輯器開啟"
                          aria-label={`用外部編輯器開啟 ${entry.name}`}
                          className={`rounded p-1 hover:bg-[var(--bg-elevated)] ${
                            isEditing
                              ? "text-[var(--accent)]"
                              : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                          }`}
                        >
                          <FileEdit aria-hidden="true" className="h-3.5 w-3.5" />
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          if (!effectiveHostId) return;
                          if (isDirLike) {
                            void handleDownloadZip(effectiveHostId, entry.path, entry.name);
                          } else {
                            void handleDownloadFile(effectiveHostId, entry.path, entry.name);
                          }
                        }}
                        title={isDirLike ? "打包下載 (.zip)" : "下載"}
                        aria-label={isDirLike ? `打包下載 ${entry.name}` : `下載 ${entry.name}`}
                        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
                      >
                        <Download aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          if (!effectiveHostId) return;
                          const rect = e.currentTarget.getBoundingClientRect();
                          setCtxMenu({
                            kind: "entry",
                            hostId: effectiveHostId,
                            entry,
                            x: rect.right,
                            y: rect.bottom,
                          });
                        }}
                        title="檔案操作"
                        aria-label={`${entry.name} 檔案操作`}
                        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
                      >
                        <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                );
              })
            )}
          </div>
        )}
      </div>

      {/* Transfer Queue */}
      <TransferQueueBar />

      {/* Drag & Drop Upload / Remote Transfer Overlay */}
      {dragOver && effectiveHostId && currentPath && (
        <div className="pointer-events-none absolute inset-2 z-30 flex flex-col items-center justify-center rounded-md border-2 border-dashed border-[var(--accent)] bg-[var(--bg-canvas)]/90 p-4 text-center backdrop-blur-xs">
          {dragOverlayMode === "remote" ? (
            <ArrowLeftRight className="mb-2 h-6 w-6 text-[var(--accent)]" />
          ) : (
            <Upload className="mb-2 h-6 w-6 text-[var(--accent)]" />
          )}
          <div className="text-xs font-medium text-[var(--text-primary)]">
            {dragOverlayMode === "remote"
              ? "放開以透過遠端傳輸至此目錄"
              : "放開以上傳檔案或資料夾至"}
          </div>
          <div className="font-mono-tech mt-1 max-w-full truncate text-[11px] text-[var(--accent)]">
            {currentPath}
          </div>
        </div>
      )}

      {/* Context Menu */}
      {ctxMenu && (
        <div
          ref={ctxMenuRef}
          role="menu"
          aria-label="SFTP 檔案操作選單"
          style={clampMenuPosition(
            ctxMenu.x,
            ctxMenu.y,
            (paneRef.current?.ownerDocument.defaultView ?? window).innerWidth,
            (paneRef.current?.ownerDocument.defaultView ?? window).innerHeight
          )}
          className="fixed z-50 w-52 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-1 shadow-xl ring-1 ring-[var(--border-highlight)]"
        >
          {ctxMenu.kind === "empty" ? (
            <>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setNameModal({
                    mode: "touch",
                    hostId: ctxMenu.hostId,
                    basePath: ctxMenu.dirPath,
                  });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <FilePlus aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                新建空白檔案
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setNameModal({
                    mode: "mkdir",
                    hostId: ctxMenu.hostId,
                    basePath: ctxMenu.dirPath,
                  });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <FolderPlus aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                新建資料夾
              </button>
            </>
          ) : selectedPaths.has(ctxMenu.entry.path) && selectedEntries.length > 1 ? (
            <>
              <div className="px-3 py-1 text-[10px] font-medium text-[var(--text-muted)]">
                已選取 {selectedEntries.length} 個項目
              </div>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  handleOpenTransferModal(ctxMenu.hostId, selectedEntries);
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Send aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                傳送 {selectedEntries.length} 個項目到其他主機…
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleBatchDownload(ctxMenu.hostId, selectedEntries);
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                批次下載 {selectedEntries.length} 個項目…
              </button>
              <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setBatchDeleteEntries({
                    hostId: ctxMenu.hostId,
                    entries: selectedEntries,
                  });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--status-error)] hover:bg-[var(--status-error)]/15 focus:bg-[var(--status-error)]/15"
              >
                <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                刪除 {selectedEntries.length} 個項目
              </button>
            </>
          ) : (
            <>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  handleOpenTransferModal(ctxMenu.hostId, [ctxMenu.entry]);
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Send aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                傳送到其他主機…
              </button>
              <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />
              {ctxMenu.entry.is_dir || ctxMenu.entry.link_is_dir ? (
                <>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      void fetchDir(ctxMenu.hostId, ctxMenu.entry.path);
                      setCtxMenu(null);
                    }}
                    className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
                  >
                    <FolderIcon aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                    開啟目錄
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      void handleDownloadZip(ctxMenu.hostId, ctxMenu.entry.path, ctxMenu.entry.name);
                      setCtxMenu(null);
                    }}
                    className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
                  >
                    <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                    打包下載 (.zip)
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      handleCdInTerminal(ctxMenu.entry.path);
                      setCtxMenu(null);
                    }}
                    className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
                  >
                    <Terminal aria-hidden="true" className="h-3.5 w-3.5 text-[var(--status-active)]" />
                    在終端 cd 至此目錄
                  </button>
                </>
              ) : (
                <>
                  {desktopMode && (
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        void handleExternalEdit(ctxMenu.hostId, ctxMenu.entry.path, ctxMenu.entry.name);
                        setCtxMenu(null);
                      }}
                      className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
                    >
                      <FileEdit aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                      用外部編輯器開啟
                    </button>
                  )}
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      void handleDownloadFile(ctxMenu.hostId, ctxMenu.entry.path, ctxMenu.entry.name);
                      setCtxMenu(null);
                    }}
                    className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
                  >
                    <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                    下載檔案
                  </button>
                </>
              )}

              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleCopyPath(ctxMenu.entry.path);
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Copy aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                複製遠端路徑
              </button>

              <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />

              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setChmodEntry({ hostId: ctxMenu.hostId, entry: ctxMenu.entry });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Shield aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                修改權限 (Chmod)
              </button>

              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setNameModal({
                    mode: "rename",
                    hostId: ctxMenu.hostId,
                    basePath: parentPosixPath(ctxMenu.entry.path),
                    entry: ctxMenu.entry,
                  });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
              >
                <Pencil aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                重新命名 / 移動
              </button>

              <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />

              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setDeleteEntry({ hostId: ctxMenu.hostId, entry: ctxMenu.entry });
                  setCtxMenu(null);
                }}
                className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--status-error)] hover:bg-[var(--status-error)]/15 focus:bg-[var(--status-error)]/15"
              >
                <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                刪除
              </button>
            </>
          )}
        </div>
      )}

      {/* Modals */}
      <UploadConflictModal
        open={isMyConflict}
        fileName={conflictPrompt?.fileName ?? ""}
        dir={conflictPrompt?.dir ?? ""}
        remainingCount={conflictPrompt?.remainingCount ?? 0}
        onResolve={resolveConflict}
      />

      <NameInputModal
        open={Boolean(nameModal)}
        mode={nameModal?.mode ?? "mkdir"}
        initialValue={nameModal?.mode === "rename" ? (nameModal.entry?.name ?? "") : ""}
        onClose={() => setNameModal(null)}
        onSubmit={async (val) => {
          if (!nameModal) return;
          const { mode: opMode, hostId: targetHostId, basePath, entry } = nameModal;
          if (opMode === "mkdir") {
            const target = joinPosixPath(basePath || "/", val);
            await api.sftp.mkdir(targetHostId, target, true);
            onNotice("success", "已建立資料夾", target);
          } else if (opMode === "touch") {
            const target = joinPosixPath(basePath || "/", val);
            await api.sftp.touch(targetHostId, target);
            onNotice("success", "已建立空白檔案", target);
          } else if (entry) {
            const target = joinPosixPath(parentPosixPath(entry.path), val);
            await api.sftp.rename(targetHostId, entry.path, target);
            onNotice("success", "已重新命名", target);
          }
          await useSftpStore.getState().refresh(targetHostId);
        }}
      />

      <ChmodModal
        open={Boolean(chmodEntry)}
        targetPath={chmodEntry?.entry.path ?? ""}
        initialMode={chmodEntry?.entry.mode_octal ?? "0644"}
        onClose={() => setChmodEntry(null)}
        onSubmit={async (modeVal) => {
          if (!chmodEntry) return;
          const { hostId: targetHostId, entry } = chmodEntry;
          await api.sftp.chmod(targetHostId, entry.path, modeVal);
          onNotice("success", `已更新權限 (${modeVal})`, entry.path);
          await useSftpStore.getState().refresh(targetHostId);
        }}
      />

      <ConfirmDeleteModal
        open={Boolean(deleteEntry)}
        targetPath={deleteEntry?.entry.path ?? ""}
        isDir={Boolean(deleteEntry?.entry.is_dir)}
        isSymlink={Boolean(deleteEntry?.entry.is_symlink)}
        onClose={() => setDeleteEntry(null)}
        onConfirm={async () => {
          if (!deleteEntry) return;
          const { hostId: targetHostId, entry } = deleteEntry;
          const recursive = entry.is_dir && !entry.is_symlink;
          await api.sftp.remove(targetHostId, entry.path, recursive);
          onNotice("info", "已刪除遠端項目", entry.path);
          await useSftpStore.getState().refresh(targetHostId);
        }}
      />

      <ConfirmActionModal
        open={Boolean(batchDeleteEntries)}
        title="批次刪除遠端項目"
        description={`確定要永久刪除已選取的 ${batchDeleteEntries?.entries.length ?? 0} 個遠端項目嗎？`}
        targetLabel={
          batchDeleteEntries
            ? batchDeleteEntries.entries
                .slice(0, 5)
                .map((e) => e.name)
                .join(", ") +
              (batchDeleteEntries.entries.length > 5
                ? ` 等 ${batchDeleteEntries.entries.length} 項`
                : "")
            : ""
        }
        warning="包含的資料夾將會遞迴刪除，此操作無法復原。"
        confirmLabel="確定刪除"
        confirmingLabel="刪除中…"
        onClose={() => setBatchDeleteEntries(null)}
        onConfirm={async () => {
          if (!batchDeleteEntries) return;
          const { hostId: targetHostId, entries: targets } = batchDeleteEntries;
          for (const entry of targets) {
            const recursive = entry.is_dir && !entry.is_symlink;
            await api.sftp.remove(targetHostId, entry.path, recursive);
          }
          setSelectedPaths(new Set());
          setAnchorPath(null);
          onNotice("info", `已刪除 ${targets.length} 個遠端項目`);
          await useSftpStore.getState().refresh(targetHostId);
        }}
      />

      <RemoteTransferModal
        open={Boolean(transferModal)}
        sourceHostId={transferModal?.sourceHostId ?? ""}
        items={transferModal?.items ?? []}
        initialDestHostId={transferModal?.initialDestHostId}
        initialDestDir={transferModal?.initialDestDir}
        onClose={() => setTransferModal(null)}
        onStarted={(label, routeLabel) => {
          setSelectedPaths(new Set());
          setAnchorPath(null);
          onNotice("info", `已開始遠端傳輸：${label}`, routeLabel);
        }}
      />
    </div>
  );
}
