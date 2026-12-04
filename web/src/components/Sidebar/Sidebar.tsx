import { useEffect, useRef, useState } from "react";
import {
  FileEdit,
  FolderOpen,
  FolderPlus,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  RotateCcw,
  Search,
  Server,
  Settings2,
  Upload,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import type { Folder, SSHHost } from "../../api/types";
import {
  getRuntimeConfig,
  isDesktop,
  openDataDir,
  pickExternalEditor,
} from "../../runtime/desktop";
import { useEditStore } from "../../stores/editStore";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSftpStore } from "../../stores/sftpStore";
import { HostContextMenu } from "./HostContextMenu";
import { HostTree } from "./HostTree";
import { SftpPane } from "./SftpPane";
import { ConfirmActionModal } from "../Modals/ConfirmActionModal";

export interface ToastNotice {
  id: number;
  kind: "success" | "error" | "info";
  title: string;
  detail?: string;
}

interface SidebarProps {
  collapsed: boolean;
  onToggleCollapse: () => void;
  onConnectHost: (host: SSHHost) => void;
  onOpenRdpTab: (host: SSHHost, promptCredentials?: boolean) => void;
  onOpenVncTab: (host: SSHHost) => void;
  onOpenSftp: (host: SSHHost) => void;
  onNewHost: () => void;
  onEditHost: (host: SSHHost) => void;
  onDuplicateHost: (host: SSHHost) => void;
  onNewFolder: () => void;
  onEditFolder: (folder: Folder) => void;
  onOpenManage: () => void;
  onHostDeleted?: (hostId: string) => void;
}

