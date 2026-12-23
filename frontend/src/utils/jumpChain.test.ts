import test from "node:test";
import assert from "node:assert/strict";
import type { Folder } from "../api/types.ts";
import { getAncestorFolderJumps, getEffectiveJumpHostIds } from "./jumpChain.ts";

function makeFolder(
  id: string,
  name: string,
  parentId: string | null,
  jumpHostIds: string[] = []
): Folder {
  return {
    id,
    name,
    parent_id: parentId,
    sort_order: 0,
    jump_host_ids: jumpHostIds,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

test("getAncestorFolderJumps returns empty for null/unknown folder", () => {
  const folders = [makeFolder("f1", "Root", null, ["j1"])];
  assert.deepEqual(getAncestorFolderJumps(null, folders), {
    sources: [],
    jumpIds: [],
  });
  assert.deepEqual(getAncestorFolderJumps("missing", folders), {
    sources: [],
    jumpIds: [],
  });
});

test("getAncestorFolderJumps orders outermost-to-innermost and deduplicates", () => {
  const folders = [
    makeFolder("f1", "Corp", null, ["j1", "j2"]),
    makeFolder("f2", "Lab", "f1", ["j2", "j3"]),
    makeFolder("f3", "RackA", "f2", ["j4"]),
  ];

  const res = getAncestorFolderJumps("f3", folders);
  assert.deepEqual(res.jumpIds, ["j1", "j2", "j3", "j4"]);
  assert.deepEqual(
    res.sources.map((s) => s.folderId),
    ["f1", "f2", "f3"]
  );
});

test("getAncestorFolderJumps handles cyclic parent_id safely", () => {
  const folders = [
    makeFolder("f1", "A", "f2", ["j1"]),
    makeFolder("f2", "B", "f1", ["j2"]),
  ];

  const res = getAncestorFolderJumps("f1", folders);
  assert.deepEqual(res.jumpIds, ["j2", "j1"]);
});

test("getEffectiveJumpHostIds truncates at self in folder jump chain", () => {
  const folders = [
    makeFolder("f1", "Corp", null, ["bastion-1", "bastion-2", "bastion-3"]),
  ];

  const res = getEffectiveJumpHostIds(
    {
      id: "bastion-2",
      folder_id: "f1",
      jump_host_ids: ["bastion-2", "extra-hop"],
      ignore_folder_jumps: false,
    },
    folders
  );

  assert.equal(res.truncatedSelf, true);
  assert.deepEqual(res.folderJumpIds, ["bastion-1"]);
  assert.deepEqual(res.hostJumpIds, ["extra-hop"]);
  assert.deepEqual(res.effectiveJumpIds, ["bastion-1", "extra-hop"]);
});

test("getEffectiveJumpHostIds respects ignore_folder_jumps and dedupes", () => {
  const folders = [makeFolder("f1", "Corp", null, ["j1", "j2"])];

  const ignored = getEffectiveJumpHostIds(
    {
      id: "target",
      folder_id: "f1",
      jump_host_ids: ["j3", "j3"],
      ignore_folder_jumps: true,
    },
    folders
  );
  assert.equal(ignored.truncatedSelf, false);
  assert.deepEqual(ignored.folderJumpIds, []);
  assert.deepEqual(ignored.effectiveJumpIds, ["j3"]);

  const merged = getEffectiveJumpHostIds(
    {
      id: "target",
      folder_id: "f1",
      jump_host_ids: ["j2", "j3"],
      ignore_folder_jumps: false,
    },
    folders
  );
  assert.deepEqual(merged.effectiveJumpIds, ["j1", "j2", "j3"]);
});
