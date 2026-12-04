import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { SearchAddon } from "@xterm/addon-search";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { api } from "../api/client";
import {
  hasDesktopBindings,
  isDesktop,
  readClipboardText,
  wsUrl,
} from "../runtime/desktop";
import { useSettingsStore } from "../stores/settingsStore";
import { useSftpStore } from "../stores/sftpStore";
import { useTerminalStore } from "../stores/terminalStore";
import { matchesKeyCombo } from "../utils/keybindings";

async function readClipboardTextSafely(): Promise<string> {
  try {
    return await navigator.clipboard.readText();
  } catch (err) {
    if (isDesktop() && hasDesktopBindings()) {
      return await readClipboardText();
    }
    throw err;
  }
}

interface ServerControlMsg {
  type: "status" | "error" | "pong";
  state?: "active" | "disconnected" | "error";
  banner?: string;
  message?: string;
}

interface TerminalInstance {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string | null;

  root: HTMLDivElement;
  term: Terminal;
  fitAddon: FitAddon;
  searchAddon: SearchAddon;
  webglAddon: WebglAddon | null;
  webglInitialized: boolean;

  ws: WebSocket | null;
  pingTimer: number | null;
  retryTimer: number | null;
  retryAttempt: number;
  retryStartedAt: number;
  intentionalClose: boolean;
  serverTerminated: boolean;
  expectReplayReset: boolean;
  isInitialReattach: boolean;
  lastCols: number;
  lastRows: number;
  onToggleSearch?: () => void;
}

const MAX_REATTACH_MS = 60_000;
const DEFAULT_TERM_FONT_SIZE = 14;
const MIN_TERM_FONT_SIZE = 10;
const MAX_TERM_FONT_SIZE = 28;
const FONT_SIZE_KEY = "testbench.termFontSize";
const encoder = new TextEncoder();

function loadFontSize(): number {
  try {
    const raw = localStorage.getItem(FONT_SIZE_KEY);
    if (!raw) return DEFAULT_TERM_FONT_SIZE;
    const n = Number(raw);
    if (Number.isFinite(n) && n >= MIN_TERM_FONT_SIZE && n <= MAX_TERM_FONT_SIZE) {
      return Math.round(n);
    }
  } catch {
    // Ignore localStorage errors.
  }
  return DEFAULT_TERM_FONT_SIZE;
}

class TerminalRegistry {
  private instances = new Map<string, TerminalInstance>();
  private fontSize = loadFontSize();

  private setFontSize(nextSize: number) {
    const clamped = Math.max(
      MIN_TERM_FONT_SIZE,
      Math.min(MAX_TERM_FONT_SIZE, Math.round(nextSize))
    );
    this.fontSize = clamped;
    try {
      localStorage.setItem(FONT_SIZE_KEY, String(clamped));
    } catch {
      // Ignore localStorage errors.
    }
    for (const [id, inst] of this.instances) {
      inst.term.options.fontSize = clamped;
      this.fitAndSync(id);
    }
  }

