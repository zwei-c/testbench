import type {
  AuthChallenge,
  BackupEnvelope,
  BackupExportRequest,
  BackupImportRequest,
  BackupImportSummary,
  BatchDownloadItem,
  CommandSnippet,
  CommandSnippetInput,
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
  LocalUploadEntry,
  PopoutDropAtCursorResult,
  PopoutInfo,
  DownloadTask,
  PickSaveDirResult,
  PickSavePathResult,
  PopoutOpenRequest,
  RemoteTransferRequest,
  RemoteTransferTask,
  SFTPEntry,
  SFTPListResponse,
  SSHHost,
  SSHHostInput,
  TransferPlan,
  UpdaterStatus,
  VNCSessionInfo,
} from "./types";

import * as AuthChallengesSvc from "../../bindings/testbench/internal/desktop/authchallengeservice";
import * as BackupSvc from "../../bindings/testbench/internal/desktop/backupservice";
import * as CredentialsSvc from "../../bindings/testbench/internal/desktop/credentialsservice";
import * as DesktopSvc from "../../bindings/testbench/internal/desktop/desktopservice";
import * as EditSvc from "../../bindings/testbench/internal/desktop/editservice";
import * as FoldersSvc from "../../bindings/testbench/internal/desktop/foldersservice";
import * as HostsSvc from "../../bindings/testbench/internal/desktop/hostsservice";
import * as PopoutSvc from "../../bindings/testbench/internal/desktop/popoutservice";
import * as RdpSvc from "../../bindings/testbench/internal/desktop/rdpservice";
import * as SessionsSvc from "../../bindings/testbench/internal/desktop/sessionsservice";
import * as SettingsSvc from "../../bindings/testbench/internal/desktop/settingsservice";
import * as SftpSvc from "../../bindings/testbench/internal/desktop/sftpservice";
import * as SnippetsSvc from "../../bindings/testbench/internal/desktop/snippetsservice";
import * as UpdaterSvc from "../../bindings/testbench/internal/desktop/updaterservice";
import * as VncSvc from "../../bindings/testbench/internal/desktop/vncservice";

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

export function toApiError(err: unknown): ApiError {
  if (err instanceof ApiError) return err;
  const e = err as { message?: string; cause?: unknown };
  const cause = e?.cause;
  if (cause && typeof cause === "object") {
    const c = cause as {
      status?: number;
      code?: string;
      authMode?: string;
      message?: string;
    };
    return new ApiError(
      typeof c.status === "number" ? c.status : 500,
      c.message || e?.message || "Wails service call failed",
      c.code,
      c.authMode
    );
  }
  return new ApiError(
    500,
    e?.message || (typeof err === "string" ? err : "Wails service call failed")
  );
}

async function call<T>(promise: Promise<unknown>): Promise<T> {
  try {
    return (await promise) as T;
  } catch (err) {
    throw toApiError(err);
  }
}


