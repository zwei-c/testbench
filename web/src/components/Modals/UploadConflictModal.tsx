import { useId, useRef } from "react";
import { AlertTriangle, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import type { ConflictChoice } from "../../stores/sftpStore";

interface UploadConflictModalProps {
  open: boolean;
  fileName: string;
  dir: string;
  remainingCount: number;
  onResolve: (choice: ConflictChoice) => void;
}

export function UploadConflictModal({
  open,
  fileName,
  dir,
  remainingCount,
  onResolve,
}: UploadConflictModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const skipBtnRef = useRef<HTMLButtonElement>(null);

  useDialogA11y({
    open,
    onClose: () => onResolve("skip"),
    containerRef: dialogRef,
    initialFocusRef: skipBtnRef,
  });

  if (!open) return null;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-md rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <h2 id={titleId} className="flex items-center gap-2 text-sm font-medium text-[var(--text-primary)]">
            <AlertTriangle aria-hidden="true" className="h-4 w-4 text-[var(--status-warn)]" />
            <span>遠端檔案已存在</span>
          </h2>
          <button
            type="button"
            onClick={() => onResolve("skip")}
            aria-label="略過並關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <div className="max-h-[75vh] space-y-3 overflow-y-auto overscroll-contain p-4 text-xs">
          <p className="text-[var(--text-secondary)]">
            目標目錄已存在同名檔案，是否要覆寫？
          </p>
          <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2">
            <div className="font-mono-tech break-all font-medium text-[var(--text-primary)]">
              {fileName}
            </div>
            <div className="font-mono-tech mt-0.5 break-all text-[11px] text-[var(--text-muted)]">
              目錄：{dir}
            </div>
          </div>

          {remainingCount > 0 && (
            <p className="text-[11px] tabular-nums text-[var(--text-muted)]">
              佇列中還有 {remainingCount} 個待上傳檔案。
            </p>
          )}

          <div className="flex flex-wrap justify-end gap-2 pt-2">
            <button
              ref={skipBtnRef}
              type="button"
              onClick={() => onResolve("skip")}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
            >
              略過
            </button>
            <button
              type="button"
              onClick={() => onResolve("overwrite_all")}
              className="rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              全部覆寫
            </button>
            <button
              type="button"
              onClick={() => onResolve("overwrite")}
              className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
            >
              覆寫
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
