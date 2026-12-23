import assert from "node:assert/strict";
import test from "node:test";
import {
  MIN_AUTO_TERM_COLS,
  MIN_AUTO_TERM_ROWS,
  MIN_FIXED_TERM_FONT_SIZE,
  TERMINAL_FONT_SIZE_STEP,
  TERMINAL_SIZE_PRESETS,
  computeAutoGridDimensions,
  computeFixedFontSize,
  computeProportionalDisplayScale,
  isTerminalDeviceResponse,
  isTerminalSizeMode,
  parseFixedSizeMode,
  sanitizeHostSizeModes,
  shouldSendPtyResize,
  shouldStepDownFixedFontSize,
} from "./terminalSizing.ts";

test("TERMINAL_SIZE_PRESETS and parseFixedSizeMode map presets accurately", () => {
  assert.equal(TERMINAL_SIZE_PRESETS.length, 5);
  assert.equal(parseFixedSizeMode("auto"), null);
  assert.deepEqual(parseFixedSizeMode("80x24"), { cols: 80, rows: 24 });
  assert.deepEqual(parseFixedSizeMode("80x25"), { cols: 80, rows: 25 });
  assert.deepEqual(parseFixedSizeMode("100x31"), { cols: 100, rows: 31 });
  assert.deepEqual(parseFixedSizeMode("132x43"), { cols: 132, rows: 43 });
});

test("computeFixedFontSize keeps maxFontSize when pane is large enough and scales down in splits", () => {
  // 80 cols * 0.6 * 14 = 672px (+6px scrollbar = 678px), 24 rows * 1.2 * 14 = 403.2 -> 404px
  assert.equal(
    computeFixedFontSize({
      availableWidth: 900,
      availableHeight: 500,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
    }),
    14
  );

  // Split width 540px: 80 * 0.6 * 11 = 528 + 6 = 534 <= 540 (12 -> 576 + 6 = 582 > 540)
  assert.equal(
    computeFixedFontSize({
      availableWidth: 540,
      availableHeight: 500,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
    }),
    11
  );

  // Height-constrained split: 24 * 1.2 * 10 = 288 <= 300 (11 -> 316.8 -> 317 > 300)
  assert.equal(
    computeFixedFontSize({
      availableWidth: 900,
      availableHeight: 300,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
    }),
    10
  );
});

test("computeFixedFontSize falls back safely on tiny panes and invalid inputs", () => {
  assert.equal(
    computeFixedFontSize({
      availableWidth: 200,
      availableHeight: 120,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
      minFontSize: 8,
    }),
    8
  );

  assert.equal(
    computeFixedFontSize({
      availableWidth: 0,
      availableHeight: 400,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      maxFontSize: 16,
    }),
    16
  );

  assert.equal(
    computeFixedFontSize({
      availableWidth: Number.NaN,
      availableHeight: 400,
      targetCols: 80,
      targetRows: 24,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      maxFontSize: 15,
    }),
    15
  );
});

test("shouldStepDownFixedFontSize detects canvas overflow and respects tolerance and bounds", () => {
  // Exceeds availableWidth + 0.5 when scrollbarWidth is included
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 14,
      canvasCssWidth: 675,
      canvasCssHeight: 400,
      scrollbarWidth: 6,
      availableWidth: 680,
      availableHeight: 500,
    }),
    true
  );

  // Exceeds availableHeight + 0.5
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 14,
      canvasCssWidth: 600,
      canvasCssHeight: 401,
      scrollbarWidth: 6,
      availableWidth: 800,
      availableHeight: 400,
    }),
    true
  );

  // Within <= 0.5px floating-point tolerance on both width and height
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 14,
      canvasCssWidth: 674.5,
      canvasCssHeight: 400.5,
      scrollbarWidth: 6,
      availableWidth: 680,
      availableHeight: 400,
    }),
    false
  );

  // At default MIN_FIXED_TERM_FONT_SIZE (6) or custom minFontSize
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: MIN_FIXED_TERM_FONT_SIZE,
      canvasCssWidth: 900,
      canvasCssHeight: 600,
      scrollbarWidth: 6,
      availableWidth: 400,
      availableHeight: 300,
    }),
    false
  );
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 8,
      minFontSize: 8,
      canvasCssWidth: 900,
      canvasCssHeight: 600,
      availableWidth: 400,
      availableHeight: 300,
    }),
    false
  );

  // Non-positive or NaN inputs return false safely
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 14,
      canvasCssWidth: 0,
      canvasCssHeight: 400,
      availableWidth: 500,
      availableHeight: 300,
    }),
    false
  );
  assert.equal(
    shouldStepDownFixedFontSize({
      currentFontSize: 14,
      canvasCssWidth: Number.NaN,
      canvasCssHeight: 400,
      availableWidth: 500,
      availableHeight: 300,
    }),
    false
  );
});

