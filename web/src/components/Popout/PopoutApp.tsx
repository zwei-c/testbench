import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Minimize2,
  Monitor,
  PanelRightClose,
  PanelRightOpen,
  RefreshCw,
  Search,
  Terminal as TerminalIcon,
  WifiOff,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import type { PopoutKind } from "../../api/types";
import { isDesktop } from "../../runtime/desktop";
import { useEditStore } from "../../stores/editStore";
import { useInventoryStore } from "../../stores/inventoryStore";
import { nextPanelSeq, useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import {
  formatKeyCombo,
  isEditableInputTarget,
  matchesKeyCombo,
} from "../../utils/keybindings";
import { AuthChallengeModal } from "../Modals/AuthChallengeModal";
import { EditSyncToast } from "../Sidebar/EditSyncToast";
import { SftpPane } from "../Sidebar/SftpPane";
import { SearchBar } from "../Workspace/SearchBar";
import { TerminalSizeMenu } from "../Workspace/TerminalSizeMenu";

interface PopoutParams {
  kind: PopoutKind;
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
  return {
    kind,
    panelId: qs.get("panelId") ?? "",
    hostId: qs.get("hostId") ?? "",
    hostName: qs.get("hostName") ?? "",
    hostAddress: qs.get("hostAddress") ?? "",
    sessionId: qs.get("sessionId") ?? "",
  };
}

export function PopoutApp() {
  const params = useMemo(() => parsePopoutParams(), []);
  const { kind, panelId, hostId, hostName, hostAddress, sessionId } = params;
  const surfaceId = `popout-${panelId}`;

  const fetchAll = useInventoryStore((s) => s.fetchAll);
  const keybindings = useSettingsStore((s) => s.keybindings);
  const termMeta = useTerminalStore((s) =>
    panelId ? s.panels[panelId] : undefined
  );
  const rdpInfo = useRdpStore((s) =>
    panelId ? s.embedPanels[panelId] : undefined
  );
  const rdpPanelOccluded = useRdpStore((s) =>
    panelId
      ? Object.keys(s.panelOcclusionReasons[panelId] ?? {}).length > 0
      : false
  );

  const termContainerRef = useRef<HTMLDivElement>(null);
  const rdpViewportRef = useRef<HTMLDivElement>(null);
  const rdpRafRef = useRef<number | null>(null);
  const noticeIdRef = useRef(0);

  const [sftpWidth, setSftpWidth] = useState(DEFAULT_SFTP_WIDTH);
  const [sftpCollapsed, setSftpCollapsed] = useState(false);
  const [draggingSplit, setDraggingSplit] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [closing, setClosing] = useState(false);
  const [notice, setNotice] = useState<NoticeState | null>(null);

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
    if (!panelId || closing) return;
    setClosing(true);
    void api.popout.close(panelId).catch((err) => {
      setClosing(false);
      handleNotice(
        "error",
        "無法收回主視窗",
        err instanceof Error ? err.message : String(err)
      );
    });
  }, [closing, handleNotice, panelId]);

  const toggleSearch = useCallback(() => {
    setSearchOpen((prev) => !prev);
  }, []);

  // Load inventory metadata, shared settings, and connect external-edit SSE events.
  useEffect(() => {
    void fetchAll();
    void useSettingsStore.getState().loadSettings();
    const onFocus = () => {
      void useSettingsStore.getState().loadSettings();
    };
    window.addEventListener("focus", onFocus);
    if (!isDesktop()) {
      return () => {
        window.removeEventListener("focus", onFocus);
      };
    }
    const stopEditEvents = useEditStore.getState().connectEvents();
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
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [fetchAll]);

  // Dynamic close/return-to-main and disconnected-session reconnect shortcuts inside popout.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (document.querySelector('[role="dialog"]')) return;
      const kb = useSettingsStore.getState().keybindings;

      if (matchesKeyCombo(e, kb.closePanel)) {
        e.preventDefault();
        handleReturnToMain();
        return;
      }

      if (
        !e.repeat &&
        kind === "ssh" &&
        termStatusRef.current &&
        !searchOpen &&
        matchesKeyCombo(e, kb.reconnectSession) &&
        !isEditableInputTarget(e.target, { allowXtermTextarea: true })
      ) {
        e.preventDefault();
        void terminalRegistry.startNewSession(
          panelId,
          hostId,
          hostName,
          hostAddress,
          true
        );
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [handleReturnToMain, hostAddress, hostId, hostName, kind, panelId, searchOpen]);

  // SSH terminal lifecycle inside popout window.
  useEffect(() => {
    if (kind !== "ssh" || !panelId || !hostId || !sessionId) return;
    const el = termContainerRef.current;
    if (!el) return;

    terminalRegistry.reattachExisting(
      panelId,
      hostId,
      hostName,
      hostAddress,
      sessionId
    );
    terminalRegistry.attachDom(panelId, el, toggleSearch);

    let debounceTimer: number | null = null;
    const scheduleFit = () => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      debounceTimer = window.setTimeout(() => {
        terminalRegistry.fitAndSync(panelId);
      }, 50);
    };

    const observer = new ResizeObserver(scheduleFit);
    observer.observe(el);
    window.addEventListener("resize", scheduleFit);

    return () => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      observer.disconnect();
      window.removeEventListener("resize", scheduleFit);
      terminalRegistry.detachForPopout(panelId);
      terminalRegistry.detachDom(panelId, el);
    };
  }, [hostAddress, hostId, hostName, kind, panelId, sessionId, toggleSearch]);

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
    if (!panelId) return;
    if (kind === "ssh") {
      requestAnimationFrame(() => terminalRegistry.fitAndSync(panelId));
    } else if (kind === "xrdp") {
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
      if (kind === "ssh" && panelId) {
        requestAnimationFrame(() => terminalRegistry.fitAndSync(panelId));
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
  }, [draggingSplit, kind, panelId, scheduleRdpBoundsSync]);

  const termStatus = termMeta?.status ?? "connecting";
  const termIsDetached = termStatus === "detached";
  const termIsDisconnected =
    termStatus === "disconnected" || termStatus === "error";
  const termStatusRef = useRef(false);
  termStatusRef.current = termIsDisconnected;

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
                {hostName || "SSH"}
              </span>
              {hostAddress && (
                <span className="font-mono-tech hidden truncate text-[11px] text-[var(--text-muted)] sm:inline">
                  {hostAddress}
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
              <TerminalSizeMenu panelId={panelId} variant="topbar" />
              <button
                type="button"
                onClick={toggleSearch}
                title="搜尋終端輸出 (Ctrl+Shift+F)"
                aria-label="搜尋終端輸出"
                className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                  searchOpen
                    ? "bg-[var(--accent)]/20 text-[var(--accent)]"
                    : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                }`}
              >
                <Search aria-hidden="true" className="h-3 w-3" />
                搜尋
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
          <button
            type="button"
            disabled={closing}
            onClick={handleReturnToMain}
            title="收回主視窗 (Ctrl+Shift+W)"
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
          >
            <Minimize2 aria-hidden="true" className="h-3 w-3" />
            收回主視窗
          </button>
        </div>
      </header>

      {/* Main Split Body */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* Left Workspace Pane */}
        {kind === "ssh" ? (
          <div className="relative flex min-w-0 flex-1 flex-col bg-[var(--bg-terminal)]">
            {(termIsDetached || termIsDisconnected) && (
              <div
                role="status"
                aria-live="polite"
                className={`z-10 flex items-center gap-2 border-b px-3 py-1.5 text-xs ${
                  termIsDetached
                    ? "border-[var(--status-warn)]/40 bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                    : "border-[var(--status-error)]/40 bg-[var(--status-error)]/15 text-[var(--text-primary)]"
                }`}
              >
                <WifiOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                <span className="min-w-0 flex-1 truncate">
                  {termMeta?.errorMessage ||
                    (termIsDetached
                      ? "連線暫時中斷，正在嘗試重連…"
                      : "SSH 連線已結束")}
                </span>
                {termIsDisconnected && (
                  <button
                    type="button"
                    onClick={() => {
                      void terminalRegistry.startNewSession(
                        panelId,
                        hostId,
                        hostName,
                        hostAddress,
                        true
                      );
                    }}
                    className="flex shrink-0 items-center gap-1 rounded bg-[var(--accent)] px-2 py-0.5 text-[11px] font-medium text-white hover:bg-[var(--accent-hover)]"
                  >
                    <RefreshCw aria-hidden="true" className="h-3 w-3" />
                    重新連線 ({formatKeyCombo(keybindings.reconnectSession)})
                  </button>
                )}
              </div>
            )}

            {searchOpen && (
              <SearchBar
                panelId={panelId}
                onClose={() => setSearchOpen(false)}
              />
            )}

            <div
              ref={termContainerRef}
              className="min-h-0 flex-1 overflow-hidden"
            />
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
                hostId={hostId}
                terminalPanelId={kind === "ssh" ? panelId : undefined}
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

      <AuthChallengeModal />
      {isDesktop() && <EditSyncToast sidebarCollapsed={sftpCollapsed} />}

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
