import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown, RefreshCw } from "lucide-react";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { clampMenuPosition } from "../../utils/sftpHelpers";
import {
  TERMINAL_SIZE_PRESETS,
  parseFixedSizeMode,
} from "../../utils/terminalSizing";

interface TerminalSizeMenuProps {
  panelId: string;
  variant?: "overlay" | "topbar";
  onOpenChange?: (open: boolean) => void;
}

export function TerminalSizeMenu({
  panelId,
  variant = "overlay",
  onOpenChange,
}: TerminalSizeMenuProps) {
  const [open, setOpen] = useState(false);
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(
    null
  );
  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const sizeMode = useTerminalStore(
    (s) => s.panels[panelId]?.sizeMode ?? "auto"
  );
  const cols = useTerminalStore((s) => s.panels[panelId]?.cols ?? 0);
  const rows = useTerminalStore((s) => s.panels[panelId]?.rows ?? 0);
  const autoScaled = useTerminalStore((s) =>
    Boolean(s.panels[panelId]?.autoScaled)
  );

  const isFixed = parseFixedSizeMode(sizeMode) !== null;
  const activePreset = TERMINAL_SIZE_PRESETS.find((p) => p.mode === sizeMode);
  const triggerLabel = isFixed
    ? (activePreset?.shortLabel ?? sizeMode)
    : cols > 0 && rows > 0
      ? `${cols}×${rows}`
      : "自動";
  const triggerTitle =
    !isFixed && autoScaled
      ? `終端尺寸：${cols}×${rows}（已自動依比例縮放以維持至少 80×24）`
      : isFixed && autoScaled
        ? `${activePreset?.label ?? sizeMode}（已依視窗比例縮放顯示）`
        : "終端機畫面尺寸與 SOL 鎖定模式";

  useEffect(() => {
    onOpenChangeRef.current?.(open);
    return () => {
      onOpenChangeRef.current?.(false);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;

    function onMouseDown(e: MouseEvent) {
      const target = e.target as Node;
      if (
        triggerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    }

    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
        terminalRegistry.focus(panelId);
      }
    }

    function onBlur() {
      setOpen(false);
    }

    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [open, panelId]);

  function handleToggle() {
    if (open) {
      setOpen(false);
      return;
    }
    const rect = triggerRef.current?.getBoundingClientRect();
    if (rect) {
      setMenuPos(
        clampMenuPosition(
          rect.right - 256,
          rect.bottom + 4,
          window.innerWidth,
          window.innerHeight,
          256,
          330
        )
      );
    }
    setOpen(true);
  }

  const triggerClass =
    variant === "topbar"
      ? `flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-mono-tech transition-colors ${
          isFixed || open
            ? "bg-[var(--accent)]/20 text-[var(--accent)]"
            : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        }`
      : `flex items-center gap-1 rounded border px-1.5 py-1 text-[11px] font-mono-tech transition-opacity focus-visible:opacity-100 ${
          isFixed || open
            ? "border-[var(--accent)]/50 bg-[var(--accent)]/15 text-[var(--accent)] opacity-100"
            : "border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 text-[var(--text-muted)] opacity-60 hover:opacity-100 hover:text-[var(--text-primary)]"
        }`;

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={handleToggle}
        aria-haspopup="menu"
        aria-expanded={open}
        title={triggerTitle}
        aria-label={triggerTitle}
        className={triggerClass}
      >
        <span>{triggerLabel}</span>
        <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0" />
      </button>

      {open &&
        menuPos &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            aria-label="終端機畫面尺寸"
            style={{ left: menuPos.left, top: menuPos.top }}
            className="fixed z-[100] w-64 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-1 shadow-2xl ring-1 ring-[var(--border-highlight)]"
          >
            <div className="px-2 py-1 text-[10px] font-medium text-[var(--text-muted)]">
              終端尺寸 / SOL 序列鎖定（依主機記住）
            </div>
            {TERMINAL_SIZE_PRESETS.map((preset) => {
              const active = preset.mode === sizeMode;
              return (
                <button
                  key={preset.mode}
                  type="button"
                  role="menuitemradio"
                  aria-checked={active}
                  onClick={() => {
                    terminalRegistry.setSizeMode(panelId, preset.mode);
                    setOpen(false);
                  }}
                  className={`flex w-full items-start gap-2 rounded px-2 py-1.5 text-left transition-colors ${
                    active
                      ? "bg-[var(--accent)]/15 text-[var(--text-primary)]"
                      : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <span className="mt-0.5 flex h-3.5 w-3.5 shrink-0 items-center justify-center text-[var(--accent)]">
                    {active && <Check aria-hidden="true" className="h-3.5 w-3.5" />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block text-xs font-medium">
                      {preset.label}
                    </span>
                    <span className="block text-[10px] text-[var(--text-muted)]">
                      {preset.description}
                    </span>
                  </span>
                </button>
              );
            })}

            <div className="my-1 border-t border-[var(--border-subtle)]" />

            <button
              type="button"
              role="menuitem"
              onClick={() => {
                terminalRegistry.forceResyncAndRedraw(panelId);
                setOpen(false);
              }}
              className="flex w-full items-start gap-2 rounded px-2 py-1.5 text-left text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <RefreshCw
                aria-hidden="true"
                className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--accent)]"
              />
              <span className="min-w-0 flex-1">
                <span className="block text-xs font-medium text-[var(--text-primary)]">
                  強制同步尺寸並重繪
                </span>
                <span className="block text-[10px] text-[var(--text-muted)]">
                  清除字形快取並重新傳送 PTY 視窗大小
                </span>
              </span>
            </button>
          </div>,
          document.body
        )}
    </>
  );
}
