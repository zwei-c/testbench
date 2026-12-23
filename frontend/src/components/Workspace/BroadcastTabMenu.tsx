import { useEffect, useRef } from "react";
import { ArrowRightLeft, Check, ExternalLink, MinusCircle, Radio, X } from "lucide-react";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { BROADCAST_GROUPS } from "../../utils/broadcast";
import { clampMenuPosition } from "../../utils/sftpHelpers";

export interface BroadcastTabMenuState {
  x: number;
  y: number;
  panelIds: string[];
  title: string;
  isGroupAction?: boolean;
  hideBroadcastOptions?: boolean;
  onPopout?: () => void;
  onMoveToNextGroup?: () => void;
}

interface BroadcastTabMenuProps {
  menu: BroadcastTabMenuState;
  onClose: () => void;
}

export function BroadcastTabMenu({ menu, onClose }: BroadcastTabMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null);
  const mode = useBroadcastStore((s) => s.mode);
  const panelGroups = useBroadcastStore((s) => s.panelGroups);
  const setPanelsGroup = useBroadcastStore((s) => s.setPanelsGroup);
  const setMode = useBroadcastStore((s) => s.setMode);

  useEffect(() => {
    const ownerWin = menuRef.current?.ownerDocument.defaultView ?? window;
    function onMouseDown(e: MouseEvent) {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        onClose();
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    }
    function onBlur() {
      onClose();
    }
    ownerWin.addEventListener("mousedown", onMouseDown, true);
    ownerWin.addEventListener("keydown", onKeyDown, true);
    ownerWin.addEventListener("blur", onBlur);
    return () => {
      ownerWin.removeEventListener("mousedown", onMouseDown, true);
      ownerWin.removeEventListener("keydown", onKeyDown, true);
      ownerWin.removeEventListener("blur", onBlur);
    };
  }, [onClose]);

  const extraActionsCount =
    (menu.onPopout ? 1 : 0) + (menu.onMoveToNextGroup ? 1 : 0);
  const estimatedHeight = menu.hideBroadcastOptions
    ? 60 + extraActionsCount * 34
    : 310 + (extraActionsCount > 0 ? 12 + extraActionsCount * 34 : 0);
  const pos = clampMenuPosition(
    menu.x,
    menu.y,
    window.innerWidth,
    window.innerHeight,
    232,
    estimatedHeight
  );
  const hasAnyAssigned = menu.panelIds.some((id) => Boolean(panelGroups[id]));

  return (
    <div
      ref={menuRef}
      role="menu"
      aria-label="分頁廣播群組設定"
      style={{ left: pos.left, top: pos.top }}
      className="fixed z-[100] w-58 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-1.5 shadow-2xl ring-1 ring-[var(--border-highlight)]"
    >
      <div className="px-2 py-1">
        <div className="text-[10px] font-medium text-[var(--text-muted)]">
          {menu.hideBroadcastOptions
            ? "分頁視窗操作"
            : menu.isGroupAction
              ? "將此分頁群組加入廣播"
              : "廣播群組設定"}
        </div>
        <div className="truncate text-xs font-medium text-[var(--text-primary)]">
          {menu.title}
        </div>
      </div>

      {(menu.onPopout || menu.onMoveToNextGroup) && (
        <>
          <div className="my-1 border-t border-[var(--border-subtle)]" />
          {menu.onPopout && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                menu.onPopout?.();
                onClose();
              }}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <ExternalLink aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
              <span>彈出獨立視窗</span>
            </button>
          )}
          {menu.onMoveToNextGroup && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                menu.onMoveToNextGroup?.();
                onClose();
              }}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <ArrowRightLeft aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              <span>移至下一個窗格</span>
            </button>
          )}
        </>
      )}

      {!menu.hideBroadcastOptions && (
        <>
          <div className="my-1 border-t border-[var(--border-subtle)]" />

      {BROADCAST_GROUPS.map((g) => {
        const allInGroup =
          menu.panelIds.length > 0 &&
          menu.panelIds.every((id) => panelGroups[id] === g.id);
        return (
          <button
            key={g.id}
            type="button"
            role="menuitem"
            onClick={() => {
              setPanelsGroup(menu.panelIds, g.id, true);
              onClose();
            }}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <span
              aria-hidden="true"
              className="h-2.5 w-2.5 shrink-0 rounded-full"
              style={{ backgroundColor: g.color }}
            />
            <span className="flex-1 font-medium text-[var(--text-primary)]">
              加入{g.label}
            </span>
            {allInGroup && (
              <Check aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
            )}
          </button>
        );
      })}

      <button
        type="button"
        role="menuitem"
        disabled={!hasAnyAssigned}
        onClick={() => {
          setPanelsGroup(menu.panelIds, null);
          onClose();
        }}
        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
      >
        <MinusCircle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
        <span>移出廣播群組</span>
      </button>

      <div className="my-1 border-t border-[var(--border-subtle)]" />

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          setMode("group");
          onClose();
        }}
        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      >
        <Radio aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
        <span className="flex-1">切換為群組同步模式</span>
        {mode === "group" && (
          <Check aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
        )}
      </button>

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          setMode("all");
          onClose();
        }}
        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      >
        <Radio aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--status-warn)]" />
        <span className="flex-1">同步本視窗全部 SSH</span>
        {mode === "all" && (
          <Check aria-hidden="true" className="h-3.5 w-3.5 text-[var(--status-warn)]" />
        )}
      </button>

      {mode !== "off" && (
        <button
          type="button"
          role="menuitem"
          onClick={() => {
            setMode("off");
            onClose();
          }}
          className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--status-error)]"
        >
          <X aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span>關閉同步輸入</span>
        </button>
      )}
        </>
      )}
    </div>
  );
}
