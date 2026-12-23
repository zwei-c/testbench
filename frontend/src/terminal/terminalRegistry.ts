import { Terminal } from "@xterm/xterm";
import { SearchAddon } from "@xterm/addon-search";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Stream } from "@wailsio/runtime";
import { api } from "../api/client";
import { openExternalURL, readClipboardText } from "../runtime/desktop";
import { useBroadcastStore } from "../stores/broadcastStore";
import { usePopoutStore } from "../stores/popoutStore";
import { useSettingsStore } from "../stores/settingsStore";
import { isLocalTerminalHostId } from "../utils/localTerminal";
import { useSftpStore } from "../stores/sftpStore";
import { useTerminalStore } from "../stores/terminalStore";
import {
  computeReconnectDelayMs,
  isRetryableSessionError,
  isRetryableSshDisconnect,
  shouldAutoReconnectAttempt,
} from "../utils/autoReconnect";
import {
  resolveBroadcastTargets,
  type BroadcastCandidatePanel,
} from "../utils/broadcast";
import { matchesKeyCombo } from "../utils/keybindings";
import {
  installMouseProtocolGuard,
  type MouseProtocolGuard,
  type MouseProtocolService,
} from "../utils/terminalMouse";
import { encodeFunctionKey, isFunctionKeyName } from "../utils/terminalKeys";
import {
  MIN_AUTO_TERM_COLS,
  MIN_AUTO_TERM_ROWS,
  MIN_FIXED_TERM_FONT_SIZE,
  TERMINAL_FONT_SIZE_STEP,
  computeAutoGridDimensions,
  computeFixedFontSize,
  computeProportionalDisplayScale,
  isTerminalDeviceResponse,
  parseFixedSizeMode,
  shouldSendPtyResize,
  shouldStepDownFixedFontSize,
  type TerminalSizeMode,
} from "../utils/terminalSizing";
import { normalizeSnippetCommand } from "../utils/snippetTemplate";

async function readClipboardTextSafely(): Promise<string> {
  return readClipboardText();
}

interface ServerControlMsg {
  type: "status" | "error" | "pong";
  state?: "active" | "disconnected" | "error";
  banner?: string;
  message?: string;
  reason?: string;
  retryable?: boolean;
}

interface SavedViewportScroll {
  viewportY: number;
  atBottom: boolean;
}

interface TerminalInstance {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string | null;

  root: HTMLDivElement;
  stage: HTMLDivElement;
  term: Terminal;
  searchAddon: SearchAddon;
  mouseGuard: MouseProtocolGuard | null;
  visibilityRaf: number | null;
  opened: boolean;
  sizeMode: TerminalSizeMode;
  baseCellWidthPerPx: number;
  baseCellHeightPerPx: number;
  displayScale: number;
  lastFitKey: string;

  ws: WebSocket | null;
  pingTimer: number | null;
  retryTimer: number | null;
  autoReconnectTimer: number | null;
  nudgeTimer: number | null;
  retryAttempt: number;
  retryStartedAt: number;
  autoReconnectAttempt: number;
  autoReconnectSuppressed: boolean;
  autoReconnectNoticePrinted: boolean;
  connectSeq: number;
  intentionalClose: boolean;
  serverTerminated: boolean;
  expectReplayReset: boolean;
  isInitialReattach: boolean;
  lastSentCols: number;
  lastSentRows: number;
  domReadyPromise: Promise<void>;
  resolveDomReady: (() => void) | null;
  onToggleSearch?: () => void;
}

const MAX_REATTACH_MS = 60_000;
const DEFAULT_TERM_FONT_SIZE = 14;
const MIN_TERM_FONT_SIZE = 10;
const MAX_TERM_FONT_SIZE = 28;
const FONT_SIZE_KEY = "testbench.termFontSize";
// Coalesce rapid resize events around a native window restore so terminals do
// not flicker through repeated full re-fits.
const RESTORE_SETTLE_MS = 260;
const USER_SCROLL_INTENT_WINDOW_MS = 250;
const TUI_MOUSE_COPY_HINT =
  "此 TUI 程式正在擷取滑鼠：按住 Shift 拖曳即可選取，或點擊上方「選取文字」後再拖曳選取。";
import {
  TERMINAL_FRAME_CONTROL,
  TERMINAL_FRAME_DATA,
  decodeTerminalControl,
  encodeTerminalControl,
  encodeTerminalData,
} from "../utils/terminalFrames";

const encoder = new TextEncoder();

function sendTerminalData(ws: WebSocket | null, data: Uint8Array): void {
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  ws.send(encodeTerminalData(data));
}

function sendTerminalControl(ws: WebSocket | null, control: unknown): void {
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  ws.send(encodeTerminalControl(control));
}

