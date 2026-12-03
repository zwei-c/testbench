import { useEffect, useId, useMemo, useRef, useState } from "react";
import {
  CheckCircle2,
  Download,
  Folder as FolderIcon,
  KeyRound,
  Lock,
  Pencil,
  Plus,
  ShieldCheck,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useInventoryStore } from "../../stores/inventoryStore";
import type {
  AuthType,
  BackupConflict,
  BackupEnvelope,
  BackupImportSummary,
  BackupMode,
  Credential,
  Folder,
} from "../../api/types";
import {
  isDesktop,
  openBackupFile,
  saveBackupFile,
} from "../../runtime/desktop";
import { getAncestorFolderJumps, MAX_JUMPS } from "../../utils/jumpChain";
import { ConfirmActionModal } from "./ConfirmActionModal";
import { JumpChainEditor } from "./JumpChainEditor";

interface ManageModalProps {
  open: boolean;
  initialTab?: "credentials" | "folders" | "backup";
  onClose: () => void;
}

const AUTH_LABELS: Record<AuthType, string> = {
  password: "密碼認證",
  private_key: "私鑰內容",
  key_file: "本機金鑰檔",
};

export function ManageModal({
  open,
  initialTab = "credentials",
  onClose,
}: ManageModalProps) {
  const titleId = useId();
  const credNameId = useId();
  const authTypeId = useId();
  const secretId = useId();
  const keyFileId = useId();
  const passphraseId = useId();
  const totpId = useId();
  const folderNameId = useId();
  const folderParentSelectId = useId();
  const folderOrderId = useId();
  const exportPassId = useId();
  const exportConfirmId = useId();
  const importFileId = useId();
  const importPassId = useId();
  const importModeId = useId();
  const importConflictId = useId();

  const dialogRef = useRef<HTMLDivElement>(null);
  const closeBtnRef = useRef<HTMLButtonElement>(null);

  const credentials = useInventoryStore((s) => s.credentials);
  const folders = useInventoryStore((s) => s.folders);
  const hosts = useInventoryStore((s) => s.hosts);
  const fetchAll = useInventoryStore((s) => s.fetchAll);
  const createCredential = useInventoryStore((s) => s.createCredential);
  const updateCredential = useInventoryStore((s) => s.updateCredential);
  const deleteCredential = useInventoryStore((s) => s.deleteCredential);
  const createFolder = useInventoryStore((s) => s.createFolder);
  const updateFolder = useInventoryStore((s) => s.updateFolder);
  const deleteFolder = useInventoryStore((s) => s.deleteFolder);

  const [tab, setTab] = useState<"credentials" | "folders" | "backup">(initialTab);
  const [error, setError] = useState<string | null>(null);
  const [pendingDeleteCred, setPendingDeleteCred] = useState<Credential | null>(null);
  const [pendingDeleteFolder, setPendingDeleteFolder] = useState<Folder | null>(null);
  const [confirmReplaceImport, setConfirmReplaceImport] = useState(false);

  // Credential form state
  const [editingCred, setEditingCred] = useState<Credential | null>(null);
  const [credName, setCredName] = useState("");
  const [authType, setAuthType] = useState<AuthType>("password");
  const [secret, setSecret] = useState("");
  const [keyFilePath, setKeyFilePath] = useState("~/.ssh/id_ed25519");
  const [passphrase, setPassphrase] = useState("");
  const [clearPassphrase, setClearPassphrase] = useState(false);
  const [totpSecret, setTotpSecret] = useState("");
  const [clearTOTP, setClearTOTP] = useState(false);
  const [savingCred, setSavingCred] = useState(false);

  // Backup export/import state
  const [exportIncludeSecrets, setExportIncludeSecrets] = useState(true);
  const [exportPassphrase, setExportPassphrase] = useState("");
  const [exportConfirm, setExportConfirm] = useState("");
  const [exporting, setExporting] = useState(false);
  const [exportNotice, setExportNotice] = useState<string | null>(null);

  const [importFileName, setImportFileName] = useState("");
  const [importEnvelope, setImportEnvelope] = useState<BackupEnvelope | null>(null);
  const [importPassphrase, setImportPassphrase] = useState("");
  const [importMode, setImportMode] = useState<BackupMode>("merge");
  const [importConflict, setImportConflict] = useState<BackupConflict>("skip");
  const [importing, setImporting] = useState(false);
  const [importSummary, setImportSummary] = useState<BackupImportSummary | null>(null);

  // Folder form state
  const [editingFolder, setEditingFolder] = useState<Folder | null>(null);
  const [folderName, setFolderName] = useState("");
  const [folderParentId, setFolderParentId] = useState("");
  const [folderOrder, setFolderOrder] = useState(0);
  const [folderJumpHostIds, setFolderJumpHostIds] = useState<string[]>([]);
  const [savingFolder, setSavingFolder] = useState(false);

  useEffect(() => {
    setTab(initialTab);
    setError(null);
    setExportNotice(null);
    setImportSummary(null);
    setEditingCred(null);
    setCredName("");
    setAuthType("password");
    setSecret("");
    setKeyFilePath("~/.ssh/id_ed25519");
    setPassphrase("");
    setClearPassphrase(false);
    setTotpSecret("");
    setClearTOTP(false);
    setEditingFolder(null);
    setFolderName("");
    setFolderParentId("");
    setFolderOrder(0);
    setFolderJumpHostIds([]);
    setExportIncludeSecrets(true);
    setExportPassphrase("");
    setExportConfirm("");
    setImportFileName("");
    setImportEnvelope(null);
    setImportPassphrase("");
    setPendingDeleteCred(null);
    setPendingDeleteFolder(null);
    setConfirmReplaceImport(false);
  }, [open, initialTab]);

  useDialogA11y({
    open,
    onClose,
    disabled:
      savingCred ||
      savingFolder ||
      exporting ||
      importing ||
      pendingDeleteCred !== null ||
      pendingDeleteFolder !== null ||
      confirmReplaceImport,
    containerRef: dialogRef,
    initialFocusRef: closeBtnRef,
  });

  const folderMap = useMemo(
    () => new Map(folders.map((f) => [f.id, f])),
    [folders]
  );
  const folderNameMap = useMemo(
    () => new Map(folders.map((f) => [f.id, f.name])),
    [folders]
  );
  const hostNameMap = useMemo(
    () => new Map(hosts.map((h) => [h.id, h.name])),
    [hosts]
  );

  if (!open) return null;

  function resetCredForm() {
    setEditingCred(null);
    setCredName("");
    setAuthType("password");
    setSecret("");
    setKeyFilePath("~/.ssh/id_ed25519");
    setPassphrase("");
    setClearPassphrase(false);
    setTotpSecret("");
    setClearTOTP(false);
  }

  function startEditCred(c: Credential) {
    setError(null);
    setEditingCred(c);
    setCredName(c.name);
    setAuthType(c.auth_type);
    setSecret("");
    setKeyFilePath(c.key_file_path ?? "~/.ssh/id_ed25519");
    setPassphrase("");
    setClearPassphrase(false);
    setTotpSecret("");
    setClearTOTP(false);
  }

  async function handleSaveCred(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    if (!credName.trim()) {
      setError("請輸入憑證名稱");
      return;
    }
    setSavingCred(true);
    try {
      const payload = {
        name: credName.trim(),
        auth_type: authType,
        secret:
          authType === "password" || authType === "private_key"
            ? secret
            : undefined,
        key_file_path: authType === "key_file" ? keyFilePath.trim() : null,
        passphrase:
          authType === "private_key" || authType === "key_file"
            ? passphrase
            : undefined,
        clear_passphrase: clearPassphrase,
        totp_secret: totpSecret.trim() || undefined,
        clear_totp: clearTOTP,
      };
      if (editingCred) {
        await updateCredential(editingCred.id, payload);
      } else {
        await createCredential(payload);
      }
      resetCredForm();
    } catch (err) {
      setError(err instanceof Error ? err.message : "儲存憑證失敗");
    } finally {
      setSavingCred(false);
    }
  }

  async function executeDeleteCred(c: Credential) {
    setError(null);
    await deleteCredential(c.id);
    if (editingCred?.id === c.id) {
      resetCredForm();
    }
  }

  function resetFolderForm() {
    setEditingFolder(null);
    setFolderName("");
    setFolderParentId("");
    setFolderOrder(0);
    setFolderJumpHostIds([]);
  }

  function startEditFolder(f: Folder) {
    setError(null);
    setEditingFolder(f);
    setFolderName(f.name);
    setFolderParentId(f.parent_id ?? "");
    setFolderOrder(f.sort_order);
    setFolderJumpHostIds(f.jump_host_ids ?? []);
  }

  async function handleSaveFolder(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    if (!folderName.trim()) {
      setError("請輸入資料夾名稱");
      return;
    }
    setSavingFolder(true);
    try {
      const payload = {
        name: folderName.trim(),
        parent_id: folderParentId || null,
        sort_order: Number(folderOrder) || 0,
        jump_host_ids: folderJumpHostIds,
      };
      if (editingFolder) {
        await updateFolder(editingFolder.id, payload);
      } else {
        await createFolder(payload);
      }
      resetFolderForm();
    } catch (err) {
      setError(err instanceof Error ? err.message : "儲存資料夾失敗");
    } finally {
      setSavingFolder(false);
    }
  }

  async function executeDeleteFolder(f: Folder) {
    setError(null);
    await deleteFolder(f.id);
    if (editingFolder?.id === f.id) {
      resetFolderForm();
    }
  }

  function loadBackupText(fileName: string, rawText: string) {
    setError(null);
    setImportSummary(null);
    try {
      const parsed = JSON.parse(rawText) as BackupEnvelope;
      if (parsed?.format !== "testbench-backup" || parsed?.version !== 1) {
        setError("檔案不是有效的 Testbench 設定備份檔");
        return;
      }
      setImportFileName(fileName);
      setImportEnvelope(parsed);
      setImportPassphrase("");
    } catch {
      setError("無法解析備份檔 JSON，請確認檔案是否完整");
    }
  }

  async function handleSelectImportFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    try {
      const text = await file.text();
      loadBackupText(file.name, text);
    } catch {
      setError("讀取備份檔失敗");
    }
  }

  async function handleDesktopPickBackup() {
    setError(null);
    try {
      const res = await openBackupFile();
      if (res.canceled) return;
      loadBackupText(res.path, res.content);
    } catch (err) {
      setError(err instanceof Error ? err.message : "開啟備份檔失敗");
    }
  }

  async function handleExportBackup(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setExportNotice(null);

    if (exportIncludeSecrets) {
      if (exportPassphrase.length < 6) {
        setError("加密備份密碼至少需要 6 個字元");
        return;
      }
      if (exportPassphrase !== exportConfirm) {
        setError("兩次輸入的加密密碼不一致");
        return;
      }
    }

    setExporting(true);
    try {
      const env = await api.backup.export({
        include_secrets: exportIncludeSecrets,
        passphrase: exportIncludeSecrets ? exportPassphrase : undefined,
      });
      const jsonText = JSON.stringify(env, null, 2);
      const stamp = new Date()
        .toISOString()
        .replace(/[-:]/g, "")
        .slice(0, 15)
        .replace("T", "-");
      const defaultName = `testbench-backup-${stamp}.json`;

      if (isDesktop()) {
        const res = await saveBackupFile(defaultName, jsonText);
        if (!res.canceled) {
          setExportNotice(`已匯出至 ${res.path}`);
        }
      } else {
        const blob = new Blob([jsonText], { type: "application/json;charset=utf-8" });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = defaultName;
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        URL.revokeObjectURL(url);
        setExportNotice(`已下載備份檔 ${defaultName}`);
      }
      setExportPassphrase("");
      setExportConfirm("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "匯出設定失敗");
    } finally {
      setExporting(false);
    }
  }

  async function executeImportBackup() {
    if (!importEnvelope) return;
    setImporting(true);
    try {
      const sum = await api.backup.import({
        backup: importEnvelope,
        passphrase: importEnvelope.include_secrets ? importPassphrase : undefined,
        mode: importMode,
        conflict: importConflict,
      });
      setImportSummary(sum);
      setImportPassphrase("");
      await fetchAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "匯入設定失敗");
      throw err;
    } finally {
      setImporting(false);
    }
  }

  async function handleImportBackup(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setImportSummary(null);
    if (!importEnvelope) {
      setError("請先選擇要匯入的備份檔");
      return;
    }
    if (importEnvelope.include_secrets && !importPassphrase) {
      setError("請輸入備份檔解密密碼");
      return;
    }

    if (importMode === "replace") {
      setConfirmReplaceImport(true);
      return;
    }

    try {
      await executeImportBackup();
    } catch {
      // Error state is already handled in executeImportBackup.
    }
  }

  function isFolderDescendantOrSelf(candidateId: string): boolean {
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

  const folderParentInherited = getAncestorFolderJumps(
    folderParentId || null,
    folders
  );

  const referencingCredCount = pendingDeleteCred
    ? hosts.filter((h) => h.credential_id === pendingDeleteCred.id).length
    : 0;
  const referencingFolderHostCount = pendingDeleteFolder
    ? hosts.filter((h) => h.folder_id === pendingDeleteFolder.id).length
    : 0;

  return (
    <>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="fixed inset-0 z-[60] flex items-center justify-center bg-black/65 p-4"
        onMouseDown={(e) => {
          if (e.target === e.currentTarget && !savingCred && !savingFolder && !exporting && !importing) {
            onClose();
          }
        }}
      >
        <div
          ref={dialogRef}
          tabIndex={-1}
          className="flex max-h-[86vh] w-full max-w-3xl flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
        >
          {/* Header */}
          <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
            <div className="flex items-center gap-4">
              <h2 id={titleId} className="text-sm font-semibold text-[var(--text-primary)]">
                憑證與備份管理
              </h2>
              <div
                role="tablist"
                aria-label="管理項目分頁"
                className="flex gap-1 rounded bg-[var(--bg-canvas)] p-0.5"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={tab === "credentials"}
                  onClick={() => {
                    setTab("credentials");
                    setError(null);
                  }}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                    tab === "credentials"
                      ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <KeyRound aria-hidden="true" className="h-3.5 w-3.5" />
                  <span className="tabular-nums">憑證 ({credentials.length})</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={tab === "folders"}
                  onClick={() => {
                    setTab("folders");
                    setError(null);
                  }}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                    tab === "folders"
                      ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <FolderIcon aria-hidden="true" className="h-3.5 w-3.5" />
                  <span className="tabular-nums">資料夾 ({folders.length})</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={tab === "backup"}
                  onClick={() => {
                    setTab("backup");
                    setError(null);
                  }}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors ${
                    tab === "backup"
                      ? "bg-[var(--bg-elevated)] text-[var(--text-primary)]"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <Download aria-hidden="true" className="h-3.5 w-3.5" />
                  匯出 / 匯入
                </button>
              </div>
            </div>
            <button
              ref={closeBtnRef}
              type="button"
              onClick={onClose}
              aria-label="關閉"
              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <X aria-hidden="true" className="h-4 w-4" />
            </button>
          </div>

          {error && (
            <div
              role="alert"
              className="mx-4 mt-3 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
            >
              {error}
            </div>
          )}

          {/* Body */}
          <div className="grid flex-1 grid-cols-1 gap-4 overflow-y-auto overscroll-contain p-4 md:grid-cols-5">
            {tab === "credentials" ? (
              <>
                <div className="space-y-2 md:col-span-2">
                  <div className="flex items-center justify-between text-xs text-[var(--text-muted)]">
                    <span>已建立憑證</span>
                    {editingCred && (
                      <button
                        type="button"
                        onClick={resetCredForm}
                        className="flex items-center gap-1 text-[var(--accent)] hover:underline"
                      >
                        <Plus aria-hidden="true" className="h-3 w-3" />
                        切換為新增
                      </button>
                    )}
                  </div>
                  {credentials.length === 0 ? (
                    <div className="rounded border border-dashed border-[var(--border-subtle)] p-4 text-center text-xs text-[var(--text-muted)]">
                      尚未建立任何憑證
                    </div>
                  ) : (
                    <div className="space-y-1.5">
                      {credentials.map((c) => (
                        <div
                          key={c.id}
                          className={`flex items-center justify-between rounded border px-2.5 py-2 ${
                            editingCred?.id === c.id
                              ? "border-[var(--accent)] bg-[var(--bg-elevated)]"
                              : "border-[var(--border-subtle)] bg-[var(--bg-canvas)]"
                          }`}
                        >
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5 truncate font-medium text-[var(--text-primary)]">
                              <ShieldCheck aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--status-active)]" />
                              <span className="truncate">{c.name}</span>
                            </div>
                            <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-muted)]">
                              <span>{AUTH_LABELS[c.auth_type]}</span>
                              {c.has_totp && (
                                <span className="rounded bg-[var(--status-active)]/15 px-1.5 py-0.5 text-[10px] font-medium text-[var(--status-active)]">
                                  2FA TOTP
                                </span>
                              )}
                              {c.key_file_path && (
                                <span className="font-mono-tech truncate">
                                  {c.key_file_path}
                                </span>
                              )}
                            </div>
                          </div>
                          <div className="ml-2 flex shrink-0 items-center gap-1">
                            <button
                              type="button"
                              onClick={() => startEditCred(c)}
                              title="編輯"
                              aria-label={`編輯憑證 ${c.name}`}
                              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                            >
                              <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={() => setPendingDeleteCred(c)}
                              title="刪除"
                              aria-label={`刪除憑證 ${c.name}`}
                              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--status-error)]/15 hover:text-[var(--status-error)]"
                            >
                              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <form
                  onSubmit={handleSaveCred}
                  className="space-y-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3.5 md:col-span-3"
                >
                  <div className="text-xs font-medium text-[var(--text-primary)]">
                    {editingCred ? `編輯憑證：${editingCred.name}` : "新增憑證"}
                  </div>

                  <div className="grid grid-cols-2 gap-3">
                    <div>
                      <label htmlFor={credNameId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        名稱 *
                      </label>
                      <input
                        id={credNameId}
                        name="cred-name"
                        type="text"
                        autoComplete="off"
                        spellCheck={false}
                        value={credName}
                        onChange={(e) => setCredName(e.target.value)}
                        placeholder="例如 default-ssh-key"
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      />
                    </div>
                    <div>
                      <label htmlFor={authTypeId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        認證方式 *
                      </label>
                      <select
                        id={authTypeId}
                        name="cred-auth-type"
                        value={authType}
                        onChange={(e) => setAuthType(e.target.value as AuthType)}
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      >
                        <option value="password">密碼 (Password / PAM)</option>
                        <option value="private_key">私鑰內容 (PEM)</option>
                        <option value="key_file">本機金鑰路徑 (Key File)</option>
                      </select>
                    </div>
                  </div>

                  {authType === "password" && (
                    <div>
                      <label htmlFor={secretId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        密碼 {editingCred ? "（留空則保留原密碼）" : "*"}
                      </label>
                      <input
                        id={secretId}
                        name="cred-password"
                        type="password"
                        autoComplete="new-password"
                        value={secret}
                        onChange={(e) => setSecret(e.target.value)}
                        placeholder={editingCred ? "••••••••" : "輸入 SSH 密碼"}
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      />
                    </div>
                  )}

                  {authType === "private_key" && (
                    <div>
                      <label htmlFor={secretId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        私鑰內容 {editingCred ? "（留空則保留原私鑰）" : "*"}
                      </label>
                      <textarea
                        id={secretId}
                        name="cred-private-key"
                        rows={5}
                        spellCheck={false}
                        value={secret}
                        onChange={(e) => setSecret(e.target.value)}
                        placeholder={
                          editingCred
                            ? "留空保留已加密儲存的私鑰"
                            : "-----BEGIN OPENSSH PRIVATE KEY-----"
                        }
                        className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      />
                    </div>
                  )}

                  {authType === "key_file" && (
                    <div>
                      <label htmlFor={keyFileId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        主機端私鑰檔路徑 *
                      </label>
                      <input
                        id={keyFileId}
                        name="cred-key-file"
                        type="text"
                        autoComplete="off"
                        spellCheck={false}
                        value={keyFilePath}
                        onChange={(e) => setKeyFilePath(e.target.value)}
                        placeholder="~/.ssh/id_ed25519"
                        className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      />
                    </div>
                  )}

                  {(authType === "private_key" || authType === "key_file") && (
                    <div className="space-y-1.5">
                      <label htmlFor={passphraseId} className="block text-xs text-[var(--text-secondary)]">
                        私鑰 Passphrase（選填）
                      </label>
                      <input
                        id={passphraseId}
                        name="cred-passphrase"
                        type="password"
                        autoComplete="new-password"
                        value={passphrase}
                        disabled={clearPassphrase}
                        onChange={(e) => setPassphrase(e.target.value)}
                        placeholder={
                          editingCred?.has_passphrase
                            ? "留空保留原 Passphrase"
                            : "若金鑰未加密可留空"
                        }
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none disabled:opacity-40"
                      />
                      {editingCred?.has_passphrase && (
                        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--text-muted)]">
                          <input
                            type="checkbox"
                            checked={clearPassphrase}
                            onChange={(e) => setClearPassphrase(e.target.checked)}
                          />
                          清除既有的 Passphrase
                        </label>
                      )}
                    </div>
                  )}

                  <div className="space-y-1.5 border-t border-[var(--border-subtle)] pt-2.5">
                    <label htmlFor={totpId} className="block text-xs text-[var(--text-secondary)]">
                      2FA TOTP 金鑰（選填，連線跳板或主機時自動填入驗證碼）
                    </label>
                    <input
                      id={totpId}
                      name="cred-totp"
                      type="password"
                      autoComplete="off"
                      spellCheck={false}
                      value={totpSecret}
                      disabled={clearTOTP}
                      onChange={(e) => setTotpSecret(e.target.value)}
                      placeholder={
                        editingCred?.has_totp
                          ? "留空保留原 TOTP 金鑰"
                          : "Base32 金鑰或 otpauth://totp/… URI"
                      }
                      className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none disabled:opacity-40"
                    />
                    {editingCred?.has_totp && (
                      <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--text-muted)]">
                        <input
                          type="checkbox"
                          checked={clearTOTP}
                          onChange={(e) => setClearTOTP(e.target.checked)}
                        />
                        清除既有的 TOTP 金鑰
                      </label>
                    )}
                  </div>

                  <div className="flex items-center justify-between pt-2">
                    <span className="text-[11px] text-[var(--text-muted)]">
                      AES-256-GCM 加密儲存，API 永不回傳明文
                    </span>
                    <div className="flex gap-2">
                      {editingCred && (
                        <button
                          type="button"
                          onClick={resetCredForm}
                          className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                        >
                          取消編輯
                        </button>
                      )}
                      <button
                        type="submit"
                        disabled={savingCred}
                        className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                      >
                        {savingCred
                          ? "儲存中…"
                          : editingCred
                            ? "更新憑證"
                            : "建立憑證"}
                      </button>
                    </div>
                  </div>
                </form>
              </>
            ) : tab === "folders" ? (
              <>
                <div className="space-y-2 md:col-span-2">
                  <div className="flex items-center justify-between text-xs text-[var(--text-muted)]">
                    <span>已建立資料夾</span>
                    {editingFolder && (
                      <button
                        type="button"
                        onClick={resetFolderForm}
                        className="flex items-center gap-1 text-[var(--accent)] hover:underline"
                      >
                        <Plus aria-hidden="true" className="h-3 w-3" />
                        切換為新增
                      </button>
                    )}
                  </div>
                  {folders.length === 0 ? (
                    <div className="rounded border border-dashed border-[var(--border-subtle)] p-4 text-center text-xs text-[var(--text-muted)]">
                      尚未建立資料夾
                    </div>
                  ) : (
                    <div className="space-y-1.5">
                      {folders.map((f) => (
                        <div
                          key={f.id}
                          className={`flex items-center justify-between rounded border px-2.5 py-2 ${
                            editingFolder?.id === f.id
                              ? "border-[var(--accent)] bg-[var(--bg-elevated)]"
                              : "border-[var(--border-subtle)] bg-[var(--bg-canvas)]"
                          }`}
                        >
                          <div className="min-w-0">
                            <div className="truncate font-medium text-[var(--text-primary)]">
                              {f.name}
                            </div>
                            <div className="text-[11px] text-[var(--text-muted)]">
                              上層：
                              {f.parent_id
                                ? folderNameMap.get(f.parent_id) ?? "未知"
                                : "最上層"}
                              {" · 排序 "}
                              <span className="tabular-nums">{f.sort_order}</span>
                              {(f.jump_host_ids?.length ?? 0) > 0 && (
                                <span className="ml-1.5 text-[var(--accent)]">
                                  · 跳板：{f.jump_host_ids.map((id) => hostNameMap.get(id) ?? id).join(" → ")}
                                </span>
                              )}
                            </div>
                          </div>
                          <div className="ml-2 flex shrink-0 items-center gap-1">
                            <button
                              type="button"
                              onClick={() => startEditFolder(f)}
                              title="編輯"
                              aria-label={`編輯資料夾 ${f.name}`}
                              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                            >
                              <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={() => setPendingDeleteFolder(f)}
                              title="刪除"
                              aria-label={`刪除資料夾 ${f.name}`}
                              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--status-error)]/15 hover:text-[var(--status-error)]"
                            >
                              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <form
                  onSubmit={handleSaveFolder}
                  className="space-y-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3.5 md:col-span-3"
                >
                  <div className="text-xs font-medium text-[var(--text-primary)]">
                    {editingFolder ? `編輯資料夾：${editingFolder.name}` : "新增資料夾"}
                  </div>

                  <div>
                    <label htmlFor={folderNameId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      名稱 *
                    </label>
                    <input
                      id={folderNameId}
                      name="manage-folder-name"
                      type="text"
                      autoComplete="off"
                      spellCheck={false}
                      value={folderName}
                      onChange={(e) => setFolderName(e.target.value)}
                      placeholder="例如 Staging"
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    />
                  </div>

                  <div className="grid grid-cols-3 gap-3">
                    <div className="col-span-2">
                      <label htmlFor={folderParentSelectId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        上層資料夾
                      </label>
                      <select
                        id={folderParentSelectId}
                        name="manage-folder-parent"
                        value={folderParentId}
                        onChange={(e) => setFolderParentId(e.target.value)}
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      >
                        <option value="">（最上層）</option>
                        {folders
                          .filter((f) => !isFolderDescendantOrSelf(f.id))
                          .map((f) => (
                            <option key={f.id} value={f.id}>
                              {f.name}
                            </option>
                          ))}
                      </select>
                    </div>
                    <div>
                      <label htmlFor={folderOrderId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                        排序
                      </label>
                      <input
                        id={folderOrderId}
                        name="manage-folder-order"
                        type="number"
                        value={folderOrder}
                        onChange={(e) => setFolderOrder(Number(e.target.value))}
                        className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                      />
                    </div>
                  </div>

                  <div className="space-y-2 border-t border-[var(--border-subtle)] pt-2.5">
                    <div className="flex items-center justify-between">
                      <span className="text-xs text-[var(--text-secondary)]">
                        資料夾共用跳板機（最多 {MAX_JUMPS} 層）
                      </span>
                      <span className="text-[11px] text-[var(--text-muted)]">
                        底下主機自動套用
                      </span>
                    </div>
                    {folderParentInherited.jumpIds.length > 0 && (
                      <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] text-[var(--accent)]">
                        上層繼承：
                        {folderParentInherited.jumpIds
                          .map((id) => hostNameMap.get(id) ?? id)
                          .join(" → ")}
                      </div>
                    )}
                    <JumpChainEditor
                      hosts={hosts}
                      jumpHostIds={folderJumpHostIds}
                      onChange={setFolderJumpHostIds}
                    />
                  </div>

                  <div className="flex justify-end gap-2 pt-2">
                    {editingFolder && (
                      <button
                        type="button"
                        onClick={resetFolderForm}
                        className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                      >
                        取消編輯
                      </button>
                    )}
                    <button
                      type="submit"
                      disabled={savingFolder}
                      className="rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                    >
                      {savingFolder
                        ? "儲存中…"
                        : editingFolder
                          ? "更新資料夾"
                          : "建立資料夾"}
                    </button>
                  </div>
                </form>
              </>
            ) : (
              <div className="grid grid-cols-1 gap-4 md:col-span-5 md:grid-cols-2">
                {/* Export Card */}
                <form
                  onSubmit={handleExportBackup}
                  className="flex flex-col justify-between space-y-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3.5"
                >
                  <div className="space-y-3">
                    <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--text-primary)]">
                      <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                      匯出設定備份
                    </div>

                    <div className="space-y-1.5 text-xs">
                      <label className="flex cursor-pointer items-start gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2">
                        <input
                          type="radio"
                          name="export-kind"
                          checked={exportIncludeSecrets}
                          onChange={() => setExportIncludeSecrets(true)}
                          className="mt-0.5"
                        />
                        <div>
                          <div className="font-medium text-[var(--text-primary)]">
                            完整加密備份（含密碼 / 私鑰 / TOTP）
                          </div>
                          <div className="text-[11px] text-[var(--text-muted)]">
                            使用 Argon2id + AES-256-GCM 獨立密碼加密，跨機可完整還原
                          </div>
                        </div>
                      </label>

                      <label className="flex cursor-pointer items-start gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2">
                        <input
                          type="radio"
                          name="export-kind"
                          checked={!exportIncludeSecrets}
                          onChange={() => setExportIncludeSecrets(false)}
                          className="mt-0.5"
                        />
                        <div>
                          <div className="font-medium text-[var(--text-primary)]">
                            純結構匯出（不含機密）
                          </div>
                          <div className="text-[11px] text-[var(--text-muted)]">
                            僅匯出資料夾、主機與跳板鏈，適合分享架構設定
                          </div>
                        </div>
                      </label>
                    </div>

                    {exportIncludeSecrets && (
                      <div className="space-y-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2.5">
                        <div className="flex items-center gap-1 text-[11px] text-[var(--text-secondary)]">
                          <Lock aria-hidden="true" className="h-3 w-3 text-[var(--accent)]" />
                          設定備份加密密碼（至少 6 字元）
                        </div>
                        <div>
                          <label htmlFor={exportPassId} className="sr-only">
                            設定備份加密密碼
                          </label>
                          <input
                            id={exportPassId}
                            name="export-passphrase"
                            type="password"
                            autoComplete="new-password"
                            value={exportPassphrase}
                            onChange={(e) => setExportPassphrase(e.target.value)}
                            placeholder="輸入加密密碼"
                            className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                          />
                        </div>
                        <div>
                          <label htmlFor={exportConfirmId} className="sr-only">
                            再次確認加密密碼
                          </label>
                          <input
                            id={exportConfirmId}
                            name="export-passphrase-confirm"
                            type="password"
                            autoComplete="new-password"
                            value={exportConfirm}
                            onChange={(e) => setExportConfirm(e.target.value)}
                            placeholder="再次確認密碼"
                            className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                          />
                        </div>
                      </div>
                    )}

                    {exportNotice && (
                      <div
                        role="status"
                        aria-live="polite"
                        className="flex items-start gap-1.5 rounded border border-[var(--status-active)]/40 bg-[var(--status-active)]/10 px-2.5 py-2 text-xs text-[var(--status-active)]"
                      >
                        <CheckCircle2 aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        <span className="break-all">{exportNotice}</span>
                      </div>
                    )}
                  </div>

                  <div className="flex justify-end pt-1">
                    <button
                      type="submit"
                      disabled={exporting}
                      className="flex items-center gap-1.5 rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
                    >
                      <Download aria-hidden="true" className="h-3.5 w-3.5" />
                      {exporting ? "匯出中…" : "匯出設定檔 (.json)"}
                    </button>
                  </div>
                </form>

                {/* Import Card */}
                <form
                  onSubmit={handleImportBackup}
                  className="flex flex-col justify-between space-y-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3.5"
                >
                  <div className="space-y-3">
                    <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--text-primary)]">
                      <Upload aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
                      匯入設定備份
                    </div>

                    {isDesktop() ? (
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={() => void handleDesktopPickBackup()}
                          className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-1.5 text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                        >
                          選擇備份檔 (.json)
                        </button>
                        <span className="truncate text-[11px] text-[var(--text-muted)]">
                          {importFileName || "尚未選擇檔案"}
                        </span>
                      </div>
                    ) : (
                      <div>
                        <label htmlFor={importFileId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                          選擇備份檔 (.json)
                        </label>
                        <input
                          id={importFileId}
                          name="import-backup-file"
                          type="file"
                          accept=".json,application/json"
                          onChange={(e) => void handleSelectImportFile(e)}
                          className="block w-full text-xs text-[var(--text-secondary)] file:mr-2.5 file:rounded file:border file:border-[var(--border-subtle)] file:bg-[var(--bg-surface)] file:px-2.5 file:py-1 file:text-xs file:text-[var(--text-primary)] hover:file:bg-[var(--bg-hover)]"
                        />
                      </div>
                    )}

                    {importEnvelope && (
                      <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 text-[11px] text-[var(--text-secondary)]">
                        <div>
                          類型：
                          <span className="font-medium text-[var(--text-primary)]">
                            {importEnvelope.include_secrets ? "加密完整備份" : "純結構備份（不含機密）"}
                          </span>
                        </div>
                        {!importEnvelope.include_secrets && importEnvelope.data && (
                          <div className="mt-0.5 tabular-nums text-[var(--text-muted)]">
                            資料夾 {importEnvelope.data.folders?.length ?? 0} · 憑證{" "}
                            {importEnvelope.data.credentials?.length ?? 0} · 主機{" "}
                            {importEnvelope.data.hosts?.length ?? 0}
                          </div>
                        )}
                      </div>
                    )}

                    {importEnvelope?.include_secrets && (
                      <div>
                        <label htmlFor={importPassId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                          解密密碼 *
                        </label>
                        <input
                          id={importPassId}
                          name="import-passphrase"
                          type="password"
                          autoComplete="off"
                          value={importPassphrase}
                          onChange={(e) => setImportPassphrase(e.target.value)}
                          placeholder="輸入匯出時設定的加密密碼"
                          className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                        />
                      </div>
                    )}

                    <div className="grid grid-cols-2 gap-2">
                      <div>
                        <label htmlFor={importModeId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                          匯入模式
                        </label>
                        <select
                          id={importModeId}
                          name="import-mode"
                          value={importMode}
                          onChange={(e) => setImportMode(e.target.value as BackupMode)}
                          className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                        >
                          <option value="merge">合併現有資料</option>
                          <option value="replace">清空後完整覆蓋</option>
                        </select>
                      </div>
                      {importMode === "merge" && (
                        <div>
                          <label htmlFor={importConflictId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                            同名處理
                          </label>
                          <select
                            id={importConflictId}
                            name="import-conflict"
                            value={importConflict}
                            onChange={(e) => setImportConflict(e.target.value as BackupConflict)}
                            className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                          >
                            <option value="skip">略過現有項目</option>
                            <option value="overwrite">覆蓋現有項目</option>
                          </select>
                        </div>
                      )}
                    </div>

                    {importMode === "replace" && (
                      <div className="rounded border border-[var(--status-warn)]/40 bg-[var(--status-warn)]/10 px-2.5 py-1.5 text-[11px] text-[var(--status-warn)]">
                        警告：「清空後完整覆蓋」會先刪除所有現有主機、憑證與資料夾。
                      </div>
                    )}

                    {importSummary && (
                      <div
                        role="status"
                        aria-live="polite"
                        className="space-y-1 rounded border border-[var(--status-active)]/40 bg-[var(--status-active)]/10 px-2.5 py-2 text-[11px] text-[var(--text-primary)]"
                      >
                        <div className="font-medium text-[var(--status-active)]">匯入完成</div>
                        <div className="tabular-nums">
                          資料夾：匯入 {importSummary.folders_imported} / 略過 {importSummary.folders_skipped}
                        </div>
                        <div className="tabular-nums">
                          憑證：匯入 {importSummary.credentials_imported} / 略過 {importSummary.credentials_skipped}
                        </div>
                        <div className="tabular-nums">
                          主機：匯入 {importSummary.hosts_imported} / 略過 {importSummary.hosts_skipped}
                        </div>
                        {importSummary.missing_secret_credentials.length > 0 && (
                          <div className="pt-1 text-[var(--status-warn)]">
                            以下憑證為純結構匯入，請補填帳密／私鑰：
                            {importSummary.missing_secret_credentials.join(", ")}
                          </div>
                        )}
                      </div>
                    )}
                  </div>

                  <div className="flex justify-end pt-1">
                    <button
                      type="submit"
                      disabled={importing || !importEnvelope}
                      className={`flex items-center gap-1.5 rounded px-3.5 py-1.5 text-xs font-medium text-white disabled:opacity-50 ${
                        importMode === "replace"
                          ? "bg-[var(--status-error)] hover:opacity-90"
                          : "bg-[var(--accent)] hover:bg-[var(--accent-hover)]"
                      }`}
                    >
                      <Upload aria-hidden="true" className="h-3.5 w-3.5" />
                      {importing ? "匯入中…" : importMode === "replace" ? "清空並覆蓋匯入" : "開始匯入"}
                    </button>
                  </div>
                </form>
              </div>
            )}
          </div>
        </div>
      </div>

      <ConfirmActionModal
        open={pendingDeleteCred !== null}
        title="確認刪除憑證"
        description="刪除憑證後無法復原。"
        targetLabel={
          pendingDeleteCred
            ? `${pendingDeleteCred.name} (${AUTH_LABELS[pendingDeleteCred.auth_type]})`
            : undefined
        }
        warning={
          referencingCredCount > 0
            ? `目前有 ${referencingCredCount} 台主機正綁定此憑證，刪除後這些主機將無法自動驗證。`
            : undefined
        }
        confirmLabel="刪除憑證"
        confirmingLabel="刪除中…"
        onClose={() => setPendingDeleteCred(null)}
        onConfirm={async () => {
          if (!pendingDeleteCred) return;
          await executeDeleteCred(pendingDeleteCred);
        }}
      />

      <ConfirmActionModal
        open={pendingDeleteFolder !== null}
        title="確認刪除資料夾"
        description="刪除資料夾後無法復原，底下的子資料夾與共用跳板設定將會調整或移除。"
        targetLabel={pendingDeleteFolder?.name}
        warning={
          referencingFolderHostCount > 0
            ? `此資料夾內目前有 ${referencingFolderHostCount} 台主機，刪除後將移至未分類且不再套用資料夾跳板。`
            : undefined
        }
        confirmLabel="刪除資料夾"
        confirmingLabel="刪除中…"
        onClose={() => setPendingDeleteFolder(null)}
        onConfirm={async () => {
          if (!pendingDeleteFolder) return;
          await executeDeleteFolder(pendingDeleteFolder);
        }}
      />

      <ConfirmActionModal
        open={confirmReplaceImport}
        title="確認清空並覆蓋匯入"
        description="您選擇了「清空後完整覆蓋」，執行後將會刪除目前所有主機、憑證與資料夾，並完全以備份檔內容取代。"
        targetLabel={importFileName || undefined}
        warning="建議先匯出目前設定做為備份，以免重要憑證或連線設定遺失。"
        confirmLabel="確認覆蓋匯入"
        confirmingLabel="匯入中…"
        onClose={() => setConfirmReplaceImport(false)}
        onConfirm={async () => {
          await executeImportBackup();
        }}
      />
    </>
  );
}