test("shouldSendPtyResize prevents stale-dim suppression when socket was closed", () => {
  assert.equal(
    shouldSendPtyResize({
      wsOpen: false,
      cols: 120,
      rows: 40,
      lastSentCols: 0,
      lastSentRows: 0,
      force: true,
    }),
    false
  );

  assert.equal(
    shouldSendPtyResize({
      wsOpen: true,
      cols: 0,
      rows: 24,
      lastSentCols: 0,
      lastSentRows: 0,
      force: true,
    }),
    false
  );

  assert.equal(
    shouldSendPtyResize({
      wsOpen: true,
      cols: 80,
      rows: 24,
      lastSentCols: 0,
      lastSentRows: 0,
    }),
    true
  );

  assert.equal(
    shouldSendPtyResize({
      wsOpen: true,
      cols: 80,
      rows: 24,
      lastSentCols: 80,
      lastSentRows: 24,
    }),
    false
  );

  assert.equal(
    shouldSendPtyResize({
      wsOpen: true,
      cols: 80,
      rows: 24,
      lastSentCols: 80,
      lastSentRows: 24,
      force: true,
    }),
    true
  );

  assert.equal(
    shouldSendPtyResize({
      wsOpen: true,
      cols: 100,
      rows: 24,
      lastSentCols: 80,
      lastSentRows: 24,
    }),
    true
  );
});

test("isTerminalSizeMode and sanitizeHostSizeModes filter valid fixed host modes", () => {
  assert.equal(isTerminalSizeMode("auto"), true);
  assert.equal(isTerminalSizeMode("80x24"), true);
  assert.equal(isTerminalSizeMode("80x25"), true);
  assert.equal(isTerminalSizeMode("100x31"), true);
  assert.equal(isTerminalSizeMode("132x43"), true);
  assert.equal(isTerminalSizeMode("999x999"), false);
  assert.equal(isTerminalSizeMode(123), false);

  assert.deepEqual(sanitizeHostSizeModes(null), {});
  assert.deepEqual(sanitizeHostSizeModes(["80x24"]), {});
  assert.deepEqual(
    sanitizeHostSizeModes({
      " host-1 ": "80x24",
      "host-2": "100x31",
      "host-auto": "auto",
      "   ": "80x24",
      "host-bad": "invalid",
      "host-num": 80,
    }),
    {
      "host-1": "80x24",
      "host-2": "100x31",
    }
  );
});

test("isTerminalDeviceResponse detects terminal replies without matching normal user input", () => {
  assert.equal(isTerminalDeviceResponse("\x1b[24;80R"), true);
  assert.equal(isTerminalDeviceResponse("\x1b[?62;c"), true);
  assert.equal(isTerminalDeviceResponse("\x1b[>1;10;0c"), true);
  assert.equal(isTerminalDeviceResponse("\x1b[0n"), true);
  assert.equal(isTerminalDeviceResponse("\x1b[3n"), true);
  assert.equal(isTerminalDeviceResponse("\x1b]10;rgb:e4e4/e8e8/f0f0\x07"), true);
  assert.equal(isTerminalDeviceResponse("\x1b]11;rgb:0e0e/1111/1616\x1b\\"), true);

  assert.equal(isTerminalDeviceResponse("ls -la\r"), false);
  assert.equal(isTerminalDeviceResponse("\x1b[A"), false);
  assert.equal(isTerminalDeviceResponse("\x03"), false);
  assert.equal(isTerminalDeviceResponse("\x0c"), false);
  assert.equal(isTerminalDeviceResponse("\x1b[<0;10;5M"), false);
});

test("computeFixedFontSize supports 0.5px step scaling for compact 3x3 panes", () => {
  // 500x255 pane: 80 * 0.6 * 10 = 480 + 6 = 486 <= 500, 24 * 1.2 * 10 = 288 > 255 -> height caps font size
  // At 8.5px: width = ceil(408) + 6 = 414 <= 500, height = ceil(24 * 1.2 * 8.5) = 245 <= 255
  // At 9.0px: height = ceil(24 * 1.2 * 9) = 260 > 255
  assert.equal(
    computeFixedFontSize({
      availableWidth: 500,
      availableHeight: 255,
      targetCols: MIN_AUTO_TERM_COLS,
      targetRows: MIN_AUTO_TERM_ROWS,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
      minFontSize: MIN_FIXED_TERM_FONT_SIZE,
      step: TERMINAL_FONT_SIZE_STEP,
    }),
    8.5
  );

  // 409x217 pane: 80 * 0.6 * 8 = 384 + 6 = 390 <= 409, 24 * 1.2 * 7.5 = 216 <= 217
  assert.equal(
    computeFixedFontSize({
      availableWidth: 409,
      availableHeight: 217,
      targetCols: MIN_AUTO_TERM_COLS,
      targetRows: MIN_AUTO_TERM_ROWS,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
      minFontSize: MIN_FIXED_TERM_FONT_SIZE,
      step: TERMINAL_FONT_SIZE_STEP,
    }),
    7.5
  );

  // Tiny 220x110 pane falls back to MIN_FIXED_TERM_FONT_SIZE (6)
  assert.equal(
    computeFixedFontSize({
      availableWidth: 220,
      availableHeight: 110,
      targetCols: MIN_AUTO_TERM_COLS,
      targetRows: MIN_AUTO_TERM_ROWS,
      cellWidthPerPx: 0.6,
      cellHeightPerPx: 1.2,
      scrollbarWidth: 6,
      maxFontSize: 14,
      minFontSize: MIN_FIXED_TERM_FONT_SIZE,
      step: TERMINAL_FONT_SIZE_STEP,
    }),
    MIN_FIXED_TERM_FONT_SIZE
  );
});

