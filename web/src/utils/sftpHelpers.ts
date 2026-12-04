import type { SFTPEntry, SFTPListResponse, SSHHost } from "../api/types";

export interface SftpHostView {
  currentPath: string;
  homeDir: string;
  entries: SFTPEntry[];
  loading: boolean;
  error: string | null;
  unsupported: boolean;
  unsupportedReason: string | null;
}

export type SftpViewsByHost = Record<string, SftpHostView>;

export const EMPTY_SFTP_ENTRIES: SFTPEntry[] = [];

export function createEmptyHostView(currentPath = "", homeDir = ""): SftpHostView {
  return {
    currentPath,
    homeDir,
    entries: EMPTY_SFTP_ENTRIES,
    loading: false,
    error: null,
    unsupported: false,
    unsupportedReason: null,
  };
}

/**
 * Returns whether the given host supports SFTP file browsing.
 */
export function hostSupportsSftp(host: SSHHost | null | undefined): boolean {
  if (!host || host.disable_sftp) return false;
  const proto = host.protocol ?? "ssh";
  if (proto === "ssh") return true;
  if (proto === "vnc") {
    return Boolean(host.username?.trim()) && Boolean(host.credential_id?.trim());
  }
  if (proto === "rdp") {
    if (host.rdp_options?.server_type !== "xrdp") return false;
    const hasSshCred = Boolean(host.rdp_options.ssh_credential_id?.trim());
    const hasRdpAuthFallback =
      Boolean(host.username?.trim()) && Boolean(host.credential_id?.trim());
    return hasSshCred || hasRdpAuthFallback;
  }
  return false;
}

/**
 * Returns a Traditional Chinese explanation when a host does not support SFTP,
 * or null if SFTP is supported (or the host config is not loaded yet).
 */
export function getSftpUnsupportedReason(host: SSHHost | null | undefined): string | null {
  if (!host || hostSupportsSftp(host)) return null;
  const proto = host.protocol ?? "ssh";
  if (proto === "rdp" && host.rdp_options?.server_type !== "xrdp") {
    return "Windows RDP 主機不支援 SFTP 檔案瀏覽";
  }
  if (host.disable_sftp) {
    return "此主機已設定停用 SFTP（可在主機設定重新啟用）";
  }
  if (proto === "vnc") {
    return "此 VNC 主機未設定 SSH 連線資訊，無法開啟 SFTP";
  }
  if (proto === "rdp") {
    return "尚未設定 SSH / SFTP 認證（請於主機設定選擇 SSH 憑證，或綁定 RDP 帳號與密碼憑證）";
  }
  return "此主機不支援 SFTP 檔案瀏覽";
}

export function nextHostRequestSeq(seqMap: Map<string, number>, hostId: string): number {
  const next = (seqMap.get(hostId) ?? 0) + 1;
  seqMap.set(hostId, next);
  return next;
}

export function isLatestHostRequestSeq(
  seqMap: ReadonlyMap<string, number>,
  hostId: string,
  seq: number
): boolean {
  return seqMap.get(hostId) === seq;
}

export function setHostViewLoading(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  remotePath?: string
): SftpViewsByHost {
  const prev = viewsByHost[hostId] ?? createEmptyHostView(remotePath ?? "");
  return {
    ...viewsByHost,
    [hostId]: {
      ...prev,
      loading: true,
      error: null,
      unsupported: false,
      unsupportedReason: null,
    },
  };
}

export function applyHostUnsupported(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  reason: string | null
): SftpViewsByHost {
  return {
    ...viewsByHost,
    [hostId]: {
      ...createEmptyHostView(),
      unsupported: true,
      unsupportedReason: reason,
    },
  };
}

export function applyHostListSuccess(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  res: Pick<SFTPListResponse, "supported" | "unsupported_reason" | "path" | "home_dir" | "entries">
): SftpViewsByHost {
  if (res.supported === false) {
    return applyHostUnsupported(
      viewsByHost,
      hostId,
      res.unsupported_reason ?? "此主機未啟用 SFTP 子系統，僅支援終端機連線"
    );
  }
  return {
    ...viewsByHost,
    [hostId]: {
      currentPath: res.path,
      homeDir: res.home_dir,
      entries: res.entries,
      loading: false,
      error: null,
      unsupported: false,
      unsupportedReason: null,
    },
  };
}

