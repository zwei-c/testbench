export interface RuntimeConfig {
  isDesktop: boolean;
  apiBaseUrl: string;
  token: string;
  dataDir: string;
  isPortable: boolean;
  version: string;
}

export interface SaveResult {
  canceled: boolean;
  path: string;
  bytes: number;
}

interface OpenTextResult {
  canceled: boolean;
  path: string;
  content: string;
}

interface DesktopAppBindings {
  GetRuntimeConfig(): Promise<RuntimeConfig>;
  SaveSFTPFile(
    hostId: string,
    remotePath: string,
    defaultName: string
  ): Promise<SaveResult>;
  SaveSFTPDirectoryZip(
    hostId: string,
    remotePath: string,
    defaultZipName: string
  ): Promise<SaveResult>;
  OpenDataDir(): Promise<void>;
  ReadClipboardText(): Promise<string>;
  SaveBackupFile(defaultName: string, content: string): Promise<SaveResult>;
  OpenBackupFile(): Promise<OpenTextResult>;
  PickExternalEditor(): Promise<string>;
  WindowMinimise(): Promise<void>;
  WindowToggleMaximise(): Promise<boolean>;
  WindowIsMaximised(): Promise<boolean>;
  WindowClose(): Promise<void>;
  OpenExternalURL(rawUrl: string): Promise<void>;
}

export interface PopoutRuntimeConfig extends RuntimeConfig {
  isPopout?: boolean;
}

declare global {
  interface Window {
    __TESTBENCH_POPOUT_RUNTIME__?: PopoutRuntimeConfig;
    go?: {
      main?: {
        DesktopApp?: DesktopAppBindings;
      };
    };
  }
}

const DEFAULT_CONFIG: RuntimeConfig = {
  isDesktop: false,
  apiBaseUrl: "",
  token: "",
  dataDir: "",
  isPortable: false,
  version: "",
};

let cachedConfig: RuntimeConfig = { ...DEFAULT_CONFIG };
let popoutWindow = false;

function getBindings(): DesktopAppBindings | undefined {
  return window.go?.main?.DesktopApp;
}

export function hasDesktopBindings(): boolean {
  return Boolean(getBindings());
}

export function isPopoutWindow(): boolean {
  return popoutWindow;
}

/**
 * Loads runtime config from injected popout runtime or Wails Go bindings when
 * running inside the desktop shell. Falls back cleanly to web defaults in
 * regular browser environments.
 */
export async function initRuntimeConfig(): Promise<RuntimeConfig> {
  const popoutRt = window.__TESTBENCH_POPOUT_RUNTIME__;
  if (popoutRt) {
    popoutWindow = Boolean(popoutRt.isPopout);
    cachedConfig = {
      isDesktop: Boolean(popoutRt.isDesktop),
      apiBaseUrl: (popoutRt.apiBaseUrl || "").replace(/\/+$/, ""),
      token: popoutRt.token || "",
      dataDir: popoutRt.dataDir || "",
      isPortable: Boolean(popoutRt.isPortable),
      version: popoutRt.version || "",
    };
    return cachedConfig;
  }

  popoutWindow = false;
  const bindings = getBindings();
  if (!bindings?.GetRuntimeConfig) {
    cachedConfig = { ...DEFAULT_CONFIG };
    return cachedConfig;
  }

  try {
    const cfg = await bindings.GetRuntimeConfig();
    cachedConfig = {
      isDesktop: Boolean(cfg?.isDesktop),
      apiBaseUrl: (cfg?.apiBaseUrl || "").replace(/\/+$/, ""),
      token: cfg?.token || "",
      dataDir: cfg?.dataDir || "",
      isPortable: Boolean(cfg?.isPortable),
      version: cfg?.version || "",
    };
  } catch {
    cachedConfig = { ...DEFAULT_CONFIG };
  }
  return cachedConfig;
}

export function getRuntimeConfig(): RuntimeConfig {
  return cachedConfig;
}

export function isDesktop(): boolean {
  return cachedConfig.isDesktop;
}

export function apiUrl(path: string): string {
  if (cachedConfig.isDesktop && cachedConfig.apiBaseUrl && path.startsWith("/")) {
    return `${cachedConfig.apiBaseUrl}${path}`;
  }
  return path;
}

