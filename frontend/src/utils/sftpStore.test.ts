import assert from "node:assert/strict";
import test from "node:test";
import { registerHooks } from "node:module";
import type { LocalUploadEntry, UploadTask } from "../api/types.ts";
import { MAX_FINISHED_UPLOAD_HISTORY } from "./uploadQueueHelpers.ts";

// The store uses extensionless TS imports, which Node's native type stripping
// does not resolve. Add a minimal resolver so the real store can be exercised.
const moduleStubs: Record<string, string> = {
  "@wailsio/runtime": "data:text/javascript,export class CancellablePromise extends Promise{cancel(){}};export const Call={ByID:()=>Promise.resolve()};export const Create={Any:()=>null,Map:()=>null,Array:()=>null,Nullable:()=>null,Struct:()=>null,Slice:()=>null,String:()=>null,Bool:()=>null,Time:()=>null};export const Events={On:()=>()=>{}};export const Stream=()=>{throw new Error('stream unavailable in tests')};export const Window={Minimise:async()=>{},ToggleMaximise:async()=>{},IsMaximised:async()=>false,Close:async()=>{}};",
};

registerHooks({
  resolve(specifier, context, nextResolve) {
    const stub = moduleStubs[specifier];
    if (stub) {
      return { url: stub, shortCircuit: true };
    }
    if (specifier.endsWith(".js")) {
      try {
        return nextResolve(specifier.replace(/\.js$/, ".ts"), context);
      } catch {}
    }
    try {
      return nextResolve(specifier, context);
    } catch (err) {
      if (
        (specifier.startsWith("./") || specifier.startsWith("../")) &&
        !/\.[a-z]+$/i.test(specifier)
      ) {
        return nextResolve(`${specifier}.ts`, context);
      }
      throw err;
    }
  },
});

const { useSftpStore } = await import("../stores/sftpStore.ts");
const { api, ApiError, UploadAbortedError } = await import(
  "../api/client.ts"
);

interface PendingUploadCall {
  resolve: (value: unknown) => void;
  reject: (reason: unknown) => void;
  overwrite: boolean;
  aborted: boolean;
}

const uploadCalls = new Map<string, PendingUploadCall[]>();

function installUploadMock() {
  uploadCalls.clear();
  api.sftp.uploadLocalFile = ((
    _taskId: string,
    _hostId: string,
    _dir: string,
    localPath: string,
    overwrite: boolean
  ) => {
    let resolveCall!: (value: unknown) => void;
    let rejectCall!: (reason: unknown) => void;
    const promise = new Promise<unknown>((resolve, reject) => {
      resolveCall = resolve;
      rejectCall = reject;
    });
    const call: PendingUploadCall = {
      resolve: resolveCall,
      reject: rejectCall,
      overwrite,
      aborted: false,
    };
    const name = localPath.split("/").pop() ?? localPath;
    const calls = uploadCalls.get(name) ?? [];
    calls.push(call);
    uploadCalls.set(name, calls);
    return {
      promise,
      abort: () => {
        call.aborted = true;
        rejectCall(new UploadAbortedError());
      },
    };
  }) as typeof api.sftp.uploadLocalFile;
}

interface PendingMkdirCall {
  resolve: (value: { path: string }) => void;
  reject: (reason: unknown) => void;
  path: string;
}

const mkdirCalls: PendingMkdirCall[] = [];

function installMkdirMock() {
  mkdirCalls.length = 0;
  api.sftp.mkdir = ((_hostId: string, remotePath: string) => {
    let resolveCall!: (value: { path: string }) => void;
    let rejectCall!: (reason: unknown) => void;
    const promise = new Promise<{ path: string }>((resolve, reject) => {
      resolveCall = resolve;
      rejectCall = reject;
    });
    mkdirCalls.push({
      resolve: resolveCall,
      reject: rejectCall,
      path: remotePath,
    });
    return promise;
  }) as typeof api.sftp.mkdir;
}

function resetStore() {
  useSftpStore.setState({
    uploads: [],
    conflictPrompt: null,
    mountedSurfaces: new Set<string>(),
    viewsByHost: {},
  });
}

function fakeEntry(name: string, relativeDir = ""): LocalUploadEntry {
  return {
    path: `/tmp/${name}`,
    name,
    relative_dir: relativeDir,
    size: 1,
  };
}

