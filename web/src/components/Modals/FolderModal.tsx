import { useEffect, useId, useMemo, useRef, useState } from "react";
import { ArrowRight, FolderPlus, X } from "lucide-react";
import { useInventoryStore } from "../../stores/inventoryStore";
import type { Folder } from "../../api/types";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { getAncestorFolderJumps, MAX_JUMPS } from "../../utils/jumpChain";
import { JumpChainEditor } from "./JumpChainEditor";

interface FolderModalProps {
  open: boolean;
  editingFolder?: Folder | null;
  defaultParentId?: string | null;
  onClose: () => void;
}

export function FolderModal({
  open,
  editingFolder,
  defaultParentId = null,
  onClose,
}: FolderModalProps) {
  const titleId = useId();
  const nameInputId = useId();
  const parentSelectId = useId();
  const orderInputId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const nameInputRef = useRef<HTMLInputElement>(null);

  const folders = useInventoryStore((s) => s.folders);
  const hosts = useInventoryStore((s) => s.hosts);
  const createFolder = useInventoryStore((s) => s.createFolder);
  const updateFolder = useInventoryStore((s) => s.updateFolder);

  const [name, setName] = useState("");
  const [parentId, setParentId] = useState<string>("");
  const [sortOrder, setSortOrder] = useState<number>(0);
  const [jumpHostIds, setJumpHostIds] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setError(null);
    if (editingFolder) {
      setName(editingFolder.name);
      setParentId(editingFolder.parent_id ?? "");
      setSortOrder(editingFolder.sort_order);
      setJumpHostIds(editingFolder.jump_host_ids ?? []);
    } else {
      setName("");
      setParentId(defaultParentId ?? "");
      setSortOrder(0);
      setJumpHostIds([]);
    }
  }, [open, editingFolder, defaultParentId]);

  useDialogA11y({
    open,
    onClose,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: nameInputRef,
  });

  const folderMap = useMemo(
    () => new Map(folders.map((f) => [f.id, f])),
    [folders]
  );
  const hostMap = useMemo(
    () => new Map(hosts.map((h) => [h.id, h])),
    [hosts]
  );

  if (!open) return null;

  function isDescendantOrSelf(candidateId: string): boolean {
    if (!editingFolder) return false;
    let curr: string | null = candidateId;
    const visited = new Set<string>();
    while (curr && !visited.has(curr)) {
      if (curr === editingFolder.id) return true;
      visited.add(curr);
      curr = folderMap.get(curr)?.parent_id ?? null;
    }
    return false;
  }

  const availableParents = folders.filter((f) => !isDescendantOrSelf(f.id));
  const parentInherited = getAncestorFolderJumps(parentId || null, folders);

  const previewJumpIds: string[] = [];
  const previewSeen = new Set<string>();
  for (const jid of [...parentInherited.jumpIds, ...jumpHostIds]) {
    if (!jid || previewSeen.has(jid)) continue;
    previewSeen.add(jid);
    previewJumpIds.push(jid);
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim()) {
      setError("請輸入資料夾名稱");
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const payload = {
        name: name.trim(),
        parent_id: parentId || null,
        sort_order: Number(sortOrder) || 0,
        jump_host_ids: jumpHostIds,
      };
      if (editingFolder) {
        await updateFolder(editingFolder.id, payload);
      } else {
        await createFolder(payload);
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "儲存資料夾失敗");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="flex max-h-[90vh] w-full max-w-lg flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <h2 id={titleId} className="flex items-center gap-2 text-sm font-medium text-[var(--text-primary)]">
            <FolderPlus aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            <span>{editingFolder ? "編輯資料夾" : "新增資料夾"}</span>
          </h2>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            aria-label="關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="space-y-3 overflow-y-auto overscroll-contain p-4">
          {error && (
            <div
              role="alert"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          <div>
            <label htmlFor={nameInputId} className="mb-1 block text-xs text-[var(--text-secondary)]">
              名稱 *
            </label>
            <input
              id={nameInputId}
              ref={nameInputRef}
              name="folder-name"
              type="text"
              autoComplete="off"
              spellCheck={false}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如 Production"
              className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
            />
          </div>

          <div className="grid grid-cols-3 gap-3">
            <div className="col-span-2">
              <label htmlFor={parentSelectId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                上層資料夾
              </label>
              <select
                id={parentSelectId}
                name="folder-parent"
                value={parentId}
                onChange={(e) => setParentId(e.target.value)}
                className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              >
                <option value="">（最上層）</option>
                {availableParents.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.name}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label htmlFor={orderInputId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                排序
              </label>
              <input
                id={orderInputId}
                name="folder-order"
                type="number"
                value={sortOrder}
                onChange={(e) => setSortOrder(Number(e.target.value))}
                className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />
            </div>
          </div>

          <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3">
            <div className="mb-2 flex items-center justify-between">
              <span className="text-xs font-medium text-[var(--text-primary)]">
                資料夾共用跳板機（最多 {MAX_JUMPS} 層）
              </span>
              <span className="text-[11px] text-[var(--text-muted)]">
                資料夾與子資料夾主機自動套用
              </span>
            </div>

            {parentInherited.jumpIds.length > 0 && (
              <div className="mb-2.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-[11px] text-[var(--text-secondary)]">
                <span className="text-[var(--text-muted)]">繼承自上層資料夾：</span>
                {parentInherited.sources.map((src) => (
                  <span key={src.folderId} className="mr-2 inline-flex items-center gap-1">
                    <span className="text-[var(--text-muted)]">[{src.folderName}]</span>
                    <span className="text-[var(--accent)]">
                      {src.jumpIds.map((id) => hostMap.get(id)?.name ?? id).join(" → ")}
                    </span>
                  </span>
                ))}
              </div>
            )}

            <JumpChainEditor
              hosts={hosts}
              jumpHostIds={jumpHostIds}
              onChange={setJumpHostIds}
            />

            <div className="mt-2.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
              <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 text-[var(--text-secondary)]">
                Local
              </span>
              {previewJumpIds.map((jid) => (
                <span key={jid} className="flex items-center gap-1">
                  <ArrowRight aria-hidden="true" className="h-3 w-3" />
                  <span className="rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[var(--accent)]">
                    {hostMap.get(jid)?.name ?? jid}
                  </span>
                </span>
              ))}
              <ArrowRight aria-hidden="true" className="h-3 w-3" />
              <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 font-medium text-[var(--text-primary)]">
                資料夾內主機
              </span>
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={onClose}
              disabled={submitting}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
            >
              {submitting ? "儲存中…" : editingFolder ? "儲存變更" : "建立資料夾"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
