import {
  createContext,
  forwardRef,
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
import { Minimize2, Plus, Radio, Search, X } from "lucide-react";
import { api } from "../../api/client";
import { eventHub } from "../../api/eventHub";
import type { PopoutEvent, PopoutInfo, SSHHost } from "../../api/types";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { getBroadcastGroupMeta } from "../../utils/broadcast";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  TESTBENCH_TAB_DRAG_MIME,
  mapDropPositionToDirection,
  parseTabDragPayload,
  serializeTabDragPayload,
  type DockDropDirection,
} from "../../utils/tabDrag";
import { ErrorBoundary } from "../ErrorBoundary";
import {
  BroadcastTabMenu,
  type BroadcastTabMenuState,
} from "../Workspace/BroadcastTabMenu";
import { TerminalKeysMenu } from "../Workspace/TerminalKeysMenu";
import { TerminalSelectionModeButton } from "../Workspace/TerminalSelectionModeButton";
import { TerminalSizeMenu } from "../Workspace/TerminalSizeMenu";
import { TerminalSnippetsMenu } from "../Workspace/TerminalSnippetsMenu";
import {
  PopoutTerminalPanel,
  type PopoutTerminalPanelParams,
} from "./PopoutTerminalPanel";
import {
  isLocalTerminalHostId,
  terminalPopoutTitle,
} from "../../utils/localTerminal";


export interface PopoutActiveTabInfo {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
}

export interface PopoutInitialTab {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string;
}

export interface PopoutSshWorkspaceHandle {
  openHostTab: (host: SSHHost, targetGroupId?: string) => void;
  returnActiveTab: () => void;
  cycleTab: (delta: 1 | -1) => void;
  fitAll: () => void;
}

interface PopoutSshWorkspaceProps {
  windowId: string;
  initialTab?: PopoutInitialTab;
  onActiveTabChange: (tab: PopoutActiveTabInfo | null, tabCount: number) => void;
  onRequestAddTab: (targetGroupId?: string) => void;
  onCloseRequested?: () => void;
  onNotice: (
    kind: "success" | "error" | "info",
    title: string,
    detail?: string
  ) => void;
}

interface PopoutActionsContextValue {
  returnTab: (panelId: string) => void;
  disposeTab: (panelId: string) => void;
  requestAddTab: (targetGroupId?: string) => void;
  openBroadcastMenu: (menu: BroadcastTabMenuState) => void;
}

const PopoutActionsContext = createContext<PopoutActionsContextValue>({
  returnTab: () => {},
  disposeTab: () => {},
  requestAddTab: () => {},
  openBroadcastMenu: () => {},
});

