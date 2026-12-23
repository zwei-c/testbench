import {
  Suspense,
  createContext,
  forwardRef,
  lazy,
  useCallback,
  useContext,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type IDockviewHeaderActionsProps,
  type IDockviewPanelHeaderProps,
  type IDockviewPanelProps,
} from "dockview-react";
import {
  ArrowLeftRight,
  Monitor,
  Radio,
  ScreenShare,
  Search,
  X,
} from "lucide-react";
import type { PopoutEvent } from "../../api/types";
import { ErrorBoundary } from "../ErrorBoundary";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { useInventoryStore } from "../../stores/inventoryStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useSftpStore } from "../../stores/sftpStore";
import {
  loadPersistedPanels,
  useTerminalStore,
} from "../../stores/terminalStore";
import { useVncStore } from "../../stores/vncStore";
import { useWorkspaceLayoutStore } from "../../stores/workspaceLayoutStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  isLocalTerminalHostId,
  terminalPopoutTitle,
} from "../../utils/localTerminal";
import { getBroadcastGroupMeta } from "../../utils/broadcast";
import {
  movePanelToNextGroup,
  resolveTargetGroupForNewPanel,
} from "../../utils/dockLayout";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  TESTBENCH_TAB_DRAG_MIME,
  mapDropPositionToDirection,
  parseTabDragPayload,
  serializeTabDragPayload,
  type DockDropDirection,
  type TabDragPayload,
} from "../../utils/tabDrag";
import { BroadcastBanner } from "./BroadcastBanner";
import {
  BroadcastTabMenu,
  type BroadcastTabMenuState,
} from "./BroadcastTabMenu";
import {
  DualSftpPanel,
  type DualSftpPanelParams,
} from "./DualSftpPanel";
import { PopoutTriggerMenu } from "./PopoutTriggerMenu";
import { RdpPanel, type RdpPanelParams } from "./RdpPanel";
import { TerminalKeysMenu } from "./TerminalKeysMenu";
import { TerminalSelectionModeButton } from "./TerminalSelectionModeButton";
import { TerminalSnippetsMenu } from "./TerminalSnippetsMenu";
import {
  TerminalPanel,
  type TerminalPanelParams,
} from "./TerminalPanel";
import { TerminalSizeMenu } from "./TerminalSizeMenu";
import type { VncPanelParams } from "./VncPanel";

const LazyVncPanel = lazy(() =>
  import("./VncPanel").then((m) => ({ default: m.VncPanel }))
);

interface MainGroupHeaderContextValue {
  openBroadcastMenu: (menu: BroadcastTabMenuState) => void;
  onPopoutError: (message: string) => void;
}

const MainBroadcastMenuContext = createContext<MainGroupHeaderContextValue>({
  openBroadcastMenu: () => {},
  onPopoutError: () => {},
});

