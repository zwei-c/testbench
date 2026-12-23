/**
 * Reserved pseudo host ID for in-app local terminal tabs. Local terminals are
 * not stored in the inventory, so SFTP and other host-bound actions must ignore
 * this value.
 */
export const LOCAL_TERMINAL_HOST_ID = "__local_terminal__";
export const LOCAL_TERMINAL_NAME = "本機終端";

export function isLocalTerminalHostId(
  hostId: string | null | undefined
): boolean {
  return hostId === LOCAL_TERMINAL_HOST_ID;
}

/** Popout window title for an SSH or local terminal tab. */
export function terminalPopoutTitle(hostName: string, hostId: string): string {
  if (isLocalTerminalHostId(hostId)) {
    return `${hostName} — Testbench`;
  }
  return `${hostName} — SSH — Testbench`;
}
