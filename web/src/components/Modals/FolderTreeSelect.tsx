import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown, Folder as FolderIcon, Search } from "lucide-react";
import type { Folder } from "../../api/types";
import {
  buildFolderTreeOptions,
  collectFolderSubtreeIds,
  type FolderTreeOption,
} from "../../utils/folderTree";

export interface FolderTreeSelectProps {
  id?: string;
  folders: Folder[];
  value: string;
  onChange: (folderId: string) => void;
  emptyLabel?: string;
  excludeFolderId?: string | null;
  triggerClassName?: string;
}

export function FolderTreeSelect({
  id,
  folders,
  value,
  onChange,
  emptyLabel = "（未分類）",
  excludeFolderId = null,
  triggerClassName,
}: FolderTreeSelectProps) {
  const listboxId = useId();
  const rootRef = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const optionRefs = useRef<Map<number, HTMLButtonElement>>(new Map());

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [highlightIndex, setHighlightIndex] = useState(0);
  const [menuPos, setMenuPos] = useState<{
    left: number;
    width: number;
    top?: number;
    bottom?: number;
  } | null>(null);

  const excludeIds = useMemo(() => {
    if (!excludeFolderId) return undefined;
    return collectFolderSubtreeIds(folders, excludeFolderId);
  }, [folders, excludeFolderId]);

  const treeOptions = useMemo(
    () => buildFolderTreeOptions(folders, excludeIds),
    [folders, excludeIds]
  );

  const selectedOption = useMemo(
    () => treeOptions.find((opt) => opt.folder.id === value) ?? null,
    [treeOptions, value]
  );

  const trimmedQuery = query.trim().toLowerCase();
  const visibleNodes = useMemo(() => {
    if (!trimmedQuery) return treeOptions;
    return treeOptions.filter(
      (opt) =>
        opt.folder.name.toLowerCase().includes(trimmedQuery) ||
        opt.pathLabel.toLowerCase().includes(trimmedQuery)
    );
  }, [treeOptions, trimmedQuery]);

  // Flat list of selectable items in the dropdown: index 0 is "" unless filtering hides it.
  const flatItems = useMemo<Array<{ id: string; node: FolderTreeOption | null }>>(() => {
    const items: Array<{ id: string; node: FolderTreeOption | null }> = [];
    if (!trimmedQuery || emptyLabel.toLowerCase().includes(trimmedQuery)) {
      items.push({ id: "", node: null });
    }
    for (const node of visibleNodes) {
      items.push({ id: node.folder.id, node });
    }
    return items;
  }, [emptyLabel, trimmedQuery, visibleNodes]);

  useEffect(() => {
    if (!open) return;
    const idx = flatItems.findIndex((item) => item.id === value);
    setHighlightIndex(idx >= 0 ? idx : 0);
  }, [open, value, flatItems]);

  useLayoutEffect(() => {
    if (!open) {
      setMenuPos(null);
      return;
    }
    function updatePos() {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const spaceBelow = window.innerHeight - rect.bottom;
      const openAbove = spaceBelow < 280 && rect.top > spaceBelow;
      const width = Math.max(rect.width, 200);
      const left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8));
      if (openAbove) {
        setMenuPos({
          left,
          width,
          bottom: window.innerHeight - rect.top + 4,
        });
      } else {
        setMenuPos({
          left,
          width,
          top: rect.bottom + 4,
        });
      }
    }
    updatePos();
    window.addEventListener("resize", updatePos);
    window.addEventListener("scroll", updatePos, true);
    return () => {
      window.removeEventListener("resize", updatePos);
      window.removeEventListener("scroll", updatePos, true);
    };
  }, [open]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      return;
    }
    if (treeOptions.length >= 8) {
      requestAnimationFrame(() => searchInputRef.current?.focus());
    }
    function onPointerDown(e: MouseEvent) {
      const target = e.target as Node;
      if (
        rootRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    }
    function onKeyDownCapture(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        e.stopImmediatePropagation();
        setOpen(false);
        triggerRef.current?.focus();
      }
    }
    document.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDownCapture, true);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDownCapture, true);
    };
  }, [open, treeOptions.length]);

  useEffect(() => {
    if (!open) return;
    optionRefs.current.get(highlightIndex)?.scrollIntoView({ block: "nearest" });
  }, [highlightIndex, open]);

  function selectValue(nextId: string) {
    onChange(nextId);
    setOpen(false);
    requestAnimationFrame(() => triggerRef.current?.focus());
  }

  function handleKeyDown(e: React.KeyboardEvent) {
    if (!open) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        setOpen(true);
      }
      return;
    }

    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      triggerRef.current?.focus();
      return;
    }
    if (e.key === "Tab") {
      setOpen(false);
      if (menuRef.current?.contains(document.activeElement)) {
        triggerRef.current?.focus();
      }
      return;
    }
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (flatItems.length > 0) {
        setHighlightIndex((prev) => (prev + 1) % flatItems.length);
      }
      return;
    }
    if (e.key === "ArrowUp") {
      e.preventDefault();
      if (flatItems.length > 0) {
        setHighlightIndex((prev) => (prev - 1 + flatItems.length) % flatItems.length);
      }
      return;
    }
    if (e.key === "Home") {
      e.preventDefault();
      setHighlightIndex(0);
      return;
    }
    if (e.key === "End") {
      e.preventDefault();
      setHighlightIndex(Math.max(0, flatItems.length - 1));
      return;
    }
    if (e.key === "Enter" || (e.key === " " && document.activeElement !== searchInputRef.current)) {
      e.preventDefault();
      const target = flatItems[highlightIndex];
      if (target) {
        selectValue(target.id);
      }
    }
  }

  const activeDescendantId =
    open && flatItems[highlightIndex] ? `${listboxId}-opt-${highlightIndex}` : undefined;

  return (
    <div ref={rootRef} className="relative" onKeyDown={handleKeyDown}>
      <button
        ref={triggerRef}
        id={id}
        type="button"
        role="combobox"
        aria-expanded={open}
        aria-controls={listboxId}
        aria-activedescendant={activeDescendantId}
        aria-haspopup="listbox"
        onClick={() => setOpen((cur) => !cur)}
        className={
          triggerClassName ??
          "flex w-full items-center justify-between gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-left text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
        }
      >
        <span className="flex min-w-0 items-center gap-1.5">
          {selectedOption && (
            <FolderIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
          )}
          <span
            className={
              selectedOption
                ? "truncate text-[var(--text-primary)]"
                : "truncate text-[var(--text-secondary)]"
            }
          >
            {selectedOption ? selectedOption.pathLabel : emptyLabel}
          </span>
        </span>
        <ChevronDown
          aria-hidden="true"
          className={`h-4 w-4 shrink-0 text-[var(--text-muted)] transition-transform ${
            open ? "rotate-180" : ""
          }`}
        />
      </button>

      {open &&
        menuPos &&
        createPortal(
          <div
            ref={menuRef}
            onKeyDown={handleKeyDown}
            style={{
              left: menuPos.left,
              width: menuPos.width,
              ...(menuPos.top !== undefined ? { top: menuPos.top } : {}),
              ...(menuPos.bottom !== undefined ? { bottom: menuPos.bottom } : {}),
            }}
            className="fixed z-[110] overflow-hidden rounded-md border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-xl"
          >
            {treeOptions.length >= 8 && (
              <div className="border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)]/70 p-1.5">
                <div className="flex items-center gap-1.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1">
                  <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
                  <input
                    ref={searchInputRef}
                    type="text"
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder="搜尋資料夾名稱…"
                    aria-label="搜尋資料夾"
                    aria-controls={listboxId}
                    aria-activedescendant={activeDescendantId}
                    className="w-full bg-transparent text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus:outline-none"
                  />
                </div>
              </div>
            )}

            <div
              id={listboxId}
              role="listbox"
              className="max-h-60 overflow-y-auto py-1"
            >
              {flatItems.length === 0 ? (
                <div className="px-3 py-2 text-xs text-[var(--text-muted)]">找不到符合的資料夾</div>
              ) : (
                flatItems.map((item, idx) => {
                  const selected = item.id === value;
                  const highlighted = idx === highlightIndex;
                  const optId = `${listboxId}-opt-${idx}`;

                  if (!item.node) {
                    return (
                      <button
                        key="__empty__"
                        id={optId}
                        ref={(el) => {
                          if (el) optionRefs.current.set(idx, el);
                          else optionRefs.current.delete(idx);
                        }}
                        type="button"
                        role="option"
                        tabIndex={-1}
                        aria-selected={selected}
                        onMouseEnter={() => setHighlightIndex(idx)}
                        onClick={() => selectValue("")}
                        className={`flex w-full items-center justify-between gap-2 px-2.5 py-1.5 text-left text-xs transition-colors ${
                          highlighted
                            ? "bg-[var(--bg-hover)] text-[var(--text-primary)]"
                            : selected
                              ? "bg-[var(--accent)]/12 text-[var(--accent)]"
                              : "text-[var(--text-secondary)]"
                        }`}
                      >
                        <span>{emptyLabel}</span>
                        {selected && <Check aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />}
                      </button>
                    );
                  }

                  const node = item.node;
                  const isFiltering = trimmedQuery.length > 0;
                  const indentDepth = isFiltering ? 0 : Math.min(node.depth, 8);

                  return (
                    <button
                      key={node.folder.id}
                      id={optId}
                      ref={(el) => {
                        if (el) optionRefs.current.set(idx, el);
                        else optionRefs.current.delete(idx);
                      }}
                      type="button"
                      role="option"
                      tabIndex={-1}
                      aria-selected={selected}
                      title={node.pathLabel}
                      onMouseEnter={() => setHighlightIndex(idx)}
                      onClick={() => selectValue(node.folder.id)}
                      style={{ paddingLeft: `${10 + indentDepth * 16}px` }}
                      className={`relative flex w-full items-center justify-between gap-2 pr-2.5 py-1.5 text-left text-xs transition-colors ${
                        highlighted
                          ? "bg-[var(--bg-hover)] text-[var(--text-primary)]"
                          : selected
                            ? "bg-[var(--accent)]/12 text-[var(--accent)]"
                            : "text-[var(--text-primary)]"
                      }`}
                    >
                      {!isFiltering && indentDepth > 0 && (
                        <span
                          aria-hidden="true"
                          className="pointer-events-none flex items-center text-[var(--text-muted)]/60"
                          style={{
                            position: "absolute",
                            left: `${10 + (indentDepth - 1) * 16 + 5}px`,
                          }}
                        >
                          {node.isLastSibling ? "└" : "├"}
                        </span>
                      )}
                      <span className="flex min-w-0 items-center gap-1.5">
                        <FolderIcon
                          aria-hidden="true"
                          className={`h-3.5 w-3.5 shrink-0 ${
                            selected || node.hasChildren
                              ? "text-[var(--accent)]"
                              : "text-[var(--text-muted)]"
                          }`}
                        />
                        <span className="truncate font-medium">
                          {isFiltering ? node.pathLabel : node.folder.name}
                        </span>
                      </span>
                      {selected && (
                        <Check aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                      )}
                    </button>
                  );
                })
              )}
            </div>
          </div>,
          document.body
        )}
    </div>
  );
}
