import { useCallback, useEffect, useRef, useState } from "react";
import type { DockviewApi } from "dockview-react";
import { Monitor, X } from "lucide-react";
import type { Folder, SSHHost } from "./api/types";
import { TitleBar } from "./components/Layout/TitleBar";
import { AboutModal } from "./components/Modals/AboutModal";
import { AuthChallengeModal } from "./components/Modals/AuthChallengeModal";
import { FolderModal } from "./components/Modals/FolderModal";
import { HostModal } from "./components/Modals/HostModal";
import { ManageModal } from "./components/Modals/ManageModal";
import { QuickSwitcherModal } from "./components/Modals/QuickSwitcherModal";
import { SettingsModal, type SettingsTab } from "./components/Modals/SettingsModal";
import { SnippetEditorModal } from "./components/Modals/SnippetEditorModal";
import { SnippetRunModal } from "./components/Modals/SnippetRunModal";
import { EditSyncToast } from "./components/Sidebar/EditSyncToast";
import { Sidebar } from "./components/Sidebar/Sidebar";
import {
  DockWorkspace,
  type DockWorkspaceHandle,
} from "./components/Workspace/DockWorkspace";
import type { TerminalPanelParams } from "./components/Workspace/TerminalPanel";
import type { RdpPanelParams } from "./components/Workspace/RdpPanel";
import type { VncPanelParams } from "./components/Workspace/VncPanel";
import type { DualSftpPanelParams } from "./components/Workspace/DualSftpPanel";
import { isDesktop, isPopoutWindow } from "./runtime/desktop";
import { useBroadcastStore } from "./stores/broadcastStore";
import { useEditStore } from "./stores/editStore";
import { useInventoryStore } from "./stores/inventoryStore";
import { usePopoutStore } from "./stores/popoutStore";
import { useRdpStore } from "./stores/rdpStore";
import { useSettingsStore } from "./stores/settingsStore";
import { useSftpStore } from "./stores/sftpStore";
import { useSnippetStore } from "./stores/snippetStore";
import { useTerminalStore } from "./stores/terminalStore";
import { useUpdaterStore } from "./stores/updaterStore";
import { terminalRegistry } from "./terminal/terminalRegistry";
import {
  comboHasModifier,
  isEditableInputTarget,
  matchesKeyCombo,
} from "./utils/keybindings";
import { getReconnectTarget } from "./utils/reconnectRegistry";
import { resolveTargetGroupForNewPanel } from "./utils/dockLayout";

