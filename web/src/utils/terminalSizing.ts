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
