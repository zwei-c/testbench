import { create } from "zustand";
import { api } from "../api/client";
import { eventHub } from "../api/eventHub";
import type { CommandSnippet, CommandSnippetInput } from "../api/types";
import { terminalRegistry } from "../terminal/terminalRegistry";
import {
  extractSnippetVariables,
  normalizeSnippetCommand,
} from "../utils/snippetTemplate";
import { usePopoutStore } from "./popoutStore";
import { useTerminalStore } from "./terminalStore";

export interface SnippetNotice {
  id: number;
  kind: "success" | "error" | "info";
  title: string;
  detail?: string;
}

export interface SnippetEditorState {
  open: boolean;
  editing: CommandSnippet | null;
  initialCategory?: string;
  initialCommand?: string;
  initialName?: string;
}

export interface SnippetRunState {
  open: boolean;
  snippet: CommandSnippet | null;
  panelId: string | null;
  executeOverride: boolean | null;
}

export interface TriggerSnippetResult {
  action: "sent" | "prompt" | "copied" | "none";
  targetCount?: number;
}

interface SnippetStoreState {
  snippets: CommandSnippet[];
  loading: boolean;
  loaded: boolean;
  error: string | null;
  lastVarValues: Record<string, Record<string, string>>;

  editorState: SnippetEditorState;
  runState: SnippetRunState;
  notice: SnippetNotice | null;

  fetchSnippets: () => Promise<void>;
  connectEvents: () => () => void;
  createSnippet: (input: CommandSnippetInput) => Promise<CommandSnippet>;
  updateSnippet: (id: string, input: CommandSnippetInput) => Promise<CommandSnippet>;
  deleteSnippet: (id: string) => Promise<void>;
  togglePin: (snippet: CommandSnippet) => Promise<void>;

  openCreateEditor: (defaults?: {
    category?: string;
    command?: string;
    name?: string;
  }) => void;
  openEditEditor: (snippet: CommandSnippet) => void;
  closeEditor: () => void;

  closeRunModal: () => void;
  clearNotice: () => void;
  showNotice: (
    kind: SnippetNotice["kind"],
    title: string,
    detail?: string
  ) => void;

  triggerSnippet: (
    snippet: CommandSnippet,
    opts?: { panelId?: string | null; execute?: boolean }
  ) => Promise<TriggerSnippetResult>;
  executeResolvedSnippet: (
    snippet: CommandSnippet,
    resolvedCommand: string,
    opts: {
      panelId: string | null;
      execute: boolean;
      varValues?: Record<string, string>;
    }
  ) => Promise<TriggerSnippetResult>;
}

let noticeTimer: number | null = null;
let noticeSeq = 0;

/**
 * Returns true when a resolved snippet command has no dispatchable content.
 * Uses the same normalization as terminal dispatch so "\n" / "\r\n" only
 * expansions are treated as empty too, and trims whitespace-only commands
 * (spaces / tabs) that would otherwise be sent as blank input.
 */
export function isResolvedSnippetCommandEmpty(
  resolvedCommand: string
): boolean {
  return normalizeSnippetCommand(resolvedCommand).trim().length === 0;
}

/**
 * Resolves the best target SSH terminal panel in the current window.
 * Prefers an explicitly supplied panelId, then the currently focused activePanelId,
 * and finally falls back to the only active non-popout SSH terminal if unambiguous.
 */
export function resolveTargetTerminalPanelId(
  preferredPanelId?: string | null
): string | null {
  if (preferredPanelId && terminalRegistry.hasActiveConnection(preferredPanelId)) {
    return preferredPanelId;
  }
  const { activePanelId, panels } = useTerminalStore.getState();
  const popouts = usePopoutStore.getState().popouts;

  if (
    activePanelId &&
    !popouts[activePanelId] &&
    terminalRegistry.hasActiveConnection(activePanelId)
  ) {
    return activePanelId;
  }

  // Fallback: if exactly one active local SSH terminal is open, target it directly.
  const activeLocalIds = Object.keys(panels).filter(
    (id) => !popouts[id] && terminalRegistry.hasActiveConnection(id)
  );
  if (activeLocalIds.length === 1) {
    return activeLocalIds[0];
  }
  return null;
}

