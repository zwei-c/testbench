import { useEffect, useId, useRef, useState } from "react";
import { Trash2, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";

interface ConfirmDeleteModalProps {
  open: boolean;
  targetPath: string;
  isDir: boolean;
  isSymlink: boolean;
  onClose: () => void;
  onConfirm: () => Promise<void>;
}

export function ConfirmDeleteModal({
  open,
  targetPath,
  isDir,
  isSymlink,
  onClose,
  onConfirm,
}: ConfirmDeleteModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const cancelBtnRef = useRef<HTMLButtonElement>(null);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setSubmitting(false);
      setError(null);
    }
  }, [open, targetPath]);

  useDialogA11y({
    open,
    onClose,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: cancelBtnRef,
  });

  if (!open) return null;

  async function handleConfirm() {
    setSubmitting(true);
    setError(null);
    try {
      await onConfirm();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "刪除失敗");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-md rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <h2 id={titleId} className="flex items-center gap-2 text-sm font-medium text-[var(--status-error)]">
            <Trash2 aria-hidden="true" className="h-4 w-4" />
            <span>確認刪除遠端{isSymlink ? "符號連結" : isDir ? "目錄" : "檔案"}</span>
          </h2>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            aria-label="關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <div className="max-h-[75vh] space-y-3 overflow-y-auto overscroll-contain p-4 text-xs">
          {error && (
            <div
              role="alert"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          <p className="text-[var(--text-secondary)]">
            此操作會直接刪除遠端主機上的項目且無法復原：
          </p>

          <div className="font-mono-tech break-all rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2 text-[var(--text-primary)]">
            {targetPath}
          </div>

          {isDir && !isSymlink && (
            <div className="rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-3 py-2 text-[11px] text-[var(--status-warn)]">
              將遞迴刪除該目錄內所有子目錄與檔案（目錄內的符號連結只會移除連結本身，不會影響外部目標）。
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <button
              ref={cancelBtnRef}
              type="button"
              onClick={onClose}
              disabled={submitting}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="button"
              onClick={handleConfirm}
              disabled={submitting}
              className="rounded bg-[var(--status-error)] px-3.5 py-1.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
            >
              {submitting ? "刪除中…" : "確認刪除"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