function PopoutTerminalTab({
  api: panelApi,
  params,
}: IDockviewPanelHeaderProps<PopoutTerminalPanelParams>) {
  const { returnTab, disposeTab, openBroadcastMenu } =
    useContext(PopoutActionsContext);
  const meta = useTerminalStore((s) => s.panels[params.panelId]);
  const groupId = useBroadcastStore((s) => s.panelGroups[params.panelId]);
  const broadcastMode = useBroadcastStore((s) => s.mode);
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
      className="flex h-full w-full items-center gap-1.5 px-2.5 select-none"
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
          disposeTab(panelApi.id);
        }
      }}
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
        // Local terminal tabs have no popout/group actions; avoid opening an
        // empty context menu.
        if (isLocalTerminalHostId(params.hostId)) return;
        openBroadcastMenu({
          x: e.clientX,
          y: e.clientY,
          panelIds: [panelApi.id],
          title: params.hostName,
          hideBroadcastOptions: false,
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
      <span
        aria-hidden="true"
        className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`}
      />
      <span className="max-w-[160px] truncate text-[13px] font-medium">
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
          returnTab(panelApi.id);
        }}
        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        title="收回此分頁至主視窗"
        aria-label={`收回 ${params.hostName} 至主視窗`}
      >
        <Minimize2 aria-hidden="true" className="h-3 w-3" />
      </button>
      <button
        type="button"
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          disposeTab(panelApi.id);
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

function PopoutGroupHeaderActions({
  group,
  panels,
  activePanel,
}: IDockviewHeaderActionsProps) {
  const { requestAddTab, openBroadcastMenu } = useContext(PopoutActionsContext);
  const terminalSearchCombo = useSettingsStore(
    (s) => s.keybindings.terminalSearch
  );
  const panelIds = panels.map((p) => p.id);
  const termPanels = useTerminalStore((s) => s.panels);
  const broadcastPanelIds = panelIds.filter((id) => {
    const meta = termPanels[id];
    return Boolean(meta) && !isLocalTerminalHostId(meta?.hostId);
  });
  return (
    <div className="flex h-full items-center gap-0.5 pr-1.5">
      {activePanel && (
        <>
          <TerminalSelectionModeButton panelId={activePanel.id} />
          <TerminalSnippetsMenu panelId={activePanel.id} />
          <TerminalKeysMenu panelId={activePanel.id} />
          <TerminalSizeMenu panelId={activePanel.id} variant="topbar" />
          <button
            type="button"
            onClick={() => terminalRegistry.toggleSearch(activePanel.id)}
            title={`搜尋終端輸出 (${formatKeyCombo(terminalSearchCombo)})`}
            aria-label="搜尋終端輸出"
            className="rounded p-1 text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <Search aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </>
      )}
      {broadcastPanelIds.length > 0 && (
        <button
          type="button"
          onClick={(e) => {
            const rect = e.currentTarget.getBoundingClientRect();
            openBroadcastMenu({
              x: rect.right - 220,
              y: rect.bottom + 4,
              panelIds: broadcastPanelIds,
              title: `分頁群組 (${broadcastPanelIds.length} 個分頁)`,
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
      <button
        type="button"
        onClick={() => requestAddTab(group.id)}
        title="在此分頁群組新增 SSH 分頁"
        aria-label="在此分頁群組新增 SSH 分頁"
        className="rounded p-1 text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      >
        <Plus aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}

function SafePopoutTerminalPanel(
  props: IDockviewPanelProps<PopoutTerminalPanelParams>
) {
  return (
    <ErrorBoundary compact title="SSH 終端面板發生錯誤">
      <PopoutTerminalPanel {...props} />
    </ErrorBoundary>
  );
}

const COMPONENTS = {
  terminal: SafePopoutTerminalPanel,
};

const TAB_COMPONENTS = {
  terminalTab: PopoutTerminalTab,
};

export const PopoutSshWorkspace = forwardRef<
  PopoutSshWorkspaceHandle,
  PopoutSshWorkspaceProps
>(function PopoutSshWorkspace(
  {
    windowId,
    initialTab,
    onActiveTabChange,
    onRequestAddTab,
    onCloseRequested,
    onNotice,
  },
  ref
) {
  const dockApiRef = useRef<DockviewApi | null>(null);
  const [dockReady, setDockReady] = useState(false);
  const [tabMenu, setTabMenu] = useState<BroadcastTabMenuState | null>(null);

  const removalReasonRef = useRef<Map<string, "server" | "return" | "dispose">>(
    new Map()
  );
  const registeredIdsRef = useRef<Set<string>>(new Set());
  const localCreatingIdsRef = useRef<Set<string>>(new Set());
  const pendingDropPlacementRef = useRef<
    Map<string, { groupId?: string; direction: DockDropDirection }>
  >(new Map());
  const dockDisposablesRef = useRef<Array<{ dispose: () => void }>>([]);

  const onActiveTabChangeRef = useRef(onActiveTabChange);
  onActiveTabChangeRef.current = onActiveTabChange;
  const onNoticeRef = useRef(onNotice);
  onNoticeRef.current = onNotice;
  const onRequestAddTabRef = useRef(onRequestAddTab);
  onRequestAddTabRef.current = onRequestAddTab;
  const onCloseRequestedRef = useRef(onCloseRequested);
  onCloseRequestedRef.current = onCloseRequested;

  const emitActiveState = useCallback((dockApi: DockviewApi) => {
    const active = dockApi.activePanel;
    const params = active?.params as PopoutTerminalPanelParams | undefined;
    useTerminalStore.getState().setActivePanel(active?.id ?? null);
    onActiveTabChangeRef.current(
      params?.panelId
        ? {
            panelId: params.panelId,
            hostId: params.hostId,
            hostName: params.hostName,
            hostAddress: params.hostAddress,
          }
        : null,
      dockApi.panels.length
    );
  }, []);

  const handleSessionUpdated = useCallback(
    (panelId: string, sessionId: string) => {
      if (registeredIdsRef.current.has(panelId)) {
        void api.popout.updateSession(panelId, sessionId).catch((err) => {
          onNoticeRef.current(
            "error",
            "無法同步分頁連線階段",
            err instanceof Error ? err.message : String(err)
          );
        });
        return;
      }

      const dockPanel = dockApiRef.current?.getPanel(panelId);
      const params = dockPanel?.params as PopoutTerminalPanelParams | undefined;
      if (!params) return;

      void api.popout
        .open({
          kind: "ssh",
          window_id: windowId,
          panel_id: panelId,
          host_id: params.hostId,
          host_name: params.hostName,
          host_address: params.hostAddress,
          session_id: sessionId,
          title: terminalPopoutTitle(params.hostName, params.hostId),
          origin: "popout",
        })
        .then(() => {
          registeredIdsRef.current.add(panelId);
        })
        .catch(() => {
          // Will retry if the session reconnects or events resync.
        });
    },
    [windowId]
  );

  const attachServerTab = useCallback(
    (
      dockApi: DockviewApi,
      item: {
        panel_id: string;
        host_id: string;
        host_name?: string;
        host_address?: string;
        session_id?: string;
      },
      activate: boolean
    ) => {
      registeredIdsRef.current.add(item.panel_id);
      const existing = dockApi.getPanel(item.panel_id);
      if (existing) {
        if (activate) {
          existing.api.setActive();
        }
        return;
      }
      if (!item.session_id) return;

      const hostName = item.host_name || item.host_address || "SSH";
      const hostAddress = item.host_address || "";
      terminalRegistry.reattachExisting(
        item.panel_id,
        item.host_id,
        hostName,
        hostAddress,
        item.session_id
      );

      const placement = pendingDropPlacementRef.current.get(item.panel_id);
      pendingDropPlacementRef.current.delete(item.panel_id);
      const refGroup = placement?.groupId
        ? dockApi.groups.find((g) => g.id === placement.groupId)
        : undefined;

      dockApi.addPanel<PopoutTerminalPanelParams>({
        id: item.panel_id,
        component: "terminal",
        tabComponent: "terminalTab",
        title: hostName,
        inactive: !activate,
        ...(refGroup
          ? {
              position: {
                referenceGroup: refGroup,
                direction: placement?.direction ?? "within",
              },
            }
          : {}),
        params: {
          panelId: item.panel_id,
          hostId: item.host_id,
          hostName,
          hostAddress,
          windowId,
          initialSessionId: item.session_id,
          onSessionUpdated: handleSessionUpdated,
        },
      });
    },
    [handleSessionUpdated, windowId]
  );

  const returnTab = useCallback((panelId: string) => {
    const dockApi = dockApiRef.current;
    if (!dockApi) return;
    const panel = dockApi.getPanel(panelId);
    if (!panel) return;

    if (!registeredIdsRef.current.has(panelId)) {
      const meta = useTerminalStore.getState().panels[panelId];
      if (meta && (meta.status === "disconnected" || meta.status === "error")) {
        removalReasonRef.current.set(panelId, "dispose");
        panel.api.close();
        return;
      }
      onNoticeRef.current("info", "分頁仍在連線中，請稍候再收回主視窗");
      return;
    }

    removalReasonRef.current.set(panelId, "return");
    panel.api.close();
  }, []);

  const disposeTab = useCallback((panelId: string) => {
    const dockApi = dockApiRef.current;
    const panel = dockApi?.getPanel(panelId);
    if (!panel) return;
    removalReasonRef.current.set(panelId, "dispose");
    panel.api.close();
  }, []);

  const openHostTab = useCallback(
    (host: SSHHost, targetGroupId?: string) => {
      const dockApi = dockApiRef.current;
      if (!dockApi) return;

      const panelId = `term-${host.id}-${crypto.randomUUID().slice(0, 8)}`;
      localCreatingIdsRef.current.add(panelId);

      const sessionPromise = terminalRegistry.startNewSession(
        panelId,
        host.id,
        host.name,
        host.address,
        false
      );

      const targetGroup = targetGroupId
        ? dockApi.groups.find((g) => g.id === targetGroupId)
        : undefined;

      dockApi.addPanel<PopoutTerminalPanelParams>({
        id: panelId,
        component: "terminal",
        tabComponent: "terminalTab",
        title: host.name,
        ...(targetGroup ? { position: { referenceGroup: targetGroup } } : {}),
        params: {
          panelId,
          hostId: host.id,
          hostName: host.name,
          hostAddress: host.address,
          windowId,
          onSessionUpdated: handleSessionUpdated,
        },
      });

      void sessionPromise
        .then(async (sessionId) => {
          if (!sessionId || !dockApiRef.current?.getPanel(panelId)) {
            return;
          }
          await api.popout.open({
            kind: "ssh",
            window_id: windowId,
            panel_id: panelId,
            host_id: host.id,
            host_name: host.name,
            host_address: host.address,
            session_id: sessionId,
            title: terminalPopoutTitle(host.name, host.id),
            origin: "popout",
          });
          registeredIdsRef.current.add(panelId);
        })
        .catch((err) => {
          onNoticeRef.current(
            "error",
            "無法註冊獨立視窗分頁",
            err instanceof Error ? err.message : String(err)
          );
        })
        .finally(() => {
          localCreatingIdsRef.current.delete(panelId);
        });
    },
    [handleSessionUpdated, windowId]
  );

  useImperativeHandle(
    ref,
    () => ({
      openHostTab,
      returnActiveTab: () => {
        const activeId = dockApiRef.current?.activePanel?.id;
        if (activeId) {
          returnTab(activeId);
        }
      },
      cycleTab: (delta) => {
        const dockApi = dockApiRef.current;
        if (!dockApi || dockApi.panels.length <= 1) return;
        const curIdx = dockApi.activePanel
          ? dockApi.panels.findIndex((p) => p.id === dockApi.activePanel?.id)
          : -1;
        const nextIdx =
          curIdx === -1
            ? 0
            : (curIdx + delta + dockApi.panels.length) % dockApi.panels.length;
        dockApi.panels[nextIdx]?.api.setActive();
      },
      fitAll: () => {
        terminalRegistry.fitAllVisible();
      },
    }),
    [openHostTab, returnTab]
  );

  function handleReady(event: DockviewReadyEvent) {
    const dockApi = event.api;
    dockApiRef.current = dockApi;

    for (const d of dockDisposablesRef.current) {
      d.dispose();
    }

    let layoutTimer: number | null = null;
    let layoutRaf: number | null = null;

    dockDisposablesRef.current = [
      dockApi.onWillShowOverlay((e) => {
        if (e.kind === "edge" || (e.kind === "content" && e.position !== "center")) {
          e.preventDefault();
        }
      }),
      dockApi.onWillDrop((e) => {
        if (e.kind === "edge" || (e.kind === "content" && e.position !== "center")) {
          e.preventDefault();
        }
      }),
      dockApi.onWillDragPanel((ev) => {
        const panelId = ev.panel.id;
        const termMeta = useTerminalStore.getState().panels[panelId];
        if (
          !termMeta ||
          !termMeta.sessionId ||
          termMeta.autoReconnectActive ||
          !registeredIdsRef.current.has(panelId) ||
          (termMeta.status !== "active" && termMeta.status !== "connecting")
        ) {
          return;
        }
        ev.nativeEvent.dataTransfer?.setData(
          TESTBENCH_TAB_DRAG_MIME,
          serializeTabDragPayload({
            kind: "ssh",
            panelId,
            hostId: termMeta.hostId,
            hostName: termMeta.hostName,
            hostAddress: termMeta.hostAddress,
            sessionId: termMeta.sessionId,
            sourceWindow: windowId,
          })
        );
      }),
      dockApi.onUnhandledDragOverEvent((e) => {
        if (
          e.nativeEvent.dataTransfer?.types.includes(TESTBENCH_TAB_DRAG_MIME)
        ) {
          e.accept();
        }
      }),
      dockApi.onDidDrop((e) => {
        const raw = e.nativeEvent.dataTransfer?.getData(
          TESTBENCH_TAB_DRAG_MIME
        );
        if (!raw) return;
        const payload = parseTabDragPayload(raw);
        if (
          !payload ||
          payload.kind !== "ssh" ||
          !payload.sessionId ||
          payload.sourceWindow !== "main"
        ) {
          return;
        }
        pendingDropPlacementRef.current.set(payload.panelId, {
          groupId: e.group?.id,
          direction: mapDropPositionToDirection(e.position),
        });
        void api.popout
          .open({
            kind: "ssh",
            window_id: windowId,
            panel_id: payload.panelId,
            host_id: payload.hostId,
            host_name: payload.hostName,
            host_address: payload.hostAddress,
            session_id: payload.sessionId,
            title: terminalPopoutTitle(payload.hostName, payload.hostId),
            origin: "main",
          })
          .catch((err) => {
            pendingDropPlacementRef.current.delete(payload.panelId);
            onNoticeRef.current(
              "error",
              "無法加入拖曳的分頁",
              err instanceof Error ? err.message : String(err)
            );
          });
      }),
      dockApi.onDidLayoutChange(() => {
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
      dockApi.onDidActivePanelChange(() => {
        emitActiveState(dockApi);
      }),
      dockApi.onDidAddPanel(() => {
        emitActiveState(dockApi);
      }),
      dockApi.onDidRemovePanel((panel) => {
        const reason = removalReasonRef.current.get(panel.id) ?? "dispose";
        removalReasonRef.current.delete(panel.id);
        const wasRegistered = registeredIdsRef.current.delete(panel.id);
        localCreatingIdsRef.current.delete(panel.id);

        if (reason === "server") {
          terminalRegistry.releaseLocalPanel(panel.id);
        } else if (reason === "return") {
          terminalRegistry.releaseLocalPanel(panel.id);
          if (wasRegistered) {
            void api.popout.close(panel.id, false).catch((err) => {
              onNoticeRef.current(
                "error",
                "無法收回分頁",
                err instanceof Error ? err.message : String(err)
              );
            });
          }
        } else {
          terminalRegistry.disposePanel(panel.id);
          if (wasRegistered) {
            void api.popout.close(panel.id, true).catch(() => {});
          } else if (dockApi.panels.length === 0) {
            void api.popout.closeWindow(windowId, true).catch(() => {});
          }
        }

        emitActiveState(dockApi);
      }),
    ];

    if (initialTab?.panelId && initialTab.hostId && initialTab.sessionId) {
      attachServerTab(
        dockApi,
        {
          panel_id: initialTab.panelId,
          host_id: initialTab.hostId,
          host_name: initialTab.hostName,
          host_address: initialTab.hostAddress,
          session_id: initialTab.sessionId,
        },
        true
      );
    }

    emitActiveState(dockApi);
    setDockReady(true);
  }

  // Keep Dockview tabs synchronized with backend popout state for this windowId.
  useEffect(() => {
    if (!dockReady || !windowId) return;
    const dockApi = dockApiRef.current;
    if (!dockApi) return;

    const applySessions = (parsed: { sessions?: PopoutInfo[] } | PopoutInfo[]) => {
      const list = Array.isArray(parsed)
        ? parsed
        : Array.isArray(parsed?.sessions)
          ? parsed.sessions
          : null;
      if (!list) return;

      const matching = list.filter(
        (item) =>
          item &&
          item.kind === "ssh" &&
          (item.window_id || item.panel_id) === windowId
      );
      const serverIds = new Set(matching.map((m) => m.panel_id));

      for (const item of matching) {
        attachServerTab(dockApi, item, false);
      }

      for (const panel of [...dockApi.panels]) {
        if (
          registeredIdsRef.current.has(panel.id) &&
          !serverIds.has(panel.id) &&
          !localCreatingIdsRef.current.has(panel.id)
        ) {
          registeredIdsRef.current.delete(panel.id);
          removalReasonRef.current.set(panel.id, "server");
          panel.api.close();
        }
      }

      emitActiveState(dockApi);
    };

    const applyPopoutEvent = (event: PopoutEvent) => {
      if (
        event?.type === "close_requested" &&
        (event.window_id || "") === windowId
      ) {
        onCloseRequestedRef.current?.();
        return;
      }
      if (!event?.panel_id) return;
      const eventWindowId = event.window_id || event.panel_id;
      if (eventWindowId !== windowId) return;

      if (event.type === "opened" && event.kind === "ssh") {
        attachServerTab(dockApi, event, event.origin !== "popout");
        emitActiveState(dockApi);
        return;
      }

      if (event.type === "focused") {
        const panel = dockApi.getPanel(event.panel_id);
        if (panel) {
          panel.api.setActive();
          requestAnimationFrame(() => terminalRegistry.focus(event.panel_id));
        }
        return;
      }

      if (event.type === "closed") {
        registeredIdsRef.current.delete(event.panel_id);
        const panel = dockApi.getPanel(event.panel_id);
        if (panel) {
          removalReasonRef.current.set(event.panel_id, "server");
          panel.api.close();
        }
      }
    };

    return eventHub.subscribe("popout", (env) => {
      if (env.type === "snapshot") {
        applySessions(env.data as { sessions?: PopoutInfo[] } | PopoutInfo[]);
        return;
      }
      applyPopoutEvent(env.data as PopoutEvent);
    });
  }, [attachServerTab, dockReady, emitActiveState, windowId]);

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
    };
  }, []);

  const contextValue = useMemo<PopoutActionsContextValue>(
    () => ({
      returnTab,
      disposeTab,
      requestAddTab: (groupId?: string) => onRequestAddTabRef.current(groupId),
      openBroadcastMenu: setTabMenu,
    }),
    [disposeTab, returnTab]
  );

  return (
    <PopoutActionsContext.Provider value={contextValue}>
      <div className="relative h-full w-full flex-1 overflow-hidden bg-[var(--bg-terminal)]">
        <DockviewReact
          className="dockview-theme-testbench h-full w-full"
          components={COMPONENTS}
          tabComponents={TAB_COMPONENTS}
          rightHeaderActionsComponent={PopoutGroupHeaderActions}
          dndEdges={false}
          disableFloatingGroups={true}
          onReady={handleReady}
        />
      </div>
      {tabMenu && (
        <BroadcastTabMenu menu={tabMenu} onClose={() => setTabMenu(null)} />
      )}
    </PopoutActionsContext.Provider>
  );
});
