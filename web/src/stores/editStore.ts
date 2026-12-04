import { create } from "zustand";
import { api } from "../api/client";
import type { EditEvent, EditSessionInfo } from "../api/types";
import { shouldRefreshDirOnEditSync } from "../utils/sftpHelpers";
import { useSettingsStore } from "./settingsStore";
import { useSftpStore } from "./sftpStore";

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
  editorCmd: useSettingsStore.getState().editorCmd,
  doubleClickToEdit: useSettingsStore.getState().doubleClickToEdit,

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
          const { shouldRefresh, targetDir } = shouldRefreshDirOnEditSync(
            sftp.viewsByHost,
            sess.host_id,
            sess.remote_path
          );
          if (shouldRefresh) {
            void sftp.fetchDir(sess.host_id, targetDir);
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
    const info = await api.edit.open(
      hostId,
      remotePath,
      useSettingsStore.getState().editorCmd
    );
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
    set({ editorCmd: trimmed });
    void useSettingsStore.getState().setEditorCmd(trimmed);
  },

  setDoubleClickToEdit: (enabled) => {
    set({ doubleClickToEdit: enabled });
    void useSettingsStore.getState().setDoubleClickToEdit(enabled);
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

useSettingsStore.subscribe((state) => {
  const cur = useEditStore.getState();
  if (
    cur.editorCmd !== state.editorCmd ||
    cur.doubleClickToEdit !== state.doubleClickToEdit
  ) {
    useEditStore.setState({
      editorCmd: state.editorCmd,
      doubleClickToEdit: state.doubleClickToEdit,
    });
  }
});
