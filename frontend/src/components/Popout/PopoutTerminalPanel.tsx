import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import { RefreshCw, WifiOff } from "lucide-react";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { isLocalTerminalHostId } from "../../utils/localTerminal";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  getBroadcastGroupMeta,
  getPanelBroadcastHighlight,
} from "../../utils/broadcast";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  registerReconnectTarget,
  unregisterReconnectTarget,
} from "../../utils/reconnectRegistry";
import { buildBroadcastCandidates } from "../Workspace/BroadcastControl";
import { SearchBar } from "../Workspace/SearchBar";

export interface PopoutTerminalPanelParams {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  windowId: string;
  initialSessionId?: string;
  onSessionUpdated?: (panelId: string, sessionId: string) => void;
}

export function PopoutTerminalPanel({
  api: panelApi,
  params,
}: IDockviewPanelProps<PopoutTerminalPanelParams>) {
  const containerRef = useRef<HTMLDivElement>(null);
  const [searchOpen, setSearchOpen] = useState(false);

  const meta = useTerminalStore((s) => s.panels[params.panelId]);
  const termPanels = useTerminalStore((s) => s.panels);
  const activePanelId = useTerminalStore((s) => s.activePanelId);
  const broadcastMode = useBroadcastStore((s) => s.mode);
  const broadcastVisibleOnly = useBroadcastStore((s) => s.visibleOnly);
  const broadcastGroups = useBroadcastStore((s) => s.panelGroups);
  const popouts = usePopoutStore((s) => s.popouts);
  const reconnectCombo = useSettingsStore((s) => s.keybindings.reconnectSession);

  const lastReportedSessionRef = useRef<string>(
    params.initialSessionId || meta?.sessionId || ""
  );

  const toggleSearch = useCallback(() => {
    setSearchOpen((prev) => !prev);
  }, []);

  useEffect(() => {
    const nextSid = meta?.sessionId || "";
    if (!nextSid || nextSid === lastReportedSessionRef.current) {
      return;
    }
    lastReportedSessionRef.current = nextSid;
    params.onSessionUpdated?.(params.panelId, nextSid);
  }, [meta?.sessionId, params]);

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
        terminalRegistry.refreshVisible(params.panelId);
      }
    });
    const activeSub = panelApi.onDidActiveChange((ev) => {
      if (ev.isActive) {
        terminalRegistry.refreshVisible(params.panelId);
        requestAnimationFrame(() => {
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
  }, [panelApi, params.panelId, toggleSearch]);

  const status = meta?.status ?? "connecting";
  const isAutoReconnecting = Boolean(meta?.autoReconnectActive);
  const isDialingReconnect = isAutoReconnecting && !meta?.autoReconnectNextAt;
  const isDetached = !isAutoReconnecting && status === "detached";
  const isDisconnected =
    !isAutoReconnecting && (status === "disconnected" || status === "error");

  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!meta?.autoReconnectActive || !meta?.autoReconnectNextAt) {
      return;
    }
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 500);
    return () => window.clearInterval(timer);
  }, [meta?.autoReconnectActive, meta?.autoReconnectNextAt]);

  const remainingSec =
    meta?.autoReconnectNextAt != null
      ? Math.max(1, Math.ceil((meta.autoReconnectNextAt - nowMs) / 1000))
      : 0;

  const broadcastHighlight = useMemo(
    () =>
      getPanelBroadcastHighlight({
        panelId: params.panelId,
        activePanelId,
        mode: broadcastMode,
        visibleOnly: broadcastVisibleOnly,
        panelGroups: broadcastGroups,
        panels: buildBroadcastCandidates(termPanels, popouts),
      }),
    [
      activePanelId,
      broadcastGroups,
      broadcastMode,
      broadcastVisibleOnly,
      params.panelId,
      popouts,
      termPanels,
    ]
  );
  const broadcastMeta = getBroadcastGroupMeta(
    broadcastMode === "group"
      ? broadcastHighlight.activeGroupId
      : broadcastHighlight.groupId
  );
  const broadcastColor =
    broadcastMode === "group" && broadcastMeta ? broadcastMeta.color : "#f5a623";
  const showBroadcastCue = broadcastHighlight.isReceiving;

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
      isDisconnected: isDisconnected || isAutoReconnecting,
      isInputBlocked: searchOpen,
      isTerminal: true,
      reconnect: handleReconnect,
    });
    return () => unregisterReconnectTarget(params.panelId);
  }, [handleReconnect, isAutoReconnecting, isDisconnected, params.panelId, searchOpen]);

  return (
    <div className="relative flex h-full w-full flex-col bg-[var(--bg-terminal)]">
      {(isAutoReconnecting || isDetached || isDisconnected) && (
        <div
          role="status"
          aria-live="polite"
          className={`z-10 flex items-center justify-between border-b px-3 py-1.5 text-xs ${
            isAutoReconnecting || isDetached
              ? "border-[var(--status-warn)]/40 bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
              : "border-[var(--status-error)]/40 bg-[var(--status-error)]/15 text-[var(--text-primary)]"
          }`}
        >
          <div className="flex min-w-0 items-center gap-2">
            <WifiOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
            <span
              className="truncate"
              title={meta?.errorMessage || undefined}
            >
              {isAutoReconnecting
                ? isDialingReconnect
                  ? `正在進行第 ${meta?.autoReconnectAttempt ?? 1} 次自動重連…`
                  : `連線中斷，將於 ${remainingSec} 秒後進行第 ${meta?.autoReconnectAttempt ?? 1} 次自動重連${
                      meta?.errorMessage ? `（${meta.errorMessage}）` : ""
                    }`
                : meta?.errorMessage ||
                  (isDetached
                    ? "連線暫時中斷，正在嘗試重連…"
                    : isLocalTerminalHostId(params.hostId)
                      ? "本機終端已結束"
                      : "SSH 連線已結束")}
            </span>
          </div>
          {isAutoReconnecting ? (
            <div className="ml-3 flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                disabled={isDialingReconnect}
                onClick={handleReconnect}
                className="flex items-center gap-1 rounded bg-[var(--accent)] px-2.5 py-1 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
              >
                <RefreshCw
                  aria-hidden="true"
                  className={`h-3 w-3 ${isDialingReconnect ? "animate-spin" : ""}`}
                />
                立即重連 ({formatKeyCombo(reconnectCombo)})
              </button>
              <button
                type="button"
                onClick={() => terminalRegistry.cancelAutoReconnect(params.panelId)}
                className="rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-2.5 py-1 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                停止自動重連
              </button>
            </div>
          ) : (
            isDisconnected && (
              <button
                type="button"
                onClick={handleReconnect}
                className="ml-3 flex shrink-0 items-center gap-1 rounded bg-[var(--accent)] px-2.5 py-1 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
              >
                <RefreshCw aria-hidden="true" className="h-3 w-3" />
                重新連線 ({formatKeyCombo(reconnectCombo)})
              </button>
            )
          )}
        </div>
      )}

      {searchOpen && (
        <SearchBar
          panelId={params.panelId}
          onClose={() => setSearchOpen(false)}
        />
      )}

      <div ref={containerRef} className="min-h-0 flex-1 overflow-hidden" />

      {meta?.notice && (
        <div
          role="status"
          aria-live="polite"
          className="pointer-events-none absolute bottom-3 left-1/2 z-30 max-w-[calc(100%-1.5rem)] -translate-x-1/2 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)]/95 px-3 py-1.5 text-center text-[11px] text-[var(--text-primary)] shadow-xl ring-1 ring-[var(--border-highlight)] backdrop-blur-sm"
        >
          {meta.notice}
        </div>
      )}

      {showBroadcastCue && (
        <div
          style={{ boxShadow: `inset 0 0 0 2px ${broadcastColor}` }}
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 z-10"
        />
      )}
    </div>
  );
}
