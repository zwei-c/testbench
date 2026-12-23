import { useEffect, useMemo, useRef, useState } from "react";
import { Copy, Folder as FolderIcon, Search, Terminal as TerminalIcon } from "lucide-react";
import type { SSHHost } from "../../api/types";
import { useInventoryStore } from "../../stores/inventoryStore";

interface PopoutHostPickerProps {
  open: boolean;
  activeHostId?: string;
  onSelectHost: (host: SSHHost) => void;
  onClose: () => void;
}

interface PickerItem {
  key: string;
  kind: "duplicate" | "host";
  host: SSHHost;
  folderName: string;
}

export function PopoutHostPicker({
  open,
  activeHostId,
  onSelectHost,
  onClose,
}: PopoutHostPickerProps) {
  const hosts = useInventoryStore((s) => s.hosts);
  const folders = useInventoryStore((s) => s.folders);

  const [query, setQuery] = useState("");
  const [selectedIndex, setSelectedIndex] = useState(0);

  const containerRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const folderMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of folders) {
      map.set(f.id, f.name);
    }
    return map;
  }, [folders]);

  const sshHosts = useMemo(
    () => hosts.filter((h) => !h.protocol || h.protocol === "ssh"),
    [hosts]
  );

  const activeHost = useMemo(
    () => (activeHostId ? sshHosts.find((h) => h.id === activeHostId) : undefined),
    [activeHostId, sshHosts]
  );

  const items = useMemo<PickerItem[]>(() => {
    const q = query.trim().toLowerCase();
    const out: PickerItem[] = [];

    if (!q && activeHost) {
      out.push({
        key: `dup-${activeHost.id}`,
        kind: "duplicate",
        host: activeHost,
        folderName: activeHost.folder_id
          ? folderMap.get(activeHost.folder_id) ?? ""
          : "",
      });
    }

    for (const h of sshHosts) {
      const folderName = h.folder_id ? folderMap.get(h.folder_id) ?? "" : "";
      if (q) {
        const haystack = [
          h.name,
          h.address,
          h.username,
          folderName,
          ...h.tags,
        ]
          .join(" ")
          .toLowerCase();
        if (!haystack.includes(q)) continue;
      }
      out.push({
        key: h.id,
        kind: "host",
        host: h,
        folderName,
      });
    }

    return out;
  }, [activeHost, folderMap, query, sshHosts]);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    setSelectedIndex(0);
    const raf = window.requestAnimationFrame(() => {
      inputRef.current?.focus();
    });
    return () => window.cancelAnimationFrame(raf);
  }, [open]);

  useEffect(() => {
    if (selectedIndex >= items.length) {
      setSelectedIndex(Math.max(0, items.length - 1));
    }
  }, [items.length, selectedIndex]);

  useEffect(() => {
    if (!open) return;

    function onMouseDown(e: MouseEvent) {
      if (
        containerRef.current &&
        !containerRef.current.contains(e.target as Node)
      ) {
        onClose();
      }
    }

    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    }

    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
    };
  }, [onClose, open]);

  if (!open) return null;

  function handleInputKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSelectedIndex((idx) =>
        items.length === 0 ? 0 : (idx + 1) % items.length
      );
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSelectedIndex((idx) =>
        items.length === 0 ? 0 : (idx - 1 + items.length) % items.length
      );
    } else if (e.key === "Enter") {
      e.preventDefault();
      const chosen = items[selectedIndex];
      if (chosen) {
        onSelectHost(chosen.host);
        onClose();
      }
    }
  }

  return (
    <div
      ref={containerRef}
      role="dialog"
      aria-label="在獨立視窗新增 SSH 分頁"
      className="fixed top-[36px] left-1/2 z-40 w-[380px] max-w-[calc(100vw-2rem)] -translate-x-1/2 overflow-hidden rounded-lg border border-[var(--border-strong)] bg-[var(--bg-elevated)] shadow-2xl ring-1 ring-[var(--border-highlight)]"
    >
      <div className="flex items-center gap-2 border-b border-[var(--border-subtle)] px-3 py-2">
        <Search
          aria-hidden="true"
          className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]"
        />
        <input
          ref={inputRef}
          type="text"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setSelectedIndex(0);
          }}
          onKeyDown={handleInputKeyDown}
          placeholder="搜尋 SSH 主機名稱、位址或標籤…"
          className="min-w-0 flex-1 bg-transparent text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus:outline-none"
        />
      </div>

      <div className="max-h-72 overflow-y-auto p-1">
        {items.length === 0 ? (
          <div className="px-3 py-6 text-center text-xs text-[var(--text-muted)]">
            {sshHosts.length === 0
              ? "目前沒有可用的 SSH 主機"
              : "找不到符合的主機"}
          </div>
        ) : (
          items.map((item, idx) => {
            const active = idx === selectedIndex;
            const isDup = item.kind === "duplicate";
            return (
              <button
                key={item.key}
                type="button"
                onMouseEnter={() => setSelectedIndex(idx)}
                onClick={() => {
                  onSelectHost(item.host);
                  onClose();
                }}
                className={`flex w-full items-center gap-2 rounded px-2.5 py-1.5 text-left transition-colors ${
                  active
                    ? "bg-[var(--accent)]/15 text-[var(--text-primary)]"
                    : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                }`}
              >
                {isDup ? (
                  <Copy
                    aria-hidden="true"
                    className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]"
                  />
                ) : (
                  <TerminalIcon
                    aria-hidden="true"
                    className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-ssh)]"
                  />
                )}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-xs font-medium text-[var(--text-primary)]">
                      {isDup ? `複製目前分頁：${item.host.name}` : item.host.name}
                    </span>
                    {!isDup && item.folderName && (
                      <span className="inline-flex max-w-[100px] items-center gap-0.5 truncate rounded bg-[var(--bg-surface)] px-1 py-0 text-[10px] text-[var(--text-muted)]">
                        <FolderIcon aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
                        <span className="truncate">{item.folderName}</span>
                      </span>
                    )}
                  </div>
                  <div className="font-mono-tech truncate text-[11px] text-[var(--text-muted)]">
                    {item.host.username}@{item.host.address}:{item.host.port || 22}
                  </div>
                </div>
              </button>
            );
          })
        )}
      </div>
    </div>
  );
}