export const useSnippetStore = create<SnippetStoreState>((set, get) => ({
  snippets: [],
  loading: false,
  loaded: false,
  error: null,
  lastVarValues: {},

  editorState: {
    open: false,
    editing: null,
  },
  runState: {
    open: false,
    snippet: null,
    panelId: null,
    executeOverride: null,
  },
  notice: null,

  fetchSnippets: async () => {
    set({ loading: true, error: null });
    try {
      const snippets = await api.snippets.list();
      set({ snippets, loading: false, loaded: true });
    } catch (err) {
      set({
        loading: false,
        error: err instanceof Error ? err.message : "無法載入常用指令",
      });
    }
  },

  connectEvents: () => {
    return eventHub.subscribe<{ snippets?: CommandSnippet[] }>(
      "snippets",
      (env) => {
        if (env.type === "snapshot" && Array.isArray(env.data?.snippets)) {
          set({
            snippets: env.data.snippets,
            loading: false,
            loaded: true,
            error: null,
          });
        }
      }
    );
  },

  createSnippet: async (input) => {
    const created = await api.snippets.create(input);
    set((state) => {
      if (state.snippets.some((s) => s.id === created.id)) {
        return state;
      }
      return { snippets: [created, ...state.snippets] };
    });
    return created;
  },

  updateSnippet: async (id, input) => {
    const updated = await api.snippets.update(id, input);
    set((state) => ({
      snippets: state.snippets.map((s) => (s.id === id ? updated : s)),
    }));
    return updated;
  },

  deleteSnippet: async (id) => {
    await api.snippets.delete(id);
    set((state) => ({
      snippets: state.snippets.filter((s) => s.id !== id),
    }));
  },

  togglePin: async (snippet) => {
    const updated = await api.snippets.update(snippet.id, {
      name: snippet.name,
      category: snippet.category,
      command: snippet.command,
      description: snippet.description,
      tags: snippet.tags,
      send_enter: snippet.send_enter,
      pinned: !snippet.pinned,
      sort_order: snippet.sort_order,
    });
    set((state) => ({
      snippets: state.snippets.map((s) => (s.id === snippet.id ? updated : s)),
    }));
  },

  openCreateEditor: (defaults) =>
    set({
      editorState: {
        open: true,
        editing: null,
        initialCategory: defaults?.category,
        initialCommand: defaults?.command,
        initialName: defaults?.name,
      },
    }),

  openEditEditor: (snippet) =>
    set({
      editorState: {
        open: true,
        editing: snippet,
      },
    }),

  closeEditor: () =>
    set({
      editorState: {
        open: false,
        editing: null,
      },
    }),

  closeRunModal: () =>
    set({
      runState: {
        open: false,
        snippet: null,
        panelId: null,
        executeOverride: null,
      },
    }),

  clearNotice: () => {
    if (noticeTimer !== null) {
      window.clearTimeout(noticeTimer);
      noticeTimer = null;
    }
    set({ notice: null });
  },

  showNotice: (kind, title, detail) => {
    const id = ++noticeSeq;
    if (noticeTimer !== null) {
      window.clearTimeout(noticeTimer);
    }
    set({ notice: { id, kind, title, detail } });
    noticeTimer = window.setTimeout(() => {
      noticeTimer = null;
      set((state) => (state.notice?.id === id ? { notice: null } : state));
    }, 3500);
  },

  triggerSnippet: async (snippet, opts) => {
    const targetPanelId = resolveTargetTerminalPanelId(opts?.panelId);
    const effectiveExecute =
      opts?.execute !== undefined ? opts.execute : snippet.send_enter;

    const vars = extractSnippetVariables(snippet.command);
    if (vars.length > 0) {
      set({
        runState: {
          open: true,
          snippet,
          panelId: targetPanelId,
          executeOverride:
            opts?.execute !== undefined ? opts.execute : null,
        },
      });
      return { action: "prompt" };
    }

    return get().executeResolvedSnippet(snippet, snippet.command, {
      panelId: targetPanelId,
      execute: effectiveExecute,
    });
  },

  executeResolvedSnippet: async (snippet, resolvedCommand, opts) => {
    if (opts.varValues) {
      set((state) => ({
        lastVarValues: {
          ...state.lastVarValues,
          [snippet.id]: { ...opts.varValues },
        },
      }));
    }

    // An empty expansion is a template/input problem, not a connection problem.
    // Reject it before touching the clipboard or terminal so the user does not
    // see the misleading "terminal disconnected" error.
    if (isResolvedSnippetCommandEmpty(resolvedCommand)) {
      get().showNotice(
        "error",
        "展開後指令為空",
        "請確認變數值或指令內容後再試"
      );
      return { action: "none" };
    }

    const targetPanelId = resolveTargetTerminalPanelId(opts.panelId);
    if (!targetPanelId) {
      try {
        await navigator.clipboard.writeText(resolvedCommand);
        get().showNotice(
          "info",
          "目前無作用中 SSH 終端，已複製指令",
          snippet.name
        );
        return { action: "copied" };
      } catch {
        get().showNotice(
          "error",
          "尚未連線至 SSH 終端機",
          "請先開啟並點選目標 SSH 分頁再執行指令"
        );
        return { action: "none" };
      }
    }

    const res = terminalRegistry.sendSnippetCommand(
      targetPanelId,
      resolvedCommand,
      opts.execute
    );
    if (!res.sent) {
      if (res.reason === "empty") {
        get().showNotice(
          "error",
          "展開後指令為空",
          "請確認變數值或指令內容後再試"
        );
      } else {
        get().showNotice(
          "error",
          "終端機目前未連線",
          "請確認 SSH 連線狀態後再試"
        );
      }
      return { action: "none" };
    }

    // Best-effort usage count update.
    void api.snippets
      .markUsed(snippet.id)
      .then((updated) => {
        set((state) => ({
          snippets: state.snippets.map((s) =>
            s.id === snippet.id ? updated : s
          ),
        }));
      })
      .catch(() => {});

    const verb = opts.execute ? "已執行" : "已填入";
    const targetSuffix =
      res.targetCount > 1 ? `（廣播至 ${res.targetCount} 個終端）` : "";
    get().showNotice("success", `${verb}：${snippet.name}${targetSuffix}`);
    return { action: "sent", targetCount: res.targetCount };
  },
}));
