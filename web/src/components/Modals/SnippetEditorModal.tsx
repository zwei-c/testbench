import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Braces, Pin, Play, Terminal, TextCursorInput, X } from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useRdpStore } from "../../stores/rdpStore";
import { useSnippetStore } from "../../stores/snippetStore";
import {
  extractSnippetCategories,
  extractSnippetVariables,
} from "../../utils/snippetTemplate";

export function SnippetEditorModal() {
  const titleId = useId();
  const nameId = useId();
  const categoryId = useId();
  const categoryListId = useId();
  const commandId = useId();
  const tagsId = useId();
  const descId = useId();

  const editorState = useSnippetStore((s) => s.editorState);
  const snippets = useSnippetStore((s) => s.snippets);
  const createSnippet = useSnippetStore((s) => s.createSnippet);
  const updateSnippet = useSnippetStore((s) => s.updateSnippet);
  const closeEditor = useSnippetStore((s) => s.closeEditor);
  const showNotice = useSnippetStore((s) => s.showNotice);

  const { open, editing, initialCategory, initialCommand, initialName } =
    editorState;

  const [name, setName] = useState("");
  const [category, setCategory] = useState("");
  const [command, setCommand] = useState("");
  const [description, setDescription] = useState("");
  const [tagsText, setTagsText] = useState("");
  const [sendEnter, setSendEnter] = useState(true);
  const [pinned, setPinned] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const dialogRef = useRef<HTMLDivElement>(null);
  const nameInputRef = useRef<HTMLInputElement>(null);
  const commandRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    if (!open) return;
    setError(null);
    setSaving(false);
    if (editing) {
      setName(editing.name);
      setCategory(editing.category);
      setCommand(editing.command);
      setDescription(editing.description);
      setTagsText((editing.tags ?? []).join(", "));
      setSendEnter(editing.send_enter);
      setPinned(editing.pinned);
    } else {
      setName(initialName ?? "");
      setCategory(initialCategory ?? "");
      setCommand(initialCommand ?? "");
      setDescription("");
      setTagsText("");
      setSendEnter(true);
      setPinned(false);
    }
  }, [open, editing, initialCategory, initialCommand, initialName]);

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("snippetEditorModal", open);
    return () => {
      useRdpStore.getState().setOcclusionReason("snippetEditorModal", false);
    };
  }, [open]);

  useDialogA11y({
    open,
    onClose: closeEditor,
    disabled: saving,
    containerRef: dialogRef,
    initialFocusRef: nameInputRef,
  });

  const existingCategories = useMemo(
    () => extractSnippetCategories(snippets).categories.map((c) => c.name),
    [snippets]
  );

  const detectedVars = useMemo(
    () => extractSnippetVariables(command),
    [command]
  );

  if (!open) return null;

  function insertPlaceholder() {
    const el = commandRef.current;
    const token = "{{變數:預設值}}";
    if (!el) {
      setCommand((prev) => prev + token);
      return;
    }
    const start = el.selectionStart ?? command.length;
    const end = el.selectionEnd ?? command.length;
    const next = command.slice(0, start) + token + command.slice(end);
    setCommand(next);
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(start + 2, start + 4);
    });
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);

    const trimmedName = name.trim();
    if (!trimmedName) {
      setError("請輸入指令名稱");
      return;
    }
    if (!command.trim()) {
      setError("請輸入指令內容");
      return;
    }

    const tags = tagsText
      .split(/[,，]/)
      .map((t) => t.trim())
      .filter(Boolean);

    setSaving(true);
    try {
      const payload = {
        name: trimmedName,
        category: category.trim(),
        command,
        description: description.trim(),
        tags,
        send_enter: sendEnter,
        pinned,
        sort_order: editing?.sort_order ?? 0,
      };
      if (editing) {
        await updateSnippet(editing.id, payload);
        showNotice("success", "已更新常用指令", trimmedName);
      } else {
        await createSnippet(payload);
        showNotice("success", "已新增常用指令", trimmedName);
      }
      closeEditor();
    } catch (err) {
      setError(err instanceof Error ? err.message : "儲存常用指令失敗");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[1px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !saving) {
          closeEditor();
        }
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className="flex max-h-[90vh] w-full max-w-lg flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-elevated)] shadow-2xl outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <div className="flex items-center gap-2">
            <Terminal
              aria-hidden="true"
              className="h-4 w-4 text-[var(--accent)]"
            />
            <h2
              id={titleId}
              className="text-sm font-semibold text-[var(--text-primary)]"
            >
              {editing ? "編輯常用指令" : "新增常用指令"}
            </h2>
          </div>
          <button
            type="button"
            onClick={closeEditor}
            disabled={saving}
            aria-label="關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <form
          onSubmit={(e) => void handleSubmit(e)}
          className="flex min-h-0 flex-1 flex-col"
        >
          <div className="space-y-3 overflow-y-auto px-4 py-3.5 text-xs">
            {error && (
              <div
                role="alert"
                className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-[var(--status-error)]"
              >
                {error}
              </div>
            )}

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <label
                  htmlFor={nameId}
                  className="block font-medium text-[var(--text-secondary)]"
                >
                  名稱 <span className="text-[var(--status-error)]">*</span>
                </label>
                <input
                  ref={nameInputRef}
                  id={nameId}
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="例如：查看 GPU 狀態"
                  maxLength={120}
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>

              <div className="space-y-1">
                <label
                  htmlFor={categoryId}
                  className="block font-medium text-[var(--text-secondary)]"
                >
                  分類
                </label>
                <input
                  id={categoryId}
                  list={categoryListId}
                  type="text"
                  value={category}
                  onChange={(e) => setCategory(e.target.value)}
                  placeholder="例如：Docker、Systemd、網路"
                  maxLength={64}
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
                <datalist id={categoryListId}>
                  {existingCategories.map((cat) => (
                    <option key={cat} value={cat} />
                  ))}
                </datalist>
              </div>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <label
                  htmlFor={commandId}
                  className="font-medium text-[var(--text-secondary)]"
                >
                  指令內容（支援多行與變數模板）{" "}
                  <span className="text-[var(--status-error)]">*</span>
                </label>
                <button
                  type="button"
                  onClick={insertPlaceholder}
                  className="inline-flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-0.5 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                >
                  <Braces aria-hidden="true" className="h-3 w-3 text-[var(--accent)]" />
                  插入變數
                </button>
              </div>
              <textarea
                ref={commandRef}
                id={commandId}
                rows={5}
                spellCheck={false}
                value={command}
                onChange={(e) => setCommand(e.target.value)}
                placeholder={
                  "例如：journalctl -u {{service:nginx}} -n {{lines:100}} -f\n也可輸入多行腳本，執行時依序送出。"
                }
                className="w-full resize-y rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-2 font-mono text-xs leading-relaxed text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />
              <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-muted)]">
                <span>
                  語法：<code className="text-[var(--text-secondary)]">{"{{名稱}}"}</code> 或{" "}
                  <code className="text-[var(--text-secondary)]">{"{{名稱:預設值}}"}</code>
                </span>
                {detectedVars.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1">
                    <span>偵測變數：</span>
                    {detectedVars.map((v) => (
                      <span
                        key={v.name}
                        className="rounded border border-[var(--accent)]/30 bg-[var(--accent)]/10 px-1.5 py-0.5 font-mono text-[10px] text-[var(--accent)]"
                      >
                        {v.defaultValue ? `${v.name}=${v.defaultValue}` : v.name}
                      </span>
                    ))}
                  </div>
                )}
              </div>
            </div>

            {/* Default execution behavior */}
            <div className="space-y-1.5">
              <div className="font-medium text-[var(--text-secondary)]">
                預設送出方式
              </div>
              <div className="grid grid-cols-2 gap-2">
                <button
                  type="button"
                  onClick={() => setSendEnter(true)}
                  className={`flex items-center gap-2 rounded border px-2.5 py-2 text-left transition-colors ${
                    sendEnter
                      ? "border-[var(--accent)] bg-[var(--accent)]/12 text-[var(--text-primary)]"
                      : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:text-[var(--text-secondary)]"
                  }`}
                >
                  <Play
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 shrink-0 ${
                      sendEnter ? "text-[var(--accent)]" : ""
                    }`}
                  />
                  <div>
                    <div className="font-medium">直接執行</div>
                    <div className="text-[10px] opacity-80">自動送出 Enter</div>
                  </div>
                </button>
                <button
                  type="button"
                  onClick={() => setSendEnter(false)}
                  className={`flex items-center gap-2 rounded border px-2.5 py-2 text-left transition-colors ${
                    !sendEnter
                      ? "border-[var(--accent)] bg-[var(--accent)]/12 text-[var(--text-primary)]"
                      : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] text-[var(--text-muted)] hover:text-[var(--text-secondary)]"
                  }`}
                >
                  <TextCursorInput
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 shrink-0 ${
                      !sendEnter ? "text-[var(--accent)]" : ""
                    }`}
                  />
                  <div>
                    <div className="font-medium">僅填入不執行</div>
                    <div className="text-[10px] opacity-80">貼入命令列待確認</div>
                  </div>
                </button>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <label
                  htmlFor={tagsId}
                  className="block font-medium text-[var(--text-secondary)]"
                >
                  標籤（逗號分隔）
                </label>
                <input
                  id={tagsId}
                  type="text"
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                  placeholder="例如：gpu, debug, prod"
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>

              <div className="flex items-end pb-1">
                <label className="flex cursor-pointer items-center gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] select-none hover:bg-[var(--bg-hover)]">
                  <input
                    type="checkbox"
                    checked={pinned}
                    onChange={(e) => setPinned(e.target.checked)}
                    className="accent-[var(--accent)]"
                  />
                  <Pin
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 ${
                      pinned ? "text-[var(--status-warn)]" : "text-[var(--text-muted)]"
                    }`}
                  />
                  <span>釘選置頂</span>
                </label>
              </div>
            </div>

            <div className="space-y-1">
              <label
                htmlFor={descId}
                className="block font-medium text-[var(--text-secondary)]"
              >
                說明備註（選填）
              </label>
              <input
                id={descId}
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="簡短記錄用途或注意事項"
                maxLength={500}
                className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />
            </div>
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-[var(--border-subtle)] px-4 py-3">
            <button
              type="button"
              onClick={closeEditor}
              disabled={saving}
              className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
            >
              {saving ? "儲存中…" : editing ? "儲存變更" : "新增指令"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
