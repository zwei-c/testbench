import { create } from "zustand";
import { api } from "../api/client";
import type {
  Credential,
  CredentialInput,
  Folder,
  FolderInput,
  SSHHost,
  SSHHostInput,
} from "../api/types";

interface InventoryState {
  folders: Folder[];
  credentials: Credential[];
  hosts: SSHHost[];
  loading: boolean;
  error: string | null;

  fetchAll: () => Promise<void>;

  createFolder: (input: FolderInput) => Promise<Folder>;
  updateFolder: (id: string, input: FolderInput) => Promise<Folder>;
  deleteFolder: (id: string) => Promise<void>;

  createCredential: (input: CredentialInput) => Promise<Credential>;
  updateCredential: (id: string, input: CredentialInput) => Promise<Credential>;
  deleteCredential: (id: string) => Promise<void>;

  createHost: (input: SSHHostInput) => Promise<SSHHost>;
  updateHost: (id: string, input: SSHHostInput) => Promise<SSHHost>;
  deleteHost: (id: string) => Promise<void>;

  moveHost: (
    hostId: string,
    targetFolderId: string | null,
    targetIndex?: number
  ) => Promise<void>;
  moveFolder: (
    folderId: string,
    targetParentId: string | null,
    targetIndex?: number
  ) => Promise<void>;
}

