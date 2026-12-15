import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Braces,
  Copy,
  CopyPlus,
  Pencil,
  Pin,
  Play,
  Plus,
  Radio,
  Search,
  Terminal,
  TextCursorInput,
  Trash2,
  X,
} from "lucide-react";
import type { CommandSnippet } from "../../api/types";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { usePopoutStore } from "../../stores/popoutStore";
import { useRdpStore } from "../../stores/rdpStore";
import {
  resolveTargetTerminalPanelId,
  useSnippetStore,
} from "../../stores/snippetStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { clampMenuPosition } from "../../utils/sftpHelpers";
import {
  UNCATEGORIZED_KEY,
  extractSnippetCategories,
  extractSnippetVariables,
  filterAndSortSnippets,
  isMultilineCommand,
  type SnippetSortMode,
} from "../../utils/snippetTemplate";
import { ConfirmActionModal } from "../Modals/ConfirmActionModal";

export function SnippetsPane() {
  const snippets = useSnippetStore((s) => s.snippets);
  const loading = useSnippetStore((s) => s.loading);
  const error = useSnippetStore((s) => s.error);
  const fetchSnippets = useSnippetStore((s) => s.fetchSnippets);
  const openCreateEditor = useSnippetStore((s) => s.openCreateEditor);
  const openEditEditor = useSnippetStore((s) => s.openEditEditor);
  const deleteSnippet = useSnippetStore((s) => s.deleteSnippet);
  const togglePin = useSnippetStore((s) => s.togglePin);
  const triggerSnippet = useSnippetStore((s) => s.triggerSnippet);
  const showNotice = useSnippetStore((s) => s.showNotice);

  const activePanelId = useTerminalStore((s) => s.activePanelId);
  const termPanels = useTerminalStore((s) => s.panels);
  const popouts = usePopoutStore((s) => s.popouts);
  const broadcastMode = useBroadcastStore((s) => s.mode);

  const [query, setQuery] = useState("");
  const [selectedCategory, setSelectedCategory] = useState("");
  const [pinnedOnly, setPinnedOnly] = useState(false);
  const [sortBy, setSortBy] = useState<SnippetSortMode>("default");
  const [pendingDelete, setPendingDelete] = useState<CommandSnippet | null>(
    null
  );
  const [ctxMenu, setCtxMenu] = useState<{
    snippet: CommandSnippet;
    x: number;
    y: number;
  } | null>(null);
  const ctxMenuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    useRdpStore
      .getState()
      .setOcclusionReason(
        "snippetMenu",
        ctxMenu !== null || pendingDelete !== null
      );
    return () => {
      useRdpStore.getState().setOcclusionReason("snippetMenu", false);
    };
  }, [ctxMenu, pendingDelete]);

  useEffect(() => {
    if (!ctxMenu) return;
    function onMouseDown(e: MouseEvent) {
      if (ctxMenuRef.current?.contains(e.target as Node)) return;
      setCtxMenu(null);
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setCtxMenu(null);
      }
    }
    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
    };
  }, [ctxMenu]);

  const { categories, uncategorizedCount } = useMemo(
    () => extractSnippetCategories(snippets),
    [snippets]
  );

  // Reset category filter if deleted / renamed out of existence.
  useEffect(() => {
    if (!selectedCategory) return;
    if (selectedCategory === UNCATEGORIZED_KEY) {
      if (uncategorizedCount === 0) setSelectedCategory("");
      return;
    }
    if (!categories.some((c) => c.name === selectedCategory)) {
      setSelectedCategory("");
    }
  }, [categories, selectedCategory, uncategorizedCount]);

  const filteredSnippets = useMemo(
    () =>
      filterAndSortSnippets(snippets, {
        query,
        category: selectedCategory,
        pinnedOnly,
        sortBy,
      }),
    [snippets, query, selectedCategory, pinnedOnly, sortBy]
  );

  const targetPanelId = useMemo(
    () => resolveTargetTerminalPanelId(),
    // Re-evaluate when active panel, panels map, or popouts change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [activePanelId, termPanels, popouts]
  );
  const targetMeta = targetPanelId ? termPanels[targetPanelId] : undefined;

  async function handleCopyCommand(snippet: CommandSnippet) {
    try {
      await navigator.clipboard.writeText(snippet.command);
      showNotice("success", "已複製指令", snippet.name);
    } catch {
      showNotice("error", "複製失敗", "瀏覽器未授權剪貼簿存取");
    }
  }

  function handleDuplicate(snippet: CommandSnippet) {
    openCreateEditor({
      name: `${snippet.name} (複本)`,
      category: snippet.category,
      command: snippet.command,
    });
  }

  function openContextMenu(e: React.MouseEvent, snippet: CommandSnippet) {
    e.preventDefault();
    const pos = clampMenuPosition(
      e.clientX,
      e.clientY,
      window.innerWidth,
      window.innerHeight,
      188,
      240
    );
    setCtxMenu({ snippet, x: pos.left, y: pos.top });
  }

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {/* Search + Primary Actions */}
      <div className="space-y-2 border-b border-[var(--border-subtle)] p-2.5">
        <div className="relative flex items-center">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-[var(--text-muted)]"
          />
          <input
            type="text"
            aria-label="搜尋常用指令"
            autoComplete="off"
            spellCheck={false}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜尋名稱 / 指令 / 標籤…"
            className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] py-1.5 pr-7 pl-8 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
          />
          {query && (
            <button
              type="button"
              onClick={() => setQuery("")}
              aria-label="清除搜尋"
              className="absolute right-2 rounded p-0.5 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() =>
              openCreateEditor({
                category:
                  selectedCategory && selectedCategory !== UNCATEGORIZED_KEY
                    ? selectedCategory
                    : undefined,
              })
            }
            className="flex flex-1 items-center justify-center gap-1 rounded bg-[var(--accent)] px-2 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            新增指令
          </button>

          <button
            type="button"
            onClick={() => setPinnedOnly((v) => !v)}
            title={pinnedOnly ? "顯示全部指令" : "僅顯示釘選指令"}
            aria-pressed={pinnedOnly}
            className={`rounded border px-2 py-1.5 text-xs transition-colors ${
              pinnedOnly
                ? "border-[var(--status-warn)]/50 bg-[var(--status-warn)]/15 text-[var(--status-warn)]"
                : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            }`}
          >
            <Pin aria-hidden="true" className="h-3.5 w-3.5" />
          </button>

          <select
            aria-label="排序方式"
            value={sortBy}
            onChange={(e) => setSortBy(e.target.value as SnippetSortMode)}
            className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-1.5 text-[11px] text-[var(--text-secondary)] focus-visible:border-[var(--accent)] focus-visible:outline-none"
          >
            <option value="default">預設</option>
            <option value="recent">最近使用</option>
            <option value="frequent">最常用</option>
          </select>
        </div>

        {/* Category Pills */}
        {(categories.length > 0 || uncategorizedCount > 0) && (
          <div className="flex flex-wrap gap-1 pt-0.5">
              <button
                type="button"
                onClick={() => setSelectedCategory("")}
                className={`rounded-full px-2 py-0.5 text-[10px] font-medium transition-colors ${
                  selectedCategory === ""
                    ? "bg-[var(--accent)] text-white"
                    : "bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                }`}
              >
                全部 ({snippets.length})
              </button>
              {categories.map((cat) => (
                <button
                  key={cat.name}
                  type="button"
                  onClick={() =>
                    setSelectedCategory((cur) =>
                      cur === cat.name ? "" : cat.name
                    )
                  }
                  className={`max-w-[140px] truncate rounded-full px-2 py-0.5 text-[10px] font-medium transition-colors ${
                    selectedCategory === cat.name
                      ? "bg-[var(--accent)] text-white"
                      : "bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  {cat.name} ({cat.count})
                </button>
              ))}
              {uncategorizedCount > 0 && (
                <button
                  type="button"
                  onClick={() =>
                    setSelectedCategory((cur) =>
                      cur === UNCATEGORIZED_KEY ? "" : UNCATEGORIZED_KEY
                    )
                  }
                  className={`rounded-full px-2 py-0.5 text-[10px] font-medium transition-colors ${
                    selectedCategory === UNCATEGORIZED_KEY
                      ? "bg-[var(--accent)] text-white"
                      : "bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  未分類 ({uncategorizedCount})
                </button>
              )}
            </div>
          )}
      </div>

      {/* Target Terminal / Broadcast Status Bar */}
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-canvas)]/60 px-2.5 py-1.5 text-[11px]">
        <div className="flex min-w-0 items-center gap-1.5">
          <span
            aria-hidden="true"
            className={`h-1.5 w-1.5 shrink-0 rounded-full ${
              targetMeta
                ? "bg-[var(--status-active)]"
                : "bg-[var(--text-muted)]/50"
            }`}
          />
          <span className="truncate text-[var(--text-muted)]">
            {targetMeta
              ? `目標：${targetMeta.hostName}`
              : "無作用中 SSH 終端（點擊將複製）"}
          </span>
        </div>
        {broadcastMode !== "off" && targetMeta && (
          <span
            title="廣播模式啟用中，執行指令將同步送往多個終端"
            className="inline-flex shrink-0 items-center gap-1 rounded bg-[var(--status-warn)]/15 px-1.5 py-0.5 text-[10px] font-medium text-[var(--status-warn)]"
          >
            <Radio aria-hidden="true" className="h-3 w-3" />
            廣播中
          </span>
        )}
      </div>

      {/* Snippets List */}
      <div className="min-h-0 flex-1 overflow-y-auto p-2">
        {error ? (
          <div className="m-1 space-y-2 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 p-3 text-xs">
            <div className="font-medium text-[var(--status-error)]">
              無法載入常用指令
            </div>
            <div className="break-all text-[11px] text-[var(--text-muted)]">
              {error}
            </div>
            <button
              type="button"
              onClick={() => void fetchSnippets()}
              className="rounded bg-[var(--bg-elevated)] px-2.5 py-1 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              重新載入
            </button>
          </div>
        ) : loading && snippets.length === 0 ? (
          <div className="py-10 text-center text-xs text-[var(--text-muted)]">
            載入常用指令中…
          </div>
        ) : snippets.length === 0 ? (
          <div className="flex flex-col items-center justify-center px-3 py-10 text-center">
            <div className="mb-2.5 rounded-full bg-[var(--bg-elevated)] p-2.5 text-[var(--accent)]">
              <Terminal aria-hidden="true" className="h-5 w-5" />
            </div>
            <div className="text-xs font-medium text-[var(--text-primary)]">
              尚未建立常用指令
            </div>
            <p className="mt-1 text-[11px] leading-relaxed text-[var(--text-muted)]">
              儲存常用 Linux 指令或多行腳本，支援{" "}
              <code className="text-[var(--text-secondary)]">{"{{參數}}"}</code>{" "}
              模板並一鍵送往終端機執行。
            </p>
            <button
              type="button"
              onClick={() => openCreateEditor()}
              className="mt-3 inline-flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              新增第一條指令
            </button>
          </div>
        ) : filteredSnippets.length === 0 ? (
          <div className="py-10 text-center text-xs text-[var(--text-muted)]">
            找不到符合篩選條件的指令
          </div>
        ) : (
          <div className="space-y-1.5">
            {filteredSnippets.map((sn) => {
              const varCount = extractSnippetVariables(sn.command).length;
              const multiline = isMultilineCommand(sn.command);

              return (
                <div
                  key={sn.id}
                  onDoubleClick={(e) => {
                    if ((e.target as HTMLElement).closest("button")) return;
                    void triggerSnippet(sn);
                  }}
                  onContextMenu={(e) => openContextMenu(e, sn)}
                  title="雙擊依預設方式執行／填入，右鍵開啟更多操作"
                  className="group rounded-md border border-[var(--border-subtle)] bg-[var(--bg-elevated)]/65 p-2 transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-elevated)]"
                >
                  {/* Header Row */}
                  <div className="flex items-start justify-between gap-1.5">
                    <div className="flex min-w-0 flex-1 items-center gap-1.5">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void togglePin(sn);
                        }}
                        title={sn.pinned ? "取消釘選" : "釘選置頂"}
                        aria-label={sn.pinned ? "取消釘選" : "釘選置頂"}
                        className={`shrink-0 rounded p-0.5 transition-colors ${
                          sn.pinned
                            ? "text-[var(--status-warn)] hover:bg-[var(--bg-hover)]"
                            : "text-[var(--text-muted)]/40 opacity-0 group-hover:opacity-100 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                        }`}
                      >
                        <Pin aria-hidden="true" className="h-3 w-3" />
                      </button>
                      <span className="truncate text-xs font-medium text-[var(--text-primary)]">
                        {sn.name}
                      </span>
                    </div>

                    {/* Quick Action Buttons */}
                    <div className="flex shrink-0 items-center gap-0.5">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void triggerSnippet(sn, { execute: true });
                        }}
                        title="送出並執行 (Enter)"
                        aria-label={`執行 ${sn.name}`}
                        className="rounded p-1 text-[var(--accent)] hover:bg-[var(--accent)]/15"
                      >
                        <Play aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void triggerSnippet(sn, { execute: false });
                        }}
                        title="僅填入終端機（不自動執行）"
                        aria-label={`填入 ${sn.name}`}
                        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <TextCursorInput
                          aria-hidden="true"
                          className="h-3.5 w-3.5"
                        />
                      </button>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void handleCopyCommand(sn);
                        }}
                        title="複製指令"
                        aria-label={`複製 ${sn.name}`}
                        className="rounded p-1 text-[var(--text-muted)] opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <Copy aria-hidden="true" className="h-3 w-3" />
                      </button>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          openEditEditor(sn);
                        }}
                        title="編輯指令"
                        aria-label={`編輯 ${sn.name}`}
                        className="rounded p-1 text-[var(--text-muted)] opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <Pencil aria-hidden="true" className="h-3 w-3" />
                      </button>
                    </div>
                  </div>

                  {/* Command Preview */}
                  <pre className="mt-1.5 line-clamp-2 overflow-hidden rounded bg-[var(--bg-canvas)] px-2 py-1 font-mono text-[11px] leading-snug whitespace-pre-wrap break-all text-[var(--text-secondary)]">
                    {sn.command}
                  </pre>

                  {/* Meta Badges */}
                  <div className="mt-1.5 flex flex-wrap items-center gap-1 text-[10px]">
                    {sn.category && (
                      <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 text-[var(--text-secondary)]">
                        {sn.category}
                      </span>
                    )}
                    {!sn.send_enter && (
                      <span className="rounded border border-[var(--border-subtle)] px-1.5 py-0.5 text-[var(--text-muted)]">
                        預設僅填入
                      </span>
                    )}
                    {varCount > 0 && (
                      <span className="inline-flex items-center gap-0.5 rounded bg-[var(--accent)]/12 px-1.5 py-0.5 text-[var(--accent)]">
                        <Braces aria-hidden="true" className="h-2.5 w-2.5" />
                        {varCount} 參數
                      </span>
                    )}
                    {multiline && (
                      <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 text-[var(--text-muted)]">
                        多行
                      </span>
                    )}
                    {(sn.tags ?? []).slice(0, 3).map((tag) => (
                      <span
                        key={tag}
                        className="rounded bg-[var(--bg-canvas)] px-1.5 py-0.5 text-[var(--text-muted)]"
                      >
                        #{tag}
                      </span>
                    ))}
                  </div>

                  {sn.description && (
                    <div className="mt-1 truncate text-[11px] text-[var(--text-muted)]">
                      {sn.description}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Context Menu */}
      {ctxMenu &&
        createPortal(
          <div
            ref={ctxMenuRef}
            role="menu"
            style={{ left: ctxMenu.x, top: ctxMenu.y }}
            className="fixed z-[110] w-48 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-1 text-xs shadow-2xl"
          >
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                void triggerSnippet(sn, { execute: true });
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Play aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
              送出並執行
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                void triggerSnippet(sn, { execute: false });
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <TextCursorInput aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              僅填入終端機
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                void handleCopyCommand(sn);
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Copy aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              複製指令內容
            </button>
            <div className="my-1 border-t border-[var(--border-subtle)]" />
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                void togglePin(sn);
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Pin aria-hidden="true" className="h-3.5 w-3.5 text-[var(--status-warn)]" />
              {ctxMenu.snippet.pinned ? "取消釘選" : "釘選置頂"}
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                handleDuplicate(sn);
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <CopyPlus aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              複製為新指令
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                openEditEditor(sn);
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
            >
              <Pencil aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              編輯
            </button>
            <div className="my-1 border-t border-[var(--border-subtle)]" />
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const sn = ctxMenu.snippet;
                setCtxMenu(null);
                setPendingDelete(sn);
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-[var(--status-error)] hover:bg-[var(--status-error)]/10"
            >
              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
              刪除
            </button>
          </div>,
          document.body
        )}

      <ConfirmActionModal
        open={pendingDelete !== null}
        title="刪除常用指令"
        description={
          pendingDelete
            ? `確定要刪除「${pendingDelete.name}」嗎？此操作無法復原。`
            : ""
        }
        confirmLabel="刪除"
        danger
        onClose={() => setPendingDelete(null)}
        onConfirm={async () => {
          if (!pendingDelete) return;
          const target = pendingDelete;
          await deleteSnippet(target.id);
          setPendingDelete(null);
          showNotice("info", "已刪除常用指令", target.name);
        }}
      />
    </div>
  );
}
