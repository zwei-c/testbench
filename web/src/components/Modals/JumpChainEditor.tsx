import { useMemo, useState } from "react";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import type { SSHHost } from "../../api/types";
import { MAX_JUMPS } from "../../utils/jumpChain";

interface JumpChainEditorProps {
  hosts: SSHHost[];
  jumpHostIds: string[];
  onChange: (nextIds: string[]) => void;
  excludeHostId?: string;
  emptyOptionLabel?: string;
}

export function JumpChainEditor({
  hosts,
  jumpHostIds,
  onChange,
  excludeHostId,
  emptyOptionLabel = "選擇現有主機作為跳板…",
}: JumpChainEditorProps) {
  const [nextJumpId, setNextJumpId] = useState("");

  const hostMap = useMemo(
    () => new Map(hosts.map((h) => [h.id, h])),
    [hosts]
  );
  const availableJumps = useMemo(
    () =>
      hosts.filter(
        (h) =>
          (h.protocol ?? "ssh") === "ssh" &&
          h.id !== excludeHostId &&
          !jumpHostIds.includes(h.id)
      ),
    [hosts, excludeHostId, jumpHostIds]
  );

  function addJump() {
    if (!nextJumpId || jumpHostIds.length >= MAX_JUMPS) return;
    onChange([...jumpHostIds, nextJumpId]);
    setNextJumpId("");
  }

  function moveJump(idx: number, delta: -1 | 1) {
    const targetIdx = idx + delta;
    if (targetIdx < 0 || targetIdx >= jumpHostIds.length) return;
    const next = [...jumpHostIds];
    const [item] = next.splice(idx, 1);
    next.splice(targetIdx, 0, item);
    onChange(next);
  }

  function removeJump(idx: number) {
    onChange(jumpHostIds.filter((_, i) => i !== idx));
  }

  return (
    <div>
      {jumpHostIds.length > 0 && (
        <div className="mb-2.5 space-y-1.5">
          {jumpHostIds.map((jid, idx) => {
            const jh = hostMap.get(jid);
            return (
              <div
                key={jid}
                className="flex items-center justify-between rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs"
              >
                <div className="flex min-w-0 items-center gap-2">
                  <span className="font-mono-tech rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[11px] text-[var(--text-muted)]">
                    #{idx + 1}
                  </span>
                  <span className="truncate font-medium text-[var(--text-primary)]">
                    {jh ? jh.name : jid}
                  </span>
                  {jh && (
                    <span className="font-mono-tech truncate text-[11px] text-[var(--text-muted)]">
                      {jh.username}@{jh.address}:{jh.port}
                    </span>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <button
                    type="button"
                    disabled={idx === 0}
                    onClick={() => moveJump(idx, -1)}
                    title="上移跳板順序"
                    aria-label={`上移跳板 ${jh ? jh.name : jid}`}
                    className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-30"
                  >
                    <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={idx === jumpHostIds.length - 1}
                    onClick={() => moveJump(idx, 1)}
                    title="下移跳板順序"
                    aria-label={`下移跳板 ${jh ? jh.name : jid}`}
                    className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-30"
                  >
                    <ArrowDown aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => removeJump(idx)}
                    title="移除跳板"
                    aria-label={`移除跳板 ${jh ? jh.name : jid}`}
                    className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--status-error)]/15 hover:text-[var(--status-error)]"
                  >
                    <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}

      <div className="flex gap-2">
        <select
          aria-label="選擇要加入的跳板主機"
          value={nextJumpId}
          disabled={jumpHostIds.length >= MAX_JUMPS}
          onChange={(e) => setNextJumpId(e.target.value)}
          className="flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none disabled:opacity-50"
        >
          <option value="">{emptyOptionLabel}</option>
          {availableJumps.map((h) => (
            <option key={h.id} value={h.id}>
              {h.name} ({h.username}@{h.address})
            </option>
          ))}
        </select>
        <button
          type="button"
          disabled={!nextJumpId || jumpHostIds.length >= MAX_JUMPS}
          onClick={addJump}
          className="flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          加入跳板
        </button>
      </div>
    </div>
  );
}
