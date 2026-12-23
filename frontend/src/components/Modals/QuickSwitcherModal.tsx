import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { DockviewApi } from "dockview-react";
import {
  Code2,
  Download,
  FileEdit,
  FolderOpen,
  FolderPlus,
  Monitor,
  PanelLeft,
  Plus,
  ScreenShare,
  Search,
  Settings,
  Settings2,
  Terminal,
} from "lucide-react";
import type { CommandSnippet, HostProtocol, SSHHost } from "../../api/types";
import { useDialogA11y } from "../../hooks/useDialogA11y";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useSettingsStore } from "../../stores/settingsStore";
import { useSnippetStore } from "../../stores/snippetStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { isLocalTerminalHostId } from "../../utils/localTerminal";
import { useVncStore } from "../../stores/vncStore";
import { formatKeyCombo } from "../../utils/keybindings";
import { hostSupportsSftp } from "../../utils/sftpHelpers";
import type { SettingsTab } from "./SettingsModal";

interface QuickSwitcherModalProps {
  open: boolean;
  dockApi: DockviewApi | null;
  onClose: () => void;
  onConnectHost: (host: SSHHost) => void;
  onOpenRdpTab: (host: SSHHost) => void;
  onOpenVncTab: (host: SSHHost) => void;
  onOpenSftp: (host: SSHHost) => void;
  onNewHost: () => void;
  onNewFolder: () => void;
  onOpenManage: () => void;
  onToggleSidebar: () => void;
  onOpenSettings: (tab?: SettingsTab) => void;
}

type SwitcherItem =
  | {
      kind: "tab";
      id: string;
      panelId: string;
      title: string;
      subtitle: string;
      protocol: HostProtocol;
      searchText: string;
    }
  | {
      kind: "host";
      id: string;
      host: SSHHost;
      title: string;
      subtitle: string;
      protocol: HostProtocol;
      searchText: string;
    }
  | {
      kind: "snippet";
      id: string;
      snippet: CommandSnippet;
      title: string;
      subtitle: string;
      searchText: string;
    }
  | {
      kind: "action";
      id: string;
      title: string;
      subtitle: string;
      icon: "host" | "folder" | "manage" | "sidebar" | "editor" | "settings" | "updates" | "snippet";
      searchText: string;
      run: () => void;
    };

