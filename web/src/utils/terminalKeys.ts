export interface KeyModifiers {
  shift?: boolean;
  alt?: boolean;
  ctrl?: boolean;
}

const F1_TO_F4_FINAL = ["P", "Q", "R", "S"] as const;
const F5_TO_F12_CODE = [15, 17, 18, 19, 20, 21, 23, 24] as const;

export function modifierParam(mods?: KeyModifiers): number {
  if (!mods) return 1;
  return (
    1 +
    (mods.shift ? 1 : 0) +
    (mods.alt ? 2 : 0) +
    (mods.ctrl ? 4 : 0)
  );
}

/**
 * Parses a key name like "F1".."F12" (case-insensitive) into 1..12, or null.
 */
export function isFunctionKeyName(key: string): number | null {
  const m = /^F([1-9]|1[0-2])$/i.exec(key.trim());
  if (!m) return null;
  return Number(m[1]);
}

/**
 * Encodes F1..F12 with optional Shift/Alt/Ctrl modifiers into standard xterm/VT220 escape sequences.
 */
export function encodeFunctionKey(n: number, mods?: KeyModifiers): string {
  if (!Number.isInteger(n) || n < 1 || n > 12) {
    throw new RangeError(`Function key must be between 1 and 12, got ${n}`);
  }
  const param = modifierParam(mods);
  if (n <= 4) {
    const finalChar = F1_TO_F4_FINAL[n - 1];
    return param === 1 ? `\x1bO${finalChar}` : `\x1b[1;${param}${finalChar}`;
  }
  const code = F5_TO_F12_CODE[n - 5];
  return param === 1 ? `\x1b[${code}~` : `\x1b[${code};${param}~`;
}

export type SpecialTerminalKey =
  | "Esc"
  | "Tab"
  | "Insert"
  | "Delete"
  | "Home"
  | "End"
  | "PageUp"
  | "PageDown"
  | "Ctrl+C"
  | "Ctrl+D"
  | "Ctrl+Z"
  | "Ctrl+\\"
  | "Ctrl+]"
  | "Ctrl+A"
  | "Ctrl+E"
  | "Ctrl+L"
  | "Ctrl+Alt+Del";

/**
 * Encodes common terminal special keys and control sequences.
 */
export function encodeSpecialKey(
  key: SpecialTerminalKey,
  mods?: KeyModifiers
): string {
  const param = modifierParam(mods);
  switch (key) {
    case "Esc":
      return mods?.alt ? "\x1b\x1b" : "\x1b";
    case "Tab":
      if (mods?.shift) return "\x1b[Z";
      return mods?.alt ? "\x1b\t" : "\t";
    case "Insert":
      return param === 1 ? "\x1b[2~" : `\x1b[2;${param}~`;
    case "Delete":
      return param === 1 ? "\x1b[3~" : `\x1b[3;${param}~`;
    case "Home":
      return param === 1 ? "\x1b[H" : `\x1b[1;${param}H`;
    case "End":
      return param === 1 ? "\x1b[F" : `\x1b[1;${param}F`;
    case "PageUp":
      return param === 1 ? "\x1b[5~" : `\x1b[5;${param}~`;
    case "PageDown":
      return param === 1 ? "\x1b[6~" : `\x1b[6;${param}~`;
    case "Ctrl+C":
      return "\x03";
    case "Ctrl+D":
      return "\x04";
    case "Ctrl+Z":
      return "\x1a";
    case "Ctrl+\\":
      return "\x1c";
    case "Ctrl+]":
      return "\x1d";
    case "Ctrl+A":
      return "\x01";
    case "Ctrl+E":
      return "\x05";
    case "Ctrl+L":
      return "\x0c";
    case "Ctrl+Alt+Del":
      return "\x1b[3;7~";
  }
}
