import { useCallback, useEffect, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import {
  ExternalLink,
  Maximize2,
  Minimize2,
  Monitor,
  RefreshCw,
  WifiOff,
} from "lucide-react";
import type { EmbedRDPWindowMode } from "../../api/types";
import { useInventoryStore } from "../../stores/inventoryStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useSftpStore } from "../../stores/sftpStore";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  registerReconnectTarget,
  unregisterReconnectTarget,
} from "../../utils/reconnectRegistry";

export interface RdpPanelParams {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  promptCredentials?: boolean;
}

export function RdpPanel({
  api: panelApi,
  params,
}: IDockviewPanelProps<RdpPanelParams>) {
  const viewportRef = useRef<HTMLDivElement>(null);
  const rafRef = useRef<number | null>(null);
  const sftpNotifiedRef = useRef(false);

  const info = useRdpStore((s) => s.embedPanels[params.panelId]);
  const popoutInfo = usePopoutStore((s) => s.popouts[params.panelId]);
  const popoutOpening = usePopoutStore((s) =>
    Boolean(s.openingPanels[params.panelId])
  );
  const host = useInventoryStore((s) =>
    s.hosts.find((h) => h.id === params.hostId)
  );
  const isXrdp = host?.rdp_options?.server_type === "xrdp";
  const occluded = useRdpStore((s) => s.occluded);
  const panelOccluded = useRdpStore(
    (s) => Object.keys(s.panelOcclusionReasons[params.panelId] ?? {}).length > 0
  );
  const launching = useRdpStore((s) =>
    Boolean(s.embedLaunchingPanels[params.panelId])
  );
  const openEmbedded = useRdpStore((s) => s.openEmbedded);
  const updateEmbeddedBounds = useRdpStore((s) => s.updateEmbeddedBounds);
  const setWindowMode = useRdpStore((s) => s.setWindowMode);
  const focusPopout = useRdpStore((s) => s.focusPopout);
  const reconnectCombo = useSettingsStore((s) => s.keybindings.reconnectSession);

  const [modeBusy, setModeBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const state = info?.state ?? "connecting";
  const windowMode: EmbedRDPWindowMode = info?.window_mode ?? "embedded";
  const isPoppedOutNative = !isXrdp && windowMode === "native-popout";
  const isPoppedOutWeb =
    isXrdp && (windowMode === "web-popout" || Boolean(popoutInfo));
  const isPoppedOut = isPoppedOutNative || isPoppedOutWeb;
  const canPopoutNative =
    !isXrdp &&
    windowMode !== "native-popout" &&
    (state === "connected" || state === "active");
  const canPopoutWeb =
    isXrdp &&
    !isPoppedOutWeb &&
    windowMode === "embedded" &&
    state === "active";
  const isConnecting = state === "connecting" || state === "connected";
  const isEnded = state === "disconnected" || state === "error";
  const effectiveOccluded =
    windowMode === "native-popout"
      ? false
      : windowMode === "web-popout"
        ? panelOccluded
        : occluded;

  const prevWindowModeRef = useRef<EmbedRDPWindowMode>(windowMode);
  const prevPoppedOutRef = useRef<boolean>(isPoppedOut);

  const measureAndSync = useCallback(() => {
    const currentMode =
      useRdpStore.getState().embedPanels[params.panelId]?.window_mode ??
      "embedded";
    if (
      currentMode === "native-popout" ||
      currentMode === "web-popout" ||
      Boolean(usePopoutStore.getState().popouts[params.panelId])
    ) {
      return;
    }

    const el = viewportRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const visible =
      Boolean(panelApi.isVisible) &&
      rect.width >= 20 &&
      rect.height >= 20;

    void updateEmbeddedBounds(params.panelId, {
      x: rect.left,
      y: rect.top,
      width: rect.width,
      height: rect.height,
      viewport_width: window.innerWidth,
      viewport_height: window.innerHeight,
      visible,
    });
  }, [panelApi, params.panelId, updateEmbeddedBounds]);

  const scheduleSync = useCallback(() => {
    if (rafRef.current !== null) {
      window.cancelAnimationFrame(rafRef.current);
    }
    rafRef.current = window.requestAnimationFrame(() => {
      rafRef.current = null;
      measureAndSync();
    });
  }, [measureAndSync]);

  useEffect(() => {
    const el = viewportRef.current;
    if (!el) return;

    const existing = useRdpStore.getState().embedPanels[params.panelId];
    if (!existing) {
      const rect = el.getBoundingClientRect();
      void openEmbedded({
        panel_id: params.panelId,
        host_id: params.hostId,
        prompt_credentials: Boolean(params.promptCredentials),
        bounds: {
          x: rect.left,
          y: rect.top,
          width: Math.max(rect.width, 64),
          height: Math.max(rect.height, 64),
          viewport_width: window.innerWidth,
          viewport_height: window.innerHeight,
          visible: Boolean(panelApi.isVisible),
        },
      }).catch(() => {});
    } else {
      scheduleSync();
    }

    const ro = new ResizeObserver(() => {
      scheduleSync();
    });
    ro.observe(el);

    const activeSub = panelApi.onDidActiveChange(() => {
      scheduleSync();
    });
    const visSub = panelApi.onDidVisibilityChange(() => {
      scheduleSync();
    });
    const dimSub = panelApi.onDidDimensionsChange(() => {
      scheduleSync();
    });
    const locSub = panelApi.onDidLocationChange(() => {
      scheduleSync();
    });
    window.addEventListener("resize", scheduleSync);

    return () => {
      if (rafRef.current !== null) {
        window.cancelAnimationFrame(rafRef.current);
      }
      ro.disconnect();
      activeSub.dispose();
      visSub.dispose();
      dimSub.dispose();
      locSub.dispose();
      window.removeEventListener("resize", scheduleSync);
    };
  }, [
    openEmbedded,
    panelApi,
    params.hostId,
    params.panelId,
    params.promptCredentials,
    scheduleSync,
  ]);

  // Re-sync viewport bounds cleanly whenever returning from popout to embedded.
  useEffect(() => {
    const prevMode = prevWindowModeRef.current;
    prevWindowModeRef.current = windowMode;
    const prevPoppedOut = prevPoppedOutRef.current;
    prevPoppedOutRef.current = isPoppedOut;
    if (prevMode !== windowMode || prevPoppedOut !== isPoppedOut) {
      setActionError(null);
    }
    if (
      ((prevMode === "native-popout" || prevMode === "web-popout") &&
        windowMode === "embedded") ||
      (prevPoppedOut && !isPoppedOut)
    ) {
      scheduleSync();
    }
  }, [isPoppedOut, scheduleSync, windowMode]);

  // Re-sync bounds after open() finishes (launching -> false) and whenever the
  // session reaches connected/active. Bounds updates are skipped while
  // launching, so this applies any resize/tab switch that happened meanwhile.
  useEffect(() => {
    if (!launching && (state === "connected" || state === "active")) {
      scheduleSync();
    }
  }, [launching, scheduleSync, state]);

  // Sync xRDP SFTP sidebar state when xRDP session becomes active (mirroring VncPanel.tsx).
  useEffect(() => {
    if (state !== "active") {
      sftpNotifiedRef.current = false;
      return;
    }
    if (
      isXrdp &&
      info?.sftp_available &&
      panelApi.isActive &&
      !sftpNotifiedRef.current
    ) {
      sftpNotifiedRef.current = true;
      useSftpStore.getState().onTerminalConnected(params.hostId);
    }
  }, [info?.sftp_available, isXrdp, panelApi, params.hostId, state]);

  const handleReconnect = useCallback(
    (promptCreds = false) => {
      setActionError(null);
      const el = viewportRef.current;
      const rect = el?.getBoundingClientRect() ?? {
        left: 0,
        top: 0,
        width: 800,
        height: 600,
      };
      void openEmbedded({
        panel_id: params.panelId,
        host_id: params.hostId,
        prompt_credentials: promptCreds || Boolean(params.promptCredentials),
        bounds: {
          x: rect.left,
          y: rect.top,
          width: Math.max(rect.width, 64),
          height: Math.max(rect.height, 64),
          viewport_width: window.innerWidth,
          viewport_height: window.innerHeight,
          visible: Boolean(panelApi.isVisible),
        },
      }).catch(() => {});
    },
    [openEmbedded, panelApi, params.hostId, params.panelId, params.promptCredentials]
  );

  useEffect(() => {
    registerReconnectTarget(params.panelId, {
      isDisconnected: isEnded && !isPoppedOut,
      isInputBlocked: false,
      reconnect: () => handleReconnect(false),
    });
    return () => unregisterReconnectTarget(params.panelId);
  }, [handleReconnect, isEnded, isPoppedOut, params.panelId]);

  async function handleSetWindowMode(targetMode: EmbedRDPWindowMode) {
    setModeBusy(true);
    setActionError(null);
    try {
      await setWindowMode(params.panelId, targetMode);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "切換 RDP 視窗模式失敗"
      );
    } finally {
      setModeBusy(false);
    }
  }

  async function handleFocusPopout() {
    setModeBusy(true);
    setActionError(null);
    try {
      if (isXrdp) {
        await usePopoutStore.getState().focusPopout(params.panelId);
      } else {
        await focusPopout(params.panelId);
      }
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "無法顯示獨立視窗"
      );
    } finally {
      setModeBusy(false);
    }
  }

  async function handleOpenWebPopout() {
    setActionError(null);
    try {
      await usePopoutStore.getState().openPopout({
        kind: "xrdp",
        panel_id: params.panelId,
        host_id: params.hostId,
        host_name: params.hostName,
        host_address: params.hostAddress,
        title: `${params.hostName} — xRDP — Testbench`,
      });
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "無法開啟獨立視窗"
      );
    }
  }

  async function handleCloseWebPopout() {
    setModeBusy(true);
    setActionError(null);
    try {
      await usePopoutStore.getState().closePopout(params.panelId);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "無法收回主視窗"
      );
    } finally {
      setModeBusy(false);
    }
  }

  return (
    <div className="flex h-full w-full flex-col bg-[var(--bg-terminal)]">
      {/* Slim 30px Control Toolbar */}
      <div className="flex h-[30px] shrink-0 items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 text-xs">
        <div className="flex min-w-0 items-center gap-2">
          <Monitor aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-rdp)]" />
          <span className="truncate font-medium text-[var(--text-primary)]">
            {params.hostName}
          </span>
          {isXrdp && (
            <span className="shrink-0 rounded border border-[var(--protocol-rdp)]/35 bg-[var(--protocol-rdp)]/10 px-1.5 py-0 text-[11px] text-[var(--protocol-rdp)]">
              xrdp
            </span>
          )}
          <span className="font-mono-tech hidden truncate text-[11px] text-[var(--text-muted)] sm:inline">
            {info?.target_addr || params.hostAddress}
          </span>
          {info?.tunneled && (
            <span className="shrink-0 rounded border border-[var(--accent)]/35 bg-[var(--accent)]/10 px-1.5 py-0 text-[11px] text-[var(--accent)]">
              SSH 跳板 ({info.jump_count})
            </span>
          )}
          {(host?.rdp_options?.keyboard_hook_mode ?? "remote") === "remote" && (
            <span
              title="點擊遠端桌面後，Alt+Tab 與 Win 鍵會直接送往遠端；按 Ctrl+Alt+Home（或 Ctrl+Alt+←/→）可立即跳出焦點回到 Testbench"
              className="hidden shrink-0 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0 text-[10px] text-[var(--text-muted)] xl:inline"
            >
              組合鍵→遠端 · Ctrl+Alt+Home 跳出
            </span>
          )}
          <span
            className={`shrink-0 rounded px-1.5 py-0 text-[11px] ${
              state === "active"
                ? "bg-[var(--status-active)]/15 text-[var(--status-active)]"
                : isConnecting
                  ? "bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                  : "bg-[var(--status-error)]/15 text-[var(--status-error)]"
            }`}
          >
            {state === "active"
              ? "已連線"
              : state === "connected"
                ? "登入中…"
                : state === "connecting"
                  ? "連線中…"
                  : state === "disconnected"
                    ? "已中斷"
                    : "錯誤"}
          </span>
          {!isPoppedOut && actionError && (
            <span
              role="alert"
              title={actionError}
              className="max-w-[200px] truncate rounded bg-[var(--status-error)]/15 px-1.5 py-0 text-[11px] text-[var(--status-error)]"
            >
              {actionError}
            </span>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {canPopoutNative && (
            <button
              type="button"
              disabled={modeBusy}
              onClick={() => void handleSetWindowMode("native-popout")}
              className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
              title="彈出獨立視窗"
            >
              <ExternalLink aria-hidden="true" className="h-3 w-3" />
              彈出獨立視窗
            </button>
          )}
          {canPopoutWeb && (
            <button
              type="button"
              disabled={popoutOpening}
              onClick={() => void handleOpenWebPopout()}
              className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
              title="彈出獨立視窗"
            >
              <ExternalLink aria-hidden="true" className="h-3 w-3" />
              彈出獨立視窗
            </button>
          )}
          {isPoppedOut && !isEnded && (
            <>
              <button
                type="button"
                disabled={modeBusy}
                onClick={() => void handleFocusPopout()}
                className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
                title="顯示獨立視窗"
              >
                <Maximize2 aria-hidden="true" className="h-3 w-3" />
                顯示獨立視窗
              </button>
              <button
                type="button"
                disabled={modeBusy}
                onClick={() =>
                  void (isPoppedOutWeb
                    ? handleCloseWebPopout()
                    : handleSetWindowMode("embedded"))
                }
                className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
                title="收回主視窗"
              >
                <Minimize2 aria-hidden="true" className="h-3 w-3" />
                收回主視窗
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => handleReconnect(false)}
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            title="重新連線內嵌 RDP"
          >
            <RefreshCw aria-hidden="true" className="h-3 w-3" />
            重新連線
          </button>
        </div>
      </div>

      {/* Native mstscax.dll Viewport Target */}
      <div
        ref={viewportRef}
        className="relative flex flex-1 items-center justify-center overflow-hidden bg-[var(--bg-terminal)]"
      >
        {isPoppedOut && !isEnded ? (
          <div className="z-10 max-w-md space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 text-center shadow-xl ring-1 ring-[var(--border-highlight)]">
            <div className="mx-auto flex h-9 w-9 items-center justify-center rounded-full bg-[var(--protocol-rdp)]/15 text-[var(--protocol-rdp)]">
              <Monitor aria-hidden="true" className="h-4 w-4" />
            </div>
            <div className="text-sm font-medium text-[var(--text-primary)]">
              {isPoppedOutWeb ? "xRDP 已在獨立視窗開啟" : "RDP 已在獨立視窗開啟"}
            </div>
            <div className="text-xs text-[var(--text-muted)]">
              關閉獨立視窗或點擊下方按鈕可收回主工作區，連線不會中斷。
            </div>
            {actionError && (
              <div
                role="alert"
                className="rounded bg-[var(--status-error)]/10 px-2.5 py-1.5 text-xs text-[var(--status-error)]"
              >
                {actionError}
              </div>
            )}
            <div className="flex flex-wrap justify-center gap-2 pt-1">
              <button
                type="button"
                disabled={modeBusy}
                onClick={() => void handleFocusPopout()}
                className="flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
              >
                <Maximize2 aria-hidden="true" className="h-3.5 w-3.5" />
                顯示獨立視窗
              </button>
              <button
                type="button"
                disabled={modeBusy}
                onClick={() =>
                  void (isPoppedOutWeb
                    ? handleCloseWebPopout()
                    : handleSetWindowMode("embedded"))
                }
                className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
              >
                <Minimize2 aria-hidden="true" className="h-3.5 w-3.5" />
                收回主視窗
              </button>
            </div>
          </div>
        ) : (
          <>
            {isConnecting && (
              <div
                role="status"
                aria-live="polite"
                className="pointer-events-none flex flex-col items-center gap-2 text-xs text-[var(--text-muted)]"
              >
                <div className="h-5 w-5 animate-spin motion-reduce:animate-none rounded-full border-2 border-[var(--protocol-rdp)] border-t-transparent" />
                <span>正在建立 RDP 內嵌連線…</span>
              </div>
            )}

            {(state === "active" || state === "connected") && effectiveOccluded && (
              <div className="pointer-events-none rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs text-[var(--text-muted)]">
                彈窗或選單顯示中，關閉後自動恢復遠端桌面畫面
              </div>
            )}
          </>
        )}

        {isEnded && (
          <div className="z-10 max-w-md space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 text-center shadow-xl ring-1 ring-[var(--border-highlight)]">
            <div className="mx-auto flex h-9 w-9 items-center justify-center rounded-full bg-[var(--status-error)]/15 text-[var(--status-error)]">
              <WifiOff aria-hidden="true" className="h-4 w-4" />
            </div>
            <div className="text-sm font-medium text-[var(--text-primary)]">
              {state === "disconnected" ? "RDP 連線已中斷" : "無法開啟內嵌 RDP"}
            </div>
            {info?.error && (
              <div className="font-mono-tech break-all text-xs text-[var(--text-muted)]">
                {info.error}
              </div>
            )}
            <div className="flex flex-wrap justify-center gap-2 pt-1">
              <button
                type="button"
                onClick={() => handleReconnect(false)}
                className="flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
              >
                <RefreshCw aria-hidden="true" className="h-3.5 w-3.5" />
                重新連線 ({formatKeyCombo(reconnectCombo)})
              </button>
              <button
                type="button"
                onClick={() => handleReconnect(true)}
                className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                手動輸入帳密重連
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
