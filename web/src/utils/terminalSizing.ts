export type TerminalSizeMode = "auto" | "80x24" | "80x25" | "100x31" | "132x43";

export interface TerminalSizePreset {
  mode: TerminalSizeMode;
  label: string;
  shortLabel: string;
  description: string;
  cols: number | null;
  rows: number | null;
}

export const TERMINAL_SIZE_PRESETS: readonly TerminalSizePreset[] = [
  {
    mode: "auto",
    label: "自動適應視窗",
    shortLabel: "自動",
    description: "隨分割窗格自動調整欄列並同步遠端 PTY",
    cols: null,
    rows: null,
  },
  {
    mode: "80x24",
    label: "SOL 80×24",
    shortLabel: "SOL 80×24",
    description: "標準序列主控台 / IPMI SOL / ttyS0",
    cols: 80,
    rows: 24,
  },
  {
    mode: "80x25",
    label: "SOL 80×25",
    shortLabel: "SOL 80×25",
    description: "BIOS / UEFI 文字介面常用",
    cols: 80,
    rows: 25,
  },
  {
    mode: "100x31",
    label: "SOL 100×31",
    shortLabel: "SOL 100×31",
    description: "寬版 UEFI / 高解析度序列畫面",
    cols: 100,
    rows: 31,
  },
  {
    mode: "132x43",
    label: "寬螢幕 132×43",
    shortLabel: "132×43",
    description: "固定寬版終端配置",
    cols: 132,
    rows: 43,
  },
];

export function parseFixedSizeMode(
  mode: TerminalSizeMode
): { cols: number; rows: number } | null {
  const preset = TERMINAL_SIZE_PRESETS.find((p) => p.mode === mode);
  if (!preset || preset.cols === null || preset.rows === null) {
    return null;
  }
  return { cols: preset.cols, rows: preset.rows };
}

export interface ComputeFixedFontSizeParams {
  availableWidth: number;
  availableHeight: number;
  targetCols: number;
  targetRows: number;
  cellWidthPerPx: number;
  cellHeightPerPx: number;
  scrollbarWidth?: number;
  maxFontSize: number;
  minFontSize?: number;
}

/**
 * Finds the largest integer font size within [minFontSize, maxFontSize] so that
 * a fixed targetCols x targetRows grid fits inside the available pixel bounds.
 */
export function computeFixedFontSize({
  availableWidth,
  availableHeight,
  targetCols,
  targetRows,
  cellWidthPerPx,
  cellHeightPerPx,
  scrollbarWidth = 0,
  maxFontSize,
  minFontSize = 8,
}: ComputeFixedFontSizeParams): number {
  const safeMax = Number.isFinite(maxFontSize) && maxFontSize > 0 ? Math.round(maxFontSize) : 14;
  const safeMin = Number.isFinite(minFontSize) && minFontSize > 0 ? Math.round(minFontSize) : 8;
  const minFs = Math.min(safeMin, safeMax);

  if (
    !Number.isFinite(availableWidth) ||
    !Number.isFinite(availableHeight) ||
    !Number.isFinite(targetCols) ||
    !Number.isFinite(targetRows) ||
    !Number.isFinite(cellWidthPerPx) ||
    !Number.isFinite(cellHeightPerPx) ||
    !Number.isFinite(scrollbarWidth) ||
    availableWidth <= 0 ||
    availableHeight <= 0 ||
    targetCols <= 0 ||
    targetRows <= 0 ||
    cellWidthPerPx <= 0 ||
    cellHeightPerPx <= 0
  ) {
    return safeMax;
  }

  const effectiveScrollbar = Math.max(0, scrollbarWidth);
  for (let fs = safeMax; fs >= minFs; fs--) {
    const neededWidth = Math.ceil(targetCols * cellWidthPerPx * fs) + effectiveScrollbar;
    const neededHeight = Math.ceil(targetRows * cellHeightPerPx * fs);
    if (neededWidth <= availableWidth && neededHeight <= availableHeight) {
      return fs;
    }
  }

  return minFs;
}

export const MIN_FIXED_TERM_FONT_SIZE = 6;

