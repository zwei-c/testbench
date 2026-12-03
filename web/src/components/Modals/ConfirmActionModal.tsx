import { useEffect, useId, useRef, useState } from "react";
import { AlertTriangle, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";

export interface ConfirmActionModalProps {
  open: boolean;
  title: string;
  description: string;
  targetLabel?: string;
  warning?: string;
  confirmLabel: string;
  confirmingLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  onClose: () => void;
  onConfirm: () => Promise<void> | void;
}

export function ConfirmActionModal({
  open,
  title,
  description,
  targetLabel,
  warning,
  confirmLabel,
  confirmingLabel = "處理中…",
  cancelLabel = "取消",
  danger = true,
  onClose,
  onConfirm,
}: ConfirmActionModalProps) {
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
  }, [open, title, targetLabel]);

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
      setError(err instanceof Error ? err.message : "操作失敗");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-[75] flex items-center justify-center bg-black/65 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) {
          onClose();
        }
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
            className={`flex items-center gap-2 text-sm font-semibold ${
              danger ? "text-[var(--status-error)]" : "text-[var(--status-warn)]"
            }`}
          >
            <AlertTriangle aria-hidden="true" className="h-4 w-4 shrink-0" />
            <span>{title}</span>
          </h2>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            aria-label="關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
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

          <p className="leading-relaxed text-[var(--text-secondary)]">
            {description}
          </p>

          {targetLabel && (
            <div className="font-mono-tech break-all rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2 text-[var(--text-primary)]">
              {targetLabel}
            </div>
          )}

          {warning && (
            <div className="rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-3 py-2 text-[11px] leading-relaxed text-[var(--status-warn)]">
              {warning}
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
              {cancelLabel}
            </button>
            <button
              type="button"
              onClick={() => void handleConfirm()}
              disabled={submitting}
              className={`rounded px-3.5 py-1.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50 ${
                danger ? "bg-[var(--status-error)]" : "bg-[var(--accent)]"
              }`}
            >
              {submitting ? confirmingLabel : confirmLabel}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
