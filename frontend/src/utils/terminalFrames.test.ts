import assert from "node:assert/strict";
import test from "node:test";
import {
  TERMINAL_FRAME_CONTROL,
  TERMINAL_FRAME_DATA,
  decodeTerminalControl,
  decodeTerminalFrame,
  encodeTerminalControl,
  encodeTerminalData,
} from "./terminalFrames.ts";

test("encodeTerminalData prepends the binary data frame type", () => {
  const frame = encodeTerminalData(new Uint8Array([104, 105]));
  assert.deepEqual(Array.from(frame), [TERMINAL_FRAME_DATA, 104, 105]);
  const decoded = decodeTerminalFrame(frame);
  assert.equal(decoded?.kind, TERMINAL_FRAME_DATA);
  assert.deepEqual(Array.from(decoded!.data), [104, 105]);
});

test("encodeTerminalControl prepends the control frame type and round-trips JSON", () => {
  const frame = encodeTerminalControl({ type: "resize", cols: 120, rows: 40 });
  assert.equal(frame[0], TERMINAL_FRAME_CONTROL);
  assert.deepEqual(decodeTerminalControl(frame), {
    type: "resize",
    cols: 120,
    rows: 40,
  });
});

test("decodeTerminalFrame rejects an empty frame", () => {
  assert.equal(decodeTerminalFrame(new Uint8Array()), null);
});