function enqueue(names: string[]) {
  useSftpStore.getState().enqueueUploadEntries(
    "host-1",
    "/tmp",
    names.map((name) => fakeEntry(name)),
    "sidebar"
  );
}

function taskByName(name: string) {
  return useSftpStore.getState().uploads.find((u) => u.fileName === name);
}

function taskByFileName(fileName: string) {
  return useSftpStore.getState().uploads.find((u) => u.fileName === fileName);
}

function makeFinishedTasks(count: number, prefix: string): UploadTask[] {
  return Array.from({ length: count }, (_, i) => ({
    id: `${prefix}-${i}`,
    hostId: "host-1",
    dir: "/tmp",
    fileName: `${prefix}-${i}`,
    totalBytes: 1,
    loadedBytes: 1,
    percent: 100,
    status: "done",
  }));
}

function flush() {
  return new Promise<void>((resolve) => setTimeout(resolve, 0));
}

async function waitFor(predicate: () => boolean, label: string) {
  for (let i = 0; i < 200; i++) {
    if (predicate()) return;
    await flush();
  }
  assert.fail(`Timed out waiting for ${label}`);
}

test("cancelUpload settles a task waiting in the conflict chain without a ghost prompt", async () => {
  resetStore();
  installUploadMock();
  useSftpStore.getState().registerSurface("sidebar");

  // claimNextQueuedUpload takes from the end, so P1/P2/B2/B1 start immediately
  // and Q remains queued.
  enqueue(["Q", "B1", "B2", "P2", "P1"]);
  await waitFor(
    () => ["P1", "P2", "B1", "B2"].every((name) => uploadCalls.has(name)),
    "initial uploads"
  );

  uploadCalls.get("P1")![0].reject(new ApiError(409, "exists"));
  await waitFor(
    () => useSftpStore.getState().conflictPrompt?.fileName === "P1",
    "P1 conflict prompt"
  );

  uploadCalls.get("P2")![0].reject(new ApiError(409, "exists"));
  // Let P2's catch register its chain entry behind P1.
  await flush();
  await flush();
  await flush();

  const p2 = taskByName("P2")!;
  useSftpStore.getState().cancelUpload(p2.id);
  assert.equal(taskByName("P2")?.status, "canceled");

  // P2's worker must be released immediately and pick up the queued upload
  // even though P1's prompt is still open.
  await waitFor(() => uploadCalls.has("Q"), "worker to continue with Q");

  // Removing finished history must not drop P2's cancellation marker while its
  // chain callback is still pending.
  useSftpStore.getState().clearCompletedUploads();
  assert.equal(taskByName("P2"), undefined);

  uploadCalls.get("Q")![0].resolve({ uploaded: [] });
  await waitFor(() => taskByName("Q")?.status === "done", "Q done");

  useSftpStore.getState().resolveConflict("skip");
  await waitFor(() => taskByName("P1")?.status === "skipped", "P1 skipped");
  await flush();
  await flush();

  assert.equal(useSftpStore.getState().conflictPrompt, null);

  uploadCalls.get("B1")![0].resolve({ uploaded: [] });
  uploadCalls.get("B2")![0].resolve({ uploaded: [] });
  await waitFor(
    () => taskByName("B1")?.status === "done" && taskByName("B2")?.status === "done",
    "remaining uploads done"
  );
  await flush();
});

test("cancelUpload dismisses the visible conflict prompt and stays canceled", async () => {
  resetStore();
  installUploadMock();
  useSftpStore.getState().registerSurface("sidebar");

  enqueue(["X"]);
  await waitFor(() => uploadCalls.has("X"), "X upload");
  uploadCalls.get("X")![0].reject(new ApiError(409, "exists"));
  await waitFor(
    () => useSftpStore.getState().conflictPrompt?.fileName === "X",
    "X conflict prompt"
  );

  const x = taskByName("X")!;
  useSftpStore.getState().cancelUpload(x.id);

  assert.equal(useSftpStore.getState().conflictPrompt, null);
  assert.equal(taskByName("X")?.status, "canceled");

  await flush();
  await flush();
  assert.equal(useSftpStore.getState().conflictPrompt, null);
  assert.equal(taskByName("X")?.status, "canceled");
});