export const useInventoryStore = create<InventoryState>((set, get) => ({
  folders: [],
  credentials: [],
  hosts: [],
  loading: false,
  error: null,

  fetchAll: async () => {
    set({ loading: true, error: null });
    try {
      const [folders, credentials, hosts] = await Promise.all([
        api.listFolders(),
        api.listCredentials(),
        api.listHosts(),
      ]);
      set({ folders, credentials, hosts, loading: false });
    } catch (err) {
      set({
        loading: false,
        error: err instanceof Error ? err.message : "載入資料失敗",
      });
    }
  },

  createFolder: async (input) => {
    const created = await api.createFolder(input);
    const folders = await api.listFolders();
    set({ folders });
    return created;
  },

  updateFolder: async (id, input) => {
    const updated = await api.updateFolder(id, input);
    const folders = await api.listFolders();
    set({ folders });
    return updated;
  },

  deleteFolder: async (id) => {
    await api.deleteFolder(id);
    await get().fetchAll();
  },

  createCredential: async (input) => {
    const created = await api.createCredential(input);
    const credentials = await api.listCredentials();
    set({ credentials });
    return created;
  },

  updateCredential: async (id, input) => {
    const updated = await api.updateCredential(id, input);
    const credentials = await api.listCredentials();
    set({ credentials });
    return updated;
  },

  deleteCredential: async (id) => {
    await api.deleteCredential(id);
    const credentials = await api.listCredentials();
    set({ credentials });
  },

  createHost: async (input) => {
    const created = await api.createHost(input);
    const hosts = await api.listHosts();
    set({ hosts });
    return created;
  },

  updateHost: async (id, input) => {
    const updated = await api.updateHost(id, input);
    set((s) => {
      const exists = s.hosts.some((h) => h.id === id);
      const next = exists
        ? s.hosts.map((h) => (h.id === id ? updated : h))
        : [...s.hosts, updated];
      next.sort(
        (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)
      );
      return { hosts: next };
    });
    return updated;
  },

  deleteHost: async (id) => {
    await api.deleteHost(id);
    const hosts = await api.listHosts();
    set({ hosts });
  },

  moveHost: async (hostId, targetFolderId, targetIndex) => {
    const allHosts = get().hosts;
    const moving = allHosts.find((h) => h.id === hostId);
    if (!moving) return;

    const siblings = allHosts
      .filter((h) => h.id !== hostId && (h.folder_id ?? null) === targetFolderId)
      .sort((a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name));

    const insertAt =
      targetIndex === undefined
        ? siblings.length
        : Math.max(0, Math.min(targetIndex, siblings.length));
    siblings.splice(insertAt, 0, { ...moving, folder_id: targetFolderId });

    const updates: SSHHost[] = [];
    const updatedMap = new Map<string, SSHHost>();
    siblings.forEach((h, idx) => {
      const nextOrder = idx * 10;
      const folderChanged = (h.folder_id ?? null) !== targetFolderId;
      const orderChanged = h.sort_order !== nextOrder;
      if (h.id === hostId || folderChanged || orderChanged) {
        const nextHost: SSHHost = {
          ...h,
          folder_id: targetFolderId,
          sort_order: nextOrder,
        };
        updates.push(nextHost);
        updatedMap.set(h.id, nextHost);
      }
    });

    if (updates.length === 0) return;

    set({
      hosts: allHosts
        .map((h) => updatedMap.get(h.id) ?? h)
        .sort((a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)),
    });

    try {
      await Promise.all(
        updates.map((h) =>
          api.updateHost(h.id, {
            folder_id: h.folder_id,
            name: h.name,
            protocol: h.protocol ?? "ssh",
            address: h.address,
            port: h.port,
            username: h.username,
            credential_id: h.credential_id,
            keepalive_sec: h.keepalive_sec,
            timeout_sec: h.timeout_sec,
            tags: h.tags,
            notes: h.notes,
            disable_sftp: h.disable_sftp,
            ignore_folder_jumps: h.ignore_folder_jumps,
            rdp_options: h.rdp_options,
            vnc_options: h.vnc_options,
            sort_order: h.sort_order,
            jump_host_ids: h.jump_host_ids,
          })
        )
      );
      const freshHosts = await api.listHosts();
      set({ hosts: freshHosts });
    } catch (err) {
      await get().fetchAll();
      throw err;
    }
  },

  moveFolder: async (folderId, targetParentId, targetIndex) => {
    const allFolders = get().folders;
    const moving = allFolders.find((f) => f.id === folderId);
    if (!moving) return;

    const folderMap = new Map(allFolders.map((f) => [f.id, f]));
    let curr: string | null = targetParentId;
    const visited = new Set<string>();
    while (curr && !visited.has(curr)) {
      if (curr === folderId) {
        throw new Error("無法將資料夾移動到自身或子資料夾中");
      }
      visited.add(curr);
      curr = folderMap.get(curr)?.parent_id ?? null;
    }

    const siblings = allFolders
      .filter((f) => f.id !== folderId && (f.parent_id ?? null) === targetParentId)
      .sort((a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name));

    const insertAt =
      targetIndex === undefined
        ? siblings.length
        : Math.max(0, Math.min(targetIndex, siblings.length));
    siblings.splice(insertAt, 0, { ...moving, parent_id: targetParentId });

    const updates: Folder[] = [];
    const updatedMap = new Map<string, Folder>();
    siblings.forEach((f, idx) => {
      const nextOrder = idx * 10;
      const parentChanged = (f.parent_id ?? null) !== targetParentId;
      const orderChanged = f.sort_order !== nextOrder;
      if (f.id === folderId || parentChanged || orderChanged) {
        const nextFolder: Folder = {
          ...f,
          parent_id: targetParentId,
          sort_order: nextOrder,
        };
        updates.push(nextFolder);
        updatedMap.set(f.id, nextFolder);
      }
    });

    if (updates.length === 0) return;

    set({
      folders: allFolders
        .map((f) => updatedMap.get(f.id) ?? f)
        .sort((a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)),
    });

    try {
      await Promise.all(
        updates.map((f) =>
          api.updateFolder(f.id, {
            name: f.name,
            parent_id: f.parent_id,
            sort_order: f.sort_order,
            jump_host_ids: f.jump_host_ids ?? [],
          })
        )
      );
      const freshFolders = await api.listFolders();
      set({ folders: freshFolders });
    } catch (err) {
      await get().fetchAll();
      throw err;
    }
  },
}));
