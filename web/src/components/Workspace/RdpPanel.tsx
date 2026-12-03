import { useCallback, useEffect, useRef } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import {
  Monitor,
  RefreshCw,
  WifiOff,
} from "lucide-react";
import { useRdpStore } from "../../stores/rdpStore";
import { useInventoryStore } from "../../stores/inventoryStore";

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

  const info = useRdpStore((s) => s.embedPanels[params.panelId]);
  const host = useInventoryStore((s) =>
    s.hosts.find((h) => h.id === params.hostId)
  );
  const isXrdp = host?.rdp_options?.server_type === "xrdp";
  const occluded = useRdpStore((s) => s.occluded);
  const openEmbedded = useRdpStore((s) => s.openEmbedded);
  const updateEmbeddedBounds = useRdpStore((s) => s.updateEmbeddedBounds);

  const measureAndSync = useCallback(() => {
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

  function handleReconnect(promptCreds = false) {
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
  }

  const state = info?.state ?? "connecting";
  const isConnecting = state === "connecting" || state === "connected";
  const isEnded = state === "disconnected" || state === "error";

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
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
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

        {(state === "active" || state === "connected") && occluded && (
          <div className="pointer-events-none rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs text-[var(--text-muted)]">
            彈窗或選單顯示中，關閉後自動恢復遠端桌面畫面
          </div>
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
                重新連線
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
