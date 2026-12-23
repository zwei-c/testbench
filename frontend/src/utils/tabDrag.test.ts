import assert from "node:assert/strict";
import test from "node:test";
import {
  TESTBENCH_TAB_DRAG_MIME,
  mapDropPositionToDirection,
  parseTabDragPayload,
  serializeTabDragPayload,
  type TabDragPayload,
} from "./tabDrag.ts";

test("serializeTabDragPayload and parseTabDragPayload round-trip valid SSH and xRDP payloads", () => {
  assert.equal(TESTBENCH_TAB_DRAG_MIME, "application/x-testbench-tab");

  const sshPayload: TabDragPayload = {
    kind: "ssh",
    panelId: "term-1",
    hostId: "h-1",
    hostName: "web-01",
    hostAddress: "10.0.0.10",
    sessionId: "ses-1",
    sourceWindow: "main",
  };
  assert.deepEqual(
    parseTabDragPayload(serializeTabDragPayload(sshPayload)),
    sshPayload
  );

  const xrdpPayload: TabDragPayload = {
    kind: "xrdp",
    panelId: "rdp-1",
    hostId: "h-2",
    hostName: "desktop-01",
    hostAddress: "10.0.0.20",
    sourceWindow: "main",
  };
  assert.deepEqual(
    parseTabDragPayload(serializeTabDragPayload(xrdpPayload)),
    xrdpPayload
  );

  const rdpNativePayload: TabDragPayload = {
    kind: "rdp-native",
    panelId: "rdp-2",
    hostId: "h-3",
    hostName: "win-01",
    hostAddress: "10.0.0.30",
    sourceWindow: "main",
  };
  assert.deepEqual(
    parseTabDragPayload(serializeTabDragPayload(rdpNativePayload)),
    rdpNativePayload
  );

  const popoutPayload: TabDragPayload = {
    ...sshPayload,
    sourceWindow: "popout-win-1",
  };
  assert.deepEqual(
    parseTabDragPayload(serializeTabDragPayload(popoutPayload)),
    popoutPayload
  );
});

test("parseTabDragPayload rejects malformed or incomplete payloads", () => {
  assert.equal(parseTabDragPayload(""), null);
  assert.equal(parseTabDragPayload("{not-json"), null);
  assert.equal(
    parseTabDragPayload(
      JSON.stringify({
        kind: "ssh",
        panelId: "term-1",
        hostId: "h-1",
        hostName: "web",
        hostAddress: "10.0.0.1",
        sourceWindow: "main",
      })
    ),
    null
  );
  assert.equal(
    parseTabDragPayload(
      JSON.stringify({
        kind: "vnc",
        panelId: "vnc-1",
        hostId: "h-1",
        hostName: "vnc",
        hostAddress: "10.0.0.1",
        sourceWindow: "main",
      })
    ),
    null
  );
  assert.equal(
    parseTabDragPayload(
      JSON.stringify({
        kind: "xrdp",
        panelId: "rdp-1",
        hostId: "h-1",
        hostName: "rdp",
        hostAddress: "10.0.0.1",
        sourceWindow: "",
      })
    ),
    null
  );
});

test("mapDropPositionToDirection maps Dockview drop zones accurately", () => {
  assert.equal(mapDropPositionToDirection("left"), "left");
  assert.equal(mapDropPositionToDirection("right"), "right");
  assert.equal(mapDropPositionToDirection("top"), "above");
  assert.equal(mapDropPositionToDirection("bottom"), "below");
  assert.equal(mapDropPositionToDirection("center"), "within");
  assert.equal(mapDropPositionToDirection("unknown"), "within");
});
