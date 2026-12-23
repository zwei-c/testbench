export type AuthType = "password" | "private_key" | "key_file";

export type HostProtocol = "ssh" | "rdp" | "vnc";
export type RDPAudioMode = "local" | "remote" | "none";
export type RDPServerType = "windows" | "xrdp";
export type RDPColorDepth = 16 | 24 | 32;
export type RDPKeyboardHookMode = "local" | "remote" | "fullscreen";
export type VNCScaleMode = "fit" | "actual" | "remote";

export interface VNCOptions {
  ssh_port?: number;
  tunnel_via_ssh?: boolean;
  vnc_credential_id?: string;
  vnc_username?: string;
  ignore_tls_verify?: boolean;
  scale_mode?: VNCScaleMode;
  view_only?: boolean;
  shared_session?: boolean;
}

export type VNCAuthMode = "vnc_password" | "username_password";

export type VNCSessionState =
  | "connecting"
  | "active"
  | "auth_required"
  | "disconnected"
  | "error";

export interface CreateVNCSessionRequest {
  host_id: string;
  panel_id?: string;
  vnc_password?: string;
  vnc_username?: string;
}

export interface VNCSessionInfo {
  session_id: string;
  host_id: string;
  host_name: string;
  target_addr: string;
  rfb_version: string;
  security_type: string;
  tunneled: boolean;
  tunnel_via_ssh: boolean;
  jump_count: number;
  sftp_available: boolean;
  started_at: string;
}

export interface RDPOptions {
  server_type?: RDPServerType;
  color_depth?: RDPColorDepth;
  domain?: string;
  redirect_clipboard?: boolean;
  redirect_drives?: boolean;
  admin_session?: boolean;
  ignore_cert_warning?: boolean;
  audio_mode?: RDPAudioMode;
  keyboard_hook_mode?: RDPKeyboardHookMode;
  ssh_port?: number;
  ssh_username?: string;
  ssh_credential_id?: string;
}

export type EmbedRDPState =
  | "connecting"
  | "connected"
  | "active"
  | "disconnected"
  | "error";

export type EmbedRDPWindowMode = "embedded" | "native-popout" | "web-popout";

export interface EmbedRDPBounds {
  x: number;
  y: number;
  width: number;
  height: number;
  viewport_width: number;
  viewport_height: number;
  visible: boolean;
  seq?: number;
  surface_id?: string;
}

export interface EmbedRDPOpenRequest {
  panel_id: string;
  host_id: string;
  prompt_credentials?: boolean;
  bounds: EmbedRDPBounds;
}

export interface EmbedRDPSessionInfo {
  panel_id: string;
  host_id: string;
  host_name: string;
  target_addr: string;
  local_addr: string;
  state: EmbedRDPState;
  window_mode?: EmbedRDPWindowMode;
  sftp_available?: boolean;
  error?: string;
  disconnect_code?: number;
  tunneled: boolean;
  jump_count: number;
  started_at: string;
}

export interface EmbedRDPStatusEvent {
  panel_id: string;
  host_id: string;
  state: EmbedRDPState;
  window_mode?: EmbedRDPWindowMode;
  error?: string;
  disconnect_code?: number;
}

export interface Folder {
  id: string;
  name: string;
  parent_id: string | null;
  sort_order: number;
  jump_host_ids: string[];
  created_at: string;
  updated_at: string;
}

export interface FolderInput {
  name: string;
  parent_id: string | null;
  sort_order?: number;
  jump_host_ids?: string[];
}

export interface Credential {
  id: string;
  name: string;
  auth_type: AuthType;
  key_file_path: string | null;
  has_secret: boolean;
  has_passphrase: boolean;
  has_totp: boolean;
  created_at: string;
  updated_at: string;
}

export interface CredentialInput {
  name: string;
  auth_type: AuthType;
  secret?: string;
  key_file_path?: string | null;
  passphrase?: string;
  clear_passphrase?: boolean;
  totp_secret?: string;
  clear_totp?: boolean;
}

export interface SSHHost {
  id: string;
  folder_id: string | null;
  name: string;
  protocol?: HostProtocol;
  address: string;
  port: number;
  username: string;
  credential_id: string;
  keepalive_sec: number;
  timeout_sec: number;
  tags: string[];
  notes: string;
  disable_sftp?: boolean;
  ignore_folder_jumps?: boolean;
  rdp_options?: RDPOptions;
  vnc_options?: VNCOptions;
  sort_order: number;
  jump_host_ids: string[];
  created_at: string;
  updated_at: string;
}

