import { create } from "zustand";
import { api } from "../api/client";
import {
  DEFAULT_AUTO_RECONNECT_PREFS,
  sanitizeAutoReconnectPrefs,
  type AutoReconnectPrefs,
} from "../utils/autoReconnect";
import {
  DEFAULT_KEYBINDINGS,
  sanitizeKeybindingMap,
  type KeybindingActionId,
  type KeybindingMap,
} from "../utils/keybindings";
import {
  parseFixedSizeMode,
  sanitizeHostSizeModes,
  type TerminalSizeMode,
} from "../utils/terminalSizing";

const LEGACY_EDITOR_STORAGE_KEY = "testbench.externalEditor.v1";
const SETTINGS_FALLBACK_STORAGE_KEY = "testbench.settings.v1";

interface ExternalEditorPrefs {
  editorCmd: string;
  doubleClickToEdit: boolean;
}

interface PersistedSettingsPayload {
  autoCheckUpdates: boolean;
  autoReconnect: AutoReconnectPrefs;
  keybindings: KeybindingMap;
  externalEditor: ExternalEditorPrefs;
  hostSizeModes: Record<string, TerminalSizeMode>;
}

function readLegacyEditorPrefs(): ExternalEditorPrefs | null {
  try {
    const raw = localStorage.getItem(LEGACY_EDITOR_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<ExternalEditorPrefs>;
    return {
      editorCmd: typeof parsed.editorCmd === "string" ? parsed.editorCmd : "",
      doubleClickToEdit: Boolean(parsed.doubleClickToEdit),
    };
  } catch {
    return null;
  }
}

function readLocalFallback(): PersistedSettingsPayload {
  const legacy = readLegacyEditorPrefs();
  try {
    const raw = localStorage.getItem(SETTINGS_FALLBACK_STORAGE_KEY);
    if (!raw) {
      return {
        autoCheckUpdates: true,
        autoReconnect: { ...DEFAULT_AUTO_RECONNECT_PREFS },
        keybindings: { ...DEFAULT_KEYBINDINGS },
        externalEditor: legacy ?? { editorCmd: "", doubleClickToEdit: false },
        hostSizeModes: {},
      };
    }
    const parsed = JSON.parse(raw) as Partial<PersistedSettingsPayload>;
    return {
      autoCheckUpdates:
        typeof parsed.autoCheckUpdates === "boolean"
          ? parsed.autoCheckUpdates
          : true,
      autoReconnect: sanitizeAutoReconnectPrefs(parsed.autoReconnect),
      keybindings: sanitizeKeybindingMap(parsed.keybindings),
      externalEditor: {
        editorCmd:
          typeof parsed.externalEditor?.editorCmd === "string"
            ? parsed.externalEditor.editorCmd
            : legacy?.editorCmd ?? "",
        doubleClickToEdit:
          typeof parsed.externalEditor?.doubleClickToEdit === "boolean"
            ? parsed.externalEditor.doubleClickToEdit
            : legacy?.doubleClickToEdit ?? false,
      },
      hostSizeModes: sanitizeHostSizeModes(parsed.hostSizeModes),
    };
  } catch {
    return {
      autoCheckUpdates: true,
      autoReconnect: { ...DEFAULT_AUTO_RECONNECT_PREFS },
      keybindings: { ...DEFAULT_KEYBINDINGS },
      externalEditor: legacy ?? { editorCmd: "", doubleClickToEdit: false },
      hostSizeModes: {},
    };
  }
}

function writeLocalFallback(payload: PersistedSettingsPayload): void {
  try {
    localStorage.setItem(SETTINGS_FALLBACK_STORAGE_KEY, JSON.stringify(payload));
    localStorage.setItem(
      LEGACY_EDITOR_STORAGE_KEY,
      JSON.stringify(payload.externalEditor)
    );
  } catch {
    // Ignore localStorage availability errors.
  }
}

export interface SettingsStoreState {
  loaded: boolean;
  saving: boolean;
  autoCheckUpdates: boolean;
  autoReconnect: AutoReconnectPrefs;
  keybindings: KeybindingMap;
  editorCmd: string;
  doubleClickToEdit: boolean;
  hostSizeModes: Record<string, TerminalSizeMode>;

  loadSettings: () => Promise<void>;
  setAutoCheckUpdates: (enabled: boolean) => Promise<void>;
  setAutoReconnect: (patch: Partial<AutoReconnectPrefs>) => Promise<void>;
  setKeybinding: (actionId: KeybindingActionId, combo: string) => Promise<void>;
  resetKeybinding: (actionId: KeybindingActionId) => Promise<void>;
  resetAllKeybindings: () => Promise<void>;
  setEditorCmd: (cmd: string) => Promise<void>;
  setDoubleClickToEdit: (enabled: boolean) => Promise<void>;
  setHostSizeMode: (hostId: string, mode: TerminalSizeMode) => Promise<void>;
}

const initialFallback = readLocalFallback();

export const useSettingsStore = create<SettingsStoreState>((set, get) => {
  async function persistEntries(entries: Record<string, unknown>) {
    const state = get();
    writeLocalFallback({
      autoCheckUpdates: state.autoCheckUpdates,
      autoReconnect: state.autoReconnect,
      keybindings: state.keybindings,
      externalEditor: {
        editorCmd: state.editorCmd,
        doubleClickToEdit: state.doubleClickToEdit,
      },
      hostSizeModes: state.hostSizeModes,
    });
    set({ saving: true });
    try {
      await api.settings.put(entries);
    } catch {
      // Keep optimistic local state when offline / standalone preview.
    } finally {
      set({ saving: false });
    }
  }

  return {
    loaded: false,
    saving: false,
    autoCheckUpdates: initialFallback.autoCheckUpdates,
    autoReconnect: initialFallback.autoReconnect,
    keybindings: initialFallback.keybindings,
    editorCmd: initialFallback.externalEditor.editorCmd,
    doubleClickToEdit: initialFallback.externalEditor.doubleClickToEdit,
    hostSizeModes: initialFallback.hostSizeModes,

    loadSettings: async () => {
      try {
        const remote = await api.settings.get();
        const migratePayload: Record<string, unknown> = {};

        let autoCheckUpdates = true;
        if (typeof remote.autoCheckUpdates === "boolean") {
          autoCheckUpdates = remote.autoCheckUpdates;
        }

        const autoReconnect = sanitizeAutoReconnectPrefs(remote.autoReconnect);
        const keybindings = sanitizeKeybindingMap(remote.keybindings);
        const hostSizeModes = sanitizeHostSizeModes(remote.hostSizeModes);

        let editorCmd = get().editorCmd;
        let doubleClickToEdit = get().doubleClickToEdit;
        if (
          remote.externalEditor &&
          typeof remote.externalEditor === "object"
        ) {
          const ext = remote.externalEditor as Partial<ExternalEditorPrefs>;
          editorCmd = typeof ext.editorCmd === "string" ? ext.editorCmd : "";
          doubleClickToEdit = Boolean(ext.doubleClickToEdit);
        } else {
          const legacy = readLegacyEditorPrefs();
          if (legacy && (legacy.editorCmd || legacy.doubleClickToEdit)) {
            editorCmd = legacy.editorCmd;
            doubleClickToEdit = legacy.doubleClickToEdit;
            migratePayload.externalEditor = legacy;
          }
        }

        writeLocalFallback({
          autoCheckUpdates,
          autoReconnect,
          keybindings,
          externalEditor: { editorCmd, doubleClickToEdit },
          hostSizeModes,
        });
        set({
          loaded: true,
          autoCheckUpdates,
          autoReconnect,
          keybindings,
          editorCmd,
          doubleClickToEdit,
          hostSizeModes,
        });

        if (Object.keys(migratePayload).length > 0) {
          void api.settings.put(migratePayload).catch(() => {});
        }
      } catch {
        set({ loaded: true });
      }
    },

    setAutoCheckUpdates: async (enabled) => {
      set({ autoCheckUpdates: enabled });
      await persistEntries({ autoCheckUpdates: enabled });
    },

    setAutoReconnect: async (patch) => {
      const next = sanitizeAutoReconnectPrefs({
        ...get().autoReconnect,
        ...patch,
      });
      set({ autoReconnect: next });
      await persistEntries({ autoReconnect: next });
    },

    setKeybinding: async (actionId, combo) => {
      const next = { ...get().keybindings, [actionId]: combo };
      set({ keybindings: next });
      await persistEntries({ keybindings: next });
    },

    resetKeybinding: async (actionId) => {
      const next = {
        ...get().keybindings,
        [actionId]: DEFAULT_KEYBINDINGS[actionId],
      };
      set({ keybindings: next });
      await persistEntries({ keybindings: next });
    },

    resetAllKeybindings: async () => {
      const next = { ...DEFAULT_KEYBINDINGS };
      set({ keybindings: next });
      await persistEntries({ keybindings: next });
    },

    setEditorCmd: async (cmd) => {
      const trimmed = cmd.trim();
      const prefs: ExternalEditorPrefs = {
        editorCmd: trimmed,
        doubleClickToEdit: get().doubleClickToEdit,
      };
      set({ editorCmd: trimmed });
      await persistEntries({ externalEditor: prefs });
    },

    setDoubleClickToEdit: async (enabled) => {
      const prefs: ExternalEditorPrefs = {
        editorCmd: get().editorCmd,
        doubleClickToEdit: enabled,
      };
      set({ doubleClickToEdit: enabled });
      await persistEntries({ externalEditor: prefs });
    },

    setHostSizeMode: async (hostId, mode) => {
      const trimmed = hostId.trim();
      if (!trimmed) return;
      const fixed = parseFixedSizeMode(mode) ? mode : undefined;
      const current = get().hostSizeModes;
      if (current[trimmed] === fixed) {
        return;
      }
      const next = { ...current };
      if (fixed) {
        next[trimmed] = fixed;
      } else {
        delete next[trimmed];
      }
      set({ hostSizeModes: next });
      await persistEntries({ hostSizeModes: next });
    },
  };
});

if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => {
    if (e.key !== SETTINGS_FALLBACK_STORAGE_KEY || !e.newValue) {
      return;
    }
    try {
      const parsed = JSON.parse(e.newValue) as Partial<PersistedSettingsPayload>;
      useSettingsStore.setState({
        hostSizeModes: sanitizeHostSizeModes(parsed.hostSizeModes),
      });
    } catch {
      // Ignore malformed cross-window settings updates.
    }
  });
}
