import { useCallback, useEffect, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import { RefreshCw, Search, WifiOff } from "lucide-react";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { SearchBar } from "./SearchBar";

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

  const meta = useTerminalStore((s) => s.panels[params.panelId]);

  const toggleSearch = useCallback(() => {
    setSearchOpen((prev) => !prev);
  }, []);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    terminalRegistry.attachDom(params.panelId, el, toggleSearch);

    let debounceTimer: number | null = null;
    const observer = new ResizeObserver(() => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      debounceTimer = window.setTimeout(() => {
        terminalRegistry.fitAndSync(params.panelId);
      }, 50);
    });
    observer.observe(el);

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
      activeSub.dispose();
      terminalRegistry.detachDom(params.panelId, el);
    };
  }, [params.panelId, panelApi, toggleSearch]);

  const status = meta?.status ?? "connecting";
  const isDetached = status === "detached";
  const isDisconnected = status === "disconnected" || status === "error";

  function handleReconnect() {
    void terminalRegistry.startNewSession(
      params.panelId,
      params.hostId,
      params.hostName,
      params.hostAddress,
      true
    );
  }

  return (
    <div className="relative flex h-full w-full flex-col bg-[var(--bg-terminal)]">
      {/* Transient / Disconnected Banner */}
      {(isDetached || isDisconnected) && (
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
              重新連線
            </button>
          )}
        </div>
      )}

      {/* Search Overlay */}
      {searchOpen && (
        <SearchBar
          panelId={params.panelId}
          onClose={() => setSearchOpen(false)}
        />
      )}

      {/* Subtle search trigger */}
      {!searchOpen && !isDetached && !isDisconnected && (
        <button
          type="button"
          onClick={() => setSearchOpen(true)}
          title="搜尋終端輸出 (Ctrl+Shift+F)"
          aria-label="搜尋終端輸出"
          className="absolute top-2 right-3 z-10 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 p-1 text-[var(--text-muted)] opacity-50 transition-opacity hover:opacity-100 hover:text-[var(--text-primary)] focus-visible:opacity-100"
        >
          <Search aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}

      {/* Terminal Mount Container */}
      <div ref={containerRef} className="min-h-0 flex-1 overflow-hidden" />
    </div>
  );
}
