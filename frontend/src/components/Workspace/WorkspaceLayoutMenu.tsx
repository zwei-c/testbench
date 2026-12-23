import { useEffect, useRef, useState } from "react";
import { Columns2, LayoutGrid, Maximize2, Minimize2 } from "lucide-react";
import { useRdpStore } from "../../stores/rdpStore";
import { useWorkspaceLayoutStore } from "../../stores/workspaceLayoutStore";
import {
  GRID_PRESETS,
  MAX_GRID_COLS,
  MAX_GRID_ROWS,
} from "../../utils/dockLayout";

export function WorkspaceLayoutMenu() {
  const [open, setOpen] = useState(false);
  const [hoverCell, setHoverCell] = useState<{ cols: number; rows: number } | null>(
    null
  );
  const containerRef = useRef<HTMLDivElement>(null);

  const cols = useWorkspaceLayoutStore((s) => s.cols);
  const rows = useWorkspaceLayoutStore((s) => s.rows);
  const groupCount = useWorkspaceLayoutStore((s) => s.groupCount);
  const applyLayout = useWorkspaceLayoutStore((s) => s.applyLayout);
  const equalize = useWorkspaceLayoutStore((s) => s.equalize);
  const mergeAll = useWorkspaceLayoutStore((s) => s.mergeAll);

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("layoutMenu", open);
    return () => {
      useRdpStore.getState().setOcclusionReason("layoutMenu", false);
    };
  }, [open]);

  useEffect(() => {
    if (!open) {
      setHoverCell(null);
      return;
    }
    function onPointerDown(e: PointerEvent) {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
      }
    }
    function onBlur() {
      setOpen(false);
    }
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onBlur);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [open]);

  const previewCols = hoverCell?.cols ?? cols;
  const previewRows = hoverCell?.rows ?? rows;
  const isSplit = cols > 1 || rows > 1 || groupCount > 1;
  const topologyDiverged = groupCount > 1 && groupCount !== cols * rows;
  const triggerLabel = topologyDiverged ? `${groupCount} 格` : `${cols}×${rows}`;

  return (
    <div ref={containerRef} className="wails-no-drag relative flex items-center">
      <button
        type="button"
        onClick={() => setOpen((cur) => !cur)}
        aria-haspopup="menu"
        aria-expanded={open}
        title="工作區格狀佈局（支援最多 3×3）"
        className={`flex h-6 items-center gap-1.5 rounded-md border px-2 text-[11px] transition-colors ${
          open || isSplit
            ? "border-[var(--accent)]/60 bg-[var(--accent)]/12 text-[var(--accent)]"
            : "border-[var(--border-subtle)] bg-[var(--bg-canvas)]/80 text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]"
        }`}
      >
        <LayoutGrid aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        <span className="font-mono-tech font-medium tabular-nums">
          {triggerLabel}
        </span>
      </button>

      {open && (
        <div
          role="menu"
          aria-label="工作區佈局選擇"
          className="absolute top-full right-0 z-[85] mt-1 w-64 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-2.5 shadow-2xl ring-1 ring-[var(--border-highlight)]"
        >
          <div className="mb-2 flex items-center justify-between text-[11px]">
            <span className="font-medium text-[var(--text-primary)]">格狀佈局</span>
            <span className="font-mono-tech tabular-nums text-[var(--accent)]">
              {previewCols} × {previewRows}（{previewCols * previewRows} 格）
            </span>
          </div>

          <div
            className="mb-2.5 grid grid-cols-3 gap-1.5 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2"
            onMouseLeave={() => setHoverCell(null)}
          >
            {Array.from({ length: MAX_GRID_ROWS }, (_, rIdx) => {
              const r = rIdx + 1;
              return Array.from({ length: MAX_GRID_COLS }, (_, cIdx) => {
                const c = cIdx + 1;
                const active = c <= previewCols && r <= previewRows;
                return (
                  <button
                    key={`${r}-${c}`}
                    type="button"
                    role="menuitem"
                    onMouseEnter={() => setHoverCell({ cols: c, rows: r })}
                    onFocus={() => setHoverCell({ cols: c, rows: r })}
                    onClick={() => {
                      applyLayout(c, r);
                      setOpen(false);
                    }}
                    title={`套用 ${c}×${r} 佈局`}
                    aria-label={`套用 ${c} 欄 ${r} 列佈局`}
                    className={`h-6 rounded border transition-colors ${
                      active
                        ? "border-[var(--accent)] bg-[var(--accent)]/25"
                        : "border-[var(--border-subtle)] bg-[var(--bg-elevated)] hover:border-[var(--border-strong)]"
                    }`}
                  />
                );
              });
            })}
          </div>

          <div className="mb-2 grid grid-cols-2 gap-1">
            {GRID_PRESETS.map((preset) => {
              const isCurrent =
                !topologyDiverged && cols === preset.cols && rows === preset.rows;
              return (
                <button
                  key={`${preset.cols}x${preset.rows}`}
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    applyLayout(preset.cols, preset.rows);
                    setOpen(false);
                  }}
                  className={`flex items-center justify-between rounded px-2 py-1 text-left text-[11px] transition-colors ${
                    isCurrent
                      ? "bg-[var(--accent)]/15 font-medium text-[var(--accent)]"
                      : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <span>{preset.label}</span>
                </button>
              );
            })}
          </div>

          <div className="my-1.5 border-t border-[var(--border-subtle)]" />

          <div className="flex flex-col gap-0.5">
            <button
              type="button"
              role="menuitem"
              disabled={!isSplit}
              onClick={() => {
                equalize();
                setOpen(false);
              }}
              className="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-[11px] text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
            >
              <Columns2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              <span>平均分配窗格大小</span>
            </button>
            <button
              type="button"
              role="menuitem"
              disabled={!isSplit}
              onClick={() => {
                mergeAll();
                setOpen(false);
              }}
              className="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-[11px] text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
            >
              {isSplit ? (
                <Minimize2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              ) : (
                <Maximize2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              )}
              <span>全部合併為單一窗格</span>
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