export const api = {
  // Folders
  listFolders: (): Promise<Folder[]> =>
    call<Folder[]>(FoldersSvc.ListFolders()).then((list) => list ?? []),
  createFolder: (input: FolderInput): Promise<Folder> =>
    call<Folder>(FoldersSvc.CreateFolder(input as never)),
  updateFolder: (id: string, input: FolderInput): Promise<Folder> =>
    call<Folder>(FoldersSvc.UpdateFolder(id, input as never)),
  deleteFolder: (id: string): Promise<void> =>
    call<void>(FoldersSvc.DeleteFolder(id)),

  // Credentials
  listCredentials: (): Promise<Credential[]> =>
    call<Credential[]>(CredentialsSvc.ListCredentials()).then(
      (list) => list ?? []
    ),
  createCredential: (input: CredentialInput): Promise<Credential> =>
    call<Credential>(
      CredentialsSvc.CreateCredential({
        name: input.name,
        auth_type: input.auth_type,
        secret: input.secret ?? "",
        key_file_path: input.key_file_path ?? null,
        passphrase: input.passphrase ?? "",
        clear_passphrase: Boolean(input.clear_passphrase),
        totp_secret: input.totp_secret ?? "",
        clear_totp: Boolean(input.clear_totp),
      } as never)
    ),
  updateCredential: (id: string, input: CredentialInput): Promise<Credential> =>
    call<Credential>(
      CredentialsSvc.UpdateCredential(id, {
        name: input.name,
        auth_type: input.auth_type,
        secret: input.secret ?? "",
        key_file_path: input.key_file_path ?? null,
        passphrase: input.passphrase ?? "",
        clear_passphrase: Boolean(input.clear_passphrase),
        totp_secret: input.totp_secret ?? "",
        clear_totp: Boolean(input.clear_totp),
      } as never)
    ),
  deleteCredential: (id: string): Promise<void> =>
    call<void>(CredentialsSvc.DeleteCredential(id)),

  // Hosts
  listHosts: (): Promise<SSHHost[]> =>
    call<SSHHost[]>(HostsSvc.ListHosts()).then((list) => list ?? []),
  createHost: (input: SSHHostInput): Promise<SSHHost> =>
    call<SSHHost>(HostsSvc.CreateHost(input as never)),
  updateHost: (id: string, input: SSHHostInput): Promise<SSHHost> =>
    call<SSHHost>(HostsSvc.UpdateHost(id, input as never)),
  deleteHost: (id: string): Promise<void> =>
    call<void>(HostsSvc.DeleteHost(id)),
  testHost: (id: string): Promise<HostTestResult> =>
    call<HostTestResult>(HostsSvc.TestHost(id)),

  // Sessions
  createSession: (
    host_id: string,
    cols: number,
    rows: number
  ): Promise<CreateSessionResponse> =>
    call<CreateSessionResponse>(
      SessionsSvc.CreateSession(host_id, cols, rows)
    ) as Promise<CreateSessionResponse>,
  createLocalSession: (
    cols: number,
    rows: number
  ): Promise<CreateSessionResponse> =>
    call<CreateSessionResponse>(
      SessionsSvc.CreateLocalSession(cols, rows)
    ) as Promise<CreateSessionResponse>,
  deleteSession: (sessionId: string): Promise<void> =>
    call<void>(SessionsSvc.DeleteSession(sessionId)),

  // Embedded VNC (noVNC Canvas + Go RFB Proxy)
  vnc: {
    createSession: (input: CreateVNCSessionRequest): Promise<VNCSessionInfo> =>
      call<VNCSessionInfo>(
        VncSvc.CreateSession({
          host_id: input.host_id,
          panel_id: input.panel_id ?? "",
          vnc_password: input.vnc_password ?? "",
          vnc_username: input.vnc_username ?? "",
        } as never)
      ),
    deleteSession: (sessionId: string): Promise<void> =>
      call<void>(VncSvc.DeleteSession(sessionId)),
  },

  // Embedded RDP (mstscax.dll inside Dockview)
  embedRdp: {
    open: (input: EmbedRDPOpenRequest): Promise<EmbedRDPSessionInfo> =>
      call<EmbedRDPSessionInfo>(RdpSvc.Open(input as never)),
    updateBounds: (panelId: string, bounds: EmbedRDPBounds): Promise<void> =>
      call<void>(RdpSvc.UpdateBounds(panelId, bounds as never)),
    setWindowMode: (
      panelId: string,
      windowMode: EmbedRDPWindowMode,
      seq?: number
    ): Promise<EmbedRDPSessionInfo> =>
      call<EmbedRDPSessionInfo>(
        RdpSvc.SetWindowMode(panelId, windowMode as never, seq ?? 0)
      ),
    focus: (panelId: string): Promise<void> =>
      call<void>(RdpSvc.Focus(panelId)),
    setOccluded: (occluded: boolean): Promise<void> =>
      call<void>(RdpSvc.SetOccluded(occluded)),
    setPanelOccluded: (panelId: string, occluded: boolean): Promise<void> =>
      call<void>(RdpSvc.SetPanelOccluded(panelId, occluded)),
    close: (panelId: string): Promise<void> =>
      call<void>(RdpSvc.Close(panelId)),
    list: async (): Promise<EmbedRDPSessionInfo[]> => {
      const sessions = await call<EmbedRDPSessionInfo[]>(
        RdpSvc.ListSessions()
      );
      return sessions ?? [];
    },
  },

  // SFTP
  sftp: {
    list: (
      hostId: string,
      remotePath = ""
    ): Promise<SFTPListResponse> =>
      call<SFTPListResponse>(SftpSvc.List(hostId, remotePath)),
    pickSavePath: (
      defaultName: string,
      isDir: boolean
    ): Promise<PickSavePathResult> =>
      call<PickSavePathResult>(SftpSvc.PickSavePath(defaultName, isDir)),
    pickSaveDir: (title = "選擇下載目標資料夾"): Promise<PickSaveDirResult> =>
      call<PickSaveDirResult>(SftpSvc.PickSaveDir(title)),
    listDownloads: (): Promise<DownloadTask[]> =>
      call<DownloadTask[]>(SftpSvc.ListDownloads()).then((list) => list ?? []),
    startDownload: (
      hostId: string,
      remotePath: string,
      saveToken: string
    ): Promise<DownloadTask> =>
      call<DownloadTask>(SftpSvc.StartDownload(hostId, remotePath, saveToken)),
    startBatchDownload: async (
      hostId: string,
      saveDirToken: string,
      items: BatchDownloadItem[]
    ): Promise<DownloadTask[]> => {
      const tasks = await call<DownloadTask[]>(
        SftpSvc.StartBatchDownload(hostId, saveDirToken, items as never)
      );
      return tasks ?? [];
    },
    cancelDownload: (taskId: string): Promise<DownloadTask> =>
      call<DownloadTask>(SftpSvc.CancelDownload(taskId)),
    retryDownload: (taskId: string): Promise<DownloadTask> =>
      call<DownloadTask>(SftpSvc.RetryDownload(taskId)),
    clearDownloads: (): Promise<void> =>
      call<void>(SftpSvc.ClearDownloads()),
    planTransfer: (req: Partial<RemoteTransferRequest>): Promise<TransferPlan> =>
      call<TransferPlan>(SftpSvc.PlanTransfer(req as never)),
    listTransfers: (): Promise<RemoteTransferTask[]> =>
      call<RemoteTransferTask[]>(SftpSvc.ListTransfers()).then(
        (list) => list ?? []
      ),
    startTransfer: (req: RemoteTransferRequest): Promise<RemoteTransferTask> =>
      call<RemoteTransferTask>(SftpSvc.StartTransfer(req as never)),
    cancelTransfer: (taskId: string): Promise<RemoteTransferTask> =>
      call<RemoteTransferTask>(SftpSvc.CancelTransfer(taskId)),
    retryTransfer: (taskId: string): Promise<RemoteTransferTask> =>
      call<RemoteTransferTask>(SftpSvc.RetryTransfer(taskId)),
    clearTransfers: (): Promise<void> =>
      call<void>(SftpSvc.ClearTransfers()),
    uploadLocalFile: (
      taskId: string,
      hostId: string,
      dir: string,
      localPath: string,
      overwrite: boolean
    ): { promise: Promise<unknown>; abort: () => void } => {
      let cancelled = false;
      let cancellable: { cancel(cause?: unknown): unknown } | null = null;
      const promise = (async () => {
        const pending = SftpSvc.UploadLocalFile(
          taskId,
          hostId,
          dir,
          localPath,
          overwrite
        );
        cancellable = pending;
        try {
          return await pending;
        } catch (err) {
          if (cancelled) throw new UploadAbortedError();
          throw toApiError(err);
        }
      })();
      return {
        promise,
        abort: () => {
          cancelled = true;
          try {
            cancellable?.cancel();
          } catch {
            // Ignore cancellation errors.
          }
        },
      };
    },
    mkdir: (
      hostId: string,
      remotePath: string,
      recursive = true
    ): Promise<{ path: string }> =>
      call<{ path: string }>(
        SftpSvc.Mkdir(hostId, remotePath, recursive)
      ),
    touch: (hostId: string, remotePath: string): Promise<SFTPEntry> =>
      call<SFTPEntry>(SftpSvc.Touch(hostId, remotePath)),
    rename: (
      hostId: string,
      oldPath: string,
      newPath: string
    ): Promise<{ old_path: string; new_path: string }> =>
      call<{ old_path: string; new_path: string }>(
        SftpSvc.Rename(hostId, oldPath, newPath)
      ),
    remove: (
      hostId: string,
      remotePath: string,
      recursive = false
    ): Promise<void> =>
      call<void>(SftpSvc.Remove(hostId, remotePath, recursive)),
    chmod: (
      hostId: string,
      remotePath: string,
      mode: string
    ): Promise<{ path: string; mode: string }> =>
      call<{ path: string; mode: string }>(
        SftpSvc.Chmod(hostId, remotePath, mode)
      ),
    disconnect: (hostId: string): Promise<void> =>
      call<void>(SftpSvc.Disconnect(hostId)),
  },

  // External Editor (Windows Desktop)
  edit: {
    open: (
      hostId: string,
      remotePath: string,
      editorCmd = ""
    ): Promise<EditSessionInfo> =>
      call<EditSessionInfo>(EditSvc.Open(hostId, remotePath, editorCmd)),
    list: async (): Promise<EditSessionInfo[]> => {
      const sessions = await call<EditSessionInfo[]>(EditSvc.List());
      return sessions ?? [];
    },
    sync: (id: string, force = false): Promise<EditSessionInfo> =>
      call<EditSessionInfo>(EditSvc.Sync(id, force)),
    setAutoSync: (id: string, autoSync: boolean): Promise<EditSessionInfo> =>
      call<EditSessionInfo>(EditSvc.SetAutoSync(id, autoSync)),
    reload: (id: string): Promise<EditSessionInfo> =>
      call<EditSessionInfo>(EditSvc.Reload(id)),
    close: (id: string): Promise<void> => call<void>(EditSvc.Close(id)),
  },

  // Auth Challenges (2FA / keyboard-interactive)
  authChallenges: {
    list: async (): Promise<AuthChallenge[]> => {
      const list = await call<AuthChallenge[]>(AuthChallengesSvc.List());
      return list ?? [];
    },
    respond: (
      id: string,
      answers: string[],
      cancel = false
    ): Promise<void> =>
      call<void>(AuthChallengesSvc.Respond(id, answers, cancel)),
  },

  // Backup Export / Import
  backup: {
    export: (input: BackupExportRequest): Promise<BackupEnvelope> =>
      call<BackupEnvelope>(BackupSvc.Export(input as never)),
    import: (input: BackupImportRequest): Promise<BackupImportSummary> =>
      call<BackupImportSummary>(BackupSvc.Import(input as never)),
  },

  // Popout Windows
  popout: {
    open: (req: PopoutOpenRequest): Promise<PopoutInfo> =>
      call<PopoutInfo>(PopoutSvc.Open(req as never)),
    dropAtCursor: (
      req: PopoutOpenRequest
    ): Promise<PopoutDropAtCursorResult> =>
      call<PopoutDropAtCursorResult>(PopoutSvc.DropAtCursor(req as never)),
    focus: (panelId: string): Promise<void> =>
      call<void>(PopoutSvc.Focus(panelId)),
    updateSession: (panelId: string, sessionId: string): Promise<PopoutInfo> =>
      call<PopoutInfo>(PopoutSvc.UpdateSession(panelId, sessionId)),
    close: (panelId: string, dispose = false): Promise<void> =>
      call<void>(PopoutSvc.Close(panelId, dispose)),
    closeWindow: (windowId: string, dispose = false): Promise<void> =>
      call<void>(PopoutSvc.CloseWindow(windowId, dispose)),
  },

  desktop: {
    pickUploadFiles: async (): Promise<LocalUploadEntry[]> => {
      const entries = await call<LocalUploadEntry[]>(
        DesktopSvc.PickUploadFiles()
      );
      return entries ?? [];
    },
    pickUploadFolder: async (): Promise<LocalUploadEntry[]> => {
      const entries = await call<LocalUploadEntry[]>(
        DesktopSvc.PickUploadFolder()
      );
      return entries ?? [];
    },
    expandUploadPaths: async (paths: string[]): Promise<LocalUploadEntry[]> => {
      if (!paths.length) return [];
      const entries = await call<LocalUploadEntry[]>(
        DesktopSvc.ExpandLocalUploadPaths(paths)
      );
      return entries ?? [];
    },
  },

  settings: {
    get: async (): Promise<Record<string, unknown>> => {
      const settings = await call<Record<string, unknown>>(
        SettingsSvc.GetSettings()
      );
      return settings ?? {};
    },
    put: async (
      settings: Record<string, unknown>
    ): Promise<Record<string, unknown>> => {
      const updated = await call<Record<string, unknown>>(
        SettingsSvc.PutSettings(settings as never)
      );
      return updated ?? {};
    },
  },

  updater: {
    status: (): Promise<UpdaterStatus> =>
      call<UpdaterStatus>(UpdaterSvc.Status()),
    check: (): Promise<UpdaterStatus> =>
      call<UpdaterStatus>(UpdaterSvc.Check()),
    download: (): Promise<UpdaterStatus> =>
      call<UpdaterStatus>(UpdaterSvc.Download()),
    apply: (): Promise<UpdaterStatus> =>
      call<UpdaterStatus>(UpdaterSvc.Apply()),
  },

  snippets: {
    list: async (): Promise<CommandSnippet[]> => {
      const list = await call<CommandSnippet[]>(SnippetsSvc.ListSnippets());
      return list ?? [];
    },
    create: (input: CommandSnippetInput): Promise<CommandSnippet> =>
      call<CommandSnippet>(SnippetsSvc.CreateSnippet(input as never)),
    update: (
      id: string,
      input: CommandSnippetInput
    ): Promise<CommandSnippet> =>
      call<CommandSnippet>(SnippetsSvc.UpdateSnippet(id, input as never)),
    delete: (id: string): Promise<void> =>
      call<void>(SnippetsSvc.DeleteSnippet(id)),
    markUsed: (id: string): Promise<CommandSnippet> =>
      call<CommandSnippet>(SnippetsSvc.UseSnippet(id)),
  },
};