  private createInstance(
    panelId: string,
    hostId: string,
    hostName: string,
    hostAddress: string
  ): TerminalInstance {
    const existing = this.instances.get(panelId);
    if (existing) {
      return existing;
    }

    const root = document.createElement("div");
    root.className = "xterm-mount-root";

    const term = new Terminal({
      cursorBlink: true,
      fontFamily:
        "'JetBrains Mono', 'Fira Code', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
      fontSize: this.fontSize,
      lineHeight: 1.3,
      scrollback: 10000,
      allowProposedApi: true,
      theme: {
        background: "#0e1116",
        foreground: "#e4e8f0",
        cursor: "#3b9eff",
        cursorAccent: "#0e1116",
        selectionBackground: "rgba(59, 158, 255, 0.28)",
        black: "#181c23",
        red: "#e75a5a",
        green: "#2ecc71",
        yellow: "#f5a623",
        blue: "#3b9eff",
        magenta: "#c678dd",
        cyan: "#56b6c2",
        white: "#d0d7e3",
        brightBlack: "#5c677d",
        brightRed: "#ff7b7b",
        brightGreen: "#58e08e",
        brightYellow: "#ffc257",
        brightBlue: "#6ab8ff",
        brightMagenta: "#d898eb",
        brightCyan: "#73d0dc",
        brightWhite: "#ffffff",
      },
    });

    const fitAddon = new FitAddon();
    const searchAddon = new SearchAddon();
    const webLinksAddon = new WebLinksAddon();

    term.loadAddon(fitAddon);
    term.loadAddon(searchAddon);
    term.loadAddon(webLinksAddon);
    term.open(root);

    const inst: TerminalInstance = {
      panelId,
      hostId,
      hostName,
      hostAddress,
      sessionId: null,
      root,
      term,
      fitAddon,
      searchAddon,
      webglAddon: null,
      webglInitialized: false,
      ws: null,
      pingTimer: null,
      retryTimer: null,
      retryAttempt: 0,
      retryStartedAt: 0,
      intentionalClose: false,
      serverTerminated: false,
      expectReplayReset: false,
      isInitialReattach: false,
      lastCols: 0,
      lastRows: 0,
    };

    term.onData((data) => {
      if (inst.ws && inst.ws.readyState === WebSocket.OPEN) {
        inst.ws.send(encoder.encode(data));
      }
    });

    term.attachCustomKeyEventHandler((ev: KeyboardEvent) => {
      if (ev.type !== "keydown") return true;

      const kb = useSettingsStore.getState().keybindings;

      // Copy selection
      if (matchesKeyCombo(ev, kb.terminalCopy)) {
        ev.preventDefault();
        ev.stopPropagation();
        const sel = term.getSelection();
        if (sel) {
          void navigator.clipboard.writeText(sel).catch(() => {});
        }
        return false;
      }

      // Paste clipboard
      if (matchesKeyCombo(ev, kb.terminalPaste)) {
        ev.preventDefault();
        ev.stopPropagation();
        void readClipboardTextSafely()
          .then((txt) => {
            if (txt) {
              term.paste(txt);
            }
          })
          .catch(() => {});
        return false;
      }

      // Open/toggle terminal search bar
      if (matchesKeyCombo(ev, kb.terminalSearch)) {
        ev.preventDefault();
        ev.stopPropagation();
        inst.onToggleSearch?.();
        return false;
      }

      // Zoom terminal font size
      if (matchesKeyCombo(ev, kb.terminalZoomIn)) {
        ev.preventDefault();
        ev.stopPropagation();
        this.setFontSize(this.fontSize + 1);
        return false;
      }
      if (matchesKeyCombo(ev, kb.terminalZoomOut)) {
        ev.preventDefault();
        ev.stopPropagation();
        this.setFontSize(this.fontSize - 1);
        return false;
      }
      if (matchesKeyCombo(ev, kb.terminalZoomReset)) {
        ev.preventDefault();
        ev.stopPropagation();
        this.setFontSize(DEFAULT_TERM_FONT_SIZE);
        return false;
      }

      // Reconnect disconnected terminal session without needing to click outside xterm.
      const panelStatus = useTerminalStore.getState().panels[panelId]?.status;
      if (
        (panelStatus === "disconnected" || panelStatus === "error") &&
        matchesKeyCombo(ev, kb.reconnectSession)
      ) {
        ev.preventDefault();
        return false;
      }

      // Let app-level global shortcuts bubble out to App.tsx without sending escape codes to PTY.
      const ctrlOrMeta = ev.ctrlKey || ev.metaKey;
      const key = ev.key.toLowerCase();
      const quickHasShiftOrAlt = ev.shiftKey || ev.altKey;
      if (
        matchesKeyCombo(ev, kb.closePanel) ||
        matchesKeyCombo(ev, kb.toggleSidebar) ||
        matchesKeyCombo(ev, kb.toggleSidebarMode) ||
        matchesKeyCombo(ev, kb.nextPanel) ||
        matchesKeyCombo(ev, kb.prevPanel) ||
        (quickHasShiftOrAlt && matchesKeyCombo(ev, kb.quickSwitcher)) ||
        (ctrlOrMeta && ev.shiftKey && (key === "k" || key === "p"))
      ) {
        return false;
      }

      // Plain Ctrl+C passes through so remote receives SIGINT.
      return true;
    });

    root.addEventListener("contextmenu", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const sel = term.getSelection();
      if (sel) {
        void navigator.clipboard.writeText(sel).catch(() => {});
        term.clearSelection();
      } else {
        void readClipboardTextSafely()
          .then((txt) => {
            if (txt) {
              term.paste(txt);
            }
          })
          .catch(() => {});
      }
    });

