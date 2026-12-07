import { Suspense, lazy, useEffect, useRef } from "react";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type IDockviewPanelHeaderProps,
  type IDockviewPanelProps,
} from "dockview-react";
import { Monitor, Plus, ScreenShare, Terminal, X } from "lucide-react";
import { ErrorBoundary } from "../ErrorBoundary";
import {
  loadPersistedPanels,
  useTerminalStore,
} from "../../stores/terminalStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useVncStore } from "../../stores/vncStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { useSftpStore } from "../../stores/sftpStore";
import { RdpPanel, type RdpPanelParams } from "./RdpPanel";
import {
  TerminalPanel,
  type TerminalPanelParams,
} from "./TerminalPanel";
import type { VncPanelParams } from "./VncPanel";

const LazyVncPanel = lazy(() =>
  import("./VncPanel").then((m) => ({ default: m.VncPanel }))
);

function TerminalTab({ api, params }: IDockviewPanelHeaderProps<TerminalPanelParams>) {
  const meta = useTerminalStore((s) => s.panels[params.panelId]);
  const status = meta?.status ?? "connecting";

  const dotClass =
    status === "active"
      ? "bg-[var(--status-active)]"
      : status === "connecting" || status === "detached"
        ? "bg-[var(--status-warn)] animate-pulse motion-reduce:animate-none"
        : "bg-[var(--status-error)]";

  return (
    <div
      className="flex h-full w-full items-center gap-2 px-3 select-none"
      onMouseDown={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
        }
      }}
      onAuxClick={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
          api.close();
        }
      }}
      title={
        meta?.banner
          ? `${params.hostName} (${params.hostAddress})\n${meta.banner}`
          : `${params.hostName} (${params.hostAddress})`
      }
    >
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
      <span className="max-w-[180px] truncate text-[13px] font-medium">
        {params.hostName}
      </span>
      <button
        type="button"
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          api.close();
        }}
        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        title="關閉分頁"
        aria-label={`關閉 ${params.hostName} 分頁`}
      >
        <X aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>
  );
}

function RdpTab({ api, params }: IDockviewPanelHeaderProps<RdpPanelParams>) {
  const info = useRdpStore((s) => s.embedPanels[params.panelId]);
  const state = info?.state ?? "connecting";

  const dotClass =
    state === "active"
      ? "bg-[var(--status-active)]"
      : state === "connecting" || state === "connected"
        ? "bg-[var(--status-warn)] animate-pulse motion-reduce:animate-none"
        : "bg-[var(--status-error)]";

  return (
    <div
      className="flex h-full w-full items-center gap-1.5 px-3 select-none"
      onMouseDown={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
        }
      }}
      onAuxClick={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
          api.close();
        }
      }}
      title={`${params.hostName} (${info?.target_addr || params.hostAddress})`}
    >
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
      <Monitor aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-rdp)]" />
      <span className="max-w-[180px] truncate text-[13px] font-medium">
        {params.hostName}
      </span>
      <button
        type="button"
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          api.close();
        }}
        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        title="關閉分頁"
        aria-label={`關閉 ${params.hostName} 分頁`}
      >
        <X aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>
  );
}

function VncTab({ api, params }: IDockviewPanelHeaderProps<VncPanelParams>) {
  const info = useVncStore((s) => s.panels[params.panelId]);
  const state = info?.state ?? "connecting";

  const dotClass =
    state === "active"
      ? "bg-[var(--status-active)]"
      : state === "connecting" || state === "auth_required"
        ? "bg-[var(--status-warn)] animate-pulse motion-reduce:animate-none"
        : "bg-[var(--status-error)]";

  return (
    <div
      className="flex h-full w-full items-center gap-1.5 px-3 select-none"
      onMouseDown={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
        }
      }}
      onAuxClick={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
          api.close();
        }
      }}
      title={`${params.hostName} (${info?.targetAddr || params.hostAddress})`}
    >
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
      <ScreenShare aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-vnc)]" />
      <span className="max-w-[180px] truncate text-[13px] font-medium">
        {params.hostName}
      </span>
      <button
        type="button"
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          api.close();
        }}
        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        title="關閉分頁"
        aria-label={`關閉 ${params.hostName} 分頁`}
      >
        <X aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>
  );
}

function SafeTerminalPanel(props: IDockviewPanelProps<TerminalPanelParams>) {
  return (
    <ErrorBoundary compact title="SSH 終端面板發生錯誤">
      <TerminalPanel {...props} />
    </ErrorBoundary>
  );
}

function SafeRdpPanel(props: IDockviewPanelProps<RdpPanelParams>) {
  return (
    <ErrorBoundary compact title="RDP 面板發生錯誤">
      <RdpPanel {...props} />
    </ErrorBoundary>
  );
}

