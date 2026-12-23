import { useCallback, useEffect, useRef, useState } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import RFB, {
  type RFBClipboardDetail,
  type RFBDesktopNameDetail,
  type RFBDisconnectDetail,
  type RFBSecurityFailureDetail,
} from "@novnc/novnc";
import { VncStreamChannel } from "../../utils/vncStream";
import {
  ChevronDown,
  Clipboard,
  Copy,
  Eye,
  KeyRound,
  Keyboard,
  Lock,
  Maximize2,
  Monitor,
  RefreshCw,
  ScreenShare,
  Send,
  Terminal,
  WifiOff,
  X,
} from "lucide-react";
import { ApiError, api } from "../../api/client";
import type { SSHHost, VNCAuthMode, VNCScaleMode } from "../../api/types";
import { readClipboardText } from "../../runtime/desktop";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useSftpStore } from "../../stores/sftpStore";
import { useVncStore } from "../../stores/vncStore";
import {
  computeReconnectDelayMs,
  isRetryableSessionError,
  shouldAutoReconnectAttempt,
} from "../../utils/autoReconnect";
import { formatKeyCombo } from "../../utils/keybindings";
import {
  registerReconnectTarget,
  unregisterReconnectTarget,
} from "../../utils/reconnectRegistry";

export interface VncPanelParams {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  onOpenTerminal?: (host: SSHHost) => void;
}

const XK_CONTROL_L = 0xffe3;
const XK_ALT_L = 0xffe9;
const XK_SUPER_L = 0xffeb;
const XK_BACKSPACE = 0xff08;
const XK_F1 = 0xffbe;

const SCALE_LABELS: Record<VNCScaleMode, string> = {
  fit: "適應視窗",
  actual: "原始 1:1",
  remote: "自動解析度",
};

