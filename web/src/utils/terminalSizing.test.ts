import assert from "node:assert/strict";
import test from "node:test";
import {
  MIN_FIXED_TERM_FONT_SIZE,
  TERMINAL_SIZE_PRESETS,
  computeFixedFontSize,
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
