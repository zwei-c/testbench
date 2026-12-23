export type KeybindingActionId =
  | "quickSwitcher"
  | "closePanel"
  | "toggleSidebar"
  | "toggleSidebarMode"
  | "nextPanel"
  | "prevPanel"
  | "terminalSearch"
  | "terminalCopy"
  | "terminalPaste"
  | "terminalZoomIn"
  | "terminalZoomOut"
  | "terminalZoomReset"
  | "toggleBroadcast"
  | "reconnectSession";

export type KeybindingCategory = "workspace" | "terminal" | "session";

export interface KeybindingDefinition {
  id: KeybindingActionId;
  category: KeybindingCategory;
  label: string;
  description: string;
  defaultCombo: string;
  allowSingleKey?: boolean;
}

export type KeybindingMap = Record<KeybindingActionId, string>;

export const KEYBINDING_DEFINITIONS: KeybindingDefinition[] = [
  {
    id: "quickSwitcher",
    category: "workspace",
    label: "開啟快速切換與指令面板",
    description: "搜尋並切換已開啟分頁、主機或執行指令",
    defaultCombo: "Ctrl+K",
  },
  {
    id: "closePanel",
    category: "workspace",
    label: "關閉目前分頁",
    description: "關閉作用中工作區分頁；獨立視窗中為收回主視窗",
    defaultCombo: "Ctrl+Shift+W",
  },
  {
    id: "toggleSidebar",
    category: "workspace",
    label: "收合 / 展開側邊欄",
    description: "切換左側主機清單與 SFTP 側邊欄顯示狀態",
    defaultCombo: "Ctrl+Shift+B",
  },
  {
    id: "toggleSidebarMode",
    category: "workspace",
    label: "切換「主機清單 / SFTP」",
    description: "展開側邊欄並於主機清單與 SFTP 檔案管理間切換",
    defaultCombo: "Ctrl+Shift+E",
  },
  {
    id: "nextPanel",
    category: "workspace",
    label: "切換至下一個分頁",
    description: "循環切換工作區中已開啟的連線分頁",
    defaultCombo: "Ctrl+Tab",
  },
  {
    id: "prevPanel",
    category: "workspace",
    label: "切換至上一個分頁",
    description: "反向循環切換工作區中已開啟的連線分頁",
    defaultCombo: "Ctrl+Shift+Tab",
  },
  {
    id: "terminalSearch",
    category: "terminal",
    label: "搜尋終端輸出",
    description: "開啟或關閉作用中 SSH 終端機的文字搜尋列",
    defaultCombo: "Ctrl+Shift+F",
  },
  {
    id: "terminalCopy",
    category: "terminal",
    label: "複製終端機選取文字",
    description: "將 SSH 終端機選取內容複製到剪貼簿",
    defaultCombo: "Ctrl+Shift+C",
  },
  {
    id: "terminalPaste",
    category: "terminal",
    label: "貼上至終端機",
    description: "將剪貼簿文字貼入目前 SSH 終端機",
    defaultCombo: "Ctrl+Shift+V",
  },
  {
    id: "terminalZoomIn",
    category: "terminal",
    label: "放大終端機字體",
    description: "增加終端機顯示字體大小",
    defaultCombo: "Ctrl+=",
  },
  {
    id: "terminalZoomOut",
    category: "terminal",
    label: "縮小終端機字體",
    description: "減小終端機顯示字體大小",
    defaultCombo: "Ctrl+-",
  },
  {
    id: "terminalZoomReset",
    category: "terminal",
    label: "重設終端機字體大小",
    description: "恢復終端機預設字體大小",
    defaultCombo: "Ctrl+0",
  },
  {
    id: "toggleBroadcast",
    category: "terminal",
    label: "切換終端同步輸入（廣播）",
    description: "於「關閉」與「群組／本視窗同步輸入」間快速切換",
    defaultCombo: "Alt+Shift+B",
  },
  {
    id: "reconnectSession",
    category: "session",
    label: "斷線畫面一鍵重新連線",
    description: "僅於作用中 SSH / RDP / VNC 分頁處於斷線或錯誤狀態時生效",
    defaultCombo: "R",
    allowSingleKey: true,
  },
];

export const DEFAULT_KEYBINDINGS: KeybindingMap = KEYBINDING_DEFINITIONS.reduce(
  (acc, def) => {
    acc[def.id] = def.defaultCombo;
    return acc;
  },
  {} as KeybindingMap
);

const DEFINITION_BY_ID: Record<KeybindingActionId, KeybindingDefinition> =
  KEYBINDING_DEFINITIONS.reduce(
    (acc, def) => {
      acc[def.id] = def;
      return acc;
    },
    {} as Record<KeybindingActionId, KeybindingDefinition>
  );

