export type BroadcastMode = "off" | "group" | "all";
export type BroadcastGroupId = "A" | "B" | "C" | "D";

export interface BroadcastGroupMeta {
  id: BroadcastGroupId;
  label: string;
  shortLabel: string;
  color: string;
  bg: string;
  border: string;
}

export const BROADCAST_GROUPS: BroadcastGroupMeta[] = [
  {
    id: "A",
    label: "群組 A",
    shortLabel: "A",
    color: "#f5a623",
    bg: "rgba(245, 166, 35, 0.16)",
    border: "rgba(245, 166, 35, 0.55)",
  },
  {
    id: "B",
    label: "群組 B",
    shortLabel: "B",
    color: "#a78bfa",
    bg: "rgba(167, 139, 250, 0.16)",
    border: "rgba(167, 139, 250, 0.55)",
  },
  {
    id: "C",
    label: "群組 C",
    shortLabel: "C",
    color: "#2dd4bf",
    bg: "rgba(45, 212, 191, 0.16)",
    border: "rgba(45, 212, 191, 0.55)",
  },
  {
    id: "D",
    label: "群組 D",
    shortLabel: "D",
    color: "#f472b6",
    bg: "rgba(244, 114, 182, 0.16)",
    border: "rgba(244, 114, 182, 0.55)",
  },
];

export function getBroadcastGroupMeta(
  groupId: BroadcastGroupId | null | undefined
): BroadcastGroupMeta | null {
  if (!groupId) return null;
  return BROADCAST_GROUPS.find((g) => g.id === groupId) ?? null;
}

export interface BroadcastCandidatePanel {
  panelId: string;
  active: boolean;
  poppedOut: boolean;
  visible: boolean;
}

export interface ResolveBroadcastTargetsOptions {
  sourcePanelId: string;
  mode: BroadcastMode;
  visibleOnly: boolean;
  panelGroups: Record<string, BroadcastGroupId>;
  panels: BroadcastCandidatePanel[];
}

export function resolveBroadcastTargets({
  sourcePanelId,
  mode,
  visibleOnly,
  panelGroups,
  panels,
}: ResolveBroadcastTargetsOptions): string[] {
  const source = panels.find((p) => p.panelId === sourcePanelId);
  const sourceEligible = Boolean(source && source.active && !source.poppedOut);

  if (mode === "off") {
    return sourceEligible ? [sourcePanelId] : [];
  }

  if (mode === "all") {
    const targets = panels
      .filter((p) => p.active && !p.poppedOut && (!visibleOnly || p.visible))
      .map((p) => p.panelId);
    if (sourceEligible && !targets.includes(sourcePanelId)) {
      targets.unshift(sourcePanelId);
    }
    return targets;
  }

  const srcGroup = panelGroups[sourcePanelId];
  if (!srcGroup) {
    return sourceEligible ? [sourcePanelId] : [];
  }

  const targets = panels
    .filter(
      (p) =>
        panelGroups[p.panelId] === srcGroup &&
        p.active &&
        !p.poppedOut &&
        (!visibleOnly || p.visible)
    )
    .map((p) => p.panelId);
  if (sourceEligible && !targets.includes(sourcePanelId)) {
    targets.unshift(sourcePanelId);
  }
  return targets;
}

export interface PanelBroadcastHighlightOptions {
  panelId: string;
  activePanelId: string | null;
  mode: BroadcastMode;
  visibleOnly: boolean;
  panelGroups: Record<string, BroadcastGroupId>;
  panels: BroadcastCandidatePanel[];
}

export interface PanelBroadcastHighlight {
  isReceiving: boolean;
  isSource: boolean;
  groupId: BroadcastGroupId | null;
  activeGroupId: BroadcastGroupId | null;
  targetCount: number;
}

export function getPanelBroadcastHighlight({
  panelId,
  activePanelId,
  mode,
  visibleOnly,
  panelGroups,
  panels,
}: PanelBroadcastHighlightOptions): PanelBroadcastHighlight {
  const groupId = panelGroups[panelId] ?? null;
  const activeGroupId = activePanelId ? (panelGroups[activePanelId] ?? null) : null;

  if (mode === "off" || !activePanelId) {
    return {
      isReceiving: false,
      isSource: false,
      groupId,
      activeGroupId,
      targetCount: 0,
    };
  }

  const activePanel = panels.find((p) => p.panelId === activePanelId);
  if (!activePanel || !activePanel.active || activePanel.poppedOut) {
    return {
      isReceiving: false,
      isSource: false,
      groupId,
      activeGroupId,
      targetCount: 0,
    };
  }

  const broadcastArmed =
    mode === "all" || (mode === "group" && activeGroupId !== null);
  if (!broadcastArmed) {
    return {
      isReceiving: false,
      isSource: false,
      groupId,
      activeGroupId,
      targetCount: 0,
    };
  }

  const targets = resolveBroadcastTargets({
    sourcePanelId: activePanelId,
    mode,
    visibleOnly,
    panelGroups,
    panels,
  });
  const isReceiving = targets.includes(panelId);

  return {
    isReceiving,
    isSource: panelId === activePanelId && isReceiving,
    groupId,
    activeGroupId,
    targetCount: targets.length,
  };
}
