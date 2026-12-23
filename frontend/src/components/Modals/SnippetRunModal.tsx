import { useEffect, useId, useMemo, useRef, useState } from "react";
import {
  Braces,
  Copy,
  Play,
  Radio,
  TextCursorInput,
  X,
} from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useBroadcastStore } from "../../stores/broadcastStore";
import { useRdpStore } from "../../stores/rdpStore";
import {
  resolveTargetTerminalPanelId,
  useSnippetStore,
} from "../../stores/snippetStore";
import { useTerminalStore } from "../../stores/terminalStore";
import {
  extractSnippetVariables,
  renderSnippetCommand,
} from "../../utils/snippetTemplate";

export function SnippetRunModal() {
  const titleId = useId();

  const runState = useSnippetStore((s) => s.runState);
  const lastVarValues = useSnippetStore((s) => s.lastVarValues);
  const closeRunModal = useSnippetStore((s) => s.closeRunModal);
  const executeResolvedSnippet = useSnippetStore(
    (s) => s.executeResolvedSnippet
  );
  const showNotice = useSnippetStore((s) => s.showNotice);

  const termPanels = useTerminalStore((s) => s.panels);
  const broadcastMode = useBroadcastStore((s) => s.mode);

  const { open, snippet, panelId, executeOverride } = runState;

  const variables = useMemo(
    () => (snippet ? extractSnippetVariables(snippet.command) : []),
    [snippet]
  );

  const [values, setValues] = useState<Record<string, string>>({});
  const [executeMode, setExecuteMode] = useState(true);
  const dialogRef = useRef<HTMLDivElement>(null);
  const firstInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open || !snippet) return;
    const remembered = lastVarValues[snippet.id] ?? {};
    const init: Record<string, string> = {};
    for (const v of extractSnippetVariables(snippet.command)) {
      init[v.name] = remembered[v.name] ?? v.defaultValue;
    }
    setValues(init);
    setExecuteMode(
      executeOverride !== null ? executeOverride : snippet.send_enter
    );
  }, [open, snippet, executeOverride, lastVarValues]);

  useEffect(() => {
    useRdpStore.getState().setOcclusionReason("snippetRunModal", open);
    return () => {
      useRdpStore.getState().setOcclusionReason("snippetRunModal", false);
    };
  }, [open]);

  useDialogA11y({
    open,
    onClose: closeRunModal,
    containerRef: dialogRef,
    initialFocusRef: firstInputRef,
  });

  const resolvedCommand = useMemo(
    () => (snippet ? renderSnippetCommand(snippet.command, values) : ""),
    [snippet, values]
  );

  const targetPanelId = useMemo(
    () => (open ? resolveTargetTerminalPanelId(panelId) : null),
    [open, panelId, termPanels]
  );
  const targetMeta = targetPanelId ? termPanels[targetPanelId] : undefined;

  if (!open || !snippet) return null;

  async function handleRun(runExecute: boolean) {
    if (!snippet) return;
    closeRunModal();
    await executeResolvedSnippet(snippet, resolvedCommand, {
      panelId,
      execute: runExecute,
      varValues: values,
    });
  }

  async function handleCopy() {
    if (!snippet) return;
    try {
      await navigator.clipboard.writeText(resolvedCommand);
      showNotice("success", "已複製展開後的指令", snippet.name);
      closeRunModal();
    } catch {
      showNotice("error", "複製失敗", "瀏覽器未授權剪貼簿存取");
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[1px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) {
          closeRunModal();
        }
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className="flex max-h-[88vh] w-full max-w-lg flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-elevated)] shadow-2xl outline-none"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <Braces
              aria-hidden="true"
              className="h-4 w-4 shrink-0 text-[var(--accent)]"
            />
            <div className="min-w-0">
              <h2
                id={titleId}
                className="truncate text-sm font-semibold text-[var(--text-primary)]"
              >
                填入指令參數：{snippet.name}
              </h2>
              <div className="truncate text-[11px] text-[var(--text-muted)]">
                {targetMeta
                  ? `目標終端：${targetMeta.hostName} (${targetMeta.hostAddress})`
                  : "目前無連線中的 SSH 終端（可先複製或開啟終端後執行）"}
              </div>
            </div>
          </div>
          <button
            type="button"
            onClick={closeRunModal}
            aria-label="關閉"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            void handleRun(executeMode);
          }}
          className="flex min-h-0 flex-1 flex-col"
        >
          <div className="space-y-3 overflow-y-auto px-4 py-3.5 text-xs">
            {broadcastMode !== "off" && targetMeta && (
              <div className="flex items-center gap-2 rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-2.5 py-2 text-[11px] text-[var(--status-warn)]">
                <Radio aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                <span>
                  廣播模式啟用中：此指令將同步送往所有符合條件的終端機分頁。
                </span>
              </div>
            )}

            <div className="space-y-2.5">
              {variables.map((v, idx) => (
                <div key={v.name} className="space-y-1">
                  <label className="flex items-center justify-between gap-2 font-medium text-[var(--text-secondary)]">
                    <span className="font-mono text-[var(--text-primary)]">
                      {v.name}
                    </span>
                    {v.defaultValue && (
                      <span className="text-[10px] font-normal text-[var(--text-muted)]">
                        預設：{v.defaultValue}
                      </span>
                    )}
                  </label>
                  <input
                    ref={idx === 0 ? firstInputRef : undefined}
                    type="text"
                    spellCheck={false}
                    value={values[v.name] ?? ""}
                    onChange={(e) =>
                      setValues((prev) => ({
                        ...prev,
                        [v.name]: e.target.value,
                      }))
                    }
                    placeholder={v.defaultValue || `請輸入 ${v.name}`}
                    className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  />
                </div>
              ))}
            </div>

            <div className="space-y-1">
              <div className="text-[11px] font-medium text-[var(--text-secondary)]">
                指令預覽
              </div>
              <pre className="max-h-36 overflow-auto rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all text-[var(--text-primary)]">
                {resolvedCommand}
              </pre>
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] px-4 py-3">
            <button
              type="button"
              onClick={() => void handleCopy()}
              className="inline-flex items-center gap-1.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              複製
            </button>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={closeRunModal}
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                取消
              </button>
              <button
                type={executeMode ? "button" : "submit"}
                onClick={executeMode ? () => void handleRun(false) : undefined}
                className={`inline-flex items-center gap-1.5 rounded border px-3 py-1.5 text-xs font-medium transition-colors ${
                  !executeMode
                    ? "border-[var(--accent)] bg-[var(--accent)] text-white hover:bg-[var(--accent-hover)]"
                    : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                }`}
              >
                <TextCursorInput aria-hidden="true" className="h-3.5 w-3.5" />
                僅填入
              </button>
              <button
                type={executeMode ? "submit" : "button"}
                onClick={executeMode ? undefined : () => void handleRun(true)}
                className={`inline-flex items-center gap-1.5 rounded px-3.5 py-1.5 text-xs font-medium transition-colors ${
                  executeMode
                    ? "bg-[var(--accent)] text-white hover:bg-[var(--accent-hover)]"
                    : "border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                }`}
              >
                <Play aria-hidden="true" className="h-3.5 w-3.5" />
                送出執行
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
