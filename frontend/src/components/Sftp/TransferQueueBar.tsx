import { useState } from "react";
import {
  ArrowDown,
  ArrowLeftRight,
  ArrowUp,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cpu,
  GitBranch,
  RotateCcw,
  X,
  Zap,
} from "lucide-react";
import type { RemoteTransferTask, TransferRouteKind } from "../../api/types";
import { useSftpStore } from "../../stores/sftpStore";

export function formatTransferBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = bytes / 1024;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx++;
  }
  return `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} ${units[unitIdx]}`;
}

export function formatTransferSpeed(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) return "";
  return `${formatTransferBytes(bps)}/s`;
}

export function getRouteBadgeMeta(kind: TransferRouteKind): {
  label: string;
  className: string;
} {
  switch (kind) {
    case "direct":
      return {
        label: "內網直傳",
        className:
          "border-[var(--status-active)]/40 bg-[var(--status-active)]/12 text-[var(--status-active)]",
      };
    case "jump-pull":
      return {
        label: "跳板拉取",
        className:
          "border-[var(--protocol-rdp)]/40 bg-[var(--protocol-rdp)]/12 text-[var(--protocol-rdp)]",
      };
    case "jump-relay":
      return {
        label: "跳板中繼",
        className:
          "border-[var(--protocol-vnc)]/40 bg-[var(--protocol-vnc)]/12 text-[var(--protocol-vnc)]",
      };
    case "same-host":
      return {
        label: "本機複製",
        className:
          "border-[var(--accent)]/40 bg-[var(--accent)]/12 text-[var(--accent)]",
      };
    default:
      return {
        label: "本機串流",
        className:
          "border-[var(--border-strong)] bg-[var(--bg-elevated)] text-[var(--text-secondary)]",
      };
  }
}

function isRemoteActive(status: RemoteTransferTask["status"]): boolean {
  return status === "queued" || status === "probing" || status === "running";
}

interface TransferQueueBarProps {
  maxHeightClass?: string;
}