const MODIFIER_KEYS = new Set([
  "Control",
  "Shift",
  "Alt",
  "Meta",
  "OS",
  "AltGraph",
]);

const SPECIAL_KEY_NAMES: Record<string, string> = {
  " ": "Space",
  Spacebar: "Space",
  Tab: "Tab",
  Enter: "Enter",
  Backspace: "Backspace",
  Delete: "Delete",
  Insert: "Insert",
  Home: "Home",
  End: "End",
  PageUp: "PageUp",
  PageDown: "PageDown",
  ArrowUp: "ArrowUp",
  ArrowDown: "ArrowDown",
  ArrowLeft: "ArrowLeft",
  ArrowRight: "ArrowRight",
  Escape: "Escape",
};

export interface KeyEventLike {
  key: string;
  code?: string;
  ctrlKey: boolean;
  metaKey?: boolean;
  altKey: boolean;
  shiftKey: boolean;
}

function normalizeMainKey(e: KeyEventLike): string | null {
  if (!e.key || MODIFIER_KEYS.has(e.key)) {
    return null;
  }

  if (e.key in SPECIAL_KEY_NAMES) {
    return SPECIAL_KEY_NAMES[e.key];
  }

  if (/^F([1-9]|1[0-2])$/i.test(e.key)) {
    return e.key.toUpperCase();
  }

  // Keep digit identity even when Shift is pressed (e.g. Ctrl+Shift+1 instead of Ctrl+Shift+!).
  if (e.code && /^Digit[0-9]$/.test(e.code)) {
    return e.code.slice(5);
  }
  if (e.code && /^Key[A-Z]$/.test(e.code)) {
    return e.code.slice(3).toUpperCase();
  }

  if (e.code === "Equal" && !e.shiftKey) {
    return "=";
  }
  if (e.code === "Minus" && !e.shiftKey) {
    return "-";
  }
  if (e.key === "+" || e.code === "NumpadAdd") {
    return "+";
  }
  if (e.code === "NumpadSubtract") {
    return "-";
  }
  if (/^[a-zA-Z0-9]$/.test(e.key)) {
    return e.key.toUpperCase();
  }
  if (e.key.length === 1) {
    return e.key;
  }
  return e.key;
}

export function normalizeKeyComboFromEvent(e: KeyEventLike): string | null {
  const mainKey = normalizeMainKey(e);
  if (!mainKey) return null;

  const parts: string[] = [];
  if (e.ctrlKey || e.metaKey) parts.push("Ctrl");
  if (e.altKey) parts.push("Alt");
  if (e.shiftKey) parts.push("Shift");
  parts.push(mainKey);
  return parts.join("+");
}

export interface ParsedKeyCombo {
  ctrl: boolean;
  alt: boolean;
  shift: boolean;
  key: string;
}

export function parseKeyCombo(combo: string): ParsedKeyCombo | null {
  const trimmed = combo.trim();
  if (!trimmed) return null;
  const rawParts = trimmed.split("+");
  const parsed: ParsedKeyCombo = {
    ctrl: false,
    alt: false,
    shift: false,
    key: "",
  };

  // Support trailing "+" (e.g. "Ctrl++" or "+") cleanly.
  if (trimmed.endsWith("+")) {
    const prefixParts = trimmed.slice(0, -1).split("+").filter(Boolean);
    for (const part of prefixParts) {
      const lower = part.toLowerCase();
      if (lower === "ctrl" || lower === "control" || lower === "meta") {
        parsed.ctrl = true;
      } else if (lower === "alt") {
        parsed.alt = true;
      } else if (lower === "shift") {
        parsed.shift = true;
      } else {
        return null;
      }
    }
    parsed.key = "+";
    return parsed;
  }

  for (let i = 0; i < rawParts.length; i++) {
    const part = rawParts[i].trim();
    if (!part) return null;
    const isLast = i === rawParts.length - 1;
    const lower = part.toLowerCase();
    if (!isLast && (lower === "ctrl" || lower === "control" || lower === "meta")) {
      parsed.ctrl = true;
    } else if (!isLast && lower === "alt") {
      parsed.alt = true;
    } else if (!isLast && lower === "shift") {
      parsed.shift = true;
    } else if (isLast) {
      if (MODIFIER_KEYS.has(part)) return null;
      if (/^[a-z]$/.test(part)) {
        parsed.key = part.toUpperCase();
      } else if (/^f([1-9]|1[0-2])$/i.test(part)) {
        parsed.key = part.toUpperCase();
      } else {
        const matchedSpecial = Object.values(SPECIAL_KEY_NAMES).find(
          (name) => name.toLowerCase() === lower
        );
        parsed.key = matchedSpecial ?? part;
      }
    } else {
      return null;
    }
  }
  return parsed.key ? parsed : null;
}