export interface SSHHostInput {
  folder_id: string | null;
  name: string;
  protocol?: HostProtocol;
  address: string;
  port: number;
  username: string;
  credential_id: string;
  keepalive_sec: number;
  timeout_sec: number;
  tags: string[];
  notes: string;
  disable_sftp?: boolean;
  ignore_folder_jumps?: boolean;
  rdp_options?: RDPOptions;
  vnc_options?: VNCOptions;
  sort_order?: number;
  jump_host_ids: string[];
}

export interface HostTestResult {
  reachable: boolean;
  dial_ms: number;
  server_banner: string;
  error: string;
}

export type SessionState =
  | "connecting"
  | "active"
  | "detached"
  | "disconnected"
  | "error";

export interface CreateSessionResponse {
  session_id: string;
  host_id: string;
  status: SessionState;
  remote_banner: string;
}

export interface SFTPEntry {
  name: string;
  path: string;
  size: number;
  mode: string;
  mode_octal: string;
  mod_time: string;
  is_dir: boolean;
  is_symlink: boolean;
  link_target: string;
  link_is_dir: boolean;
}

export interface SFTPListResponse {
  supported?: boolean;
  unsupported_reason?: string;
  path: string;
  home_dir: string;
  entries: SFTPEntry[];
}

export interface LocalUploadEntry {
  path: string;
  name: string;
  relative_dir: string;
  size: number;
}

export interface SFTPUploadItem {
  name: string;
  path: string;
  size: number;
}


export type UploadTaskStatus =
  | "queued"
  | "uploading"
  | "conflict"
  | "done"
  | "skipped"
  | "canceled"
  | "error";

export interface UploadTask {
  id: string;
  hostId: string;
  dir: string;
  relativeDir?: string;
  fileName: string;
  totalBytes: number;
  loadedBytes: number;
  percent: number;
  status: UploadTaskStatus;
  error?: string;
}

export type DownloadTaskStatus =
  | "downloading"
  | "done"
  | "canceled"
  | "error";

export interface DownloadTask {
  id: string;
  host_id: string;
  remote_path: string;
  file_name: string;
  is_dir: boolean;
  total_bytes: number;
  transferred_bytes: number;
  speed_bps: number;
  status: DownloadTaskStatus;
  error?: string;
  created_at: string;
  completed_at?: string;
}

export interface DownloadEvent {
  type: "added" | "progress" | "updated" | "removed";
  task: DownloadTask;
}

export interface PickSavePathResult {
  canceled: boolean;
  save_token?: string;
  file_name?: string;
}

export interface PickSaveDirResult {
  canceled: boolean;
  save_dir_token?: string;
  dir_name?: string;
}

export interface BatchDownloadItem {
  path: string;
  name?: string;
  is_dir: boolean;
}

export type TransferMode = "auto" | "direct" | "relay" | "stream";
export type TransferConflict = "overwrite" | "skip" | "sync";
export type TransferRouteKind =
  | "same-host"
  | "direct"
  | "jump-pull"
  | "jump-relay"
  | "stream";
export type TransferEngine = "rsync" | "tar" | "sftp-stream";
export type RemoteTransferStatus =
  | "queued"
  | "probing"
  | "running"
  | "done"
  | "canceled"
  | "error";

export interface TransferItem {
  path: string;
  name?: string;
  is_dir: boolean;
  size?: number;
}

export interface RemoteTransferRequest {
  source_host_id: string;
  dest_host_id: string;
  items: TransferItem[];
  dest_dir: string;
  mode?: TransferMode;
  relay_host_id?: string;
  conflict?: TransferConflict;
  compress?: boolean;
}

export interface TransferRouteStep {
  kind: TransferRouteKind;
  label: string;
  description: string;
  pivot_host_id?: string;
  pivot_host_name?: string;
  uses_local_bandwidth: boolean;
}

export interface TransferPlan {
  source_host_id: string;
  source_host_name: string;
  dest_host_id: string;
  dest_host_name: string;
  mode: TransferMode;
  relay_host_id?: string;
  relay_host_name?: string;
  common_jump_id?: string;
  common_jump_name?: string;
  source_chain: string[];
  dest_chain: string[];
  recommended: TransferRouteStep;
  candidates: TransferRouteStep[];
}

export interface RemoteTransferTask {
  id: string;
  source_host_id: string;
  source_host_name: string;
  dest_host_id: string;
  dest_host_name: string;
  relay_host_id?: string;
  relay_host_name?: string;
  dest_dir: string;
  items: TransferItem[];
  item_count: number;
  label: string;
  mode: TransferMode;
  conflict: TransferConflict;
  compress: boolean;
  route_kind: TransferRouteKind;
  route_label: string;
  engine?: TransferEngine;
  status: RemoteTransferStatus;
  stage?: string;
  total_bytes: number;
  transferred_bytes: number;
  percent: number;
  speed_bps: number;
  files_total: number;
  files_done: number;
  current_file?: string;
  fallback_reason?: string;
  error?: string;
  created_at: string;
  completed_at?: string;
}