export function VncPanel({
  api: panelApi,
  params,
}: IDockviewPanelProps<VncPanelParams>) {
  const host = useInventoryStore((s) =>
    s.hosts.find((h) => h.id === params.hostId)
  );
  const meta = useVncStore((s) => s.panels[params.panelId]);

  const initialScale: VNCScaleMode = host?.vnc_options?.scale_mode ?? "fit";
  const initialViewOnly = Boolean(host?.vnc_options?.view_only);
  const sharedSession = host?.vnc_options?.shared_session ?? true;

  const [scaleMode, setScaleMode] = useState<VNCScaleMode>(initialScale);
  const [viewOnly, setViewOnly] = useState<boolean>(initialViewOnly);
  const [keysMenuOpen, setKeysMenuOpen] = useState(false);
  const [clipboardOpen, setClipboardOpen] = useState(false);
  const [autoClipboard, setAutoClipboard] = useState(true);
  const [remoteClipboard, setRemoteClipboard] = useState("");
  const [localClipboardInput, setLocalClipboardInput] = useState("");
  const [clipboardStatus, setClipboardStatus] = useState<string | null>(null);

  const [promptUsername, setPromptUsername] = useState(
    host?.vnc_options?.vnc_username ?? ""
  );
  const [promptPassword, setPromptPassword] = useState("");
  const [authSubmitting, setAuthSubmitting] = useState(false);

  const canvasHostRef = useRef<HTMLDivElement>(null);
  const rfbRef = useRef<RFB | null>(null);
  const sessionIdRef = useRef<string | null>(null);
  const connectSeqRef = useRef(0);
  const mountedRef = useRef(true);
  const autoReconnectTimerRef = useRef<number | null>(null);
  const autoReconnectAttemptRef = useRef(0);
  const autoReconnectSuppressedRef = useRef(false);
  const securityFailedRef = useRef(false);
  const startConnectionRef = useRef<
    ((creds?: { vncPassword?: string; vncUsername?: string }, isAutoRetry?: boolean) => Promise<void>) | null
  >(null);
  const scaleModeRef = useRef<VNCScaleMode>(scaleMode);
  const viewOnlyRef = useRef<boolean>(viewOnly);
  const autoClipboardRef = useRef<boolean>(autoClipboard);
  const sharedSessionRef = useRef<boolean>(sharedSession);
  const keysMenuRef = useRef<HTMLDivElement>(null);
  const clipboardRef = useRef<HTMLDivElement>(null);

  scaleModeRef.current = scaleMode;
  viewOnlyRef.current = viewOnly;
  autoClipboardRef.current = autoClipboard;
  sharedSessionRef.current = sharedSession;

  const teardownRFB = useCallback((deleteBackendSession = true) => {
    const rfb = rfbRef.current;
    rfbRef.current = null;
    if (rfb) {
      try {
        rfb.disconnect();
      } catch {
        // Ignore teardown errors on already-closed RFB instance.
      }
    }
    const sid = sessionIdRef.current;
    sessionIdRef.current = null;
    if (deleteBackendSession && sid) {
      void api.vnc.deleteSession(sid).catch(() => {});
    }
    if (canvasHostRef.current) {
      canvasHostRef.current.innerHTML = "";
    }
  }, []);

  const applyDisplayOptions = useCallback((rfb: RFB, mode: VNCScaleMode, readOnly: boolean) => {
    rfb.background = "#0e1116";
    rfb.focusOnClick = true;
    rfb.viewOnly = readOnly;
    if (mode === "fit") {
      rfb.scaleViewport = true;
      rfb.resizeSession = false;
      rfb.clipViewport = false;
    } else if (mode === "remote") {
      rfb.scaleViewport = true;
      rfb.resizeSession = true;
      rfb.clipViewport = false;
    } else {
      rfb.scaleViewport = false;
      rfb.resizeSession = false;
      rfb.clipViewport = false;
    }
  }, []);

  const clearAutoReconnectTimer = useCallback(() => {
    if (autoReconnectTimerRef.current !== null) {
      window.clearTimeout(autoReconnectTimerRef.current);
      autoReconnectTimerRef.current = null;
    }
  }, []);

  const scheduleAutoReconnect = useCallback(
    (errorMessage?: string) => {
      if (!mountedRef.current || autoReconnectSuppressedRef.current) {
        useVncStore.getState().patchPanel(params.panelId, {
          autoReconnectActive: false,
          autoReconnectNextAt: null,
        });
        return;
      }

      const prefs = useSettingsStore.getState().autoReconnect;
      const nextAttempt = autoReconnectAttemptRef.current + 1;
      if (!shouldAutoReconnectAttempt(nextAttempt, prefs)) {
        useVncStore.getState().patchPanel(params.panelId, {
          autoReconnectActive: false,
          autoReconnectNextAt: null,
          error: errorMessage,
        });
        return;
      }

      const delayMs = computeReconnectDelayMs(nextAttempt, prefs);
      autoReconnectAttemptRef.current = nextAttempt;
      useVncStore.getState().patchPanel(params.panelId, {
        autoReconnectActive: true,
        autoReconnectAttempt: nextAttempt,
        autoReconnectNextAt: Date.now() + delayMs,
        error: errorMessage,
      });

      clearAutoReconnectTimer();
      const scheduledSeq = connectSeqRef.current;
      autoReconnectTimerRef.current = window.setTimeout(() => {
        autoReconnectTimerRef.current = null;
        if (
          !mountedRef.current ||
          scheduledSeq !== connectSeqRef.current ||
          autoReconnectSuppressedRef.current
        ) {
          return;
        }
        void startConnectionRef.current?.(undefined, true);
      }, delayMs);
    },
    [clearAutoReconnectTimer, params.panelId]
  );

  const startConnection = useCallback(
    async (
      creds?: { vncPassword?: string; vncUsername?: string },
      isAutoRetry = false
    ) => {
      clearAutoReconnectTimer();
      if (!isAutoRetry) {
        autoReconnectAttemptRef.current = 0;
        autoReconnectSuppressedRef.current = false;
      } else if (
        autoReconnectSuppressedRef.current ||
        !useSettingsStore.getState().autoReconnect.enabled
      ) {
        useVncStore.getState().patchPanel(params.panelId, {
          autoReconnectActive: false,
          autoReconnectNextAt: null,
        });
        return;
      }

      const seq = ++connectSeqRef.current;
      securityFailedRef.current = false;
      teardownRFB(true);

      useVncStore.getState().upsertPanel(params.panelId, {
        panelId: params.panelId,
        hostId: params.hostId,
        hostName: params.hostName,
        hostAddress: params.hostAddress,
        state: "connecting",
        error: undefined,
        autoReconnectActive: isAutoRetry,
        autoReconnectAttempt: isAutoRetry ? autoReconnectAttemptRef.current : 0,
        autoReconnectNextAt: null,
      });

      try {
        const info = await api.vnc.createSession({
          host_id: params.hostId,
          panel_id: params.panelId,
          vnc_password: creds?.vncPassword,
          vnc_username: creds?.vncUsername,
        });

        if (!mountedRef.current || seq !== connectSeqRef.current) {
          void api.vnc.deleteSession(info.session_id).catch(() => {});
          return;
        }

        const container = canvasHostRef.current;
        if (!container) {
          void api.vnc.deleteSession(info.session_id).catch(() => {});
          return;
        }

        sessionIdRef.current = info.session_id;
        useVncStore.getState().patchPanel(params.panelId, {
          sessionId: info.session_id,
          targetAddr: info.target_addr,
          rfbVersion: info.rfb_version,
          securityType: info.security_type,
          tunneled: info.tunneled,
          tunnelViaSSH: info.tunnel_via_ssh,
          jumpCount: info.jump_count,
          sftpAvailable: info.sftp_available,
          error: undefined,
          authMode: undefined,
        });

        container.innerHTML = "";
        const vncStream = new VncStreamChannel(info.session_id);
        try {
          await vncStream.ready;
        } catch (err) {
          vncStream.close();
          if (mountedRef.current && seq === connectSeqRef.current) {
            useVncStore.getState().patchPanel(params.panelId, {
              state: "error",
              error:
                err instanceof Error ? err.message : "VNC 串流握手失敗",
              autoReconnectActive: false,
              autoReconnectAttempt: 0,
              autoReconnectNextAt: null,
            });
          }
          void api.vnc.deleteSession(info.session_id).catch(() => {});
          return;
        }
        if (!mountedRef.current || seq !== connectSeqRef.current) {
          vncStream.close();
          void api.vnc.deleteSession(info.session_id).catch(() => {});
          return;
        }
        const rfb = new RFB(container, vncStream as unknown as WebSocket, {
          shared: sharedSessionRef.current,
        });
        applyDisplayOptions(rfb, scaleModeRef.current, viewOnlyRef.current);
        rfbRef.current = rfb;

        rfb.addEventListener("connect", () => {
          if (!mountedRef.current || seq !== connectSeqRef.current) return;
          clearAutoReconnectTimer();
          autoReconnectAttemptRef.current = 0;
          autoReconnectSuppressedRef.current = false;
          useVncStore.getState().patchPanel(params.panelId, {
            state: "active",
            error: undefined,
            autoReconnectActive: false,
            autoReconnectAttempt: 0,
            autoReconnectNextAt: null,
          });
          setPromptPassword("");
          if (info.sftp_available) {
            useSftpStore.getState().onTerminalConnected(params.hostId);
          }
          rfb.focus();
        });

        rfb.addEventListener("disconnect", (ev) => {
          if (!mountedRef.current || seq !== connectSeqRef.current) return;
          const detail = (ev as CustomEvent<RFBDisconnectDetail>).detail;
          if (rfbRef.current === rfb) {
            rfbRef.current = null;
          }
          const sid = sessionIdRef.current;
          sessionIdRef.current = null;
          if (sid) {
            void api.vnc.deleteSession(sid).catch(() => {});
          }
          const disconnectMsg = detail?.clean
            ? undefined
            : "VNC 連線異常中斷，請確認遠端 VNC 服務狀態後重連";
          useVncStore.getState().patchPanel(params.panelId, {
            sessionId: undefined,
            state: detail?.clean ? "disconnected" : "error",
            error: disconnectMsg,
          });
          if (!securityFailedRef.current && !autoReconnectSuppressedRef.current) {
            scheduleAutoReconnect(disconnectMsg);
          } else {
            useVncStore.getState().patchPanel(params.panelId, {
              autoReconnectActive: false,
              autoReconnectNextAt: null,
            });
          }
        });

        rfb.addEventListener("securityfailure", (ev) => {
          if (!mountedRef.current || seq !== connectSeqRef.current) return;
          securityFailedRef.current = true;
          clearAutoReconnectTimer();
          const detail = (ev as CustomEvent<RFBSecurityFailureDetail>).detail;
          useVncStore.getState().patchPanel(params.panelId, {
            state: "error",
            error: detail?.reason || `VNC 安全驗證失敗 (${detail?.status ?? "unknown"})`,
            autoReconnectActive: false,
            autoReconnectNextAt: null,
          });
        });

        rfb.addEventListener("desktopname", (ev) => {
          if (!mountedRef.current || seq !== connectSeqRef.current) return;
          const detail = (ev as CustomEvent<RFBDesktopNameDetail>).detail;
          if (detail?.name) {
            useVncStore.getState().patchPanel(params.panelId, {
              desktopName: detail.name,
            });
          }
        });

        rfb.addEventListener("clipboard", (ev) => {
          if (!mountedRef.current || seq !== connectSeqRef.current) return;
          const detail = (ev as CustomEvent<RFBClipboardDetail>).detail;
          const text = detail?.text ?? "";
          setRemoteClipboard(text);
          if (autoClipboardRef.current && text && navigator.clipboard?.writeText) {
            void navigator.clipboard.writeText(text).catch(() => {});
          }
        });
      } catch (err) {
        if (!mountedRef.current || seq !== connectSeqRef.current) return;
        if (
          err instanceof ApiError &&
          (err.code === "vnc_auth_required" || err.code === "vnc_auth_failed")
        ) {
          const authMode: VNCAuthMode =
            err.authMode === "username_password"
              ? "username_password"
              : "vnc_password";
          useVncStore.getState().patchPanel(params.panelId, {
            state: "auth_required",
            authMode,
            error: err.message,
            autoReconnectActive: false,
            autoReconnectNextAt: null,
          });
          return;
        }
        const msg = err instanceof Error ? err.message : "無法建立 VNC 連線";
        useVncStore.getState().patchPanel(params.panelId, {
          state: "error",
          error: msg,
        });
        if (isRetryableSessionError(err) && !autoReconnectSuppressedRef.current) {
          scheduleAutoReconnect(msg);
        } else {
          useVncStore.getState().patchPanel(params.panelId, {
            autoReconnectActive: false,
            autoReconnectNextAt: null,
          });
        }
      }
    },
    [
      applyDisplayOptions,
      clearAutoReconnectTimer,
      params.hostAddress,
      params.hostId,
      params.hostName,
      params.panelId,
      scheduleAutoReconnect,
      teardownRFB,
    ]
  );

  startConnectionRef.current = startConnection;

  const handleCancelAutoReconnect = useCallback(() => {
    connectSeqRef.current += 1;
    clearAutoReconnectTimer();
    autoReconnectSuppressedRef.current = true;
    autoReconnectAttemptRef.current = 0;
    teardownRFB(true);
    useVncStore.getState().patchPanel(params.panelId, {
      state: "disconnected",
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
    });
  }, [clearAutoReconnectTimer, params.panelId, teardownRFB]);

  // Sync display options whenever toolbar toggles change.
  useEffect(() => {
    if (rfbRef.current) {
      applyDisplayOptions(rfbRef.current, scaleMode, viewOnly);
    }
  }, [applyDisplayOptions, scaleMode, viewOnly]);

  // Initial connection & cleanup on panel unmount.
  useEffect(() => {
    mountedRef.current = true;
    void startConnection();

    const activeSub = panelApi.onDidActiveChange((ev) => {
      if (ev.isActive && rfbRef.current) {
        rfbRef.current.focus();
      }
    });

    return () => {
      mountedRef.current = false;
      connectSeqRef.current++;
      clearAutoReconnectTimer();
      activeSub.dispose();
      teardownRFB(true);
    };
  }, [clearAutoReconnectTimer, panelApi, startConnection, teardownRFB]);

  // Close popovers on outside click or Escape.
  useEffect(() => {
    if (!keysMenuOpen && !clipboardOpen) return;
    function onDown(e: MouseEvent) {
      const target = e.target as Node;
      if (keysMenuOpen && keysMenuRef.current && !keysMenuRef.current.contains(target)) {
        setKeysMenuOpen(false);
      }
      if (clipboardOpen && clipboardRef.current && !clipboardRef.current.contains(target)) {
        setClipboardOpen(false);
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setKeysMenuOpen(false);
        setClipboardOpen(false);
      }
    }
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [keysMenuOpen, clipboardOpen]);

  function sendCombo(keysyms: number[]) {
    const rfb = rfbRef.current;
    if (!rfb || viewOnly) return;
    for (const sym of keysyms) {
      rfb.sendKey(sym, null, true);
    }
    for (let i = keysyms.length - 1; i >= 0; i--) {
      rfb.sendKey(keysyms[i], null, false);
    }
    setKeysMenuOpen(false);
    rfb.focus();
  }

  function handleSendCtrlAltDel() {
    const rfb = rfbRef.current;
    if (!rfb || viewOnly) return;
    rfb.sendCtrlAltDel();
    setKeysMenuOpen(false);
    rfb.focus();
  }

  function handleSendClipboardText(text: string) {
    const rfb = rfbRef.current;
    if (!rfb || !text) return;
    rfb.clipboardPasteFrom(text);
    setClipboardStatus("已傳送至遠端剪貼簿");
    window.setTimeout(() => setClipboardStatus(null), 2000);
  }

  async function handleReadLocalAndSend() {
    try {
      const text = await readClipboardText();
      if (!text) {
        setClipboardStatus("本機剪貼簿為空");
        return;
      }
      setLocalClipboardInput(text);
      handleSendClipboardText(text);
    } catch {
      setClipboardStatus("無法讀取本機剪貼簿，請手動貼於下方輸入框");
    }
  }

  async function handleAuthSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (authSubmitting) return;
    setAuthSubmitting(true);
    try {
      await startConnection({
        vncPassword: promptPassword,
        vncUsername:
          meta?.authMode === "username_password" ? promptUsername.trim() : undefined,
      });
    } finally {
      setAuthSubmitting(false);
    }
  }

  function cycleScaleMode() {
    const order: VNCScaleMode[] = ["fit", "actual", "remote"];
    const next = order[(order.indexOf(scaleMode) + 1) % order.length];
    setScaleMode(next);
  }

  const state = meta?.state ?? "connecting";
  const isAutoReconnecting = Boolean(meta?.autoReconnectActive);
  const isDialingReconnect = isAutoReconnecting && !meta?.autoReconnectNextAt;
  const isActive = state === "active";
  const isConnecting = state === "connecting" && !isAutoReconnecting;
  const isAuthRequired = state === "auth_required";
  const isEnded = !isAutoReconnecting && (state === "disconnected" || state === "error");
  const canOpenSsh = Boolean(host && host.username && host.credential_id && params.onOpenTerminal);
  const reconnectCombo = useSettingsStore((s) => s.keybindings.reconnectSession);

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

  useEffect(() => {
    registerReconnectTarget(params.panelId, {
      isDisconnected: isEnded || isAutoReconnecting,
      isInputBlocked: isAuthRequired || keysMenuOpen || clipboardOpen,
      reconnect: () => void startConnection(),
    });
    return () => unregisterReconnectTarget(params.panelId);
  }, [
    clipboardOpen,
    isAuthRequired,
    isAutoReconnecting,
    isEnded,
    keysMenuOpen,
    params.panelId,
    startConnection,
  ]);

  return (
    <div className="flex h-full w-full flex-col bg-[var(--bg-terminal)]">
      {/* Slim 30px Control Toolbar */}
      <div className="relative z-20 flex h-[30px] shrink-0 items-center justify-between gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 text-xs">
        <div className="flex min-w-0 items-center gap-2">
          <ScreenShare
            aria-hidden="true"
            className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-vnc)]"
          />
          <span className="truncate font-medium text-[var(--text-primary)]">
            {params.hostName}
          </span>
          <span className="font-mono-tech hidden truncate text-[11px] text-[var(--text-muted)] md:inline">
            {meta?.desktopName || meta?.targetAddr || params.hostAddress}
          </span>
          {meta?.tunnelViaSSH ? (
            <span
              className="shrink-0 rounded border border-[var(--protocol-vnc)]/35 bg-[var(--protocol-vnc)]/10 px-1.5 py-0 text-[11px] text-[var(--protocol-vnc)]"
              title={
                meta.jumpCount
                  ? `經 ${meta.jumpCount} 層跳板 + 目標主機 SSH 隧道加密連線`
                  : "經目標主機 SSH 隧道加密連線"
              }
            >
              SSH 隧道{meta.jumpCount ? ` (+${meta.jumpCount})` : ""}
            </span>
          ) : meta?.tunneled ? (
            <span className="shrink-0 rounded border border-[var(--accent)]/35 bg-[var(--accent)]/10 px-1.5 py-0 text-[11px] text-[var(--accent)]">
              SSH 跳板 ({meta.jumpCount})
            </span>
          ) : null}
          <span
            className={`shrink-0 rounded px-1.5 py-0 text-[11px] ${
              isActive
                ? "bg-[var(--status-active)]/15 text-[var(--status-active)]"
                : isConnecting || isAuthRequired || isAutoReconnecting
                  ? "bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                  : "bg-[var(--status-error)]/15 text-[var(--status-error)]"
            }`}
          >
            {isActive
              ? "已連線"
              : isAutoReconnecting
                ? `自動重連中 (#${meta?.autoReconnectAttempt ?? 1})`
                : isConnecting
                  ? "連線中…"
                  : isAuthRequired
                    ? "需驗證"
                    : state === "disconnected"
                      ? "已中斷"
                      : "錯誤"}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {/* Scale Mode Cycle */}
          <button
            type="button"
            onClick={cycleScaleMode}
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            title="切換畫面縮放模式（適應視窗 / 原始 1:1 / 自動調整遠端解析度）"
          >
            <Maximize2 aria-hidden="true" className="h-3 w-3" />
            <span>{SCALE_LABELS[scaleMode]}</span>
          </button>

          {/* View-only Toggle */}
          <button
            type="button"
            onClick={() => setViewOnly((v) => !v)}
            aria-pressed={viewOnly}
            className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] ${
              viewOnly
                ? "bg-[var(--status-warn)]/20 text-[var(--status-warn)]"
                : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            }`}
            title={viewOnly ? "目前為唯讀模式（點擊恢復操作）" : "切換唯讀模式（防止誤觸）"}
          >
            {viewOnly ? (
              <Eye aria-hidden="true" className="h-3 w-3" />
            ) : (
              <Lock aria-hidden="true" className="h-3 w-3" />
            )}
            <span className="hidden sm:inline">{viewOnly ? "唯讀中" : "唯讀"}</span>
          </button>

          {/* Special Keys Dropdown */}
          <div ref={keysMenuRef} className="relative">
            <button
              type="button"
              disabled={!isActive || viewOnly}
              onClick={() => {
                setClipboardOpen(false);
                setKeysMenuOpen((v) => !v);
              }}
              className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
              title="傳送特殊組合鍵至遠端桌面"
            >
              <Keyboard aria-hidden="true" className="h-3 w-3" />
              <span className="hidden sm:inline">按鍵</span>
              <ChevronDown aria-hidden="true" className="h-2.5 w-2.5" />
            </button>
            {keysMenuOpen && (
              <div className="absolute top-full right-0 z-30 mt-1 w-48 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-1 shadow-xl">
                <button
                  type="button"
                  onClick={handleSendCtrlAltDel}
                  className="flex w-full items-center justify-between px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                >
                  <span>Ctrl + Alt + Del</span>
                </button>
                <button
                  type="button"
                  onClick={() => sendCombo([XK_SUPER_L])}
                  className="flex w-full items-center justify-between px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                >
                  <span>Super / Win 鍵</span>
                </button>
                <button
                  type="button"
                  onClick={() => sendCombo([XK_CONTROL_L, XK_ALT_L, XK_BACKSPACE])}
                  className="flex w-full items-center justify-between px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                >
                  <span>Ctrl + Alt + Backspace</span>
                </button>
                <div className="my-1 border-t border-[var(--border-subtle)]" />
                <div className="grid grid-cols-4 gap-1 px-2 py-1">
                  {[1, 2, 3, 4, 5, 6, 7].map((n) => (
                    <button
                      key={n}
                      type="button"
                      onClick={() => sendCombo([XK_CONTROL_L, XK_ALT_L, XK_F1 + (n - 1)])}
                      className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] py-1 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      title={`傳送 Ctrl+Alt+F${n}`}
                    >
                      F{n}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>

          {/* Clipboard Popover */}
          <div ref={clipboardRef} className="relative">
            <button
              type="button"
              disabled={!isActive}
              onClick={() => {
                setKeysMenuOpen(false);
                setClipboardOpen((v) => !v);
              }}
              className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-[var(--bg-hover)] disabled:opacity-40 ${
                clipboardOpen
                  ? "bg-[var(--bg-hover)] text-[var(--accent)]"
                  : "text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
              }`}
              title="VNC 文字剪貼簿同步"
            >
              <Clipboard aria-hidden="true" className="h-3 w-3" />
              <span className="hidden sm:inline">剪貼簿</span>
            </button>
            {clipboardOpen && (
              <div className="absolute top-full right-0 z-30 mt-1 w-80 space-y-2.5 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-3 text-xs shadow-xl">
                <div className="flex items-center justify-between">
                  <span className="font-medium text-[var(--text-primary)]">
                    VNC 剪貼簿同步
                  </span>
                  <button
                    type="button"
                    onClick={() => setClipboardOpen(false)}
                    aria-label="關閉剪貼簿面板"
                    className="rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  >
                    <X aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                </div>

                <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-[var(--text-secondary)]">
                  <input
                    type="checkbox"
                    checked={autoClipboard}
                    onChange={(e) => setAutoClipboard(e.target.checked)}
                    className="accent-[var(--accent)]"
                  />
                  遠端複製時自動寫入本機剪貼簿
                </label>

                <div className="space-y-1">
                  <div className="flex items-center justify-between text-[11px] text-[var(--text-muted)]">
                    <span>送出文字至遠端</span>
                    <button
                      type="button"
                      onClick={() => void handleReadLocalAndSend()}
                      className="text-[var(--accent)] hover:underline"
                    >
                      讀取本機剪貼簿並送出
                    </button>
                  </div>
                  <textarea
                    rows={3}
                    value={localClipboardInput}
                    onChange={(e) => setLocalClipboardInput(e.target.value)}
                    placeholder="貼上要傳送到 Linux 桌面的文字…"
                    className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                  />
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] text-[var(--status-active)]">
                      {clipboardStatus ?? ""}
                    </span>
                    <button
                      type="button"
                      disabled={!localClipboardInput}
                      onClick={() => handleSendClipboardText(localClipboardInput)}
                      className="flex items-center gap-1 rounded bg-[var(--accent)] px-2.5 py-1 text-[11px] font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-40"
                    >
                      <Send aria-hidden="true" className="h-3 w-3" />
                      送出至遠端
                    </button>
                  </div>
                </div>

                {remoteClipboard && (
                  <div className="space-y-1 border-t border-[var(--border-subtle)] pt-2">
                    <div className="flex items-center justify-between text-[11px] text-[var(--text-muted)]">
                      <span>最近收到的遠端文字</span>
                      <button
                        type="button"
                        onClick={() => {
                          void navigator.clipboard.writeText(remoteClipboard).then(() => {
                            setClipboardStatus("已複製到本機剪貼簿");
                            window.setTimeout(() => setClipboardStatus(null), 2000);
                          });
                        }}
                        className="flex items-center gap-1 text-[var(--accent)] hover:underline"
                      >
                        <Copy aria-hidden="true" className="h-3 w-3" />
                        複製
                      </button>
                    </div>
                    <pre className="font-mono-tech max-h-20 overflow-auto rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-1.5 text-[11px] whitespace-pre-wrap text-[var(--text-secondary)]">
                      {remoteClipboard}
                    </pre>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Open SSH Terminal Shortcut */}
          {canOpenSsh && host && (
            <button
              type="button"
              onClick={() => params.onOpenTerminal?.(host)}
              className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              title="另開此 Linux 主機的 SSH 終端分頁"
            >
              <Terminal aria-hidden="true" className="h-3 w-3 text-[var(--protocol-ssh)]" />
              <span className="hidden md:inline">SSH</span>
            </button>
          )}

          {/* Reconnect */}
          <button
            type="button"
            onClick={() => void startConnection()}
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            title="重新連線 VNC"
          >
            <RefreshCw aria-hidden="true" className="h-3 w-3" />
            <span>重連</span>
          </button>
        </div>
      </div>

      {/* Main Canvas + Overlay Container */}
      <div className="relative flex flex-1 overflow-hidden bg-[var(--bg-terminal)]">
        <div
          ref={canvasHostRef}
          className={`vnc-canvas-root h-full w-full ${
            scaleMode === "actual" ? "overflow-auto" : "overflow-hidden"
          }`}
        />

        {isConnecting && (
          <div
            role="status"
            aria-live="polite"
            className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-2 bg-[var(--bg-terminal)]/85 text-xs text-[var(--text-muted)]"
          >
            <div className="h-5 w-5 animate-spin motion-reduce:animate-none rounded-full border-2 border-[var(--protocol-vnc)] border-t-transparent" />
            <span>正在建立 Linux VNC 連線…</span>
          </div>
        )}

        {isAuthRequired && (
          <div className="absolute inset-0 z-10 flex items-center justify-center bg-[var(--bg-terminal)]/90 p-4">
            <form
              onSubmit={(e) => void handleAuthSubmit(e)}
              className="w-full max-w-sm space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 shadow-xl ring-1 ring-[var(--border-highlight)]"
            >
              <div className="flex items-center gap-2">
                <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[var(--protocol-vnc)]/15 text-[var(--protocol-vnc)]">
                  <KeyRound aria-hidden="true" className="h-4 w-4" />
                </div>
                <div>
                  <h2 className="text-sm font-semibold text-[var(--text-primary)]">
                    VNC 連線驗證
                  </h2>
                  <p className="text-[11px] text-[var(--text-muted)]">
                    {params.hostName} ({params.hostAddress})
                  </p>
                </div>
              </div>

              {meta?.error && (
                <div className="rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-2.5 py-1.5 text-xs text-[var(--status-warn)]">
                  {meta.error}
                </div>
              )}

              {meta?.authMode === "username_password" && (
                <div className="space-y-1">
                  <label className="block text-xs text-[var(--text-secondary)]">
                    VNC 使用者帳號
                  </label>
                  <input
                    type="text"
                    required
                    value={promptUsername}
                    onChange={(e) => setPromptUsername(e.target.value)}
                    placeholder="輸入 VNC 帳號"
                    className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                  />
                </div>
              )}

              <div className="space-y-1">
                <label className="block text-xs text-[var(--text-secondary)]">
                  VNC 密碼
                </label>
                <input
                  type="password"
                  autoFocus
                  required
                  value={promptPassword}
                  onChange={(e) => setPromptPassword(e.target.value)}
                  placeholder="輸入 VNC 密碼（僅用於本次連線，不寫入硬碟）"
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                />
              </div>

              <div className="flex justify-end gap-2 pt-1">
                <button
                  type="submit"
                  disabled={authSubmitting || !promptPassword}
                  className="flex items-center gap-1.5 rounded bg-[var(--protocol-vnc-strong)] px-3.5 py-1.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
                >
                  <Monitor aria-hidden="true" className="h-3.5 w-3.5" />
                  {authSubmitting ? "驗證中…" : "驗證並連線"}
                </button>
              </div>
            </form>
          </div>
        )}

        {(isEnded || isAutoReconnecting) && (
          <div className="absolute inset-0 z-10 flex items-center justify-center bg-[var(--bg-terminal)]/90 p-4">
            <div className="max-w-md space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 text-center shadow-xl ring-1 ring-[var(--border-highlight)]">
              <div
                className={`mx-auto flex h-9 w-9 items-center justify-center rounded-full ${
                  isAutoReconnecting
                    ? "bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                    : "bg-[var(--status-error)]/15 text-[var(--status-error)]"
                }`}
              >
                {isDialingReconnect ? (
                  <RefreshCw aria-hidden="true" className="h-4 w-4 animate-spin" />
                ) : (
                  <WifiOff aria-hidden="true" className="h-4 w-4" />
                )}
              </div>
              <div className="text-sm font-medium text-[var(--text-primary)]">
                {isAutoReconnecting
                  ? isDialingReconnect
                    ? `正在進行第 ${meta?.autoReconnectAttempt ?? 1} 次自動重連…`
                    : `將於 ${remainingSec} 秒後進行第 ${meta?.autoReconnectAttempt ?? 1} 次自動重連`
                  : state === "disconnected"
                    ? "VNC 連線已中斷"
                    : "無法建立 VNC 連線"}
              </div>
              {meta?.error && (
                <div className="font-mono-tech break-all text-xs text-[var(--text-muted)]">
                  {meta.error}
                </div>
              )}
              <div className="flex flex-wrap justify-center gap-2 pt-1">
                <button
                  type="button"
                  disabled={isDialingReconnect}
                  onClick={() => void startConnection()}
                  className="flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                >
                  <RefreshCw aria-hidden="true" className="h-3.5 w-3.5" />
                  {isAutoReconnecting
                    ? `立即重連 (${formatKeyCombo(reconnectCombo)})`
                    : `重新連線 (${formatKeyCombo(reconnectCombo)})`}
                </button>
                {isAutoReconnecting && (
                  <button
                    type="button"
                    onClick={handleCancelAutoReconnect}
                    className="flex items-center gap-1 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  >
                    停止自動重連
                  </button>
                )}
                {canOpenSsh && host && (
                  <button
                    type="button"
                    onClick={() => params.onOpenTerminal?.(host)}
                    className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  >
                    <Terminal aria-hidden="true" className="h-3.5 w-3.5" />
                    開啟 SSH 終端排查
                  </button>
                )}
              </div>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