function TerminalTab({ api, params }: IDockviewPanelHeaderProps<TerminalPanelParams>) {
  const { openBroadcastMenu, onPopoutError } = useContext(MainBroadcastMenuContext);
  const meta = useTerminalStore((s) => s.panels[params.panelId]);
  const groupId = useBroadcastStore((s) => s.panelGroups[params.panelId]);
  const broadcastMode = useBroadcastStore((s) => s.mode);
  const isPoppedOut = usePopoutStore((s) => Boolean(s.popouts[params.panelId]));
  const status = meta?.status ?? "connecting";
  const localTerminal = isLocalTerminalHostId(params.hostId);
  const groupMeta = localTerminal ? null : getBroadcastGroupMeta(groupId);

  const dotClass =
    status === "active"
      ? "bg-[var(--status-active)]"
      : status === "connecting" ||
          status === "detached" ||
          meta?.autoReconnectActive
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
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
        const layoutApi = useWorkspaceLayoutStore.getState().dockApi;
        const canMoveNext = Boolean(layoutApi && layoutApi.groups.length > 1);
        const canPop =
          !isPoppedOut &&
          Boolean(meta?.sessionId) &&
          !meta?.autoReconnectActive &&
          (status === "active" || status === "connecting");
        if (
          isLocalTerminalHostId(params.hostId) &&
          !canPop &&
          !canMoveNext
        ) {
          return;
        }
        openBroadcastMenu({
          x: e.clientX,
          y: e.clientY,
          panelIds: [params.panelId],
          title: params.hostName,
          hideBroadcastOptions: isLocalTerminalHostId(params.hostId),
          ...(canPop
            ? {
                onPopout: () => {
                  const latest = useTerminalStore.getState().panels[params.panelId];
                  if (!latest?.sessionId || latest.autoReconnectActive) return;
                  terminalRegistry.detachForPopout(params.panelId);
                  void usePopoutStore
                    .getState()
                    .openPopout({
                      kind: "ssh",
                      panel_id: params.panelId,
                      host_id: params.hostId,
                      host_name: params.hostName,
                      host_address: params.hostAddress,
                      session_id: latest.sessionId,
                      title: terminalPopoutTitle(params.hostName, params.hostId),
                      origin: "main",
                    })
                    .catch((err) => {
                      terminalRegistry.reattachFromPopout(params.panelId);
                      onPopoutError(
                        err instanceof Error ? err.message : "彈出獨立視窗失敗"
                      );
                    });
                },
              }
            : {}),
          ...(canMoveNext
            ? {
                onMoveToNextGroup: () => {
                  if (layoutApi) {
                    movePanelToNextGroup(layoutApi, params.panelId);
                  }
                },
              }
            : {}),
        });
      }}
      title={
        meta?.banner
          ? `${params.hostAddress ? `${params.hostName} (${params.hostAddress})` : params.hostName}\n${meta.banner}`
          : params.hostAddress
            ? `${params.hostName} (${params.hostAddress})`
            : params.hostName
      }
    >
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
      <span className="max-w-[180px] truncate text-[13px] font-medium">
        {params.hostName}
      </span>
      {groupMeta ? (
        <span
          title={`廣播${groupMeta.label}`}
          style={{
            color: groupMeta.color,
            backgroundColor: groupMeta.bg,
            borderColor: groupMeta.border,
          }}
          className="shrink-0 rounded border px-1 py-0 text-[10px] leading-4 font-semibold"
        >
          {groupMeta.shortLabel}
        </span>
      ) : (
        broadcastMode === "all" &&
        !isPoppedOut &&
        !localTerminal && (
          <Radio
            aria-label="本分頁已納入同步輸入"
            className="h-3 w-3 shrink-0 text-[var(--status-warn)]"
          />
        )
      )}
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
  const { openBroadcastMenu, onPopoutError } = useContext(MainBroadcastMenuContext);
  const info = useRdpStore((s) => s.embedPanels[params.panelId]);
  const isPoppedOut = usePopoutStore((s) => Boolean(s.popouts[params.panelId]));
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
      onContextMenu={(e) => {
        const layoutApi = useWorkspaceLayoutStore.getState().dockApi;
        const canMoveNext = Boolean(layoutApi && layoutApi.groups.length > 1);
        const host = useInventoryStore
          .getState()
          .hosts.find((h) => h.id === params.hostId);
        const isXrdp = host?.rdp_options?.server_type === "xrdp";
        const canPopState = isXrdp
          ? state === "active"
          : state === "active" || state === "connected";
        const canPop =
          !isPoppedOut &&
          (info?.window_mode ?? "embedded") === "embedded" &&
          canPopState;
        if (!canMoveNext && !canPop) return;
        e.preventDefault();
        e.stopPropagation();
        openBroadcastMenu({
          x: e.clientX,
          y: e.clientY,
          panelIds: [params.panelId],
          title: params.hostName,
          hideBroadcastOptions: true,
          ...(canPop
            ? {
                onPopout: () => {
                  if (isXrdp) {
                    void usePopoutStore
                      .getState()
                      .openPopout({
                        kind: "xrdp",
                        panel_id: params.panelId,
                        host_id: params.hostId,
                        host_name: params.hostName,
                        host_address: info?.target_addr || params.hostAddress,
                        title: `${params.hostName} — xRDP — Testbench`,
                        origin: "main",
                      })
                      .catch((err) => {
                        onPopoutError(
                          err instanceof Error ? err.message : "彈出獨立視窗失敗"
                        );
                      });
                  } else {
                    void useRdpStore
                      .getState()
                      .setWindowMode(params.panelId, "native-popout")
                      .catch((err) => {
                        onPopoutError(
                          err instanceof Error ? err.message : "彈出 RDP 獨立視窗失敗"
                        );
                      });
                  }
                },
              }
            : {}),
          ...(canMoveNext
            ? {
                onMoveToNextGroup: () => {
                  if (layoutApi) {
                    movePanelToNextGroup(layoutApi, params.panelId);
                  }
                },
              }
            : {}),
        });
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
  const { openBroadcastMenu } = useContext(MainBroadcastMenuContext);
  const info = useVncStore((s) => s.panels[params.panelId]);
  const state = info?.state ?? "connecting";

  const dotClass =
    state === "active"
      ? "bg-[var(--status-active)]"
      : state === "connecting" ||
          state === "auth_required" ||
          info?.autoReconnectActive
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
      onContextMenu={(e) => {
        const layoutApi = useWorkspaceLayoutStore.getState().dockApi;
        if (!layoutApi || layoutApi.groups.length <= 1) return;
        e.preventDefault();
        e.stopPropagation();
        openBroadcastMenu({
          x: e.clientX,
          y: e.clientY,
          panelIds: [params.panelId],
          title: params.hostName,
          hideBroadcastOptions: true,
          onMoveToNextGroup: () => {
            movePanelToNextGroup(layoutApi, params.panelId);
          },
        });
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

function DualSftpTab({ api }: IDockviewPanelHeaderProps<DualSftpPanelParams>) {
  return (
    <div className="group flex h-full max-w-[200px] items-center gap-1.5 pr-1 text-xs">
      <ArrowLeftRight
        aria-hidden="true"
        className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]"
      />
      <span className="truncate font-medium text-[var(--text-primary)]">
        {api.title || "雙欄傳輸"}
      </span>
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          api.close();
        }}
        title="關閉分頁"
        aria-label="關閉雙欄傳輸分頁"
        className="ml-1 rounded p-0.5 text-[var(--text-muted)] opacity-60 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] hover:opacity-100"
      >
        <X aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>
  );
}

function SafeDualSftpPanel(props: IDockviewPanelProps<DualSftpPanelParams>) {
  return (
    <ErrorBoundary compact title="雙欄 SFTP 傳輸面板發生錯誤">
      <DualSftpPanel {...props} />
    </ErrorBoundary>
  );
}

const COMPONENTS = {
  terminal: SafeTerminalPanel,
  rdp: SafeRdpPanel,
  vnc: SafeVncPanel,
  dualSftp: SafeDualSftpPanel,
};

const TAB_COMPONENTS = {
  terminalTab: TerminalTab,
  rdpTab: RdpTab,
  vncTab: VncTab,
  dualSftpTab: DualSftpTab,
};

function MainGroupHeaderActions({
  activePanel,
  panels,
  group,
}: IDockviewHeaderActionsProps) {
  const { openBroadcastMenu, onPopoutError } = useContext(
    MainBroadcastMenuContext
  );
  const termPanels = useTerminalStore((s) => s.panels);
  const popouts = usePopoutStore((s) => s.popouts);
  const terminalSearchCombo = useSettingsStore(
    (s) => s.keybindings.terminalSearch
  );

  const groupKey = group.id;
  useEffect(() => {
    return () => {
      const rdp = useRdpStore.getState();
      rdp.setOcclusionReason(`termSizeMenu:${groupKey}`, false);
      rdp.setOcclusionReason(`popoutMenu:${groupKey}`, false);
      rdp.setOcclusionReason(`termKeysMenu:${groupKey}`, false);
      rdp.setOcclusionReason(`termSnippetsMenu:${groupKey}`, false);
    };
  }, [groupKey]);

  const handleSizeMenuOpenChange = useCallback(
    (open: boolean) => {
      useRdpStore.getState().setOcclusionReason(`termSizeMenu:${groupKey}`, open);
    },
    [groupKey]
  );

  const handlePopoutMenuOpenChange = useCallback(
    (open: boolean) => {
      useRdpStore.getState().setOcclusionReason(`popoutMenu:${groupKey}`, open);
    },
    [groupKey]
  );

  const handleKeysMenuOpenChange = useCallback(
    (open: boolean) => {
      useRdpStore.getState().setOcclusionReason(`termKeysMenu:${groupKey}`, open);
    },
    [groupKey]
  );

  const handleSnippetsMenuOpenChange = useCallback(
    (open: boolean) => {
      useRdpStore
        .getState()
        .setOcclusionReason(`termSnippetsMenu:${groupKey}`, open);
    },
    [groupKey]
  );

  const sshPanelIds = useMemo(
    () =>
      panels
        .map((p) => p.id)
        .filter(
          (id) =>
            Boolean(termPanels[id]) &&
            !popouts[id] &&
            !isLocalTerminalHostId(termPanels[id]?.hostId)
        ),
    [panels, popouts, termPanels]
  );

  const activeTerm =
    activePanel && !popouts[activePanel.id]
      ? termPanels[activePanel.id]
      : undefined;

  if (!activeTerm && sshPanelIds.length === 0) return null;

  return (
    <div className="flex h-full items-center gap-0.5 pr-1.5">
      {activeTerm && (
        <>
          <TerminalSelectionModeButton panelId={activeTerm.panelId} />
          <TerminalSnippetsMenu
            panelId={activeTerm.panelId}
            onOpenChange={handleSnippetsMenuOpenChange}
          />
          <TerminalKeysMenu
            panelId={activeTerm.panelId}
            onOpenChange={handleKeysMenuOpenChange}
          />
          <TerminalSizeMenu
            panelId={activeTerm.panelId}
            variant="topbar"
            onOpenChange={handleSizeMenuOpenChange}
          />
          <PopoutTriggerMenu
            panelId={activeTerm.panelId}
            group={group}
            onOpenChange={handlePopoutMenuOpenChange}
            onError={onPopoutError}
          />
          <button
            type="button"
            onClick={() => terminalRegistry.toggleSearch(activeTerm.panelId)}
            title={`搜尋終端輸出 (${formatKeyCombo(terminalSearchCombo)})`}
            aria-label="搜尋終端輸出"
            className="rounded p-1 text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <Search aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </>
      )}
      {sshPanelIds.length > 0 && (
        <button
          type="button"
          onClick={(e) => {
            const rect = e.currentTarget.getBoundingClientRect();
            openBroadcastMenu({
              x: rect.right - 220,
              y: rect.bottom + 4,
              panelIds: sshPanelIds,
              title: `分頁群組 (${sshPanelIds.length} 個 SSH)`,
              isGroupAction: true,
            });
          }}
          title="設定此分頁群組的同步輸入／廣播群組"
          aria-label="設定此分頁群組的廣播群組"
          className="rounded p-1 text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        >
          <Radio aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  );
}

export interface DockWorkspaceHandle {
  detachPanelForPopout: (panelId: string) => void;
  returnPanelFromPopout: (ev: PopoutEvent) => void;
}

interface DockWorkspaceProps {
  onReady: (api: DockviewApi) => void;
}

export const DockWorkspace = forwardRef<DockWorkspaceHandle, DockWorkspaceProps>(
  function DockWorkspace({ onReady }, ref) {
    const [tabMenu, setTabMenu] = useState<BroadcastTabMenuState | null>(null);
    const [popoutError, setPopoutError] = useState<string | null>(null);
    const [draggingTabLabel, setDraggingTabLabel] = useState<string | null>(null);
    const workspaceContainerRef = useRef<HTMLDivElement>(null);
    const dockApiLocalRef = useRef<DockviewApi | null>(null);
    const restoredRef = useRef(false);
    const dockDisposablesRef = useRef<Array<{ dispose: () => void }>>([]);
    const activeTabDragRef = useRef<TabDragPayload | null>(null);
    const dragCanceledRef = useRef(false);
    const detachedForPopoutIdsRef = useRef<Set<string>>(new Set());
    const pendingReturnPlacementRef = useRef<
      Map<string, { groupId?: string; direction: DockDropDirection }>
    >(new Map());

    useImperativeHandle(
      ref,
      () => ({
        detachPanelForPopout: (panelId: string) => {
          const api = dockApiLocalRef.current;
          const panel = api?.getPanel(panelId);
          if (!panel) {
            if (useTerminalStore.getState().panels[panelId]) {
              terminalRegistry.releaseLocalPanel(panelId);
            }
            return;
          }
          detachedForPopoutIdsRef.current.add(panelId);
          panel.api.close();
        },
        returnPanelFromPopout: (ev: PopoutEvent) => {
          const api = dockApiLocalRef.current;
          if (!api || !ev.session_id || api.getPanel(ev.panel_id)) {
            return;
          }
          const hosts = useInventoryStore.getState().hosts;
          const host = hosts.find((h) => h.id === ev.host_id);
          const hostName =
            ev.host_name || host?.name || ev.host_address || "SSH";
          const hostAddress = ev.host_address || host?.address || "";

          const placement = pendingReturnPlacementRef.current.get(ev.panel_id);
          pendingReturnPlacementRef.current.delete(ev.panel_id);
          const refGroup =
            (placement?.groupId
              ? api.groups.find((g) => g.id === placement.groupId)
              : undefined) ?? resolveTargetGroupForNewPanel(api);

          terminalRegistry.reattachExisting(
            ev.panel_id,
            ev.host_id,
            hostName,
            hostAddress,
            ev.session_id
          );
          api.addPanel<TerminalPanelParams>({
            id: ev.panel_id,
            component: "terminal",
            tabComponent: "terminalTab",
            title: hostName,
            ...(refGroup
              ? {
                  position: {
                    referenceGroup: refGroup,
                    direction: placement?.direction ?? "within",
                  },
                }
              : {}),
            params: {
              panelId: ev.panel_id,
              hostId: ev.host_id,
              hostName,
              hostAddress,
            },
          });
        },
      }),
      []
    );

  useEffect(() => {
    if (!popoutError) return;
    const timer = window.setTimeout(() => setPopoutError(null), 5000);
    return () => window.clearTimeout(timer);
  }, [popoutError]);

  const headerContextValue = useMemo<MainGroupHeaderContextValue>(
    () => ({
      openBroadcastMenu: setTabMenu,
      onPopoutError: setPopoutError,
    }),
    []
  );

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason("broadcastTabMenu", tabMenu !== null);
    return () => {
      useRdpStore.getState().setOcclusionReason("broadcastTabMenu", false);
    };
  }, [tabMenu]);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    dockApiLocalRef.current = api;
    useWorkspaceLayoutStore.getState().setDockApi(api);
    useWorkspaceLayoutStore.getState().syncFromGroupCount(api.groups.length);
    onReady(api);

    for (const d of dockDisposablesRef.current) {
      d.dispose();
    }
    let layoutTimer: number | null = null;
    let layoutRaf: number | null = null;
    dockDisposablesRef.current = [
      api.onWillShowOverlay((e) => {
        if (
          (e.kind === "edge" && (api.groups.length > 0 || e.position !== "center")) ||
          (e.kind === "content" && e.position !== "center")
        ) {
          e.preventDefault();
        }
      }),
      api.onWillDrop((e) => {
        if (
          (e.kind === "edge" && (api.groups.length > 0 || e.position !== "center")) ||
          (e.kind === "content" && e.position !== "center")
        ) {
          e.preventDefault();
        }
      }),
      api.onWillDragPanel((ev) => {
        const panelId = ev.panel.id;
        if (usePopoutStore.getState().popouts[panelId]) return;

        let payload: TabDragPayload | null = null;
        const termMeta = useTerminalStore.getState().panels[panelId];
        if (
          termMeta &&
          termMeta.sessionId &&
          !termMeta.autoReconnectActive &&
          (termMeta.status === "active" || termMeta.status === "connecting")
        ) {
          payload = {
            kind: "ssh",
            panelId,
            hostId: termMeta.hostId,
            hostName: termMeta.hostName,
            hostAddress: termMeta.hostAddress,
            sessionId: termMeta.sessionId,
            sourceWindow: "main",
          };
        } else if (panelId.startsWith("rdp-")) {
          const rdpInfo = useRdpStore.getState().embedPanels[panelId];
          const host = rdpInfo
            ? useInventoryStore.getState().hosts.find((h) => h.id === rdpInfo.host_id)
            : undefined;
          const isXrdp = host?.rdp_options?.server_type === "xrdp";
          const canDragRdp = isXrdp
            ? rdpInfo?.state === "active"
            : rdpInfo?.state === "active" || rdpInfo?.state === "connected";
          if (
            rdpInfo &&
            (rdpInfo.window_mode ?? "embedded") === "embedded" &&
            canDragRdp
          ) {
            payload = {
              kind: isXrdp ? "xrdp" : "rdp-native",
              panelId,
              hostId: rdpInfo.host_id,
              hostName: rdpInfo.host_name || host?.name || "RDP",
              hostAddress: rdpInfo.target_addr || host?.address || "",
              sourceWindow: "main",
            };
          }
        }

        if (!payload) return;
        activeTabDragRef.current = payload;
        dragCanceledRef.current = false;
        setDraggingTabLabel(payload.hostName);
        ev.nativeEvent.dataTransfer?.setData(
          TESTBENCH_TAB_DRAG_MIME,
          serializeTabDragPayload(payload)
        );
      }),
      api.onUnhandledDragOverEvent((e) => {
        if (
          e.nativeEvent.dataTransfer?.types.includes(TESTBENCH_TAB_DRAG_MIME)
        ) {
          e.accept();
        }
      }),
      api.onDidDrop((e) => {
        const raw = e.nativeEvent.dataTransfer?.getData(
          TESTBENCH_TAB_DRAG_MIME
        );
        if (!raw) return;
        const payload = parseTabDragPayload(raw);
        if (!payload || payload.kind !== "ssh" || payload.sourceWindow === "main") {
          return;
        }
        pendingReturnPlacementRef.current.set(payload.panelId, {
          groupId: e.group?.id,
          direction: mapDropPositionToDirection(e.position),
        });
        void usePopoutStore
          .getState()
          .closePopout(payload.panelId, false)
          .catch((err) => {
            pendingReturnPlacementRef.current.delete(payload.panelId);
            setPopoutError(
              err instanceof Error ? err.message : "無法收回拖曳的分頁"
            );
          });
      }),
      api.onDidLayoutChange(() => {
        useWorkspaceLayoutStore.getState().syncFromGroupCount(api.groups.length);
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

        if (detachedForPopoutIdsRef.current.delete(panel.id)) {
          terminalRegistry.releaseLocalPanel(panel.id);
          notifyIfAllSftpPanelsClosed();
          return;
        }

        if (usePopoutStore.getState().popouts[panel.id]) {
          void usePopoutStore
            .getState()
            .closePopout(panel.id, true)
            .catch(() => {});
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
          if (
            termMeta?.hostId &&
            termMeta.status === "active" &&
            !isLocalTerminalHostId(termMeta.hostId)
          ) {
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
    const onDragKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && activeTabDragRef.current) {
        dragCanceledRef.current = true;
      }
    };
    const onDragEnd = (e: DragEvent) => {
      useRdpStore.getState().setOcclusionReason("drag", false);
      setDraggingTabLabel(null);
      const payload = activeTabDragRef.current;
      const wasCanceled = dragCanceledRef.current;
      activeTabDragRef.current = null;
      dragCanceledRef.current = false;

      if (!payload || wasCanceled) return;
      if (e.dataTransfer && e.dataTransfer.dropEffect !== "none") return;

      if (payload.kind === "rdp-native") {
        void usePopoutStore
          .getState()
          .dropAtCursor({
            kind: "rdp-native",
            panel_id: payload.panelId,
            host_id: payload.hostId,
            host_name: payload.hostName,
            host_address: payload.hostAddress,
            title: payload.hostName,
            origin: "main",
          })
          .then((res) => {
            if (res.action !== "native-popout") return;
            return useRdpStore
              .getState()
              .setWindowMode(payload.panelId, "native-popout");
          })
          .catch((err) => {
            setPopoutError(
              err instanceof Error ? err.message : "拖曳彈出 RDP 視窗失敗"
            );
          });
        return;
      }

      if (usePopoutStore.getState().popouts[payload.panelId]) return;

      void usePopoutStore
        .getState()
        .dropAtCursor({
          kind: payload.kind,
          panel_id: payload.panelId,
          host_id: payload.hostId,
          host_name: payload.hostName,
          host_address: payload.hostAddress,
          session_id: payload.sessionId,
          title: `${payload.hostName} — ${
            payload.kind === "ssh" ? "SSH" : "xRDP"
          } — Testbench`,
          origin: "main",
        })
        .catch((err) => {
          setPopoutError(
            err instanceof Error ? err.message : "拖曳彈出視窗失敗"
          );
        });
    };
    const onDropReset = () => {
      setDraggingTabLabel(null);
      useRdpStore.getState().setOcclusionReason("drag", false);
    };
    window.addEventListener("keydown", onDragKeyDown, true);
    window.addEventListener("dragstart", onDragStart, true);
    window.addEventListener("dragend", onDragEnd, true);
    window.addEventListener("drop", onDropReset, true);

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
      window.removeEventListener("keydown", onDragKeyDown, true);
      window.removeEventListener("dragstart", onDragStart, true);
      window.removeEventListener("dragend", onDragEnd, true);
      window.removeEventListener("drop", onDropReset, true);
      useRdpStore.getState().setOcclusionReason("drag", false);
      useWorkspaceLayoutStore.getState().setDockApi(null);
    };
  }, []);

  return (
    <MainBroadcastMenuContext.Provider value={headerContextValue}>
      <div className="relative flex h-full w-full flex-1 flex-col overflow-hidden bg-[var(--bg-canvas)]">
        <BroadcastBanner />
        {popoutError && (
          <div
            role="alert"
            className="flex shrink-0 items-center justify-between border-b border-[var(--status-error)]/40 bg-[var(--status-error)]/15 px-3 py-1 text-xs text-[var(--text-primary)]"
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
        <div ref={workspaceContainerRef} className="relative min-h-0 flex-1 overflow-hidden">
          <DockviewReact
            className="dockview-theme-testbench h-full w-full"
            components={COMPONENTS}
            tabComponents={TAB_COMPONENTS}
            rightHeaderActionsComponent={MainGroupHeaderActions}
            dndEdges={false}
            disableFloatingGroups={true}
            onReady={handleReady}
          />

          {draggingTabLabel && (
            <div className="pointer-events-none fixed top-11 left-1/2 z-[90] -translate-x-1/2 rounded-full border border-[var(--accent)]/60 bg-[var(--bg-surface)]/95 px-3 py-1 text-xs font-medium text-[var(--accent)] shadow-lg backdrop-blur-xs">
              拖出視窗外即可彈出獨立視窗：{draggingTabLabel}
            </div>
          )}
        </div>
      </div>
      {tabMenu && (
        <BroadcastTabMenu menu={tabMenu} onClose={() => setTabMenu(null)} />
      )}
    </MainBroadcastMenuContext.Provider>
  );
});
