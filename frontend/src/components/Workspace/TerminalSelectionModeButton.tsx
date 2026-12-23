import { MousePointer2 } from "lucide-react";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";

/**
 * Appears only while the remote program has enabled terminal mouse reporting.
 * Lets the user temporarily stop forwarding mouse events so ordinary
 * drag-selection (and therefore copy) works in TUI programs such as vim, tmux
 * or full-screen CLIs.
 */
export function TerminalSelectionModeButton({ panelId }: { panelId: string }) {
  const meta = useTerminalStore((s) => s.panels[panelId]);
  if (!meta?.mouseMode) return null;

  const active = Boolean(meta.selectionMode);
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={() => terminalRegistry.setSelectionMode(panelId, !active)}
      title={
        active
          ? "文字選取模式已啟用：以滑鼠拖曳即可選取文字。點擊可還原應用程式的滑鼠操作。"
          : "此 TUI 程式正在擷取滑鼠。點擊可停用程式滑鼠回報，之後以滑鼠拖曳即可選取並複製文字；也可按住 Shift 拖曳選取。"
      }
      className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
        active
          ? "bg-[var(--accent)] text-white"
          : "bg-[var(--status-warn)]/15 text-[var(--status-warn)] hover:bg-[var(--status-warn)]/25"
      }`}
    >
      <MousePointer2 aria-hidden="true" className="h-3.5 w-3.5" />
      {active ? "選取模式" : "選取文字"}
    </button>
  );
}
