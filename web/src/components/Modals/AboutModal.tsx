import { useId, useRef } from "react";
import { Download, ExternalLink, FolderOpen, Keyboard, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import {
  getRuntimeConfig,
  isDesktop,
  openDataDir,
  openExternalURL,
} from "../../runtime/desktop";
import { useSettingsStore } from "../../stores/settingsStore";
import { useUpdaterStore } from "../../stores/updaterStore";
import { formatKeyCombo } from "../../utils/keybindings";
import { TestbenchLogo } from "../Layout/TitleBar";

interface AboutModalProps {
  open: boolean;
  onClose: () => void;
  onOpenUpdates: () => void;
  onOpenKeybindings: () => void;
}

const RELEASES_URL = "https://github.com/zwei-c/testbench/releases";

export function AboutModal({
  open,
  onClose,
  onOpenUpdates,
  onOpenKeybindings,
}: AboutModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);

  const runtimeCfg = getRuntimeConfig();
  const desktopMode = isDesktop();
  const keybindings = useSettingsStore((s) => s.keybindings);
  const updaterStatus = useUpdaterStore((s) => s.status);

  useDialogA11y({
    open,
    onClose,
    containerRef: dialogRef,
  });

  if (!open) return null;

  const displayVersion =
    runtimeCfg.version || updaterStatus.current_version || "dev";
  const hasUpdate =
    updaterStatus.state === "available" || updaterStatus.state === "ready";

  const quickTips = [
    { label: "快速切換主機／分頁", combo: keybindings.quickSwitcher },
    { label: "斷線畫面一鍵重連", combo: keybindings.reconnectSession },
    { label: "關閉目前分頁", combo: keybindings.closePanel },
    { label: "收合／展開側邊欄", combo: keybindings.toggleSidebar },
    { label: "終端機搜尋", combo: keybindings.terminalSearch },
  ];

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/65 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-lg rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <h2 id={titleId} className="text-sm font-semibold text-[var(--text-primary)]">
            關於 Testbench
          </h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="關閉關於視窗"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-4 p-4">
          <div className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/60 p-4">
            <div className="flex items-center gap-3">
              <TestbenchLogo className="h-10 w-10 shrink-0" />
              <div>
                <div className="flex items-center gap-2">
                  <span className="text-base font-semibold text-[var(--text-primary)]">
                    Testbench
                  </span>
                  <span className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[11px] text-[var(--accent)]">
                    v{displayVersion}
                  </span>
                </div>
                <p className="mt-0.5 text-xs text-[var(--text-muted)]">
                  SSH / SFTP / RDP / VNC 工程連線工作台 ·{" "}
                  {desktopMode
                    ? runtimeCfg.isPortable
                      ? "Portable 模式"
                      : "Desktop 模式"
                    : "Web 開發預覽"}
                </p>
              </div>
            </div>

            <button
              type="button"
              onClick={() => {
                onClose();
                onOpenUpdates();
              }}
              className={`flex shrink-0 items-center gap-1.5 rounded px-3 py-1.5 text-xs font-medium transition-colors ${
                hasUpdate
                  ? "bg-[var(--accent)] text-white hover:bg-[var(--accent-hover)]"
                  : "border border-[var(--border-strong)] bg-[var(--bg-elevated)] text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
              }`}
            >
              <Download aria-hidden="true" className="h-3.5 w-3.5" />
              {updaterStatus.state === "ready"
                ? "套用更新"
                : updaterStatus.state === "available" && updaterStatus.latest
                  ? `更新至 v${updaterStatus.latest.version}`
                  : "檢查更新"}
            </button>
          </div>

          {desktopMode && runtimeCfg.dataDir && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/40 px-3 py-2 text-xs">
              <div className="min-w-0 flex-1">
                <div className="text-[11px] text-[var(--text-muted)]">資料目錄</div>
                <div
                  className="font-mono-tech truncate text-xs text-[var(--text-secondary)]"
                  title={runtimeCfg.dataDir}
                >
                  {runtimeCfg.dataDir}
                </div>
              </div>
              <button
                type="button"
                onClick={() => void openDataDir().catch(() => {})}
                className="flex shrink-0 items-center gap-1 rounded border border-[var(--border-subtle)] px-2.5 py-1 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <FolderOpen aria-hidden="true" className="h-3.5 w-3.5" />
                開啟
              </button>
            </div>
          )}

          <div className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/40 p-3">
            <div className="mb-2 flex items-center justify-between">
              <span className="text-xs font-semibold text-[var(--text-primary)]">
                常用快捷鍵速查
              </span>
              <button
                type="button"
                onClick={() => {
                  onClose();
                  onOpenKeybindings();
                }}
                className="flex items-center gap-1 text-[11px] text-[var(--accent)] hover:underline"
              >
                <Keyboard aria-hidden="true" className="h-3 w-3" />
                自訂快捷鍵
              </button>
            </div>
            <div className="space-y-1.5">
              {quickTips.map((item) => (
                <div
                  key={item.label}
                  className="flex items-center justify-between text-xs"
                >
                  <span className="text-[var(--text-secondary)]">{item.label}</span>
                  <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[11px] text-[var(--text-primary)]">
                    {formatKeyCombo(item.combo)}
                  </kbd>
                </div>
              ))}
            </div>
          </div>

          <div className="flex items-center justify-between pt-1 text-xs text-[var(--text-muted)]">
            <span>MIT License · Pure Go + WebView2</span>
            <button
              type="button"
              onClick={() => void openExternalURL(RELEASES_URL)}
              className="flex items-center gap-1 text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
            >
              <ExternalLink aria-hidden="true" className="h-3.5 w-3.5" />
              GitHub Releases
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
