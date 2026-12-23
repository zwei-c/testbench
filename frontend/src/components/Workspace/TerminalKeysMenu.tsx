import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Keyboard } from "lucide-react";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { clampMenuPosition } from "../../utils/sftpHelpers";
import {
  encodeFunctionKey,
  encodeSpecialKey,
  type KeyModifiers,
  type SpecialTerminalKey,
} from "../../utils/terminalKeys";

interface TerminalKeysMenuProps {
  panelId: string;
  onOpenChange?: (open: boolean) => void;
}

const FUNCTION_KEYS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12] as const;

const QUICK_KEYS: Array<{ label: string; key: SpecialTerminalKey; title: string }> = [
  { label: "Esc", key: "Esc", title: "傳送 Escape (\\x1b)" },
  { label: "Tab", key: "Tab", title: "傳送 Tab（可搭配上方 Shift）" },
  { label: "Insert", key: "Insert", title: "傳送 Insert（可搭配組合鍵）" },
  { label: "Del", key: "Delete", title: "傳送 Delete（可搭配組合鍵）" },
  { label: "Home", key: "Home", title: "傳送 Home（可搭配組合鍵）" },
  { label: "End", key: "End", title: "傳送 End（可搭配組合鍵）" },
  { label: "PgUp", key: "PageUp", title: "傳送 PageUp（可搭配組合鍵）" },
  { label: "PgDn", key: "PageDown", title: "傳送 PageDown（可搭配組合鍵）" },
  { label: "Ctrl+C", key: "Ctrl+C", title: "SIGINT (\\x03)" },
  { label: "Ctrl+D", key: "Ctrl+D", title: "EOF (\\x04)" },
  { label: "Ctrl+Z", key: "Ctrl+Z", title: "SIGTSTP (\\x1a)" },
  { label: "Ctrl+\\", key: "Ctrl+\\", title: "SIGQUIT (\\x1c)" },
  { label: "Ctrl+]", key: "Ctrl+]", title: "Telnet / 跳脫字元 (\\x1d)" },
  { label: "Ctrl+L", key: "Ctrl+L", title: "清除螢幕 (\\x0c)" },
  { label: "Ctrl+Alt+Del", key: "Ctrl+Alt+Del", title: "傳送 Ctrl+Alt+Delete 序列" },
];

