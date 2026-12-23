import { useEffect, useState } from "react";
import { AlertTriangle, FileEdit, RotateCcw, Upload, X } from "lucide-react";
import { useEditStore } from "../../stores/editStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSftpStore } from "../../stores/sftpStore";

function formatByteSize(bytes: number): string {
  const abs = Math.abs(bytes);
  if (abs < 1024) return `${bytes} B`;
  if (abs < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatDelta(localSize: number, remoteSize: number): string {
  const delta = localSize - remoteSize;
  const sizeStr = formatByteSize(localSize);
  if (delta === 0) return sizeStr;
  const sign = delta > 0 ? "+" : "-";
  return `${sizeStr} (${sign}${formatByteSize(Math.abs(delta))})`;
}

interface EditSyncToastProps {
  sidebarCollapsed?: boolean;
  isPopout?: boolean;
  rdpPanelId?: string;
}

export function EditSyncToast({
  sidebarCollapsed = false,
  isPopout = false,
  rdpPanelId,
}: EditSyncToastProps) {
  const sessions = useEditStore((s) => s.sessions);
  const dismissedIds = useEditStore((s) => s.dismissedIds);
  const syncSession = useEditStore((s) => s.syncSession);
  const setAutoSync = useEditStore((s) => s.setAutoSync);
  const reloadSession = useEditStore((s) => s.reloadSession);
  const dismissToast = useEditStore((s) => s.dismissToast);
  const sidebarWidth = useSftpStore((s) => s.sidebarWidth);
  const hasVisibleEmbedRdp = useRdpStore((s) => {
    if (rdpPanelId) return true;
    return Object.entries(s.embedPanels).some(
      ([id, p]) =>
        (p.state === "connecting" ||
          p.state === "connected" ||
          p.state === "active") &&
        Boolean(s.embedVisiblePanels[id])
    );
  });

  const [busyId, setBusyId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<Record<string, string>>({});

  const visible = sessions.filter(
    (s) =>
      (s.status === "pending" || s.status === "conflict") &&
      !dismissedIds[s.id]
  );

  const dockInSidebar = !isPopout && hasVisibleEmbedRdp && !sidebarCollapsed;
  const shouldOcclude =
    visible.length > 0 && hasVisibleEmbedRdp && !dockInSidebar;

  useEffect(() => {
    if (rdpPanelId) {
      useRdpStore
        .getState()
        .setPanelOcclusionReason(rdpPanelId, "editSyncToast", shouldOcclude);
      return () => {
        useRdpStore
          .getState()
          .setPanelOcclusionReason(rdpPanelId, "editSyncToast", false);
      };
    }
    if (isPopout) return;
    useRdpStore.getState().setOcclusionReason("editSyncToast", shouldOcclude);
    return () => {
      useRdpStore.getState().setOcclusionReason("editSyncToast", false);
    };
  }, [isPopout, rdpPanelId, shouldOcclude]);

  if (visible.length === 0) return null;

  return (
    <div
      role="region"
      aria-label="外部編輯同步通知"
      aria-live="polite"
      style={
        dockInSidebar
          ? { width: `${Math.max(244, sidebarWidth - 16)}px` }
          : undefined
      }
      className={
        dockInSidebar
          ? "pointer-events-none fixed bottom-2 left-2 z-50 flex max-w-[calc(100vw-1rem)] flex-col gap-2"
          : "pointer-events-none fixed right-4 bottom-4 z-50 flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-2"
      }
    >
      {visible.map((s) => {
        const isConflict = s.status === "conflict";
        const busy = busyId === s.id;
        return (
          <div
            key={s.id}
            className={`pointer-events-auto rounded-lg border p-3 shadow-2xl ring-1 ring-[var(--border-highlight)] backdrop-blur-sm ${
              isConflict
                ? "border-[var(--status-error)]/70 bg-[var(--bg-surface)]/95"
                : "border-[var(--accent)]/60 bg-[var(--bg-surface)]/95"
            }`}
          >
            <div className="flex items-start justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                {isConflict ? (
                  <AlertTriangle aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--status-error)]" />
                ) : (
                  <FileEdit aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                )}
                <div className="min-w-0">
                  <div className="truncate text-xs font-semibold text-[var(--text-primary)]">
                    {isConflict
                      ? "遠端檔案衝突：請確認操作"
                      : s.editor_closed
                        ? "偵測到未同步變更（編輯器已關閉）"
                        : "偵測到外部編輯存檔"}
                  </div>
                  <div
                    className="font-mono-tech truncate text-[11px] text-[var(--text-secondary)]"
                    title={`${s.host_name}:${s.remote_path}`}
                  >
                    {s.host_name}:{s.remote_path}
                  </div>
                </div>
              </div>
              <button
                type="button"
                onClick={() => dismissToast(s.id)}
                title="稍後處理（保留待上傳狀態）"
                aria-label="稍後處理"
                className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <X aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            </div>

            <div className="mt-1.5 flex items-center justify-between text-[11px] text-[var(--text-muted)]">
              <span className="tabular-nums">本機大小：{formatDelta(s.local_size, s.remote_size)}</span>
              <label className="flex cursor-pointer items-center gap-1 text-[var(--text-secondary)]">
                <input
                  type="checkbox"
                  checked={s.auto_sync}
                  disabled={busy}
                  onChange={(e) => {
                    setActionError((prev) => ({ ...prev, [s.id]: "" }));
                    void setAutoSync(s.id, e.target.checked).catch((err) => {
                      setActionError((prev) => ({
                        ...prev,
                        [s.id]: err instanceof Error ? err.message : "切換自動同步失敗",
                      }));
                    });
                  }}
                  className="accent-[var(--accent)]"
                />
                本次自動同步
              </label>
            </div>

            {(isConflict || actionError[s.id]) && (
              <div
                role="alert"
                className="mt-1.5 rounded bg-[var(--status-error)]/10 px-2 py-1 text-[11px] text-[var(--status-error)]"
              >
                {actionError[s.id] || s.last_error || "遠端檔案已被其他程序修改"}
              </div>
            )}

            <div className="mt-2.5 flex flex-wrap items-center justify-end gap-1.5">
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  setBusyId(s.id);
                  setActionError((prev) => ({ ...prev, [s.id]: "" }));
                  void reloadSession(s.id)
                    .catch((err) => {
                      setActionError((prev) => ({
                        ...prev,
                        [s.id]: err instanceof Error ? err.message : "重載失敗",
                      }));
                    })
                    .finally(() => setBusyId(null));
                }}
                className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
              >
                <RotateCcw aria-hidden="true" className="h-3 w-3" />
                重載遠端
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => dismissToast(s.id)}
                className="rounded border border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
              >
                稍後再傳
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  setBusyId(s.id);
                  setActionError((prev) => ({ ...prev, [s.id]: "" }));
                  void syncSession(s.id, isConflict)
                    .catch((err) => {
                      setActionError((prev) => ({
                        ...prev,
                        [s.id]: err instanceof Error ? err.message : "上傳失敗",
                      }));
                    })
                    .finally(() => setBusyId(null));
                }}
                className={`flex items-center gap-1 rounded px-2.5 py-1 text-[11px] font-medium text-white disabled:opacity-50 ${
                  isConflict
                    ? "bg-[var(--status-error)] hover:opacity-90"
                    : "bg-[var(--accent)] hover:opacity-90"
                }`}
              >
                <Upload aria-hidden="true" className="h-3 w-3" />
                {busy ? "上傳中…" : isConflict ? "強制覆蓋遠端" : "確認上傳"}
              </button>
            </div>
          </div>
        );
      })}
    </div>
  );
}
