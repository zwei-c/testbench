import assert from "node:assert/strict";
import test from "node:test";
import {
  BROADCAST_GROUPS,
  getBroadcastGroupMeta,
  getPanelBroadcastHighlight,
  resolveBroadcastTargets,
  type BroadcastCandidatePanel,
  type BroadcastGroupId,
} from "./broadcast.ts";

const samplePanels: BroadcastCandidatePanel[] = [
  { panelId: "p1", active: true, poppedOut: false, visible: true },
  { panelId: "p2", active: true, poppedOut: false, visible: false },
  { panelId: "p3", active: true, poppedOut: false, visible: true },
  { panelId: "p4-pop", active: true, poppedOut: true, visible: false },
  { panelId: "p5-dead", active: false, poppedOut: false, visible: true },
];

test("BROADCAST_GROUPS and getBroadcastGroupMeta expose A-D presets", () => {
  assert.deepEqual(
    BROADCAST_GROUPS.map((g) => g.id),
    ["A", "B", "C", "D"]
  );
  assert.equal(getBroadcastGroupMeta("A")?.label, "群組 A");
  assert.equal(getBroadcastGroupMeta(null), null);
});

test("resolveBroadcastTargets sends only to source when mode is off", () => {
  const panelGroups: Record<string, BroadcastGroupId> = { p1: "A", p2: "A" };
  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p1",
      mode: "off",
      visibleOnly: false,
      panelGroups,
      panels: samplePanels,
    }),
    ["p1"]
  );
});

test("resolveBroadcastTargets in all mode excludes poppedOut and disconnected, and respects visibleOnly", () => {
  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p1",
      mode: "all",
      visibleOnly: false,
      panelGroups: {},
      panels: samplePanels,
    }),
    ["p1", "p2", "p3"]
  );

  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p1",
      mode: "all",
      visibleOnly: true,
      panelGroups: {},
      panels: samplePanels,
    }),
    ["p1", "p3"]
  );
});

test("resolveBroadcastTargets in group mode isolates groups and keeps ungrouped tabs local", () => {
  const panelGroups: Record<string, BroadcastGroupId> = {
    p1: "A",
    p2: "A",
    p3: "B",
    "p4-pop": "A",
  };

  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p1",
      mode: "group",
      visibleOnly: false,
      panelGroups,
      panels: samplePanels,
    }),
    ["p1", "p2"]
  );

  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p3",
      mode: "group",
      visibleOnly: false,
      panelGroups,
      panels: samplePanels,
    }),
    ["p3"]
  );

  assert.deepEqual(
    resolveBroadcastTargets({
      sourcePanelId: "p1",
      mode: "group",
      visibleOnly: false,
      panelGroups: { p2: "A" },
      panels: samplePanels,
    }),
    ["p1"]
  );
});

test("getPanelBroadcastHighlight identifies receiving panels and active target counts", () => {
  const panelGroups: Record<string, BroadcastGroupId> = {
    p1: "A",
    p2: "A",
    p3: "B",
  };

  const p2Highlight = getPanelBroadcastHighlight({
    panelId: "p2",
    activePanelId: "p1",
    mode: "group",
    visibleOnly: false,
    panelGroups,
    panels: samplePanels,
  });
  assert.deepEqual(p2Highlight, {
    isReceiving: true,
    isSource: false,
    groupId: "A",
    activeGroupId: "A",
    targetCount: 2,
  });

  const p3Highlight = getPanelBroadcastHighlight({
    panelId: "p3",
    activePanelId: "p1",
    mode: "group",
    visibleOnly: false,
    panelGroups,
    panels: samplePanels,
  });
  assert.equal(p3Highlight.isReceiving, false);
  assert.equal(p3Highlight.targetCount, 2);

  // When active tab is ungrouped in group mode, broadcast is armed=false (standby).
  const standby = getPanelBroadcastHighlight({
    panelId: "p2",
    activePanelId: "p3",
    mode: "group",
    visibleOnly: false,
    panelGroups: { p1: "A", p2: "A" },
    panels: samplePanels,
  });
  assert.equal(standby.isReceiving, false);
  assert.equal(standby.targetCount, 0);
});
