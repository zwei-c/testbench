import { useEffect, useId, useMemo, useRef, useState } from "react";
import {
  ArrowLeftRight,
  ArrowUp,
  Folder as FolderIcon,
  FolderPlus,
  GitBranch,
  Home,
  Loader2,
  Send,
  X,
  Zap,
} from "lucide-react";
import { api } from "../../api/client";
import type {
  SFTPEntry,
  SSHHost,
  TransferConflict,
  TransferItem,
  TransferMode,
  TransferPlan,
} from "../../api/types";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSftpStore } from "../../stores/sftpStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { useVncStore } from "../../stores/vncStore";
import {
  hostSupportsSftp,
  joinPosixPath,
  parentPosixPath,
} from "../../utils/sftpHelpers";
import { getRouteBadgeMeta } from "../Sftp/TransferQueueBar";

export interface RemoteTransferModalProps {
  open: boolean;
  sourceHostId: string;
  items: TransferItem[];
  initialDestHostId?: string;
  initialDestDir?: string;
  onClose: () => void;
  onStarted?: (label: string, routeLabel: string) => void;
}

export function RemoteTransferModal({
  open,
  sourceHostId,
  items,
  initialDestHostId,
  initialDestDir,
  onClose,
  onStarted,
}: RemoteTransferModalProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const destHostSelectRef = useRef<HTMLSelectElement>(null);

  const hosts = useInventoryStore((s) => s.hosts);
  const panels = useTerminalStore((s) => s.panels);
  const vncPanels = useVncStore((s) => s.panels);
  const embedPanels = useRdpStore((s) => s.embedPanels);
  const lastTransferTarget = useSftpStore((s) => s.lastTransferTarget);
  const startRemoteTransfer = useSftpStore((s) => s.startRemoteTransfer);

  const { sftpHosts, connectedHosts, otherHosts, relayCandidateHosts } = useMemo(() => {
    const openIds = new Set<string>();
    for (const p of Object.values(panels)) {
      if (p.status === "active" || p.status === "connecting" || p.status === "detached") {
        openIds.add(p.hostId);
      }
    }
    for (const p of Object.values(vncPanels)) {
      if (p.state === "active" || p.state === "connecting") {
        openIds.add(p.hostId);
      }
    }
    for (const p of Object.values(embedPanels)) {
      if (p.state === "active" || p.state === "connected" || p.state === "connecting") {
        openIds.add(p.host_id);
      }
    }
    const all: SSHHost[] = [];
    const conn: SSHHost[] = [];
    const rest: SSHHost[] = [];
    const relays: SSHHost[] = [];
    for (const h of hosts) {
      const supportsSftp = hostSupportsSftp(h);
      if (h.protocol === "ssh" || !h.protocol || supportsSftp) {
        relays.push(h);
      }
      if (!supportsSftp) continue;
      all.push(h);
      if (openIds.has(h.id)) conn.push(h);
      else rest.push(h);
    }
    return {
      sftpHosts: all,
      connectedHosts: conn,
      otherHosts: rest,
      relayCandidateHosts: relays,
    };
  }, [hosts, panels, vncPanels, embedPanels]);

  const sourceHost = useMemo(
    () => hosts.find((h) => h.id === sourceHostId) ?? null,
    [hosts, sourceHostId]
  );

  const [destHostId, setDestHostId] = useState("");
  const [destDir, setDestDir] = useState("");
  const [mode, setMode] = useState<TransferMode>("auto");
  const [relayHostId, setRelayHostId] = useState("");
  const [conflict, setConflict] = useState<TransferConflict>("overwrite");
  const [compress, setCompress] = useState(false);

  const [plan, setPlan] = useState<TransferPlan | null>(null);
  const [planLoading, setPlanLoading] = useState(false);
  const [planError, setPlanError] = useState<string | null>(null);

  // Inline destination directory browser
  const [showBrowser, setShowBrowser] = useState(false);
  const [browserPath, setBrowserPath] = useState("");
  const [browserHome, setBrowserHome] = useState("");
  const [browserEntries, setBrowserEntries] = useState<SFTPEntry[]>([]);
  const [browserLoading, setBrowserLoading] = useState(false);
  const [browserError, setBrowserError] = useState<string | null>(null);
  const [newFolderDraft, setNewFolderDraft] = useState("");
  const [creatingFolder, setCreatingFolder] = useState(false);

  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  useDialogA11y({
    open,
    onClose,
    disabled: submitting,
    containerRef: dialogRef,
    initialFocusRef: destHostSelectRef,
  });

  const latestListsRef = useRef({
    sftpHosts,
    connectedHosts,
    lastTransferTarget,
  });
  latestListsRef.current = {
    sftpHosts,
    connectedHosts,
    lastTransferTarget,
  };

  // Initialize defaults only on open transition (false -> true) or source host change,
  // so panel status/resize updates never wipe the user's current form selections.
  useEffect(() => {
    if (!open) {
      return;
    }
    const {
      sftpHosts: curSftpHosts,
      connectedHosts: curConnectedHosts,
      lastTransferTarget: curLastTarget,
    } = latestListsRef.current;

    setSubmitError(null);
    setSubmitting(false);
    setMode("auto");
    setRelayHostId("");
    setShowBrowser(false);
    setNewFolderDraft("");

    let pickedHostId = initialDestHostId || "";
    if (!pickedHostId && curLastTarget?.destHostId) {
      if (
        curLastTarget.destHostId !== sourceHostId &&
        curSftpHosts.some((h) => h.id === curLastTarget.destHostId)
      ) {
        pickedHostId = curLastTarget.destHostId;
      }
    }
    if (!pickedHostId) {
      const otherConn = curConnectedHosts.find((h) => h.id !== sourceHostId);
      const otherAny = curSftpHosts.find((h) => h.id !== sourceHostId);
      pickedHostId = otherConn?.id ?? otherAny?.id ?? sourceHostId;
    }
    setDestHostId(pickedHostId);

    if (initialDestDir) {
      setDestDir(initialDestDir);
    } else if (
      curLastTarget &&
      curLastTarget.destHostId === pickedHostId &&
      curLastTarget.destDir
    ) {
      setDestDir(curLastTarget.destDir);
    } else {
      const cachedView = useSftpStore.getState().viewsByHost[pickedHostId];
      setDestDir(cachedView?.currentPath || cachedView?.homeDir || "");
    }
  }, [open, sourceHostId, initialDestHostId, initialDestDir]);

  // Resolve destination home dir if destDir is empty when destination host changes.
  useEffect(() => {
    if (!open || !destHostId) return;
    let canceled = false;
    const cached = useSftpStore.getState().viewsByHost[destHostId];
    if (!destDir && (cached?.currentPath || cached?.homeDir)) {
      setDestDir(cached.currentPath || cached.homeDir);
      return;
    }
    if (!destDir) {
      void api.sftp
        .list(destHostId)
        .then((res) => {
          if (!canceled && res.supported && res.path) {
            setDestDir((cur) => cur || res.path);
          }
        })
        .catch(() => {});
    }
    return () => {
      canceled = true;
    };
  }, [open, destHostId, destDir]);

  // Live jump-host route preview.
  useEffect(() => {
    if (!open || !sourceHostId || !destHostId) {
      setPlan(null);
      return;
    }
    let canceled = false;
    setPlanLoading(true);
    setPlanError(null);
    void api.sftp
      .planTransfer({
        source_host_id: sourceHostId,
        dest_host_id: destHostId,
        mode,
        relay_host_id: mode === "relay" && relayHostId ? relayHostId : undefined,
      })
      .then((res) => {
        if (!canceled) {
          setPlan(res);
          setPlanError(null);
        }
      })
      .catch((err) => {
        if (!canceled) {
          setPlan(null);
          setPlanError(err instanceof Error ? err.message : "無法分析傳輸路徑");
        }
      })
      .finally(() => {
        if (!canceled) setPlanLoading(false);
      });
    return () => {
      canceled = true;
    };
  }, [open, sourceHostId, destHostId, mode, relayHostId]);

  async function loadBrowserDir(targetHostId: string, remotePath?: string) {
    setBrowserLoading(true);
    setBrowserError(null);
    try {
      const res = await api.sftp.list(targetHostId, remotePath);
      if (!res.supported) {
        setBrowserError(res.unsupported_reason || "此主機不支援 SFTP");
        setBrowserEntries([]);
        return;
      }
      setBrowserPath(res.path);
      setBrowserHome(res.home_dir || res.path);
      setDestDir(res.path);
      setBrowserEntries(
        (res.entries ?? [])
          .filter((e) => e.is_dir || e.link_is_dir)
          .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }))
      );
    } catch (err) {
      setBrowserError(err instanceof Error ? err.message : "無法載入目錄");
    } finally {
      setBrowserLoading(false);
    }
  }

  async function handleCreateBrowserFolder() {
    const trimmed = newFolderDraft.trim();
    if (!trimmed || !destHostId || !browserPath) return;
    setCreatingFolder(true);
    try {
      const fullPath = joinPosixPath(browserPath, trimmed);
      await api.sftp.mkdir(destHostId, fullPath, true);
      setNewFolderDraft("");
      await loadBrowserDir(destHostId, fullPath);
    } catch (err) {
      setBrowserError(err instanceof Error ? err.message : "建立資料夾失敗");
    } finally {
      setCreatingFolder(false);
    }
  }

  if (!open) return null;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!sourceHostId || !destHostId || !destDir.trim() || items.length === 0) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      const task = await startRemoteTransfer({
        source_host_id: sourceHostId,
        dest_host_id: destHostId,
        items,
        dest_dir: destDir.trim(),
        mode,
        relay_host_id: mode === "relay" && relayHostId ? relayHostId : undefined,
        conflict,
        compress,
      });
      onStarted?.(task.label, task.route_label);
      onClose();
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : "啟動遠端傳輸失敗");
    } finally {
      setSubmitting(false);
    }
  }

  const routeMeta = plan ? getRouteBadgeMeta(plan.recommended.kind) : null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="flex max-h-[88vh] w-full max-w-lg flex-col overflow-hidden rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)]"
      >
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <div className="flex items-center gap-2">
            <ArrowLeftRight aria-hidden="true" className="h-4 w-4 text-[var(--accent)]" />
            <h2 id={titleId} className="text-sm font-semibold text-[var(--text-primary)]">
              傳送到其他主機
            </h2>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label="關閉視窗"
            className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="flex min-h-0 flex-1 flex-col">
          <div className="space-y-3.5 overflow-y-auto px-4 py-3.5 text-xs">
            {/* Source summary */}
            <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[var(--text-muted)]">來源主機</span>
                <span className="font-medium text-[var(--text-primary)]">
                  {sourceHost?.name ?? sourceHostId}
                  {sourceHost ? ` (${sourceHost.address})` : ""}
                </span>
              </div>
              <div className="mt-1 flex items-center justify-between gap-2">
                <span className="text-[var(--text-muted)]">已選項目</span>
                <span className="font-mono-tech text-[var(--accent)]">
                  {items.length} 項
                  {items.length === 1 ? ` · ${items[0].name || items[0].path}` : ""}
                </span>
              </div>
              {items.length > 1 && (
                <div className="font-mono-tech mt-1.5 max-h-16 overflow-y-auto border-t border-[var(--border-subtle)] pt-1 text-[11px] text-[var(--text-muted)]">
                  {items.slice(0, 8).map((it) => (
                    <div key={it.path} className="truncate">
                      {it.is_dir ? "📁 " : "📄 "}
                      {it.name || it.path}
                    </div>
                  ))}
                  {items.length > 8 && <div>…另有 {items.length - 8} 個項目</div>}
                </div>
              )}
            </div>

            {/* Destination Host */}
            <div className="space-y-1">
              <label className="block font-medium text-[var(--text-secondary)]">
                目標主機
              </label>
              <select
                ref={destHostSelectRef}
                value={destHostId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setDestHostId(nextId);
                  setShowBrowser(false);
                  const cached = useSftpStore.getState().viewsByHost[nextId];
                  setDestDir(cached?.currentPath || cached?.homeDir || "");
                }}
                className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              >
                {connectedHosts.length > 0 && (
                  <optgroup label="已連線主機">
                    {connectedHosts.map((h) => (
                      <option key={h.id} value={h.id}>
                        ● {h.name} ({h.address}){h.id === sourceHostId ? " [同主機]" : ""}
                      </option>
                    ))}
                  </optgroup>
                )}
                {otherHosts.length > 0 && (
                  <optgroup label="其他主機">
                    {otherHosts.map((h) => (
                      <option key={h.id} value={h.id}>
                        {h.name} ({h.address}){h.id === sourceHostId ? " [同主機]" : ""}
                      </option>
                    ))}
                  </optgroup>
                )}
              </select>
            </div>

            {/* Destination Directory + Inline Browser */}
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="font-medium text-[var(--text-secondary)]">
                  目標遠端目錄
                </label>
                <button
                  type="button"
                  disabled={!destHostId}
                  onClick={() => {
                    if (!showBrowser) {
                      setShowBrowser(true);
                      void loadBrowserDir(destHostId, destDir || undefined);
                    } else {
                      setShowBrowser(false);
                    }
                  }}
                  className="text-[11px] text-[var(--accent)] hover:underline disabled:opacity-40"
                >
                  {showBrowser ? "收合目錄瀏覽" : "瀏覽遠端資料夾…"}
                </button>
              </div>
              <input
                type="text"
                required
                value={destDir}
                onChange={(e) => setDestDir(e.target.value)}
                placeholder="/home/user/target"
                spellCheck={false}
                className="font-mono-tech w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:ring-1 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              />

              {showBrowser && (
                <div className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2">
                  <div className="mb-1.5 flex items-center gap-1">
                    <button
                      type="button"
                      onClick={() => void loadBrowserDir(destHostId, browserHome || undefined)}
                      title="家目錄"
                      className="rounded border border-[var(--border-subtle)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                    >
                      <Home className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      disabled={!browserPath || browserPath === "/"}
                      onClick={() =>
                        void loadBrowserDir(destHostId, parentPosixPath(browserPath))
                      }
                      title="上一層"
                      className="rounded border border-[var(--border-subtle)] p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
                    >
                      <ArrowUp className="h-3 w-3" />
                    </button>
                    <span className="font-mono-tech min-w-0 flex-1 truncate text-[11px] text-[var(--text-muted)]">
                      {browserPath || "載入中…"}
                    </span>
                  </div>

                  {browserError ? (
                    <div className="py-2 text-[11px] text-[var(--status-error)]">
                      {browserError}
                    </div>
                  ) : browserLoading ? (
                    <div className="flex items-center justify-center gap-1.5 py-3 text-[11px] text-[var(--text-muted)]">
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      載入目錄中…
                    </div>
                  ) : browserEntries.length === 0 ? (
                    <div className="py-2 text-center text-[11px] text-[var(--text-muted)]">
                      此目錄下沒有子資料夾
                    </div>
                  ) : (
                    <div className="max-h-32 space-y-0.5 overflow-y-auto">
                      {browserEntries.map((entry) => (
                        <button
                          key={entry.path}
                          type="button"
                          onClick={() => void loadBrowserDir(destHostId, entry.path)}
                          className="flex w-full items-center gap-1.5 rounded px-2 py-1 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)]"
                        >
                          <FolderIcon className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                          <span className="truncate">{entry.name}</span>
                        </button>
                      ))}
                    </div>
                  )}

                  {/* Quick mkdir */}
                  <div className="mt-1.5 flex items-center gap-1 border-t border-[var(--border-subtle)] pt-1.5">
                    <input
                      type="text"
                      value={newFolderDraft}
                      onChange={(e) => setNewFolderDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") {
                          e.preventDefault();
                          void handleCreateBrowserFolder();
                        }
                      }}
                      placeholder="在此建立新資料夾…"
                      className="min-w-0 flex-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] text-[var(--text-primary)] focus-visible:border-[var(--accent)] focus-visible:outline-none"
                    />
                    <button
                      type="button"
                      disabled={!newFolderDraft.trim() || creatingFolder}
                      onClick={() => void handleCreateBrowserFolder()}
                      className="inline-flex items-center gap-1 rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] disabled:opacity-40"
                    >
                      <FolderPlus className="h-3 w-3" />
                      建立
                    </button>
                  </div>
                </div>
              )}
            </div>

            {/* Transfer Routing Mode & Relay Host */}
            <div className="space-y-2 rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2.5">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium text-[var(--text-secondary)]">
                  傳輸路由（跳板機感知）
                </span>
                <div className="flex flex-wrap gap-1">
                  {(
                    [
                      { id: "auto", label: "自動 (推薦)" },
                      { id: "direct", label: "強制直傳" },
                      { id: "relay", label: "指定中繼機" },
                      { id: "stream", label: "本機串流" },
                    ] as const
                  ).map((opt) => (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => {
                        setMode(opt.id);
                        if (opt.id !== "relay") setRelayHostId("");
                      }}
                      className={`rounded border px-2 py-0.5 text-[11px] transition-colors ${
                        mode === opt.id
                          ? "border-[var(--accent)] bg-[var(--accent)]/15 font-medium text-[var(--accent)]"
                          : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              {mode === "relay" && (
                <div className="space-y-1">
                  <label className="block text-[11px] text-[var(--text-muted)]">
                    選擇透過哪台機器中繼轉傳
                  </label>
                  <select
                    value={relayHostId}
                    onChange={(e) => setRelayHostId(e.target.value)}
                    className="w-full rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-xs text-[var(--text-primary)]"
                  >
                    <option value="">
                      {plan?.common_jump_name
                        ? `自動使用共同跳板機 (${plan.common_jump_name})`
                        : "請選擇中繼主機…"}
                    </option>
                    {relayCandidateHosts.map((h) => (
                      <option key={h.id} value={h.id}>
                        {h.name} ({h.address})
                        {plan?.common_jump_id === h.id ? " ★ 共同跳板機" : ""}
                      </option>
                    ))}
                  </select>
                </div>
              )}

              {/* Live Route Plan Preview */}
              {planLoading ? (
                <div className="flex items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
                  <Loader2 className="h-3 w-3 animate-spin" />
                  分析跳板拓撲中…
                </div>
              ) : planError ? (
                <div className="text-[11px] text-[var(--status-error)]">{planError}</div>
              ) : plan && routeMeta ? (
                <div className="space-y-1 border-t border-[var(--border-subtle)] pt-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span
                      className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium ${routeMeta.className}`}
                    >
                      {plan.recommended.kind === "direct" ? (
                        <Zap className="h-3 w-3" />
                      ) : (
                        <GitBranch className="h-3 w-3" />
                      )}
                      {routeMeta.label}
                    </span>
                    <span className="font-mono-tech text-[11px] text-[var(--text-primary)]">
                      {plan.recommended.label}
                    </span>
                  </div>
                  <div className="text-[11px] text-[var(--text-muted)]">
                    {plan.recommended.description}
                  </div>
                  {(plan.source_chain.length > 1 || plan.dest_chain.length > 1) && (
                    <div className="font-mono-tech space-y-0.5 pt-0.5 text-[10px] text-[var(--text-muted)] opacity-85">
                      <div>來源跳板鏈：{plan.source_chain.join(" → ")}</div>
                      <div>目標跳板鏈：{plan.dest_chain.join(" → ")}</div>
                    </div>
                  )}
                  {plan.recommended.kind !== "stream" &&
                    plan.recommended.kind !== "same-host" && (
                      <div className="pt-0.5 text-[10px] leading-snug text-[var(--text-muted)] opacity-80">
                        內網直傳／中繼會以記憶體一次性金鑰暫時寫入遠端{" "}
                        <code className="font-mono-tech">~/.ssh/authorized_keys</code>
                        （完成後自動清除）並略過遠端主機指紋確認；敏感或共用主機可改選「本機串流」。
                      </div>
                    )}
                </div>
              ) : null}
            </div>

            {/* Conflict & Compression */}
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <label className="text-[var(--text-secondary)]">同名檔案</label>
                <select
                  value={conflict}
                  onChange={(e) => setConflict(e.target.value as TransferConflict)}
                  className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1 text-xs text-[var(--text-primary)]"
                >
                  <option value="overwrite">覆蓋現有檔案</option>
                  <option value="skip">略過已存在</option>
                  <option value="sync">增量同步 (僅更新較新)</option>
                </select>
              </div>
              <label className="flex cursor-pointer items-center gap-1.5 text-[var(--text-secondary)]">
                <input
                  type="checkbox"
                  checked={compress}
                  onChange={(e) => setCompress(e.target.checked)}
                  className="rounded border-[var(--border-subtle)]"
                />
                <span>啟用傳輸壓縮 (跨網段建議)</span>
              </label>
            </div>

            {submitError && (
              <div className="rounded border border-[var(--status-error)]/40 bg-[var(--status-error)]/10 px-3 py-2 text-xs text-[var(--status-error)]">
                {submitError}
              </div>
            )}
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-[var(--border-subtle)] px-4 py-2.5">
            <button
              type="button"
              disabled={submitting}
              onClick={onClose}
              className="rounded border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || !destHostId || !destDir.trim() || items.length === 0 || Boolean(planError)}
              className="inline-flex items-center gap-1.5 rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:opacity-90 disabled:opacity-45"
            >
              {submitting ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Send className="h-3.5 w-3.5" />
              )}
              開始傳輸
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
