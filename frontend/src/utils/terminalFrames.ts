const encoder = new TextEncoder();
const decoder = new TextDecoder();

// Terminal frames carry a leading type byte because Wails v3 GoStreams do not
// distinguish text and binary WebSocket frame types on the JS side.
export const TERMINAL_FRAME_DATA = 0;
export const TERMINAL_FRAME_CONTROL = 1;

export interface DecodedTerminalFrame {
  kind: number;
  data: Uint8Array;
}

export function encodeTerminalFrame(
  kind: number,
  payload: Uint8Array
): Uint8Array {
  const frame = new Uint8Array(payload.length + 1);
  frame[0] = kind;
  frame.set(payload, 1);
  return frame;
}

export function encodeTerminalData(data: Uint8Array): Uint8Array {
  return encodeTerminalFrame(TERMINAL_FRAME_DATA, data);
}

export function encodeTerminalControl(control: unknown): Uint8Array {
  return encodeTerminalFrame(
    TERMINAL_FRAME_CONTROL,
    encoder.encode(JSON.stringify(control))
  );
}

export function decodeTerminalFrame(frame: Uint8Array): DecodedTerminalFrame | null {
  if (frame.length === 0) return null;
  return { kind: frame[0], data: frame.subarray(1) };
}

export function decodeTerminalControl(frame: Uint8Array): unknown {
  const decoded = decodeTerminalFrame(frame);
  if (!decoded || decoded.kind !== TERMINAL_FRAME_CONTROL) return null;
  return JSON.parse(decoder.decode(decoded.data));
}