test("normal conflict overwrite and skip flows still work", async () => {
  resetStore();
  installUploadMock();
  useSftpStore.getState().registerSurface("sidebar");

  enqueue(["skipTask", "overwriteTask"]);
  await waitFor(
    () => uploadCalls.has("skipTask") && uploadCalls.has("overwriteTask"),
    "initial uploads"
  );

  uploadCalls.get("overwriteTask")![0].reject(new ApiError(409, "exists"));
  await waitFor(
    () => useSftpStore.getState().conflictPrompt?.fileName === "overwriteTask",
    "overwriteTask conflict prompt"
  );
  useSftpStore.getState().resolveConflict("overwrite");

  await waitFor(
    () => (uploadCalls.get("overwriteTask")?.length ?? 0) === 2,
    "overwrite retry"
  );
  assert.equal(uploadCalls.get("overwriteTask")![1].overwrite, true);
  uploadCalls.get("overwriteTask")![1].resolve({ uploaded: [] });
  await waitFor(
    () => taskByName("overwriteTask")?.status === "done",
    "overwriteTask done"
  );

  uploadCalls.get("skipTask")![0].reject(new ApiError(409, "exists"));
  await waitFor(
    () => useSftpStore.getState().conflictPrompt?.fileName === "skipTask",
    "skipTask conflict prompt"
  );
  useSftpStore.getState().resolveConflict("skip");

  await waitFor(
    () => taskByName("skipTask")?.status === "skipped",
    "skipTask skipped"
  );
  assert.equal(uploadCalls.get("skipTask")!.length, 1);
  assert.equal(useSftpStore.getState().conflictPrompt, null);
  await flush();
});

test("cancelUpload during ensureRemoteDirectory keeps the marker after clearCompletedUploads", async () => {
  resetStore();
  installUploadMock();
  installMkdirMock();
  useSftpStore.getState().registerSurface("sidebar");

  const relDir = "ensure-cancel";
  const displayName = `${relDir}/dirTask`;
  useSftpStore.getState().enqueueUploadEntries(
    "host-1",
    "/tmp",
    [fakeEntry("dirTask", relDir)],
    "sidebar"
  );

  await waitFor(
    () => mkdirCalls.some((c) => c.path === `/tmp/${relDir}`),
    "mkdir call"
  );

  const task = taskByFileName(displayName)!;
  useSftpStore.getState().cancelUpload(task.id);
  assert.equal(taskByFileName(displayName)?.status, "canceled");

  // Removing the canceled task must not drop its marker while the worker is
  // still awaiting the directory creation.
  useSftpStore.getState().clearCompletedUploads();
  assert.equal(taskByFileName(displayName), undefined);

  mkdirCalls
    .find((c) => c.path === `/tmp/${relDir}`)!
    .resolve({ path: `/tmp/${relDir}` });
  await flush();
  await flush();

  assert.equal(
    uploadCalls.has("dirTask"),
    false,
    "canceled task must not continue into upload"
  );
  assert.equal(useSftpStore.getState().conflictPrompt, null);

  // Behavioral check that the worker slot returned to the pool.
  const probes = ["probeA1", "probeA2", "probeA3", "probeA4"];
  enqueue(probes);
  await waitFor(
    () => probes.every((name) => uploadCalls.has(name)),
    "all probe uploads to start"
  );
  for (const name of probes) {
    uploadCalls.get(name)![0].resolve({ uploaded: [] });
  }
  await waitFor(
    () => probes.every((name) => taskByName(name)?.status === "done"),
    "probe uploads done"
  );
  await flush();
});