export interface RemoteTransferEvent {
  type: "added" | "progress" | "updated" | "removed";
  task: RemoteTransferTask;
}

export type EditSessionStatus =
  | "watching"
  | "pending"
  | "syncing"
  | "synced"
  | "conflict"
  | "error";

export interface EditSessionInfo {
  id: string;
  host_id: string;
  host_name: string;
  remote_path: string;
  file_name: string;
  local_path: string;
  status: EditSessionStatus;
  auto_sync: boolean;
  local_size: number;
  remote_size: number;
  sync_count: number;
  last_synced_at?: string;
  last_error?: string;
  started_at: string;
  editor_closed?: boolean;
  close_tracking?: "process" | "manual";
}

export interface EditEvent {
  type: "opened" | "pending" | "syncing" | "synced" | "conflict" | "error" | "updated" | "closed";
  session: EditSessionInfo;
}

export interface AuthChallenge {
  id: string;
  host_id: string;
  host_name: string;
  host_address: string;
  user: string;
  instruction: string;
  questions: string[];
  echos: boolean[];
  created_at: string;
  expires_at: string;
}

export type BackupMode = "merge" | "replace";
export type BackupConflict = "skip" | "overwrite";

export interface BackupEnvelope {
  format: string;
  version: number;
  exported_at: string;
  include_secrets: boolean;
  kdf?: {
    algorithm: string;
    salt_b64: string;
    time: number;
    memory_kib: number;
    threads: number;
  };
  ciphertext_b64?: string;
  data?: {
    folders: unknown[];
    credentials: unknown[];
    hosts: unknown[];
  };
}

export interface BackupExportRequest {
  include_secrets: boolean;
  passphrase?: string;
}

export interface BackupImportRequest {
  backup: unknown;
  passphrase?: string;
  mode: BackupMode;
  conflict: BackupConflict;
}

export interface BackupImportSummary {
  folders_imported: number;
  folders_skipped: number;
  credentials_imported: number;
  credentials_skipped: number;
  hosts_imported: number;
  hosts_skipped: number;
  snippets_imported?: number;
  snippets_skipped?: number;
  missing_secret_credentials: string[];
}

export type PopoutKind = "ssh" | "xrdp";

export type PopoutOrigin = "main" | "popout";

export interface PopoutOpenRequest {
  kind: PopoutKind | "rdp-native";
  window_id?: string;
  panel_id: string;
  host_id: string;
  host_name: string;
  host_address: string;
  session_id?: string;
  title?: string;
  origin?: PopoutOrigin;
  x?: number;
  y?: number;
}

export interface PopoutDropAtCursorResult {
  action: "none" | "opened" | "attached" | "native-popout";
  info?: PopoutInfo;
}

export interface PopoutInfo {
  panel_id: string;
  window_id: string;
  kind: PopoutKind;
  host_id: string;
  host_name: string;
  host_address: string;
  session_id?: string;
  title: string;
  origin?: PopoutOrigin;
  started_at: string;
}

export interface PopoutEvent {
  type: "opened" | "closed" | "updated" | "focused" | "close_requested";
  panel_id: string;
  window_id?: string;
  kind: PopoutKind;
  host_id: string;
  host_name?: string;
  host_address?: string;
  session_id?: string;
  title?: string;
  origin?: PopoutOrigin;
  started_at?: string;
  dispose?: boolean;
}

export type UpdaterState =
  | "idle"
  | "checking"
  | "up_to_date"
  | "available"
  | "downloading"
  | "ready"
  | "applying"
  | "error";

export interface UpdaterReleaseInfo {
  version: string;
  tag_name: string;
  name: string;
  notes: string;
  html_url: string;
  published_at: string;
  asset_name: string;
  asset_size: number;
  download_url: string;
  checksum_url: string;
  expected_sha256: string;
}

export interface UpdaterStatus {
  current_version: string;
  state: UpdaterState;
  can_self_update: boolean;
  cant_self_update_reason?: string;
  latest?: UpdaterReleaseInfo;
  downloaded_bytes: number;
  total_bytes: number;
  percent: number;
  staged_path?: string;
  error?: string;
  last_checked_at?: string;
}

export interface UpdaterEvent {
  type: string;
  status: UpdaterStatus;
}

export interface CommandSnippet {
  id: string;
  name: string;
  category: string;
  command: string;
  description: string;
  tags: string[];
  send_enter: boolean;
  pinned: boolean;
  sort_order: number;
  use_count: number;
  last_used_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface CommandSnippetInput {
  name: string;
  category: string;
  command: string;
  description: string;
  tags: string[];
  send_enter: boolean;
  pinned: boolean;
  sort_order?: number;
}
