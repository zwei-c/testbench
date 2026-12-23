import type { UploadTask } from "../api/types";

export const MAX_FINISHED_UPLOAD_HISTORY = 50;

/**
 * Caps finished upload tasks in history while keeping all active/queued/conflict tasks
 * and preserving original chronological order.
 */
export function capUploadHistory(
  tasks: UploadTask[],
  maxFinished = MAX_FINISHED_UPLOAD_HISTORY
): { kept: UploadTask[]; droppedIds: string[] } {
  const activeIds = new Set<string>();
  const finished: UploadTask[] = [];

  for (const task of tasks) {
    if (
      task.status === "queued" ||
      task.status === "uploading" ||
      task.status === "conflict"
    ) {
      activeIds.add(task.id);
    } else {
      finished.push(task);
    }
  }

  const keptFinishedIds = new Set(
    finished.slice(0, Math.max(0, maxFinished)).map((t) => t.id)
  );
  const droppedIds = finished
    .slice(Math.max(0, maxFinished))
    .map((t) => t.id);

  const kept = tasks.filter(
    (t) => activeIds.has(t.id) || keptFinishedIds.has(t.id)
  );

  return { kept, droppedIds };
}
