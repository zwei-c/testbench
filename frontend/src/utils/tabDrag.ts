export const TESTBENCH_TAB_DRAG_MIME = "application/x-testbench-tab";

export type TabDragKind = "ssh" | "xrdp" | "rdp-native";

export interface TabDragPayload {
  kind: TabDragKind;
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId?: string;
  sourceWindow: string;
}

export type DockDropDirection = "within" | "left" | "right" | "above" | "below";

export function serializeTabDragPayload(payload: TabDragPayload): string {
  return JSON.stringify(payload);
}

export function parseTabDragPayload(raw: string): TabDragPayload | null {
  if (!raw || typeof raw !== "string") return null;
  try {
    const parsed = JSON.parse(raw) as Partial<TabDragPayload> | null;
    if (!parsed || typeof parsed !== "object") return null;
    if (
      parsed.kind !== "ssh" &&
      parsed.kind !== "xrdp" &&
      parsed.kind !== "rdp-native"
    ) {
      return null;
    }
    if (typeof parsed.sourceWindow !== "string" || !parsed.sourceWindow) {
      return null;
    }
    if (
      typeof parsed.panelId !== "string" ||
      !parsed.panelId ||
      typeof parsed.hostId !== "string" ||
      !parsed.hostId ||
      typeof parsed.hostName !== "string" ||
      typeof parsed.hostAddress !== "string"
    ) {
      return null;
    }
    if (parsed.kind === "ssh" && (typeof parsed.sessionId !== "string" || !parsed.sessionId)) {
      return null;
    }
    if (parsed.sessionId !== undefined && typeof parsed.sessionId !== "string") {
      return null;
    }
    return {
      kind: parsed.kind,
      panelId: parsed.panelId,
      hostId: parsed.hostId,
      hostName: parsed.hostName,
      hostAddress: parsed.hostAddress,
      ...(parsed.sessionId ? { sessionId: parsed.sessionId } : {}),
      sourceWindow: parsed.sourceWindow,
    };
  } catch {
    return null;
  }
}

export function mapDropPositionToDirection(position: string): DockDropDirection {
  switch (position) {
    case "left":
      return "left";
    case "right":
      return "right";
    case "top":
      return "above";
    case "bottom":
      return "below";
    default:
      return "within";
  }
}