export function authHeaders(): Record<string, string> {
  if (cachedConfig.isDesktop && cachedConfig.token) {
    return { "X-Testbench-Token": cachedConfig.token };
  }
  return {};
}

export function downloadUrlWithToken(path: string): string {
  const resolved = apiUrl(path);
  if (!cachedConfig.isDesktop || !cachedConfig.token) {
    return resolved;
  }
  const sep = resolved.includes("?") ? "&" : "?";
  return `${resolved}${sep}token=${encodeURIComponent(cachedConfig.token)}`;
}

export function wsUrl(path: string): string {
  if (cachedConfig.isDesktop && cachedConfig.apiBaseUrl) {
    const wsBase = cachedConfig.apiBaseUrl
      .replace(/^https:\/\//i, "wss://")
      .replace(/^http:\/\//i, "ws://");
    const sep = path.includes("?") ? "&" : "?";
    const tokenPart = cachedConfig.token
      ? `${sep}token=${encodeURIComponent(cachedConfig.token)}`
      : "";
    return `${wsBase}${path}${tokenPart}`;
  }
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}${path}`;
}

export function sseUrl(path: string): string {
  return downloadUrlWithToken(path);
}

export async function saveBackupFile(
  defaultName: string,
  content: string
): Promise<SaveResult> {
  const bindings = getBindings();
  if (!bindings?.SaveBackupFile) {
    throw new Error("desktop save dialog is unavailable");
  }
  return bindings.SaveBackupFile(defaultName, content);
}

export async function openBackupFile(): Promise<OpenTextResult> {
  const bindings = getBindings();
  if (!bindings?.OpenBackupFile) {
    throw new Error("desktop open dialog is unavailable");
  }
  return bindings.OpenBackupFile();
}

export async function saveSFTPFile(
  hostId: string,
  remotePath: string,
  defaultName: string
): Promise<SaveResult> {
  const bindings = getBindings();
  if (!bindings?.SaveSFTPFile) {
    throw new Error("desktop save dialog is unavailable");
  }
  return bindings.SaveSFTPFile(hostId, remotePath, defaultName);
}

export async function saveSFTPDirectoryZip(
  hostId: string,
  remotePath: string,
  defaultZipName: string
): Promise<SaveResult> {
  const bindings = getBindings();
  if (!bindings?.SaveSFTPDirectoryZip) {
    throw new Error("desktop save dialog is unavailable");
  }
  return bindings.SaveSFTPDirectoryZip(hostId, remotePath, defaultZipName);
}

export async function openDataDir(): Promise<void> {
  const bindings = getBindings();
  if (!bindings?.OpenDataDir) {
    throw new Error("desktop open data directory is unavailable");
  }
  await bindings.OpenDataDir();
}

export async function readClipboardText(): Promise<string> {
  const bindings = getBindings();
  if (!bindings?.ReadClipboardText) {
    throw new Error("desktop clipboard reader is unavailable");
  }
  return bindings.ReadClipboardText();
}

export async function pickExternalEditor(): Promise<string> {
  const bindings = getBindings();
  if (!bindings?.PickExternalEditor) {
    throw new Error("desktop editor picker is unavailable");
  }
  return bindings.PickExternalEditor();
}

export async function windowMinimise(): Promise<void> {
  await getBindings()?.WindowMinimise?.();
}

export async function windowToggleMaximise(): Promise<boolean> {
  const fn = getBindings()?.WindowToggleMaximise;
  if (!fn) return false;
  return fn();
}

export async function windowIsMaximised(): Promise<boolean> {
  const fn = getBindings()?.WindowIsMaximised;
  if (!fn) return false;
  return fn();
}

export async function windowClose(): Promise<void> {
  await getBindings()?.WindowClose?.();
}

export async function openExternalURL(rawUrl: string): Promise<void> {
  const bindings = getBindings();
  if (bindings?.OpenExternalURL) {
    await bindings.OpenExternalURL(rawUrl);
    return;
  }
  window.open(rawUrl, "_blank", "noopener,noreferrer");
}
