import { useEffect, useId, useRef, useState } from "react";
import { Shield, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";

interface ChmodModalProps {
  open: boolean;
  targetPath: string;
  initialMode: string;
  onClose: () => void;
  onSubmit: (mode: string) => Promise<void>;
}

const PRESETS = ["0644", "0755", "0600"];

const GROUPS = [
  { label: "Owner (擁有者)", shift: 6 },
  { label: "Group (群組)", shift: 3 },
  { label: "Other (其他)", shift: 0 },
] as const;

const BITS = [
  { label: "R (讀取)", mask: 4 },
  { label: "W (寫入)", mask: 2 },
  { label: "X (執行)", mask: 1 },
] as const;

function parseOctalValue(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^[0-7]{3,4}$/.test(trimmed)) return null;
  const val = parseInt(trimmed, 8);
  if (Number.isNaN(val) || val < 0 || val > 0o777) return null;
  return val;
}

function formatOctal(val: number): string {
  return `0${(val & 0o777).toString(8).padStart(3, "0")}`;
}

export function ChmodModal({
  open,
  targetPath,
  initialMode,
  onClose,
  onSubmit,
}: ChmodModalProps) {
  const titleId = useId();
  const octalInputId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const octalInputRef = useRef<HTMLInputElement>(null);

  const [octalText, setOctalText] = useState(initialMode || "0644");
  const [permVal, setPermVal] = useState(() => parseOctalValue(initialMode) ?? 0o644);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      const parsed = parseOctalValue(initialMode) ?? 0o644;
      setPermVal(parsed);
      setOctalText(formatOctal(parsed));
      setError(null);
      setSubmitting(false);
    }
  }, [open, initialMode]);

  useDialogA11y({
    open,
    onClose,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: octalInputRef,
  });

  if (!open) return null;

  function handleOctalChange(val: string) {
    setOctalText(val);
    const parsed = parseOctalValue(val);
    if (parsed !== null) {
      setPermVal(parsed);
      setError(null);
    }
  }

  function toggleBit(shift: number, mask: number) {
    const bit = mask << shift;
    const next = permVal ^ bit;
    setPermVal(next);
    setOctalText(formatOctal(next));
    setError(null);
  }

  function applyPreset(preset: string) {
    const parsed = parseOctalValue(preset);
    if (parsed === null) return;
    setPermVal(parsed);
    setOctalText(preset);
    setError(null);
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const parsed = parseOctalValue(octalText);
    if (parsed === null) {
      setError("請輸入合法的八進位權限值（例如 0644 或 0755）");
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await onSubmit(formatOctal(parsed));
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "修改權限失敗");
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
            <Shield aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            <span>修改權限 (Chmod)</span>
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

        <form onSubmit={handleSubmit} className="max-h-[75vh] space-y-4 overflow-y-auto overscroll-contain p-4">
          <div className="font-mono-tech break-all rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-secondary)]">
            {targetPath}
          </div>

          {error && (
            <div
              role="alert"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          <div className="flex items-end justify-between gap-3">
            <div className="flex-1">
              <label htmlFor={octalInputId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                八進位權限
              </label>
              <input
                id={octalInputId}
                ref={octalInputRef}
                name="chmod-octal"
                type="text"
                inputMode="numeric"
                autoComplete="off"
                spellCheck={false}
                value={octalText}
                onChange={(e) => handleOctalChange(e.target.value)}
                placeholder="0755"
                className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />
            </div>
            <div className="flex items-center gap-1.5 pb-0.5">
              {PRESETS.map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() => applyPreset(p)}
                  className={`font-mono-tech rounded border px-2 py-1 text-xs tabular-nums ${
                    formatOctal(permVal) === p
                      ? "border-[var(--accent)] bg-[var(--accent)]/15 text-[var(--accent)]"
                      : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                  }`}
                >
                  {p}
                </button>
              ))}
            </div>
          </div>

          <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3">
            <div className="grid grid-cols-4 gap-2 text-xs">
              <div className="text-[var(--text-muted)]">對象</div>
              {BITS.map((b) => (
                <div key={b.label} className="text-center text-[var(--text-muted)]">
                  {b.label}
                </div>
              ))}

              {GROUPS.map((g) => (
                <div key={g.label} className="contents">
                  <div className="flex items-center text-[var(--text-secondary)]">
                    {g.label}
                  </div>
                  {BITS.map((b) => {
                    const checked = (permVal & (b.mask << g.shift)) !== 0;
                    return (
                      <label
                        key={`${g.shift}-${b.mask}`}
                        className="flex cursor-pointer items-center justify-center py-1"
                      >
                        <input
                          type="checkbox"
                          aria-label={`${g.label} ${b.label}`}
                          checked={checked}
                          onChange={() => toggleBit(g.shift, b.mask)}
                          className="h-3.5 w-3.5 accent-[var(--accent)]"
                        />
                      </label>
                    );
                  })}
                </div>
              ))}
            </div>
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
              {submitting ? "套用中…" : "套用權限"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