export function QuickSwitcherModal({
  open,
  dockApi,
  onClose,
  onConnectHost,
  onOpenRdpTab,
  onOpenVncTab,
  onOpenSftp,
  onNewHost,
  onNewFolder,
  onOpenManage,
  onToggleSidebar,
  onOpenSettings,
}: QuickSwitcherModalProps) {
  const titleId = useId();
  const listboxId = useId();
  const itemPrefixId = useId();

  const hosts = useInventoryStore((s) => s.hosts);
  const folders = useInventoryStore((s) => s.folders);
  const snippets = useSnippetStore((s) => s.snippets);
  const triggerSnippet = useSnippetStore((s) => s.triggerSnippet);
  const openCreateSnippetEditor = useSnippetStore((s) => s.openCreateEditor);
  const termPanels = useTerminalStore((s) => s.panels);
  const embedRdpPanels = useRdpStore((s) => s.embedPanels);
  const vncPanels = useVncStore((s) => s.panels);
  const keybindings = useSettingsStore((s) => s.keybindings);

  const [query, setQuery] = useState("");
  const [selectedIdx, setSelectedIdx] = useState(0);
  const dialogRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setSelectedIdx(0);
    }
  }, [open]);

  useDialogA11y({
    open,
    onClose,
    containerRef: dialogRef,
    initialFocusRef: inputRef,
  });

  useEffect(() => {
    if (!open) return;
    listRef.current
      ?.querySelector<HTMLElement>('[data-selected="true"]')
      ?.scrollIntoView({ block: "nearest" });
  }, [open, selectedIdx]);

  const folderNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of folders) {
      map.set(f.id, f.name);
    }
    return map;
  }, [folders]);

  const hostById = useMemo(() => {
    const map = new Map<string, SSHHost>();
    for (const h of hosts) {
      map.set(h.id, h);
    }
    return map;
  }, [hosts]);

  const items = useMemo<SwitcherItem[]>(() => {
    const q = query.trim().toLowerCase();
    const list: SwitcherItem[] = [];

    // 1. Open Dockview tabs
    for (const p of Object.values(termPanels)) {
      const local = isLocalTerminalHostId(p.hostId);
      const searchText = `${p.hostName} ${p.hostAddress} ${local ? "local 本機 terminal" : "ssh"} tab 分頁`.toLowerCase();
      if (!q || searchText.includes(q)) {
        list.push({
          kind: "tab",
          id: `tab:${p.panelId}`,
          panelId: p.panelId,
          title: p.hostName,
          subtitle: local
            ? "已開啟本機終端"
            : `已開啟 SSH 分頁 · ${p.hostAddress}`,
          protocol: "ssh",
          searchText,
        });
      }
    }
    for (const r of Object.values(embedRdpPanels)) {
      const fallbackHost = hostById.get(r.host_id);
      const rdpTitle = r.host_name || fallbackHost?.name || "RDP";
      const rdpAddr =
        r.target_addr ||
        (fallbackHost ? `${fallbackHost.address}:${fallbackHost.port}` : "");
      const searchText = `${rdpTitle} ${rdpAddr} rdp tab 分頁`.toLowerCase();
      if (!q || searchText.includes(q)) {
        list.push({
          kind: "tab",
          id: `tab:${r.panel_id}`,
          panelId: r.panel_id,
          title: rdpTitle,
          subtitle: rdpAddr ? `已開啟 RDP 分頁 · ${rdpAddr}` : "已開啟 RDP 分頁",
          protocol: "rdp",
          searchText,
        });
      }
    }
    for (const v of Object.values(vncPanels)) {
      const searchText = `${v.hostName} ${v.targetAddr || v.hostAddress} vnc tab 分頁`.toLowerCase();
      if (!q || searchText.includes(q)) {
        list.push({
          kind: "tab",
          id: `tab:${v.panelId}`,
          panelId: v.panelId,
          title: v.hostName,
          subtitle: `已開啟 VNC 分頁 · ${v.targetAddr || v.hostAddress}`,
          protocol: "vnc",
          searchText,
        });
      }
    }

    // 2. All Hosts
    for (const h of hosts) {
      const proto: HostProtocol = h.protocol ?? "ssh";
      const folderName = h.folder_id ? folderNameById.get(h.folder_id) ?? "" : "";
      const tags = (h.tags ?? []).join(" ");
      const searchText = `${h.name} ${h.address} ${h.username} ${proto} ${folderName} ${tags}`.toLowerCase();
      if (!q || searchText.includes(q)) {
        const prefix = folderName ? `${folderName} / ` : "";
        list.push({
          kind: "host",
          id: `host:${h.id}`,
          host: h,
          title: h.name,
          subtitle: `${prefix}${h.username ? `${h.username}@` : ""}${h.address}:${h.port}`,
          protocol: proto,
          searchText,
        });
      }
    }

    // 2.5. Custom Command Snippets
    for (const sn of snippets) {
      const tags = (sn.tags ?? []).join(" ");
      const searchText = `${sn.name} ${sn.category} ${sn.command} ${sn.description} ${tags} snippet command 指令 命令`.toLowerCase();
      if (!q || searchText.includes(q)) {
        const catPrefix = sn.category ? `[${sn.category}] ` : "";
        list.push({
          kind: "snippet",
          id: `snippet:${sn.id}`,
          snippet: sn,
          title: sn.name,
          subtitle: `${catPrefix}${sn.command.replace(/\n+/g, " ↵ ")}`,
          searchText,
        });
      }
    }

    // 3. Common Actions
    const actions: SwitcherItem[] = [
      {
        kind: "action",
        id: "act:new-snippet",
        title: "新增常用指令",
        subtitle: "儲存常用 SSH 指令或變數模板以快速執行",
        icon: "snippet",
        searchText: "new snippet command add 新增常用指令 命令 模板",
        run: () => openCreateSnippetEditor(),
      },
      {
        kind: "action",
        id: "act:new-host",
        title: "新增主機",
        subtitle: "建立新的 SSH、RDP 或 VNC 連線主機",
        icon: "host",
        searchText: "new host add 新增主機 建立連線 ssh rdp vnc",
        run: onNewHost,
      },
      {
        kind: "action",
        id: "act:new-folder",
        title: "新增資料夾",
        subtitle: "建立主機分類與跳板繼承資料夾",
        icon: "folder",
        searchText: "new folder 新增資料夾",
        run: onNewFolder,
      },
      {
        kind: "action",
        id: "act:manage",
        title: "憑證與備份管理",
        subtitle: "管理 SSH/RDP/VNC 憑證、資料夾與匯出匯入備份",
        icon: "manage",
        searchText: "credentials backup manage 憑證 備份 管理",
        run: onOpenManage,
      },
      {
        kind: "action",
        id: "act:settings",
        title: "偏好設定與快捷鍵",
        subtitle: "自訂快捷鍵、外部編輯器與自動更新設定",
        icon: "settings",
        searchText: "settings preferences keybindings shortcuts 設定 快捷鍵 編輯器",
        run: () => onOpenSettings("keybindings"),
      },
      {
        kind: "action",
        id: "act:updates",
        title: "檢查軟體更新",
        subtitle: "查看 GitHub Releases 最新版本與下載狀態",
        icon: "updates",
        searchText: "update check version github 更新 版本",
        run: () => onOpenSettings("updates"),
      },
      {
        kind: "action",
        id: "act:sidebar",
        title: "切換側邊欄顯示",
        subtitle: formatKeyCombo(keybindings.toggleSidebar),
        icon: "sidebar",
        searchText: "sidebar collapse toggle 側邊欄 收合 展開",
        run: onToggleSidebar,
      },
    ];
    for (const a of actions) {
      if (!q || a.searchText.toLowerCase().includes(q)) {
        list.push(a);
      }
    }

    return list;
  }, [
    query,
    termPanels,
    embedRdpPanels,
    vncPanels,
    hosts,
    snippets,
    folderNameById,
    hostById,
    keybindings.toggleSidebar,
    openCreateSnippetEditor,
    onNewHost,
    onNewFolder,
    onOpenManage,
    onOpenSettings,
    onToggleSidebar,
  ]);

  useEffect(() => {
    setSelectedIdx((idx) => (items.length === 0 ? 0 : Math.min(idx, items.length - 1)));
  }, [items.length]);

  if (!open) return null;

  function executeItem(item: SwitcherItem, secondary = false) {
    onClose();
    if (item.kind === "tab") {
      dockApi?.getPanel(item.panelId)?.api.setActive();
      return;
    }
    if (item.kind === "host") {
      if (secondary && hostSupportsSftp(item.host)) {
        onOpenSftp(item.host);
        return;
      }
      if (item.protocol === "rdp") {
        onOpenRdpTab(item.host);
        return;
      }
      if (item.protocol === "vnc") {
        onOpenVncTab(item.host);
        return;
      }
      onConnectHost(item.host);
      return;
    }
    if (item.kind === "snippet") {
      void triggerSnippet(item.snippet, {
        execute: secondary ? false : undefined,
      });
      return;
    }
    item.run();
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      data-quick-switcher="true"
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/55 pt-[12vh] backdrop-blur-xs"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-[560px] max-w-[92vw] overflow-hidden rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl ring-1 ring-[var(--border-highlight)] outline-none"
      >
        <h2 id={titleId} className="sr-only">
          快速切換與指令面板
        </h2>
        <div className="flex items-center gap-2 border-b border-[var(--border-subtle)] px-3 py-2.5">
          <Search aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
          <input
            ref={inputRef}
            type="text"
            name="quick-switcher-query"
            role="combobox"
            aria-label="搜尋主機、已開分頁或動作"
            aria-expanded={true}
            aria-controls={listboxId}
            aria-activedescendant={items[selectedIdx] ? `${itemPrefixId}-${selectedIdx}` : undefined}
            autoComplete="off"
            spellCheck={false}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelectedIdx(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                if (items.length > 0) {
                  setSelectedIdx((i) => (i + 1) % items.length);
                }
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                if (items.length > 0) {
                  setSelectedIdx((i) => (i - 1 + items.length) % items.length);
                }
              } else if (e.key === "Enter") {
                e.preventDefault();
                const target = items[selectedIdx];
                if (target) executeItem(target, e.shiftKey);
              }
            }}
            placeholder="搜尋主機、常用指令、已開分頁或動作…"
            className="w-full rounded bg-transparent px-1 text-sm text-[var(--text-primary)] placeholder:text-[var(--text-muted)]"
          />
          <kbd className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-1.5 py-0.5 text-[10px] text-[var(--text-muted)]">
            ESC
          </kbd>
        </div>

        <div
          ref={listRef}
          id={listboxId}
          role="listbox"
          aria-label="切換項目"
          className="max-h-[55vh] overflow-y-auto overscroll-contain p-1.5"
        >
          {items.length === 0 ? (
            <div className="py-8 text-center text-xs text-[var(--text-muted)]">
              找不到符合的主機或動作
            </div>
          ) : (
            items.map((item, idx) => {
              const active = idx === selectedIdx;
              return (
                <button
                  key={item.id}
                  id={`${itemPrefixId}-${idx}`}
                  type="button"
                  role="option"
                  aria-selected={active}
                  data-selected={active ? "true" : undefined}
                  onMouseEnter={() => setSelectedIdx(idx)}
                  onClick={(e) => executeItem(item, e.shiftKey)}
                  className={`flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-xs transition-colors ${
                    active
                      ? "bg-[var(--accent)]/18 text-[var(--text-primary)]"
                      : "text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]"
                  }`}
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    {item.kind === "tab" || item.kind === "host" ? (
                      item.protocol === "rdp" ? (
                        <Monitor aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--protocol-rdp)]" />
                      ) : item.protocol === "vnc" ? (
                        <ScreenShare aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--protocol-vnc)]" />
                      ) : (
                        <Terminal aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                      )
                    ) : item.kind === "snippet" ? (
                      <Code2 aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--status-active)]" />
                    ) : item.icon === "snippet" ? (
                      <Code2 aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : item.icon === "host" ? (
                      <Plus aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : item.icon === "folder" ? (
                      <FolderPlus aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : item.icon === "manage" ? (
                      <Settings2 aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                    ) : item.icon === "editor" ? (
                      <FileEdit aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : item.icon === "settings" ? (
                      <Settings aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : item.icon === "updates" ? (
                      <Download aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                    ) : (
                      <PanelLeft aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                    )}
                    <div className="min-w-0">
                      <div className="truncate font-medium text-[var(--text-primary)]">
                        {item.title}
                      </div>
                      <div className="font-mono-tech truncate text-[11px] text-[var(--text-muted)]">
                        {item.subtitle}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
                    {item.kind === "tab" && (
                      <span className="rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[var(--status-active)]">
                        分頁
                      </span>
                    )}
                    {item.kind === "snippet" && (
                      <span className="rounded bg-[var(--bg-elevated)] px-1.5 py-0.5 text-[var(--text-secondary)]">
                        {active ? "Enter 執行 · Shift+Enter 填入" : "指令"}
                      </span>
                    )}
                    {item.kind === "host" &&
                      hostSupportsSftp(item.host) &&
                      active && (
                        <span className="flex items-center gap-1 rounded bg-[var(--bg-elevated)] px-1.5 py-0.5">
                          <FolderOpen aria-hidden="true" className="h-3 w-3" />
                          Shift+Enter SFTP
                        </span>
                      )}
                  </div>
                </button>
              );
            })
          )}
        </div>

        <div className="flex items-center justify-between border-t border-[var(--border-subtle)] bg-[var(--bg-canvas)]/60 px-3 py-1.5 text-[11px] text-[var(--text-muted)]">
          <span>↑↓ 選擇 · Enter 執行 · Shift+Enter SFTP / 僅填入</span>
          <span className="font-mono-tech">{formatKeyCombo(keybindings.quickSwitcher)}</span>
        </div>
      </div>
    </div>
  );
}
