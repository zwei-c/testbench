export type TerminalSizeMode = "auto" | "80x24" | "80x25" | "100x31" | "132x43";

export interface TerminalSizePreset {
  mode: TerminalSizeMode;
  label: string;
  shortLabel: string;
  description: string;
  cols: number | null;
  rows: number | null;
}

export const MIN_AUTO_TERM_COLS = 80;
export const MIN_AUTO_TERM_ROWS = 24;
export const TERMINAL_FONT_SIZE_STEP = 0.5;

export const TERMINAL_SIZE_PRESETS: readonly TerminalSizePreset[] = [
  {
    mode: "auto",
    label: "自動適應視窗",
    shortLabel: "自動",
    description: "隨窗格自動調整並同步遠端 PTY（小窗格自動等比例縮放，維持至少 80×24）",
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
  step?: number;
}

/**
 * Finds the largest font size within [minFontSize, maxFontSize] (stepping by `step`)
 * so that a fixed targetCols x targetRows grid fits inside the available pixel bounds.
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
  step = 1,
}: ComputeFixedFontSizeParams): number {
  const safeStep = Number.isFinite(step) && step > 0 ? step : 1;
  const safeMax =
    Number.isFinite(maxFontSize) && maxFontSize > 0
      ? safeStep >= 1
        ? Math.round(maxFontSize)
        : maxFontSize
      : 14;
  const safeMin =
    Number.isFinite(minFontSize) && minFontSize > 0
      ? safeStep >= 1
        ? Math.round(minFontSize)
        : minFontSize
      : 8;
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
  const maxTicks = Math.floor(safeMax / safeStep);
  const minTicks = Math.ceil(minFs / safeStep);
  for (let tick = maxTicks; tick >= minTicks; tick--) {
    const fs = Math.round(tick * safeStep * 1000) / 1000;
    const neededWidth = Math.ceil(targetCols * cellWidthPerPx * fs) + effectiveScrollbar;
    const neededHeight = Math.ceil(targetRows * cellHeightPerPx * fs);
    if (neededWidth <= availableWidth && neededHeight <= availableHeight) {
      return fs;
    }
  }

  return minFs;
}

export interface ComputeAutoGridDimensionsParams {
  availableWidth: number;
  availableHeight: number;
  cellWidth: number;
  cellHeight: number;
  scrollbarWidth?: number;
  minCols?: number;
  minRows?: number;
}

export interface AutoGridDimensions {
  fittedCols: number;
  fittedRows: number;
  cols: number;
  rows: number;
  meetsMinimum: boolean;
}

/**
 * Computes auto-fit terminal grid dimensions while guaranteeing at least minCols x minRows
 * (80x24 by default) are always allocated for SOL / console compatibility.
 */
export function computeAutoGridDimensions({
  availableWidth,
  availableHeight,
  cellWidth,
  cellHeight,
  scrollbarWidth = 0,
  minCols = MIN_AUTO_TERM_COLS,
  minRows = MIN_AUTO_TERM_ROWS,
}: ComputeAutoGridDimensionsParams): AutoGridDimensions {
  const safeMinCols =
    Number.isFinite(minCols) && minCols > 0 ? Math.floor(minCols) : MIN_AUTO_TERM_COLS;
  const safeMinRows =
    Number.isFinite(minRows) && minRows > 0 ? Math.floor(minRows) : MIN_AUTO_TERM_ROWS;

  if (
    !Number.isFinite(availableWidth) ||
    !Number.isFinite(availableHeight) ||
    !Number.isFinite(cellWidth) ||
    !Number.isFinite(cellHeight) ||
    !Number.isFinite(scrollbarWidth) ||
    availableWidth <= 0 ||
    availableHeight <= 0 ||
    cellWidth <= 0 ||
    cellHeight <= 0
  ) {
    return {
      fittedCols: safeMinCols,
      fittedRows: safeMinRows,
      cols: safeMinCols,
      rows: safeMinRows,
      meetsMinimum: true,
    };
  }

  const usableWidth = Math.max(0, availableWidth - Math.max(0, scrollbarWidth));
  const fittedCols = Math.max(2, Math.floor(usableWidth / cellWidth));
  const fittedRows = Math.max(1, Math.floor(availableHeight / cellHeight));
  return {
    fittedCols,
    fittedRows,
    cols: Math.max(safeMinCols, fittedCols),
    rows: Math.max(safeMinRows, fittedRows),
    meetsMinimum: fittedCols >= safeMinCols && fittedRows >= safeMinRows,
  };
}

export interface ComputeProportionalDisplayScaleParams {
  availableWidth: number;
  availableHeight: number;
  canvasCssWidth: number;
  canvasCssHeight: number;
  scrollbarWidth?: number;
}

export interface ProportionalDisplayScaleResult {
  scale: number;
  stageWidth: number;
  stageHeight: number;
  scaled: boolean;
}

/**
 * Computes a uniform CSS transform scale when even the minimum font size produces a canvas
 * larger than the available pane bounds, preventing clipping and outer scrollbars.
 */
export function computeProportionalDisplayScale({
  availableWidth,
  availableHeight,
  canvasCssWidth,
  canvasCssHeight,
  scrollbarWidth = 0,
}: ComputeProportionalDisplayScaleParams): ProportionalDisplayScaleResult {
  const effectiveScrollbar = Number.isFinite(scrollbarWidth)
    ? Math.max(0, scrollbarWidth)
    : 0;
  if (
    !Number.isFinite(canvasCssWidth) ||
    !Number.isFinite(canvasCssHeight) ||
    canvasCssWidth <= 0 ||
    canvasCssHeight <= 0
  ) {
    return { scale: 1, stageWidth: 0, stageHeight: 0, scaled: false };
  }

  const neededWidth = canvasCssWidth + effectiveScrollbar;
  const neededHeight = canvasCssHeight;
  if (
    !Number.isFinite(availableWidth) ||
    !Number.isFinite(availableHeight) ||
    availableWidth <= 0 ||
    availableHeight <= 0 ||
    (neededWidth <= availableWidth + 0.5 && neededHeight <= availableHeight + 0.5)
  ) {
    return {
      scale: 1,
      stageWidth: Math.max(0, Math.ceil(neededWidth)),
      stageHeight: Math.max(0, Math.ceil(neededHeight)),
      scaled: false,
    };
  }

  const rawScale = Math.min(availableWidth / neededWidth, availableHeight / neededHeight);
  const scale = Math.max(0.1, Math.min(1, Math.floor(rawScale * 1000) / 1000));
  return {
    scale,
    stageWidth: Math.ceil(neededWidth),
    stageHeight: Math.ceil(neededHeight),
    scaled: scale < 1,
  };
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