export function TransferQueueBar({
  maxHeightClass = "max-h-48",
}: TransferQueueBarProps) {
  const uploads = useSftpStore((s) => s.uploads);
  const downloads = useSftpStore((s) => s.downloads);
  const transfers = useSftpStore((s) => s.transfers);
  const cancelUpload = useSftpStore((s) => s.cancelUpload);
  const retryUpload = useSftpStore((s) => s.retryUpload);
  const cancelDownload = useSftpStore((s) => s.cancelDownload);
  const retryDownload = useSftpStore((s) => s.retryDownload);
  const cancelRemoteTransfer = useSftpStore((s) => s.cancelRemoteTransfer);
  const retryRemoteTransfer = useSftpStore((s) => s.retryRemoteTransfer);
  const clearCompletedTransfers = useSftpStore((s) => s.clearCompletedTransfers);
  const [collapsed, setCollapsed] = useState(false);

  const totalCount = uploads.length + downloads.length + transfers.length;
  if (totalCount === 0) return null;

  const activeUpCount = uploads.filter(
    (u) => u.status === "queued" || u.status === "uploading" || u.status === "conflict"
  ).length;
  const activeDownCount = downloads.filter((d) => d.status === "downloading").length;
  const activeXferCount = transfers.filter((t) => isRemoteActive(t.status)).length;
  const activeCount = activeUpCount + activeDownCount + activeXferCount;

  const hasCompleted =
    uploads.some(
      (u) =>
        u.status === "done" ||
        u.status === "skipped" ||
        u.status === "canceled" ||
        u.status === "error"
    ) ||
    downloads.some((d) => d.status !== "downloading") ||
    transfers.some((t) => !isRemoteActive(t.status));

  const summaryParts: string[] = [];
  if (activeCount > 0) {
    summaryParts.push(`${activeCount} 進行中`);
  } else {
    summaryParts.push(`${totalCount}`);
  }
  const counts: string[] = [];
  if (transfers.length > 0) counts.push(`⇄${transfers.length}`);
  if (uploads.length > 0) counts.push(`↑${uploads.length}`);
  if (downloads.length > 0) counts.push(`↓${downloads.length}`);
  if (counts.length > 1 || transfers.length > 0) {
    summaryParts.push(counts.join(" "));
  }

  return (
    <div className="border-t border-[var(--border-subtle)] bg-[var(--bg-elevated)]/70">
      <div className="flex items-center justify-between px-2.5 py-1.5 text-[11px]">
        <button
          type="button"
          onClick={() => setCollapsed((c) => !c)}
          className="flex items-center gap-1.5 font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
        >
          {collapsed ? (
            <ChevronUp className="h-3.5 w-3.5" />
          ) : (
            <ChevronDown className="h-3.5 w-3.5" />
          )}
          <span>傳輸佇列 ({summaryParts.join(" · ")})</span>
        </button>
        {hasCompleted && (
          <button
            type="button"
            onClick={clearCompletedTransfers}
            className="text-[11px] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
          >
            清除已完成
          </button>
        )}
      </div>

      {!collapsed && (
        <div className={`${maxHeightClass} space-y-1.5 overflow-y-auto px-2.5 pb-2`}>
          {/* Remote-to-Remote Transfers */}
          {transfers.map((task) => {
            const active = isRemoteActive(task.status);
            const routeMeta = getRouteBadgeMeta(task.route_kind);
            const knownPct = task.percent >= 0 && task.percent <= 100 && (task.percent > 0 || task.total_bytes > 0);
            const speedText = formatTransferSpeed(task.speed_bps);

            return (
              <div
                key={task.id}
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1.5 text-[11px]"
              >
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="flex min-w-0 items-center gap-1 font-medium text-[var(--text-primary)]"
                    title={`${task.route_label} → ${task.dest_dir}`}
                  >
                    <ArrowLeftRight
                      aria-hidden="true"
                      className="h-3 w-3 shrink-0 text-[var(--protocol-vnc)]"
                    />
                    <span className="truncate">{task.label}</span>
                  </span>

                  <div className="flex shrink-0 items-center gap-1.5">
                    {active && (
                      <span className="font-mono-tech tabular-nums text-[var(--accent)]">
                        {task.status === "queued"
                          ? "排隊中"
                          : task.status === "probing"
                            ? "探測中"
                            : knownPct
                              ? `${task.percent}%`
                              : "傳輸中"}
                      </span>
                    )}
                    {task.status === "done" && (
                      <CheckCircle2
                        aria-hidden="true"
                        className="h-3.5 w-3.5 text-[var(--status-active)]"
                      />
                    )}
                    {task.status === "canceled" && (
                      <span className="text-[var(--text-muted)]">已取消</span>
                    )}
                    {(task.status === "error" || task.status === "canceled") && (
                      <button
                        type="button"
                        onClick={() => retryRemoteTransfer(task.id)}
                        title="重試傳輸"
                        aria-label={`重試傳輸 ${task.label}`}
                        className="rounded p-0.5 text-[var(--accent)] hover:underline"
                      >
                        <RotateCcw aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                    {active && (
                      <button
                        type="button"
                        onClick={() => cancelRemoteTransfer(task.id)}
                        title="取消傳輸"
                        aria-label={`取消傳輸 ${task.label}`}
                        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <X aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                </div>

                {/* Route & Engine Badges */}
                <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px]">
                  <span
                    className={`inline-flex items-center gap-0.5 rounded border px-1 py-0.25 ${routeMeta.className}`}
                  >
                    {task.route_kind === "direct" ? (
                      <Zap aria-hidden="true" className="h-2.5 w-2.5" />
                    ) : task.route_kind === "jump-relay" || task.route_kind === "jump-pull" ? (
                      <GitBranch aria-hidden="true" className="h-2.5 w-2.5" />
                    ) : (
                      <Cpu aria-hidden="true" className="h-2.5 w-2.5" />
                    )}
                    {routeMeta.label}
                  </span>
                  {task.engine && (
                    <span className="font-mono-tech rounded border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-1 py-0.25 text-[var(--text-muted)]">
                      {task.engine}
                    </span>
                  )}
                  <span
                    className="min-w-0 truncate text-[var(--text-muted)]"
                    title={`${task.route_label} (${task.dest_dir})`}
                  >
                    {task.route_label}
                  </span>
                </div>

                {active && (
                  <>
                    <div className="mt-1 h-1 w-full overflow-hidden rounded bg-[var(--bg-elevated)]">
                      {knownPct ? (
                        <div
                          className="h-full w-full origin-left bg-[var(--protocol-vnc)] transition-transform duration-75"
                          style={{
                            transform: `scaleX(${Math.max(0, Math.min(1, task.percent / 100))})`,
                          }}
                        />
                      ) : (
                        <div className="h-full w-2/3 animate-pulse rounded bg-[var(--protocol-vnc)]/80" />
                      )}
                    </div>
                    <div className="font-mono-tech mt-0.5 flex items-center justify-between gap-2 text-[10px] tabular-nums text-[var(--text-muted)]">
                      <span className="truncate">
                        {task.status === "probing"
                          ? task.stage || "探測中…"
                          : task.total_bytes > 0
                            ? `${formatTransferBytes(task.transferred_bytes)} / ${formatTransferBytes(task.total_bytes)}`
                            : task.files_total > 0
                              ? `${task.files_done}/${task.files_total} 檔案`
                              : task.current_file || task.stage || "傳輸中…"}
                      </span>
                      {speedText && <span className="shrink-0">{speedText}</span>}
                    </div>
                  </>
                )}

                {task.fallback_reason && task.status !== "error" && (
                  <div
                    className="mt-0.5 truncate text-[10px] text-[var(--status-warn)]"
                    title={task.fallback_reason}
                  >
                    已自動切換路徑：{task.fallback_reason}
                  </div>
                )}

                {task.status === "error" && task.error && (
                  <div
                    className="mt-0.5 truncate text-[11px] text-[var(--status-error)]"
                    title={task.error}
                  >
                    {task.error}
                  </div>
                )}
              </div>
            );
          })}

          {/* Downloads */}
          {downloads.map((task) => {
            const isActive = task.status === "downloading";
            const knownTotal = task.total_bytes > 0;
            const pct = knownTotal
              ? Math.min(100, Math.round((task.transferred_bytes / task.total_bytes) * 100))
              : 0;
            const speedText = formatTransferSpeed(task.speed_bps);
            return (
              <div
                key={task.id}
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1.5 text-[11px]"
              >
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="flex min-w-0 items-center gap-1 font-medium text-[var(--text-primary)]"
                    title={task.remote_path}
                  >
                    <ArrowDown
                      aria-hidden="true"
                      className="h-3 w-3 shrink-0 text-[var(--protocol-rdp)]"
                    />
                    <span className="truncate">{task.file_name}</span>
                  </span>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {isActive && (
                      <span className="font-mono-tech tabular-nums text-[var(--protocol-rdp)]">
                        {knownTotal ? `${pct}%` : "下載中"}
                      </span>
                    )}
                    {task.status === "done" && (
                      <CheckCircle2
                        aria-hidden="true"
                        className="h-3.5 w-3.5 text-[var(--status-active)]"
                      />
                    )}
                    {task.status === "canceled" && (
                      <span className="text-[var(--text-muted)]">已取消</span>
                    )}
                    {(task.status === "error" || task.status === "canceled") && (
                      <button
                        type="button"
                        onClick={() => retryDownload(task.id)}
                        title="重試下載"
                        aria-label={`重試下載 ${task.file_name}`}
                        className="rounded p-0.5 text-[var(--accent)] hover:underline"
                      >
                        <RotateCcw aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                    {isActive && (
                      <button
                        type="button"
                        onClick={() => cancelDownload(task.id)}
                        title="取消下載"
                        aria-label={`取消下載 ${task.file_name}`}
                        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <X aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                </div>

                {isActive && (
                  <>
                    <div className="mt-1 h-1 w-full overflow-hidden rounded bg-[var(--bg-elevated)]">
                      {knownTotal ? (
                        <div
                          className="h-full w-full origin-left bg-[var(--protocol-rdp)] transition-transform duration-75"
                          style={{
                            transform: `scaleX(${Math.max(0, Math.min(1, pct / 100))})`,
                          }}
                        />
                      ) : (
                        <div className="h-full w-2/3 animate-pulse rounded bg-[var(--protocol-rdp)]/80" />
                      )}
                    </div>
                    <div className="font-mono-tech mt-0.5 flex items-center justify-between gap-2 text-[11px] tabular-nums text-[var(--text-muted)]">
                      <span>
                        {knownTotal
                          ? `${formatTransferBytes(task.transferred_bytes)} / ${formatTransferBytes(task.total_bytes)}`
                          : formatTransferBytes(task.transferred_bytes)}
                      </span>
                      {speedText && <span>{speedText}</span>}
                    </div>
                  </>
                )}

                {task.status === "error" && task.error && (
                  <div
                    className="mt-0.5 truncate text-[11px] text-[var(--status-error)]"
                    title={task.error}
                  >
                    {task.error}
                  </div>
                )}
              </div>
            );
          })}

          {/* Uploads */}
          {uploads.map((task) => {
            const isActive = task.status === "queued" || task.status === "uploading";
            return (
              <div
                key={task.id}
                className="rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-2 py-1.5 text-[11px]"
              >
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="flex min-w-0 items-center gap-1 font-medium text-[var(--text-primary)]"
                    title={task.fileName}
                  >
                    <ArrowUp
                      aria-hidden="true"
                      className="h-3 w-3 shrink-0 text-[var(--accent)]"
                    />
                    <span className="truncate">{task.fileName}</span>
                  </span>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {task.status === "uploading" && (
                      <span className="font-mono-tech tabular-nums text-[var(--accent)]">
                        {task.percent}%
                      </span>
                    )}
                    {task.status === "queued" && (
                      <span className="text-[var(--text-muted)]">排隊中</span>
                    )}
                    {task.status === "conflict" && (
                      <span className="text-[var(--status-warn)]">等待確認</span>
                    )}
                    {task.status === "done" && (
                      <CheckCircle2
                        aria-hidden="true"
                        className="h-3.5 w-3.5 text-[var(--status-active)]"
                      />
                    )}
                    {task.status === "skipped" && (
                      <span className="text-[var(--text-muted)]">已略過</span>
                    )}
                    {task.status === "canceled" && (
                      <span className="text-[var(--text-muted)]">已取消</span>
                    )}
                    {task.status === "error" && (
                      <button
                        type="button"
                        onClick={() => retryUpload(task.id)}
                        title="重試上傳"
                        aria-label={`重試上傳 ${task.fileName}`}
                        className="rounded p-0.5 text-[var(--status-error)] hover:underline"
                      >
                        <RotateCcw aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                    {isActive && (
                      <button
                        type="button"
                        onClick={() => cancelUpload(task.id)}
                        title="取消上傳"
                        aria-label={`取消上傳 ${task.fileName}`}
                        className="rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                      >
                        <X aria-hidden="true" className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                </div>

                {task.status === "uploading" && (
                  <>
                    <div className="mt-1 h-1 w-full overflow-hidden rounded bg-[var(--bg-elevated)]">
                      <div
                        className="h-full w-full origin-left bg-[var(--accent)] transition-transform duration-75"
                        style={{
                          transform: `scaleX(${Math.max(0, Math.min(1, task.percent / 100))})`,
                        }}
                      />
                    </div>
                    <div className="font-mono-tech mt-0.5 text-[11px] tabular-nums text-[var(--text-muted)]">
                      {formatTransferBytes(task.loadedBytes)} /{" "}
                      {formatTransferBytes(task.totalBytes)}
                    </div>
                  </>
                )}

                {task.status === "error" && task.error && (
                  <div
                    className="mt-0.5 truncate text-[11px] text-[var(--status-error)]"
                    title={task.error}
                  >
                    {task.error}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
