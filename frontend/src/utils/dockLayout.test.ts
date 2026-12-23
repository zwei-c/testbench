import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  applyGridLayout,
  mergeAllToSingleGroup,
  movePanelToNextGroup,
  resolveTargetGroupForNewPanel,
  type LayoutDockApiLike,
  type LayoutGroupLike,
  type LayoutPanelLike,
} from "./dockLayout.ts";

class MockDockApi implements LayoutDockApiLike {
  width = 1200;
  height = 900;
  groups: LayoutGroupLike[] = [];
  panels: LayoutPanelLike[] = [];
  activePanel?: LayoutPanelLike;
  activeGroup?: LayoutGroupLike;
  sizeCalls: Array<{ groupId: string; width?: number; height?: number }> = [];
  private seq = 0;

  constructor(panelCount = 0) {
    if (panelCount > 0) {
      const initialGroup = this.addGroup();
      for (let i = 0; i < panelCount; i++) {
        this.addPanelTo(`p${i + 1}`, initialGroup);
      }
      this.activePanel = this.panels[0];
      this.activeGroup = initialGroup;
    }
  }

  addGroup(): LayoutGroupLike {
    const id = `g${++this.seq}`;
    const panels: LayoutPanelLike[] = [];
    const group: LayoutGroupLike = {
      id,
      panels,
      api: {
        setSize: (sz) => {
          this.sizeCalls.push({ groupId: id, ...sz });
        },
      },
    };
    this.groups.push(group);
    return group;
  }

  addPanelTo(id: string, group: LayoutGroupLike): LayoutPanelLike {
    const movePanel = (target: LayoutGroupLike, keepEmptyGroups: boolean) => {
      const prev = panel.group;
      if (prev) {
        const idx = (prev.panels as LayoutPanelLike[]).indexOf(panel);
        if (idx >= 0) (prev.panels as LayoutPanelLike[]).splice(idx, 1);
      }
      (target.panels as LayoutPanelLike[]).push(panel);
      panel.group = target;
      if (!keepEmptyGroups && prev && prev.panels.length === 0) {
        this.removeGroup(prev);
      }
    };
    const panel: LayoutPanelLike = {
      id,
      group,
      api: {
        setActive: () => {
          this.activePanel = panel;
          this.activeGroup = panel.group ?? undefined;
        },
        moveTo: ({ group: target }) => {
          movePanel(target, false);
        },
        accessor: {
          moveGroupOrPanel: ({ to, keepEmptyGroups }: { to: { group: LayoutGroupLike }; keepEmptyGroups?: boolean }) => {
            movePanel(to.group, Boolean(keepEmptyGroups));
          },
        },
      } as LayoutPanelLike["api"],
    };
    (group.panels as LayoutPanelLike[]).push(panel);
    this.panels.push(panel);
    return panel;
  }

  removeGroup(group: LayoutGroupLike): void {
    const idx = this.groups.indexOf(group);
    if (idx >= 0) {
      this.groups.splice(idx, 1);
    }
  }

  getPanel(id: string): LayoutPanelLike | undefined {
    return this.panels.find((p) => p.id === id);
  }
}

describe("dockLayout", () => {
  it("builds a 3x3 grid distributing live panels and preserving active panel", () => {
    const api = new MockDockApi(10);
    api.panels[4].api.setActive();

    const applied = applyGridLayout(api, 3, 3);
    assert.deepEqual(applied, { cols: 3, rows: 3 });
    assert.equal(api.groups.length, 9);
    assert.equal(api.panels.length, 10);
    assert.equal(api.activePanel?.id, "p5");
    // Round-robin: cell 0 gets p1 + p10, cells 1..8 get 1 panel each.
    assert.equal(api.groups[0].panels.length, 2);
    for (let i = 1; i < 9; i++) {
      assert.equal(api.groups[i].panels.length, 1);
    }
    // Width=400, Height=300 applied for 1200x900 workspace.
    assert.ok(api.sizeCalls.some((c) => c.width === 400 && c.height === 300));
  });

  it("clamps grid dimensions to [1..3] and shrinks cleanly back to 1x1", () => {
    const api = new MockDockApi(4);
    const expanded = applyGridLayout(api, 5, 4);
    assert.deepEqual(expanded, { cols: 3, rows: 3 });
    assert.equal(api.groups.length, 9);

    const collapsed = mergeAllToSingleGroup(api);
    assert.deepEqual(collapsed, { cols: 1, rows: 1 });
    assert.equal(api.groups.length, 1);
    assert.equal(api.groups[0].panels.length, 4);
  });

  it("resolveTargetGroupForNewPanel prefers empty grid cells first", () => {
    const api = new MockDockApi(2);
    applyGridLayout(api, 2, 2);
    assert.equal(api.groups.length, 4);
    // Cells 0 and 1 have 1 panel each; cells 2 and 3 are empty.
    const nextGroup = resolveTargetGroupForNewPanel(api);
    assert.equal(nextGroup?.id, api.groups[2].id);

    api.addPanelTo("p3", api.groups[2]);
    api.addPanelTo("p4", api.groups[3]);
    api.panels[1].api.setActive();
    const fallbackGroup = resolveTargetGroupForNewPanel(api);
    assert.equal(fallbackGroup?.id, api.groups[1].id);
  });

  it("movePanelToNextGroup rotates panel across groups while preserving empty grid cell", () => {
    const api = new MockDockApi(2);
    applyGridLayout(api, 2, 1);
    assert.equal(api.panels[0].group?.id, api.groups[0].id);
    const secondGroupId = api.groups[1].id;

    const moved = movePanelToNextGroup(api, "p1");
    assert.equal(moved, true);
    assert.equal(api.panels[0].group?.id, secondGroupId);
    assert.equal(api.groups.length, 2);
  });
});