export function Sidebar({
  collapsed,
  onToggleCollapse,
  onConnectHost,
  onOpenRdpTab,
  onOpenVncTab,
  onOpenSftp,
  onNewHost,
  onEditHost,
  onDuplicateHost,
  onNewFolder,
  onEditFolder,
  onOpenManage,
  onHostDeleted,
}: SidebarProps) {
  const folders = useInventoryStore((s) => s.folders);
  const hosts = useInventoryStore((s) => s.hosts);
  const inventoryLoading = useInventoryStore((s) => s.loading);
  const inventoryError = useInventoryStore((s) => s.error);
  const fetchAllInventory = useInventoryStore((s) => s.fetchAll);
  const deleteHost = useInventoryStore((s) => s.deleteHost);
  const editSessions = useEditStore((s) => s.sessions);
  const editorCmd = useEditStore((s) => s.editorCmd);
  const doubleClickToEdit = useEditStore((s) => s.doubleClickToEdit);
  const setEditorCmd = useEditStore((s) => s.setEditorCmd);
  const setDoubleClickToEdit = useEditStore((s) => s.setDoubleClickToEdit);
  const syncEditSession = useEditStore((s) => s.syncSession);
  const setEditAutoSync = useEditStore((s) => s.setAutoSync);
  const reloadEditSession = useEditStore((s) => s.reloadSession);
  const closeEditSession = useEditStore((s) => s.closeSession);
  const [editorSettingsOpen, setEditorSettingsOpen] = useState(false);
  const runtimeCfg = getRuntimeConfig();
  const desktopMode = isDesktop();
  const sidebarMode = useSftpStore((s) => s.sidebarMode);
  const currentWidth = useSftpStore((s) => s.sidebarWidth);
  const activeHostId = useSftpStore((s) => s.activeHostId);
  const setSidebarMode = useSftpStore((s) => s.setSidebarMode);
  const setSidebarWidth = useSftpStore((s) => s.setSidebarWidth);

  const [query, setQuery] = useState("");
  const [testingHostId, setTestingHostId] = useState<string | null>(null);
  const [toast, setToast] = useState<ToastNotice | null>(null);
  const [resizing, setResizing] = useState(false);
  const [ctxMenu, setCtxMenu] = useState<{
    host: SSHHost | null;
    x: number;
    y: number;
  }>({ host: null, x: 0, y: 0 });
  const [pendingDeleteHost, setPendingDeleteHost] = useState<SSHHost | null>(null);

  const resizeCleanupRef = useRef<(() => void) | null>(null);
  const toastTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      resizeCleanupRef.current?.();
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current);
      }
      useRdpStore.getState().setOcclusionReason("menu", false);
      useRdpStore.getState().setOcclusionReason("sidebarResize", false);
    };
  }, []);

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason("menu", ctxMenu.host !== null || pendingDeleteHost !== null);
  }, [ctxMenu.host, pendingDeleteHost]);

  function startResize(e: React.MouseEvent) {
    e.preventDefault();
    const startX = e.clientX;
    const startWidth = currentWidth;
    setResizing(true);
    useRdpStore.getState().setOcclusionReason("sidebarResize", true);

    function onMouseMove(ev: MouseEvent) {
      const delta = ev.clientX - startX;
      setSidebarWidth(startWidth + delta);
    }

    function cleanup() {
      setResizing(false);
      useRdpStore.getState().setOcclusionReason("sidebarResize", false);
      window.removeEventListener("mousemove", onMouseMove);
      window.removeEventListener("mouseup", cleanup);
      resizeCleanupRef.current = null;
    }

    resizeCleanupRef.current?.();
    resizeCleanupRef.current = cleanup;
    window.addEventListener("mousemove", onMouseMove);
    window.addEventListener("mouseup", cleanup);
  }

  function showToast(kind: ToastNotice["kind"], title: string, detail?: string) {
    const id = Date.now();
    setToast({ id, kind, title, detail });
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current);
    }
    toastTimerRef.current = window.setTimeout(() => {
      toastTimerRef.current = null;
      setToast((cur) => (cur?.id === id ? null : cur));
    }, 5000);
  }

  async function handleTestHost(host: SSHHost) {
    setTestingHostId(host.id);
    showToast("info", `正在測試 ${host.name}…`, `${host.address}:${host.port}`);
    try {
      const res = await api.testHost(host.id);
      if (res.reachable) {
        showToast(
          "success",
          `${host.name} 連線成功 (${res.dial_ms} ms)`,
          res.server_banner || "SSH handshake ok"
        );
      } else {
        showToast(
          "error",
          `${host.name} 連線失敗 (${res.dial_ms} ms)`,
          res.error
        );
      }
    } catch (err) {
      showToast(
        "error",
        `${host.name} 測試失敗`,
        err instanceof Error ? err.message : "未知錯誤"
      );
    } finally {
      setTestingHostId(null);
    }
  }

  async function handleCopyAddress(host: SSHHost) {
    try {
      await navigator.clipboard.writeText(host.address);
      showToast("success", "已複製位址", host.address);
    } catch {
      showToast("error", "複製失敗", "瀏覽器未授權剪貼簿存取");
    }
  }

  // Host deletion is confirmed via ConfirmActionModal inline before invoking deleteHost.

  function handleActivateHost(host: SSHHost) {
    const proto = host.protocol ?? "ssh";
    if (proto === "rdp") {
      onOpenRdpTab(host, false);
      return;
    }
    if (proto === "vnc") {
      onOpenVncTab(host);
      return;
    }
    onConnectHost(host);
  }

  if (collapsed) {
    return (
      <aside
        aria-label="側邊欄"
        className="flex w-10 shrink-0 flex-col items-center gap-2 border-r border-[var(--border-subtle)] bg-[var(--bg-surface)] py-2"
      >
        <button
          type="button"
          onClick={onToggleCollapse}
          title="展開側邊欄"
          aria-label="展開側邊欄"
          className="rounded p-1.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        >
          <PanelLeftOpen aria-hidden="true" className="h-4 w-4" />
        </button>

        <div className="w-5 border-t border-[var(--border-subtle)]" />

        <button
          type="button"
          onClick={() => {
            setSidebarMode("hosts");
            onToggleCollapse();
          }}
          title="主機清單"
          aria-label="切換至主機清單"
          className={`rounded p-1.5 ${
            sidebarMode === "hosts"
              ? "bg-[var(--bg-elevated)] text-[var(--accent)]"
              : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          }`}
        >
          <Server aria-hidden="true" className="h-4 w-4" />
        </button>

        <button
          type="button"
          onClick={() => {
            setSidebarMode("sftp");
            onToggleCollapse();
          }}
          title="SFTP 檔案管理"
          aria-label="切換至 SFTP 檔案管理"
          className={`relative rounded p-1.5 ${
            sidebarMode === "sftp"
              ? "bg-[var(--bg-elevated)] text-[var(--accent)]"
              : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          }`}
        >
          <FolderOpen aria-hidden="true" className="h-4 w-4" />
          {activeHostId && (
            <span
              aria-hidden="true"
              className="absolute top-1 right-1 h-1.5 w-1.5 rounded-full bg-[var(--status-active)]"
            />
          )}
        </button>
      </aside>
    );
  }

  return (
    <aside
      aria-label="側邊欄"
      style={{ width: `${currentWidth}px` }}
      className={`relative flex shrink-0 flex-col border-r border-[var(--border-subtle)] bg-[var(--bg-surface)] ${
        resizing ? "select-none" : ""
      }`}
    >
      {/* Top Bar with Dual-Mode Switcher */}
      <div className="flex h-11 items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-2.5">
        <div
          role="tablist"
          aria-label="側邊欄模式"
          className="flex min-w-0 flex-1 items-center rounded bg-[var(--bg-canvas)] p-0.5 text-xs"
        >
          <button
            type="button"
            role="tab"
            aria-selected={sidebarMode === "hosts"}
            onClick={() => setSidebarMode("hosts")}
            className={`flex flex-1 items-center justify-center gap-1.5 rounded py-1 font-medium transition-colors ${
              sidebarMode === "hosts"
                ? "bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs"
                : "text-[var(--text-muted)] hover:text-[var(--text-secondary)]"
            }`}
          >
            <Server aria-hidden="true" className="h-3.5 w-3.5" />
            <span>主機清單</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={sidebarMode === "sftp"}
            onClick={() => setSidebarMode("sftp")}
            className={`flex flex-1 items-center justify-center gap-1.5 rounded py-1 font-medium transition-colors ${
              sidebarMode === "sftp"
                ? "bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs"
                : "text-[var(--text-muted)] hover:text-[var(--text-secondary)]"
            }`}
          >
            <FolderOpen aria-hidden="true" className="h-3.5 w-3.5" />
            <span>SFTP</span>
            {activeHostId && (
              <span
                aria-hidden="true"
                className="h-1.5 w-1.5 rounded-full bg-[var(--status-active)]"
              />
            )}
          </button>
        </div>

        <button
          type="button"
          onClick={onToggleCollapse}
          title="收合側邊欄"
          aria-label="收合側邊欄"
          className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        >
          <PanelLeftClose aria-hidden="true" className="h-4 w-4" />
        </button>
      </div>

      <div
        className={
          sidebarMode === "hosts" ? "flex min-h-0 flex-1 flex-col" : "hidden"
        }
      >
        {/* Search + Actions */}
        <div className="space-y-2 border-b border-[var(--border-subtle)] p-2.5">
          <div className="relative flex items-center">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-[var(--text-muted)]"
            />
            <input
              type="text"
              name="host-search"
              aria-label="搜尋主機"
              autoComplete="off"
              spellCheck={false}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜尋名稱 / IP / tag…"
              className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] py-1.5 pr-7 pl-8 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
            />
            {query && (
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label="清除搜尋"
                className="absolute right-2 rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                <X aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            )}
          </div>

          <div className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={onNewHost}
              className="flex flex-1 items-center justify-center gap-1 rounded bg-[var(--accent)] px-2 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              新增主機
            </button>
            <button
              type="button"
              onClick={onNewFolder}
              title="新增資料夾"
              aria-label="新增資料夾"
              className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <FolderPlus aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={onOpenManage}
              title="憑證與備份管理"
              className="flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Settings2 aria-hidden="true" className="h-3.5 w-3.5" />
              管理
            </button>
          </div>
        </div>

        {/* Host Tree */}
        <div className="flex-1 overflow-y-auto">
          {inventoryError ? (
            <div className="m-3 space-y-2 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-3 text-xs text-[var(--text-primary)]">
              <div className="font-medium text-[var(--status-error)]">
                無法載入主機清單
              </div>
              <div className="break-all text-[11px] text-[var(--text-muted)]">
                {inventoryError}
              </div>
              <button
                type="button"
                onClick={() => void fetchAllInventory()}
                className="rounded bg-[var(--bg-elevated)] px-2.5 py-1 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
              >
                重新載入
              </button>
            </div>
          ) : inventoryLoading && hosts.length === 0 && folders.length === 0 ? (
            <div className="flex items-center justify-center gap-2 py-10 text-xs text-[var(--text-muted)]">
              <div className="h-4 w-4 animate-spin motion-reduce:animate-none rounded-full border-2 border-[var(--accent)] border-t-transparent" />
              <span>載入主機清單中…</span>
            </div>
          ) : (
            <HostTree
              folders={folders}
              hosts={hosts}
              query={query}
              testingHostId={testingHostId}
              onConnectHost={handleActivateHost}
              onNewHost={onNewHost}
              onEditFolder={onEditFolder}
              onOpenContextMenu={(host, x, y) => setCtxMenu({ host, x, y })}
              onError={(title, detail) => showToast("error", title, detail)}
            />
          )}
        </div>
      </div>

      {sidebarMode === "sftp" && (
        <SftpPane
          surfaceId="sidebar"
          mode="sidebar"
          width={currentWidth}
          onOpenTerminal={onConnectHost}
          onNotice={showToast}
        />
      )}

      {/* Inline Toast for test/SFTP feedback */}
      {toast && (
        <div
          role={toast.kind === "error" ? "alert" : "status"}
          aria-live={toast.kind === "error" ? "assertive" : "polite"}
          className={`m-2 rounded border px-2.5 py-2 text-xs shadow-lg ${
            toast.kind === "success"
              ? "border-[var(--status-active)]/40 bg-[var(--status-active)]/10 text-[var(--text-primary)]"
              : toast.kind === "error"
                ? "border-[var(--status-error)]/40 bg-[var(--status-error)]/10 text-[var(--status-error)]"
                : "border-[var(--border-strong)] bg-[var(--bg-elevated)] text-[var(--text-primary)]"
          }`}
        >
          <div className="flex items-start justify-between gap-2 font-medium">
            <span>{toast.title}</span>
            <button
              type="button"
              onClick={() => setToast(null)}
              aria-label="關閉通知"
              className="rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
            >
              <X aria-hidden="true" className="h-3 w-3" />
            </button>
          </div>
          {toast.detail && (
            <div className="font-mono-tech mt-0.5 break-all text-[11px] opacity-85">
              {toast.detail}
            </div>
          )}
        </div>
      )}

      {/* Active External Edit Sessions Bar (hidden when empty) */}
      {desktopMode && editSessions.length > 0 && (
        <div className="border-t border-[var(--border-subtle)] bg-[var(--bg-canvas)]/70 px-2.5 py-1.5">
          <div className="mb-1 flex items-center justify-between text-[11px] font-medium text-[var(--accent)]">
            <span className="flex items-center gap-1">
              <FileEdit aria-hidden="true" className="h-3 w-3" />
              外部編輯監控中 ({editSessions.length})
            </span>
          </div>
          <div className="max-h-36 space-y-1 overflow-y-auto">
            {editSessions.map((s) => {
              const isPending = s.status === "pending";
              const isConflict = s.status === "conflict";
              const isError = s.status === "error";
              const isSyncing = s.status === "syncing";
              const badgeColor = isConflict || isError
                ? "text-[var(--status-error)]"
                : isPending
                  ? "text-[var(--status-warn)]"
                  : isSyncing
                    ? "text-[var(--accent)]"
                    : "text-[var(--status-active)]";
              const statusLabel =
                isConflict
                  ? "衝突"
                  : isError
                    ? "失敗"
                    : isPending
                      ? "待上傳"
                      : isSyncing
                        ? "上傳中"
                        : s.status === "synced"
                          ? `已同步 (${s.sync_count})`
                          : "監控中";
              return (
                <div
                  key={s.id}
                  className="rounded bg-[var(--bg-elevated)] px-2 py-1 text-[11px]"
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate font-medium text-[var(--text-primary)]" title={`${s.host_name}:${s.remote_path}`}>
                          {s.file_name}
                        </span>
                        <span className={`shrink-0 text-[11px] font-medium ${badgeColor}`}>
                          {statusLabel}
                        </span>
                      </div>
                      <div className="truncate text-[11px] text-[var(--text-muted)]">
                        {s.host_name}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-0.5">
                      {(isPending || isConflict || isError) && (
                        <button
                          type="button"
                          onClick={() => {
                            void syncEditSession(s.id, isConflict).catch((err) => {
                              showToast("error", `上傳失敗：${s.file_name}`, err instanceof Error ? err.message : "操作失敗");
                            });
                          }}
                          title={isConflict ? "強制覆蓋遠端" : "確認上傳至遠端"}
                          aria-label={isConflict ? `強制覆蓋遠端 ${s.file_name}` : `確認上傳 ${s.file_name}`}
                          className="rounded p-0.5 text-[var(--accent)] hover:bg-[var(--accent)]/15"
                        >
                          <Upload aria-hidden="true" className="h-3 w-3" />
                        </button>
                      )}
                      {(isPending || isConflict) && (
                        <button
                          type="button"
                          onClick={() => {
                            void reloadEditSession(s.id).catch((err) => {
                              showToast("error", `重載失敗：${s.file_name}`, err instanceof Error ? err.message : "操作失敗");
                            });
                          }}
                          title="放棄本機變更並重載遠端"
                          aria-label={`放棄本機變更並重載 ${s.file_name}`}
                          className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                        >
                          <RotateCcw aria-hidden="true" className="h-3 w-3" />
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => {
                          void closeEditSession(s.id).catch(() => {});
                        }}
                        title="停止監控並清理暫存檔"
                        aria-label={`停止監控 ${s.file_name}`}
                        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--status-error)]/15 hover:text-[var(--status-error)]"
                      >
                        <X aria-hidden="true" className="h-3 w-3" />
                      </button>
                    </div>
                  </div>
                  <div className="mt-0.5 flex items-center justify-between text-[11px] text-[var(--text-muted)]">
                    <label className="flex cursor-pointer items-center gap-1">
                      <input
                        type="checkbox"
                        checked={s.auto_sync}
                        onChange={(e) => {
                          void setEditAutoSync(s.id, e.target.checked).catch((err) => {
                            showToast(
                              "error",
                              `切換自動同步失敗：${s.file_name}`,
                              err instanceof Error ? err.message : "操作失敗"
                            );
                          });
                        }}
                        className="accent-[var(--accent)]"
                      />
                      自動同步
                    </label>
                    {s.last_error && (
                      <span className="max-w-[140px] truncate text-[var(--status-error)]" title={s.last_error}>
                        {s.last_error}
                      </span>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {/* Desktop Data Directory & External Editor Prefs Footer */}
      {desktopMode && (
        <div className="border-t border-[var(--border-subtle)] bg-[var(--bg-canvas)]/50 px-2.5 py-1.5 text-[11px] text-[var(--text-muted)]">
          {editorSettingsOpen && (
            <div className="mb-2 space-y-1.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-2 text-[11px]">
              <div className="flex items-center justify-between font-medium text-[var(--text-primary)]">
                <span>外部編輯器偏好設定</span>
                <button
                  type="button"
                  onClick={() => setEditorSettingsOpen(false)}
                  aria-label="關閉外部編輯器偏好設定"
                  className="rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                >
                  <X aria-hidden="true" className="h-3 w-3" />
                </button>
              </div>
              <div className="flex items-center gap-1">
                <span className="font-mono-tech min-w-0 flex-1 truncate text-[11px] text-[var(--text-secondary)]" title={editorCmd || "系統預設關聯程式"}>
                  {editorCmd || "系統預設關聯程式"}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    void pickExternalEditor()
                      .then((picked) => {
                        if (picked) {
                          setEditorCmd(picked);
                          showToast("success", "已更新外部編輯器", picked);
                        }
                      })
                      .catch((err) => {
                        showToast("error", "選擇編輯器失敗", err instanceof Error ? err.message : String(err));
                      });
                  }}
                  className="shrink-0 rounded border border-[var(--border-subtle)] px-1.5 py-0.5 text-[11px] text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                >
                  選擇程式
                </button>
                {editorCmd && (
                  <button
                    type="button"
                    onClick={() => setEditorCmd("")}
                    className="shrink-0 rounded px-1 py-0.5 text-[11px] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  >
                    重設
                  </button>
                )}
              </div>
              <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-[var(--text-secondary)]">
                <input
                  type="checkbox"
                  checked={doubleClickToEdit}
                  onChange={(e) => setDoubleClickToEdit(e.target.checked)}
                  className="accent-[var(--accent)]"
                />
                SFTP 雙擊一般檔案改用外部編輯器開啟
              </label>
            </div>
          )}
          <div className="flex items-center justify-between gap-1">
            <span className="truncate" title={runtimeCfg.dataDir}>
              {runtimeCfg.isPortable ? "Portable" : "Desktop"}
              {runtimeCfg.version ? ` · v${runtimeCfg.version}` : ""}
            </span>
            <div className="flex shrink-0 items-center gap-1">
              <button
                type="button"
                onClick={() => setEditorSettingsOpen((v) => !v)}
                title="外部編輯器偏好設定"
                aria-label="外部編輯器偏好設定"
                aria-expanded={editorSettingsOpen}
                className={`rounded p-1 hover:bg-[var(--bg-hover)] ${
                  editorSettingsOpen ? "text-[var(--accent)]" : "text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
                }`}
              >
                <FileEdit aria-hidden="true" className="h-3 w-3" />
              </button>
              <button
                type="button"
                onClick={() => {
                  void openDataDir().catch((err) => {
                    showToast(
                      "error",
                      "無法開啟資料目錄",
                      err instanceof Error ? err.message : String(err)
                    );
                  });
                }}
                title={runtimeCfg.dataDir || "開啟資料目錄"}
                className="flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <FolderOpen aria-hidden="true" className="h-3 w-3" />
                資料目錄
              </button>
            </div>
          </div>
        </div>
      )}

      <HostContextMenu
        host={ctxMenu.host}
        x={ctxMenu.x}
        y={ctxMenu.y}
        onClose={() => setCtxMenu({ host: null, x: 0, y: 0 })}
        onConnect={handleActivateHost}
        onOpenTerminal={onConnectHost}
        onOpenEmbeddedRdp={(h, promptCreds) => onOpenRdpTab(h, promptCreds)}
        onOpenVncTab={onOpenVncTab}
        onOpenSftp={onOpenSftp}
        onTest={handleTestHost}
        onEdit={onEditHost}
        onDuplicate={onDuplicateHost}
        onCopyAddress={handleCopyAddress}
        onDelete={(h) => setPendingDeleteHost(h)}
      />

      <ConfirmActionModal
        open={pendingDeleteHost !== null}
        title="確認刪除主機"
        description="刪除後無法復原，將會關閉此主機進行中的連線並移除主機設定。"
        targetLabel={
          pendingDeleteHost
            ? `${pendingDeleteHost.name} (${pendingDeleteHost.address}:${pendingDeleteHost.port})`
            : undefined
        }
        confirmLabel="刪除主機"
        confirmingLabel="刪除中…"
        onClose={() => setPendingDeleteHost(null)}
        onConfirm={async () => {
          if (!pendingDeleteHost) return;
          const target = pendingDeleteHost;
          await deleteHost(target.id);
          useSftpStore.getState().clearHostState(target.id);
          onHostDeleted?.(target.id);
          showToast("info", `已刪除主機 ${target.name}`);
        }}
      />

      {/* Right-Edge Resize Handle */}
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label="調整側邊欄寬度"
        aria-valuemin={260}
        aria-valuemax={560}
        aria-valuenow={currentWidth}
        tabIndex={0}
        onMouseDown={startResize}
        onKeyDown={(e) => {
          if (e.key === "ArrowLeft") {
            e.preventDefault();
            setSidebarWidth(currentWidth - 16);
          } else if (e.key === "ArrowRight") {
            e.preventDefault();
            setSidebarWidth(currentWidth + 16);
          }
        }}
        title="拖曳或使用左右方向鍵調整側邊欄寬度"
        className="group/resize absolute top-0 -right-1 bottom-0 z-20 flex w-2.5 cursor-col-resize justify-center focus-visible:outline-none"
      >
        <div
          className={`h-full w-0.5 transition-colors group-hover/resize:bg-[var(--accent)]/60 group-focus-visible/resize:bg-[var(--accent)] ${
            resizing ? "bg-[var(--accent)]" : ""
          }`}
        />
      </div>
    </aside>
  );
}
