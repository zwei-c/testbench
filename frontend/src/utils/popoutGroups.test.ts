import assert from "node:assert/strict";
import test from "node:test";
import type { PopoutInfo } from "../api/types.ts";
import {
  formatPopoutWindowLabel,
  getPopoutWindowSiblings,
  groupSshPopoutWindows,
} from "./popoutGroups.ts";

function makePopout(overrides: Partial<PopoutInfo> & { panel_id: string }): PopoutInfo {
  return {
    window_id: overrides.window_id ?? overrides.panel_id,
    kind: "ssh",
    host_id: "h1",
    host_name: "host-1",
    host_address: "10.0.0.1",
    session_id: "ses-1",
    title: "host-1 — SSH — Testbench",
    started_at: "2026-12-07T10:00:00Z",
    ...overrides,
  };
}

test("formatPopoutWindowLabel formats single and multi-tab labels with fallbacks", () => {
  assert.equal(formatPopoutWindowLabel([]), "SSH 視窗");
  assert.equal(
    formatPopoutWindowLabel([{ host_name: "web-01", host_address: "10.0.0.5" }]),
    "web-01"
  );
  assert.equal(
    formatPopoutWindowLabel([
      { host_name: "", host_address: "10.0.0.5" },
      { host_name: "db-01" },
      { host_name: "cache-01" },
    ]),
    "10.0.0.5 (+2)"
  );
});

test("groupSshPopoutWindows groups SSH tabs by window_id, excludes xRDP, and sorts by started_at", () => {
  const popouts: Record<string, PopoutInfo> = {
    p2: makePopout({
      panel_id: "p2",
      window_id: "win-1",
      host_name: "beta",
      started_at: "2026-12-07T10:02:00Z",
    }),
    p1: makePopout({
      panel_id: "p1",
      window_id: "win-1",
      host_name: "alpha",
      started_at: "2026-12-07T10:01:00Z",
    }),
    p3: makePopout({
      panel_id: "p3",
      window_id: "win-2",
      host_name: "gamma",
      started_at: "2026-12-07T10:00:30Z",
    }),
    rdp1: makePopout({
      panel_id: "rdp1",
      window_id: "rdp1",
      kind: "xrdp",
      host_name: "win-rdp",
      started_at: "2026-12-07T09:00:00Z",
    }),
  };

  const groups = groupSshPopoutWindows(popouts);
  assert.equal(groups.length, 2);
  assert.equal(groups[0].windowId, "win-2");
  assert.equal(groups[0].label, "gamma");
  assert.equal(groups[0].tabCount, 1);

  assert.equal(groups[1].windowId, "win-1");
  assert.equal(groups[1].label, "alpha (+1)");
  assert.equal(groups[1].tabCount, 2);
  assert.deepEqual(
    groups[1].tabs.map((t) => t.panel_id),
    ["p1", "p2"]
  );
});

test("getPopoutWindowSiblings returns all tabs sharing the same window in start order", () => {
  const popouts: Record<string, PopoutInfo> = {
    p1: makePopout({
      panel_id: "p1",
      window_id: "win-a",
      host_name: "alpha",
      started_at: "2026-12-07T10:05:00Z",
    }),
    p2: makePopout({
      panel_id: "p2",
      window_id: "win-a",
      host_name: "beta",
      started_at: "2026-12-07T10:01:00Z",
    }),
    p3: makePopout({
      panel_id: "p3",
      window_id: "win-b",
      host_name: "gamma",
      started_at: "2026-12-07T10:02:00Z",
    }),
  };

  assert.deepEqual(
    getPopoutWindowSiblings(popouts, "p1").map((t) => t.panel_id),
    ["p2", "p1"]
  );
  assert.deepEqual(getPopoutWindowSiblings(popouts, "missing"), []);
});
