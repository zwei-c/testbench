import { useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronDown, Eraser, Eye, Radio } from "lucide-react";
import type { PopoutInfo } from "../../api/types";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useSettingsStore } from "../../stores/settingsStore";
import {
  useTerminalStore,
  type TerminalPanelMeta,
} from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  BROADCAST_GROUPS,
  getBroadcastGroupMeta,
  getPanelBroadcastHighlight,
  type BroadcastCandidatePanel,
  type BroadcastMode,
} from "../../utils/broadcast";
import { formatKeyCombo } from "../../utils/keybindings";
import { isLocalTerminalHostId } from "../../utils/localTerminal";


export function buildBroadcastCandidates(
  panels: Record<string, TerminalPanelMeta>,
  popouts: Record<string, PopoutInfo>
): BroadcastCandidatePanel[] {
  return Object.values(panels)
    .filter((p) => !isLocalTerminalHostId(p.hostId))
    .map((p) => ({
      panelId: p.panelId,
      active: p.status === "active" && Boolean(p.sessionId),
      poppedOut: Boolean(popouts[p.panelId]),
      visible: terminalRegistry.isPanelVisible(p.panelId),
    }));
}

interface BroadcastControlProps {
  variant?: "titlebar" | "topbar";
  onOpenChange?: (open: boolean) => void;
}

