import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Minimize2,
  Monitor,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  Terminal as TerminalIcon,
  WifiOff,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import type { PopoutKind } from "../../api/types";
import { isDesktop } from "../../runtime/desktop";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { useEditStore } from "../../stores/editStore";
import { useInventoryStore } from "../../stores/inventoryStore";
import { nextPanelSeq, useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useSftpStore } from "../../stores/sftpStore";
import { useSnippetStore } from "../../stores/snippetStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  comboHasModifier,
  isEditableInputTarget,
  matchesKeyCombo,
} from "../../utils/keybindings";
import { getReconnectTarget } from "../../utils/reconnectRegistry";
import {
  TESTBENCH_TAB_DRAG_MIME,
  parseTabDragPayload,
} from "../../utils/tabDrag";
import { AuthChallengeModal } from "../Modals/AuthChallengeModal";
import { SnippetEditorModal } from "../Modals/SnippetEditorModal";
import { SnippetRunModal } from "../Modals/SnippetRunModal";
import { EditSyncToast } from "../Sidebar/EditSyncToast";
import { SftpPane } from "../Sidebar/SftpPane";
import { BroadcastBanner } from "../Workspace/BroadcastBanner";
import { BroadcastControl } from "../Workspace/BroadcastControl";
import { PopoutCloseConfirmModal } from "./PopoutCloseConfirmModal";
import { PopoutHostPicker } from "./PopoutHostPicker";
import {
  PopoutSshWorkspace,
  type PopoutActiveTabInfo,
  type PopoutInitialTab,
  type PopoutSshWorkspaceHandle,
} from "./PopoutSshWorkspace";

interface PopoutParams {
  kind: PopoutKind;
  windowId: string;
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string;
}

interface NoticeState {
  id: number;
  kind: "success" | "error" | "info";
  title: string;
  detail?: string;
}

const DEFAULT_SFTP_WIDTH = 320;
const MIN_SFTP_WIDTH = 240;
const MAX_SFTP_WIDTH = 600;

function parsePopoutParams(): PopoutParams {
  const qs = new URLSearchParams(window.location.search);
  const rawKind = qs.get("kind");
  const kind: PopoutKind = rawKind === "xrdp" ? "xrdp" : "ssh";
  const panelId = qs.get("panelId") ?? "";
  return {
    kind,
    windowId: qs.get("windowId") || panelId,
    panelId,
    hostId: qs.get("hostId") ?? "",
    hostName: qs.get("hostName") ?? "",
    hostAddress: qs.get("hostAddress") ?? "",
    sessionId: qs.get("sessionId") ?? "",
  };
}