    this.instances.set(panelId, inst);
    useTerminalStore.getState().upsertPanel({
      panelId,
      hostId,
      hostName,
      hostAddress,
      sessionId: null,
      status: "connecting",
      banner: "",
      errorMessage: "",
    });

    return inst;
  }

  sendInput(panelId: string, text: string) {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.ws || inst.ws.readyState !== WebSocket.OPEN) return;
    inst.ws.send(encoder.encode(text));
  }

  sendCommand(panelId: string, command: string): boolean {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.ws || inst.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    inst.ws.send(encoder.encode(command));
    inst.term.focus();
    return true;
  }

  async startNewSession(
    panelId: string,
    hostId: string,
    hostName: string,
    hostAddress: string,
    isReconnect = false
  ) {
    const inst = this.createInstance(panelId, hostId, hostName, hostAddress);
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.expectReplayReset = false;
    inst.isInitialReattach = false;
    inst.retryAttempt = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      status: "connecting",
      errorMessage: "",
    });

    if (isReconnect) {
      inst.term.writeln("\r\n\x1b[90m--- 正在重新連線 ---\x1b[0m");
    }

    const cols = inst.term.cols > 0 ? inst.term.cols : 120;
    const rows = inst.term.rows > 0 ? inst.term.rows : 40;

    try {
      const res = await api.createSession(hostId, cols, rows);
      if (inst.intentionalClose || !this.instances.has(panelId)) {
        void api.deleteSession(res.session_id).catch(() => {});
        return;
      }
      inst.sessionId = res.session_id;
      useTerminalStore.getState().updatePanel(panelId, {
        sessionId: res.session_id,
        banner: res.remote_banner,
      });
      this.openWebSocket(inst, res.session_id, false);
    } catch (err) {
      if (inst.intentionalClose || !this.instances.has(panelId)) {
        return;
      }
      const msg = err instanceof Error ? err.message : "建立連線失敗";
      inst.serverTerminated = true;
      useTerminalStore.getState().updatePanel(panelId, {
        status: "error",
        errorMessage: msg,
      });
    }
  }

  reattachExisting(
    panelId: string,
    hostId: string,
    hostName: string,
    hostAddress: string,
    sessionId: string
  ) {
    const inst = this.createInstance(panelId, hostId, hostName, hostAddress);
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.sessionId = sessionId;
    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.expectReplayReset = true;
    inst.isInitialReattach = true;
    inst.retryAttempt = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      sessionId,
      status: "connecting",
      errorMessage: "",
    });
    this.openWebSocket(inst, sessionId, true);
  }

  detachForPopout(panelId: string): {
    sessionId: string;
    hostId: string;
    hostName: string;
    hostAddress: string;
  } | null {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.sessionId) {
      return null;
    }

    inst.intentionalClose = true;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    return {
      sessionId: inst.sessionId,
      hostId: inst.hostId,
      hostName: inst.hostName,
      hostAddress: inst.hostAddress,
    };
  }

  reattachFromPopout(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.sessionId) {
      return;
    }

    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.isInitialReattach = false;
    inst.expectReplayReset = true;
    inst.retryAttempt = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      status: "connecting",
      errorMessage: "",
    });

    this.openWebSocket(inst, inst.sessionId, true);
    this.fitAndSync(panelId, true);
  }

  private openWebSocket(
    inst: TerminalInstance,
    sessionId: string,
    isReattach: boolean
  ) {
    const ws = new WebSocket(wsUrl(`/ws/sessions/${encodeURIComponent(sessionId)}`));
    ws.binaryType = "arraybuffer";
    inst.ws = ws;
    inst.expectReplayReset = isReattach;
    let wsOpened = false;
    let gotServerFrame = false;

    ws.onopen = () => {
      wsOpened = true;
      inst.retryAttempt = 0;
      inst.retryStartedAt = 0;
      this.startPing(inst);
      this.fitAndSync(inst.panelId, true);
    };

    ws.onmessage = (ev: MessageEvent) => {
      gotServerFrame = true;
      inst.isInitialReattach = false;
      if (ev.data instanceof ArrayBuffer) {
        if (inst.expectReplayReset) {
          inst.term.reset();
          inst.expectReplayReset = false;
        }
        inst.term.write(new Uint8Array(ev.data));
        return;
      }

      if (typeof ev.data === "string") {
        try {
          const msg = JSON.parse(ev.data) as ServerControlMsg;
          if (msg.type === "status") {
            if (msg.state === "active") {
              useTerminalStore.getState().updatePanel(inst.panelId, {
                status: "active",
                banner: msg.banner ?? "",
                errorMessage: "",
              });
              if (useTerminalStore.getState().activePanelId === inst.panelId) {
                useSftpStore.getState().onTerminalConnected(inst.hostId);
              }
            } else if (msg.state === "disconnected") {
              inst.serverTerminated = true;
              useTerminalStore.getState().updatePanel(inst.panelId, {
                status: "disconnected",
                errorMessage: "遠端終端連線已結束",
              });
            }
          } else if (msg.type === "error") {
            inst.serverTerminated = true;
            useTerminalStore.getState().updatePanel(inst.panelId, {
              status: "error",
              errorMessage: msg.message || "SSH 連線中斷",
            });
          }
        } catch {
          // Ignore malformed control frame.
        }
      }
    };

    ws.onclose = () => {
      this.stopPing(inst);
      if (inst.ws === ws) {
        inst.ws = null;
      }
      if (inst.intentionalClose || inst.serverTerminated) {
        return;
      }
      if (isReattach && inst.isInitialReattach && (!wsOpened || !gotServerFrame)) {
        inst.serverTerminated = true;
        useTerminalStore.getState().updatePanel(inst.panelId, {
          status: "error",
          errorMessage: "遠端終端工作階段已過期或不存在，請點擊「重新連線」建立新連線",
        });
        return;
      }
      this.scheduleReattach(inst);
    };
  }

  private scheduleReattach(inst: TerminalInstance) {
    if (!inst.sessionId) {
      useTerminalStore.getState().updatePanel(inst.panelId, {
        status: "disconnected",
        errorMessage: "連線已中斷",
      });
      return;
    }

    const now = Date.now();
    if (inst.retryStartedAt === 0) {
      inst.retryStartedAt = now;
    }

    if (now - inst.retryStartedAt >= MAX_REATTACH_MS) {
      inst.serverTerminated = true;
      useTerminalStore.getState().updatePanel(inst.panelId, {
        status: "disconnected",
        errorMessage: "重連逾時（超過 60 秒保留期限），請點擊「重新連線」建立新連線",
      });
      return;
    }

    const delayMs = Math.min(1000 * Math.pow(2, inst.retryAttempt), 4000);
    inst.retryAttempt += 1;

    useTerminalStore.getState().updatePanel(inst.panelId, {
      status: "detached",
      errorMessage: `WebSocket 中斷，正在嘗試重連 (#${inst.retryAttempt})…`,
    });

    inst.retryTimer = window.setTimeout(() => {
      if (!this.instances.has(inst.panelId) || inst.intentionalClose || !inst.sessionId) {
        return;
      }
      this.openWebSocket(inst, inst.sessionId, true);
    }, delayMs);
  }

  attachDom(
    panelId: string,
    hostEl: HTMLElement,
    onToggleSearch?: () => void
  ) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    inst.onToggleSearch = onToggleSearch;
    if (inst.root.parentElement !== hostEl) {
      hostEl.appendChild(inst.root);
    }
    if (!inst.webglInitialized) {
      inst.webglInitialized = true;
      try {
        const wg = new WebglAddon();
        wg.onContextLoss(() => {
          wg.dispose();
          const cur = this.instances.get(panelId);
          if (cur) {
            cur.webglAddon = null;
          }
        });
        inst.term.loadAddon(wg);
        inst.webglAddon = wg;
      } catch {
        inst.webglAddon = null;
      }
    }
    requestAnimationFrame(() => {
      this.fitAndSync(panelId);
      inst.term.focus();
    });
  }

  detachDom(panelId: string, hostEl: HTMLElement) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    if (inst.root.parentElement === hostEl) {
      hostEl.removeChild(inst.root);
    }
  }

  fitAndSync(panelId: string, force = false) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    const parent = inst.root.parentElement;
    if (!parent || parent.clientWidth <= 0 || parent.clientHeight <= 0) {
      return;
    }
    try {
      inst.fitAddon.fit();
    } catch {
      return;
    }
    const cols = inst.term.cols;
    const rows = inst.term.rows;
    if (cols <= 0 || rows <= 0) return;
    if (!force && cols === inst.lastCols && rows === inst.lastRows) {
      return;
    }
    inst.lastCols = cols;
    inst.lastRows = rows;
    if (inst.ws && inst.ws.readyState === WebSocket.OPEN) {
      inst.ws.send(JSON.stringify({ type: "resize", cols, rows }));
    }
  }

  focus(panelId: string) {
    this.instances.get(panelId)?.term.focus();
  }

  searchNext(panelId: string, term: string, caseSensitive: boolean): boolean {
    const inst = this.instances.get(panelId);
    if (!inst || !term) return false;
    return inst.searchAddon.findNext(term, { caseSensitive });
  }

  searchPrevious(panelId: string, term: string, caseSensitive: boolean): boolean {
    const inst = this.instances.get(panelId);
    if (!inst || !term) return false;
    return inst.searchAddon.findPrevious(term, { caseSensitive });
  }

  clearSearch(panelId: string) {
    this.instances.get(panelId)?.searchAddon.clearDecorations();
  }

  disposePanel(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst) return;

    inst.intentionalClose = true;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    if (inst.sessionId) {
      void api.deleteSession(inst.sessionId).catch(() => {});
    }

    try {
      inst.webglAddon?.dispose();
    } catch {
      // Ignore WebGL disposal errors.
    }
    inst.term.dispose();
    inst.root.remove();
    this.instances.delete(panelId);
    useTerminalStore.getState().removePanel(panelId);
  }

  private startPing(inst: TerminalInstance) {
    this.stopPing(inst);
    inst.pingTimer = window.setInterval(() => {
      if (inst.ws && inst.ws.readyState === WebSocket.OPEN) {
        inst.ws.send(JSON.stringify({ type: "ping" }));
      }
    }, 25_000);
  }

  private stopPing(inst: TerminalInstance) {
    if (inst.pingTimer !== null) {
      window.clearInterval(inst.pingTimer);
      inst.pingTimer = null;
    }
  }

  private clearTimers(inst: TerminalInstance) {
    this.stopPing(inst);
    if (inst.retryTimer !== null) {
      window.clearTimeout(inst.retryTimer);
      inst.retryTimer = null;
    }
  }

  private closeSocketOnly(inst: TerminalInstance) {
    if (inst.ws) {
      const old = inst.ws;
      inst.ws = null;
      old.onopen = null;
      old.onmessage = null;
      old.onclose = null;
      old.onerror = null;
      if (old.readyState === WebSocket.OPEN || old.readyState === WebSocket.CONNECTING) {
        old.close(1000, "closing");
      }
    }
  }
}

export const terminalRegistry = new TerminalRegistry();
