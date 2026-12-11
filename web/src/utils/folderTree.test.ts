import assert from "node:assert/strict";
import { describe, it } from "node:test";
import type { Folder } from "../api/types.ts";
import { buildFolderTreeOptions, collectFolderSubtreeIds } from "./folderTree.ts";

function makeFolder(
  id: string,
  name: string,
  parent_id = "",
  sort_order = 0
): Folder {
  return {
    id,
    name,
    parent_id,
    sort_order,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

describe("folderTree", () => {
  it("builds DFS ordered hierarchy respecting sort_order and full path labels", () => {
    const folders: Folder[] = [
      makeFolder("b", "Beta", "", 2),
      makeFolder("a", "Alpha", "", 1),
      makeFolder("a2", "Child-2", "a", 2),
      makeFolder("a1", "Child-1", "a", 1),
      makeFolder("a1x", "Grandchild", "a1", 0),
    ];

    const opts = buildFolderTreeOptions(folders);
    assert.deepEqual(
      opts.map((o) => ({ id: o.folder.id, depth: o.depth, path: o.pathLabel })),
      [
        { id: "a", depth: 0, path: "Alpha" },
        { id: "a1", depth: 1, path: "Alpha / Child-1" },
        { id: "a1x", depth: 2, path: "Alpha / Child-1 / Grandchild" },
        { id: "a2", depth: 1, path: "Alpha / Child-2" },
        { id: "b", depth: 0, path: "Beta" },
      ]
    );
    assert.equal(opts[0].hasChildren, true);
    assert.equal(opts[2].hasChildren, false);
  });

  it("treats orphan folders whose parent is missing as roots", () => {
    const folders: Folder[] = [
      makeFolder("orphan", "Orphan", "missing-parent", 0),
      makeFolder("child", "Sub", "orphan", 0),
    ];
    const opts = buildFolderTreeOptions(folders);
    assert.deepEqual(
      opts.map((o) => [o.folder.id, o.depth, o.pathLabel]),
      [
        ["orphan", 0, "Orphan"],
        ["child", 1, "Orphan / Sub"],
      ]
    );
  });

  it("collects subtree ids and excludes self + descendants without infinite loop on cycles", () => {
    const folders: Folder[] = [
      makeFolder("root", "Root", "", 0),
      makeFolder("c1", "C1", "root", 0),
      makeFolder("g1", "G1", "c1", 0),
      makeFolder("other", "Other", "", 1),
    ];
    const excluded = collectFolderSubtreeIds(folders, "c1");
    assert.deepEqual(Array.from(excluded).sort(), ["c1", "g1"]);

    const opts = buildFolderTreeOptions(folders, excluded);
    assert.deepEqual(
      opts.map((o) => o.folder.id),
      ["root", "other"]
    );

    // Explicit cycle between x <-> y should still terminate cleanly.
    const cyclic: Folder[] = [
      makeFolder("x", "X", "y", 0),
      makeFolder("y", "Y", "x", 1),
    ];
    const cycIds = collectFolderSubtreeIds(cyclic, "x");
    assert.deepEqual(Array.from(cycIds).sort(), ["x", "y"]);
    const cycOpts = buildFolderTreeOptions(cyclic);
    assert.equal(cycOpts.length, 2);
  });
});
