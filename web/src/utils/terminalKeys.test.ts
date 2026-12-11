import assert from "node:assert/strict";
import test from "node:test";
import {
  encodeFunctionKey,
  encodeSpecialKey,
  isFunctionKeyName,
  modifierParam,
} from "./terminalKeys.ts";

test("isFunctionKeyName parses F1..F12 case-insensitively", () => {
  assert.equal(isFunctionKeyName("F1"), 1);
  assert.equal(isFunctionKeyName("f10"), 10);
  assert.equal(isFunctionKeyName("F12"), 12);
  assert.equal(isFunctionKeyName("F0"), null);
  assert.equal(isFunctionKeyName("F13"), null);
  assert.equal(isFunctionKeyName("Enter"), null);
});

test("modifierParam computes xterm CSI modifier value", () => {
  assert.equal(modifierParam(), 1);
  assert.equal(modifierParam({ shift: true }), 2);
  assert.equal(modifierParam({ alt: true }), 3);
  assert.equal(modifierParam({ ctrl: true }), 5);
  assert.equal(modifierParam({ ctrl: true, alt: true }), 7);
  assert.equal(modifierParam({ shift: true, alt: true, ctrl: true }), 8);
});

test("encodeFunctionKey produces VT220/xterm sequences for F1..F12", () => {
  assert.equal(encodeFunctionKey(1), "\x1bOP");
  assert.equal(encodeFunctionKey(2), "\x1bOQ");
  assert.equal(encodeFunctionKey(3), "\x1bOR");
  assert.equal(encodeFunctionKey(4), "\x1bOS");
  assert.equal(encodeFunctionKey(5), "\x1b[15~");
  assert.equal(encodeFunctionKey(6), "\x1b[17~");
  assert.equal(encodeFunctionKey(7), "\x1b[18~");
  assert.equal(encodeFunctionKey(8), "\x1b[19~");
  assert.equal(encodeFunctionKey(9), "\x1b[20~");
  assert.equal(encodeFunctionKey(10), "\x1b[21~");
  assert.equal(encodeFunctionKey(11), "\x1b[23~");
  assert.equal(encodeFunctionKey(12), "\x1b[24~");

  // Modified F1..F4 and F5..F12
  assert.equal(encodeFunctionKey(1, { shift: true }), "\x1b[1;2P");
  assert.equal(encodeFunctionKey(4, { ctrl: true }), "\x1b[1;5S");
  assert.equal(encodeFunctionKey(5, { alt: true }), "\x1b[15;3~");
  assert.equal(encodeFunctionKey(10, { shift: true }), "\x1b[21;2~");
  assert.equal(encodeFunctionKey(12, { ctrl: true, alt: true }), "\x1b[24;7~");
});

test("encodeSpecialKey produces control and navigation sequences", () => {
  assert.equal(encodeSpecialKey("Esc"), "\x1b");
  assert.equal(encodeSpecialKey("Tab"), "\t");
  assert.equal(encodeSpecialKey("Tab", { shift: true }), "\x1b[Z");
  assert.equal(encodeSpecialKey("Ctrl+C"), "\x03");
  assert.equal(encodeSpecialKey("Ctrl+D"), "\x04");
  assert.equal(encodeSpecialKey("Ctrl+Z"), "\x1a");
  assert.equal(encodeSpecialKey("Ctrl+\\"), "\x1c");
  assert.equal(encodeSpecialKey("Ctrl+]"), "\x1d");
  assert.equal(encodeSpecialKey("Ctrl+Alt+Del"), "\x1b[3;7~");
  assert.equal(encodeSpecialKey("Delete", { ctrl: true, alt: true }), "\x1b[3;7~");
});
