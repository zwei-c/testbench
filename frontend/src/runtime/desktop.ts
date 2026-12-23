import { Window } from "@wailsio/runtime";

import * as RuntimeService from "../../bindings/testbench/internal/desktop/runtimeservice";
import * as DesktopService from "../../bindings/testbench/internal/desktop/desktopservice";
import { toApiError } from "../api/client";

export interface RuntimeConfig {
  dataDir: string;
  isPortable: boolean;
  version: string;
}

export interface SaveResult {
  canceled: boolean;
  path: string;
  bytes: number;
}

export interface OpenTextResult {
  canceled: boolean;
  path: string;
  content: string;
}

const DEFAULT_CONFIG: RuntimeConfig = {
  dataDir: "",
  isPortable: false,
  version: "",
};

let cachedConfig: RuntimeConfig = { ...DEFAULT_CONFIG };
let popoutWindow = false;

export function isPopoutWindow(): boolean {
  return popoutWindow;
}

/**
 * Loads runtime metadata through the Wails v3 RuntimeService. Every Wails
 * window (main and popout) has the same generated bindings, so no runtime
 * injection or loopback credentials are needed.
 */
export async function initRuntimeConfig(): Promise<RuntimeConfig> {
  popoutWindow =
    typeof window !== "undefined" &&
    new URLSearchParams(window.location.search).get("popout") === "1";
  try {
    const cfg = await RuntimeService.GetRuntimeConfig();
    cachedConfig = {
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

async function desktopCall<T>(promise: Promise<T>): Promise<T> {
  try {
    return await promise;
  } catch (err) {
    throw toApiError(err);
  }
}

export async function saveBackupFile(
  defaultName: string,
  content: string
): Promise<SaveResult> {
  return desktopCall(DesktopService.SaveBackupFile(defaultName, content));
}

export async function openBackupFile(): Promise<OpenTextResult> {
  return desktopCall(DesktopService.OpenBackupFile());
}

export async function openDataDir(): Promise<void> {
  await desktopCall(DesktopService.OpenDataDir());
}

export async function readClipboardText(): Promise<string> {
  return desktopCall(DesktopService.ReadClipboardText());
}

export async function pickExternalEditor(): Promise<string> {
  return desktopCall(DesktopService.PickExternalEditor());
}

export async function windowMinimise(): Promise<void> {
  await Window.Minimise();
}

export async function windowToggleMaximise(): Promise<boolean> {
  await Window.ToggleMaximise();
  return Window.IsMaximised();
}

export async function windowIsMaximised(): Promise<boolean> {
  return Window.IsMaximised();
}

export async function windowClose(): Promise<void> {
  await Window.Close();
}

export async function openExternalURL(rawUrl: string): Promise<void> {
  await desktopCall(DesktopService.OpenExternalURL(rawUrl));
}
