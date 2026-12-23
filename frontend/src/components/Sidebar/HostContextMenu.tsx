import { useEffect, useRef } from "react";
import {
  Activity,
  Copy,
  Files,
  FolderOpen,
  KeyRound,
  Monitor,
  Pencil,
  ScreenShare,
  Terminal,
  Trash2,
} from "lucide-react";
import type { SSHHost } from "../../api/types";
import { clampMenuPosition, hostSupportsSftp } from "../../utils/sftpHelpers";

interface HostContextMenuProps {
  host: SSHHost | null;
  x: number;
  y: number;
  onClose: () => void;
  onConnect: (host: SSHHost) => void;
  onOpenTerminal?: (host: SSHHost) => void;
  onOpenEmbeddedRdp?: (host: SSHHost, promptCredentials?: boolean) => void;
  onOpenVncTab?: (host: SSHHost) => void;
  onOpenSftp: (host: SSHHost) => void;
  onTest: (host: SSHHost) => void;
  onEdit: (host: SSHHost) => void;
  onDuplicate: (host: SSHHost) => void;
  onCopyAddress: (host: SSHHost) => void;
  onDelete: (host: SSHHost) => void;
}

export function HostContextMenu({
  host,
  x,
  y,
  onClose,
  onConnect,
  onOpenTerminal,
  onOpenEmbeddedRdp,
  onOpenVncTab,
  onOpenSftp,
  onTest,
  onEdit,
  onDuplicate,
  onCopyAddress,
  onDelete,
}: HostContextMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!host) return;
    const prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null;

    const rafId = window.requestAnimationFrame(() => {
      const first = menuRef.current?.querySelector<HTMLElement>('[role="menuitem"]');
      first?.focus();
    });

    function handleOutside(e: MouseEvent) {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        onClose();
      }
    }
    function handleKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
        return;
      }
      if (!menuRef.current) return;
      const items = Array.from(menuRef.current.querySelectorAll<HTMLElement>('[role="menuitem"]'));
      if (items.length === 0) return;
      const idx = items.indexOf(document.activeElement as HTMLElement);
      if (e.key === "ArrowDown") {
        e.preventDefault();
        items[(idx + 1) % items.length].focus();
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        items[(idx - 1 + items.length) % items.length].focus();
      } else if (e.key === "Home") {
        e.preventDefault();
        items[0].focus();
      } else if (e.key === "End") {
        e.preventDefault();
        items[items.length - 1].focus();
      }
    }
    window.addEventListener("mousedown", handleOutside);
    window.addEventListener("keydown", handleKeyDown);
    return () => {
      window.cancelAnimationFrame(rafId);
      window.removeEventListener("mousedown", handleOutside);
      window.removeEventListener("keydown", handleKeyDown);
      if (prevActive && document.contains(prevActive)) {
        window.requestAnimationFrame(() => {
          if (document.contains(prevActive)) {
            prevActive.focus();
          }
        });
      }
    };
  }, [host, onClose]);

  if (!host) return null;

  const { left: clampedX, top: clampedY } = clampMenuPosition(
    x,
    y,
    window.innerWidth,
    window.innerHeight
  );

  const proto = host.protocol ?? "ssh";
  const isRdp = proto === "rdp";
  const isVnc = proto === "vnc";
  const vncHasSsh = isVnc && Boolean(host.username && host.credential_id);

  return (
    <div
      ref={menuRef}
      role="menu"
      aria-label={`${host.name} 操作選單`}
      style={{ left: clampedX, top: clampedY }}
      className="fixed z-50 w-52 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-1 shadow-xl ring-1 ring-[var(--border-highlight)]"
    >
      {isRdp ? (
        <>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              if (onOpenEmbeddedRdp) onOpenEmbeddedRdp(host, false);
              else onConnect(host);
              onClose();
            }}
            className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
          >
            <Monitor aria-hidden="true" className="h-3.5 w-3.5 text-[var(--protocol-rdp)]" />
            開啟內嵌 RDP 分頁
          </button>

          {host.credential_id && onOpenEmbeddedRdp && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onOpenEmbeddedRdp(host, true);
                onClose();
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
            >
              <KeyRound aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
              手動輸入帳密開啟 RDP
            </button>
          )}

          {hostSupportsSftp(host) && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onOpenSftp(host);
                onClose();
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
            >
              <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
              開啟 SFTP 檔案瀏覽
            </button>
          )}
        </>
      ) : isVnc ? (
        <>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              if (onOpenVncTab) onOpenVncTab(host);
              else onConnect(host);
              onClose();
            }}
            className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
          >
            <ScreenShare aria-hidden="true" className="h-3.5 w-3.5 text-[var(--protocol-vnc)]" />
            開啟 VNC 遠端桌面
          </button>

          {vncHasSsh && onOpenTerminal && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onOpenTerminal(host);
                onClose();
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
            >
              <Terminal aria-hidden="true" className="h-3.5 w-3.5 text-[var(--status-active)]" />
              另開 SSH 終端連線
            </button>
          )}

          {hostSupportsSftp(host) && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onOpenSftp(host);
                onClose();
              }}
              className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
            >
              <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
              開啟 SFTP 檔案瀏覽
            </button>
          )}
        </>
      ) : (
        <>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              onConnect(host);
              onClose();
            }}
            className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
          >
            <Terminal aria-hidden="true" className="h-3.5 w-3.5 text-[var(--status-active)]" />
            開啟終端連線
          </button>

          <button
            type="button"
            role="menuitem"
            onClick={() => {
              onOpenSftp(host);
              onClose();
            }}
            className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
          >
            <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
            開啟 SFTP 檔案瀏覽
          </button>
        </>
      )}

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onTest(host);
          onClose();
        }}
        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
      >
        <Activity aria-hidden="true" className="h-3.5 w-3.5 text-[var(--accent)]" />
        測試連線
      </button>

      <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onEdit(host);
          onClose();
        }}
        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
      >
        <Pencil aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
        編輯主機
      </button>

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onCopyAddress(host);
          onClose();
        }}
        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
      >
        <Copy aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
        複製位址
      </button>

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onDuplicate(host);
          onClose();
        }}
        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--text-primary)] hover:bg-[var(--bg-hover)] focus:bg-[var(--bg-hover)]"
      >
        <Files aria-hidden="true" className="h-3.5 w-3.5 text-[var(--text-muted)]" />
        複製設定建立新主機
      </button>

      <div role="separator" className="my-1 border-t border-[var(--border-subtle)]" />

      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onDelete(host);
          onClose();
        }}
        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs text-[var(--status-error)] hover:bg-[var(--status-error)]/15 focus:bg-[var(--status-error)]/15"
      >
        <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
        刪除主機
      </button>
    </div>
  );
}
