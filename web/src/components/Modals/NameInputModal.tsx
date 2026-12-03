import { useEffect, useId, useRef, useState } from "react";
import { FilePlus, FolderPlus, Pencil, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { validateRemoteEntryName } from "../../utils/sftpHelpers";

interface NameInputModalProps {
  open: boolean;
  mode: "mkdir" | "touch" | "rename";
  initialValue: string;
  onClose: () => void;
  onSubmit: (value: string) => Promise<void>;
}

export function NameInputModal({
  open,
  mode,
  initialValue,
  onClose,
  onSubmit,
}: NameInputModalProps) {
  const titleId = useId();
  const inputId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const [value, setValue] = useState(initialValue);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setValue(initialValue);
      setError(null);
      setSubmitting(false);
    }
  }, [open, initialValue]);

  useDialogA11y({
    open,
    onClose,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: inputRef,
  });

  if (!open) return null;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const validationErr = validateRemoteEntryName(value);
    if (validationErr) {
      setError(validationErr);
      return;
    }
    const trimmed = value.trim();
    setSubmitting(true);
    setError(null);
    try {
      await onSubmit(trimmed);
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
          <h2 id={titleId} className="flex items-center gap-2 text-sm font-medium text-[var(--text-primary)]">
            {mode === "mkdir" ? (
              <FolderPlus aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            ) : mode === "touch" ? (
              <FilePlus aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            ) : (
              <Pencil aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            )}
            <span>
              {mode === "mkdir"
                ? "新增遠端資料夾"
                : mode === "touch"
                  ? "新增空白檔案"
                  : "重新命名 / 移動"}
            </span>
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

        <form onSubmit={handleSubmit} className="max-h-[75vh] space-y-3 overflow-y-auto overscroll-contain p-4">
          {error && (
            <div
              role="alert"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          <div>
            <label htmlFor={inputId} className="mb-1 block text-xs text-[var(--text-secondary)]">
              {mode === "mkdir"
                ? "資料夾名稱或路徑"
                : mode === "touch"
                  ? "檔案名稱"
                  : "新名稱或目標路徑"}
            </label>
            <input
              id={inputId}
              ref={inputRef}
              name="remote-entry-name"
              type="text"
              autoComplete="off"
              spellCheck={false}
              value={value}
              onChange={(e) => {
                const next = e.target.value;
                setValue(next);
                setError(next ? validateRemoteEntryName(next) : null);
              }}
              placeholder={
                mode === "mkdir"
                  ? "例如 logs"
                  : mode === "touch"
                    ? "例如 config.yaml"
                    : "輸入新名稱…"
              }
              className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
            />
          </div>

          <div className="flex justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onClose}
              disabled={submitting}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
            >
              {submitting ? "處理中…" : mode === "mkdir" ? "建立" : "確認"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
