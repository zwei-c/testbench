import assert from "node:assert/strict";
import test from "node:test";
import {
  DEFAULT_KEYBINDINGS,
  findConflictingActions,
  isEditableInputTarget,
  matchesKeyCombo,
  normalizeKeyComboFromEvent,
  sanitizeKeybindingMap,
  validateKeybindingCombo,
} from "./keybindings.ts";

test("normalizeKeyComboFromEvent handles modifiers, digits, and special keys", () => {
  assert.equal(
    normalizeKeyComboFromEvent({
      key: "c",
      code: "KeyC",
      ctrlKey: true,
      altKey: false,
      shiftKey: true,
    }),
    "Ctrl+Shift+C"
  );
  assert.equal(
    normalizeKeyComboFromEvent({
      key: "!",
      code: "Digit1",
      ctrlKey: true,
      altKey: false,
      shiftKey: true,
    }),
    "Ctrl+Shift+1"
  );
  assert.equal(
    normalizeKeyComboFromEvent({
      key: "r",
      code: "KeyR",
      ctrlKey: false,
      altKey: false,
      shiftKey: false,
    }),
    "R"
  );
  assert.equal(
    normalizeKeyComboFromEvent({
      key: "Control",
      code: "ControlLeft",
      ctrlKey: true,
      altKey: false,
      shiftKey: false,
    }),
    null
  );
});

test("matchesKeyCombo matches default shortcuts and Ctrl+= zoom alias", () => {
  assert.equal(
    matchesKeyCombo(
      { key: "k", code: "KeyK", ctrlKey: true, altKey: false, shiftKey: false },
      DEFAULT_KEYBINDINGS.quickSwitcher
    ),
    true
  );
  assert.equal(
    matchesKeyCombo(
      { key: "+", code: "Equal", ctrlKey: true, altKey: false, shiftKey: true },
      DEFAULT_KEYBINDINGS.terminalZoomIn
    ),
    true
  );
  assert.equal(
    matchesKeyCombo(
      { key: "r", code: "KeyR", ctrlKey: false, altKey: false, shiftKey: false },
      DEFAULT_KEYBINDINGS.reconnectSession
    ),
    true
  );
  assert.equal(
    matchesKeyCombo(
      { key: "r", code: "KeyR", ctrlKey: true, altKey: false, shiftKey: false },
      DEFAULT_KEYBINDINGS.reconnectSession
    ),
    false
  );
});

test("validateKeybindingCombo enforces modifiers except single-key reconnect", () => {
  assert.notEqual(validateKeybindingCombo("toggleSidebar", "B"), null);
  assert.equal(validateKeybindingCombo("toggleSidebar", "F8"), null);
  assert.equal(validateKeybindingCombo("reconnectSession", "R"), null);
  assert.notEqual(validateKeybindingCombo("reconnectSession", "Escape"), null);
});

test("sanitizeKeybindingMap falls back safely on invalid overrides and detects conflicts", () => {
  const sanitized = sanitizeKeybindingMap({
    reconnectSession: "f5",
    toggleSidebar: "B",
    terminalCopy: "Ctrl+Shift+Y",
  });
  assert.equal(sanitized.reconnectSession, "F5");
  assert.equal(sanitized.toggleSidebar, DEFAULT_KEYBINDINGS.toggleSidebar);
  assert.equal(sanitized.terminalCopy, "Ctrl+Shift+Y");

  const conflicts = findConflictingActions(
    sanitized,
    "quickSwitcher",
    "Ctrl+Shift+Y"
  );
  assert.equal(conflicts.length, 1);
  assert.equal(conflicts[0]?.id, "terminalCopy");
});

test("isEditableInputTarget distinguishes xterm helper textarea when requested", () => {
  const xtermTextarea = {
    tagName: "TEXTAREA",
    classList: { contains: (cls: string) => cls === "xterm-helper-textarea" },
  };
  assert.equal(isEditableInputTarget(xtermTextarea), true);
  assert.equal(
    isEditableInputTarget(xtermTextarea, { allowXtermTextarea: true }),
    false
  );
  assert.equal(
    isEditableInputTarget({ tagName: "INPUT" }, { allowXtermTextarea: true }),
    true
  );
});
