import { useCallback, useEffect, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import {
  ExternalLink,
  Maximize2,
  Minimize2,
  RefreshCw,
  Search,
  Terminal as TerminalIcon,
  WifiOff,
} from "lucide-react";
import { isDesktop } from "../../runtime/desktop";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  registerReconnectTarget,
  unregisterReconnectTarget,
} from "../../utils/reconnectRegistry";
import { SearchBar } from "./SearchBar";
import { TerminalSizeMenu } from "./TerminalSizeMenu";

export interface TerminalPanelParams {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
}

export function TerminalPanel({
  api: panelApi,
  params,
}: IDockviewPanelProps<TerminalPanelParams>) {
  const containerRef = useRef<HTMLDivElement>(null);
  const [searchOpen, setSearchOpen] = useState(false);
  const [popoutError, setPopoutError] = useState<string | null>(null);
  const [popoutBusy, setPopoutBusy] = useState(false);

  const meta = useTerminalStore((s) => s.panels[params.panelId]);
  const popoutInfo = usePopoutStore((s) => s.popouts[params.panelId]);
  const popoutOpening = usePopoutStore((s) =>
    Boolean(s.openingPanels[params.panelId])
  );
  const reconnectCombo = useSettingsStore((s) => s.keybindings.reconnectSession);
  const terminalSearchCombo = useSettingsStore(
    (s) => s.keybindings.terminalSearch
  );
  const prevPoppedOutRef = useRef(Boolean(popoutInfo));

  const toggleSearch = useCallback(() => {
    setSearchOpen((prev) => !prev);
  }, []);

  const handleSizeMenuOpenChange = useCallback((open: boolean) => {
    useRdpStore.getState().setOcclusionReason("termSizeMenu", open);
  }, []);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    terminalRegistry.attachDom(params.panelId, el, toggleSearch);

    let debounceTimer: number | null = null;
    const scheduleFit = () => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      debounceTimer = window.setTimeout(() => {
        debounceTimer = null;
        terminalRegistry.fitAndSync(params.panelId);
      }, 50);
    };

    const observer = new ResizeObserver(scheduleFit);
    observer.observe(el);

    const dimSub = panelApi.onDidDimensionsChange(scheduleFit);
    const visSub = panelApi.onDidVisibilityChange((ev) => {
      if (ev.isVisible) {
        requestAnimationFrame(() => {
          terminalRegistry.fitAndSync(params.panelId);
        });
      }
    });
    const activeSub = panelApi.onDidActiveChange((ev) => {
      if (ev.isActive) {
        requestAnimationFrame(() => {
          terminalRegistry.fitAndSync(params.panelId);
          terminalRegistry.focus(params.panelId);
        });
      }
    });

    return () => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      observer.disconnect();
      dimSub.dispose();
      visSub.dispose();
      activeSub.dispose();
      terminalRegistry.detachDom(params.panelId, el);
    };
  }, [params.panelId, panelApi, toggleSearch]);

  useEffect(() => {
    const isPopped = Boolean(popoutInfo);
    const wasPopped = prevPoppedOutRef.current;
    prevPoppedOutRef.current = isPopped;
    if (wasPopped && !isPopped) {
      setPopoutError(null);
      requestAnimationFrame(() => {
        terminalRegistry.fitAndSync(params.panelId, true);
        terminalRegistry.focus(params.panelId);
      });
    }
  }, [params.panelId, popoutInfo]);

  const status = meta?.status ?? "connecting";
  const isDetached = status === "detached";
  const isDisconnected = status === "disconnected" || status === "error";
  const canPopout =
    isDesktop() &&
    !popoutInfo &&
    Boolean(meta?.sessionId) &&
    (status === "active" || status === "connecting");

  const handleReconnect = useCallback(() => {
    void terminalRegistry.startNewSession(
      params.panelId,
      params.hostId,
      params.hostName,
      params.hostAddress,
      true
    );
  }, [params.hostAddress, params.hostId, params.hostName, params.panelId]);

  useEffect(() => {
    registerReconnectTarget(params.panelId, {
      isDisconnected: isDisconnected && !popoutInfo,
      isInputBlocked: searchOpen,
      isTerminal: true,
      reconnect: handleReconnect,
    });
    return () => unregisterReconnectTarget(params.panelId);
  }, [handleReconnect, isDisconnected, params.panelId, popoutInfo, searchOpen]);

  async function handlePopout() {
    if (!meta?.sessionId) return;
    setPopoutError(null);
    const detached = terminalRegistry.detachForPopout(params.panelId);
    if (!detached) return;
    try {
      await usePopoutStore.getState().openPopout({
        kind: "ssh",
        panel_id: params.panelId,
        host_id: params.hostId,
        host_name: params.hostName,
        host_address: params.hostAddress,
        session_id: detached.sessionId,
        title: `${params.hostName} — SSH — Testbench`,
      });
    } catch (err) {
      terminalRegistry.reattachFromPopout(params.panelId);
      setPopoutError(err instanceof Error ? err.message : "無法開啟獨立視窗");
    }
  }

  async function handleFocusPopout() {
    setPopoutBusy(true);
    setPopoutError(null);
    try {
      await usePopoutStore.getState().focusPopout(params.panelId);
    } catch (err) {
      setPopoutError(err instanceof Error ? err.message : "無法顯示獨立視窗");
    } finally {
      setPopoutBusy(false);
    }
  }

  async function handleClosePopout() {
    setPopoutBusy(true);
    setPopoutError(null);
    try {
      await usePopoutStore.getState().closePopout(params.panelId);
    } catch (err) {
      setPopoutError(err instanceof Error ? err.message : "無法收回主視窗");
    } finally {
      setPopoutBusy(false);
    }
  }

  return (
    <div className="relative flex h-full w-full flex-col bg-[var(--bg-terminal)]">
      {/* Popout Error Banner */}
      {popoutError && !popoutInfo && (
        <div
          role="alert"
          className="z-10 flex items-center justify-between border-b border-[var(--status-error)]/40 bg-[var(--status-error)]/15 px-3 py-1.5 text-xs text-[var(--text-primary)]"
        >
          <span className="truncate">{popoutError}</span>
          <button
            type="button"
            onClick={() => setPopoutError(null)}
            className="ml-3 shrink-0 text-[11px] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
          >
            關閉
          </button>
        </div>
      )}

      {/* Transient / Disconnected Banner */}
      {!popoutInfo && (isDetached || isDisconnected) && (
        <div
          role="status"
          aria-live="polite"
          className={`z-10 flex items-center justify-between border-b px-3 py-1.5 text-xs ${
            isDetached
              ? "border-[var(--status-warn)]/40 bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
              : "border-[var(--status-error)]/40 bg-[var(--status-error)]/15 text-[var(--text-primary)]"
          }`}
        >
          <div className="flex min-w-0 items-center gap-2">
            <WifiOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">
              {meta?.errorMessage ||
                (isDetached ? "連線暫時中斷，正在嘗試重連…" : "SSH 連線已中斷")}
            </span>
          </div>
          {isDisconnected && (
            <button
              type="button"
              onClick={handleReconnect}
              className="ml-3 flex shrink-0 items-center gap-1 rounded bg-[var(--accent)] px-2.5 py-1 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
            >
              <RefreshCw aria-hidden="true" className="h-3 w-3" />
              重新連線 ({formatKeyCombo(reconnectCombo)})
            </button>
          )}
        </div>
      )}

      {/* Search Overlay */}
      {!popoutInfo && searchOpen && (
        <SearchBar
          panelId={params.panelId}
          onClose={() => setSearchOpen(false)}
        />
      )}

      {/* Subtle top-right action triggers */}
      {!popoutInfo && !searchOpen && !isDetached && !isDisconnected && (
        <div className="absolute top-2 right-3 z-10 flex items-center gap-1">
          <TerminalSizeMenu
            panelId={params.panelId}
            variant="overlay"
            onOpenChange={handleSizeMenuOpenChange}
          />
          {canPopout && (
            <button
              type="button"
              disabled={popoutOpening}
              onClick={() => void handlePopout()}
              title="彈出獨立視窗"
              aria-label="彈出獨立視窗"
              className="flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 px-1.5 py-1 text-[11px] text-[var(--text-muted)] opacity-60 transition-opacity hover:opacity-100 hover:text-[var(--text-primary)] focus-visible:opacity-100 disabled:opacity-40"
            >
              <ExternalLink aria-hidden="true" className="h-3.5 w-3.5" />
              <span>彈出獨立視窗</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => setSearchOpen(true)}
            title={`搜尋終端輸出 (${formatKeyCombo(terminalSearchCombo)})`}
            aria-label="搜尋終端輸出"
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 p-1 text-[var(--text-muted)] opacity-60 transition-opacity hover:opacity-100 hover:text-[var(--text-primary)] focus-visible:opacity-100"
          >
            <Search aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {/* Popout Placeholder */}
      {popoutInfo && (
        <div className="flex flex-1 items-center justify-center p-6">
          <div className="max-w-md space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 text-center shadow-xl ring-1 ring-[var(--border-highlight)]">
            <div className="mx-auto flex h-9 w-9 items-center justify-center rounded-full bg-[var(--protocol-ssh)]/15 text-[var(--protocol-ssh)]">
              <TerminalIcon aria-hidden="true" className="h-4 w-4" />
            </div>
            <div className="text-sm font-medium text-[var(--text-primary)]">
              SSH 終端已在獨立視窗開啟
            </div>
            <div className="text-xs text-[var(--text-muted)]">
              關閉獨立視窗或點擊下方按鈕可收回主工作區，連線與 SFTP 工作階段不會中斷。
            </div>
            {popoutError && (
              <div
                role="alert"
                className="rounded bg-[var(--status-error)]/10 px-2.5 py-1.5 text-xs text-[var(--status-error)]"
              >
                {popoutError}
              </div>
            )}
            <div className="flex flex-wrap justify-center gap-2 pt-1">
              <button
                type="button"
                disabled={popoutBusy}
                onClick={() => void handleFocusPopout()}
                className="flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
              >
                <Maximize2 aria-hidden="true" className="h-3.5 w-3.5" />
                顯示獨立視窗
              </button>
              <button
                type="button"
                disabled={popoutBusy}
                onClick={() => void handleClosePopout()}
                className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
              >
                <Minimize2 aria-hidden="true" className="h-3.5 w-3.5" />
                收回主視窗
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Terminal Mount Container */}
      <div
        ref={containerRef}
        className={popoutInfo ? "hidden" : "min-h-0 flex-1 overflow-hidden"}
      />
    </div>
  );
}
