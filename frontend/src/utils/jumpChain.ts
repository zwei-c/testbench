import type { Folder } from "../api/types";

export const MAX_JUMPS = 5;

export interface FolderJumpSource {
  folderId: string;
  folderName: string;
  jumpIds: string[];
}

export interface EffectiveJumpChain {
  sources: FolderJumpSource[];
  folderJumpIds: string[];
  hostJumpIds: string[];
  effectiveJumpIds: string[];
  truncatedSelf: boolean;
}

export function getAncestorFolderJumps(
  folderId: string | null | undefined,
  folders: Folder[]
): { sources: FolderJumpSource[]; jumpIds: string[] } {
  if (!folderId) {
    return { sources: [], jumpIds: [] };
  }

  const folderMap = new Map(folders.map((f) => [f.id, f]));
  const chain: Folder[] = [];
  const visited = new Set<string>();
  let curr: string | null | undefined = folderId;

  while (curr && !visited.has(curr)) {
    visited.add(curr);
    const folder = folderMap.get(curr);
    if (!folder) break;
    chain.push(folder);
    curr = folder.parent_id;
  }

  // Outermost -> innermost ancestor
  chain.reverse();

  const sources: FolderJumpSource[] = [];
  const seenJumps = new Set<string>();
  const jumpIds: string[] = [];

  for (const folder of chain) {
    const ids = (folder.jump_host_ids ?? []).filter(Boolean);
    if (ids.length > 0) {
      sources.push({
        folderId: folder.id,
        folderName: folder.name,
        jumpIds: ids,
      });
    }
    for (const jid of ids) {
      if (!seenJumps.has(jid)) {
        seenJumps.add(jid);
        jumpIds.push(jid);
      }
    }
  }

  return { sources, jumpIds };
}

export function getEffectiveJumpHostIds(
  host: {
    id?: string;
    folder_id: string | null;
    jump_host_ids?: string[];
    ignore_folder_jumps?: boolean;
  },
  folders: Folder[]
): EffectiveJumpChain {
  const hostJumpIds = (host.jump_host_ids ?? []).filter(
    (jid) => Boolean(jid) && jid !== host.id
  );
  const { sources, jumpIds: rawAncestorJumps } = host.ignore_folder_jumps
    ? { sources: [], jumpIds: [] }
    : getAncestorFolderJumps(host.folder_id, folders);

  let folderJumpIds = rawAncestorJumps;
  let truncatedSelf = false;
  if (host.id && !host.ignore_folder_jumps) {
    const selfIdx = folderJumpIds.indexOf(host.id);
    if (selfIdx !== -1) {
      folderJumpIds = folderJumpIds.slice(0, selfIdx);
      truncatedSelf = true;
    }
  }

  const seen = new Set<string>();
  const effectiveJumpIds: string[] = [];
  for (const jid of [...folderJumpIds, ...hostJumpIds]) {
    if (!jid || jid === host.id || seen.has(jid)) continue;
    seen.add(jid);
    effectiveJumpIds.push(jid);
  }

  return {
    sources,
    folderJumpIds,
    hostJumpIds,
    effectiveJumpIds,
    truncatedSelf,
  };
}
