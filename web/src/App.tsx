import { useCallback, useEffect, useRef, useState } from "react";
import type { DockviewApi } from "dockview-react";
import { Monitor, X } from "lucide-react";
import type { Folder, SSHHost } from "./api/types";
import { AuthChallengeModal } from "./components/Modals/AuthChallengeModal";
import { FolderModal } from "./components/Modals/FolderModal";
import { HostModal } from "./components/Modals/HostModal";
import { ManageModal } from "./components/Modals/ManageModal";
import { QuickSwitcherModal } from "./components/Modals/QuickSwitcherModal";
import { EditSyncToast } from "./components/Sidebar/EditSyncToast";
import { Sidebar } from "./components/Sidebar/Sidebar";
import { DockWorkspace } from "./components/Workspace/DockWorkspace";
import type { TerminalPanelParams } from "./components/Workspace/TerminalPanel";
import type { RdpPanelParams } from "./components/Workspace/RdpPanel";
import type { VncPanelParams } from "./components/Workspace/VncPanel";
import { isDesktop, isPopoutWindow } from "./runtime/desktop";
import { useEditStore } from "./stores/editStore";
import { useInventoryStore } from "./stores/inventoryStore";
import { usePopoutStore } from "./stores/popoutStore";
import { useRdpStore } from "./stores/rdpStore";
import { useSftpStore } from "./stores/sftpStore";
import { terminalRegistry } from "./terminal/terminalRegistry";

export default function App() {
  const fetchAll = useInventoryStore((s) => s.fetchAll);
  const dockApiRef = useRef<DockviewApi | null>(null);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);

  const [hostModalOpen, setHostModalOpen] = useState(false);
  const [editingHost, setEditingHost] = useState<SSHHost | null>(null);
  const [duplicateHost, setDuplicateHost] = useState<SSHHost | null>(null);
  const [manageOpen, setManageOpen] = useState(false);
  const [editingFolder, setEditingFolder] = useState<Folder | null>(null);
  const [folderModalOpen, setFolderModalOpen] = useState(false);
  const [quickSwitcherOpen, setQuickSwitcherOpen] = useState(false);

  const otherModalOpenRef = useRef(false);
  const quickSwitcherOpenRef = useRef(false);
  otherModalOpenRef.current = hostModalOpen || manageOpen || folderModalOpen;
  quickSwitcherOpenRef.current = quickSwitcherOpen;

  const autoReturnedNotice = useRdpStore((s) => s.autoReturnedNotice);
  const dismissAutoReturnedNotice = useRdpStore(
    (s) => s.dismissAutoReturnedNotice
  );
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
    if (isDesktop()) {
      const stopRdp = useRdpStore.getState().connectEmbedEvents();
      const stopEdit = useEditStore.getState().connectEvents();
      const stopPopout = !isPopoutWindow()
        ? usePopoutStore.getState().connectEvents()
        : () => {};
      return () => {
        stopRdp();
        stopEdit();
        stopPopout();
      };
    }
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
      .setOcclusionReason("modal", hostModalOpen || manageOpen || folderModalOpen);
  }, [hostModalOpen, manageOpen, folderModalOpen]);

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("quickSwitcher", quickSwitcherOpen);
  }, [quickSwitcherOpen]);

  useEffect(() => {
    function onGlobalKeyDown(e: KeyboardEvent) {
      const ctrlOrMeta = e.ctrlKey || e.metaKey;
      if (!ctrlOrMeta) return;
      const key = e.key.toLowerCase();

      const hasBlockingDialog =
        otherModalOpenRef.current ||
        Boolean(document.querySelector('[role="dialog"]:not([data-quick-switcher])'));
      if (hasBlockingDialog) {
        return;
      }

      // Ctrl+Shift+K / Ctrl+Shift+P (global) or Ctrl+K (outside terminal/inputs) -> Quick Switcher
      if (e.shiftKey && (key === "k" || key === "p")) {
        e.preventDefault();
        setQuickSwitcherOpen((v) => !v);
        return;
      }
      if (!e.shiftKey && !e.altKey && key === "k") {
        const el = document.activeElement as HTMLElement | null;
        const inInput =
          el?.tagName === "INPUT" ||
          el?.tagName === "TEXTAREA" ||
          el?.tagName === "SELECT" ||
          el?.isContentEditable ||
          Boolean(el?.closest(".xterm")) ||
          Boolean(el?.closest(".vnc-canvas-root"));
        if (!inInput) {
          e.preventDefault();
          setQuickSwitcherOpen((v) => !v);
        }
        return;
      }

      if (quickSwitcherOpenRef.current) {
        return;
      }

      // Ctrl+Shift+W -> close active Dockview panel
      if (e.shiftKey && key === "w") {
        e.preventDefault();
        dockApiRef.current?.activePanel?.api.close();
        return;
      }

      // Ctrl+Shift+B -> toggle sidebar
      if (e.shiftKey && key === "b") {
        e.preventDefault();
        setSidebarCollapsed((c) => !c);
        return;
      }

      // Ctrl+Shift+E -> toggle Hosts / SFTP sidebar tab
      if (e.shiftKey && key === "e") {
        e.preventDefault();
        setSidebarCollapsed(false);
        const sftp = useSftpStore.getState();
        sftp.setSidebarMode(sftp.sidebarMode === "hosts" ? "sftp" : "hosts");
        return;
      }

      // Ctrl+Tab / Ctrl+Shift+Tab -> cycle open Dockview panels
      if (e.ctrlKey && e.key === "Tab") {
        const api = dockApiRef.current;
        if (!api || api.panels.length <= 1) return;
        e.preventDefault();
        const curIdx = api.activePanel
          ? api.panels.findIndex((p) => p.id === api.activePanel?.id)
          : -1;
        const delta = e.shiftKey ? -1 : 1;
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

    api.addPanel<TerminalPanelParams>({
      id: panelId,
      component: "terminal",
      tabComponent: "terminalTab",
      title: host.name,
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
      api.addPanel<RdpPanelParams>({
        id: panelId,
        component: "rdp",
        tabComponent: "rdpTab",
        title: host.name,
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
      api.addPanel<VncPanelParams>({
        id: panelId,
        component: "vnc",
        tabComponent: "vncTab",
        title: host.name,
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

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      <a
        href="#workspace-main"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-[100] focus:rounded focus:bg-[var(--accent)] focus:px-3 focus:py-1.5 focus:text-xs focus:font-medium focus:text-white"
      >
        跳至主要工作區
      </a>

      <Sidebar
        collapsed={sidebarCollapsed}
        onToggleCollapse={() => setSidebarCollapsed((c) => !c)}
        onConnectHost={handleOpenHost}
        onOpenRdpTab={handleOpenRdpTab}
        onOpenVncTab={handleOpenVncTab}
        onOpenSftp={handleOpenSftp}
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
          onReady={(api) => {
            dockApiRef.current = api;
          }}
          onNewHost={() => {
            setEditingHost(null);
            setDuplicateHost(null);
            setHostModalOpen(true);
          }}
        />
      </main>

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
        />
      )}

      {isDesktop() && <EditSyncToast sidebarCollapsed={sidebarCollapsed} />}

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