test("computeAutoGridDimensions enforces at least 80x24 while filling larger panes", () => {
  // Large pane >= 80x24
  assert.deepEqual(
    computeAutoGridDimensions({
      availableWidth: 1000,
      availableHeight: 600,
      cellWidth: 8,
      cellHeight: 16,
      scrollbarWidth: 6,
    }),
    {
      fittedCols: 124,
      fittedRows: 37,
      cols: 124,
      rows: 37,
      meetsMinimum: true,
    }
  );

  // Width-constrained (59x52): clamps cols to 80 while keeping fitted rows 52
  assert.deepEqual(
    computeAutoGridDimensions({
      availableWidth: 480,
      availableHeight: 832,
      cellWidth: 8,
      cellHeight: 16,
      scrollbarWidth: 6,
    }),
    {
      fittedCols: 59,
      fittedRows: 52,
      cols: 80,
      rows: 52,
      meetsMinimum: false,
    }
  );

  // Height-constrained (189x15): keeps fitted cols 189 while clamping rows to 24
  assert.deepEqual(
    computeAutoGridDimensions({
      availableWidth: 1520,
      availableHeight: 240,
      cellWidth: 8,
      cellHeight: 16,
      scrollbarWidth: 6,
    }),
    {
      fittedCols: 189,
      fittedRows: 15,
      cols: 189,
      rows: 24,
      meetsMinimum: false,
    }
  );

  // Both constrained (59x15): clamps to 80x24
  assert.deepEqual(
    computeAutoGridDimensions({
      availableWidth: 480,
      availableHeight: 240,
      cellWidth: 8,
      cellHeight: 16,
      scrollbarWidth: 6,
    }),
    {
      fittedCols: 59,
      fittedRows: 15,
      cols: 80,
      rows: 24,
      meetsMinimum: false,
    }
  );

  // Invalid inputs fall back cleanly to minimum 80x24
  assert.deepEqual(
    computeAutoGridDimensions({
      availableWidth: 0,
      availableHeight: Number.NaN,
      cellWidth: 8,
      cellHeight: 16,
    }),
    {
      fittedCols: 80,
      fittedRows: 24,
      cols: 80,
      rows: 24,
      meetsMinimum: true,
    }
  );
});

test("computeProportionalDisplayScale fits oversized canvases inside available pane bounds", () => {
  // Fits without scaling
  assert.deepEqual(
    computeProportionalDisplayScale({
      availableWidth: 500,
      availableHeight: 300,
      canvasCssWidth: 480,
      canvasCssHeight: 280,
      scrollbarWidth: 6,
    }),
    {
      scale: 1,
      stageWidth: 486,
      stageHeight: 280,
      scaled: false,
    }
  );

  // Within <= 0.5px tolerance does not trigger scaling
  assert.deepEqual(
    computeProportionalDisplayScale({
      availableWidth: 500,
      availableHeight: 300,
      canvasCssWidth: 494.4,
      canvasCssHeight: 300.4,
      scrollbarWidth: 6,
    }),
    {
      scale: 1,
      stageWidth: 501,
      stageHeight: 301,
      scaled: false,
    }
  );

  // Width-constrained proportional scale
  const widthConstrained = computeProportionalDisplayScale({
    availableWidth: 250,
    availableHeight: 300,
    canvasCssWidth: 494,
    canvasCssHeight: 240,
    scrollbarWidth: 6,
  });
  assert.equal(widthConstrained.scaled, true);
  assert.equal(widthConstrained.scale, 0.5);
  assert.ok(widthConstrained.stageWidth * widthConstrained.scale <= 250);
  assert.ok(widthConstrained.stageHeight * widthConstrained.scale <= 300);

  // Height-constrained proportional scale
  const heightConstrained = computeProportionalDisplayScale({
    availableWidth: 600,
    availableHeight: 150,
    canvasCssWidth: 494,
    canvasCssHeight: 240,
    scrollbarWidth: 6,
  });
  assert.equal(heightConstrained.scaled, true);
  assert.equal(heightConstrained.scale, 0.625);
  assert.ok(heightConstrained.stageWidth * heightConstrained.scale <= 600);
  assert.ok(heightConstrained.stageHeight * heightConstrained.scale <= 150);

  // Invalid inputs return unscaled safely
  assert.deepEqual(
    computeProportionalDisplayScale({
      availableWidth: 400,
      availableHeight: 300,
      canvasCssWidth: 0,
      canvasCssHeight: Number.NaN,
    }),
    {
      scale: 1,
      stageWidth: 0,
      stageHeight: 0,
      scaled: false,
    }
  );
});