export function canonicalizeKeyCombo(combo: string): string | null {
  const parsed = parseKeyCombo(combo);
  if (!parsed) return null;
  const parts: string[] = [];
  if (parsed.ctrl) parts.push("Ctrl");
  if (parsed.alt) parts.push("Alt");
  if (parsed.shift) parts.push("Shift");
  parts.push(parsed.key);
  return parts.join("+");
}

export function matchesKeyCombo(e: KeyEventLike, combo: string): boolean {
  const parsed = parseKeyCombo(combo);
  if (!parsed) return false;

  const ctrl = Boolean(e.ctrlKey || e.metaKey);
  const alt = Boolean(e.altKey);
  const shift = Boolean(e.shiftKey);

  // Special convenience: default Ctrl+= also matches Shift+= ("+") on US layouts.
  if (
    parsed.ctrl &&
    !parsed.alt &&
    !parsed.shift &&
    parsed.key === "=" &&
    ctrl &&
    !alt &&
    (e.key === "=" || e.key === "+" || e.code === "NumpadAdd")
  ) {
    return true;
  }

  if (ctrl !== parsed.ctrl || alt !== parsed.alt || shift !== parsed.shift) {
    return false;
  }
  const eventKey = normalizeMainKey(e);
  if (!eventKey) return false;
  return eventKey.toLowerCase() === parsed.key.toLowerCase();
}

export function comboHasModifier(combo: string): boolean {
  const parsed = parseKeyCombo(combo);
  return Boolean(parsed && (parsed.ctrl || parsed.alt));
}

export function validateKeybindingCombo(
  actionId: KeybindingActionId,
  combo: string
): string | null {
  const parsed = parseKeyCombo(combo);
  if (!parsed) {
    return "無效的快捷鍵格式";
  }
  if (parsed.key === "Escape") {
    return "Escape 鍵保留用於關閉彈窗與取消操作";
  }
  const def = DEFINITION_BY_ID[actionId];
  const isFunctionKey = /^F([1-9]|1[0-2])$/i.test(parsed.key);
  if (!def?.allowSingleKey && !parsed.ctrl && !parsed.alt && !isFunctionKey) {
    return "一般全域或終端機快捷鍵須包含 Ctrl、Alt 或 F1~F12 功能鍵";
  }
  return null;
}

export function sanitizeKeybindingMap(raw: unknown): KeybindingMap {
  const result: KeybindingMap = { ...DEFAULT_KEYBINDINGS };
  if (!raw || typeof raw !== "object") {
    return result;
  }
  const record = raw as Record<string, unknown>;
  for (const def of KEYBINDING_DEFINITIONS) {
    const val = record[def.id];
    if (typeof val !== "string") continue;
    const canon = canonicalizeKeyCombo(val);
    if (!canon) continue;
    if (validateKeybindingCombo(def.id, canon) === null) {
      result[def.id] = canon;
    }
  }
  return result;
}

export function findConflictingActions(
  map: KeybindingMap,
  actionId: KeybindingActionId,
  candidateCombo: string
): KeybindingDefinition[] {
  const canon = canonicalizeKeyCombo(candidateCombo);
  if (!canon) return [];
  return KEYBINDING_DEFINITIONS.filter((def) => {
    if (def.id === actionId) return false;
    return canonicalizeKeyCombo(map[def.id]) === canon;
  });
}

export function formatKeyCombo(combo: string): string {
  const parsed = parseKeyCombo(combo);
  if (!parsed) return combo;
  const parts: string[] = [];
  if (parsed.ctrl) parts.push("Ctrl");
  if (parsed.alt) parts.push("Alt");
  if (parsed.shift) parts.push("Shift");
  parts.push(parsed.key);
  return parts.join("+");
}

export function isEditableInputTarget(
  target: EventTarget | null,
  options?: { allowXtermTextarea?: boolean }
): boolean {
  if (!target || typeof target !== "object") return false;
  const el = target as {
    tagName?: string;
    isContentEditable?: boolean;
    classList?: { contains(cls: string): boolean };
  };
  const tag = (el.tagName || "").toUpperCase();
  if (tag === "INPUT" || tag === "SELECT") {
    return true;
  }
  if (tag === "TEXTAREA") {
    if (
      options?.allowXtermTextarea &&
      el.classList?.contains("xterm-helper-textarea")
    ) {
      return false;
    }
    return true;
  }
  return Boolean(el.isContentEditable);
}
