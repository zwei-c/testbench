import { useId, useRef } from "react";
import { AlertTriangle, Minimize2, PowerOff, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";

interface PopoutCloseConfirmModalProps {
  open: boolean;
  tabCount: number;
  submitting: boolean;
  onCancel: () => void;
  onReturnAll: () => void;
  onConfirmDisconnect: () => void;
}

export function PopoutCloseConfirmModal({
  open,
  tabCount,
  submitting,
  onCancel,
  onReturnAll,
  onConfirmDisconnect,
}: PopoutCloseConfirmModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const cancelBtnRef = useRef<HTMLButtonElement>(null);

  useDialogA11y({
    open,
    onClose: onCancel,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: cancelBtnRef,
  });

  if (!open) return null;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onCancel();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-md rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <h2
            id={titleId}
            className="flex items-center gap-2 text-sm font-medium text-[var(--status-warn)]"
          >
            <AlertTriangle aria-hidden="true" className="h-4 w-4" />
            <span>關閉 SSH 獨立視窗？</span>
          </h2>
          <button
            type="button"
            onClick={onCancel}
            disabled={submitting}
            aria-label="取消"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-4 p-4 text-xs">
          <p className="leading-relaxed text-[var(--text-secondary)]">
            此視窗目前仍有{" "}
            <span className="font-semibold text-[var(--text-primary)]">
              {tabCount}
            </span>{" "}
            個 SSH 分頁。直接關閉視窗將會中斷這些 SSH 連線；若要保持連線不中斷，請改用「收回主視窗」。
          </p>

          <div className="flex flex-wrap justify-end gap-2 pt-1">
            <button
              ref={cancelBtnRef}
              type="button"
              onClick={onCancel}
              disabled={submitting}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="button"
              onClick={onReturnAll}
              disabled={submitting}
              className="flex items-center gap-1 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
            >
              <Minimize2 aria-hidden="true" className="h-3.5 w-3.5" />
              收回主視窗
            </button>
            <button
              type="button"
              onClick={onConfirmDisconnect}
              disabled={submitting}
              className="flex items-center gap-1 rounded bg-[var(--status-error)] px-3.5 py-1.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
            >
              <PowerOff aria-hidden="true" className="h-3.5 w-3.5" />
              {submitting ? "關閉中…" : "關閉並中斷連線"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
