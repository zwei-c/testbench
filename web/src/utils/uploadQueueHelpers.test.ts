import test from "node:test";
import assert from "node:assert/strict";
import type { UploadTask, UploadTaskStatus } from "../api/types.ts";
import { capUploadHistory } from "./uploadQueueHelpers.ts";

function makeTask(id: string, status: UploadTaskStatus): UploadTask {
  return {
    id,
    hostId: "h1",
    dir: "/tmp",
    fileName: `${id}.bin`,
    totalBytes: 100,
    loadedBytes: status === "done" ? 100 : 0,
    percent: status === "done" ? 100 : 0,
    status,
  };
}

test("capUploadHistory preserves all active/queued/conflict tasks and drops oldest finished", () => {
  const tasks: UploadTask[] = [
    makeTask("q-new", "queued"),
    makeTask("u-cur", "uploading"),
    makeTask("c-wait", "conflict"),
    makeTask("d1", "done"),
    makeTask("d2", "error"),
    makeTask("d3", "skipped"),
    makeTask("d4", "canceled"),
    makeTask("q-old", "queued"),
    makeTask("d5", "done"),
  ];

  const { kept, droppedIds } = capUploadHistory(tasks, 2);
  assert.deepEqual(
    kept.map((t) => t.id),
    ["q-new", "u-cur", "c-wait", "d1", "d2", "q-old"]
  );
  assert.deepEqual(droppedIds, ["d3", "d4", "d5"]);
});