export function applyHostListError(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  message: string
): SftpViewsByHost {
  const prev = viewsByHost[hostId] ?? createEmptyHostView();
  return {
    ...viewsByHost,
    [hostId]: {
      ...prev,
      loading: false,
      unsupported: false,
      unsupportedReason: null,
      error: message,
    },
  };
}

export function shouldRefreshDirOnEditSync(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  remotePath: string
): { shouldRefresh: boolean; targetDir: string } {
  const targetDir = parentPosixPath(remotePath);
  const view = viewsByHost[hostId];
  return {
    shouldRefresh: Boolean(view && view.currentPath === targetDir),
    targetDir,
  };
}

export function shouldRefreshDirOnUploadFinish(
  viewsByHost: SftpViewsByHost,
  hostId: string,
  dir: string
): boolean {
  return viewsByHost[hostId]?.currentPath === dir;
}

/**
 * Picks the surface that should display an upload conflict prompt.
 * Prefers the originating surface; falls back to "sidebar" if mounted; returns null if none.
 */
export function resolveConflictTargetSurface(
  requestedSurfaceId: string,
  mountedSurfaces: ReadonlySet<string>
): string | null {
  if (mountedSurfaces.has(requestedSurfaceId)) {
    return requestedSurfaceId;
  }
  if (mountedSurfaces.has("sidebar")) {
    return "sidebar";
  }
  return null;
}

/**
 * Unregisters a surface and transfers/resolves any conflict prompt owned by it
 * so the upload queue never deadlocks when a popout or sidebar unmounts.
 */
export function releaseSurfaceFromConflict<T extends { surfaceId: string }>(
  mountedSurfaces: ReadonlySet<string>,
  surfaceId: string,
  conflictPrompt: T | null
): {
  nextMountedSurfaces: Set<string>;
  nextConflictPrompt: T | null;
  fallbackResolvePrompt: T | null;
} {
  const nextMountedSurfaces = new Set(mountedSurfaces);
  nextMountedSurfaces.delete(surfaceId);

  if (!conflictPrompt || conflictPrompt.surfaceId !== surfaceId) {
    return {
      nextMountedSurfaces,
      nextConflictPrompt: conflictPrompt,
      fallbackResolvePrompt: null,
    };
  }

  if (nextMountedSurfaces.has("sidebar")) {
    return {
      nextMountedSurfaces,
      nextConflictPrompt: { ...conflictPrompt, surfaceId: "sidebar" },
      fallbackResolvePrompt: null,
    };
  }

  return {
    nextMountedSurfaces,
    nextConflictPrompt: null,
    fallbackResolvePrompt: conflictPrompt,
  };
}

/**
 * Validates a single remote file or directory name (for mkdir / touch / rename).
 * Returns a human-readable error message, or null if valid.
 */
export function validateRemoteEntryName(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return "請輸入名稱";
  }
  if (trimmed === "." || trimmed === "..") {
    return "名稱不可為「.」或「..」";
  }
  if (trimmed.includes("\0")) {
    return "名稱不可包含 NUL 字元";
  }
  if (trimmed.includes("/") || trimmed.includes("\\")) {
    return "名稱不可包含「/」或「\\」路徑分隔字元";
  }
  return null;
}

export function parentPosixPath(p: string): string {
  if (!p || p === "/") return "/";
  const trimmed = p.replace(/\/+$/, "");
  const idx = trimmed.lastIndexOf("/");
  if (idx <= 0) return "/";
  return trimmed.slice(0, idx);
}

export function joinPosixPath(base: string, name: string): string {
  if (name.startsWith("/")) return name;
  if (!base || base === "/") return `/${name}`;
  return `${base.replace(/\/+$/, "")}/${name}`;
}

export function posixSingleQuote(p: string): string {
  return `'${p.replace(/'/g, "'\\''")}'`;
}

export function clampMenuPosition(
  x: number,
  y: number,
  viewportW: number,
  viewportH: number,
  menuW = 216,
  menuH = 300
): { left: number; top: number } {
  return {
    left: Math.max(8, Math.min(x, viewportW - menuW)),
    top: Math.max(8, Math.min(y, viewportH - menuH)),
  };
}