export interface ShouldStepDownFixedFontSizeParams {
  currentFontSize: number;
  minFontSize?: number;
  canvasCssWidth: number;
  canvasCssHeight: number;
  scrollbarWidth?: number;
  availableWidth: number;
  availableHeight: number;
}

/**
 * Checks whether the measured fixed-grid terminal canvas still overflows its
 * container bounds so the caller can step the font size down by 1px.
 */
export function shouldStepDownFixedFontSize({
  currentFontSize,
  minFontSize = MIN_FIXED_TERM_FONT_SIZE,
  canvasCssWidth,
  canvasCssHeight,
  scrollbarWidth = 0,
  availableWidth,
  availableHeight,
}: ShouldStepDownFixedFontSizeParams): boolean {
  if (
    !Number.isFinite(currentFontSize) ||
    !Number.isFinite(minFontSize) ||
    !Number.isFinite(canvasCssWidth) ||
    !Number.isFinite(canvasCssHeight) ||
    !Number.isFinite(scrollbarWidth) ||
    !Number.isFinite(availableWidth) ||
    !Number.isFinite(availableHeight) ||
    currentFontSize <= minFontSize ||
    availableWidth <= 0 ||
    availableHeight <= 0 ||
    canvasCssWidth <= 0 ||
    canvasCssHeight <= 0
  ) {
    return false;
  }
  const totalWidth = canvasCssWidth + Math.max(0, scrollbarWidth);
  return totalWidth > availableWidth + 0.5 || canvasCssHeight > availableHeight + 0.5;
}

export interface ShouldSendPtyResizeParams {
  wsOpen: boolean;
  cols: number;
  rows: number;
  lastSentCols: number;
  lastSentRows: number;
  force?: boolean;
}

/**
 * Determines whether a PTY resize frame should be emitted over WebSocket.
 * Only dims actually sent on the live socket count toward lastSentCols/lastSentRows.
 */
export function isTerminalSizeMode(value: unknown): value is TerminalSizeMode {
  return (
    typeof value === "string" &&
    TERMINAL_SIZE_PRESETS.some((preset) => preset.mode === value)
  );
}

/**
 * Sanitizes a per-host terminal size mode map loaded from persisted settings,
 * retaining only valid non-empty host IDs mapped to fixed presets.
 */
export function sanitizeHostSizeModes(
  input: unknown
): Record<string, TerminalSizeMode> {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    return {};
  }
  const out: Record<string, TerminalSizeMode> = {};
  for (const [rawKey, rawVal] of Object.entries(input)) {
    const key = rawKey.trim();
    if (!key) continue;
    if (isTerminalSizeMode(rawVal) && parseFixedSizeMode(rawVal) !== null) {
      out[key] = rawVal;
    }
  }
  return out;
}

const CPR_RESPONSE_RE = /^\x1b\[\d+;\d+R$/;
const DA_RESPONSE_RE = /^\x1b\[[?>=]?[\d;]*c$/;
const DSR_STATUS_RESPONSE_RE = /^\x1b\[[03]n$/;
const OSC_COLOR_RESPONSE_RE = /^\x1b\]1[012];rgb:[^\x07\x1b]+(?:\x07|\x1b\\)$/;

/**
 * Detects xterm.js automatic replies to terminal device queries (CPR, DA, DSR, OSC color)
 * so they are never fanned out across broadcast-mode targets.
 */
export function isTerminalDeviceResponse(data: string): boolean {
  return (
    CPR_RESPONSE_RE.test(data) ||
    DA_RESPONSE_RE.test(data) ||
    DSR_STATUS_RESPONSE_RE.test(data) ||
    OSC_COLOR_RESPONSE_RE.test(data)
  );
}

export function shouldSendPtyResize({
  wsOpen,
  cols,
  rows,
  lastSentCols,
  lastSentRows,
  force = false,
}: ShouldSendPtyResizeParams): boolean {
  if (!wsOpen || cols <= 0 || rows <= 0) {
    return false;
  }
  if (force || lastSentCols <= 0 || lastSentRows <= 0) {
    return true;
  }
  return cols !== lastSentCols || rows !== lastSentRows;
}
