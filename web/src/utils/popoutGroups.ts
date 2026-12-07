import type { PopoutInfo } from "../api/types.ts";

export interface PopoutWindowGroup {
  windowId: string;
  tabs: PopoutInfo[];
  label: string;
  tabCount: number;
}

export function formatPopoutWindowLabel(
  tabs: Array<{ host_name?: string; host_address?: string; host_id?: string }>
): string {
  if (tabs.length === 0) return "SSH 視窗";
  const first = tabs[0];
  const base = first.host_name || first.host_address || first.host_id || "SSH";
  return tabs.length > 1 ? `${base} (+${tabs.length - 1})` : base;
}

function effectiveWindowId(info: PopoutInfo): string {
  return info.window_id || info.panel_id;
}

export function groupSshPopoutWindows(
  popouts: Record<string, PopoutInfo>
): PopoutWindowGroup[] {
  const byWindow = new Map<string, PopoutInfo[]>();
  for (const info of Object.values(popouts)) {
    if (!info || info.kind !== "ssh") continue;
    const wid = effectiveWindowId(info);
    if (!wid) continue;
    const list = byWindow.get(wid);
    if (list) {
      list.push(info);
    } else {
      byWindow.set(wid, [info]);
    }
  }

  const groups: PopoutWindowGroup[] = [];
  for (const [windowId, tabs] of byWindow.entries()) {
    tabs.sort((a, b) => a.started_at.localeCompare(b.started_at));
    groups.push({
      windowId,
      tabs,
      label: formatPopoutWindowLabel(tabs),
      tabCount: tabs.length,
    });
  }

  groups.sort((a, b) => {
    const aStart = a.tabs[0]?.started_at ?? "";
    const bStart = b.tabs[0]?.started_at ?? "";
    return aStart.localeCompare(bStart);
  });
  return groups;
}

export function getPopoutWindowSiblings(
  popouts: Record<string, PopoutInfo>,
  panelId: string
): PopoutInfo[] {
  const target = popouts[panelId];
  if (!target) return [];
  const targetWindowId = effectiveWindowId(target);
  const siblings = Object.values(popouts).filter(
    (item) => item && item.kind === target.kind && effectiveWindowId(item) === targetWindowId
  );
  siblings.sort((a, b) => a.started_at.localeCompare(b.started_at));
  return siblings;
}