export function PopoutApp() {
  const params = useMemo(() => parsePopoutParams(), []);
  const { kind, windowId, panelId, hostId, hostName, hostAddress, sessionId } =
    params;
  const surfaceId = kind === "ssh" ? `popout-${windowId}` : `popout-${panelId}`;

  const fetchAll = useInventoryStore((s) => s.fetchAll);
  const snippetNotice = useSnippetStore((s) => s.notice);

  const [activeSshTab, setActiveSshTab] = useState<PopoutActiveTabInfo | null>(
    () =>
      kind === "ssh" && panelId
        ? { panelId, hostId, hostName, hostAddress }
        : null
  );
  const [sshTabCount, setSshTabCount] = useState(
    kind === "ssh" && panelId ? 1 : 0
  );
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerTargetGroupId, setPickerTargetGroupId] = useState<
    string | undefined
  >(undefined);

  const effectivePanelId =
    kind === "ssh" ? (activeSshTab?.panelId ?? panelId) : panelId;
  const effectiveHostId =
    kind === "ssh" ? (activeSshTab?.hostId ?? hostId) : hostId;
  const effectiveHostName =
    kind === "ssh" ? (activeSshTab?.hostName ?? hostName) : hostName;
  const effectiveHostAddress =
    kind === "ssh" ? (activeSshTab?.hostAddress ?? hostAddress) : hostAddress;

  const termMeta = useTerminalStore((s) =>
    effectivePanelId ? s.panels[effectivePanelId] : undefined
  );
  const rdpInfo = useRdpStore((s) =>
    panelId ? s.embedPanels[panelId] : undefined
  );
  const rdpPanelOccluded = useRdpStore((s) =>
    panelId
      ? Object.keys(s.panelOcclusionReasons[panelId] ?? {}).length > 0
      : false
  );

  const sshWorkspaceRef = useRef<PopoutSshWorkspaceHandle>(null);
  const rdpViewportRef = useRef<HTMLDivElement>(null);
  const rdpRafRef = useRef<number | null>(null);
  const noticeIdRef = useRef(0);
  const effectivePanelIdRef = useRef(effectivePanelId);
  effectivePanelIdRef.current = effectivePanelId;

  const [sftpWidth, setSftpWidth] = useState(DEFAULT_SFTP_WIDTH);
  const [sftpCollapsed, setSftpCollapsed] = useState(false);
  const [draggingSplit, setDraggingSplit] = useState(false);
  const [closing, setClosing] = useState(false);
  const [closeConfirmOpen, setCloseConfirmOpen] = useState(false);
  const [externalDragOver, setExternalDragOver] = useState(false);
  const [notice, setNotice] = useState<NoticeState | null>(null);
  const sshTabCountRef = useRef(sshTabCount);
  sshTabCountRef.current = sshTabCount;

  const initialSshTab = useMemo<PopoutInitialTab | undefined>(() => {
    if (kind !== "ssh" || !panelId || !hostId || !sessionId) {
      return undefined;
    }
    return { panelId, hostId, hostName, hostAddress, sessionId };
  }, [hostAddress, hostId, hostName, kind, panelId, sessionId]);

  const handleNotice = useCallback(
    (
      noticeKind: "success" | "error" | "info",
      title: string,
      detail?: string
    ) => {
      const id = ++noticeIdRef.current;
      setNotice({ id, kind: noticeKind, title, detail });
    },
    []
  );

  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => {
      setNotice((cur) => (cur?.id === notice.id ? null : cur));
    }, 4000);
    return () => window.clearTimeout(timer);
  }, [notice]);

  const handleReturnToMain = useCallback(() => {
    if (closing) return;
    if (kind === "ssh") {
      if (!windowId) return;
      setClosing(true);
      void api.popout.closeWindow(windowId, false).catch((err) => {
        setClosing(false);
        handleNotice(
          "error",
          "無法收回主視窗",
          err instanceof Error ? err.message : String(err)
        );
      });
      return;
    }
    if (!panelId) return;
    setClosing(true);
    void api.popout.close(panelId, false).catch((err) => {
      setClosing(false);
      handleNotice(
        "error",
        "無法收回主視窗",
        err instanceof Error ? err.message : String(err)
      );
    });
  }, [closing, handleNotice, kind, panelId, windowId]);

  const handleRequestAddTab = useCallback((targetGroupId?: string) => {
    setPickerTargetGroupId(targetGroupId);
    setPickerOpen(true);
  }, []);

  const handleActiveTabChange = useCallback(
    (tab: PopoutActiveTabInfo | null, tabCount: number) => {
      setActiveSshTab(tab);
      setSshTabCount(tabCount);
    },
    []
  );

  const handleWindowCloseRequested = useCallback(() => {
    if (closing) return;
    if (sshTabCountRef.current <= 0) {
      setClosing(true);
      void api.popout.closeWindow(windowId, true).catch(() => setClosing(false));
      return;
    }
    setCloseConfirmOpen(true);
  }, [closing, windowId]);

  const handleConfirmCloseAndDisconnect = useCallback(() => {
    if (closing || !windowId) return;
    setClosing(true);
    void api.popout.closeWindow(windowId, true).catch((err) => {
      setClosing(false);
      setCloseConfirmOpen(false);
      handleNotice(
        "error",
        "無法關閉視窗",
        err instanceof Error ? err.message : String(err)
      );
    });
  }, [closing, handleNotice, windowId]);

  useEffect(() => {
    if (!snippetNotice) return;
    handleNotice(snippetNotice.kind, snippetNotice.title, snippetNotice.detail);
  }, [snippetNotice, handleNotice]);

  // Load inventory metadata, shared settings, and connect external-edit SSE events.
  useEffect(() => {
    void fetchAll();
    void useSnippetStore.getState().fetchSnippets();
    void useSettingsStore.getState().loadSettings();
    const onFocus = () => {
      void useSettingsStore.getState().loadSettings();
    };
    window.addEventListener("focus", onFocus);
    if (!isDesktop()) {
      const stopSftpDl = useSftpStore.getState().connectDownloadEvents();
      const stopSnippets = useSnippetStore.getState().connectEvents();
      return () => {
        window.removeEventListener("focus", onFocus);
        stopSftpDl();
        stopSnippets();
      };
    }
    const stopEditEvents = useEditStore.getState().connectEvents();
    const stopSftpDl = useSftpStore.getState().connectDownloadEvents();
    const stopSnippets = useSnippetStore.getState().connectEvents();
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      const sessions = Object.values(useEditStore.getState().sessions);
      const hasUnsaved = sessions.some(
        (s) =>
          s.status === "pending" ||
          s.status === "syncing" ||
          s.status === "conflict" ||
          s.status === "error"
      );
      if (hasUnsaved) {
        e.preventDefault();
        e.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      window.removeEventListener("focus", onFocus);
      stopEditEvents();
      stopSftpDl();
      stopSnippets();
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [fetchAll]);

  // Dynamic tab return, cycling, host picker, SFTP toggle, and reconnect shortcuts inside popout.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (
        document.querySelector('[role="dialog"]') ||
        document.querySelector('[role="menu"]')
      ) {
        return;
      }
      if (
        kind === "ssh" &&
        effectivePanelIdRef.current &&
        useTerminalStore.getState().panels[effectivePanelIdRef.current]?.passthrough
      ) {
        if (
          (e.ctrlKey || e.metaKey) &&
          e.altKey &&
          !e.shiftKey &&
          e.key === "Home"
        ) {
          e.preventDefault();
          e.stopPropagation();
          useTerminalStore
            .getState()
            .updatePanel(effectivePanelIdRef.current, { passthrough: false });
          return;
        }
        if (document.activeElement?.closest(".xterm")) {
          return;
        }
      }
      const kb = useSettingsStore.getState().keybindings;

      if (matchesKeyCombo(e, kb.closePanel)) {
        e.preventDefault();
        if (kind === "ssh") {
          sshWorkspaceRef.current?.returnActiveTab();
        } else {
          handleReturnToMain();
        }
        return;
      }

      if (kind !== "ssh") {
        return;
      }

      // Reconnect active disconnected SSH tab.
      if (!e.repeat && matchesKeyCombo(e, kb.reconnectSession)) {
        const curPanelId = effectivePanelIdRef.current;
        const target = curPanelId ? getReconnectTarget(curPanelId) : undefined;
        if (
          target &&
          target.isDisconnected &&
          !target.isInputBlocked &&
          !isEditableInputTarget(e.target, { allowXtermTextarea: true })
        ) {
          e.preventDefault();
          target.reconnect();
          return;
        }
      }

      // Open host picker to add a tab inside popout.
      const isQuickCombo = matchesKeyCombo(e, kb.quickSwitcher);
      const ctrlOrMeta = e.ctrlKey || e.metaKey;
      const key = e.key.toLowerCase();
      const isFallbackQuick =
        ctrlOrMeta &&
        e.shiftKey &&
        (key === "k" || key === "p") &&
        !Object.values(kb).some(
          (assigned) => assigned.toLowerCase() === `ctrl+shift+${key}`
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
            isEditableInputTarget(el) || Boolean(el?.closest(".xterm"));
          if (!inInput) {
            e.preventDefault();
            setPickerTargetGroupId(undefined);
            setPickerOpen((v) => !v);
          }
          return;
        }
        e.preventDefault();
        setPickerTargetGroupId(undefined);
        setPickerOpen((v) => !v);
        return;
      }

      if (
        matchesKeyCombo(e, kb.toggleSidebar) ||
        matchesKeyCombo(e, kb.toggleSidebarMode)
      ) {
        e.preventDefault();
        setSftpCollapsed((v) => !v);
        return;
      }

      if (matchesKeyCombo(e, kb.toggleBroadcast)) {
        e.preventDefault();
        useBroadcastStore
          .getState()
          .toggleBroadcast(effectivePanelIdRef.current);
        return;
      }

      const isNext = matchesKeyCombo(e, kb.nextPanel);
      const isPrev = matchesKeyCombo(e, kb.prevPanel);
      if (isNext || isPrev) {
        e.preventDefault();
        sshWorkspaceRef.current?.cycleTab(isPrev ? -1 : 1);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [handleReturnToMain, kind]);

  // xRDP bounds sync & occlusion tracking inside popout window.
  const syncRdpBounds = useCallback(() => {
    if (kind !== "xrdp" || !panelId) return;
    const el = rdpViewportRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const visible = rect.width >= 20 && rect.height >= 20;
    void api.embedRdp
      .updateBounds(panelId, {
        x: rect.left,
        y: rect.top,
        width: rect.width,
        height: rect.height,
        viewport_width: window.innerWidth,
        viewport_height: window.innerHeight,
        visible,
        seq: nextPanelSeq(panelId),
        surface_id: surfaceId,
      })
      .catch(() => {});
  }, [kind, panelId, surfaceId]);

  const scheduleRdpBoundsSync = useCallback(() => {
    if (rdpRafRef.current !== null) {
      window.cancelAnimationFrame(rdpRafRef.current);
    }
    rdpRafRef.current = window.requestAnimationFrame(() => {
      rdpRafRef.current = null;
      syncRdpBounds();
    });
  }, [syncRdpBounds]);

  useEffect(() => {
    if (kind !== "xrdp" || !panelId) return;
    const el = rdpViewportRef.current;
    if (!el) return;

    const stopRdp = useRdpStore.getState().connectEmbedEvents();
    scheduleRdpBoundsSync();

    const ro = new ResizeObserver(() => {
      scheduleRdpBoundsSync();
    });
    ro.observe(el);
    window.addEventListener("resize", scheduleRdpBoundsSync);

    const onDragStart = () =>
      useRdpStore.getState().setPanelOcclusionReason(panelId, "drag", true);
    const onDragEnd = () =>
      useRdpStore.getState().setPanelOcclusionReason(panelId, "drag", false);
    window.addEventListener("dragstart", onDragStart, true);
    window.addEventListener("dragend", onDragEnd, true);
    window.addEventListener("drop", onDragEnd, true);

    return () => {
      if (rdpRafRef.current !== null) {
        window.cancelAnimationFrame(rdpRafRef.current);
      }
      ro.disconnect();
      window.removeEventListener("resize", scheduleRdpBoundsSync);
      window.removeEventListener("dragstart", onDragStart, true);
      window.removeEventListener("dragend", onDragEnd, true);
      window.removeEventListener("drop", onDragEnd, true);
      useRdpStore.getState().setPanelOcclusionReason(panelId, "drag", false);
      stopRdp();
    };
  }, [kind, panelId, scheduleRdpBoundsSync]);

  // Occlude native xRDP HWND while dragging splitter or showing toast notice.
  useEffect(() => {
    if (kind !== "xrdp" || !panelId) return;
    useRdpStore.getState().setPanelOcclusionReason(panelId, "splitDrag", draggingSplit);
    return () => {
      useRdpStore.getState().setPanelOcclusionReason(panelId, "splitDrag", false);
    };
  }, [draggingSplit, kind, panelId]);

  useEffect(() => {
    if (kind !== "xrdp" || !panelId) return;
    useRdpStore.getState().setPanelOcclusionReason(panelId, "notice", notice !== null);
    return () => {
      useRdpStore.getState().setPanelOcclusionReason(panelId, "notice", false);
    };
  }, [kind, notice, panelId]);

  // Refit terminal or resync RDP bounds when SFTP sidebar is toggled.
  useEffect(() => {
    if (kind === "ssh") {
      requestAnimationFrame(() => terminalRegistry.fitAllVisible());
    } else if (kind === "xrdp" && panelId) {
      scheduleRdpBoundsSync();
    }
  }, [kind, panelId, sftpCollapsed, scheduleRdpBoundsSync]);

  // Resizable splitter drag handling.
  useEffect(() => {
    if (!draggingSplit) return;

    const onMouseMove = (e: MouseEvent) => {
      const next = Math.max(
        MIN_SFTP_WIDTH,
        Math.min(MAX_SFTP_WIDTH, window.innerWidth - e.clientX)
      );
      setSftpWidth(next);
    };

    const onMouseUp = () => {
      setDraggingSplit(false);
      if (kind === "ssh") {
        requestAnimationFrame(() => terminalRegistry.fitAllVisible());
      } else if (kind === "xrdp") {
        scheduleRdpBoundsSync();
      }
    };

    window.addEventListener("mousemove", onMouseMove);
    window.addEventListener("mouseup", onMouseUp);
    return () => {
      window.removeEventListener("mousemove", onMouseMove);
      window.removeEventListener("mouseup", onMouseUp);
    };
  }, [draggingSplit, kind, scheduleRdpBoundsSync]);

  const termStatus = termMeta?.status ?? "connecting";

  const termDotClass =
    termStatus === "active"
      ? "bg-[var(--status-active)]"
      : termStatus === "connecting" || termStatus === "detached"
        ? "bg-[var(--status-warn)] animate-pulse motion-reduce:animate-none"
        : "bg-[var(--status-error)]";

  const rdpState = rdpInfo?.state ?? "active";
  const rdpIsConnecting = rdpState === "connecting" || rdpState === "connected";

  return (
    <div
      onDragOver={(e) => {
        if (
          kind !== "ssh" ||
          e.defaultPrevented ||
          (e.target instanceof Element &&
            e.target.closest(".dockview-theme-testbench"))
        ) {
          setExternalDragOver(false);
          return;
        }
        if (e.dataTransfer?.types.includes(TESTBENCH_TAB_DRAG_MIME)) {
          e.preventDefault();
          e.dataTransfer.dropEffect = "move";
          setExternalDragOver(true);
        }
      }}
      onDragLeave={(e) => {
        if (
          e.currentTarget === e.target ||
          !e.currentTarget.contains(e.relatedTarget as Node | null)
        ) {
          setExternalDragOver(false);
        }
      }}
      onDrop={(e) => {
        setExternalDragOver(false);
        if (
          kind !== "ssh" ||
          e.defaultPrevented ||
          (e.target instanceof Element &&
            e.target.closest(".dockview-theme-testbench"))
        ) {
          return;
        }
        const raw = e.dataTransfer?.getData(TESTBENCH_TAB_DRAG_MIME);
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
        e.preventDefault();
        void api.popout
          .open({
            kind: "ssh",
            window_id: windowId,
            panel_id: payload.panelId,
            host_id: payload.hostId,
            host_name: payload.hostName,
            host_address: payload.hostAddress,
            session_id: payload.sessionId,
            title: `${payload.hostName} — SSH — Testbench`,
            origin: "main",
          })
          .catch((err) => {
            handleNotice(
              "error",
              "無法加入拖曳的分頁",
              err instanceof Error ? err.message : String(err)
            );
          });
      }}
      className={`flex h-screen w-screen flex-col overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)] ${
        draggingSplit ? "select-none cursor-col-resize" : ""
      }`}
    >
      {/* Slim 30px Top Bar */}
      <header className="flex h-[30px] shrink-0 items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 text-xs">
        <div className="flex min-w-0 items-center gap-2">
          {kind === "ssh" ? (
            <>
              <span
                aria-hidden="true"
                className={`h-2 w-2 shrink-0 rounded-full ${termDotClass}`}
              />
              <TerminalIcon
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-ssh)]"
              />
              <span className="truncate font-medium text-[var(--text-primary)]">
                {effectiveHostName || "SSH"}
              </span>
              {effectiveHostAddress && (
                <span className="font-mono-tech hidden truncate text-[11px] text-[var(--text-muted)] sm:inline">
                  {effectiveHostAddress}
                </span>
              )}
              {sshTabCount > 1 && (
                <span className="shrink-0 rounded bg-[var(--protocol-ssh)]/15 px-1.5 py-0 text-[11px] font-medium text-[var(--protocol-ssh)]">
                  {sshTabCount} 分頁
                </span>
              )}
            </>
          ) : (
            <>
              <Monitor
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-rdp)]"
              />
              <span className="truncate font-medium text-[var(--text-primary)]">
                {hostName || "xRDP"}
              </span>
              <span className="shrink-0 rounded border border-[var(--protocol-rdp)]/35 bg-[var(--protocol-rdp)]/10 px-1.5 py-0 text-[11px] text-[var(--protocol-rdp)]">
                xrdp
              </span>
              {hostAddress && (
                <span className="font-mono-tech hidden truncate text-[11px] text-[var(--text-muted)] sm:inline">
                  {rdpInfo?.target_addr || hostAddress}
                </span>
              )}
              <span
                className={`shrink-0 rounded px-1.5 py-0 text-[11px] ${
                  rdpState === "active"
                    ? "bg-[var(--status-active)]/15 text-[var(--status-active)]"
                    : rdpIsConnecting
                      ? "bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                      : "bg-[var(--status-error)]/15 text-[var(--status-error)]"
                }`}
              >
                {rdpState === "active"
                  ? "已連線"
                  : rdpState === "connected"
                    ? "登入中…"
                    : rdpState === "connecting"
                      ? "連線中…"
                      : rdpState === "disconnected"
                        ? "已中斷"
                        : "錯誤"}
              </span>
            </>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {kind === "ssh" && (
            <>
              <BroadcastControl variant="topbar" />
              <button
                type="button"
                onClick={() => {
                  setPickerTargetGroupId(undefined);
                  setPickerOpen((v) => !v);
                }}
                title="新增 SSH 分頁 (Ctrl+K)"
                aria-label="新增 SSH 分頁"
                className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                  pickerOpen
                    ? "bg-[var(--accent)]/20 text-[var(--accent)]"
                    : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                }`}
              >
                <Plus aria-hidden="true" className="h-3 w-3" />
                新增分頁
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => setSftpCollapsed((v) => !v)}
            title={sftpCollapsed ? "展開 SFTP 面板" : "收合 SFTP 面板"}
            aria-label={sftpCollapsed ? "展開 SFTP 面板" : "收合 SFTP 面板"}
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            {sftpCollapsed ? (
              <PanelRightOpen aria-hidden="true" className="h-3 w-3" />
            ) : (
              <PanelRightClose aria-hidden="true" className="h-3 w-3" />
            )}
            SFTP
          </button>
          {kind === "ssh" && sshTabCount > 1 && (
            <button
              type="button"
              onClick={() => sshWorkspaceRef.current?.returnActiveTab()}
              title="收回目前分頁至主視窗 (Ctrl+Shift+W)"
              className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Minimize2 aria-hidden="true" className="h-3 w-3" />
              收回分頁
            </button>
          )}
          <button
            type="button"
            disabled={closing}
            onClick={handleReturnToMain}
            title={
              kind === "ssh" && sshTabCount > 1
                ? "將此視窗所有分頁收回主視窗"
                : "收回主視窗 (Ctrl+Shift+W)"
            }
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
          >
            <Minimize2 aria-hidden="true" className="h-3 w-3" />
            {kind === "ssh" && sshTabCount > 1 ? "全部收回" : "收回主視窗"}
          </button>
        </div>
      </header>

      {/* Main Split Body */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* Left Workspace Pane */}
        {kind === "ssh" ? (
          <div className="relative flex min-w-0 flex-1 flex-col bg-[var(--bg-terminal)]">
            <BroadcastBanner />
            <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
              <PopoutSshWorkspace
                ref={sshWorkspaceRef}
                windowId={windowId}
                initialTab={initialSshTab}
                onActiveTabChange={handleActiveTabChange}
                onRequestAddTab={handleRequestAddTab}
                onCloseRequested={handleWindowCloseRequested}
                onNotice={handleNotice}
              />
              {sshTabCount === 0 && (
                <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-xs text-[var(--text-muted)]">
                  正在關閉視窗…
                </div>
              )}
            </div>
          </div>
        ) : (
          <div
            ref={rdpViewportRef}
            className="relative flex min-h-[240px] min-w-[320px] flex-1 items-center justify-center overflow-hidden bg-[var(--bg-terminal)]"
          >
            {(rdpState === "active" || rdpState === "connected") &&
              rdpPanelOccluded && (
                <div className="pointer-events-none rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs text-[var(--text-muted)]">
                  彈窗或選單顯示中，關閉後自動恢復遠端桌面畫面
                </div>
              )}
            {rdpState === "connecting" && (
              <div className="pointer-events-none flex flex-col items-center gap-2 text-xs text-[var(--text-muted)]">
                <div className="h-5 w-5 animate-spin motion-reduce:animate-none rounded-full border-2 border-[var(--protocol-rdp)] border-t-transparent" />
                <span>正在同步遠端桌面視窗…</span>
              </div>
            )}
            {(rdpState === "disconnected" || rdpState === "error") && (
              <div className="flex max-w-md flex-col items-center gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5 text-center shadow-lg">
                <WifiOff
                  aria-hidden="true"
                  className="h-6 w-6 text-[var(--status-error)]"
                />
                <div className="space-y-1">
                  <div className="text-sm font-semibold text-[var(--text-primary)]">
                    {rdpState === "error" ? "遠端桌面連線錯誤" : "遠端桌面已中斷"}
                  </div>
                  {rdpInfo?.error && (
                    <div className="break-all text-xs text-[var(--text-muted)]">
                      {rdpInfo.error}
                    </div>
                  )}
                </div>
                <button
                  type="button"
                  disabled={closing}
                  onClick={handleReturnToMain}
                  className="flex items-center gap-1.5 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                >
                  <Minimize2 aria-hidden="true" className="h-3.5 w-3.5" />
                  收回主視窗重連
                </button>
              </div>
            )}
          </div>
        )}

        {/* Draggable Splitter & Right SFTP Pane */}
        {!sftpCollapsed && (
          <>
            <div
              role="separator"
              aria-orientation="vertical"
              aria-label="調整 SFTP 面板寬度"
              aria-valuemin={MIN_SFTP_WIDTH}
              aria-valuemax={MAX_SFTP_WIDTH}
              aria-valuenow={sftpWidth}
              tabIndex={0}
              onMouseDown={(e) => {
                e.preventDefault();
                setDraggingSplit(true);
              }}
              onKeyDown={(e) => {
                if (e.key === "ArrowLeft") {
                  e.preventDefault();
                  setSftpWidth((w) => Math.min(MAX_SFTP_WIDTH, w + 16));
                } else if (e.key === "ArrowRight") {
                  e.preventDefault();
                  setSftpWidth((w) => Math.max(MIN_SFTP_WIDTH, w - 16));
                }
              }}
              className="w-1.5 shrink-0 cursor-col-resize border-l border-[var(--border-subtle)] bg-[var(--bg-surface)] transition-colors hover:bg-[var(--accent)]/50 focus-visible:bg-[var(--accent)] focus-visible:outline-none"
            />

            <div
              style={{ width: sftpWidth }}
              className="flex h-full shrink-0 flex-col overflow-hidden bg-[var(--bg-surface)]"
            >
              <SftpPane
                hostId={effectiveHostId || undefined}
                terminalPanelId={
                  kind === "ssh" ? effectivePanelId || undefined : undefined
                }
                rdpPanelId={kind === "xrdp" ? panelId : undefined}
                surfaceId={surfaceId}
                mode="popout"
                width={sftpWidth}
                onNotice={handleNotice}
              />
            </div>
          </>
        )}
      </div>

      {kind === "ssh" && (
        <>
          <PopoutHostPicker
            open={pickerOpen}
            activeHostId={effectiveHostId}
            onSelectHost={(host) => {
              sshWorkspaceRef.current?.openHostTab(host, pickerTargetGroupId);
            }}
            onClose={() => {
              setPickerOpen(false);
              setPickerTargetGroupId(undefined);
            }}
          />
          <PopoutCloseConfirmModal
            open={closeConfirmOpen}
            tabCount={sshTabCount}
            submitting={closing}
            onCancel={() => setCloseConfirmOpen(false)}
            onReturnAll={() => {
              setCloseConfirmOpen(false);
              handleReturnToMain();
            }}
            onConfirmDisconnect={handleConfirmCloseAndDisconnect}
          />
        </>
      )}

      <AuthChallengeModal
        isPopout
        rdpPanelId={kind === "xrdp" ? panelId : undefined}
      />
      <SnippetEditorModal />
      <SnippetRunModal />
      {isDesktop() && (
        <EditSyncToast
          sidebarCollapsed={sftpCollapsed}
          isPopout
          rdpPanelId={kind === "xrdp" ? panelId : undefined}
        />
      )}
      {externalDragOver && (
        <div
          aria-hidden="true"
          className="pointer-events-none fixed inset-0 z-50 border-2 border-[var(--accent)] bg-[var(--accent)]/5"
        />
      )}

      {/* Popout Notice Toast */}
      {notice && (
        <div
          role="status"
          aria-live="polite"
          className={`fixed right-4 bottom-4 z-50 flex max-w-sm items-start gap-2 rounded-lg border px-3 py-2 text-xs shadow-xl ring-1 ring-[var(--border-highlight)] backdrop-blur-sm ${
            notice.kind === "error"
              ? "border-[var(--status-error)]/60 bg-[var(--bg-surface)]/95 text-[var(--status-error)]"
              : notice.kind === "success"
                ? "border-[var(--status-active)]/60 bg-[var(--bg-surface)]/95 text-[var(--text-primary)]"
                : "border-[var(--border-strong)] bg-[var(--bg-surface)]/95 text-[var(--text-primary)]"
          }`}
        >
          <div className="min-w-0 flex-1">
            <div className="font-medium">{notice.title}</div>
            {notice.detail && (
              <div className="mt-0.5 break-all text-[11px] text-[var(--text-muted)]">
                {notice.detail}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={() => setNotice(null)}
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
