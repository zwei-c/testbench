import { create } from "zustand";
import { api } from "../api/client";
import type { EditEvent, EditSessionInfo } from "../api/types";
import { useSftpStore } from "./sftpStore";

const PREFS_STORAGE_KEY = "testbench.externalEditor.v1";

interface EditorPrefs {
  editorCmd: string;
  doubleClickToEdit: boolean;
}

function loadPrefs(): EditorPrefs {
  try {
    const raw = localStorage.getItem(PREFS_STORAGE_KEY);
    if (!raw) return { editorCmd: "", doubleClickToEdit: false };
    const parsed = JSON.parse(raw) as Partial<EditorPrefs>;
    return {
      editorCmd: typeof parsed.editorCmd === "string" ? parsed.editorCmd : "",
      doubleClickToEdit: Boolean(parsed.doubleClickToEdit),
    };
  } catch {
    return { editorCmd: "", doubleClickToEdit: false };
  }
}

function savePrefs(prefs: EditorPrefs) {
  try {
    localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify(prefs));
  } catch {
    // Ignore localStorage quota/availability errors.
  }
}

function parentPosixDir(p: string): string {
  const trimmed = p.replace(/\/+$/, "");
  const idx = trimmed.lastIndexOf("/");
  if (idx <= 0) return "/";
  return trimmed.slice(0, idx);
}

interface EditStoreState {
  sessions: EditSessionInfo[];
  dismissedIds: Record<string, boolean>;
  editorCmd: string;
  doubleClickToEdit: boolean;

  fetchSessions: () => Promise<void>;
  connectEvents: () => () => void;
  openFile: (hostId: string, remotePath: string) => Promise<EditSessionInfo>;
  syncSession: (id: string, force?: boolean) => Promise<EditSessionInfo>;
  setAutoSync: (id: string, enabled: boolean) => Promise<EditSessionInfo>;
  reloadSession: (id: string) => Promise<EditSessionInfo>;
  closeSession: (id: string) => Promise<void>;
  dismissToast: (id: string) => void;
  setEditorCmd: (cmd: string) => void;
  setDoubleClickToEdit: (enabled: boolean) => void;
  hasUnsavedChanges: () => boolean;
}

const initialPrefs = loadPrefs();

function upsertSession(list: EditSessionInfo[], next: EditSessionInfo): EditSessionInfo[] {
  const idx = list.findIndex((s) => s.id === next.id);
  if (idx === -1) return [next, ...list];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

export const useEditStore = create<EditStoreState>((set, get) => ({
  sessions: [],
  dismissedIds: {},
  editorCmd: initialPrefs.editorCmd,
  doubleClickToEdit: initialPrefs.doubleClickToEdit,

  fetchSessions: async () => {
    try {
      const sessions = await api.edit.list();
      set({ sessions });
    } catch {
      // Ignore transient fetch errors.
    }
  },

  connectEvents: () => {
    void get().fetchSessions();
    const es = new EventSource(api.edit.eventsUrl());
    es.onopen = () => {
      void get().fetchSessions();
    };
    es.onmessage = (ev) => {
      try {
        const parsed = JSON.parse(ev.data) as EditEvent;
        if (!parsed?.session?.id) return;
        const sess = parsed.session;

        if (parsed.type === "closed") {
          set((s) => {
            const dismissedIds = { ...s.dismissedIds };
            delete dismissedIds[sess.id];
            return {
              sessions: s.sessions.filter((item) => item.id !== sess.id),
              dismissedIds,
            };
          });
          return;
        }

        set((s) => {
          const dismissedIds = { ...s.dismissedIds };
          if (parsed.type === "pending" || parsed.type === "conflict") {
            delete dismissedIds[sess.id];
          }
          return {
            sessions: upsertSession(s.sessions, sess),
            dismissedIds,
          };
        });

        if (parsed.type === "synced") {
          const sftp = useSftpStore.getState();
          if (
            sftp.activeHostId === sess.host_id &&
            sftp.currentPath === parentPosixDir(sess.remote_path)
          ) {
            void sftp.refresh();
          }
        }
      } catch {
        // Ignore malformed SSE frames.
      }
    };
    return () => {
      es.close();
    };
  },

  openFile: async (hostId, remotePath) => {
    const info = await api.edit.open(hostId, remotePath, get().editorCmd);
    set((s) => ({
      sessions: upsertSession(s.sessions, info),
    }));
    return info;
  },

  syncSession: async (id, force = false) => {
    const info = await api.edit.sync(id, force);
    set((s) => {
      const dismissedIds = { ...s.dismissedIds };
      delete dismissedIds[id];
      return {
        sessions: upsertSession(s.sessions, info),
        dismissedIds,
      };
    });
    return info;
  },

  setAutoSync: async (id, enabled) => {
    const info = await api.edit.setAutoSync(id, enabled);
    set((s) => ({
      sessions: upsertSession(s.sessions, info),
    }));
    return info;
  },

  reloadSession: async (id) => {
    const info = await api.edit.reload(id);
    set((s) => {
      const dismissedIds = { ...s.dismissedIds };
      delete dismissedIds[id];
      return {
        sessions: upsertSession(s.sessions, info),
        dismissedIds,
      };
    });
    return info;
  },

  closeSession: async (id) => {
    await api.edit.close(id);
    set((s) => {
      const dismissedIds = { ...s.dismissedIds };
      delete dismissedIds[id];
      return {
        sessions: s.sessions.filter((item) => item.id !== id),
        dismissedIds,
      };
    });
  },

  dismissToast: (id) =>
    set((s) => ({
      dismissedIds: { ...s.dismissedIds, [id]: true },
    })),

  setEditorCmd: (cmd) => {
    const trimmed = cmd.trim();
    savePrefs({ editorCmd: trimmed, doubleClickToEdit: get().doubleClickToEdit });
    set({ editorCmd: trimmed });
  },

  setDoubleClickToEdit: (enabled) => {
    savePrefs({ editorCmd: get().editorCmd, doubleClickToEdit: enabled });
    set({ doubleClickToEdit: enabled });
  },

  hasUnsavedChanges: () =>
    get().sessions.some(
      (s) =>
        s.status === "pending" ||
        s.status === "syncing" ||
        s.status === "conflict" ||
        s.status === "error"
    ),
}));