export function BroadcastControl({
  variant = "titlebar",
  onOpenChange,
}: BroadcastControlProps) {
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const mode = useBroadcastStore((s) => s.mode);
  const visibleOnly = useBroadcastStore((s) => s.visibleOnly);
  const panelGroups = useBroadcastStore((s) => s.panelGroups);
  const setMode = useBroadcastStore((s) => s.setMode);
  const setVisibleOnly = useBroadcastStore((s) => s.setVisibleOnly);
  const setPanelGroup = useBroadcastStore((s) => s.setPanelGroup);
  const clearAllGroups = useBroadcastStore((s) => s.clearAllGroups);

  const panels = useTerminalStore((s) => s.panels);
  const activePanelId = useTerminalStore((s) => s.activePanelId);
  const popouts = usePopoutStore((s) => s.popouts);
  const toggleCombo = useSettingsStore((s) => s.keybindings.toggleBroadcast);

  useEffect(() => {
    onOpenChangeRef.current?.(open);
    return () => {
      onOpenChangeRef.current?.(false);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;

    function onMouseDown(e: MouseEvent) {
      if (
        containerRef.current &&
        !containerRef.current.contains(e.target as Node)
      ) {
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

    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [open]);

  const candidates = useMemo(
    () => buildBroadcastCandidates(panels, popouts),
    [panels, popouts]
  );

  const activeHighlight = useMemo(
    () =>
      getPanelBroadcastHighlight({
        panelId: activePanelId ?? "",
        activePanelId,
        mode,
        visibleOnly,
        panelGroups,
        panels: candidates,
      }),
    [activePanelId, candidates, mode, panelGroups, visibleOnly]
  );

  const activeTermMeta =
    activePanelId &&
    !popouts[activePanelId] &&
    !isLocalTerminalHostId(panels[activePanelId]?.hostId)
      ? panels[activePanelId]
      : undefined;
  const activeGroupId = activeTermMeta
    ? (panelGroups[activeTermMeta.panelId] ?? null)
    : null;
  const activeGroupMeta = getBroadcastGroupMeta(activeGroupId);
  const hasAnyGroups = Object.keys(panelGroups).length > 0;

  let triggerText = "同步輸入";
  if (mode === "all") {
    triggerText =
      activeHighlight.targetCount > 0
        ? `同步中 · 全部 (${activeHighlight.targetCount})`
        : "同步中 · 全部";
  } else if (mode === "group") {
    triggerText = activeGroupMeta
      ? `同步中 · ${activeGroupMeta.label} (${activeHighlight.targetCount})`
      : "群組同步 · 待命";
  }

  const accentStyle =
    mode !== "off" && activeGroupMeta && mode === "group"
      ? {
          color: activeGroupMeta.color,
          backgroundColor: activeGroupMeta.bg,
          borderColor: activeGroupMeta.border,
        }
      : undefined;

  const baseButtonClass =
    variant === "titlebar"
      ? "h-6 px-2 text-[11px]"
      : "px-1.5 py-0.5 text-[11px]";

  const stateButtonClass =
    mode === "off"
      ? "border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/80 text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      : mode === "group" && activeGroupMeta
        ? "border font-medium"
        : "border border-[var(--status-warn)]/50 bg-[var(--status-warn)]/15 font-medium text-[var(--status-warn)] hover:bg-[var(--status-warn)]/25";

  const modeOptions: Array<{
    mode: BroadcastMode;
    label: string;
    desc: string;
  }> = [
    {
      mode: "off",
      label: "關閉同步輸入",
      desc: "僅傳送輸入至目前作用中終端機",
    },
    {
      mode: "group",
      label: "同步相同群組",
      desc: "同色標記（A–D）的 SSH 分頁會同步輸入",
    },
    {
      mode: "all",
      label: "同步本視窗全部 SSH",
      desc: "本視窗內所有連線中的 SSH 分頁同步輸入",
    },
  ];

  return (
    <div ref={containerRef} className="wails-no-drag relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-haspopup="menu"
        aria-expanded={open}
        title={`終端機同步輸入／廣播 (${formatKeyCombo(toggleCombo)})`}
        style={accentStyle}
        className={`flex items-center gap-1 rounded transition-colors ${baseButtonClass} ${stateButtonClass}`}
      >
        <Radio
          aria-hidden="true"
          className={`h-3 w-3 shrink-0 ${
            mode !== "off" && (mode === "all" || activeGroupMeta)
              ? "animate-pulse motion-reduce:animate-none"
              : ""
          }`}
        />
        <span className="truncate">{triggerText}</span>
        <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0 opacity-80" />
      </button>

      {open && (
        <div
          role="menu"
          aria-label="終端同步輸入設定"
          className="absolute top-full right-0 z-[90] mt-1 w-72 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-1.5 shadow-2xl ring-1 ring-[var(--border-highlight)]"
        >
          <div className="flex items-center justify-between px-2 py-1 text-[10px] font-medium text-[var(--text-muted)]">
            <span>同步輸入（廣播）模式</span>
            <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1 py-0 text-[10px]">
              {formatKeyCombo(toggleCombo)}
            </kbd>
          </div>

          {modeOptions.map((opt) => {
            const active = mode === opt.mode;
            return (
              <button
                key={opt.mode}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                onClick={() => {
                  setMode(opt.mode);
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
                  <span className="block text-xs font-medium">{opt.label}</span>
                  <span className="block text-[10px] text-[var(--text-muted)]">
                    {opt.desc}
                  </span>
                </span>
              </button>
            );
          })}

          <div className="my-1 border-t border-[var(--border-subtle)]" />

          <button
            type="button"
            role="menuitemcheckbox"
            aria-checked={visibleOnly}
            onClick={() => setVisibleOnly(!visibleOnly)}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <span
              className={`flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded border ${
                visibleOnly
                  ? "border-[var(--accent)] bg-[var(--accent)] text-white"
                  : "border-[var(--border-strong)] bg-[var(--bg-surface)]"
              }`}
            >
              {visibleOnly && <Check aria-hidden="true" className="h-2.5 w-2.5" />}
            </span>
            <Eye aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
            <span className="flex-1">僅同步目前可見分屏</span>
          </button>

          {activeTermMeta && (
            <>
              <div className="my-1 border-t border-[var(--border-subtle)]" />
              <div className="px-2 py-1">
                <div className="mb-1.5 flex items-center justify-between text-[10px] text-[var(--text-muted)]">
                  <span>目前分頁廣播群組</span>
                  <span className="max-w-[120px] truncate text-[var(--text-secondary)]">
                    {activeTermMeta.hostName}
                  </span>
                </div>
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => setPanelGroup(activeTermMeta.panelId, null)}
                    className={`rounded border px-2 py-0.5 text-[11px] transition-colors ${
                      activeGroupId === null
                        ? "border-[var(--accent)] bg-[var(--accent)]/15 font-medium text-[var(--text-primary)]"
                        : "border-[var(--border-subtle)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                    }`}
                  >
                    無
                  </button>
                  {BROADCAST_GROUPS.map((g) => {
                    const selected = activeGroupId === g.id;
                    return (
                      <button
                        key={g.id}
                        type="button"
                        onClick={() =>
                          setPanelGroup(activeTermMeta.panelId, g.id, true)
                        }
                        style={
                          selected
                            ? {
                                color: g.color,
                                backgroundColor: g.bg,
                                borderColor: g.border,
                              }
                            : undefined
                        }
                        className={`flex flex-1 items-center justify-center gap-1 rounded border py-0.5 text-[11px] font-medium transition-colors ${
                          selected
                            ? ""
                            : "border-[var(--border-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                        }`}
                      >
                        <span
                          aria-hidden="true"
                          className="h-2 w-2 rounded-full"
                          style={{ backgroundColor: g.color }}
                        />
                        {g.shortLabel}
                      </button>
                    );
                  })}
                </div>
              </div>
            </>
          )}

          {hasAnyGroups && (
            <>
              <div className="my-1 border-t border-[var(--border-subtle)]" />
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  clearAllGroups();
                  setOpen(false);
                }}
                className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <Eraser aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                <span>清除所有群組標記</span>
              </button>
            </>
          )}
        </div>
      )}
    </div>
  );
}
