import { useEffect, useId, useRef, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  ExternalLink,
  FileEdit,
  Keyboard,
  RefreshCw,
  RotateCcw,
  Settings,
  X,
} from "lucide-react";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { openExternalURL, pickExternalEditor } from "../../runtime/desktop";
import { useEditStore } from "../../stores/editStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useUpdaterStore } from "../../stores/updaterStore";
import {
  DEFAULT_KEYBINDINGS,
  KEYBINDING_DEFINITIONS,
  findConflictingActions,
  formatKeyCombo,
  normalizeKeyComboFromEvent,
  validateKeybindingCombo,
  type KeybindingActionId,
  type KeybindingCategory,
} from "../../utils/keybindings";

export type SettingsTab = "general" | "keybindings" | "updates";

interface SettingsModalProps {
  open: boolean;
  initialTab?: SettingsTab;
  onClose: () => void;
}

const CATEGORY_LABELS: Record<KeybindingCategory, string> = {
  workspace: "工作區與分頁",
  terminal: "SSH 終端機",
  session: "連線控制",
};

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function SettingsModal({
  open,
  initialTab = "general",
  onClose,
}: SettingsModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);

  const [tab, setTab] = useState<SettingsTab>(initialTab);
  const [recordingActionId, setRecordingActionId] =
    useState<KeybindingActionId | null>(null);
  const [keybindingError, setKeybindingError] = useState<string | null>(null);
  const [editorError, setEditorError] = useState<string | null>(null);
  const [confirmApply, setConfirmApply] = useState(false);
  const [applyError, setApplyError] = useState<string | null>(null);
  const [applying, setApplying] = useState(false);

  const editorCmd = useSettingsStore((s) => s.editorCmd);
  const doubleClickToEdit = useSettingsStore((s) => s.doubleClickToEdit);
  const autoCheckUpdates = useSettingsStore((s) => s.autoCheckUpdates);
  const autoReconnect = useSettingsStore((s) => s.autoReconnect);
  const keybindings = useSettingsStore((s) => s.keybindings);
  const setEditorCmd = useSettingsStore((s) => s.setEditorCmd);
  const setDoubleClickToEdit = useSettingsStore((s) => s.setDoubleClickToEdit);
  const setAutoCheckUpdates = useSettingsStore((s) => s.setAutoCheckUpdates);
  const setAutoReconnect = useSettingsStore((s) => s.setAutoReconnect);
  const setKeybinding = useSettingsStore((s) => s.setKeybinding);
  const resetKeybinding = useSettingsStore((s) => s.resetKeybinding);
  const resetAllKeybindings = useSettingsStore((s) => s.resetAllKeybindings);

  const updaterStatus = useUpdaterStore((s) => s.status);
  const checking = useUpdaterStore((s) => s.checking);
  const checkForUpdates = useUpdaterStore((s) => s.checkForUpdates);
  const startDownload = useUpdaterStore((s) => s.startDownload);
  const applyUpdate = useUpdaterStore((s) => s.applyUpdate);
  const hasUnsavedEdits = useEditStore((s) => s.hasUnsavedChanges());

  useEffect(() => {
    if (open) {
      setTab(initialTab);
      setRecordingActionId(null);
      setKeybindingError(null);
      setEditorError(null);
      setConfirmApply(false);
      setApplyError(null);
    }
  }, [open, initialTab]);

  useDialogA11y({
    open,
    onClose,
    disabled: Boolean(recordingActionId) || applying,
    containerRef: dialogRef,
  });

  useEffect(() => {
    if (!open || !recordingActionId) return;

    function onCaptureKeyDown(e: KeyboardEvent) {
      e.preventDefault();
      e.stopPropagation();

      if (e.key === "Escape") {
        setRecordingActionId(null);
        setKeybindingError(null);
        return;
      }

      const combo = normalizeKeyComboFromEvent(e);
      if (!combo) {
        return;
      }

      const validationErr = validateKeybindingCombo(recordingActionId!, combo);
      if (validationErr) {
        setKeybindingError(validationErr);
        return;
      }

      const currentBindings = useSettingsStore.getState().keybindings;
      const conflicts = findConflictingActions(
        currentBindings,
        recordingActionId!,
        combo
      );
      if (conflicts.length > 0) {
        setKeybindingError(
          `「${formatKeyCombo(combo)}」已被「${conflicts[0].label}」使用，請先調整或選擇其他按鍵`
        );
        return;
      }

      setKeybindingError(null);
      setRecordingActionId(null);
      void setKeybinding(recordingActionId!, combo);
    }

    window.addEventListener("keydown", onCaptureKeyDown, true);
    return () => {
      window.removeEventListener("keydown", onCaptureKeyDown, true);
    };
  }, [open, recordingActionId, setKeybinding]);

  if (!open) return null;

  const isChecking = checking || updaterStatus.state === "checking";
  const isDownloading = updaterStatus.state === "downloading";
  const isReady = updaterStatus.state === "ready";
  const isAvailable = updaterStatus.state === "available";
  const isUpToDate = updaterStatus.state === "up_to_date";
  const isApplyingState = applying || updaterStatus.state === "applying";

  async function handleCheckNow() {
    setApplyError(null);
    setConfirmApply(false);
    await checkForUpdates({ silent: false });
  }

  async function handleStartDownload() {
    setApplyError(null);
    try {
      await startDownload();
    } catch (err) {
      setApplyError(err instanceof Error ? err.message : "啟動下載失敗");
    }
  }

  async function handleConfirmApply() {
    setApplying(true);
    setApplyError(null);
    try {
      await applyUpdate();
    } catch (err) {
      setApplying(false);
      setApplyError(err instanceof Error ? err.message : "套用更新失敗");
    }
  }

  const categories: KeybindingCategory[] = ["workspace", "terminal", "session"];

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/65 p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !recordingActionId && !applying) {
          onClose();
        }
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="flex h-[min(620px,86vh)] w-full max-w-3xl flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        {/* Header */}
        <div className="flex shrink-0 items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <div className="flex items-center gap-4">
            <h2
              id={titleId}
              className="flex items-center gap-2 text-sm font-semibold text-[var(--text-primary)]"
            >
              <Settings aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
              偏好設定
            </h2>

            <div
              role="tablist"
              aria-label="設定分頁"
              className="flex gap-1 rounded bg-[var(--bg-canvas)] p-0.5"
            >
              <button
                type="button"
                role="tab"
                aria-selected={tab === "general"}
                onClick={() => {
                  setTab("general");
                  setRecordingActionId(null);
                }}
                className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                  tab === "general"
                    ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                    : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                }`}
              >
                <FileEdit aria-hidden="true" className="h-3.5 w-3.5" />
                一般設定
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "keybindings"}
                onClick={() => setTab("keybindings")}
                className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                  tab === "keybindings"
                    ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                    : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                }`}
              >
                <Keyboard aria-hidden="true" className="h-3.5 w-3.5" />
                快捷鍵
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "updates"}
                onClick={() => {
                  setTab("updates");
                  setRecordingActionId(null);
                }}
                className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                  tab === "updates"
                    ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                    : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                }`}
              >
                <Download aria-hidden="true" className="h-3.5 w-3.5" />
                <span>軟體更新</span>
                {(isAvailable || isReady) && (
                  <span
                    className={`h-2 w-2 rounded-full ${
                      isReady ? "bg-[var(--status-active)]" : "bg-[var(--accent)]"
                    }`}
                  />
                )}
              </button>
            </div>
          </div>

          <button
            type="button"
            disabled={applying}
            onClick={onClose}
            aria-label="關閉設定視窗"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <div className="min-h-0 flex-1 overflow-y-auto p-4">
          {tab === "general" && (
            <div className="space-y-4">
              <div className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/50 p-4">
                <h3 className="text-xs font-semibold text-[var(--text-primary)]">
                  外部編輯器偏好設定（SFTP）
                </h3>
                <p className="mt-1 text-xs text-[var(--text-muted)]">
                  設定從 SFTP 檔案管理開啟遠端檔案時使用的 Windows 編輯器；未指定時將依系統副檔名關聯開啟。
                </p>

                <div className="mt-3 flex items-center gap-2">
                  <div
                    className="font-mono-tech min-w-0 flex-1 truncate rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-secondary)]"
                    title={editorCmd || "系統預設關聯程式"}
                  >
                    {editorCmd || "系統預設關聯程式"}
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      setEditorError(null);
                      void pickExternalEditor()
                        .then((picked) => {
                          if (picked) {
                            void setEditorCmd(picked);
                          }
                        })
                        .catch((err) => {
                          setEditorError(
                            err instanceof Error ? err.message : String(err)
                          );
                        });
                    }}
                    className="shrink-0 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-1.5 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                  >
                    選擇程式…
                  </button>
                  {editorCmd && (
                    <button
                      type="button"
                      onClick={() => void setEditorCmd("")}
                      className="shrink-0 rounded border border-[var(--border-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                    >
                      重設
                    </button>
                  )}
                </div>

                {editorError && (
                  <div className="mt-2 text-xs text-[var(--status-error)]">
                    {editorError}
                  </div>
                )}

                <label className="mt-3 flex cursor-pointer items-center gap-2 text-xs text-[var(--text-secondary)]">
                  <input
                    type="checkbox"
                    checked={doubleClickToEdit}
                    onChange={(e) => void setDoubleClickToEdit(e.target.checked)}
                    className="accent-[var(--accent)]"
                  />
                  SFTP 雙擊一般檔案改用外部編輯器開啟
                </label>
              </div>

              <div className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/50 p-4">
                <h3 className="text-xs font-semibold text-[var(--text-primary)]">
                  斷線自動重連（SSH / VNC）
                </h3>
                <p className="mt-1 text-xs text-[var(--text-muted)]">
                  遠端主機重開機或網路瞬斷時自動進行指數退避重連；手動執行 exit、認證失敗或取消 2FA 驗證時不會自動重試。
                </p>

                <label className="mt-3 flex cursor-pointer items-center gap-2 text-xs text-[var(--text-secondary)]">
                  <input
                    type="checkbox"
                    checked={autoReconnect.enabled}
                    onChange={(e) =>
                      void setAutoReconnect({ enabled: e.target.checked })
                    }
                    className="accent-[var(--accent)]"
                  />
                  <span>啟用斷線自動重連</span>
                </label>

                <div
                  className={`mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3 ${
                    !autoReconnect.enabled ? "pointer-events-none opacity-50" : ""
                  }`}
                >
                  <label className="space-y-1 text-xs">
                    <span className="block text-[11px] text-[var(--text-muted)]">
                      初始間隔（秒）
                    </span>
                    <input
                      type="number"
                      min={1}
                      max={30}
                      disabled={!autoReconnect.enabled}
                      value={autoReconnect.initialDelaySec}
                      onChange={(e) => {
                        const val = Number(e.target.value);
                        if (Number.isFinite(val)) {
                          void setAutoReconnect({ initialDelaySec: val });
                        }
                      }}
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                    />
                  </label>

                  <label className="space-y-1 text-xs">
                    <span className="block text-[11px] text-[var(--text-muted)]">
                      最大間隔（秒）
                    </span>
                    <input
                      type="number"
                      min={1}
                      max={120}
                      disabled={!autoReconnect.enabled}
                      value={autoReconnect.maxDelaySec}
                      onChange={(e) => {
                        const val = Number(e.target.value);
                        if (Number.isFinite(val)) {
                          void setAutoReconnect({ maxDelaySec: val });
                        }
                      }}
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                    />
                  </label>

                  <label className="space-y-1 text-xs">
                    <span className="block text-[11px] text-[var(--text-muted)]">
                      重試次數上限
                    </span>
                    <select
                      disabled={!autoReconnect.enabled}
                      value={
                        [0, 10, 20, 50].includes(autoReconnect.maxAttempts)
                          ? autoReconnect.maxAttempts
                          : 0
                      }
                      onChange={(e) =>
                        void setAutoReconnect({
                          maxAttempts: Number(e.target.value),
                        })
                      }
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus:border-[var(--accent)] focus:outline-none"
                    >
                      <option value={0}>不限次數（直到手動停止）</option>
                      <option value={10}>10 次</option>
                      <option value={20}>20 次</option>
                      <option value={50}>50 次</option>
                    </select>
                  </label>
                </div>
              </div>

              <div className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/40 px-4 py-3 text-xs text-[var(--text-muted)]">
                所有偏好設定與快捷鍵皆儲存於本機資料目錄的 SQLite 資料庫中，主視窗與獨立彈出視窗（Popout）會自動同步生效。
              </div>
            </div>
          )}

          {tab === "keybindings" && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-xs text-[var(--text-muted)]">
                  點擊右側按鍵欄位後直接按下新的組合鍵即可更換（按 <kbd className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1">Esc</kbd> 取消錄製）。
                </p>
                <button
                  type="button"
                  onClick={() => {
                    setRecordingActionId(null);
                    setKeybindingError(null);
                    void resetAllKeybindings();
                  }}
                  className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-2.5 py-1 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                >
                  <RotateCcw aria-hidden="true" className="h-3 w-3" />
                  全部恢復預設值
                </button>
              </div>

              {keybindingError && (
                <div
                  role="alert"
                  className="flex items-center gap-2 rounded border border-[var(--status-warn)]/50 bg-[var(--status-warn)]/10 px-3 py-2 text-xs text-[var(--status-warn)]"
                >
                  <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                  <span>{keybindingError}</span>
                </div>
              )}

              {categories.map((cat) => {
                const defs = KEYBINDING_DEFINITIONS.filter(
                  (d) => d.category === cat
                );
                return (
                  <div key={cat} className="space-y-1.5">
                    <h3 className="text-[11px] font-semibold tracking-wider text-[var(--text-muted)] uppercase">
                      {CATEGORY_LABELS[cat]}
                    </h3>
                    <div className="divide-y divide-[var(--border-subtle)] rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/40">
                      {defs.map((def) => {
                        const current = keybindings[def.id];
                        const isModified = current !== DEFAULT_KEYBINDINGS[def.id];
                        const isRecording = recordingActionId === def.id;
                        return (
                          <div
                            key={def.id}
                            className="flex items-center justify-between gap-3 px-3 py-2.5"
                          >
                            <div className="min-w-0 flex-1">
                              <div className="text-xs font-medium text-[var(--text-primary)]">
                                {def.label}
                              </div>
                              <div className="text-[11px] text-[var(--text-muted)]">
                                {def.description}
                              </div>
                            </div>
                            <div className="flex shrink-0 items-center gap-1.5">
                              <button
                                type="button"
                                onClick={() => {
                                  setKeybindingError(null);
                                  setRecordingActionId(
                                    isRecording ? null : def.id
                                  );
                                }}
                                className={`font-mono-tech min-w-[120px] rounded border px-2.5 py-1 text-center text-xs transition-colors ${
                                  isRecording
                                    ? "border-[var(--accent)] bg-[var(--accent)]/15 text-[var(--accent)] ring-1 ring-[var(--accent)]"
                                    : "border-[var(--border-strong)] bg-[var(--bg-elevated)] text-[var(--text-primary)] hover:border-[var(--accent)]"
                                }`}
                              >
                                {isRecording
                                  ? "按下按鍵組合…"
                                  : formatKeyCombo(current)}
                              </button>
                              <button
                                type="button"
                                disabled={!isModified}
                                onClick={() => {
                                  if (recordingActionId === def.id) {
                                    setRecordingActionId(null);
                                  }
                                  setKeybindingError(null);
                                  void resetKeybinding(def.id);
                                }}
                                title="恢復預設快捷鍵"
                                aria-label={`重設 ${def.label} 快捷鍵`}
                                className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-30 disabled:hover:bg-transparent"
                              >
                                <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
                              </button>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {tab === "updates" && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/50 p-4">
                <div>
                  <div className="text-xs font-semibold text-[var(--text-primary)]">
                    目前版本：v{updaterStatus.current_version || "dev"}
                  </div>
                  <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                    來源：GitHub Releases（zwei-c/testbench）
                    {updaterStatus.last_checked_at
                      ? ` · 上次檢查：${new Date(updaterStatus.last_checked_at).toLocaleString("zh-TW")}`
                      : ""}
                  </div>
                </div>
                <button
                  type="button"
                  disabled={isChecking || isDownloading || isApplyingState}
                  onClick={() => void handleCheckNow()}
                  className="flex items-center gap-1.5 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
                >
                  <RefreshCw
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 ${isChecking ? "animate-spin" : ""}`}
                  />
                  {isChecking ? "檢查中…" : "立即檢查更新"}
                </button>
              </div>

              <label className="flex cursor-pointer items-center gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-canvas)]/35 px-4 py-2.5 text-xs text-[var(--text-secondary)]">
                <input
                  type="checkbox"
                  checked={autoCheckUpdates}
                  onChange={(e) => void setAutoCheckUpdates(e.target.checked)}
                  className="accent-[var(--accent)]"
                />
                <span>啟動時自動檢查更新（純內網／無外網環境可取消勾選）</span>
              </label>

              {isUpToDate && (
                <div className="flex items-center gap-2 rounded-lg border border-[var(--status-active)]/35 bg-[var(--status-active)]/10 px-4 py-3 text-xs text-[var(--status-active)]">
                  <CheckCircle2 aria-hidden="true" className="h-4 w-4 shrink-0" />
                  <span>目前已是最新版本。</span>
                </div>
              )}

              {(updaterStatus.state === "error" || applyError) && (
                <div
                  role="alert"
                  className="flex items-start gap-2 rounded-lg border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-4 py-3 text-xs text-[var(--status-error)]"
                >
                  <AlertTriangle aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
                  <span className="break-words">
                    {applyError || updaterStatus.error || "更新作業發生錯誤"}
                  </span>
                </div>
              )}

              {updaterStatus.latest && (isAvailable || isDownloading || isReady || isApplyingState) && (
                <div className="space-y-3 rounded-lg border border-[var(--accent)]/40 bg-[var(--bg-canvas)]/60 p-4">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div>
                      <div className="flex items-center gap-2">
                        <span className="text-sm font-semibold text-[var(--text-primary)]">
                          新版本 v{updaterStatus.latest.version}
                        </span>
                        <span className="rounded bg-[var(--accent)]/15 px-1.5 py-0.5 text-[11px] font-medium text-[var(--accent)]">
                          {isReady
                            ? "已下載並通過校驗"
                            : isDownloading
                              ? "下載中"
                              : "可更新"}
                        </span>
                      </div>
                      <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                        檔案大小：{formatBytes(updaterStatus.latest.asset_size)}
                        {updaterStatus.latest.expected_sha256 && (
                          <>
                            {" "}· SHA-256：
                            <span className="font-mono-tech">
                              {updaterStatus.latest.expected_sha256.slice(0, 12)}…
                            </span>
                          </>
                        )}
                      </div>
                    </div>

                    {updaterStatus.latest.html_url && (
                      <button
                        type="button"
                        onClick={() =>
                          void openExternalURL(updaterStatus.latest!.html_url)
                        }
                        className="flex items-center gap-1 rounded border border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <ExternalLink aria-hidden="true" className="h-3 w-3" />
                        Release 頁面
                      </button>
                    )}
                  </div>

                  {updaterStatus.latest.notes && (
                    <div className="max-h-36 overflow-y-auto rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2.5 text-xs whitespace-pre-wrap text-[var(--text-secondary)]">
                      {updaterStatus.latest.notes}
                    </div>
                  )}

                  {!updaterStatus.can_self_update && (
                    <div className="rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-3 py-2 text-xs text-[var(--status-warn)]">
                      {updaterStatus.cant_self_update_reason ||
                        "目前環境無法自動替換執行檔，請前往 Release 頁面手動下載更新。"}
                    </div>
                  )}

                  {isDownloading && (
                    <div className="space-y-1.5">
                      <div className="flex justify-between text-[11px] text-[var(--text-secondary)]">
                        <span>正在下載並驗證 SHA-256…</span>
                        <span className="tabular-nums">
                          {formatBytes(updaterStatus.downloaded_bytes)} /{" "}
                          {formatBytes(updaterStatus.total_bytes)} ({updaterStatus.percent}%)
                        </span>
                      </div>
                      <div className="h-2 overflow-hidden rounded-full bg-[var(--bg-elevated)]">
                        <div
                          className="h-full bg-[var(--accent)] transition-all"
                          style={{ width: `${Math.max(2, updaterStatus.percent)}%` }}
                        />
                      </div>
                    </div>
                  )}

                  <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
                    {isAvailable && updaterStatus.can_self_update && (
                      <button
                        type="button"
                        onClick={() => void handleStartDownload()}
                        className="flex items-center gap-1.5 rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
                      >
                        <Download aria-hidden="true" className="h-3.5 w-3.5" />
                        下載更新
                      </button>
                    )}

                    {isReady && !confirmApply && (
                      <button
                        type="button"
                        onClick={() => setConfirmApply(true)}
                        className="flex items-center gap-1.5 rounded bg-[var(--status-active)] px-3.5 py-1.5 text-xs font-medium text-[#0e1116] hover:opacity-90"
                      >
                        <RefreshCw aria-hidden="true" className="h-3.5 w-3.5" />
                        立即重啟並套用更新
                      </button>
                    )}

                    {isReady && confirmApply && (
                      <div className="flex w-full flex-col gap-2 rounded border border-[var(--status-warn)]/50 bg-[var(--status-warn)]/10 p-3">
                        <div className="text-xs text-[var(--text-primary)]">
                          套用更新將會<strong>關閉目前所有 SSH / SFTP / RDP / VNC 連線</strong>並重啟 Testbench。
                          {hasUnsavedEdits && (
                            <span className="mt-1 block text-[var(--status-warn)]">
                              偵測到尚有未上傳的外部編輯檔案，建議先同步後再更新！
                            </span>
                          )}
                        </div>
                        <div className="flex justify-end gap-2">
                          <button
                            type="button"
                            disabled={isApplyingState}
                            onClick={() => setConfirmApply(false)}
                            className="rounded border border-[var(--border-subtle)] px-3 py-1 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                          >
                            取消
                          </button>
                          <button
                            type="button"
                            disabled={isApplyingState}
                            onClick={() => void handleConfirmApply()}
                            className="rounded bg-[var(--accent)] px-3 py-1 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                          >
                            {isApplyingState ? "正在套用並關閉…" : "確認重啟更新"}
                          </button>
                        </div>
                      </div>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
