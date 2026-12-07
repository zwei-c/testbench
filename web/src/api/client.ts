import type {
  AuthChallenge,
  BackupEnvelope,
  BackupExportRequest,
  BackupImportRequest,
  BackupImportSummary,
  CreateSessionResponse,
  CreateVNCSessionRequest,
  Credential,
  CredentialInput,
  EditSessionInfo,
  EmbedRDPBounds,
  EmbedRDPOpenRequest,
  EmbedRDPSessionInfo,
  EmbedRDPWindowMode,
  Folder,
  FolderInput,
  HostTestResult,
  PopoutDropAtCursorResult,
  PopoutInfo,
  PopoutOpenRequest,
  SFTPEntry,
  SFTPListResponse,
  SFTPUploadResponse,
  SSHHost,
  SSHHostInput,
  UpdaterStatus,
  VNCSessionInfo,
} from "./types";
import { apiUrl, authHeaders, downloadUrlWithToken, sseUrl, wsUrl } from "../runtime/desktop";

export class ApiError extends Error {
  status: number;
  code?: string;
  authMode?: string;

  constructor(status: number, message: string, code?: string, authMode?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.authMode = authMode;
  }
}

export class UploadAbortedError extends Error {
  constructor() {
    super("upload canceled");
    this.name = "UploadAbortedError";
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(apiUrl(path), {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...authHeaders(),
      ...init?.headers,
    },
  });

  if (res.status === 204) {
    return undefined as T;
  }

  let body: unknown = null;
  const text = await res.text();
  if (text) {
    try {
      body = JSON.parse(text);
    } catch {
      body = { error: text };
    }
  }

  if (!res.ok) {
    const bodyObj =
      typeof body === "object" && body !== null
        ? (body as Record<string, unknown>)
        : null;
    const errMsg =
      bodyObj && "error" in bodyObj
        ? String(bodyObj.error)
        : `HTTP ${res.status}`;
    const errCode =
      bodyObj && typeof bodyObj.code === "string" ? bodyObj.code : undefined;
    const errAuthMode =
      bodyObj && typeof bodyObj.auth_mode === "string"
        ? bodyObj.auth_mode
        : undefined;
    throw new ApiError(res.status, errMsg, errCode, errAuthMode);
  }

  return body as T;
}