export function TerminalKeysMenu({
  panelId,
  onOpenChange,
}: TerminalKeysMenuProps) {
  const [open, setOpen] = useState(false);
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(
    null
  );
  const [mods, setMods] = useState<KeyModifiers>({
    ctrl: false,
    alt: false,
    shift: false,
  });
  const [stickyMods, setStickyMods] = useState(false);

  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const passthrough = useTerminalStore(
    (s) => Boolean(s.panels[panelId]?.passthrough)
  );
  const status = useTerminalStore((s) => s.panels[panelId]?.status);
  const isActive = status === "active";

  useEffect(() => {
    onOpenChangeRef.current?.(open);
    return () => {
      onOpenChangeRef.current?.(false);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;

    function onMouseDown(e: MouseEvent) {
      const target = e.target as Node;
      if (
        triggerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    }

    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
        terminalRegistry.focus(panelId);
      }
    }

    function onBlur() {
      setOpen(false);
    }

    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [open, panelId]);

  function toggleMenu() {
    if (open) {
      setOpen(false);
      return;
    }
    const rect = triggerRef.current?.getBoundingClientRect();
    if (rect) {
      setMenuPos(
        clampMenuPosition(
          rect.right - 296,
          rect.bottom + 4,
          window.innerWidth,
          window.innerHeight,
          296,
          360
        )
      );
    }
    setOpen(true);
  }

  function sendSeq(seq: string, keepOpen = false) {
    terminalRegistry.sendInputWithBroadcast(panelId, seq);
    if (!stickyMods) {
      setMods({ ctrl: false, alt: false, shift: false });
    }
    if (!keepOpen) {
      setOpen(false);
      terminalRegistry.focus(panelId);
    }
  }

  const modPrefix = [
    mods.ctrl ? "Ctrl" : "",
    mods.alt ? "Alt" : "",
    mods.shift ? "Shift" : "",
  ]
    .filter(Boolean)
    .join("+");

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={toggleMenu}
        aria-haspopup="dialog"
        aria-expanded={open ? true : undefined}
        title={
          passthrough
            ? "鍵盤直通模式啟用中（所有實體組合鍵皆送往 SSH，按 Ctrl+Alt+Home 退出）"
            : "傳送 F1~F12 功能鍵、組合鍵或切換鍵盤直通模式"
        }
        aria-label="傳送功能鍵與鍵盤直通設定"
        className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
          passthrough
            ? "bg-[var(--accent)] text-white"
            : open
              ? "bg-[var(--accent)]/20 text-[var(--accent)]"
              : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        }`}
      >
        <Keyboard aria-hidden="true" className="h-3.5 w-3.5" />
        {passthrough && <span className="font-medium">直通</span>}
      </button>

      {open &&
        menuPos &&
        createPortal(
          <div
            ref={menuRef}
            role="dialog"
            aria-label="傳送功能鍵與鍵盤直通"
            style={{ left: menuPos.left, top: menuPos.top }}
            className="fixed z-[100] w-[296px] rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-2.5 shadow-2xl ring-1 ring-[var(--border-highlight)]"
          >
            {/* Physical Keyboard Passthrough Toggle */}
            <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2">
              <label className="flex cursor-pointer items-start gap-2 text-xs">
                <input
                  type="checkbox"
                  checked={passthrough}
                  onChange={() => {
                    terminalRegistry.togglePassthrough(panelId, false);
                  }}
                  className="mt-0.5 accent-[var(--accent)]"
                />
                <div className="min-w-0 flex-1">
                  <div className="font-medium text-[var(--text-primary)]">
                    鍵盤直通模式
                  </div>
                  <div className="text-[11px] leading-snug text-[var(--text-muted)]">
                    實體鍵盤所有組合鍵（含 Ctrl+K / Ctrl+Tab / F1~F12）直接送往 SSH；按{" "}
                    <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1 text-[10px]">
                      Ctrl+Alt+Home
                    </kbd>{" "}
                    退出。
                  </div>
                </div>
              </label>
            </div>

            {/* Modifier Toggles */}
            <div className="mt-2.5 flex items-center justify-between gap-2">
              <div className="flex items-center gap-1">
                {(
                  [
                    { id: "ctrl", label: "Ctrl" },
                    { id: "alt", label: "Alt" },
                    { id: "shift", label: "Shift" },
                  ] as const
                ).map((m) => {
                  const active = Boolean(mods[m.id]);
                  return (
                    <button
                      key={m.id}
                      type="button"
                      aria-pressed={active}
                      onClick={() =>
                        setMods((prev) => ({ ...prev, [m.id]: !prev[m.id] }))
                      }
                      className={`rounded border px-2 py-0.5 text-[11px] font-medium transition-colors ${
                        active
                          ? "border-[var(--accent)] bg-[var(--accent)]/20 text-[var(--accent)]"
                          : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                      }`}
                    >
                      {m.label}
                    </button>
                  );
                })}
              </div>
              <label className="flex cursor-pointer items-center gap-1 text-[11px] text-[var(--text-muted)]">
                <input
                  type="checkbox"
                  checked={stickyMods}
                  onChange={(e) => setStickyMods(e.target.checked)}
                  className="accent-[var(--accent)]"
                />
                鎖定修飾鍵
              </label>
            </div>

            {/* F1-F12 Grid */}
            <div className="mt-2">
              <div className="mb-1 text-[10px] font-medium text-[var(--text-muted)]">
                功能鍵{modPrefix ? `（套用 ${modPrefix}）` : ""}
              </div>
              <div className="grid grid-cols-4 gap-1">
                {FUNCTION_KEYS.map((n) => (
                  <button
                    key={n}
                    type="button"
                    disabled={!isActive}
                    onClick={() => sendSeq(encodeFunctionKey(n, mods))}
                    className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-1 text-xs font-medium text-[var(--text-primary)] hover:border-[var(--accent)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
                  >
                    {modPrefix ? `${modPrefix}+F${n}` : `F${n}`}
                  </button>
                ))}
              </div>
            </div>

            {/* Quick Control / Navigation Keys */}
            <div className="mt-2.5">
              <div className="mb-1 text-[10px] font-medium text-[var(--text-muted)]">
                常用控制與導覽鍵
              </div>
              <div className="flex flex-wrap gap-1">
                {QUICK_KEYS.map((item) => (
                  <button
                    key={item.key}
                    type="button"
                    disabled={!isActive}
                    title={item.title}
                    onClick={() => sendSeq(encodeSpecialKey(item.key, mods))}
                    className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5 text-[11px] text-[var(--text-secondary)] hover:border-[var(--accent)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
                  >
                    {item.label}
                  </button>
                ))}
              </div>
            </div>
          </div>,
          document.body
        )}
    </>
  );
}