function openTerminalLink(event: MouseEvent, uri: string) {
  event.preventDefault();
  void openExternalURL(uri).catch(() => {});
}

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
  private suppressBroadcast = false;
  private wasDocumentHidden = false;
  private windowInactive = false;
  private savedViewportScrolls = new Map<string, SavedViewportScroll>();
  private viewportScrollGuard = false;
  private restoreSettleUntil = 0;
  private restoreSettleTimer: number | null = null;
  private lastUserScrollIntentAt = Number.NEGATIVE_INFINITY;
  private noticeTimers = new Map<string, number>();

  constructor() {
    if (typeof window !== "undefined") {
      this.watchDevicePixelRatio();
      window.addEventListener("blur", () => {
        this.handleWindowInactive();
      });
      window.addEventListener("focus", () => {
        this.handleWindowActive();
      });
      const markUserScrollIntent = () => {
        this.lastUserScrollIntentAt = performance.now();
      };
      window.addEventListener("wheel", markUserScrollIntent, {
        capture: true,
        passive: true,
      });
      window.addEventListener("keydown", markUserScrollIntent, { capture: true });
      window.addEventListener("pointerdown", markUserScrollIntent, {
        capture: true,
        passive: true,
      });
      window.addEventListener("touchstart", markUserScrollIntent, {
        capture: true,
        passive: true,
      });
    }
    if (typeof document !== "undefined") {
      this.wasDocumentHidden = document.visibilityState === "hidden";
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState === "hidden") {
          this.wasDocumentHidden = true;
          this.windowInactive = true;
          this.viewportScrollGuard = true;
          this.captureViewportScrolls();
          this.cancelRestoreSettle();
          return;
        }
        if (document.visibilityState === "visible" && this.wasDocumentHidden) {
          this.wasDocumentHidden = false;
          this.windowInactive = false;
          this.viewportScrollGuard = true;
          this.restoreViewportScrolls();
          this.beginRestoreSettle();
        }
      });
      if (document.fonts?.ready) {
        void document.fonts.ready.then(() => {
          this.refreshAllOpenedMetrics();
        });
      }
    }
  }

  private handleWindowInactive() {
    this.windowInactive = true;
    if (!this.viewportScrollGuard) {
      this.captureViewportScrolls();
    }
    this.viewportScrollGuard = true;
    this.cancelRestoreSettle();
  }

  private handleWindowActive() {
    if (!this.windowInactive) return;
    if (
      typeof document !== "undefined" &&
      document.visibilityState !== "visible"
    ) {
      return;
    }
    this.windowInactive = false;
    this.viewportScrollGuard = true;
    this.restoreViewportScrolls();
    this.beginRestoreSettle();
  }

  private captureViewportScrolls() {
    for (const [id, inst] of this.instances) {
      if (!inst.opened) continue;
      const buf = inst.term.buffer?.active;
      if (!buf) continue;
      this.savedViewportScrolls.set(id, {
        viewportY: buf.viewportY,
        atBottom: buf.viewportY >= buf.baseY,
      });
    }
  }

  private restoreViewportScrolls() {
    for (const [id, saved] of this.savedViewportScrolls) {
      const inst = this.instances.get(id);
      if (!inst || !inst.opened || !inst.root.isConnected) continue;
      const core = (inst.term as unknown as {
        _core?: {
          _bufferService?: {
            buffer?: {
              ydisp?: number;
              ybase?: number;
              isUserScrolling?: boolean;
            };
          };
        };
      })._core;
      const buffer = core?._bufferService?.buffer;
      if (
        !buffer ||
        typeof buffer.ydisp !== "number" ||
        typeof buffer.ybase !== "number"
      ) {
        continue;
      }
      const target = saved.atBottom
        ? buffer.ybase
        : Math.max(0, Math.min(saved.viewportY, buffer.ybase));
      const ydispChanged = buffer.ydisp !== target;
      if (ydispChanged) {
        buffer.ydisp = target;
      }
      if (typeof buffer.isUserScrolling === "boolean") {
        buffer.isUserScrolling = !saved.atBottom;
      }
      if (this.isInstanceVisible(inst)) {
        this.syncViewportScroll(inst);
        if (ydispChanged) {
          inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
        }
      }
    }
    this.savedViewportScrolls.clear();
  }

  private isRestoreSettling(): boolean {
    return this.restoreSettleUntil > performance.now();
  }

  private cancelRestoreSettle() {
    if (this.restoreSettleTimer !== null && typeof window !== "undefined") {
      window.clearTimeout(this.restoreSettleTimer);
      this.restoreSettleTimer = null;
    }
    this.restoreSettleUntil = 0;
  }

  private beginRestoreSettle() {
    if (typeof window === "undefined") return;
    this.cancelRestoreSettle();
    this.restoreSettleUntil = performance.now() + RESTORE_SETTLE_MS;
    this.restoreSettleTimer = window.setTimeout(() => {
      this.restoreSettleTimer = null;
      this.finishRestoreSettle();
    }, RESTORE_SETTLE_MS);
  }

  private finishRestoreSettle() {
    this.restoreSettleUntil = 0;
    for (const [id, inst] of this.instances) {
      if (!inst.opened || !this.isInstanceVisible(inst)) continue;
      this.fitAndSync(id);
      this.syncViewportScroll(inst);
    }
    this.viewportScrollGuard = false;
  }

  private handleCapturedViewportScroll(
    inst: TerminalInstance,
    ev: Event
  ) {
    if (!this.viewportScrollGuard) return;
    const target = ev.target;
    if (
      !(target instanceof HTMLElement) ||
      !target.classList.contains("xterm-viewport")
    ) {
      return;
    }
    if (
      performance.now() - this.lastUserScrollIntentAt <
      USER_SCROLL_INTENT_WINDOW_MS
    ) {
      return;
    }
    const core = (inst.term as unknown as {
      _core?: {
        viewport?: { _currentRowHeight?: number };
      };
    })._core;
    const rowHeight = core?.viewport?._currentRowHeight ?? 0;
    const buf = inst.term.buffer?.active;
    if (!buf || !(rowHeight > 0)) return;
    const expected = Math.round(buf.viewportY * rowHeight);
    if (Math.abs(target.scrollTop - expected) <= 2) return;
    // Windows/WebView2 can reset .xterm-viewport.scrollTop to 0 when the window
    // is minimized or restored. xterm treats that DOM scroll event as user input
    // and scrolls the buffer to the top, so block the stale event before it
    // reaches xterm's viewport listener and let restoreViewportScrolls re-sync.
    ev.stopPropagation();
    if (document.visibilityState === "visible") {
      target.scrollTop = expected;
    }
  }

  private watchDevicePixelRatio() {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const mq = window.matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`);
    const onChange = () => {
      this.refreshAllOpenedMetrics();
      this.watchDevicePixelRatio();
    };
    mq.addEventListener("change", onChange, { once: true });
  }

  private cancelVisibilityRaf(inst: TerminalInstance) {
    if (inst.visibilityRaf !== null) {
      window.cancelAnimationFrame(inst.visibilityRaf);
      inst.visibilityRaf = null;
    }
  }

  private syncViewportScroll(inst: TerminalInstance) {
    if (!inst.opened || !this.isInstanceVisible(inst)) return;
    const core = (inst.term as unknown as {
      _core?: {
        viewport?: {
          _lastRecordedViewportHeight?: number;
          _lastScrollTop?: number;
          _viewportElement?: HTMLElement;
          _ignoreNextScrollEvent?: boolean;
          syncScrollArea?: (immediate?: boolean) => void;
        };
      };
    })._core;
    const viewport = core?.viewport;
    if (!viewport?.syncScrollArea) return;
    const vpEl = viewport._viewportElement;
    const prevScrollTop = vpEl?.scrollTop;
    // Invalidate Viewport's cached heights/scrollTop so syncScrollArea(true) always
    // re-measures offsetHeight, rebuilds .xterm-scroll-area height, and restores DOM
    // scrollTop even after DOM detachment (tab switch / popout / display:none) reset it to 0.
    viewport._lastRecordedViewportHeight = -1;
    viewport._lastScrollTop = -1;
    viewport.syncScrollArea(true);
    if (vpEl) {
      viewport._lastScrollTop = vpEl.scrollTop;
      // On non-integer DPR (e.g. 125%), assigning float scrollTop can clamp to the same integer
      // without firing a browser 'scroll' event; clear _ignoreNextScrollEvent so the next wheel
      // tick is not swallowed.
      if (prevScrollTop !== undefined && vpEl.scrollTop === prevScrollTop) {
        viewport._ignoreNextScrollEvent = false;
      }
    }
  }

  private syncDomRendererMetrics(inst: TerminalInstance, refreshSpacing = false) {
    if (!inst.opened || !this.isInstanceVisible(inst)) return;
    const core = (inst.term as unknown as {
      _core?: {
        _charSizeService?: { measure?: () => void };
        _renderService?: {
          _renderer?: {
            value?: {
              handleDevicePixelRatioChange?: () => void;
              handleResize?: (cols: number, rows: number) => void;
            };
          };
          handleResize?: (cols: number, rows: number) => void;
        };
      };
    })._core;
    core?._charSizeService?.measure?.();
    const renderer = core?._renderService?._renderer?.value;
    if (refreshSpacing) {
      renderer?.handleDevicePixelRatioChange?.();
    }
    if (inst.term.cols > 0 && inst.term.rows > 0) {
      renderer?.handleResize?.(inst.term.cols, inst.term.rows);
      core?._renderService?.handleResize?.(inst.term.cols, inst.term.rows);
    }
    this.syncViewportScroll(inst);
  }

  private scheduleVisibilitySync(
    panelId: string,
    inst: TerminalInstance,
    options?: { expectedHostEl?: HTMLElement; focus?: boolean }
  ) {
    this.cancelVisibilityRaf(inst);
    inst.visibilityRaf = window.requestAnimationFrame(() => {
      inst.visibilityRaf = null;
      if (this.instances.get(panelId) !== inst) return;
      if (options?.expectedHostEl && inst.root.parentElement !== options.expectedHostEl) {
        return;
      }
      inst.visibilityRaf = window.requestAnimationFrame(() => {
        inst.visibilityRaf = null;
        if (this.instances.get(panelId) !== inst) return;
        if (options?.expectedHostEl && inst.root.parentElement !== options.expectedHostEl) {
          return;
        }
        this.fitAndSync(panelId);
        if (inst.opened && this.isInstanceVisible(inst)) {
          this.syncDomRendererMetrics(inst, true);
          inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
          if (options?.focus) {
            inst.term.focus();
          }
        }
      });
    });
  }

  private resetStageTransform(inst: TerminalInstance) {
    inst.displayScale = 1;
    inst.root.classList.remove("xterm-mount-root--scaled");
    inst.stage.style.width = "";
    inst.stage.style.height = "";
    inst.stage.style.transform = "";
    inst.stage.style.transformOrigin = "";
  }

  private applyStageScale(
    inst: TerminalInstance,
    stageWidth: number,
    stageHeight: number,
    scale: number
  ) {
    inst.displayScale = scale;
    inst.root.classList.add("xterm-mount-root--scaled");
    inst.stage.style.width = `${stageWidth}px`;
    inst.stage.style.height = `${stageHeight}px`;
    inst.stage.style.transform = `scale(${scale})`;
    inst.stage.style.transformOrigin = "top left";
  }

  private getAvailableBounds(inst: TerminalInstance): {
    availableWidth: number;
    availableHeight: number;
  } {
    const rootStyle = window.getComputedStyle(inst.root);
    const padX =
      (parseFloat(rootStyle.paddingLeft) || 0) +
      (parseFloat(rootStyle.paddingRight) || 0);
    const padY =
      (parseFloat(rootStyle.paddingTop) || 0) +
      (parseFloat(rootStyle.paddingBottom) || 0);
    return {
      availableWidth: Math.max(0, inst.root.clientWidth - padX),
      availableHeight: Math.max(0, inst.root.clientHeight - padY),
    };
  }

  private refreshAllOpenedMetrics(forcePtyResize = true) {
    for (const [id, inst] of this.instances) {
      inst.baseCellWidthPerPx = 0;
      inst.baseCellHeightPerPx = 0;
      inst.lastFitKey = "";
      if (!inst.opened || !this.isInstanceVisible(inst)) {
        continue;
      }
      this.syncDomRendererMetrics(inst, true);
      this.fitAndSync(id, forcePtyResize);
      inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
    }
  }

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
      inst.baseCellWidthPerPx = 0;
      inst.baseCellHeightPerPx = 0;
      inst.lastFitKey = "";
      if (!this.isInstanceVisible(inst)) {
        continue;
      }
      this.fitAndSync(id, true);
      if (inst.opened && this.isInstanceVisible(inst)) {
        this.syncDomRendererMetrics(inst, true);
        inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
      }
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

    const savedMode = useSettingsStore.getState().hostSizeModes[hostId] ?? "auto";
    const root = document.createElement("div");
    root.className = "xterm-mount-root";
    if (parseFixedSizeMode(savedMode) !== null) {
      root.classList.add("xterm-mount-root--fixed");
    }
    const stage = document.createElement("div");
    stage.className = "xterm-mount-stage";
    root.appendChild(stage);

    const term = new Terminal({
      cursorBlink: true,
      fontFamily:
        "'JetBrains Mono', 'Cascadia Mono', 'Fira Code', 'Consolas', ui-monospace, SFMono-Regular, Menlo, monospace",
      fontSize: this.fontSize,
      lineHeight: 1.0,
      scrollback: 10000,
      allowProposedApi: true,
      linkHandler: {
        activate: openTerminalLink,
      },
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

    const searchAddon = new SearchAddon();
    const webLinksAddon = new WebLinksAddon(openTerminalLink);

    term.loadAddon(searchAddon);
    term.loadAddon(webLinksAddon);

    const mouseService = (term as unknown as {
      _core?: { coreMouseService?: MouseProtocolService };
    })._core?.coreMouseService;
    const mouseGuard = mouseService
      ? installMouseProtocolGuard(
          mouseService,
          ({ requestedProtocol, suppressed }) => {
            useTerminalStore.getState().updatePanel(panelId, {
              mouseMode: requestedProtocol !== "NONE",
              selectionMode: suppressed,
            });
          }
        )
      : null;

    let resolveDomReady: (() => void) | null = null;
    const domReadyPromise = new Promise<void>((resolve) => {
      resolveDomReady = resolve;
    });

    const inst: TerminalInstance = {
      panelId,
      hostId,
      hostName,
      hostAddress,
      sessionId: null,
      root,
      stage,
      term,
      searchAddon,
      mouseGuard,
      visibilityRaf: null,
      opened: false,
      sizeMode: savedMode,
      baseCellWidthPerPx: 0,
      baseCellHeightPerPx: 0,
      displayScale: 1,
      lastFitKey: "",
      ws: null,
      pingTimer: null,
      retryTimer: null,
      autoReconnectTimer: null,
      nudgeTimer: null,
      retryAttempt: 0,
      retryStartedAt: 0,
      autoReconnectAttempt: 0,
      autoReconnectSuppressed: false,
      autoReconnectNoticePrinted: false,
      connectSeq: 0,
      intentionalClose: false,
      serverTerminated: false,
      expectReplayReset: false,
      isInitialReattach: false,
      lastSentCols: 0,
      lastSentRows: 0,
      domReadyPromise,
      resolveDomReady,
    };

    term.onData((data) => {
      this.dispatchUserInput(panelId, data);
    });

    term.attachCustomKeyEventHandler((ev: KeyboardEvent) => {
      if (ev.type !== "keydown") return true;

      const panelMeta = useTerminalStore.getState().panels[panelId];
      const passthrough = Boolean(panelMeta?.passthrough);

      // Ctrl+Alt+Home exits keyboard passthrough mode safely on Windows (avoids OS Ctrl+Shift+Esc).
      if (
        passthrough &&
        (ev.ctrlKey || ev.metaKey) &&
        ev.altKey &&
        !ev.shiftKey &&
        ev.key === "Home"
      ) {
        ev.preventDefault();
        ev.stopPropagation();
        useTerminalStore.getState().updatePanel(panelId, { passthrough: false });
        return false;
      }

      const kb = useSettingsStore.getState().keybindings;
      const fnNum = isFunctionKeyName(ev.key);

      if (!passthrough) {
        // Copy selection
        if (matchesKeyCombo(ev, kb.terminalCopy)) {
          ev.preventDefault();
          ev.stopPropagation();
          const sel = term.getSelection();
          if (sel) {
            void navigator.clipboard.writeText(sel).catch(() => {});
          } else if (this.isMouseCaptured(inst)) {
            this.showPanelNotice(panelId, TUI_MOUSE_COPY_HINT);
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
                this.pasteToTargets(panelId, txt);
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
        const panelStatus = panelMeta?.status;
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
          matchesKeyCombo(ev, kb.toggleBroadcast) ||
          (quickHasShiftOrAlt && matchesKeyCombo(ev, kb.quickSwitcher)) ||
          (ctrlOrMeta && ev.shiftKey && (key === "k" || key === "p"))
        ) {
          return false;
        }
      }

      // Send F1..F12 (with or without Shift/Alt/Ctrl) directly as standard VT/xterm sequences
      // and prevent WebView2/browser accelerator defaults (e.g. F1 help, F5 refresh, F10 menu, F12 devtools).
      if (fnNum !== null) {
        ev.preventDefault();
        ev.stopPropagation();
        const seq = encodeFunctionKey(fnNum, {
          shift: ev.shiftKey,
          alt: ev.altKey,
          ctrl: ev.ctrlKey || ev.metaKey,
        });
        this.dispatchUserInput(panelId, seq);
        return false;
      }

      // Prevent browser/WebView2 default menu or accelerator focus for Alt/Ctrl combos sent to PTY,
      // while preserving IME composition and Windows AltGr (third-level shift: Ctrl+Alt) input.
      const isComposing = ev.isComposing || ev.keyCode === 229;
      const isAltGr =
        ev.getModifierState?.("AltGraph") ||
        (ev.ctrlKey && ev.altKey && !ev.metaKey && (!ev.keyCode || ev.keyCode > 47));
      if (!isComposing && !isAltGr && (ev.altKey || ev.ctrlKey || ev.metaKey)) {
        ev.preventDefault();
      }

      // Plain Ctrl+C and all other combinations pass through to xterm.js -> PTY.
      return true;
    });

    // Prevent standalone Alt / F10 keyup from activating an invisible WebView2 system menu.
    root.addEventListener("keyup", (e) => {
      if (e.key === "Alt" || e.key === "F10") {
        e.preventDefault();
      }
    });

    // Capture-phase listener on the mount root intercepts stale viewport scroll
    // events (e.g. WebView2 resetting scrollTop to 0 after minimize/restore)
    // before xterm's own viewport scroll handler can interpret them as user input.
    root.addEventListener(
      "scroll",
      (ev) => {
        const cur = this.instances.get(panelId);
        if (cur) {
          this.handleCapturedViewportScroll(cur, ev);
        }
      },
      true
    );

    root.addEventListener("contextmenu", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const sel = term.getSelection();
      if (sel) {
        void navigator.clipboard.writeText(sel).catch(() => {});
        term.clearSelection();
      } else {
        if (this.isMouseCaptured(inst)) {
          this.showPanelNotice(panelId, TUI_MOUSE_COPY_HINT);
        }
        void readClipboardTextSafely()
          .then((txt) => {
            if (txt) {
              this.pasteToTargets(panelId, txt);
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
      sizeMode: savedMode,
      cols: 0,
      rows: 0,
      mouseMode: false,
      selectionMode: false,
    });

    return inst;
  }

  private isInstanceVisible(inst: TerminalInstance): boolean {
    return (
      inst.root.isConnected &&
      inst.root.clientWidth > 0 &&
      inst.root.clientHeight > 0
    );
  }

  isPanelVisible(panelId: string): boolean {
    const inst = this.instances.get(panelId);
    return inst ? this.isInstanceVisible(inst) : false;
  }

  private resolveTargets(sourcePanelId: string): TerminalInstance[] {
    const { mode, visibleOnly, panelGroups } = useBroadcastStore.getState();
    const popouts = usePopoutStore.getState().popouts;

    // Local terminals are never broadcast targets. Input typed/pasted into a
    // local terminal must only reach that terminal, even when broadcast is on.
    const source = this.instances.get(sourcePanelId);
    if (source && isLocalTerminalHostId(source.hostId)) {
      return source.ws && source.ws.readyState === WebSocket.OPEN ? [source] : [];
    }

    const panels: BroadcastCandidatePanel[] = [];

    for (const [id, cur] of this.instances) {
      if (isLocalTerminalHostId(cur.hostId)) continue;
      panels.push({
        panelId: id,
        active: Boolean(cur.ws && cur.ws.readyState === WebSocket.OPEN),
        poppedOut: Boolean(popouts[id]),
        visible: this.isInstanceVisible(cur),
      });
    }

    const targetIds = resolveBroadcastTargets({
      sourcePanelId,
      mode,
      visibleOnly,
      panelGroups,
      panels,
    });

    const out: TerminalInstance[] = [];
    for (const id of targetIds) {
      const target = this.instances.get(id);
      if (target && target.ws && target.ws.readyState === WebSocket.OPEN) {
        out.push(target);
      }
    }
    return out;
  }

  private dispatchUserInput(sourcePanelId: string, data: string) {
    if (this.suppressBroadcast || isTerminalDeviceResponse(data)) {
      const target = this.instances.get(sourcePanelId);
      if (target && target.ws && target.ws.readyState === WebSocket.OPEN) {
        sendTerminalData(target.ws, encoder.encode(data));
      }
      return;
    }

    const targets = this.resolveTargets(sourcePanelId);
    if (targets.length === 0) return;
    const payload = encoder.encode(data);
    for (const target of targets) {
      if (target.ws && target.ws.readyState === WebSocket.OPEN) {
        sendTerminalData(target.ws, payload);
      }
    }
  }

  private pasteToTargets(sourcePanelId: string, text: string) {
    const inst = this.instances.get(sourcePanelId);
    if (!inst) return;
    const resolved = this.resolveTargets(sourcePanelId);
    const targets = resolved.length > 0 ? resolved : [inst];
    this.suppressBroadcast = true;
    try {
      for (const target of targets) {
        target.term.paste(text);
      }
    } finally {
      this.suppressBroadcast = false;
    }
  }

  sendInput(panelId: string, text: string) {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.ws || inst.ws.readyState !== WebSocket.OPEN) return;
    sendTerminalData(inst.ws, encoder.encode(text));
  }

  sendInputWithBroadcast(panelId: string, text: string) {
    this.dispatchUserInput(panelId, text);
  }

  hasActiveConnection(panelId: string): boolean {
    const inst = this.instances.get(panelId);
    return Boolean(inst && inst.ws && inst.ws.readyState === WebSocket.OPEN);
  }

  /**
   * Sends a custom command snippet to the target terminal (respecting broadcast mode).
   * - When `execute` is true, dispatches raw line-normalized text ending with `\r` so single-line
   *   and multi-line commands run reliably even when bracketed paste mode is enabled.
   * - When `execute` is false, uses xterm's `paste()` so bracketed-paste-aware shells insert the
   *   command into the prompt without executing it immediately.
   */
  sendSnippetCommand(
    panelId: string,
    command: string,
    execute: boolean
  ): { sent: boolean; targetCount: number; reason?: "empty" | "no_target" } {
    const normalized = normalizeSnippetCommand(command);
    if (!normalized) {
      return { sent: false, targetCount: 0, reason: "empty" };
    }
    const targets = this.resolveTargets(panelId);
    if (targets.length === 0) {
      return { sent: false, targetCount: 0, reason: "no_target" };
    }
    if (execute) {
      this.dispatchUserInput(panelId, normalized.replace(/\n/g, "\r") + "\r");
    } else {
      this.pasteToTargets(panelId, normalized);
    }
    this.focus(panelId);
    return { sent: true, targetCount: targets.length };
  }

  togglePassthrough(panelId: string, shouldFocus = true): boolean {
    const store = useTerminalStore.getState();
    const cur = store.panels[panelId];
    if (!cur) return false;
    const next = !cur.passthrough;
    store.updatePanel(panelId, { passthrough: next });
    if (shouldFocus) {
      this.focus(panelId);
    }
    return next;
  }

  sendCommand(panelId: string, command: string): boolean {
    const inst = this.instances.get(panelId);
    if (!inst || !inst.ws || inst.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    sendTerminalData(inst.ws, encoder.encode(command));
    inst.term.focus();
    return true;
  }

  async startNewSession(
    panelId: string,
    hostId: string,
    hostName: string,
    hostAddress: string,
    isReconnect = false
  ): Promise<string | null> {
    const inst = this.createInstance(panelId, hostId, hostName, hostAddress);
    const seq = ++inst.connectSeq;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.expectReplayReset = false;
    inst.isInitialReattach = false;
    inst.retryAttempt = 0;
    inst.autoReconnectAttempt = 0;
    inst.autoReconnectSuppressed = false;
    inst.autoReconnectNoticePrinted = false;
    inst.lastSentCols = 0;
    inst.lastSentRows = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      status: "connecting",
      errorMessage: "",
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
    });

    if (isReconnect) {
      inst.term.writeln("\r\n\x1b[90m--- 正在重新連線 ---\x1b[0m");
    }

    if (!inst.opened) {
      await Promise.race([
        inst.domReadyPromise,
        new Promise<void>((resolve) => {
          window.setTimeout(resolve, 250);
        }),
      ]);
      if (
        inst.intentionalClose ||
        this.instances.get(panelId) !== inst ||
        inst.connectSeq !== seq
      ) {
        return null;
      }
    }

    const fixed = parseFixedSizeMode(inst.sizeMode);
    const cols = fixed
      ? fixed.cols
      : inst.opened && inst.term.cols > 0
        ? Math.max(MIN_AUTO_TERM_COLS, inst.term.cols)
        : 120;
    const rows = fixed
      ? fixed.rows
      : inst.opened && inst.term.rows > 0
        ? Math.max(MIN_AUTO_TERM_ROWS, inst.term.rows)
        : 40;

    try {
      const res = isLocalTerminalHostId(hostId)
        ? await api.createLocalSession(cols, rows)
        : await api.createSession(hostId, cols, rows);
      if (
        inst.intentionalClose ||
        this.instances.get(panelId) !== inst ||
        inst.connectSeq !== seq
      ) {
        void api.deleteSession(res.session_id).catch(() => {});
        return null;
      }
      inst.sessionId = res.session_id;
      useTerminalStore.getState().updatePanel(panelId, {
        sessionId: res.session_id,
        banner: res.remote_banner,
      });
      this.openWebSocket(inst, res.session_id, false);
      // Record initial PTY dimensions after openWebSocket reset so ws.onopen only sends resize if pane changed.
      inst.lastSentCols = cols;
      inst.lastSentRows = rows;
      return res.session_id;
    } catch (err) {
      if (
        inst.intentionalClose ||
        this.instances.get(panelId) !== inst ||
        inst.connectSeq !== seq
      ) {
        return null;
      }
      const msg = err instanceof Error ? err.message : "建立連線失敗";
      inst.serverTerminated = true;
      if (!isLocalTerminalHostId(hostId) && isRetryableSessionError(err)) {
        this.scheduleRemoteAutoReconnect(inst, "error", msg);
      } else {
        useTerminalStore.getState().updatePanel(panelId, {
          status: "error",
          errorMessage: msg,
          autoReconnectActive: false,
          autoReconnectAttempt: 0,
          autoReconnectNextAt: null,
        });
      }
      return null;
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
    inst.connectSeq += 1;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.sessionId = sessionId;
    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.expectReplayReset = true;
    inst.isInitialReattach = true;
    inst.retryAttempt = 0;
    inst.autoReconnectAttempt = 0;
    inst.autoReconnectSuppressed = false;
    inst.autoReconnectNoticePrinted = false;
    inst.lastSentCols = 0;
    inst.lastSentRows = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      sessionId,
      status: "connecting",
      errorMessage: "",
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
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

    inst.connectSeq += 1;
    inst.intentionalClose = true;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);
    useTerminalStore.getState().updatePanel(panelId, {
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
    });

    return {
      sessionId: inst.sessionId,
      hostId: inst.hostId,
      hostName: inst.hostName,
      hostAddress: inst.hostAddress,
    };
  }

  reattachFromPopout(panelId: string, overrideSessionId?: string) {
    const inst = this.instances.get(panelId);
    if (!inst) {
      return;
    }

    const nextSessionId = overrideSessionId || inst.sessionId;
    if (!nextSessionId) {
      return;
    }

    inst.connectSeq += 1;
    this.clearTimers(inst);
    this.closeSocketOnly(inst);

    inst.sessionId = nextSessionId;
    inst.intentionalClose = false;
    inst.serverTerminated = false;
    inst.isInitialReattach = false;
    inst.expectReplayReset = true;
    inst.retryAttempt = 0;
    inst.autoReconnectAttempt = 0;
    inst.autoReconnectSuppressed = false;
    inst.autoReconnectNoticePrinted = false;
    inst.lastSentCols = 0;
    inst.lastSentRows = 0;

    useTerminalStore.getState().updatePanel(panelId, {
      sessionId: nextSessionId,
      status: "connecting",
      errorMessage: "",
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
    });

    this.openWebSocket(inst, nextSessionId, true);
    this.fitAndSync(panelId, true);
  }

  cancelAutoReconnect(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    inst.connectSeq += 1;
    if (inst.autoReconnectTimer !== null) {
      window.clearTimeout(inst.autoReconnectTimer);
      inst.autoReconnectTimer = null;
    }
    inst.autoReconnectSuppressed = true;
    inst.autoReconnectAttempt = 0;
    const isLive = Boolean(inst.ws && inst.ws.readyState === WebSocket.OPEN);
    useTerminalStore.getState().updatePanel(panelId, {
      status: isLive ? "active" : "disconnected",
      autoReconnectActive: false,
      autoReconnectAttempt: 0,
      autoReconnectNextAt: null,
    });
  }

  reconnectNow(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    void this.startNewSession(
      panelId,
      inst.hostId,
      inst.hostName,
      inst.hostAddress,
      true
    );
  }

  private scheduleRemoteAutoReconnect(
    inst: TerminalInstance,
    status: "disconnected" | "error",
    errorMessage: string
  ) {
    if (
      inst.intentionalClose ||
      inst.autoReconnectSuppressed ||
      this.instances.get(inst.panelId) !== inst
    ) {
      useTerminalStore.getState().updatePanel(inst.panelId, {
        status,
        errorMessage,
        autoReconnectActive: false,
        autoReconnectNextAt: null,
      });
      return;
    }

    const prefs = useSettingsStore.getState().autoReconnect;
    const nextAttempt = inst.autoReconnectAttempt + 1;
    if (!shouldAutoReconnectAttempt(nextAttempt, prefs)) {
      useTerminalStore.getState().updatePanel(inst.panelId, {
        status,
        errorMessage,
        autoReconnectActive: false,
        autoReconnectNextAt: null,
      });
      return;
    }

    const delayMs = computeReconnectDelayMs(nextAttempt, prefs);
    inst.autoReconnectAttempt = nextAttempt;
    if (!inst.autoReconnectNoticePrinted && inst.opened) {
      inst.autoReconnectNoticePrinted = true;
      inst.term.writeln("\r\n\x1b[90m--- 連線中斷，等待自動重連 ---\x1b[0m");
    }

    useTerminalStore.getState().updatePanel(inst.panelId, {
      status,
      errorMessage,
      autoReconnectActive: true,
      autoReconnectAttempt: nextAttempt,
      autoReconnectNextAt: Date.now() + delayMs,
    });

    if (inst.autoReconnectTimer !== null) {
      window.clearTimeout(inst.autoReconnectTimer);
    }
    const seq = inst.connectSeq;
    inst.autoReconnectTimer = window.setTimeout(() => {
      inst.autoReconnectTimer = null;
      void this.runAutoReconnectAttempt(inst.panelId, seq);
    }, delayMs);
  }

  private async runAutoReconnectAttempt(panelId: string, expectedSeq: number) {
    const inst = this.instances.get(panelId);
    if (
      !inst ||
      inst.connectSeq !== expectedSeq ||
      inst.intentionalClose ||
      inst.autoReconnectSuppressed
    ) {
      return;
    }

    if (!useSettingsStore.getState().autoReconnect.enabled) {
      useTerminalStore.getState().updatePanel(panelId, {
        autoReconnectActive: false,
        autoReconnectNextAt: null,
      });
      return;
    }

    inst.autoReconnectTimer = null;
    useTerminalStore.getState().updatePanel(panelId, {
      status: "connecting",
      autoReconnectActive: true,
      autoReconnectAttempt: inst.autoReconnectAttempt,
      autoReconnectNextAt: null,
    });

    const fixed = parseFixedSizeMode(inst.sizeMode);
    const cols = fixed
      ? fixed.cols
      : inst.opened && inst.term.cols > 0
        ? Math.max(MIN_AUTO_TERM_COLS, inst.term.cols)
        : 120;
    const rows = fixed
      ? fixed.rows
      : inst.opened && inst.term.rows > 0
        ? Math.max(MIN_AUTO_TERM_ROWS, inst.term.rows)
        : 40;

    try {
      const res = isLocalTerminalHostId(inst.hostId)
        ? await api.createLocalSession(cols, rows)
        : await api.createSession(inst.hostId, cols, rows);
      if (
        this.instances.get(panelId) !== inst ||
        inst.connectSeq !== expectedSeq ||
        inst.intentionalClose ||
        inst.autoReconnectSuppressed
      ) {
        void api.deleteSession(res.session_id).catch(() => {});
        return;
      }

      inst.serverTerminated = false;
      inst.autoReconnectAttempt = 0;
      inst.autoReconnectNoticePrinted = false;
      inst.autoReconnectSuppressed = false;
      if (inst.opened) {
        inst.term.writeln("\r\n\x1b[32m--- 已重新連線 ---\x1b[0m\r\n");
      }

      inst.sessionId = res.session_id;
      useTerminalStore.getState().updatePanel(panelId, {
        sessionId: res.session_id,
        banner: res.remote_banner,
        errorMessage: "",
        autoReconnectActive: false,
        autoReconnectAttempt: 0,
        autoReconnectNextAt: null,
      });
      this.openWebSocket(inst, res.session_id, false);
      inst.lastSentCols = cols;
      inst.lastSentRows = rows;
    } catch (err) {
      if (
        this.instances.get(panelId) !== inst ||
        inst.connectSeq !== expectedSeq ||
        inst.intentionalClose ||
        inst.autoReconnectSuppressed
      ) {
        return;
      }
      const msg = err instanceof Error ? err.message : "建立連線失敗";
      if (isRetryableSessionError(err)) {
        this.scheduleRemoteAutoReconnect(inst, "error", msg);
      } else {
        inst.serverTerminated = true;
        useTerminalStore.getState().updatePanel(panelId, {
          status: "error",
          errorMessage: msg,
          autoReconnectActive: false,
          autoReconnectAttempt: 0,
          autoReconnectNextAt: null,
        });
      }
    }
  }

  private openWebSocket(
    inst: TerminalInstance,
    sessionId: string,
    isReattach: boolean
  ) {
    inst.lastSentCols = 0;
    inst.lastSentRows = 0;
    const ws = Stream("terminal") as unknown as WebSocket;
    ws.binaryType = "arraybuffer";
    inst.ws = ws;
    inst.expectReplayReset = isReattach;
    let wsOpened = false;
    let gotServerFrame = false;

    ws.onopen = () => {
      wsOpened = true;
      inst.retryAttempt = 0;
      inst.retryStartedAt = 0;
      // The terminal stream name is fixed; the first control frame binds it to
      // this SSH session. WailsSocket.send throws while CONNECTING, so this
      // must run in onopen and before fitAndSync sends its resize frame.
      ws.send(encodeTerminalControl({ type: "attach", session_id: sessionId }));
      this.startPing(inst);
      this.fitAndSync(inst.panelId, isReattach);
    };

    ws.onmessage = (ev: MessageEvent) => {
      gotServerFrame = true;
      inst.isInitialReattach = false;

      if (typeof ev.data === "string") {
        this.handleServerControlMessage(inst, ev.data);
        return;
      }
      if (!(ev.data instanceof ArrayBuffer)) return;
      const bytes = new Uint8Array(ev.data);
      if (bytes.length === 0) return;
      const kind = bytes[0];
      const payload = bytes.subarray(1);
      if (kind === TERMINAL_FRAME_DATA) {
        if (inst.expectReplayReset) {
          inst.term.reset();
          inst.expectReplayReset = false;
        }
        inst.term.write(payload);
        return;
      }
      if (kind === TERMINAL_FRAME_CONTROL) {
        const control = decodeTerminalControl(bytes);
        if (control) {
          this.handleServerControlMessage(inst, JSON.stringify(control));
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

  private handleServerControlMessage(
    inst: TerminalInstance,
    raw: string
  ): void {
    try {
      const msg = JSON.parse(raw) as ServerControlMsg;
      if (msg.type === "status") {
        if (msg.state === "active") {
          inst.autoReconnectAttempt = 0;
          inst.autoReconnectNoticePrinted = false;
          inst.autoReconnectSuppressed = false;
          useTerminalStore.getState().updatePanel(inst.panelId, {
            status: "active",
            banner: msg.banner ?? "",
            errorMessage: "",
            autoReconnectActive: false,
            autoReconnectAttempt: 0,
            autoReconnectNextAt: null,
          });
          if (
            useTerminalStore.getState().activePanelId === inst.panelId &&
            !isLocalTerminalHostId(inst.hostId)
          ) {
            useSftpStore.getState().onTerminalConnected(inst.hostId);
          }
        } else if (msg.state === "disconnected") {
          inst.serverTerminated = true;
          this.stopPing(inst);
          this.closeSocketOnly(inst);
          const discMsg = isLocalTerminalHostId(inst.hostId)
            ? "本機終端已結束"
            : "遠端終端連線已結束";
          if (
            isRetryableSshDisconnect(msg.reason, msg.retryable, "disconnected")
          ) {
            this.scheduleRemoteAutoReconnect(inst, "disconnected", discMsg);
          } else {
            useTerminalStore.getState().updatePanel(inst.panelId, {
              status: "disconnected",
              errorMessage: discMsg,
              autoReconnectActive: false,
              autoReconnectNextAt: null,
            });
          }
        }
      } else if (msg.type === "error") {
        inst.serverTerminated = true;
        this.stopPing(inst);
        this.closeSocketOnly(inst);
        const errMsg =
          msg.message ||
          (isLocalTerminalHostId(inst.hostId) ? "本機終端已結束" : "SSH 連線中斷");
        if (isRetryableSshDisconnect(msg.reason, msg.retryable, "error")) {
          this.scheduleRemoteAutoReconnect(inst, "error", errMsg);
        } else {
          useTerminalStore.getState().updatePanel(inst.panelId, {
            status: "error",
            errorMessage: errMsg,
            autoReconnectActive: false,
            autoReconnectNextAt: null,
          });
        }
      }
    } catch {
      // Ignore malformed control frame.
    }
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
      this.scheduleRemoteAutoReconnect(
        inst,
        "disconnected",
        "連線逾時（超過 60 秒保留期限），嘗試重新建立 SSH 連線"
      );
      return;
    }

    const delayMs = Math.min(1000 * Math.pow(2, inst.retryAttempt), 4000);
    inst.retryAttempt += 1;

    useTerminalStore.getState().updatePanel(inst.panelId, {
      status: "detached",
      errorMessage: `終端串流中斷，正在嘗試重連 (#${inst.retryAttempt})…`,
    });

    inst.retryTimer = window.setTimeout(() => {
      if (!this.instances.has(inst.panelId) || inst.intentionalClose || !inst.sessionId) {
        return;
      }
      this.openWebSocket(inst, inst.sessionId, true);
    }, delayMs);
  }

  private ensureOpened(inst: TerminalInstance): boolean {
    if (inst.opened) {
      return true;
    }
    if (
      !inst.root.isConnected ||
      inst.root.clientWidth <= 0 ||
      inst.root.clientHeight <= 0 ||
      inst.stage.clientWidth <= 0 ||
      inst.stage.clientHeight <= 0
    ) {
      return false;
    }

    inst.term.open(inst.stage);
    inst.opened = true;

    // Capture baseline cell metrics at full preferred fontSize before any compact pane scaling,
    // and compensate mouse coordinates when CSS transform scale < 1 is active.
    this.syncDomRendererMetrics(inst, false);
    const core = (inst.term as unknown as {
      _core?: {
        _renderService?: {
          dimensions?: {
            css?: { cell?: { width?: number; height?: number } };
          };
        };
        _mouseService?: {
          getCoords?: (
            event: { clientX: number; clientY: number },
            element: HTMLElement,
            cols: number,
            rows: number,
            isSelection?: boolean
          ) => [number, number] | undefined;
          getMouseReportCoords?: (
            event: { clientX: number; clientY: number },
            element: HTMLElement
          ) => { col: number; row: number; x: number; y: number } | undefined;
        };
      };
    })._core;
    const baseFs = inst.term.options.fontSize || this.fontSize || DEFAULT_TERM_FONT_SIZE;
    const cellCss = core?._renderService?.dimensions?.css?.cell;
    if (cellCss?.width && cellCss.width > 0 && cellCss?.height && cellCss.height > 0 && baseFs > 0) {
      inst.baseCellWidthPerPx = cellCss.width / baseFs;
      inst.baseCellHeightPerPx = cellCss.height / baseFs;
    }

    const mouseService = core?._mouseService;
    if (mouseService) {
      const compensateEvent = (
        ev: { clientX: number; clientY: number },
        element: HTMLElement
      ): { clientX: number; clientY: number } => {
        const scale = inst.displayScale;
        if (!(scale > 0 && scale < 1)) {
          return ev;
        }
        const rect = element.getBoundingClientRect();
        return {
          clientX: rect.left + (ev.clientX - rect.left) / scale,
          clientY: rect.top + (ev.clientY - rect.top) / scale,
        };
      };
      const origGetCoords = mouseService.getCoords?.bind(mouseService);
      if (origGetCoords) {
        mouseService.getCoords = (event, element, cols, rows, isSelection) =>
          origGetCoords(compensateEvent(event, element), element, cols, rows, isSelection);
      }
      const origGetReportCoords = mouseService.getMouseReportCoords?.bind(mouseService);
      if (origGetReportCoords) {
        mouseService.getMouseReportCoords = (event, element) =>
          origGetReportCoords(compensateEvent(event, element), element);
      }
    }

    return true;
  }

  attachDom(
    panelId: string,
    hostEl: HTMLElement,
    onToggleSearch?: () => void
  ) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    inst.onToggleSearch = onToggleSearch;
    const wasDetached = inst.root.parentElement !== hostEl;
    if (wasDetached) {
      hostEl.appendChild(inst.root);
    }
    this.fitAndSync(panelId);
    if (wasDetached && inst.opened && this.isInstanceVisible(inst)) {
      this.syncDomRendererMetrics(inst, true);
      inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
    } else {
      this.syncViewportScroll(inst);
    }
    this.scheduleVisibilitySync(panelId, inst, {
      expectedHostEl: hostEl,
      focus: true,
    });
  }

  refreshVisible(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    this.scheduleVisibilitySync(panelId, inst);
  }

  detachDom(panelId: string, hostEl: HTMLElement) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    this.cancelVisibilityRaf(inst);
    if (inst.root.parentElement === hostEl) {
      hostEl.removeChild(inst.root);
    }
  }

  fitAllVisible() {
    for (const id of this.instances.keys()) {
      this.fitAndSync(id);
    }
  }

  setSizeMode(panelId: string, mode: TerminalSizeMode) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    inst.sizeMode = mode;
    inst.root.classList.toggle("xterm-mount-root--fixed", parseFixedSizeMode(mode) !== null);
    useTerminalStore.getState().updatePanel(panelId, { sizeMode: mode });
    if (inst.hostId) {
      void useSettingsStore.getState().setHostSizeMode(inst.hostId, mode);
    }
    this.fitAndSync(panelId, true);
    if (inst.opened) {
      this.syncDomRendererMetrics(inst, true);
      inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
      inst.term.focus();
    }
  }

  forceResyncAndRedraw(panelId: string) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    inst.baseCellWidthPerPx = 0;
    inst.baseCellHeightPerPx = 0;
    inst.lastFitKey = "";
    this.syncDomRendererMetrics(inst, true);
    this.fitAndSync(panelId, true);
    if (inst.opened && this.isInstanceVisible(inst)) {
      this.syncDomRendererMetrics(inst, true);
      inst.term.refresh(0, Math.max(0, inst.term.rows - 1));
    }
    if (
      inst.ws &&
      inst.ws.readyState === WebSocket.OPEN &&
      inst.term.cols > 2 &&
      inst.term.rows > 0
    ) {
      if (inst.nudgeTimer !== null) {
        window.clearTimeout(inst.nudgeTimer);
        inst.nudgeTimer = null;
      }
      const targetCols = inst.term.cols;
      const targetRows = inst.term.rows;
      sendTerminalControl(inst.ws, {
        type: "resize",
        cols: targetCols - 1,
        rows: targetRows,
      });
      inst.nudgeTimer = window.setTimeout(() => {
        inst.nudgeTimer = null;
        if (this.instances.get(panelId) !== inst) return;
        if (inst.ws && inst.ws.readyState === WebSocket.OPEN) {
          sendTerminalControl(inst.ws, {
            type: "resize",
            cols: targetCols,
            rows: targetRows,
          });
          inst.lastSentCols = targetCols;
          inst.lastSentRows = targetRows;
        }
      }, 40);
    }
    if (inst.opened) {
      inst.term.focus();
    }
  }

  fitAndSync(panelId: string, force = false) {
    const inst = this.instances.get(panelId);
    if (!inst) return;
    if (!force && this.isRestoreSettling()) {
      // Coalesce fits triggered during a native window restore; the timer
      // performs a single fit at the final size.
      return;
    }
    if (!inst.root.isConnected || inst.root.clientWidth <= 0 || inst.root.clientHeight <= 0) {
      return;
    }
    if (!this.ensureOpened(inst)) {
      return;
    }

    const { availableWidth, availableHeight } = this.getAvailableBounds(inst);
    if (availableWidth <= 0 || availableHeight <= 0) {
      return;
    }

    const fitKey = `${availableWidth}x${availableHeight}|${inst.sizeMode}|${this.fontSize}`;
    if (!force && inst.lastFitKey === fitKey && inst.term.cols > 0 && inst.term.rows > 0) {
      this.syncViewportScroll(inst);
      const wsOpen = Boolean(inst.ws && inst.ws.readyState === WebSocket.OPEN);
      if (
        shouldSendPtyResize({
          wsOpen,
          cols: inst.term.cols,
          rows: inst.term.rows,
          lastSentCols: inst.lastSentCols,
          lastSentRows: inst.lastSentRows,
          force: false,
        })
      ) {
        sendTerminalControl(inst.ws, {
          type: "resize",
          cols: inst.term.cols,
          rows: inst.term.rows,
        });
        inst.lastSentCols = inst.term.cols;
        inst.lastSentRows = inst.term.rows;
      }
      return;
    }

    this.resetStageTransform(inst);

    const core = (inst.term as unknown as {
      _core?: {
        _renderService?: {
          dimensions?: {
            css?: {
              cell?: { width?: number; height?: number };
              canvas?: { width?: number; height?: number };
            };
          };
        };
        viewport?: { scrollBarWidth?: number };
      };
    })._core;

    let fontSizeChanged = false;
    if (inst.baseCellWidthPerPx <= 0 || inst.baseCellHeightPerPx <= 0) {
      if (inst.term.options.fontSize !== this.fontSize) {
        inst.term.options.fontSize = this.fontSize;
        fontSizeChanged = true;
      }
      this.syncDomRendererMetrics(inst, fontSizeChanged);
      const baseCell = core?._renderService?.dimensions?.css?.cell;
      if (
        baseCell?.width &&
        baseCell.width > 0 &&
        baseCell?.height &&
        baseCell.height > 0 &&
        this.fontSize > 0
      ) {
        inst.baseCellWidthPerPx = baseCell.width / this.fontSize;
        inst.baseCellHeightPerPx = baseCell.height / this.fontSize;
      }
    }

    let cellCss = core?._renderService?.dimensions?.css?.cell;
    if (!cellCss?.width || !cellCss?.height) {
      this.syncDomRendererMetrics(inst, false);
      cellCss = core?._renderService?.dimensions?.css?.cell;
    }

    const currentFs =
      inst.term.options.fontSize || this.fontSize || DEFAULT_TERM_FONT_SIZE;
    const cellWidthPerPx =
      inst.baseCellWidthPerPx > 0
        ? inst.baseCellWidthPerPx
        : cellCss?.width && cellCss.width > 0 && currentFs > 0
          ? cellCss.width / currentFs
          : 0.6;
    const cellHeightPerPx =
      inst.baseCellHeightPerPx > 0
        ? inst.baseCellHeightPerPx
        : cellCss?.height && cellCss.height > 0 && currentFs > 0
          ? cellCss.height / currentFs
          : 1.2;
    const scrollbarWidth =
      inst.term.options.scrollback === 0
        ? 0
        : (core?.viewport?.scrollBarWidth ?? 6);

    const fixed = parseFixedSizeMode(inst.sizeMode);
    let autoScaled = false;

    if (fixed) {
      if (inst.term.cols !== fixed.cols || inst.term.rows !== fixed.rows) {
        inst.term.resize(fixed.cols, fixed.rows);
      }

      const nextFontSize = computeFixedFontSize({
        availableWidth,
        availableHeight,
        targetCols: fixed.cols,
        targetRows: fixed.rows,
        cellWidthPerPx,
        cellHeightPerPx,
        scrollbarWidth,
        maxFontSize: this.fontSize,
        minFontSize: MIN_FIXED_TERM_FONT_SIZE,
        step: TERMINAL_FONT_SIZE_STEP,
      });

      let appliedFs =
        inst.baseCellWidthPerPx > 0 || nextFontSize < this.fontSize - 1
          ? nextFontSize
          : this.fontSize;
      if (inst.term.options.fontSize !== appliedFs) {
        inst.term.options.fontSize = appliedFs;
        fontSizeChanged = true;
      }
      this.syncDomRendererMetrics(inst, fontSizeChanged);

      while (appliedFs > MIN_FIXED_TERM_FONT_SIZE) {
        const canvasCss = core?._renderService?.dimensions?.css?.canvas;
        if (
          !canvasCss?.width ||
          !canvasCss?.height ||
          !shouldStepDownFixedFontSize({
            currentFontSize: appliedFs,
            minFontSize: MIN_FIXED_TERM_FONT_SIZE,
            canvasCssWidth: canvasCss.width,
            canvasCssHeight: canvasCss.height,
            scrollbarWidth,
            availableWidth,
            availableHeight,
          })
        ) {
          break;
        }
        appliedFs = Math.max(
          MIN_FIXED_TERM_FONT_SIZE,
          Math.round((appliedFs - TERMINAL_FONT_SIZE_STEP) * 1000) / 1000
        );
        inst.term.options.fontSize = appliedFs;
        fontSizeChanged = true;
        this.syncDomRendererMetrics(inst, true);
      }

      cellCss = core?._renderService?.dimensions?.css?.cell;
      if (
        appliedFs === this.fontSize &&
        cellCss?.width &&
        cellCss.width > 0 &&
        cellCss?.height &&
        cellCss.height > 0
      ) {
        inst.baseCellWidthPerPx = cellCss.width / appliedFs;
        inst.baseCellHeightPerPx = cellCss.height / appliedFs;
      }

      const canvasCss = core?._renderService?.dimensions?.css?.canvas;
      const measuredCanvasWidth =
        canvasCss?.width && canvasCss.width > 0
          ? canvasCss.width
          : fixed.cols * (cellCss?.width || appliedFs * cellWidthPerPx);
      const measuredCanvasHeight =
        canvasCss?.height && canvasCss.height > 0
          ? canvasCss.height
          : fixed.rows * (cellCss?.height || appliedFs * cellHeightPerPx);

      const scaleResult = computeProportionalDisplayScale({
        availableWidth,
        availableHeight,
        canvasCssWidth: measuredCanvasWidth,
        canvasCssHeight: measuredCanvasHeight,
        scrollbarWidth,
      });
      if (scaleResult.scaled) {
        this.applyStageScale(
          inst,
          scaleResult.stageWidth,
          scaleResult.stageHeight,
          scaleResult.scale
        );
      } else {
        this.resetStageTransform(inst);
      }
      autoScaled = appliedFs < this.fontSize || scaleResult.scaled;
    } else {
      const nextFontSize = computeFixedFontSize({
        availableWidth,
        availableHeight,
        targetCols: MIN_AUTO_TERM_COLS,
        targetRows: MIN_AUTO_TERM_ROWS,
        cellWidthPerPx,
        cellHeightPerPx,
        scrollbarWidth,
        maxFontSize: this.fontSize,
        minFontSize: MIN_FIXED_TERM_FONT_SIZE,
        step: TERMINAL_FONT_SIZE_STEP,
      });

      let appliedFs =
        inst.baseCellWidthPerPx > 0 || nextFontSize < this.fontSize - 1
          ? nextFontSize
          : this.fontSize;
      if (inst.term.options.fontSize !== appliedFs) {
        inst.term.options.fontSize = appliedFs;
        fontSizeChanged = true;
      }
      this.syncDomRendererMetrics(inst, fontSizeChanged);

      cellCss = core?._renderService?.dimensions?.css?.cell;
      let grid = computeAutoGridDimensions({
        availableWidth,
        availableHeight,
        cellWidth: cellCss?.width || appliedFs * cellWidthPerPx,
        cellHeight: cellCss?.height || appliedFs * cellHeightPerPx,
        scrollbarWidth,
        minCols: MIN_AUTO_TERM_COLS,
        minRows: MIN_AUTO_TERM_ROWS,
      });

      while (appliedFs > MIN_FIXED_TERM_FONT_SIZE && !grid.meetsMinimum) {
        appliedFs = Math.max(
          MIN_FIXED_TERM_FONT_SIZE,
          Math.round((appliedFs - TERMINAL_FONT_SIZE_STEP) * 1000) / 1000
        );
        inst.term.options.fontSize = appliedFs;
        fontSizeChanged = true;
        this.syncDomRendererMetrics(inst, true);
        cellCss = core?._renderService?.dimensions?.css?.cell;
        grid = computeAutoGridDimensions({
          availableWidth,
          availableHeight,
          cellWidth: cellCss?.width || appliedFs * cellWidthPerPx,
          cellHeight: cellCss?.height || appliedFs * cellHeightPerPx,
          scrollbarWidth,
          minCols: MIN_AUTO_TERM_COLS,
          minRows: MIN_AUTO_TERM_ROWS,
        });
      }

      if (
        appliedFs === this.fontSize &&
        cellCss?.width &&
        cellCss.width > 0 &&
        cellCss?.height &&
        cellCss.height > 0
      ) {
        inst.baseCellWidthPerPx = cellCss.width / appliedFs;
        inst.baseCellHeightPerPx = cellCss.height / appliedFs;
      }

      if (inst.term.cols !== grid.cols || inst.term.rows !== grid.rows) {
        inst.term.resize(grid.cols, grid.rows);
      }
      this.syncDomRendererMetrics(inst, fontSizeChanged);

      cellCss = core?._renderService?.dimensions?.css?.cell;
      const canvasCss = core?._renderService?.dimensions?.css?.canvas;
      const measuredCanvasWidth =
        canvasCss?.width && canvasCss.width > 0
          ? canvasCss.width
          : grid.cols * (cellCss?.width || appliedFs * cellWidthPerPx);
      const measuredCanvasHeight =
        canvasCss?.height && canvasCss.height > 0
          ? canvasCss.height
          : grid.rows * (cellCss?.height || appliedFs * cellHeightPerPx);

      const scaleResult = computeProportionalDisplayScale({
        availableWidth,
        availableHeight,
        canvasCssWidth: measuredCanvasWidth,
        canvasCssHeight: measuredCanvasHeight,
        scrollbarWidth,
      });
      if (scaleResult.scaled) {
        this.applyStageScale(
          inst,
          scaleResult.stageWidth,
          scaleResult.stageHeight,
          scaleResult.scale
        );
      } else {
        this.resetStageTransform(inst);
      }
      autoScaled = appliedFs < this.fontSize || scaleResult.scaled;
    }

    // Re-sync Viewport scrollArea and DOM scrollTop AFTER final applyStageScale/resetStageTransform
    // so .xterm-viewport.offsetHeight matches the final stage size.
    this.syncViewportScroll(inst);

    inst.lastFitKey = fitKey;

    inst.resolveDomReady?.();
    inst.resolveDomReady = null;

    const cols = inst.term.cols;
    const rows = inst.term.rows;
    if (cols <= 0 || rows <= 0) return;

    const meta = useTerminalStore.getState().panels[panelId];
    if (
      meta &&
      (meta.cols !== cols ||
        meta.rows !== rows ||
        Boolean(meta.autoScaled) !== autoScaled)
    ) {
      useTerminalStore.getState().updatePanel(panelId, { cols, rows, autoScaled });
    }

    const wsOpen = Boolean(inst.ws && inst.ws.readyState === WebSocket.OPEN);
    if (
      shouldSendPtyResize({
        wsOpen,
        cols,
        rows,
        lastSentCols: inst.lastSentCols,
        lastSentRows: inst.lastSentRows,
        force,
      })
    ) {
      sendTerminalControl(inst.ws, { type: "resize", cols, rows });
      inst.lastSentCols = cols;
      inst.lastSentRows = rows;
    }
  }

  focus(panelId: string) {
    this.instances.get(panelId)?.term.focus();
  }

  setSelectionMode(panelId: string, enabled: boolean) {
    const inst = this.instances.get(panelId);
    if (!inst?.mouseGuard) return;
    if (!inst.mouseGuard.setSuppressed(enabled)) return;
    this.showPanelNotice(
      panelId,
      enabled
        ? "已停用程式的滑鼠回報，拖曳即可選取文字。"
        : "已還原程式的滑鼠操作。",
      3000
    );
    this.focus(panelId);
  }

  private isMouseCaptured(inst: TerminalInstance): boolean {
    return Boolean(
      inst.mouseGuard &&
        inst.mouseGuard.requestedProtocol !== "NONE" &&
        !inst.mouseGuard.suppressed
    );
  }

  private showPanelNotice(panelId: string, text: string, durationMs = 4500) {
    const store = useTerminalStore.getState();
    if (!store.panels[panelId]) return;
    store.updatePanel(panelId, { notice: text });
    const existing = this.noticeTimers.get(panelId);
    if (existing !== undefined) {
      window.clearTimeout(existing);
    }
    const timer = window.setTimeout(() => {
      this.noticeTimers.delete(panelId);
      const current = useTerminalStore.getState().panels[panelId];
      if (current?.notice === text) {
        useTerminalStore.getState().updatePanel(panelId, { notice: undefined });
      }
    }, durationMs);
    this.noticeTimers.set(panelId, timer);
  }

  toggleSearch(panelId: string) {
    this.instances.get(panelId)?.onToggleSearch?.();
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

  private teardownLocalPanel(panelId: string, deleteRemoteSession: boolean) {
    const inst = this.instances.get(panelId);
    if (!inst) return;

    inst.connectSeq += 1;
    inst.intentionalClose = true;
    inst.resolveDomReady?.();
    inst.resolveDomReady = null;
    this.cancelVisibilityRaf(inst);
    this.clearTimers(inst);
    this.closeSocketOnly(inst);
    const noticeTimer = this.noticeTimers.get(panelId);
    if (noticeTimer !== undefined) {
      window.clearTimeout(noticeTimer);
      this.noticeTimers.delete(panelId);
    }
    inst.mouseGuard?.dispose();

    if (deleteRemoteSession && inst.sessionId) {
      void api.deleteSession(inst.sessionId).catch(() => {});
    }

    inst.term.dispose();
    inst.root.remove();
    this.instances.delete(panelId);
    useTerminalStore.getState().removePanel(panelId);
    useBroadcastStore.getState().removePanel(panelId);
    if (this.instances.size === 0) {
      useBroadcastStore.getState().setMode("off");
    }
  }

  releaseLocalPanel(panelId: string) {
    this.teardownLocalPanel(panelId, false);
  }

  disposePanel(panelId: string) {
    this.teardownLocalPanel(panelId, true);
  }

  private startPing(inst: TerminalInstance) {
    this.stopPing(inst);
    inst.pingTimer = window.setInterval(() => {
      if (inst.ws && inst.ws.readyState === WebSocket.OPEN) {
        sendTerminalControl(inst.ws, { type: "ping" });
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
    if (inst.autoReconnectTimer !== null) {
      window.clearTimeout(inst.autoReconnectTimer);
      inst.autoReconnectTimer = null;
    }
    if (inst.nudgeTimer !== null) {
      window.clearTimeout(inst.nudgeTimer);
      inst.nudgeTimer = null;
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
