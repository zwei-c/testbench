import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Braces,
  Code2,
  Pencil,
  Pin,
  Play,
  Plus,
  Search,
  TextCursorInput,
  X,
} from "lucide-react";
import type { CommandSnippet } from "../../api/types";
import { useSnippetStore } from "../../stores/snippetStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { clampMenuPosition } from "../../utils/sftpHelpers";
import {
  extractSnippetCategories,
  extractSnippetVariables,
  filterAndSortSnippets,
} from "../../utils/snippetTemplate";

interface TerminalSnippetsMenuProps {
  panelId: string;
  onOpenChange?: (open: boolean) => void;
}

export function TerminalSnippetsMenu({
  panelId,
  onOpenChange,
}: TerminalSnippetsMenuProps) {
  const [open, setOpen] = useState(false);
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(
    null
  );
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  const [selectedIdx, setSelectedIdx] = useState(0);

  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const snippets = useSnippetStore((s) => s.snippets);
  const triggerSnippet = useSnippetStore((s) => s.triggerSnippet);
  const openCreateEditor = useSnippetStore((s) => s.openCreateEditor);
  const openEditEditor = useSnippetStore((s) => s.openEditEditor);

  useEffect(() => {
    onOpenChangeRef.current?.(open);
    return () => {
      onOpenChangeRef.current?.(false);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    setCategory("");
    setSelectedIdx(0);
    requestAnimationFrame(() => {
      searchInputRef.current?.focus();
    });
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

  const { categories } = useMemo(
    () => extractSnippetCategories(snippets),
    [snippets]
  );

  const filtered = useMemo(
    () =>
      filterAndSortSnippets(snippets, {
        query,
        category,
        sortBy: "default",
      }),
    [snippets, query, category]
  );

  useEffect(() => {
    setSelectedIdx((idx) =>
      filtered.length === 0 ? 0 : Math.min(idx, filtered.length - 1)
    );
  }, [filtered.length]);

  useEffect(() => {
    if (!open) return;
    listRef.current
      ?.querySelector<HTMLElement>('[data-selected="true"]')
      ?.scrollIntoView({ block: "nearest" });
  }, [open, selectedIdx]);

  function toggleMenu() {
    if (open) {
      setOpen(false);
      return;
    }
    const rect = triggerRef.current?.getBoundingClientRect();
    if (rect) {
      setMenuPos(
        clampMenuPosition(
          rect.right - 340,
          rect.bottom + 4,
          window.innerWidth,
          window.innerHeight,
          340,
          420
        )
      );
    }
    setOpen(true);
  }

  function runItem(snippet: CommandSnippet, execute?: boolean) {
    setOpen(false);
    void triggerSnippet(snippet, { panelId, execute });
  }

  function handleSearchKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (filtered.length > 0) {
        setSelectedIdx((i) => (i + 1) % filtered.length);
      }
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      if (filtered.length > 0) {
        setSelectedIdx((i) => (i - 1 + filtered.length) % filtered.length);
      }
    } else if (e.key === "Enter" && filtered[selectedIdx]) {
      e.preventDefault();
      // Shift+Enter always inserts without executing; Enter uses snippet default.
      runItem(filtered[selectedIdx], e.shiftKey ? false : undefined);
    }
  }

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={toggleMenu}
        aria-haspopup="dialog"
        aria-expanded={open ? true : undefined}
        title="快速執行常用指令"
        aria-label="常用指令快選"
        className={`flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
          open
            ? "bg-[var(--accent)]/20 text-[var(--accent)]"
            : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        }`}
      >
        <Code2 aria-hidden="true" className="h-3.5 w-3.5" />
      </button>

      {open &&
        menuPos &&
        createPortal(
          <div
            ref={menuRef}
            role="dialog"
            aria-label="常用指令快選"
            style={{ left: menuPos.left, top: menuPos.top }}
            className="fixed z-[100] flex max-h-[420px] w-[340px] flex-col rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] shadow-2xl ring-1 ring-[var(--border-highlight)]"
          >
            {/* Header & Search */}
            <div className="space-y-2 border-b border-[var(--border-subtle)] p-2">
              <div className="flex items-center gap-1.5">
                <div className="relative flex flex-1 items-center">
                  <Search
                    aria-hidden="true"
                    className="pointer-events-none absolute left-2 h-3.5 w-3.5 text-[var(--text-muted)]"
                  />
                  <input
                    ref={searchInputRef}
                    type="text"
                    spellCheck={false}
                    value={query}
                    onChange={(e) => {
                      setQuery(e.target.value);
                      setSelectedIdx(0);
                    }}
                    onKeyDown={handleSearchKeyDown}
                    placeholder="搜尋常用指令…"
                    className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] py-1 pr-6 pl-7 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:outline-none"
                  />
                  {query && (
                    <button
                      type="button"
                      onClick={() => setQuery("")}
                      aria-label="清除搜尋"
                      className="absolute right-1.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                    >
                      <X aria-hidden="true" className="h-3 w-3" />
                    </button>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    openCreateEditor({ category: category || undefined });
                  }}
                  title="新增常用指令"
                  aria-label="新增常用指令"
                  className="inline-flex shrink-0 items-center gap-1 rounded bg-[var(--accent)] px-2 py-1 text-[11px] font-medium text-white hover:bg-[var(--accent-hover)]"
                >
                  <Plus aria-hidden="true" className="h-3 w-3" />
                  新增
                </button>
              </div>

              {categories.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  <button
                    type="button"
                    onClick={() => setCategory("")}
                    className={`rounded-full px-2 py-0.5 text-[10px] ${
                      category === ""
                        ? "bg-[var(--accent)] text-white"
                        : "bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                    }`}
                  >
                    全部
                  </button>
                  {categories.map((c) => (
                    <button
                      key={c.name}
                      type="button"
                      onClick={() =>
                        setCategory((cur) => (cur === c.name ? "" : c.name))
                      }
                      className={`max-w-[120px] truncate rounded-full px-2 py-0.5 text-[10px] ${
                        category === c.name
                          ? "bg-[var(--accent)] text-white"
                          : "bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                      }`}
                    >
                      {c.name}
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* List */}
            <div ref={listRef} className="min-h-0 flex-1 overflow-y-auto p-1.5">
              {snippets.length === 0 ? (
                <div className="px-3 py-6 text-center text-xs text-[var(--text-muted)]">
                  尚無常用指令，點上方「新增」即可建立。
                </div>
              ) : filtered.length === 0 ? (
                <div className="px-3 py-6 text-center text-xs text-[var(--text-muted)]">
                  找不到符合的常用指令
                </div>
              ) : (
                <div className="space-y-0.5">
                  {filtered.map((sn, idx) => {
                    const selected = idx === selectedIdx;
                    const hasVars =
                      extractSnippetVariables(sn.command).length > 0;
                    return (
                      <div
                        key={sn.id}
                        data-selected={selected ? "true" : undefined}
                        onMouseEnter={() => setSelectedIdx(idx)}
                        onClick={() => runItem(sn)}
                        className={`group flex cursor-pointer items-center justify-between gap-2 rounded px-2 py-1.5 transition-colors ${
                          selected
                            ? "bg-[var(--bg-hover)] text-[var(--text-primary)]"
                            : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]/70"
                        }`}
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            {sn.pinned && (
                              <Pin
                                aria-hidden="true"
                                className="h-3 w-3 shrink-0 text-[var(--status-warn)]"
                              />
                            )}
                            <span className="truncate text-xs font-medium text-[var(--text-primary)]">
                              {sn.name}
                            </span>
                            {hasVars && (
                              <Braces
                                aria-hidden="true"
                                className="h-3 w-3 shrink-0 text-[var(--accent)]"
                              />
                            )}
                            {sn.category && (
                              <span className="truncate rounded bg-[var(--bg-canvas)] px-1 py-0.5 text-[9px] text-[var(--text-muted)]">
                                {sn.category}
                              </span>
                            )}
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[10px] text-[var(--text-muted)]">
                            {sn.command.replace(/\n+/g, " ↵ ")}
                          </div>
                        </div>

                        <div className="flex shrink-0 items-center gap-0.5">
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              runItem(sn, true);
                            }}
                            title="直接執行"
                            aria-label={`執行 ${sn.name}`}
                            className="rounded p-1 text-[var(--accent)] hover:bg-[var(--accent)]/15"
                          >
                            <Play aria-hidden="true" className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              runItem(sn, false);
                            }}
                            title="僅填入終端"
                            aria-label={`填入 ${sn.name}`}
                            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-surface)] hover:text-[var(--text-primary)]"
                          >
                            <TextCursorInput
                              aria-hidden="true"
                              className="h-3 w-3"
                            />
                          </button>
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              setOpen(false);
                              openEditEditor(sn);
                            }}
                            title="編輯"
                            aria-label={`編輯 ${sn.name}`}
                            className="rounded p-1 text-[var(--text-muted)] opacity-0 group-hover:opacity-100 hover:bg-[var(--bg-surface)] hover:text-[var(--text-primary)]"
                          >
                            <Pencil aria-hidden="true" className="h-3 w-3" />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="flex items-center justify-between border-t border-[var(--border-subtle)] px-2.5 py-1.5 text-[10px] text-[var(--text-muted)]">
              <span>Enter 依預設送出 · Shift+Enter 僅填入</span>
              <span>{filtered.length} 項</span>
            </div>
          </div>,
          document.body
        )}
    </>
  );
}
