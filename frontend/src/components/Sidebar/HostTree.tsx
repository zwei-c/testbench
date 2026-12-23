import { useEffect, useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Folder as FolderIcon,
  FolderOpen,
  Monitor,
  MoreHorizontal,
  Pencil,
  Plus,
  ScreenShare,
} from "lucide-react";
import type { Folder, SSHHost } from "../../api/types";
import { useInventoryStore } from "../../stores/inventoryStore";
import { useRdpStore } from "../../stores/rdpStore";
import { useTerminalStore } from "../../stores/terminalStore";
import { useVncStore } from "../../stores/vncStore";

interface HostTreeProps {
  folders: Folder[];
  hosts: SSHHost[];
  query: string;
  testingHostId: string | null;
  onConnectHost: (host: SSHHost) => void;
  onNewHost?: () => void;
  onEditFolder: (folder: Folder) => void;
  onOpenContextMenu: (host: SSHHost, x: number, y: number) => void;
  onError?: (title: string, detail?: string) => void;
}

type DragItem = { kind: "host" | "folder"; id: string };
type DropTarget = {
  kind: "folder" | "host" | "root";
  id: string | null;
  position: "before" | "inside" | "after";
};

const DND_MIME = "application/x-testbench-tree";

export function HostTree({
  folders,
  hosts,
  query,
  testingHostId,
  onConnectHost,
  onNewHost,
  onEditFolder,
  onOpenContextMenu,
  onError,
}: HostTreeProps) {
  const panels = useTerminalStore((s) => s.panels);
  const embedPanels = useRdpStore((s) => s.embedPanels);
  const vncPanels = useVncStore((s) => s.panels);
  const moveHost = useInventoryStore((s) => s.moveHost);
  const moveFolder = useInventoryStore((s) => s.moveFolder);

  const [collapsed, setCollapsed] = useState<Record<string, boolean>>(() => {
    try {
      const raw = window.localStorage.getItem("testbench.hostTree.collapsed.v1");
      if (raw) {
        const parsed = JSON.parse(raw) as unknown;
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          return parsed as Record<string, boolean>;
        }
      }
    } catch {
      // ignore storage errors
    }
    return {};
  });

  useEffect(() => {
    try {
      window.localStorage.setItem(
        "testbench.hostTree.collapsed.v1",
        JSON.stringify(collapsed)
      );
    } catch {
      // ignore storage errors
    }
  }, [collapsed]);
  const [dragItem, setDragItem] = useState<DragItem | null>(null);
  const [dropTarget, setDropTarget] = useState<DropTarget | null>(null);

  const activeCountsByHost = useMemo(() => {
    const counts = new Map<string, number>();
    for (const p of Object.values(panels)) {
      if (
        p.status === "active" ||
        p.status === "connecting" ||
        p.status === "detached"
      ) {
        counts.set(p.hostId, (counts.get(p.hostId) ?? 0) + 1);
      }
    }
    return counts;
  }, [panels]);

  const activeRdpCountsByHost = useMemo(() => {
    const counts = new Map<string, number>();
    for (const ep of Object.values(embedPanels)) {
      if (ep.state === "connecting" || ep.state === "connected" || ep.state === "active") {
        counts.set(ep.host_id, (counts.get(ep.host_id) ?? 0) + 1);
      }
    }
    return counts;
  }, [embedPanels]);

  const connectingRdpHostIds = useMemo(() => {
    const ids = new Set<string>();
    for (const ep of Object.values(embedPanels)) {
      if (ep.state === "connecting" || ep.state === "connected") {
        ids.add(ep.host_id);
      }
    }
    return ids;
  }, [embedPanels]);

  const activeVncCountsByHost = useMemo(() => {
    const counts = new Map<string, number>();
    for (const vp of Object.values(vncPanels)) {
      if (vp.state === "connecting" || vp.state === "active" || vp.state === "auth_required") {
        counts.set(vp.hostId, (counts.get(vp.hostId) ?? 0) + 1);
      }
    }
    return counts;
  }, [vncPanels]);

  const connectingVncHostIds = useMemo(() => {
    const ids = new Set<string>();
    for (const vp of Object.values(vncPanels)) {
      if (vp.state === "connecting") {
        ids.add(vp.hostId);
      }
    }
    return ids;
  }, [vncPanels]);

  const normalizedQuery = query.trim().toLowerCase();
  const canDrag = !normalizedQuery;

  const filteredHosts = useMemo(() => {
    if (!normalizedQuery) return hosts;
    return hosts.filter((h) => {
      if (h.name.toLowerCase().includes(normalizedQuery)) return true;
      if (h.address.toLowerCase().includes(normalizedQuery)) return true;
      if (h.username.toLowerCase().includes(normalizedQuery)) return true;
      return h.tags.some((t) => t.toLowerCase().includes(normalizedQuery));
    });
  }, [hosts, normalizedQuery]);

  const { folderMap, childrenMap, hostsByFolder, ungroupedHosts } =
    useMemo(() => {
      const fMap = new Map<string, Folder>();
      const cMap = new Map<string | null, Folder[]>();
      const folderIds = new Set(folders.map((f) => f.id));

      for (const f of folders) {
        fMap.set(f.id, f);
        const pid =
          f.parent_id && folderIds.has(f.parent_id) ? f.parent_id : null;
        const list = cMap.get(pid) ?? [];
        list.push(f);
        cMap.set(pid, list);
      }

      for (const list of cMap.values()) {
        list.sort(
          (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)
        );
      }

      const hMap = new Map<string, SSHHost[]>();
      const ungrouped: SSHHost[] = [];
      for (const h of filteredHosts) {
        if (h.folder_id && folderIds.has(h.folder_id)) {
          const list = hMap.get(h.folder_id) ?? [];
          list.push(h);
          hMap.set(h.folder_id, list);
        } else {
          ungrouped.push(h);
        }
      }

      for (const list of hMap.values()) {
        list.sort(
          (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)
        );
      }
      ungrouped.sort(
        (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)
      );

      return {
        folderMap: fMap,
        childrenMap: cMap,
        hostsByFolder: hMap,
        ungroupedHosts: ungrouped,
      };
    }, [folders, filteredHosts]);

  function folderHasMatch(folderId: string): boolean {
    if ((hostsByFolder.get(folderId)?.length ?? 0) > 0) return true;
    const sub = childrenMap.get(folderId) ?? [];
    return sub.some((child) => folderHasMatch(child.id));
  }

  function toggleFolder(id: string) {
    setCollapsed((prev) => ({ ...prev, [id]: !prev[id] }));
  }

  function isDescendantOrSelf(
    ancestorId: string,
    candidateId: string | null
  ): boolean {
    let curr = candidateId;
    const visited = new Set<string>();
    while (curr && !visited.has(curr)) {
      if (curr === ancestorId) return true;
      visited.add(curr);
      curr = folderMap.get(curr)?.parent_id ?? null;
    }
    return false;
  }

  function updateDropTarget(next: DropTarget) {
    setDropTarget((prev) =>
      prev &&
      prev.kind === next.kind &&
      prev.id === next.id &&
      prev.position === next.position
        ? prev
        : next
    );
  }

  function isTreeDrag(e: React.DragEvent): boolean {
    return (
      dragItem !== null &&
      Array.from(e.dataTransfer.types).includes(DND_MIME)
    );
  }

  function handleDragStart(
    e: React.DragEvent,
    kind: "host" | "folder",
    id: string
  ) {
    if (!canDrag) {
      e.preventDefault();
      return;
    }
    e.stopPropagation();
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData(DND_MIME, `${kind}:${id}`);
    setDragItem({ kind, id });
  }

  function handleDragEnd() {
    setDragItem(null);
    setDropTarget(null);
  }

  async function executeDrop(target: DropTarget) {
    if (!dragItem) return;
    const dragging = dragItem;
    setDragItem(null);
    setDropTarget(null);

    try {
      if (dragging.kind === "host") {
        if (target.kind === "root") {
          await moveHost(dragging.id, null);
          return;
        }
        if (target.kind === "folder" && target.id) {
          setCollapsed((prev) => ({ ...prev, [target.id!]: false }));
          await moveHost(dragging.id, target.id);
          return;
        }
        if (target.kind === "host" && target.id) {
          const targetHost = hosts.find((h) => h.id === target.id);
          if (!targetHost) return;
          const folderId = targetHost.folder_id ?? null;
          const siblings = (
            folderId ? hostsByFolder.get(folderId) ?? [] : ungroupedHosts
          ).filter((h) => h.id !== dragging.id);
          const idx = siblings.findIndex((h) => h.id === targetHost.id);
          if (idx === -1) return;
          const insertIdx = target.position === "before" ? idx : idx + 1;
          await moveHost(dragging.id, folderId, insertIdx);
        }
      } else {
        if (target.kind === "root") {
          await moveFolder(dragging.id, null);
          return;
        }
        if (target.kind === "folder" && target.id) {
          const targetFolder = folderMap.get(target.id);
          if (!targetFolder) return;
          if (target.position === "inside") {
            if (isDescendantOrSelf(dragging.id, targetFolder.id)) return;
            setCollapsed((prev) => ({ ...prev, [targetFolder.id]: false }));
            await moveFolder(dragging.id, targetFolder.id);
          } else {
            const parentId = targetFolder.parent_id ?? null;
            if (isDescendantOrSelf(dragging.id, parentId)) return;
            const siblings = (childrenMap.get(parentId) ?? []).filter(
              (f) => f.id !== dragging.id
            );
            const idx = siblings.findIndex((f) => f.id === targetFolder.id);
            if (idx === -1) return;
            const insertIdx = target.position === "before" ? idx : idx + 1;
            await moveFolder(dragging.id, parentId, insertIdx);
          }
        }
      }
    } catch (err) {
      onError?.(
        "移動失敗",
        err instanceof Error ? err.message : "無法更新項目順序"
      );
    }
  }

  function renderHostRow(host: SSHHost, depth: number) {
    const proto = host.protocol ?? "ssh";
    const isRdp = proto === "rdp";
    const isVnc = proto === "vnc";
    const activeCount = isRdp
      ? (activeRdpCountsByHost.get(host.id) ?? 0)
      : isVnc
        ? (activeVncCountsByHost.get(host.id) ?? 0) + (activeCountsByHost.get(host.id) ?? 0)
        : (activeCountsByHost.get(host.id) ?? 0);
    const isProtoConnecting =
      (isRdp && connectingRdpHostIds.has(host.id)) ||
      (isVnc && connectingVncHostIds.has(host.id));
    const isBusy = testingHostId === host.id || isProtoConnecting;
    const defaultPort = isRdp ? 3389 : isVnc ? 5901 : 22;
    const isDragging = dragItem?.kind === "host" && dragItem.id === host.id;
    const isDropBefore =
      dropTarget?.kind === "host" &&
      dropTarget.id === host.id &&
      dropTarget.position === "before";
    const isDropAfter =
      dropTarget?.kind === "host" &&
      dropTarget.id === host.id &&
      dropTarget.position === "after";

    return (
      <div
        key={host.id}
        role="treeitem"
        tabIndex={0}
        aria-label={`${host.name} (${isRdp ? "RDP" : isVnc ? "VNC" : "SSH"}, ${host.address})`}
        draggable={canDrag}
        onDragStart={(e) => handleDragStart(e, "host", host.id)}
        onDragEnd={handleDragEnd}
        onDragOver={(e) => {
          if (!isTreeDrag(e) || dragItem?.kind !== "host") return;
          if (dragItem.id === host.id) return;
          e.preventDefault();
          e.stopPropagation();
          e.dataTransfer.dropEffect = "move";
          const rect = e.currentTarget.getBoundingClientRect();
          const pos =
            e.clientY - rect.top < rect.height / 2 ? "before" : "after";
          updateDropTarget({ kind: "host", id: host.id, position: pos });
        }}
        onDrop={(e) => {
          if (!isTreeDrag(e) || dragItem?.kind !== "host") return;
          if (dragItem.id === host.id) return;
          e.preventDefault();
          e.stopPropagation();
          const rect = e.currentTarget.getBoundingClientRect();
          const pos =
            e.clientY - rect.top < rect.height / 2 ? "before" : "after";
          void executeDrop({ kind: "host", id: host.id, position: pos });
        }}
        onDoubleClick={() => onConnectHost(host)}
        onKeyDown={(e) => {
          if (e.target !== e.currentTarget) return;
          if (e.key === "Enter") {
            e.preventDefault();
            onConnectHost(host);
          } else if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
            e.preventDefault();
            const rect = e.currentTarget.getBoundingClientRect();
            onOpenContextMenu(host, rect.left + 24, rect.bottom);
          }
        }}
        onContextMenu={(e) => {
          e.preventDefault();
          onOpenContextMenu(host, e.clientX, e.clientY);
        }}
        style={{ paddingLeft: `${depth * 14 + 10}px` }}
        title={
          isRdp
            ? canDrag
              ? "雙擊或按 Enter 開啟 RDP 遠端桌面；拖曳可排序或移動資料夾；右鍵開啟選單"
              : "雙擊或按 Enter 開啟 RDP 遠端桌面；右鍵開啟選單"
            : isVnc
              ? canDrag
                ? "雙擊或按 Enter 開啟 Linux VNC 桌面與 SFTP；拖曳可排序或移動資料夾；右鍵開啟選單"
                : "雙擊或按 Enter 開啟 Linux VNC 桌面與 SFTP；右鍵開啟選單"
              : canDrag
                ? "雙擊或按 Enter 開啟終端；拖曳可排序或移動資料夾；右鍵開啟選單"
                : "雙擊或按 Enter 開啟終端；右鍵開啟選單"
        }
        className={`group relative flex cursor-pointer items-center justify-between rounded py-1.5 pr-2 hover:bg-[var(--bg-hover)] select-none ${
          isDragging ? "opacity-40" : ""
        }`}
      >
        {isDropBefore && (
          <div className="pointer-events-none absolute top-0 right-1 left-2 h-0.5 rounded bg-[var(--accent)]" />
        )}
        {isDropAfter && (
          <div className="pointer-events-none absolute right-1 bottom-0 left-2 h-0.5 rounded bg-[var(--accent)]" />
        )}

        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className={`h-2 w-2 shrink-0 rounded-full ${
                isBusy
                  ? "animate-pulse motion-reduce:animate-none bg-[var(--accent)]"
                  : activeCount > 0
                    ? "bg-[var(--status-active)]"
                    : "bg-[var(--border-strong)]"
              }`}
            />
            {isRdp && (
              <Monitor
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-rdp)]"
              />
            )}
            {isVnc && (
              <ScreenShare
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-vnc)]"
              />
            )}
            <span className="truncate text-sm text-[var(--text-primary)]">
              {host.name}
            </span>
            {isRdp && host.rdp_options?.server_type === "xrdp" && (
              <span className="shrink-0 rounded border border-[var(--protocol-rdp)]/35 bg-[var(--protocol-rdp)]/10 px-1 py-0 text-[10px] leading-4 text-[var(--protocol-rdp)]">
                xrdp
              </span>
            )}
          </div>
          <div className="font-mono-tech ml-4 truncate text-xs text-[var(--text-muted)]">
            {host.username ? `${host.username}@` : ""}
            {host.address}
            {isVnc ? `:${host.port}` : host.port !== defaultPort ? `:${host.port}` : ""}
          </div>
        </div>

        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            const rect = e.currentTarget.getBoundingClientRect();
            onOpenContextMenu(host, rect.right, rect.bottom);
          }}
          className="ml-1 rounded p-1 text-[var(--text-muted)] opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
          title="主機操作"
          aria-label={`${host.name} 主機操作`}
        >
          <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>
    );
  }

  function renderFolder(folder: Folder, depth: number) {
    if (normalizedQuery && !folderHasMatch(folder.id)) {
      return null;
    }
    const isCollapsed = normalizedQuery ? false : Boolean(collapsed[folder.id]);
    const subFolders = childrenMap.get(folder.id) ?? [];
    const folderHosts = hostsByFolder.get(folder.id) ?? [];
    const isDragging = dragItem?.kind === "folder" && dragItem.id === folder.id;

    const isDropTarget =
      dropTarget?.kind === "folder" && dropTarget.id === folder.id;
    const isDropInside = isDropTarget && dropTarget.position === "inside";
    const isDropBefore = isDropTarget && dropTarget.position === "before";
    const isDropAfter = isDropTarget && dropTarget.position === "after";

    function resolveFolderPosition(
      e: React.DragEvent
    ): "before" | "inside" | "after" | null {
      if (!isTreeDrag(e)) return null;
      if (dragItem?.kind === "host") {
        return "inside";
      }
      if (dragItem?.kind === "folder") {
        if (dragItem.id === folder.id) return null;
        const rect = e.currentTarget.getBoundingClientRect();
        const ratio = (e.clientY - rect.top) / Math.max(rect.height, 1);
        if (ratio < 0.25) {
          return isDescendantOrSelf(dragItem.id, folder.parent_id ?? null)
            ? null
            : "before";
        }
        if (ratio > 0.75) {
          return isDescendantOrSelf(dragItem.id, folder.parent_id ?? null)
            ? null
            : "after";
        }
        return isDescendantOrSelf(dragItem.id, folder.id) ? null : "inside";
      }
      return null;
    }

    return (
      <div key={folder.id}>
        <div
          role="treeitem"
          aria-expanded={!isCollapsed}
          tabIndex={0}
          draggable={canDrag}
          onDragStart={(e) => handleDragStart(e, "folder", folder.id)}
          onDragEnd={handleDragEnd}
          onDragOver={(e) => {
            const pos = resolveFolderPosition(e);
            if (!pos) return;
            e.preventDefault();
            e.stopPropagation();
            e.dataTransfer.dropEffect = "move";
            updateDropTarget({ kind: "folder", id: folder.id, position: pos });
          }}
          onDrop={(e) => {
            const pos = resolveFolderPosition(e);
            if (!pos) return;
            e.preventDefault();
            e.stopPropagation();
            void executeDrop({ kind: "folder", id: folder.id, position: pos });
          }}
          onClick={() => toggleFolder(folder.id)}
          onKeyDown={(e) => {
            if (e.target !== e.currentTarget) return;
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              toggleFolder(folder.id);
            } else if (e.key === "ArrowRight" && isCollapsed) {
              e.preventDefault();
              setCollapsed((prev) => ({ ...prev, [folder.id]: false }));
            } else if (e.key === "ArrowLeft" && !isCollapsed) {
              e.preventDefault();
              setCollapsed((prev) => ({ ...prev, [folder.id]: true }));
            }
          }}
          style={{ paddingLeft: `${depth * 14 + 6}px` }}
          className={`group relative flex cursor-pointer items-center gap-1.5 rounded py-1.5 pr-2 text-[13px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] select-none ${
            isDragging ? "opacity-40" : ""
          } ${
            isDropInside
              ? "bg-[var(--accent)]/15 ring-1 ring-[var(--accent)]"
              : ""
          }`}
        >
          {isDropBefore && (
            <div className="pointer-events-none absolute top-0 right-1 left-2 h-0.5 rounded bg-[var(--accent)]" />
          )}
          {isDropAfter && (
            <div className="pointer-events-none absolute right-1 bottom-0 left-2 h-0.5 rounded bg-[var(--accent)]" />
          )}

          {isCollapsed ? (
            <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
          ) : (
            <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
          )}
          {isCollapsed ? (
            <FolderIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]/80" />
          ) : (
            <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
          )}
          <span className="min-w-0 flex-1 truncate">{folder.name}</span>

          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onEditFolder(folder);
            }}
            title="編輯資料夾與跳板機"
            aria-label={`編輯資料夾 ${folder.name}`}
            className="shrink-0 rounded p-1 text-[var(--text-muted)] opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-[var(--bg-elevated)] hover:text-[var(--text-primary)]"
          >
            <Pencil aria-hidden="true" className="h-3 w-3" />
          </button>
        </div>

        {!isCollapsed && (
          <div role="group">
            {subFolders.map((sub) => renderFolder(sub, depth + 1))}
            {folderHosts.map((h) => renderHostRow(h, depth + 1))}
          </div>
        )}
      </div>
    );
  }

  const rootFolders = childrenMap.get(null) ?? [];

  if (hosts.length === 0 && folders.length === 0) {
    return (
      <div className="space-y-3 p-4 text-center text-xs text-[var(--text-muted)]">
        <p>尚無任何主機，建立第一台主機即可開始連線。</p>
        {onNewHost && (
          <button
            type="button"
            onClick={onNewHost}
            className="inline-flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            新增主機
          </button>
        )}
      </div>
    );
  }

  if (filteredHosts.length === 0 && normalizedQuery) {
    return (
      <div className="p-4 text-center text-xs text-[var(--text-muted)]">
        找不到符合「{query}」的主機
      </div>
    );
  }

  const isRootDrop = dropTarget?.kind === "root";

  return (
    <div
      role="tree"
      aria-label="主機清單"
      className="flex min-h-full flex-col px-1.5 py-1"
      onDragOver={(e) => {
        if (!isTreeDrag(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "move";
        updateDropTarget({ kind: "root", id: null, position: "inside" });
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          setDropTarget(null);
        }
      }}
      onDrop={(e) => {
        if (!isTreeDrag(e)) return;
        e.preventDefault();
        void executeDrop({ kind: "root", id: null, position: "inside" });
      }}
    >
      <div className="space-y-0.5">
        {rootFolders.map((f) => renderFolder(f, 0))}
        {ungroupedHosts.map((h) => renderHostRow(h, 0))}
      </div>

      <div
        className={`mt-2 flex-1 rounded transition ${
          dragItem
            ? isRootDrop
              ? "border border-dashed border-[var(--accent)] bg-[var(--accent)]/10"
              : "border border-dashed border-[var(--border-subtle)]"
            : ""
        }`}
      >
        {dragItem && (
          <div className="px-2 py-3 text-center text-xs text-[var(--text-muted)]">
            放開以移至最上層
          </div>
        )}
      </div>
    </div>
  );
}