export default function App() {
  const fetchAll = useInventoryStore((s) => s.fetchAll);
  const dockApiRef = useRef<DockviewApi | null>(null);
  const dockWorkspaceRef = useRef<DockWorkspaceHandle>(null);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);

  const [hostModalOpen, setHostModalOpen] = useState(false);
  const [editingHost, setEditingHost] = useState<SSHHost | null>(null);
  const [duplicateHost, setDuplicateHost] = useState<SSHHost | null>(null);
  const [manageOpen, setManageOpen] = useState(false);
  const [editingFolder, setEditingFolder] = useState<Folder | null>(null);
  const [folderModalOpen, setFolderModalOpen] = useState(false);
  const [quickSwitcherOpen, setQuickSwitcherOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>("general");
  const [aboutOpen, setAboutOpen] = useState(false);

  const otherModalOpenRef = useRef(false);
  const quickSwitcherOpenRef = useRef(false);
  otherModalOpenRef.current =
    hostModalOpen || manageOpen || folderModalOpen || settingsOpen || aboutOpen;
  quickSwitcherOpenRef.current = quickSwitcherOpen;

  const autoReturnedNotice = useRdpStore((s) => s.autoReturnedNotice);
  const dismissAutoReturnedNotice = useRdpStore(
    (s) => s.dismissAutoReturnedNotice
  );
  const snippetNotice = useSnippetStore((s) => s.notice);
  const clearSnippetNotice = useSnippetStore((s) => s.clearNotice);
  const hasVisibleEmbedRdp = useRdpStore((s) =>
    Object.entries(s.embedPanels).some(
      ([id, p]) =>
        (p.state === "connecting" ||
          p.state === "connected" ||
          p.state === "active") &&
        p.window_mode !== "native-popout" &&
        Boolean(s.embedVisiblePanels[id])
    )
  );

  useEffect(() => {
    if (!autoReturnedNotice) return;
    dockApiRef.current?.getPanel(autoReturnedNotice.panelId)?.api.setActive();
    const timer = window.setTimeout(() => {
      useRdpStore.getState().dismissAutoReturnedNotice();
    }, 10000);
    return () => window.clearTimeout(timer);
  }, [autoReturnedNotice]);

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason(
        "rdpAutoReturnToast",
        Boolean(autoReturnedNotice) && hasVisibleEmbedRdp
      );
    return () => {
      useRdpStore
        .getState()
        .setOcclusionReason("rdpAutoReturnToast", false);
    };
  }, [autoReturnedNotice, hasVisibleEmbedRdp]);

  useEffect(() => {
    void fetchAll();
    void useSnippetStore.getState().fetchSnippets();
    let autoCheckTimer: number | null = null;
    let disposed = false;

    void useSettingsStore
      .getState()
      .loadSettings()
      .then(() => {
        if (
          disposed ||
          !isDesktop() ||
          isPopoutWindow() ||
          !useSettingsStore.getState().autoCheckUpdates
        ) {
          return;
        }
        autoCheckTimer = window.setTimeout(() => {
          if (!disposed) {
            void useUpdaterStore.getState().checkForUpdates({ silent: true });
          }
        }, 2500);
      });

    if (isDesktop()) {
      const stopRdp = useRdpStore.getState().connectEmbedEvents();
      const stopEdit = useEditStore.getState().connectEvents();
      const stopSftpDl = useSftpStore.getState().connectDownloadEvents();
      const stopSnippets = useSnippetStore.getState().connectEvents();
      const stopPopout = !isPopoutWindow()
        ? usePopoutStore.getState().connectEvents({
            onDetachMainPanel: (panelId) => {
              dockWorkspaceRef.current?.detachPanelForPopout(panelId);
            },
            onReturnPopoutTab: (ev) => {
              dockWorkspaceRef.current?.returnPanelFromPopout(ev);
            },
            onDisposeMainPanel: (panelId) => {
              dockApiRef.current?.getPanel(panelId)?.api.close();
            },
          })
        : () => {};
      const stopUpdater = !isPopoutWindow()
        ? useUpdaterStore.getState().connectEvents()
        : () => {};
      return () => {
        disposed = true;
        if (autoCheckTimer !== null) {
          window.clearTimeout(autoCheckTimer);
        }
        stopRdp();
        stopEdit();
        stopSftpDl();
        stopSnippets();
        stopPopout();
        stopUpdater();
      };
    }
    const stopSftpDl = useSftpStore.getState().connectDownloadEvents();
    const stopSnippets = useSnippetStore.getState().connectEvents();
    return () => {
      disposed = true;
      if (autoCheckTimer !== null) {
        window.clearTimeout(autoCheckTimer);
      }
      stopSftpDl();
      stopSnippets();
    };
  }, [fetchAll]);

  useEffect(() => {
    function onBeforeUnload(e: BeforeUnloadEvent) {
      if (useEditStore.getState().hasUnsavedChanges()) {
        e.preventDefault();
        e.returnValue = "";
      }
    }
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => window.removeEventListener("beforeunload", onBeforeUnload);
  }, []);

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason(
        "modal",
        hostModalOpen || manageOpen || folderModalOpen || settingsOpen || aboutOpen
      );
  }, [hostModalOpen, manageOpen, folderModalOpen, settingsOpen, aboutOpen]);

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("quickSwitcher", quickSwitcherOpen);
  }, [quickSwitcherOpen]);

  useEffect(() => {
    function onGlobalKeyDown(e: KeyboardEvent) {
      const hasBlockingDialog =
        otherModalOpenRef.current ||
        Boolean(document.querySelector('[role="dialog"]:not([data-quick-switcher])')) ||
        Boolean(document.querySelector('[role="menu"]'));
      if (hasBlockingDialog) {
        return;
      }

      const activePanelId = dockApiRef.current?.activePanel?.id;
      if (
        !quickSwitcherOpenRef.current &&
        activePanelId &&
        useTerminalStore.getState().panels[activePanelId]?.passthrough
      ) {
        if (
          (e.ctrlKey || e.metaKey) &&
          e.altKey &&
          !e.shiftKey &&
          e.key === "Home"
        ) {
          e.preventDefault();
          e.stopPropagation();
          useTerminalStore.getState().updatePanel(activePanelId, { passthrough: false });
          return;
        }
        if (document.activeElement?.closest(".xterm")) {
          return;
        }
      }

      const kb = useSettingsStore.getState().keybindings;

      // Reconnect active disconnected SSH/RDP/VNC panel (e.g. pressing R).
      if (
        !quickSwitcherOpenRef.current &&
        !e.repeat &&
        matchesKeyCombo(e, kb.reconnectSession)
      ) {
        const activePanelId = dockApiRef.current?.activePanel?.id;
        const target = activePanelId ? getReconnectTarget(activePanelId) : undefined;
        if (
          target &&
          target.isDisconnected &&
          !target.isInputBlocked &&
          !isEditableInputTarget(e.target, {
            allowXtermTextarea: Boolean(target.isTerminal),
          })
        ) {
          e.preventDefault();
          target.reconnect();
          return;
        }
      }

      // Quick Switcher (configured combo, or fallback Ctrl+Shift+K / Ctrl+Shift+P when unassigned)
      const isQuickCombo = matchesKeyCombo(e, kb.quickSwitcher);
      const ctrlOrMeta = e.ctrlKey || e.metaKey;
      const key = e.key.toLowerCase();
      const isFallbackQuick =
        ctrlOrMeta &&
        e.shiftKey &&
        (key === "k" || key === "p") &&
        !Object.values(kb).some(
          (assigned) =>
            assigned.toLowerCase() === `ctrl+shift+${key}`
        );

      if (isQuickCombo || isFallbackQuick) {
        const needsNonInputFocus =
          isQuickCombo &&
          !e.shiftKey &&
          !e.altKey &&
          comboHasModifier(kb.quickSwitcher);
        if (needsNonInputFocus) {
          const el = document.activeElement as HTMLElement | null;
          const inInput =
            isEditableInputTarget(el) ||
            Boolean(el?.closest(".xterm")) ||
            Boolean(el?.closest(".vnc-canvas-root"));
          if (!inInput) {
            e.preventDefault();
            setQuickSwitcherOpen((v) => !v);
          }
          return;
        }
        e.preventDefault();
        setQuickSwitcherOpen((v) => !v);
        return;
      }

      if (quickSwitcherOpenRef.current) {
        return;
      }

      // Close active Dockview panel
      if (matchesKeyCombo(e, kb.closePanel)) {
        e.preventDefault();
        dockApiRef.current?.activePanel?.api.close();
        return;
      }

      // Toggle sidebar
      if (matchesKeyCombo(e, kb.toggleSidebar)) {
        e.preventDefault();
        setSidebarCollapsed((c) => !c);
        return;
      }

      // Toggle Hosts / SFTP sidebar tab
      if (matchesKeyCombo(e, kb.toggleSidebarMode)) {
        e.preventDefault();
        setSidebarCollapsed(false);
        const sftp = useSftpStore.getState();
        sftp.setSidebarMode(sftp.sidebarMode === "hosts" ? "sftp" : "hosts");
        return;
      }

      // Toggle broadcast input
      if (matchesKeyCombo(e, kb.toggleBroadcast)) {
        e.preventDefault();
        useBroadcastStore
          .getState()
          .toggleBroadcast(dockApiRef.current?.activePanel?.id ?? null);
        return;
      }

      // Cycle open Dockview panels forward / backward
      const isNext = matchesKeyCombo(e, kb.nextPanel);
      const isPrev = matchesKeyCombo(e, kb.prevPanel);
      if (isNext || isPrev) {
        const api = dockApiRef.current;
        if (!api || api.panels.length <= 1) return;
        e.preventDefault();
        const curIdx = api.activePanel
          ? api.panels.findIndex((p) => p.id === api.activePanel?.id)
          : -1;
        const delta = isPrev ? -1 : 1;
        const nextIdx =
          curIdx === -1
            ? 0
            : (curIdx + delta + api.panels.length) % api.panels.length;
        api.panels[nextIdx]?.api.setActive();
      }
    }
    window.addEventListener("keydown", onGlobalKeyDown);
    return () => window.removeEventListener("keydown", onGlobalKeyDown);
  }, []);

  useEffect(() => {
    useSftpStore.getState().setSidebarCollapsed(sidebarCollapsed);
  }, [sidebarCollapsed]);

  const handleOpenHost = useCallback((host: SSHHost) => {
    const api = dockApiRef.current;
    if (!api) return;

    const panelId = `term-${host.id}-${crypto.randomUUID().slice(0, 8)}`;
    void terminalRegistry.startNewSession(
      panelId,
      host.id,
      host.name,
      host.address,
      false
    );

    const targetGroup = resolveTargetGroupForNewPanel(api);
    api.addPanel<TerminalPanelParams>({
      id: panelId,
      component: "terminal",
      tabComponent: "terminalTab",
      title: host.name,
      ...(targetGroup
        ? { position: { referenceGroup: targetGroup.id, direction: "within" } }
        : {}),
      params: {
        panelId,
        hostId: host.id,
        hostName: host.name,
        hostAddress: host.address,
      },
    });
  }, []);

  const handleOpenRdpTab = useCallback(
    (host: SSHHost, promptCredentials = false) => {
      const api = dockApiRef.current;
      if (!api) return;

      const panelId = `rdp-${host.id}-${crypto.randomUUID().slice(0, 8)}`;
      const targetGroup = resolveTargetGroupForNewPanel(api);
      api.addPanel<RdpPanelParams>({
        id: panelId,
        component: "rdp",
        tabComponent: "rdpTab",
        title: host.name,
        ...(targetGroup
          ? { position: { referenceGroup: targetGroup.id, direction: "within" } }
          : {}),
        params: {
          panelId,
          hostId: host.id,
          hostName: host.name,
          hostAddress: host.address,
          promptCredentials,
        },
      });
    },
    []
  );

  const handleOpenVncTab = useCallback(
    (host: SSHHost) => {
      const api = dockApiRef.current;
      if (!api) return;

      const panelId = `vnc-${host.id}-${crypto.randomUUID().slice(0, 8)}`;
      const targetGroup = resolveTargetGroupForNewPanel(api);
      api.addPanel<VncPanelParams>({
        id: panelId,
        component: "vnc",
        tabComponent: "vncTab",
        title: host.name,
        ...(targetGroup
          ? { position: { referenceGroup: targetGroup.id, direction: "within" } }
          : {}),
        params: {
          panelId,
          hostId: host.id,
          hostName: host.name,
          hostAddress: host.address,
          onOpenTerminal: handleOpenHost,
        },
      });
    },
    [handleOpenHost]
  );

  const handleOpenSftp = useCallback((host: SSHHost) => {
    setSidebarCollapsed(false);
    useSftpStore.getState().openStandalone(host.id);
  }, []);

  const handleOpenDualSftp = useCallback((initialLeftHostId?: string) => {
    const api = dockApiRef.current;
    if (!api) return;
    const existing = api.panels.find((p) => p.id.startsWith("dual-sftp-"));
    if (existing && !initialLeftHostId) {
      existing.api.setActive();
      return;
    }
    const panelId = `dual-sftp-${crypto.randomUUID().slice(0, 8)}`;
    const targetGroup = resolveTargetGroupForNewPanel(api);
    api.addPanel<DualSftpPanelParams>({
      id: panelId,
      component: "dualSftp",
      tabComponent: "dualSftpTab",
      title: "雙欄傳輸",
      ...(targetGroup
        ? { position: { referenceGroup: targetGroup.id, direction: "within" } }
        : {}),
      params: {
        panelId,
        initialLeftHostId,
      },
    });
  }, []);

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      <a
        href="#workspace-main"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-[100] focus:rounded focus:bg-[var(--accent)] focus:px-3 focus:py-1.5 focus:text-xs focus:font-medium focus:text-white"
      >
        跳至主要工作區
      </a>

      {!isPopoutWindow() && (
        <TitleBar
          onOpenSettings={(tab = "general") => {
            setSettingsTab(tab);
            setSettingsOpen(true);
          }}
          onOpenAbout={() => setAboutOpen(true)}
          onOpenQuickSwitcher={() => setQuickSwitcherOpen(true)}
          onOpenDualSftp={() => handleOpenDualSftp()}
        />
      )}

      <div className="flex min-h-0 flex-1 overflow-hidden">
        <Sidebar
          collapsed={sidebarCollapsed}
          onToggleCollapse={() => setSidebarCollapsed((c) => !c)}
          onConnectHost={handleOpenHost}
          onOpenRdpTab={handleOpenRdpTab}
          onOpenVncTab={handleOpenVncTab}
          onOpenSftp={handleOpenSftp}
          onOpenDualSftp={handleOpenDualSftp}
          onNewHost={() => {
            setEditingHost(null);
            setDuplicateHost(null);
            setHostModalOpen(true);
          }}
          onEditHost={(h) => {
            setEditingHost(h);
            setDuplicateHost(null);
            setHostModalOpen(true);
          }}
          onDuplicateHost={(h) => {
            setEditingHost(null);
            setDuplicateHost(h);
            setHostModalOpen(true);
          }}
          onNewFolder={() => {
            setEditingFolder(null);
            setFolderModalOpen(true);
          }}
          onEditFolder={(f) => {
            setEditingFolder(f);
            setFolderModalOpen(true);
          }}
          onOpenManage={() => setManageOpen(true)}
          onOpenUpdates={() => {
            setSettingsTab("updates");
            setSettingsOpen(true);
          }}
          onHostDeleted={(hostId) => {
            const api = dockApiRef.current;
            if (!api) return;
            for (const panel of [...api.panels]) {
              const params = panel.params as { hostId?: string } | undefined;
              if (params?.hostId === hostId) {
                panel.api.close();
              }
            }
          }}
        />

        <main
          id="workspace-main"
          tabIndex={-1}
          className="relative flex min-w-0 flex-1 overflow-hidden outline-none"
        >
          <DockWorkspace
            ref={dockWorkspaceRef}
            onReady={(api) => {
              dockApiRef.current = api;
            }}
          />
        </main>
      </div>

      {hostModalOpen && (
        <HostModal
          open={hostModalOpen}
          editingHost={editingHost}
          duplicateFrom={duplicateHost}
          onOpenManageCredentials={() => setManageOpen(true)}
          onClose={() => setHostModalOpen(false)}
        />
      )}

      {manageOpen && (
        <ManageModal
          open={manageOpen}
          onClose={() => setManageOpen(false)}
        />
      )}

      {folderModalOpen && (
        <FolderModal
          open={folderModalOpen}
          editingFolder={editingFolder}
          onClose={() => {
            setFolderModalOpen(false);
            setEditingFolder(null);
          }}
        />
      )}

      <AuthChallengeModal />
      <SnippetEditorModal />
      <SnippetRunModal />

      {quickSwitcherOpen && (
        <QuickSwitcherModal
          open={quickSwitcherOpen}
          dockApi={dockApiRef.current}
          onClose={() => setQuickSwitcherOpen(false)}
          onConnectHost={handleOpenHost}
          onOpenRdpTab={(h) => handleOpenRdpTab(h, false)}
          onOpenVncTab={handleOpenVncTab}
          onOpenSftp={handleOpenSftp}
          onNewHost={() => {
            setEditingHost(null);
            setDuplicateHost(null);
            setHostModalOpen(true);
          }}
          onNewFolder={() => {
            setEditingFolder(null);
            setFolderModalOpen(true);
          }}
          onOpenManage={() => setManageOpen(true)}
          onToggleSidebar={() => setSidebarCollapsed((c) => !c)}
          onOpenSettings={(tab = "keybindings") => {
            setSettingsTab(tab);
            setSettingsOpen(true);
          }}
        />
      )}

      {settingsOpen && (
        <SettingsModal
          open={settingsOpen}
          initialTab={settingsTab}
          onClose={() => setSettingsOpen(false)}
        />
      )}

      {aboutOpen && (
        <AboutModal
          open={aboutOpen}
          onClose={() => setAboutOpen(false)}
          onOpenUpdates={() => {
            setSettingsTab("updates");
            setSettingsOpen(true);
          }}
          onOpenKeybindings={() => {
            setSettingsTab("keybindings");
            setSettingsOpen(true);
          }}
        />
      )}

      {isDesktop() && <EditSyncToast sidebarCollapsed={sidebarCollapsed} />}

      {snippetNotice && (
        <div
          role={snippetNotice.kind === "error" ? "alert" : "status"}
          aria-live="polite"
          className={`pointer-events-auto fixed right-4 bottom-4 z-50 flex max-w-sm items-start gap-2 rounded-lg border px-3 py-2 text-xs shadow-xl ring-1 ring-[var(--border-highlight)] backdrop-blur-sm ${
            snippetNotice.kind === "error"
              ? "border-[var(--status-error)]/60 bg-[var(--bg-surface)]/95 text-[var(--status-error)]"
              : snippetNotice.kind === "success"
                ? "border-[var(--status-active)]/50 bg-[var(--bg-surface)]/95 text-[var(--text-primary)]"
                : "border-[var(--accent)]/50 bg-[var(--bg-surface)]/95 text-[var(--text-primary)]"
          }`}
        >
          <div className="min-w-0 flex-1">
            <div className="font-medium">{snippetNotice.title}</div>
            {snippetNotice.detail && (
              <div className="mt-0.5 truncate text-[11px] text-[var(--text-muted)]">
                {snippetNotice.detail}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={clearSnippetNotice}
            aria-label="關閉通知"
            className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {autoReturnedNotice && (
        <div
          role="status"
          aria-live="polite"
          className="pointer-events-auto fixed top-12 right-4 z-50 flex w-96 max-w-[calc(100vw-2rem)] items-start gap-2.5 rounded-lg border border-[var(--status-warn)]/60 bg-[var(--bg-surface)]/95 p-3 shadow-2xl ring-1 ring-[var(--border-highlight)] backdrop-blur-sm"
        >
          <Monitor
            aria-hidden="true"
            className="mt-0.5 h-4 w-4 shrink-0 text-[var(--protocol-rdp)]"
          />
          <div className="min-w-0 flex-1">
            <div className="truncate text-xs font-semibold text-[var(--text-primary)]">
              獨立視窗已收回主工作區：{autoReturnedNotice.hostName}
            </div>
            <div className="mt-0.5 break-words text-[11px] text-[var(--text-secondary)]">
              {autoReturnedNotice.reason}，請於分頁內重新連線。
            </div>
          </div>
          <button
            type="button"
            onClick={dismissAutoReturnedNotice}
            title="關閉通知"
            aria-label="關閉通知"
            className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
    </div>
  );
}