function SafeVncPanel(props: IDockviewPanelProps<VncPanelParams>) {
  return (
    <ErrorBoundary compact title="VNC 面板發生錯誤">
      <Suspense
        fallback={
          <div className="flex h-full w-full items-center justify-center bg-[var(--bg-terminal)] text-xs text-[var(--text-muted)]">
            載入 VNC 模組中…
          </div>
        }
      >
        <LazyVncPanel {...props} />
      </Suspense>
    </ErrorBoundary>
  );
}

const COMPONENTS = {
  terminal: SafeTerminalPanel,
  rdp: SafeRdpPanel,
  vnc: SafeVncPanel,
};

const TAB_COMPONENTS = {
  terminalTab: TerminalTab,
  rdpTab: RdpTab,
  vncTab: VncTab,
};

interface DockWorkspaceProps {
  onReady: (api: DockviewApi) => void;
  onNewHost: () => void;
}

export function DockWorkspace({ onReady, onNewHost }: DockWorkspaceProps) {
  const panelsCount = useTerminalStore((s) => Object.keys(s.panels).length);
  const embedRdpCount = useRdpStore((s) => Object.keys(s.embedPanels).length);
  const vncCount = useVncStore((s) => Object.keys(s.panels).length);
  const restoredRef = useRef(false);
  const dockDisposablesRef = useRef<Array<{ dispose: () => void }>>([]);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    onReady(api);

    for (const d of dockDisposablesRef.current) {
      d.dispose();
    }
    let layoutTimer: number | null = null;
    let layoutRaf: number | null = null;
    dockDisposablesRef.current = [
      api.onDidLayoutChange(() => {
        if (layoutTimer !== null) {
          window.clearTimeout(layoutTimer);
        }
        layoutTimer = window.setTimeout(() => {
          layoutTimer = null;
          if (layoutRaf !== null) {
            window.cancelAnimationFrame(layoutRaf);
          }
          layoutRaf = window.requestAnimationFrame(() => {
            layoutRaf = null;
            terminalRegistry.fitAllVisible();
          });
        }, 60);
      }),
      {
        dispose: () => {
          if (layoutTimer !== null) {
            window.clearTimeout(layoutTimer);
            layoutTimer = null;
          }
          if (layoutRaf !== null) {
            window.cancelAnimationFrame(layoutRaf);
            layoutRaf = null;
          }
        },
      },
      api.onDidRemovePanel((panel) => {
        const notifyIfAllSftpPanelsClosed = () => {
          const remainingTerm = Object.keys(
            useTerminalStore.getState().panels
          ).length;
          const remainingVnc = Object.keys(
            useVncStore.getState().panels
          ).length;
          const remainingSftpRdp = Object.values(
            useRdpStore.getState().embedPanels
          ).filter((p) => p.sftp_available).length;
          if (remainingTerm + remainingVnc + remainingSftpRdp === 0) {
            useSftpStore.getState().onAllTerminalsClosed();
          }
        };

        if (usePopoutStore.getState().popouts[panel.id]) {
          void usePopoutStore.getState().closePopout(panel.id).catch(() => {});
        }
        if (panel.id.startsWith("rdp-")) {
          void useRdpStore.getState().closeEmbedded(panel.id);
          notifyIfAllSftpPanelsClosed();
          return;
        }
        if (panel.id.startsWith("vnc-")) {
          void useVncStore.getState().closePanelSession(panel.id);
          notifyIfAllSftpPanelsClosed();
          return;
        }
        terminalRegistry.disposePanel(panel.id);
        notifyIfAllSftpPanelsClosed();
      }),
      api.onDidActivePanelChange((panel) => {
        const nextId = panel?.id ?? null;
        useTerminalStore.getState().setActivePanel(nextId);
        if (nextId) {
          const termMeta = useTerminalStore.getState().panels[nextId];
          if (termMeta?.hostId && termMeta.status === "active") {
            useSftpStore.getState().onActiveTerminalChanged(termMeta.hostId);
            return;
          }
          const vncMeta = useVncStore.getState().panels[nextId];
          if (vncMeta?.hostId && vncMeta.state === "active" && vncMeta.sftpAvailable) {
            useSftpStore.getState().onActiveTerminalChanged(vncMeta.hostId);
            return;
          }
          const rdpMeta = useRdpStore.getState().embedPanels[nextId];
          if (rdpMeta?.host_id && rdpMeta.state === "active" && rdpMeta.sftp_available) {
            useSftpStore.getState().onActiveTerminalChanged(rdpMeta.host_id);
          }
        }
      }),
    ];

    if (!restoredRef.current) {
      restoredRef.current = true;
      const saved = loadPersistedPanels();
      for (const item of saved) {
        if (item.sessionId) {
          terminalRegistry.reattachExisting(
            item.panelId,
            item.hostId,
            item.hostName,
            item.hostAddress,
            item.sessionId
          );
          api.addPanel<TerminalPanelParams>({
            id: item.panelId,
            component: "terminal",
            tabComponent: "terminalTab",
            title: item.hostName,
            params: {
              panelId: item.panelId,
              hostId: item.hostId,
              hostName: item.hostName,
              hostAddress: item.hostAddress,
            },
          });
        }
      }
    }
  }

  // Ensure resize updates all visible panels when window resizes
  useEffect(() => {
    let winResizeRaf: number | null = null;
    let winResizeTimer: number | null = null;
    function onWinResize() {
      if (winResizeRaf !== null) {
        window.cancelAnimationFrame(winResizeRaf);
      }
      winResizeRaf = window.requestAnimationFrame(() => {
        winResizeRaf = null;
        terminalRegistry.fitAllVisible();
      });
      if (winResizeTimer !== null) {
        window.clearTimeout(winResizeTimer);
      }
      winResizeTimer = window.setTimeout(() => {
        winResizeTimer = null;
        terminalRegistry.fitAllVisible();
      }, 80);
    }
    window.addEventListener("resize", onWinResize);

    const onDragStart = () =>
      useRdpStore.getState().setOcclusionReason("drag", true);
    const onDragEnd = () =>
      useRdpStore.getState().setOcclusionReason("drag", false);
    window.addEventListener("dragstart", onDragStart, true);
    window.addEventListener("dragend", onDragEnd, true);
    window.addEventListener("drop", onDragEnd, true);

    return () => {
      for (const d of dockDisposablesRef.current) {
        d.dispose();
      }
      dockDisposablesRef.current = [];
      if (winResizeRaf !== null) {
        window.cancelAnimationFrame(winResizeRaf);
      }
      if (winResizeTimer !== null) {
        window.clearTimeout(winResizeTimer);
      }
      window.removeEventListener("resize", onWinResize);
      window.removeEventListener("dragstart", onDragStart, true);
      window.removeEventListener("dragend", onDragEnd, true);
      window.removeEventListener("drop", onDragEnd, true);
      useRdpStore.getState().setOcclusionReason("drag", false);
    };
  }, []);

  return (
    <div className="relative h-full w-full flex-1 overflow-hidden bg-[var(--bg-canvas)]">
      <DockviewReact
        className="dockview-theme-testbench h-full w-full"
        components={COMPONENTS}
        tabComponents={TAB_COMPONENTS}
        onReady={handleReady}
      />

      {panelsCount + embedRdpCount + vncCount === 0 && (
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center p-6 text-center">
          <div className="pointer-events-auto max-w-md rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)]/90 p-6 shadow-xl ring-1 ring-[var(--border-highlight)] backdrop-blur-xs">
            <div className="mx-auto mb-3 flex h-10 w-10 items-center justify-center rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] text-[var(--accent)]">
              <Terminal aria-hidden="true" className="h-5 w-5" />
            </div>
            <h1 className="text-sm font-semibold text-[var(--text-primary)]">
              Testbench 工作區
            </h1>
            <p className="mt-1.5 text-xs leading-relaxed text-[var(--text-muted)]">
              從左側主機清單雙擊或按 Enter 開啟 SSH 終端、Linux VNC 與 RDP 分頁，支援拖曳分屏、同步 SFTP 檔案管理與斷線自動接回。
            </p>
            <div className="mt-4 flex justify-center gap-2">
              <button
                type="button"
                onClick={onNewHost}
                className="flex items-center gap-1.5 rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
              >
                <Plus aria-hidden="true" className="h-3.5 w-3.5" />
                新增主機
              </button>
            </div>
            <div className="mt-4 flex flex-wrap items-center justify-center gap-x-3 gap-y-1.5 border-t border-[var(--border-subtle)] pt-3 text-[11px] text-[var(--text-muted)]">
              <span>
                <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1 py-0.5 text-[10px] text-[var(--text-secondary)]">
                  Ctrl+K
                </kbd>{" "}
                快速切換
              </span>
              <span>
                <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1 py-0.5 text-[10px] text-[var(--text-secondary)]">
                  Ctrl+Shift+E
                </kbd>{" "}
                SFTP
              </span>
              <span>
                <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1 py-0.5 text-[10px] text-[var(--text-secondary)]">
                  Ctrl+Shift+F
                </kbd>{" "}
                搜尋
              </span>
              <span>
                <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1 py-0.5 text-[10px] text-[var(--text-secondary)]">
                  Ctrl +/-/0
                </kbd>{" "}
                字體
              </span>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
