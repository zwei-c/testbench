export interface ReconnectEntry {
  isDisconnected: boolean;
  isInputBlocked?: boolean;
  isTerminal?: boolean;
  reconnect: () => void;
}

const entries = new Map<string, ReconnectEntry>();

export function registerReconnectTarget(
  panelId: string,
  entry: ReconnectEntry
): void {
  entries.set(panelId, entry);
}

export function unregisterReconnectTarget(panelId: string): void {
  entries.delete(panelId);
}

export function getReconnectTarget(panelId: string): ReconnectEntry | undefined {
  return entries.get(panelId);
}
