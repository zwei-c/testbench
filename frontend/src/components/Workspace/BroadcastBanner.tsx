import { useMemo } from "react";
import { Eye, Plus, Radio, X } from "lucide-react";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import {
  getBroadcastGroupMeta,
  getPanelBroadcastHighlight,
} from "../../utils/broadcast";
import { formatKeyCombo } from "../../utils/keybindings";
import { buildBroadcastCandidates } from "./BroadcastControl";
import { isLocalTerminalHostId } from "../../utils/localTerminal";


export function BroadcastBanner() {
  const mode = useBroadcastStore((s) => s.mode);
  const visibleOnly = useBroadcastStore((s) => s.visibleOnly);
  const panelGroups = useBroadcastStore((s) => s.panelGroups);
  const setMode = useBroadcastStore((s) => s.setMode);
  const setVisibleOnly = useBroadcastStore((s) => s.setVisibleOnly);
  const setPanelGroup = useBroadcastStore((s) => s.setPanelGroup);

  const panels = useTerminalStore((s) => s.panels);
  const activePanelId = useTerminalStore((s) => s.activePanelId);
  const popouts = usePopoutStore((s) => s.popouts);
  const toggleCombo = useSettingsStore((s) => s.keybindings.toggleBroadcast);

  const candidates = useMemo(
    () => buildBroadcastCandidates(panels, popouts),
    [panels, popouts]
  );

  const highlight = useMemo(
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

  if (mode === "off") return null;

  const activeTermMeta =
    activePanelId &&
    !popouts[activePanelId] &&
    !isLocalTerminalHostId(panels[activePanelId]?.hostId)
      ? panels[activePanelId]
      : undefined;
  const activeGroupMeta = getBroadcastGroupMeta(highlight.activeGroupId);

  const isArmed = mode === "all" || activeGroupMeta !== null;
  const accentColor =
    mode === "group" && activeGroupMeta ? activeGroupMeta.color : "#f5a623";

  let message = "";
  if (mode === "all") {
    message = activeTermMeta
      ? `同步輸入中：本視窗全部 SSH（${highlight.targetCount} 個活躍分頁）`
      : "同步輸入待命：請切換至 SSH 分頁開始廣播";
  } else if (activeGroupMeta) {
    message = `同步輸入中：${activeGroupMeta.label}（${highlight.targetCount} 個活躍分頁）`;
  } else {
    message = "群組同步待命：目前分頁未加入廣播群組（按分頁右鍵可指派群組）";
  }

  return (
    <div
      role="status"
      aria-live="polite"
      style={{
        borderBottomColor: isArmed ? `${accentColor}66` : "var(--border-subtle)",
        backgroundColor: isArmed ? `${accentColor}1a` : "var(--bg-surface)",
      }}
      className="flex h-7 shrink-0 items-center justify-between gap-2 border-b px-3 text-xs"
    >
      <div className="flex min-w-0 items-center gap-2">
        <Radio
          aria-hidden="true"
          style={{ color: isArmed ? accentColor : "var(--text-muted)" }}
          className={`h-3.5 w-3.5 shrink-0 ${
            isArmed ? "animate-pulse motion-reduce:animate-none" : ""
          }`}
        />
        <span
          style={{ color: isArmed ? accentColor : "var(--text-secondary)" }}
          className="truncate font-medium"
        >
          {message}
        </span>
        {mode === "group" && !activeGroupMeta && activeTermMeta && (
          <button
            type="button"
            onClick={() => setPanelGroup(activeTermMeta.panelId, "A", true)}
            className="flex shrink-0 items-center gap-1 rounded border border-[#f5a623]/50 bg-[#f5a623]/15 px-1.5 py-0.5 text-[11px] font-medium text-[#f5a623] hover:bg-[#f5a623]/25"
          >
            <Plus aria-hidden="true" className="h-3 w-3" />
            加入群組 A
          </button>
        )}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          onClick={() => setVisibleOnly(!visibleOnly)}
          title="開啟後僅同步目前畫面上可見的分割窗格，背景分頁不會收到輸入"
          className={`flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] transition-colors ${
            visibleOnly
              ? "border-[var(--accent)]/60 bg-[var(--accent)]/15 text-[var(--accent)]"
              : "border-[var(--border-subtle)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          }`}
        >
          <Eye aria-hidden="true" className="h-3 w-3" />
          僅可見分屏
        </button>
        <button
          type="button"
          onClick={() => setMode("off")}
          className="flex items-center gap-1 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
        >
          <X aria-hidden="true" className="h-3 w-3" />
          停止廣播 ({formatKeyCombo(toggleCombo)})
        </button>
      </div>
    </div>
  );
}