export const api = {
  // Folders
  listFolders: async (): Promise<Folder[]> => {
    const data = await request<{ folders: Folder[] }>("/api/folders");
    return data.folders;
  },
  createFolder: (input: FolderInput): Promise<Folder> =>
    request<Folder>("/api/folders", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  updateFolder: (id: string, input: FolderInput): Promise<Folder> =>
    request<Folder>(`/api/folders/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(input),
    }),
  deleteFolder: (id: string): Promise<void> =>
    request<void>(`/api/folders/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  // Credentials
  listCredentials: async (): Promise<Credential[]> => {
    const data = await request<{ credentials: Credential[] }>("/api/credentials");
    return data.credentials;
  },
  createCredential: (input: CredentialInput): Promise<Credential> =>
    request<Credential>("/api/credentials", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  updateCredential: (id: string, input: CredentialInput): Promise<Credential> =>
    request<Credential>(`/api/credentials/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(input),
    }),
  deleteCredential: (id: string): Promise<void> =>
    request<void>(`/api/credentials/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  // Hosts
  listHosts: async (): Promise<SSHHost[]> => {
    const data = await request<{ hosts: SSHHost[] }>("/api/hosts");
    return data.hosts;
  },
  createHost: (input: SSHHostInput): Promise<SSHHost> =>
    request<SSHHost>("/api/hosts", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  updateHost: (id: string, input: SSHHostInput): Promise<SSHHost> =>
    request<SSHHost>(`/api/hosts/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(input),
    }),
  deleteHost: (id: string): Promise<void> =>
    request<void>(`/api/hosts/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),
  testHost: (id: string): Promise<HostTestResult> =>
    request<HostTestResult>(`/api/hosts/${encodeURIComponent(id)}/test`, {
      method: "POST",
    }),

  // Sessions
  createSession: (
    host_id: string,
    cols: number,
    rows: number
  ): Promise<CreateSessionResponse> =>
    request<CreateSessionResponse>("/api/sessions", {
      method: "POST",
      body: JSON.stringify({ host_id, cols, rows }),
    }),
  deleteSession: (sessionId: string): Promise<void> =>
    request<void>(`/api/sessions/${encodeURIComponent(sessionId)}`, {
      method: "DELETE",
    }),

  // Embedded VNC (noVNC Canvas + Go RFB Proxy)
  vnc: {
    createSession: (input: CreateVNCSessionRequest): Promise<VNCSessionInfo> =>
      request<VNCSessionInfo>("/api/vnc/sessions", {
        method: "POST",
        body: JSON.stringify(input),
      }),
    deleteSession: (sessionId: string): Promise<void> =>
      request<void>(`/api/vnc/sessions/${encodeURIComponent(sessionId)}`, {
        method: "DELETE",
      }),
    wsUrl: (sessionId: string): string =>
      wsUrl(`/ws/vnc/${encodeURIComponent(sessionId)}`),
  },

  // Embedded RDP (mstscax.dll inside Dockview)
  embedRdp: {
    open: (input: EmbedRDPOpenRequest): Promise<EmbedRDPSessionInfo> =>
      request<EmbedRDPSessionInfo>("/api/rdp/embed/open", {
        method: "POST",
        body: JSON.stringify(input),
      }),
    updateBounds: (panelId: string, bounds: EmbedRDPBounds): Promise<void> =>
      request<void>(
        `/api/rdp/embed/${encodeURIComponent(panelId)}/bounds`,
        {
          method: "PUT",
          body: JSON.stringify(bounds),
        }
      ),
    setWindowMode: (
      panelId: string,
      windowMode: EmbedRDPWindowMode,
      seq?: number
    ): Promise<EmbedRDPSessionInfo> =>
      request<EmbedRDPSessionInfo>(
        `/api/rdp/embed/${encodeURIComponent(panelId)}/window-mode`,
        {
          method: "PUT",
          body: JSON.stringify({ window_mode: windowMode, seq }),
        }
      ),
    focus: (panelId: string): Promise<void> =>
      request<void>(`/api/rdp/embed/${encodeURIComponent(panelId)}/focus`, {
        method: "POST",
      }),
    setOccluded: (occluded: boolean): Promise<void> =>
      request<void>("/api/rdp/embed/occlude", {
        method: "POST",
        body: JSON.stringify({ occluded }),
      }),
    setPanelOccluded: (panelId: string, occluded: boolean): Promise<void> =>
      request<void>(`/api/rdp/embed/${encodeURIComponent(panelId)}/occlude`, {
        method: "POST",
        body: JSON.stringify({ occluded }),
      }),
    close: (panelId: string): Promise<void> =>
      request<void>(`/api/rdp/embed/${encodeURIComponent(panelId)}`, {
        method: "DELETE",
      }),
    list: async (): Promise<EmbedRDPSessionInfo[]> => {
      const data = await request<{ sessions: EmbedRDPSessionInfo[] }>(
        "/api/rdp/embed/sessions"
      );
      return data.sessions;
    },
  },

  // SFTP
  sftp: {
    list: (hostId: string, remotePath?: string): Promise<SFTPListResponse> => {
      const qs = remotePath ? `?path=${encodeURIComponent(remotePath)}` : "";
      return request<SFTPListResponse>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/list${qs}`
      );
    },
    downloadUrl: (hostId: string, remotePath: string): string =>
      downloadUrlWithToken(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/download?path=${encodeURIComponent(remotePath)}`
      ),
    downloadZipUrl: (hostId: string, remotePath: string): string =>
      downloadUrlWithToken(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/download-zip?path=${encodeURIComponent(remotePath)}`
      ),
    uploadFile: (
      hostId: string,
      dir: string,
      file: File,
      overwrite: boolean,
      onProgress?: (loaded: number, total: number) => void
    ): { promise: Promise<SFTPUploadResponse>; abort: () => void } => {
      const xhr = new XMLHttpRequest();
      const url = apiUrl(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/upload?dir=${encodeURIComponent(dir)}&overwrite=${overwrite ? "true" : "false"}`
      );

      const promise = new Promise<SFTPUploadResponse>((resolve, reject) => {
        xhr.open("POST", url, true);
        for (const [k, v] of Object.entries(authHeaders())) {
          xhr.setRequestHeader(k, v);
        }

        xhr.upload.onprogress = (ev) => {
          if (onProgress && ev.lengthComputable) {
            onProgress(ev.loaded, ev.total);
          }
        };

        xhr.onload = () => {
          const text = xhr.responseText || "";
          let body: unknown = null;
          if (text) {
            try {
              body = JSON.parse(text);
            } catch {
              body = { error: text };
            }
          }
          if (xhr.status >= 200 && xhr.status < 300) {
            resolve(body as SFTPUploadResponse);
            return;
          }
          const errMsg =
            typeof body === "object" && body !== null && "error" in body
              ? String((body as { error: unknown }).error)
              : `HTTP ${xhr.status}`;
          reject(new ApiError(xhr.status, errMsg));
        };

        xhr.onerror = () => {
          reject(new ApiError(0, "網路傳輸錯誤"));
        };

        xhr.onabort = () => {
          reject(new UploadAbortedError());
        };

        const form = new FormData();
        form.append("files", file, file.name);
        xhr.send(form);
      });

      return {
        promise,
        abort: () => xhr.abort(),
      };
    },
    mkdir: (
      hostId: string,
      remotePath: string,
      recursive = true
    ): Promise<{ path: string }> =>
      request<{ path: string }>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/mkdir`,
        {
          method: "POST",
          body: JSON.stringify({ path: remotePath, recursive }),
        }
      ),
    touch: (hostId: string, remotePath: string): Promise<SFTPEntry> =>
      request<SFTPEntry>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/touch`,
        {
          method: "POST",
          body: JSON.stringify({ path: remotePath }),
        }
      ),
    rename: (
      hostId: string,
      oldPath: string,
      newPath: string
    ): Promise<{ old_path: string; new_path: string }> =>
      request<{ old_path: string; new_path: string }>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/rename`,
        {
          method: "POST",
          body: JSON.stringify({ old_path: oldPath, new_path: newPath }),
        }
      ),
    remove: (
      hostId: string,
      remotePath: string,
      recursive = false
    ): Promise<void> =>
      request<void>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/entry?path=${encodeURIComponent(remotePath)}&recursive=${recursive ? "true" : "false"}`,
        {
          method: "DELETE",
        }
      ),
    chmod: (
      hostId: string,
      remotePath: string,
      mode: string
    ): Promise<{ path: string; mode: string }> =>
      request<{ path: string; mode: string }>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/chmod`,
        {
          method: "POST",
          body: JSON.stringify({ path: remotePath, mode }),
        }
      ),
    disconnect: (hostId: string): Promise<void> =>
      request<void>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/disconnect`,
        {
          method: "POST",
        }
      ),
  },

  // External Editor (Windows Desktop)
  edit: {
    open: (
      hostId: string,
      remotePath: string,
      editorCmd = ""
    ): Promise<EditSessionInfo> =>
      request<EditSessionInfo>(
        `/api/hosts/${encodeURIComponent(hostId)}/sftp/edit`,
        {
          method: "POST",
          body: JSON.stringify({ path: remotePath, editor_cmd: editorCmd }),
        }
      ),
    list: async (): Promise<EditSessionInfo[]> => {
      const data = await request<{ sessions: EditSessionInfo[] }>("/api/edit/sessions");
      return data.sessions ?? [];
    },
    sync: (id: string, force = false): Promise<EditSessionInfo> =>
      request<EditSessionInfo>(
        `/api/edit/sessions/${encodeURIComponent(id)}/sync`,
        {
          method: "POST",
          body: JSON.stringify({ force }),
        }
      ),
    setAutoSync: (id: string, autoSync: boolean): Promise<EditSessionInfo> =>
      request<EditSessionInfo>(
        `/api/edit/sessions/${encodeURIComponent(id)}/auto-sync`,
        {
          method: "PUT",
          body: JSON.stringify({ auto_sync: autoSync }),
        }
      ),
    reload: (id: string): Promise<EditSessionInfo> =>
      request<EditSessionInfo>(
        `/api/edit/sessions/${encodeURIComponent(id)}/reload`,
        {
          method: "POST",
        }
      ),
    close: (id: string): Promise<void> =>
      request<void>(`/api/edit/sessions/${encodeURIComponent(id)}`, {
        method: "DELETE",
      }),
    eventsUrl: (): string => sseUrl("/api/edit/events"),
  },

  // Auth Challenges (2FA / keyboard-interactive)
  authChallenges: {
    list: async (): Promise<AuthChallenge[]> => {
      const data = await request<{ challenges: AuthChallenge[] }>(
        "/api/auth-challenges"
      );
      return data.challenges;
    },
    respond: (
      id: string,
      answers: string[],
      cancel = false
    ): Promise<void> =>
      request<void>(`/api/auth-challenges/${encodeURIComponent(id)}`, {
        method: "POST",
        body: JSON.stringify({ answers, cancel }),
      }),
  },

  // Backup Export / Import
  backup: {
    export: (input: BackupExportRequest): Promise<BackupEnvelope> =>
      request<BackupEnvelope>("/api/backup/export", {
        method: "POST",
        body: JSON.stringify(input),
      }),
    import: (input: BackupImportRequest): Promise<BackupImportSummary> =>
      request<BackupImportSummary>("/api/backup/import", {
        method: "POST",
        body: JSON.stringify(input),
      }),
  },

  // Native Popout Windows
  popout: {
    open: (req: PopoutOpenRequest): Promise<PopoutInfo> =>
      request<PopoutInfo>("/api/popout/open", {
        method: "POST",
        body: JSON.stringify(req),
      }),
    dropAtCursor: (req: PopoutOpenRequest): Promise<PopoutDropAtCursorResult> =>
      request<PopoutDropAtCursorResult>("/api/popout/drop-at-cursor", {
        method: "POST",
        body: JSON.stringify(req),
      }),
    focus: (panelId: string): Promise<void> =>
      request<void>(`/api/popout/${encodeURIComponent(panelId)}/focus`, {
        method: "POST",
      }),
    updateSession: (panelId: string, sessionId: string): Promise<PopoutInfo> =>
      request<PopoutInfo>(`/api/popout/${encodeURIComponent(panelId)}/session`, {
        method: "PUT",
        body: JSON.stringify({ session_id: sessionId }),
      }),
    close: (panelId: string, dispose = false): Promise<void> => {
      const qs = dispose ? "?dispose=1" : "";
      return request<void>(`/api/popout/${encodeURIComponent(panelId)}${qs}`, {
        method: "DELETE",
      });
    },
    closeWindow: (windowId: string, dispose = false): Promise<void> => {
      const qs = dispose ? "?dispose=1" : "";
      return request<void>(
        `/api/popout/windows/${encodeURIComponent(windowId)}${qs}`,
        {
          method: "DELETE",
        }
      );
    },
    eventsUrl: (): string => sseUrl("/api/popout/events"),
  },

  // Persisted Application Settings
  settings: {
    get: async (): Promise<Record<string, unknown>> => {
      const data = await request<{ settings: Record<string, unknown> }>(
        "/api/settings"
      );
      return data.settings ?? {};
    },
    put: async (
      settings: Record<string, unknown>
    ): Promise<Record<string, unknown>> => {
      const data = await request<{ settings: Record<string, unknown> }>(
        "/api/settings",
        {
          method: "PUT",
          body: JSON.stringify({ settings }),
        }
      );
      return data.settings ?? {};
    },
  },

  // GitHub Releases Auto-Updater
  updater: {
    status: (): Promise<UpdaterStatus> =>
      request<UpdaterStatus>("/api/updater/status"),
    check: (): Promise<UpdaterStatus> =>
      request<UpdaterStatus>("/api/updater/check", {
        method: "POST",
      }),
    download: (): Promise<UpdaterStatus> =>
      request<UpdaterStatus>("/api/updater/download", {
        method: "POST",
      }),
    apply: (): Promise<UpdaterStatus> =>
      request<UpdaterStatus>("/api/updater/apply", {
        method: "POST",
      }),
    eventsUrl: (): string => sseUrl("/api/updater/events"),
  },
};
