import { useCallback, useEffect, useId, useRef, useState } from "react";
import { ShieldAlert, X } from "lucide-react";
import { api } from "../../api/client";
import { eventHub } from "../../api/eventHub";
import type { AuthChallenge } from "../../api/types";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useRdpStore } from "../../stores/rdpStore";

interface AuthChallengeModalProps {
  isPopout?: boolean;
  rdpPanelId?: string;
}

export function AuthChallengeModal({
  isPopout = false,
  rdpPanelId,
}: AuthChallengeModalProps) {
  const titleId = useId();
  const baseInputId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const firstInputRef = useRef<HTMLInputElement>(null);

  const [queue, setQueue] = useState<AuthChallenge[]>([]);
  const [answers, setAnswers] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    return eventHub.subscribe<{ challenges?: AuthChallenge[] }>("auth", (env) => {
      const challenges = env.data?.challenges;
      if (Array.isArray(challenges)) {
        setQueue(challenges);
      }
    });
  }, []);

  const active = queue[0] ?? null;
  const activeId = active?.id ?? null;

  useEffect(() => {
    if (rdpPanelId) {
      useRdpStore
        .getState()
        .setPanelOcclusionReason(rdpPanelId, "auth", queue.length > 0);
      return () => {
        useRdpStore.getState().setPanelOcclusionReason(rdpPanelId, "auth", false);
      };
    }
    if (isPopout) return;
    useRdpStore.getState().setOcclusionReason("auth", queue.length > 0);
    return () => {
      useRdpStore.getState().setOcclusionReason("auth", false);
    };
  }, [isPopout, queue.length, rdpPanelId]);

  useEffect(() => {
    if (!active) {
      setAnswers([]);
      setError(null);
      setSubmitting(false);
      return;
    }
    setAnswers(active.questions.map(() => ""));
    setError(null);
    setSubmitting(false);
  }, [activeId]);

  const handleCancel = useCallback(async () => {
    if (!active || submitting) return;
    setSubmitting(true);
    try {
      await api.authChallenges.respond(active.id, [], true);
    } catch {
      // Challenge may have expired or already closed.
    } finally {
      setQueue((prev) => prev.filter((item) => item.id !== active.id));
      setSubmitting(false);
    }
  }, [active, submitting]);

  useDialogA11y({
    open: active !== null,
    onClose: () => void handleCancel(),
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: firstInputRef,
  });

  if (!active) return null;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!active || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authChallenges.respond(active.id, answers, false);
      setQueue((prev) => prev.filter((item) => item.id !== active.id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "送出驗證失敗");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-[80] flex items-center justify-center bg-black/70 p-4"
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-md rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <div className="flex items-center gap-2">
            <ShieldAlert aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            <h2 id={titleId} className="text-sm font-semibold text-[var(--text-primary)]">
              2FA / 互動身份驗證
            </h2>
            {queue.length > 1 && (
              <span className="rounded bg-[var(--accent)]/15 px-1.5 py-0.5 text-[11px] font-medium text-[var(--accent)]">
                +{queue.length - 1} 等待中
              </span>
            )}
          </div>
          <button
            type="button"
            onClick={() => void handleCancel()}
            disabled={submitting}
            title="取消連線"
            aria-label="取消連線"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="max-h-[75vh] space-y-3 overflow-y-auto overscroll-contain p-4">
          <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2 text-xs">
            <div className="font-medium text-[var(--text-primary)]">
              {active.host_name || active.host_address}
            </div>
            <div className="font-mono-tech mt-0.5 text-[11px] text-[var(--text-muted)]">
              {active.user}@{active.host_address}
            </div>
          </div>

          {active.instruction.trim() !== "" && (
            <pre className="font-mono-tech max-h-32 overflow-y-auto whitespace-pre-wrap rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2.5 text-[11px] text-[var(--text-secondary)]">
              {active.instruction}
            </pre>
          )}

          {error && (
            <div
              role="alert"
              className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          <div className="space-y-2.5">
            {active.questions.map((question, idx) => {
              const inputId = `${baseInputId}-${idx}`;
              return (
                <div key={idx}>
                  <label htmlFor={inputId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                    {question || `驗證問題 ${idx + 1}`}
                  </label>
                  <input
                    id={inputId}
                    ref={idx === 0 ? firstInputRef : undefined}
                    name={`challenge-${idx}`}
                    type={active.echos[idx] ? "text" : "password"}
                    autoComplete="one-time-code"
                    spellCheck={false}
                    value={answers[idx] ?? ""}
                    onChange={(e) => {
                      const next = [...answers];
                      next[idx] = e.target.value;
                      setAnswers(next);
                    }}
                    placeholder={active.echos[idx] ? "輸入驗證回應…" : "輸入驗證碼…"}
                    className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  />
                </div>
              );
            })}
          </div>

          <p className="text-[11px] text-[var(--text-muted)]">
            若已於憑證設定 TOTP 金鑰，系統會優先自動填入；如遇 Duo 選單或重試挑戰，請依提示回覆。
          </p>

          <div className="flex justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={() => void handleCancel()}
              disabled={submitting}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
            >
              取消連線
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
            >
              {submitting ? "驗證中…" : "送出驗證"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
