import { describe, it } from "node:test";
import assert from "node:assert/strict";
import {
  computeNextSelection,
  parseSftpDragPayload,
  pruneSelection,
  serializeSftpDragPayload,
  toggleSelectionItem,
} from "./sftpSelectionHelpers.ts";

describe("sftpSelectionHelpers", () => {
  const ordered = ["/a", "/b", "/c", "/d", "/e"];

  it("handles plain click, ctrl toggle, and shift range selection", () => {
    const r1 = computeNextSelection(ordered, new Set(), null, "/b", {
      ctrlOrMeta: false,
      shift: false,
    });
    assert.deepEqual([...r1.selected], ["/b"]);
    assert.equal(r1.anchor, "/b");

    const r2 = computeNextSelection(ordered, r1.selected, r1.anchor, "/d", {
      ctrlOrMeta: false,
      shift: true,
    });
    assert.deepEqual([...r2.selected], ["/b", "/c", "/d"]);
    assert.equal(r2.anchor, "/b");

    const r3 = computeNextSelection(ordered, r2.selected, r2.anchor, "/c", {
      ctrlOrMeta: true,
      shift: false,
    });
    assert.deepEqual([...r3.selected].sort(), ["/b", "/d"]);
    assert.equal(r3.anchor, "/c");
  });

  it("toggles checkbox selection and prunes stale entries", () => {
    const s1 = toggleSelectionItem(new Set(["/a"]), "/b");
    assert.deepEqual([...s1.selected].sort(), ["/a", "/b"]);
    const s2 = toggleSelectionItem(s1.selected, "/a");
    assert.deepEqual([...s2.selected], ["/b"]);
    const pruned = pruneSelection(new Set(["/a", "/b", "/gone"]), ["/b", "/c"]);
    assert.deepEqual([...pruned], ["/b"]);
  });

  it("round-trips SFTP drag payloads safely", () => {
    const raw = serializeSftpDragPayload({
      sourceHostId: "h1",
      sourcePaneId: "dual-left",
      items: [{ path: "/data/a.bin", name: "a.bin", is_dir: false, size: 123 }],
    });
    const parsed = parseSftpDragPayload(raw);
    assert.ok(parsed);
    assert.equal(parsed.sourceHostId, "h1");
    assert.equal(parsed.sourcePaneId, "dual-left");
    assert.equal(parsed.items.length, 1);
    assert.equal(parsed.items[0].path, "/data/a.bin");
    assert.equal(parseSftpDragPayload("not-json"), null);
    assert.equal(parseSftpDragPayload("{}"), null);
  });
});
