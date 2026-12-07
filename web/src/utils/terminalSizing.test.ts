import assert from "node:assert/strict";
import test from "node:test";
import {
  TERMINAL_SIZE_PRESETS,
  computeFixedFontSize,
  parseFixedSizeMode,
  shouldSendPtyResize,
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