test("cancelUpload during an active upload survives capUploadHistory cleanup", async () => {
  resetStore();
  installUploadMock();
  useSftpStore.getState().registerSurface("sidebar");

  enqueue(["uploadingTask"]);
  await waitFor(() => uploadCalls.has("uploadingTask"), "upload start");

  const task = taskByName("uploadingTask")!;
  useSftpStore.getState().cancelUpload(task.id);
  assert.equal(taskByName("uploadingTask")?.status, "canceled");
  assert.equal(uploadCalls.get("uploadingTask")![0].aborted, true);

  // Push the canceled (finished) task past the history cap so the enqueue
  // cleanup drops it while its worker is still in flight.
  const filler = makeFinishedTasks(MAX_FINISHED_UPLOAD_HISTORY, "fill-b");
  useSftpStore.setState((s) => ({ uploads: [...filler, ...s.uploads] }));
  enqueue(["triggerB"]);
  assert.equal(taskByName("uploadingTask"), undefined);

  await flush();
  await flush();
  assert.equal(
    uploadCalls.get("uploadingTask")!.length,
    1,
    "canceled upload must not be retried"
  );
  assert.equal(useSftpStore.getState().conflictPrompt, null);

  await waitFor(() => uploadCalls.has("triggerB"), "triggerB upload");
  uploadCalls.get("triggerB")![0].resolve({ uploaded: [] });
  await waitFor(() => taskByName("triggerB")?.status === "done", "triggerB done");

  const probes = ["probeB1", "probeB2", "probeB3", "probeB4"];
  enqueue(probes);
  await waitFor(
    () => probes.every((name) => uploadCalls.has(name)),
    "all probe uploads to start"
  );
  for (const name of probes) {
    uploadCalls.get(name)![0].resolve({ uploaded: [] });
  }
  await waitFor(
    () => probes.every((name) => taskByName(name)?.status === "done"),
    "probe uploads done"
  );
  await flush();
});

test("capUploadHistory drops a canceled chain-pending task without a ghost prompt", async () => {
  resetStore();
  installUploadMock();
  useSftpStore.getState().registerSurface("sidebar");

  enqueue(["C2", "C1"]);
  await waitFor(
    () => uploadCalls.has("C1") && uploadCalls.has("C2"),
    "initial uploads"
  );

  uploadCalls.get("C1")![0].reject(new ApiError(409, "exists"));
  await waitFor(
    () => useSftpStore.getState().conflictPrompt?.fileName === "C1",
    "C1 conflict prompt"
  );

  uploadCalls.get("C2")![0].reject(new ApiError(409, "exists"));
  // Let C2's catch register its chain entry behind C1.
  await flush();
  await flush();
  await flush();

  const c2 = taskByName("C2")!;
  useSftpStore.getState().cancelUpload(c2.id);
  assert.equal(taskByName("C2")?.status, "canceled");

  // Make C2 the finished task that falls outside the history cap.
  const filler = makeFinishedTasks(MAX_FINISHED_UPLOAD_HISTORY, "fill-c");
  useSftpStore.setState((s) => ({ uploads: [...filler, ...s.uploads] }));
  enqueue(["triggerC"]);
  assert.equal(taskByName("C2"), undefined);

  // Releasing the earlier prompt must not let C2's queued chain callback
  // create a ghost prompt after its history entry was dropped.
  useSftpStore.getState().resolveConflict("skip");
  await waitFor(() => taskByName("C1")!.status === "skipped", "C1 skipped");
  await flush();
  await flush();
  assert.equal(useSftpStore.getState().conflictPrompt, null);

  await waitFor(() => uploadCalls.has("triggerC"), "triggerC upload");
  uploadCalls.get("triggerC")![0].resolve({ uploaded: [] });
  await waitFor(
    () => taskByName("triggerC")?.status === "done",
    "triggerC done"
  );
  await flush();
});

test("cancelUpload ignores unknown ids without leaving a cancellation marker", async () => {
  resetStore();
  installUploadMock();

  const originalRandomUUID = globalThis.crypto.randomUUID;
  globalThis.crypto.randomUUID = (() =>
    "00000000-0000-0000-0000-000000000000") as typeof crypto.randomUUID;
  try {
    // This id does not exist and is neither chain-pending nor in flight.
    useSftpStore.getState().cancelUpload("up-00000000");

    // The next enqueued task reuses the same id. A leaked marker would make
    // the worker cancel it before any upload call happens.
    enqueue(["freshTask"]);
    await waitFor(() => uploadCalls.has("freshTask"), "fresh upload start");
    assert.equal(taskByName("freshTask")?.status, "uploading");

    uploadCalls.get("freshTask")![0].resolve({ uploaded: [] });
    await waitFor(
      () => taskByName("freshTask")?.status === "done",
      "fresh upload done"
    );
  } finally {
    globalThis.crypto.randomUUID = originalRandomUUID;
  }
  await flush();
});
