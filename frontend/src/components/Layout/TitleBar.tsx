import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeftRight,
  ChevronDown,
  Copy,
  Download,
  FolderOpen,
  Info,
  Keyboard,
  LogOut,
  Minus,
  RefreshCw,
  Search,
  Settings,
  Square,
  SquareTerminal,
  X,
} from "lucide-react";
import {
  openDataDir,
  windowClose,
  windowIsMaximised,
  windowMinimise,
  windowToggleMaximise,
} from "../../runtime/desktop";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { useUpdaterStore } from "../../stores/updaterStore";
import { formatKeyCombo } from "../../utils/keybindings";
import { isLocalTerminalHostId } from "../../utils/localTerminal";
import type { SettingsTab } from "../Modals/SettingsModal";
import { BroadcastControl } from "../Workspace/BroadcastControl";
import { WorkspaceLayoutMenu } from "../Workspace/WorkspaceLayoutMenu";

interface TitleBarProps {
  onOpenSettings: (tab?: SettingsTab) => void;
  onOpenAbout: () => void;
  onOpenQuickSwitcher: () => void;
  onOpenDualSftp?: () => void;
  onOpenLocalTerminal?: () => void;
}

export function TestbenchLogo({ className = "h-4 w-4" }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <rect
        x="2"
        y="3"
        width="20"
        height="18"
        rx="4"
        fill="#1b2230"
        stroke="#3b9eff"
        strokeWidth="1.75"
      />
      <path
        d="M7 9.5L10.5 12.5L7 15.5"
        stroke="#2dd4bf"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M12.5 15.5H17"
        stroke="#e4e8f0"
        strokeWidth="2"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function TitleBar({
  onOpenSettings,
  onOpenAbout,
  onOpenQuickSwitcher,
  onOpenDualSftp,
  onOpenLocalTerminal,
}: TitleBarProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [maximized, setMaximized] = useState(false);
  const menuContainerRef = useRef<HTMLDivElement>(null);

  const quickSwitcherCombo = useSettingsStore(
    (s) => s.keybindings.quickSwitcher
  );
  const updaterStatus = useUpdaterStore((s) => s.status);
  const broadcastMode = useBroadcastStore((s) => s.mode);
  const termPanels = useTerminalStore((s) => s.panels);
  const popouts = usePopoutStore((s) => s.popouts);
  const showBroadcast = useMemo(
    () =>
      broadcastMode !== "off" ||
      Object.values(termPanels).some(
        (p) => !popouts[p.panelId] && !isLocalTerminalHostId(p.hostId)
      ),
    [broadcastMode, popouts, termPanels]
  );

  const handleBroadcastMenuOpenChange = useCallback((open: boolean) => {
    useRdpStore.getState().setOcclusionReason("broadcastMenu", open);
  }, []);

  const hasAvailableUpdate = updaterStatus.state === "available";
  const hasReadyUpdate = updaterStatus.state === "ready";
  const isDownloadingUpdate = updaterStatus.state === "downloading";
  const showUpdateDot =
    hasAvailableUpdate || hasReadyUpdate || isDownloadingUpdate;

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("topMenu", menuOpen);
    return () => {
      useRdpStore.getState().setOcclusionReason("topMenu", false);
    };
  }, [menuOpen]);

  useEffect(() => {
    let cancelled = false;
    const syncMax = () => {
      void windowIsMaximised()
        .then((val) => {
          if (!cancelled) setMaximized(val);
        })
        .catch(() => {});
    };
    syncMax();
    window.addEventListener("resize", syncMax);
    return () => {
      cancelled = true;
      window.removeEventListener("resize", syncMax);
    };
  }, []);

  useEffect(() => {
    if (!menuOpen) return;
    function onPointerDown(e: PointerEvent) {
      if (
        menuContainerRef.current &&
        !menuContainerRef.current.contains(e.target as Node)
      ) {
        setMenuOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setMenuOpen(false);
      }
    }
    function onWindowBlur() {
      setMenuOpen(false);
    }
    window.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onWindowBlur);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onWindowBlur);
    };
  }, [menuOpen]);

  function handleToggleMaximize() {
    void windowToggleMaximise()
      .then((next) => setMaximized(next))
      .catch(() => {});
  }

  let updateLabel = "檢查更新…";
  if (hasReadyUpdate && updaterStatus.latest) {
    updateLabel = `重啟套用更新 v${updaterStatus.latest.version}`;
  } else if (isDownloadingUpdate) {
    updateLabel = `正在下載更新 (${updaterStatus.percent}%)…`;
  } else if (hasAvailableUpdate && updaterStatus.latest) {
    updateLabel = `有新版本 v${updaterStatus.latest.version} 可更新`;
  }

  return (
    <header
      className="wails-drag relative z-50 flex h-[34px] shrink-0 select-none items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] pl-2"
      onDoubleClick={(e) => {
        if ((e.target as HTMLElement).closest(".wails-no-drag")) return;
        handleToggleMaximize();
      }}
    >
      {/* Left: Logo Dropdown Trigger */}
      <div ref={menuContainerRef} className="wails-no-drag relative flex items-center">
        <button
          type="button"
          onClick={() => setMenuOpen((v) => !v)}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          title="Testbench 選單"
          aria-label="Testbench 主選單"
          className={`relative flex items-center gap-1 rounded px-1.5 py-1 text-xs transition-colors ${
            menuOpen
              ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
              : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          }`}
        >
          <TestbenchLogo className="h-4 w-4 shrink-0" />
          <span className="font-semibold tracking-tight text-[var(--text-primary)]">
            Testbench
          </span>
          <ChevronDown
            aria-hidden="true"
            className={`h-3 w-3 text-[var(--text-muted)] transition-transform ${
              menuOpen ? "rotate-180" : ""
            }`}
          />
          {showUpdateDot && (
            <span
              aria-label="有可用的軟體更新"
              className={`absolute top-1 right-0.5 h-2 w-2 rounded-full ring-2 ring-[var(--bg-surface)] ${
                hasReadyUpdate
                  ? "bg-[var(--status-active)]"
                  : "bg-[var(--accent)]"
              }`}
            />
          )}
        </button>

        {menuOpen && (
          <div
            role="menu"
            aria-label="Testbench 系統選單"
            className="absolute top-full left-0 z-[80] mt-1 w-60 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] py-1 shadow-2xl ring-1 ring-[var(--border-highlight)]"
          >
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                onOpenSettings("general");
              }}
              className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Settings aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              <span>設定…</span>
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                onOpenSettings("keybindings");
              }}
              className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Keyboard aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              <span>快捷鍵設定…</span>
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                void openDataDir().catch(() => {});
              }}
              className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              <span>開啟資料目錄</span>
            </button>

            <div className="my-1 border-t border-[var(--border-subtle)]" />

            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                onOpenSettings("updates");
              }}
              className="flex w-full items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <span className="flex min-w-0 items-center gap-2.5">
                {isDownloadingUpdate ? (
                  <RefreshCw aria-hidden="true" className="h-3.5 w-3.5 shrink-0 animate-spin text-[var(--accent)]" />
                ) : (
                  <Download
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 shrink-0 ${
                      hasReadyUpdate
                        ? "text-[var(--status-active)]"
                        : hasAvailableUpdate
                          ? "text-[var(--accent)]"
                          : "text-[var(--text-muted)]"
                    }`}
                  />
                )}
                <span className="truncate">{updateLabel}</span>
              </span>
              {showUpdateDot && (
                <span
                  className={`h-2 w-2 shrink-0 rounded-full ${
                    hasReadyUpdate
                      ? "bg-[var(--status-active)]"
                      : "bg-[var(--accent)]"
                  }`}
                />
              )}
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                onOpenAbout();
              }}
              className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Info aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              <span>關於 Testbench</span>
            </button>

            <div className="my-1 border-t border-[var(--border-subtle)]" />
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenuOpen(false);
                void windowClose();
              }}
              className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--status-error)]"
            >
              <LogOut aria-hidden="true" className="h-3.5 w-3.5" />
              <span>結束</span>
            </button>
          </div>
        )}
      </div>

      {/* Center: Quick Switcher Pill & Broadcast Control */}
      <div className="flex flex-1 items-center justify-center gap-2 px-4">
        <button
          type="button"
          onClick={onOpenQuickSwitcher}
          title={`開啟快速切換 (${formatKeyCombo(quickSwitcherCombo)})`}
          className="wails-no-drag flex h-6 w-80 max-w-[46vw] items-center justify-between gap-2 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/80 px-2.5 text-[11px] text-[var(--text-muted)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-canvas)] hover:text-[var(--text-secondary)]"
        >
          <span className="flex min-w-0 items-center gap-1.5">
            <Search aria-hidden="true" className="h-3 w-3 shrink-0" />
            <span className="truncate">搜尋主機、已開分頁或執行動作…</span>
          </span>
          <kbd className="font-mono-tech shrink-0 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0 text-[10px] text-[var(--text-muted)]">
            {formatKeyCombo(quickSwitcherCombo)}
          </kbd>
        </button>
        <WorkspaceLayoutMenu />
        {onOpenDualSftp && (
          <button
            type="button"
            onClick={onOpenDualSftp}
            title="開啟雙欄 SFTP 跨機傳輸分頁"
            className="wails-no-drag flex h-6 items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/80 px-2 text-[11px] text-[var(--text-secondary)] transition-colors hover:border-[var(--accent)]/60 hover:bg-[var(--bg-canvas)] hover:text-[var(--text-primary)]"
          >
            <ArrowLeftRight aria-hidden="true" className="h-3 w-3 text-[var(--accent)]" />
            <span>雙欄傳輸</span>
          </button>
        )}
        {onOpenLocalTerminal && (
          <button
            type="button"
            onClick={onOpenLocalTerminal}
            title="開啟本機終端分頁"
            className="wails-no-drag flex h-6 items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/80 px-2 text-[11px] text-[var(--text-secondary)] transition-colors hover:border-[var(--accent)]/60 hover:bg-[var(--bg-canvas)] hover:text-[var(--text-primary)]"
          >
            <SquareTerminal
              aria-hidden="true"
              className="h-3 w-3 text-[var(--protocol-ssh)]"
            />
            <span>本機終端</span>
          </button>
        )}
        {showBroadcast && (
          <BroadcastControl
            variant="titlebar"
            onOpenChange={handleBroadcastMenuOpenChange}
          />
        )}
      </div>

      {/* Right: Native-style Window Caption Buttons */}
      <div className="wails-no-drag flex h-full shrink-0 items-center">
          <button
            type="button"
            onClick={() => void windowMinimise()}
            title="最小化"
            aria-label="最小化視窗"
            className="flex h-full w-11 items-center justify-center text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <Minus aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={handleToggleMaximize}
            title={maximized ? "向下還原" : "最大化"}
            aria-label={maximized ? "還原視窗大小" : "最大化視窗"}
            className="flex h-full w-11 items-center justify-center text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            {maximized ? (
              <Copy aria-hidden="true" className="h-3 w-3" />
            ) : (
              <Square aria-hidden="true" className="h-3 w-3" />
            )}
          </button>
          <button
            type="button"
            onClick={() => void windowClose()}
            title="關閉"
            aria-label="關閉視窗"
            className="flex h-full w-11 items-center justify-center text-[var(--text-secondary)] transition-colors hover:bg-[#c42b1c] hover:text-white"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
      </div>
    </header>
  );
}
