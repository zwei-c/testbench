import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { ArrowRight, Monitor, ScreenShare, Server, X } from "lucide-react";
import { useInventoryStore } from "../../stores/inventoryStore";
import type {
  HostProtocol,
  RDPAudioMode,
  RDPColorDepth,
  RDPKeyboardHookMode,
  RDPServerType,
  SSHHost,
  VNCScaleMode,
} from "../../api/types";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import {
  getAncestorFolderJumps,
  getEffectiveJumpHostIds,
  MAX_JUMPS,
} from "../../utils/jumpChain";
import { ConfirmActionModal } from "./ConfirmActionModal";
import { FolderTreeSelect } from "./FolderTreeSelect";
import { JumpChainEditor } from "./JumpChainEditor";

export interface HostModalProps {
  open: boolean;
  editingHost?: SSHHost | null;
  duplicateFrom?: SSHHost | null;
  defaultFolderId?: string | null;
  onOpenManageCredentials: () => void;
  onClose: () => void;
}

export function HostModal({
  open,
  editingHost,
  duplicateFrom,
  defaultFolderId = null,
  onOpenManageCredentials,
  onClose,
}: HostModalProps) {
  const titleId = useId();
  const nameId = useId();
  const folderFieldId = useId();
  const addressId = useId();
  const portId = useId();
  const usernameId = useId();
  const credSelectId = useId();
  const domainId = useId();
  const keepaliveId = useId();
  const timeoutId = useId();
  const audioId = useId();
  const rdpServerTypeId = useId();
  const rdpColorDepthId = useId();
  const rdpKeyboardHookId = useId();
  const rdpSshPortId = useId();
  const rdpSshUsernameId = useId();
  const rdpSshCredId = useId();
  const vncSshPortId = useId();
  const vncCredId = useId();
  const vncScaleId = useId();
  const vncUserId = useId();
  const tagsId = useId();
  const orderId = useId();
  const notesId = useId();

  const dialogRef = useRef<HTMLDivElement>(null);
  const nameInputRef = useRef<HTMLInputElement>(null);

  const folders = useInventoryStore((s) => s.folders);
  const credentials = useInventoryStore((s) => s.credentials);
  const hosts = useInventoryStore((s) => s.hosts);
  const createHost = useInventoryStore((s) => s.createHost);
  const updateHost = useInventoryStore((s) => s.updateHost);

  const source = editingHost ?? duplicateFrom ?? null;

  const [name, setName] = useState("");
  const [protocol, setProtocol] = useState<HostProtocol>("ssh");
  const [folderId, setFolderId] = useState("");
  const [address, setAddress] = useState("");
  const [portStr, setPortStr] = useState("22");
  const [username, setUsername] = useState("root");
  const [credentialId, setCredentialId] = useState("");
  const [keepaliveStr, setKeepaliveStr] = useState("15");
  const [timeoutStr, setTimeoutStr] = useState("10");
  const [tagsRaw, setTagsRaw] = useState("");
  const [notes, setNotes] = useState("");
  const [disableSftp, setDisableSftp] = useState(false);
  const [ignoreFolderJumps, setIgnoreFolderJumps] = useState(false);
  const [sortOrderStr, setSortOrderStr] = useState("0");
  const [jumpHostIds, setJumpHostIds] = useState<string[]>([]);

  // RDP-specific options
  const [rdpServerType, setRdpServerType] = useState<RDPServerType>("windows");
  const [rdpColorDepth, setRdpColorDepth] = useState<RDPColorDepth>(32);
  const [rdpDomain, setRdpDomain] = useState("");
  const [rdpRedirectClipboard, setRdpRedirectClipboard] = useState(true);
  const [rdpRedirectDrives, setRdpRedirectDrives] = useState(false);
  const [rdpAdminSession, setRdpAdminSession] = useState(false);
  const [rdpIgnoreCertWarning, setRdpIgnoreCertWarning] = useState(true);
  const [rdpAudioMode, setRdpAudioMode] = useState<RDPAudioMode>("local");
  const [rdpKeyboardHookMode, setRdpKeyboardHookMode] =
    useState<RDPKeyboardHookMode>("remote");
  const [rdpSshPortStr, setRdpSshPortStr] = useState("22");
  const [rdpSshUsername, setRdpSshUsername] = useState("");
  const [rdpSshCredentialId, setRdpSshCredentialId] = useState("");

  // VNC-specific options
  const [vncSshPortStr, setVncSshPortStr] = useState("22");
  const [vncTunnelViaSsh, setVncTunnelViaSsh] = useState(true);
  const [vncCredentialId, setVncCredentialId] = useState("");
  const [vncUsername, setVncUsername] = useState("");
  const [vncIgnoreTlsVerify, setVncIgnoreTlsVerify] = useState(true);
  const [vncScaleMode, setVncScaleMode] = useState<VNCScaleMode>("fit");
  const [vncViewOnly, setVncViewOnly] = useState(false);
  const [vncSharedSession, setVncSharedSession] = useState(true);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const prevCredIdsRef = useRef<Set<string>>(new Set());
  const hadLoadedCredsRef = useRef(false);

  useEffect(() => {
    if (!open) {
      hadLoadedCredsRef.current = false;
      setDirty(false);
      setConfirmDiscardOpen(false);
      return;
    }
    hadLoadedCredsRef.current = credentials.length > 0;
    prevCredIdsRef.current = new Set(credentials.map((c) => c.id));
    setError(null);
    setDirty(false);
    setConfirmDiscardOpen(false);
    if (source) {
      const proto: HostProtocol =
        source.protocol === "rdp"
          ? "rdp"
          : source.protocol === "vnc"
            ? "vnc"
            : "ssh";
      const opts = source.rdp_options;
      const vOpts = source.vnc_options;
      setName(duplicateFrom ? `${source.name}（複本）` : source.name);
      setProtocol(proto);
      setFolderId(source.folder_id ?? "");
      setAddress(source.address);
      setPortStr(String(source.port));
      setUsername(source.username);
      setCredentialId(source.credential_id ?? "");
      setKeepaliveStr(String(source.keepalive_sec));
      setTimeoutStr(String(source.timeout_sec));
      setTagsRaw(source.tags.join(", "));
      setNotes(source.notes);
      setDisableSftp(Boolean(source.disable_sftp));
      setIgnoreFolderJumps(Boolean(source.ignore_folder_jumps));
      setSortOrderStr(String(source.sort_order));
      setJumpHostIds(source.jump_host_ids ?? []);

      setRdpServerType(opts?.server_type === "xrdp" ? "xrdp" : "windows");
      setRdpColorDepth(
        opts?.color_depth === 16 || opts?.color_depth === 24 || opts?.color_depth === 32
          ? opts.color_depth
          : 32
      );
      setRdpDomain(opts?.domain ?? "");
      setRdpRedirectClipboard(opts?.redirect_clipboard ?? true);
      setRdpRedirectDrives(Boolean(opts?.redirect_drives));
      setRdpAdminSession(Boolean(opts?.admin_session));
      setRdpIgnoreCertWarning(opts?.ignore_cert_warning ?? true);
      setRdpAudioMode(opts?.audio_mode ?? "local");
      setRdpKeyboardHookMode(opts?.keyboard_hook_mode ?? "remote");
      setRdpSshPortStr(String(opts?.ssh_port || 22));
      setRdpSshUsername(opts?.ssh_username ?? "");
      setRdpSshCredentialId(opts?.ssh_credential_id ?? "");

      setVncSshPortStr(String(vOpts?.ssh_port ?? 22));
      setVncTunnelViaSsh(vOpts?.tunnel_via_ssh ?? true);
      setVncCredentialId(vOpts?.vnc_credential_id ?? "");
      setVncUsername(vOpts?.vnc_username ?? "");
      setVncIgnoreTlsVerify(vOpts?.ignore_tls_verify ?? true);
      setVncScaleMode(vOpts?.scale_mode ?? "fit");
      setVncViewOnly(Boolean(vOpts?.view_only));
      setVncSharedSession(vOpts?.shared_session ?? true);
    } else {
      setName("");
      setProtocol("ssh");
      setFolderId(defaultFolderId ?? "");
      setAddress("");
      setPortStr("22");
      setUsername("root");
      setCredentialId(credentials[0]?.id ?? "");
      setKeepaliveStr("15");
      setTimeoutStr("10");
      setTagsRaw("");
      setNotes("");
      setDisableSftp(false);
      setIgnoreFolderJumps(false);
      setSortOrderStr("0");
      setJumpHostIds([]);

      setRdpServerType("windows");
      setRdpColorDepth(32);
      setRdpDomain("");
      setRdpRedirectClipboard(true);
      setRdpRedirectDrives(false);
      setRdpAdminSession(false);
      setRdpIgnoreCertWarning(true);
      setRdpAudioMode("local");
      setRdpKeyboardHookMode("remote");
      setRdpSshPortStr("22");
      setRdpSshUsername("");
      setRdpSshCredentialId("");

      setVncSshPortStr("22");
      setVncTunnelViaSsh(true);
      setVncCredentialId("");
      setVncUsername("");
      setVncIgnoreTlsVerify(true);
      setVncScaleMode("fit");
      setVncViewOnly(false);
      setVncSharedSession(true);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, source, duplicateFrom, defaultFolderId]);

  useEffect(() => {
    const currentIds = new Set(credentials.map((c) => c.id));
    if (open) {
      if (hadLoadedCredsRef.current) {
        const added = credentials.find((c) => !prevCredIdsRef.current.has(c.id));
        if (added) {
          if (protocol === "ssh" || protocol === "vnc" || added.auth_type === "password") {
            setCredentialId((cur) => cur || added.id);
          }
        } else {
          setCredentialId((cur) => {
            if (protocol === "rdp") {
              if (!cur) return "";
              const found = credentials.find((c) => c.id === cur);
              return found && found.auth_type === "password" ? cur : "";
            }
            if (cur && currentIds.has(cur)) return cur;
            if (protocol === "vnc") return "";
            return credentials[0]?.id ?? "";
          });
          setVncCredentialId((cur) => {
            if (!cur) return "";
            const found = credentials.find((c) => c.id === cur);
            return found && found.auth_type === "password" ? cur : "";
          });
          setRdpSshCredentialId((cur) => {
            if (!cur) return "";
            return currentIds.has(cur) ? cur : "";
          });
        }
      } else if (credentials.length > 0) {
        // Initial credentials load arrived after modal opened: preserve editingHost.credential_id.
        setCredentialId((cur) => {
          if (cur) return cur;
          if (!source && protocol === "ssh") return credentials[0].id;
          return cur;
        });
        hadLoadedCredsRef.current = true;
      }
    }
    prevCredIdsRef.current = currentIds;
  }, [open, credentials, protocol, source]);

  const requestClose = useCallback(() => {
    if (submitting) return;
    if (dirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  }, [dirty, submitting, onClose]);

  useDialogA11y({
    open,
    onClose: requestClose,
    disabled: submitting || confirmDiscardOpen,
    containerRef: dialogRef,
    initialFocusRef: nameInputRef,
  });

  const hostMap = useMemo(
    () => new Map(hosts.map((h) => [h.id, h])),
    [hosts]
  );
  const inherited = useMemo(
    () => getAncestorFolderJumps(folderId || null, folders),
    [folderId, folders]
  );
  const effective = useMemo(
    () =>
      getEffectiveJumpHostIds(
        {
          id: editingHost?.id,
          folder_id: folderId || null,
          jump_host_ids: jumpHostIds,
          ignore_folder_jumps: ignoreFolderJumps,
        },
        folders
      ),
    [editingHost?.id, folderId, jumpHostIds, ignoreFolderJumps, folders]
  );
  const folderJumpSet = useMemo(
    () => new Set(effective.folderJumpIds),
    [effective.folderJumpIds]
  );

  if (!open) return null;

  const isRdp = protocol === "rdp";
  const isVnc = protocol === "vnc";
  const vncRequiresSsh = isVnc && (vncTunnelViaSsh || !disableSftp);
  const passwordCreds = credentials.filter((c) => c.auth_type === "password");
  const selectableCreds = isRdp ? passwordCreds : credentials;

  function handleProtocolChange(next: HostProtocol) {
    if (next === protocol) return;
    setDirty(true);
    setProtocol(next);
    setError(null);
    if (next === "rdp") {
      if (portStr === "22" || portStr === "5901") setPortStr("3389");
      if (!source && username === "root") setUsername("");
      if (credentialId) {
        const cur = credentials.find((c) => c.id === credentialId);
        if (!cur || cur.auth_type !== "password") {
          setCredentialId("");
        }
      }
    } else if (next === "vnc") {
      if (portStr === "22" || portStr === "3389") setPortStr("5901");
      if (!source && username === "") setUsername("root");
      if (!credentialId && credentials.length > 0) {
        setCredentialId(credentials[0].id);
      }
    } else {
      if (portStr === "3389" || portStr === "5901") setPortStr("22");
      if (!source && username === "") setUsername("root");
      if (!credentialId && credentials.length > 0) {
        setCredentialId(credentials[0].id);
      }
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);

    if (!name.trim() || !address.trim()) {
      setError("請填寫主機名稱與位址");
      return;
    }
    if (protocol === "ssh") {
      if (!username.trim()) {
        setError("SSH 主機請填寫使用者名稱");
        return;
      }
      if (!credentialId) {
        setError("請先選擇或建立一組憑證");
        return;
      }
    } else if (isRdp) {
      if (credentialId && !username.trim()) {
        setError("綁定自動登入憑證時，請填寫 RDP 使用者名稱");
        return;
      }
    } else if (isVnc) {
      if (vncRequiresSsh) {
        if (!username.trim()) {
          setError("啟用 SSH 隧道或 SFTP 時，請填寫 SSH 使用者名稱");
          return;
        }
        if (!credentialId) {
          setError("啟用 SSH 隧道或 SFTP 時，請選擇一組 SSH 認證憑證");
          return;
        }
      } else if (credentialId && !username.trim()) {
        setError("綁定 SSH 憑證時，請填寫 SSH 使用者名稱");
        return;
      }
    }

    const tags = tagsRaw
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);

    const defaultPort = isRdp ? 3389 : isVnc ? 5901 : 22;
    const parsedPort = portStr.trim() === "" ? defaultPort : Number(portStr);
    if (!Number.isInteger(parsedPort) || parsedPort < 1 || parsedPort > 65535) {
      setError("Port 必須為 1 到 65535 的整數");
      return;
    }
    const isXrdp = isRdp && rdpServerType === "xrdp";
    const parsedRdpSshPort = rdpSshPortStr.trim() === "" ? 22 : Number(rdpSshPortStr);
    if (
      isXrdp &&
      (!Number.isInteger(parsedRdpSshPort) || parsedRdpSshPort < 1 || parsedRdpSshPort > 65535)
    ) {
      setError("SSH Port 必須為 1 到 65535 的整數");
      return;
    }
    if (isXrdp && rdpSshCredentialId && !rdpSshUsername.trim() && !username.trim()) {
      setError("選擇獨立 SSH 憑證時，請填寫 SSH 使用者名稱或 RDP 使用者名稱");
      return;
    }
    const parsedVncSshPort = vncSshPortStr.trim() === "" ? 22 : Number(vncSshPortStr);
    if (
      isVnc &&
      (!Number.isInteger(parsedVncSshPort) || parsedVncSshPort < 1 || parsedVncSshPort > 65535)
    ) {
      setError("SSH Port 必須為 1 到 65535 的整數");
      return;
    }
    const parsedKeepalive = keepaliveStr.trim() === "" ? 0 : Number(keepaliveStr);
    if (!Number.isFinite(parsedKeepalive) || parsedKeepalive < 0) {
      setError("Keepalive 秒數不可為負數");
      return;
    }
    const parsedTimeout = timeoutStr.trim() === "" ? 10 : Number(timeoutStr);
    if (!Number.isFinite(parsedTimeout) || parsedTimeout < 1) {
      setError("連線逾時至少需 1 秒");
      return;
    }
    const parsedSortOrder = sortOrderStr.trim() === "" ? 0 : Number(sortOrderStr);

    setSubmitting(true);
    try {
      const payload = {
        folder_id: folderId || null,
        name: name.trim(),
        protocol,
        address: address.trim(),
        port: parsedPort,
        username: username.trim(),
        credential_id: credentialId,
        keepalive_sec: Math.round(parsedKeepalive),
        timeout_sec: Math.round(parsedTimeout),
        tags,
        notes,
        disable_sftp: isRdp && !isXrdp ? false : disableSftp,
        ignore_folder_jumps: ignoreFolderJumps,
        rdp_options: isRdp
          ? {
              server_type: rdpServerType,
              color_depth: rdpColorDepth,
              domain: rdpDomain.trim(),
              redirect_clipboard: rdpRedirectClipboard,
              redirect_drives: rdpRedirectDrives,
              admin_session: rdpAdminSession,
              ignore_cert_warning: rdpIgnoreCertWarning,
              audio_mode: rdpAudioMode,
              keyboard_hook_mode: rdpKeyboardHookMode,
              ...(isXrdp
                ? {
                    ssh_port: parsedRdpSshPort,
                    ssh_username: rdpSshUsername.trim() || undefined,
                    ssh_credential_id: rdpSshCredentialId || undefined,
                  }
                : {}),
            }
          : undefined,
        vnc_options: isVnc
          ? {
              ssh_port: parsedVncSshPort,
              tunnel_via_ssh: vncTunnelViaSsh,
              vnc_credential_id: vncCredentialId || undefined,
              vnc_username: vncUsername.trim() || undefined,
              ignore_tls_verify: vncIgnoreTlsVerify,
              scale_mode: vncScaleMode,
              view_only: vncViewOnly,
              shared_session: vncSharedSession,
            }
          : undefined,
        sort_order: Number.isFinite(parsedSortOrder) ? Math.round(parsedSortOrder) : 0,
        jump_host_ids: jumpHostIds,
      };
      if (editingHost) {
        await updateHost(editingHost.id, payload);
      } else {
        await createHost(payload);
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "儲存主機失敗");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="fixed inset-0 z-50 flex items-center justify-center bg-black/65 p-4"
        onMouseDown={(e) => {
          if (e.target === e.currentTarget) requestClose();
        }}
      >
        <div
          ref={dialogRef}
          tabIndex={-1}
          className="flex max-h-[90vh] w-full max-w-2xl flex-col rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
        >
          <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
            <h2 id={titleId} className="flex items-center gap-2 text-sm font-semibold text-[var(--text-primary)]">
              {isRdp ? (
                <Monitor aria-hidden="true" className="h-4 w-4 text-[var(--protocol-rdp)]" />
              ) : isVnc ? (
                <ScreenShare aria-hidden="true" className="h-4 w-4 text-[var(--protocol-vnc)]" />
              ) : (
                <Server aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
              )}
              <span>
                {editingHost
                  ? `編輯主機：${editingHost.name}`
                  : duplicateFrom
                    ? "複製設定建立新主機"
                    : "新增主機"}
              </span>
            </h2>
            <button
              type="button"
              onClick={requestClose}
              disabled={submitting}
              aria-label="關閉"
              className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <X aria-hidden="true" className="h-4 w-4" />
            </button>
          </div>

          <form
            onSubmit={handleSubmit}
            className="flex-1 space-y-4 overflow-y-auto overscroll-contain p-4"
          >
            {error && (
              <div
                role="alert"
                className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]"
              >
                {error}
              </div>
            )}

            {/* Protocol Segmented Switch */}
            <div className="flex items-center justify-between gap-3 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2">
              <span className="text-xs font-medium text-[var(--text-secondary)]">
                連線協議
              </span>
              <div className="flex items-center rounded bg-[var(--bg-surface)] p-0.5 text-xs">
                <button
                  type="button"
                  aria-pressed={protocol === "ssh"}
                  onClick={() => handleProtocolChange("ssh")}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 font-medium transition-colors ${
                    protocol === "ssh"
                      ? "bg-[var(--accent)] text-white"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <Server aria-hidden="true" className="h-3.5 w-3.5" />
                  SSH / SFTP
                </button>
                <button
                  type="button"
                  aria-pressed={isRdp}
                  onClick={() => handleProtocolChange("rdp")}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 font-medium transition-colors ${
                    isRdp
                      ? "bg-[var(--protocol-rdp-strong)] text-white"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <Monitor aria-hidden="true" className="h-3.5 w-3.5" />
                  RDP
                </button>
                <button
                  type="button"
                  aria-pressed={isVnc}
                  onClick={() => handleProtocolChange("vnc")}
                  className={`flex items-center gap-1.5 rounded px-2.5 py-1 font-medium transition-colors ${
                    isVnc
                      ? "bg-[var(--protocol-vnc-strong)] text-white"
                      : "text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                  }`}
                >
                  <ScreenShare aria-hidden="true" className="h-3.5 w-3.5" />
                  VNC (Linux)
                </button>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor={nameId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  主機名稱 *
                </label>
                <input
                  id={nameId}
                  ref={nameInputRef}
                  name="host-name"
                  type="text"
                  autoComplete="off"
                  spellCheck={false}
                  value={name}
                  onChange={(e) => {
                    setDirty(true);
                    setName(e.target.value);
                  }}
                  placeholder="例如 web-prod-01"
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>

              <div>
                <label htmlFor={folderFieldId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  所屬資料夾
                </label>
                <FolderTreeSelect
                  id={folderFieldId}
                  folders={folders}
                  value={folderId}
                  onChange={(nextFolderId) => {
                    setDirty(true);
                    setFolderId(nextFolderId);
                  }}
                  emptyLabel="（未分類）"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
              <div className="sm:col-span-2">
                <label htmlFor={addressId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  位址 (IPv4 / IPv6 %eth0 / Hostname) *
                </label>
                <input
                  id={addressId}
                  name="host-address"
                  type="text"
                  autoComplete="off"
                  spellCheck={false}
                  value={address}
                  onChange={(e) => {
                    setDirty(true);
                    setAddress(e.target.value);
                  }}
                  placeholder="例如 192.168.1.10 或 host.example.com"
                  className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>

              <div>
                <div className="mb-1 flex items-center justify-between gap-1">
                  <label htmlFor={portId} className="text-xs text-[var(--text-secondary)]">
                    {isVnc ? "VNC Port" : "Port"}
                  </label>
                  {isVnc && (
                    <div className="flex items-center gap-1 text-[10px]">
                      {[
                        { label: ":0", p: "5900" },
                        { label: ":1", p: "5901" },
                        { label: ":2", p: "5902" },
                      ].map((d) => (
                        <button
                          key={d.p}
                          type="button"
                          onClick={() => {
                            setDirty(true);
                            setPortStr(d.p);
                          }}
                          className={`rounded px-1 py-0 transition-colors ${
                            portStr === d.p
                              ? "bg-[var(--protocol-vnc)]/25 text-[var(--protocol-vnc)]"
                              : "bg-[var(--bg-elevated)] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                          }`}
                          title={`Display ${d.label} (Port ${d.p})`}
                        >
                          {d.label}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                <input
                  id={portId}
                  name="host-port"
                  type="number"
                  min={1}
                  max={65535}
                  value={portStr}
                  onChange={(e) => {
                    setDirty(true);
                    setPortStr(e.target.value);
                  }}
                  className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>

              <div>
                <label htmlFor={usernameId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  {isRdp
                    ? credentialId
                      ? "使用者名稱 *"
                      : "使用者名稱（選填）"
                    : isVnc
                      ? vncRequiresSsh || credentialId
                        ? "SSH 帳號 *"
                        : "SSH 帳號（選填）"
                      : "使用者名稱 *"}
                </label>
                <input
                  id={usernameId}
                  name="host-username"
                  type="text"
                  autoComplete="off"
                  spellCheck={false}
                  value={username}
                  onChange={(e) => {
                    setDirty(true);
                    setUsername(e.target.value);
                  }}
                  placeholder={isRdp ? "Administrator" : "root"}
                  className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
              <div className="sm:col-span-2">
                <div className="mb-1 flex items-center justify-between">
                  <label htmlFor={credSelectId} className="text-xs text-[var(--text-secondary)]">
                    {isRdp
                      ? "密碼憑證（選填，留空則於連線時手動輸入）"
                      : isVnc
                        ? vncRequiresSsh
                          ? "SSH / SFTP 認證憑證 *"
                          : "SSH / SFTP 認證憑證（選填）"
                        : "認證憑證 *"}
                  </label>
                  <button
                    type="button"
                    onClick={onOpenManageCredentials}
                    className="text-[11px] text-[var(--accent)] hover:underline"
                  >
                    憑證管理
                  </button>
                </div>
                <select
                  id={credSelectId}
                  name="host-credential"
                  value={credentialId}
                  onChange={(e) => {
                    setDirty(true);
                    setCredentialId(e.target.value);
                  }}
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                >
                  {isRdp ? (
                    <option value="">不綁定憑證（連線時手動輸入）</option>
                  ) : isVnc && !vncRequiresSsh ? (
                    <option value="">不使用 SSH / SFTP 憑證</option>
                  ) : selectableCreds.length === 0 ? (
                    <option value="">尚無可用憑證，請先建立</option>
                  ) : null}
                  {selectableCreds.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name} ({c.auth_type})
                    </option>
                  ))}
                </select>
              </div>

              {isRdp ? (
                <div>
                  <label htmlFor={domainId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                    網域 Domain (選填)
                  </label>
                  <input
                    id={domainId}
                    name="rdp-domain"
                    type="text"
                    autoComplete="off"
                    spellCheck={false}
                    value={rdpDomain}
                    onChange={(e) => {
                      setDirty(true);
                      setRdpDomain(e.target.value);
                    }}
                    placeholder="CORP"
                    className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  />
                </div>
              ) : isVnc ? (
                <div>
                  <label htmlFor={vncSshPortId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                    SSH Port
                  </label>
                  <input
                    id={vncSshPortId}
                    name="vnc-ssh-port"
                    type="number"
                    min={1}
                    max={65535}
                    value={vncSshPortStr}
                    onChange={(e) => {
                      setDirty(true);
                      setVncSshPortStr(e.target.value);
                    }}
                    className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  />
                </div>
              ) : (
                <div>
                  <label htmlFor={keepaliveId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                    Keepalive (秒)
                  </label>
                  <input
                    id={keepaliveId}
                    name="ssh-keepalive"
                    type="number"
                    min={0}
                    value={keepaliveStr}
                    onChange={(e) => {
                      setDirty(true);
                      setKeepaliveStr(e.target.value);
                    }}
                    className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  />
                </div>
              )}

              <div>
                <label htmlFor={timeoutId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  連線逾時 (秒)
                </label>
                <input
                  id={timeoutId}
                  name="host-timeout"
                  type="number"
                  min={1}
                  value={timeoutStr}
                  onChange={(e) => {
                    setDirty(true);
                    setTimeoutStr(e.target.value);
                  }}
                  className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>
            </div>

            {isRdp && (
              <div className="space-y-3 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-medium text-[var(--text-primary)]">
                    RDP 連線與裝置設定
                  </span>
                </div>

                <div className="grid grid-cols-1 gap-2 text-xs sm:grid-cols-2">
                  <div className="flex items-center gap-1.5">
                    <label htmlFor={rdpServerTypeId} className="shrink-0 text-[var(--text-muted)]">
                      目標系統
                    </label>
                    <select
                      id={rdpServerTypeId}
                      name="rdp-server-type"
                      value={rdpServerType}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpServerType(e.target.value as RDPServerType);
                      }}
                      className="flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-1 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="windows">Windows</option>
                      <option value="xrdp">Linux (xrdp)</option>
                    </select>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <label htmlFor={rdpColorDepthId} className="shrink-0 text-[var(--text-muted)]">
                      色彩深度
                    </label>
                    <select
                      id={rdpColorDepthId}
                      name="rdp-color-depth"
                      value={rdpColorDepth}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpColorDepth(Number(e.target.value) as RDPColorDepth);
                      }}
                      className="flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-1 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value={32}>32 位元（預設）</option>
                      <option value={24}>24 位元</option>
                      <option value={16}>16 位元（相容舊 xrdp / Xvnc）</option>
                    </select>
                  </div>
                </div>

                {rdpServerType === "xrdp" && (
                  <p className="text-[11px] text-[var(--text-muted)]">
                    Linux (xrdp) 模式會自動關閉 NLA 與動態解析度調整；若要接回既有的 16 位元 xrdp 桌面，請將色彩深度改為 16 位元。
                  </p>
                )}

                <div className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-3">
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={rdpRedirectClipboard}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpRedirectClipboard(e.target.checked);
                      }}
                    />
                    導向剪貼簿
                  </label>
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={rdpIgnoreCertWarning}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpIgnoreCertWarning(e.target.checked);
                      }}
                    />
                    忽略憑證警告
                  </label>
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={rdpRedirectDrives}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpRedirectDrives(e.target.checked);
                      }}
                    />
                    導向本機磁碟
                  </label>
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={rdpAdminSession}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpAdminSession(e.target.checked);
                      }}
                    />
                    Admin / Console
                  </label>
                  <div className="flex items-center gap-1.5">
                    <label htmlFor={audioId} className="shrink-0 text-[var(--text-muted)]">
                      音訊
                    </label>
                    <select
                      id={audioId}
                      name="rdp-audio"
                      value={rdpAudioMode}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpAudioMode(e.target.value as RDPAudioMode);
                      }}
                      className="flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="local">本機播放</option>
                      <option value="remote">遠端主機</option>
                      <option value="none">靜音</option>
                    </select>
                  </div>
                  <div className="flex items-center gap-1.5 sm:col-span-2">
                    <label htmlFor={rdpKeyboardHookId} className="shrink-0 text-[var(--text-muted)]">
                      Windows 組合鍵
                    </label>
                    <select
                      id={rdpKeyboardHookId}
                      name="rdp-keyboard-hook"
                      value={rdpKeyboardHookMode}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpKeyboardHookMode(e.target.value as RDPKeyboardHookMode);
                      }}
                      className="flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="remote">傳送至遠端主機（含 Alt+Tab / Win，Ctrl+Alt+Home 跳出）</option>
                      <option value="fullscreen">僅全螢幕時傳送至遠端</option>
                      <option value="local">留在本機電腦處理</option>
                    </select>
                  </div>
                </div>
              </div>
            )}

            {isRdp && rdpServerType === "xrdp" && (
              <div className="space-y-3 rounded border border-[var(--protocol-rdp)]/30 bg-[var(--bg-canvas)] p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-medium text-[var(--text-primary)]">
                    SSH / SFTP 設定
                  </span>
                  <span className="text-[11px] text-[var(--text-muted)]">
                    供 Linux (xrdp) 同步開啟 SFTP 檔案瀏覽使用
                  </span>
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div>
                    <label htmlFor={rdpSshPortId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      SSH Port
                    </label>
                    <input
                      id={rdpSshPortId}
                      name="rdp-ssh-port"
                      type="number"
                      min={1}
                      max={65535}
                      value={rdpSshPortStr}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpSshPortStr(e.target.value);
                      }}
                      className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    />
                  </div>

                  <div>
                    <label htmlFor={rdpSshUsernameId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      SSH 使用者名稱（選填）
                    </label>
                    <input
                      id={rdpSshUsernameId}
                      name="rdp-ssh-username"
                      type="text"
                      autoComplete="off"
                      spellCheck={false}
                      value={rdpSshUsername}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpSshUsername(e.target.value);
                      }}
                      placeholder="留空沿用 RDP 使用者名稱"
                      className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    />
                  </div>

                  <div>
                    <label htmlFor={rdpSshCredId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      SSH / SFTP 認證憑證（選填）
                    </label>
                    <select
                      id={rdpSshCredId}
                      name="rdp-ssh-credential"
                      value={rdpSshCredentialId}
                      onChange={(e) => {
                        setDirty(true);
                        setRdpSshCredentialId(e.target.value);
                      }}
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="">沿用 RDP 密碼憑證（無則不啟用）</option>
                      {credentials.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name} ({c.auth_type})
                        </option>
                      ))}
                    </select>
                  </div>
                </div>

                {!disableSftp && !rdpSshCredentialId && !(username.trim() && credentialId) && (
                  <p className="text-[11px] text-[var(--text-muted)]">
                    目前尚未設定獨立 SSH 憑證且未綁定 RDP 密碼憑證；RDP 仍可手動輸入密碼連線，SFTP 將顯示「尚未設定 SSH / SFTP 認證」。
                  </p>
                )}

                <label className="flex cursor-pointer items-center gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 text-xs text-[var(--text-secondary)]">
                  <input
                    type="checkbox"
                    checked={disableSftp}
                    onChange={(e) => {
                      setDirty(true);
                      setDisableSftp(e.target.checked);
                    }}
                  />
                  <span>
                    停用 SFTP 自動連線與瀏覽
                    <span className="ml-1.5 text-[11px] text-[var(--text-muted)]">
                      （勾選後不建立此 xRDP 主機的 SSH / SFTP 連線）
                    </span>
                  </span>
                </label>
              </div>
            )}

            {isVnc && (
              <div className="space-y-3 rounded border border-[var(--protocol-vnc)]/30 bg-[var(--bg-canvas)] p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-medium text-[var(--text-primary)]">
                    Linux VNC 畫面與隧道設定
                  </span>
                  <span className="text-[11px] text-[var(--text-muted)]">
                    Display :1 對應 5901，連線成功後自動同步開啟 SFTP 窗格
                  </span>
                </div>

                <label className="flex cursor-pointer items-center gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 text-xs text-[var(--text-primary)]">
                  <input
                    type="checkbox"
                    checked={vncTunnelViaSsh}
                    onChange={(e) => {
                      setDirty(true);
                      setVncTunnelViaSsh(e.target.checked);
                    }}
                  />
                  <span>
                    透過此主機的 SSH 建立加密隧道（連至遠端 <code className="font-mono-tech">127.0.0.1:{portStr || "5901"}</code>，推薦）
                  </span>
                </label>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div>
                    <label htmlFor={vncCredId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      VNC 密碼憑證（選填）
                    </label>
                    <select
                      id={vncCredId}
                      name="vnc-credential"
                      value={vncCredentialId}
                      onChange={(e) => {
                        setDirty(true);
                        setVncCredentialId(e.target.value);
                      }}
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="">無密碼 / 連線時輸入</option>
                      {passwordCreds.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div>
                    <label htmlFor={vncScaleId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      預設縮放模式
                    </label>
                    <select
                      id={vncScaleId}
                      name="vnc-scale"
                      value={vncScaleMode}
                      onChange={(e) => {
                        setDirty(true);
                        setVncScaleMode(e.target.value as VNCScaleMode);
                      }}
                      className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    >
                      <option value="fit">適應視窗（推薦）</option>
                      <option value="actual">原始 1:1 捲動</option>
                      <option value="remote">自動調整遠端解析度</option>
                    </select>
                  </div>

                  <div>
                    <label htmlFor={vncUserId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                      VNC 帳號（VeNCrypt 選填）
                    </label>
                    <input
                      id={vncUserId}
                      name="vnc-username"
                      type="text"
                      autoComplete="off"
                      spellCheck={false}
                      value={vncUsername}
                      onChange={(e) => {
                        setDirty(true);
                        setVncUsername(e.target.value);
                      }}
                      placeholder="一般 VNC 留空即可"
                      className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                    />
                  </div>
                </div>

                <div className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-3">
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={vncSharedSession}
                      onChange={(e) => {
                        setDirty(true);
                        setVncSharedSession(e.target.checked);
                      }}
                    />
                    共用工作階段（不踢他端）
                  </label>
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={vncViewOnly}
                      onChange={(e) => {
                        setDirty(true);
                        setVncViewOnly(e.target.checked);
                      }}
                    />
                    預設唯讀模式
                  </label>
                  <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={vncIgnoreTlsVerify}
                      onChange={(e) => {
                        setDirty(true);
                        setVncIgnoreTlsVerify(e.target.checked);
                      }}
                    />
                    忽略自簽 TLS 憑證
                  </label>
                </div>
              </div>
            )}

            {/* Effective & Explicit Jump Chain Editor */}
            <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-3">
              <div className="mb-2 flex items-center justify-between">
                <span className="text-xs font-medium text-[var(--text-primary)]">
                  跳板機設定（由外到內依序撥號，合計最多 {MAX_JUMPS} 層）
                </span>
                <span className="text-[11px] text-[var(--text-muted)]">
                  資料夾跳板會串接在主機自訂跳板之前
                </span>
              </div>

              {inherited.jumpIds.length > 0 && (
                <div className="mb-2.5 space-y-1.5 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2.5 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-[11px] font-medium text-[var(--text-secondary)]">
                      繼承自資料夾：
                    </span>
                    <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-[var(--text-secondary)]">
                      <input
                        type="checkbox"
                        checked={ignoreFolderJumps}
                        onChange={(e) => {
                          setDirty(true);
                          setIgnoreFolderJumps(e.target.checked);
                        }}
                      />
                      <span>略過資料夾跳板（強制直連或僅使用下方自訂跳板）</span>
                    </label>
                  </div>

                  <div
                    className={`flex flex-wrap items-center gap-1.5 text-[11px] ${
                      ignoreFolderJumps ? "line-through opacity-50" : ""
                    }`}
                  >
                    {inherited.sources.map((src) => (
                      <span
                        key={src.folderId}
                        className="inline-flex items-center gap-1 rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[var(--text-secondary)]"
                      >
                        <span className="text-[var(--text-muted)]">
                          {src.folderName}:
                        </span>
                        <span className="text-[var(--accent)]">
                          {src.jumpIds
                            .map((id) => hostMap.get(id)?.name ?? id)
                            .join(" → ")}
                        </span>
                      </span>
                    ))}
                  </div>

                  {!ignoreFolderJumps && effective.truncatedSelf && (
                    <div className="text-[11px] text-[var(--accent)]">
                      此主機本身位於所屬資料夾的跳板鏈中，連線到此主機時會自動截斷於自身之前，不會自我跳板。
                    </div>
                  )}
                </div>
              )}

              <JumpChainEditor
                hosts={hosts}
                jumpHostIds={jumpHostIds}
                onChange={(next) => {
                  setDirty(true);
                  setJumpHostIds(next);
                }}
                excludeHostId={editingHost?.id}
              />

              {effective.effectiveJumpIds.length > MAX_JUMPS && (
                <div
                  role="alert"
                  className="mt-2 rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-2.5 py-1.5 text-[11px] text-[var(--status-error)]"
                >
                  資料夾與主機合計共 {effective.effectiveJumpIds.length} 層跳板，超過上限{" "}
                  {MAX_JUMPS} 層，連線時將會失敗，請精簡跳板或勾選略過資料夾跳板。
                </div>
              )}

              <div className="mt-2.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
                <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 text-[var(--text-secondary)]">
                  Local
                </span>
                {effective.effectiveJumpIds.map((jid) => (
                  <span key={jid} className="flex items-center gap-1">
                    <ArrowRight aria-hidden="true" className="h-3 w-3" />
                    <span
                      className={`rounded px-1.5 py-0.5 ${
                        folderJumpSet.has(jid)
                          ? "border border-[var(--accent)]/40 bg-[var(--accent)]/10 text-[var(--accent)]"
                          : "bg-[var(--bg-elevated)] text-[var(--accent)]"
                      }`}
                    >
                      {hostMap.get(jid)?.name ?? jid}
                      {folderJumpSet.has(jid) ? " (資料夾)" : ""}
                    </span>
                  </span>
                ))}
                <ArrowRight aria-hidden="true" className="h-3 w-3" />
                <span className="rounded bg-[var(--bg-surface)] px-1.5 py-0.5 font-medium text-[var(--text-primary)]">
                  {name.trim() || "Target"}
                </span>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="sm:col-span-2">
                <label htmlFor={tagsId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  標籤（逗號分隔）
                </label>
                <input
                  id={tagsId}
                  name="host-tags"
                  type="text"
                  autoComplete="off"
                  spellCheck={false}
                  value={tagsRaw}
                  onChange={(e) => {
                    setDirty(true);
                    setTagsRaw(e.target.value);
                  }}
                  placeholder="例如 prod, linux, bastion"
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>
              <div>
                <label htmlFor={orderId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                  排序
                </label>
                <input
                  id={orderId}
                  name="host-order"
                  type="number"
                  value={sortOrderStr}
                  onChange={(e) => {
                    setDirty(true);
                    setSortOrderStr(e.target.value);
                  }}
                  className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-sm tabular-nums text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                />
              </div>
            </div>

            <div>
              <label htmlFor={notesId} className="mb-1 block text-xs text-[var(--text-secondary)]">
                備註
              </label>
              <textarea
                id={notesId}
                name="host-notes"
                rows={2}
                value={notes}
                onChange={(e) => {
                  setDirty(true);
                  setNotes(e.target.value);
                }}
                className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />
            </div>

            {!isRdp && (
              <label className="flex cursor-pointer items-center gap-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2 text-xs text-[var(--text-secondary)]">
                <input
                  type="checkbox"
                  checked={disableSftp}
                  onChange={(e) => {
                    setDirty(true);
                    setDisableSftp(e.target.checked);
                  }}
                />
                <span>
                  停用 SFTP 自動連線
                  <span className="ml-1.5 text-[11px] text-[var(--text-muted)]">
                    （適合純跳板機或不支援 SFTP 的裝置，避免終端握手時同時開啟 SFTP 通道）
                  </span>
                </span>
              </label>
            )}

            <div className="flex justify-end gap-2 border-t border-[var(--border-subtle)] pt-3">
              <button
                type="button"
                onClick={requestClose}
                disabled={submitting}
                className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={submitting}
                className="rounded bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)] disabled:opacity-50"
              >
                {submitting
                  ? "儲存中…"
                  : editingHost
                    ? "儲存變更"
                    : "新增主機"}
              </button>
            </div>
          </form>
        </div>
      </div>

      <ConfirmActionModal
        open={confirmDiscardOpen}
        title="捨棄未儲存變更？"
        description="此主機設定尚未儲存，關閉後將會遺失目前的編輯內容。"
        confirmLabel="捨棄並關閉"
        cancelLabel="繼續編輯"
        danger={false}
        onClose={() => setConfirmDiscardOpen(false)}
        onConfirm={() => {
          setConfirmDiscardOpen(false);
          onClose();
        }}
      />
    </>
  );
}
