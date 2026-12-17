"use client";
import type { RunView } from "@/lib/types";
import { formatCompactDate, formatDurationMs } from "@/lib/formatDate";
import { NutanixBadge, NutanixButton } from "@/components/ui/NutanixComponents";

const STATUS_LABEL: Record<string, string> = {
  queued: "Queued",
  preparing: "Preparing",
  starting_qdrant: "Starting Qdrant",
  ingesting: "Ingesting",
  warming_up: "Warming up",
  benchmarking: "Benchmarking",
  scoring: "Scoring",
  completed: "Completed",
  failed: "Failed",
  cancelled: "Cancelled",
};
const STATUS_CLASS: Record<string, string> = {
  queued: "status-queued",
  preparing: "status-downloading",
  starting_qdrant: "status-downloading",
  ingesting: "status-downloading",
  warming_up: "status-verifying",
  benchmarking: "status-verifying",
  scoring: "status-verifying",
  completed: "status-ready",
  failed: "status-failed",
  cancelled: "status-interrupted",
};
function isTerminal(s: string) {
  return s === "completed" || s === "failed" || s === "cancelled";
}

function workloadLabel(run: RunView): string {
  const parts: string[] = [];
  if (run.queryType) parts.push(run.queryType);
  if (run.filterMode) parts.push(run.filterMode);
  return parts.join(" · ") || "—";
}

export function RunCard({
  run,
  datasetLabel,
  onDetails,
  onCancel,
  busyCancel,
  detailsBtnRef,
}: {
  run: RunView;
  datasetLabel?: string | null;
  onDetails: () => void;
  onCancel?: (id: string) => void;
  busyCancel?: string | null;
  detailsBtnRef?: (el: HTMLButtonElement | null) => void;
}) {
  const term = isTerminal(run.status);
  const pct =
    run.progress && run.progress.total > 0 ? Math.round((run.progress.done / run.progress.total) * 100) : null;
  const duration = term ? formatDurationMs(run.startedAt, run.finishedAt) : null;

  const copyId = async () => {
    try {
      await navigator.clipboard.writeText(run.runId);
    } catch {}
  };

  return (
    <div className="run-card" role="listitem" data-testid="run-card" data-run-id={run.runId}>
      <div className="run-card-head">
        <code className="run-id" title={run.runId} style={{ wordBreak: "break-all", overflowWrap: "anywhere" }}>
          {run.runId}
        </code>
        <NutanixButton variant="ghost" size="sm" onClick={copyId} aria-label="Copy run ID" title={run.runId}>
          Copy
        </NutanixButton>
        <NutanixBadge
          variant={run.status === "completed" ? "success" : run.status === "failed" || run.status === "cancelled" ? "danger" : "info"}
          className={STATUS_CLASS[run.status] ?? ""}
        >
          {STATUS_LABEL[run.status] ?? run.status}
        </NutanixBadge>
      </div>

      <div className="run-card-meta">
        <span className="run-card-dataset" title={run.datasetId ?? undefined}>
          {datasetLabel ?? run.datasetId ?? "—"}
        </span>
        <span className="option-meta">{workloadLabel(run)}</span>
      </div>

      <div className="run-card-time">
        <span className="option-meta" title={run.createdAt}>
          Created {formatCompactDate(run.createdAt)}
        </span>
      </div>

      {/* Progress for active runs */}
      {run.progress && !term && (
        <div className="dataset-progress" aria-label={`Progress: ${run.progress.stage}`}>
          <span className="help">
            {run.progress.stage} — {run.progress.done} / {run.progress.total}
            {pct !== null ? ` (${pct}%)` : ""}
          </span>
          {pct !== null && <progress value={pct} max={100} />}
        </div>
      )}

      {/* Duration / completion summary for terminal */}
      {term && (
        <div className="run-card-foot">
          {duration ? <span className="option-meta">Duration {duration}</span> : <span className="option-meta">Duration Unavailable</span>}
          {run.status === "completed" && run.progress && (
            <span className="option-meta">
              {run.progress.done}/{run.progress.total} queries
            </span>
          )}
          {run.error && <span className="error-text">{run.error}</span>}
        </div>
      )}
      {!term && run.error && <span className="error-text">{run.error}</span>}

      <div className="run-card-actions">
        <button type="button" className="link-button" onClick={onDetails} ref={detailsBtnRef}>
          Details
        </button>
        {!term && onCancel && (
          <NutanixButton variant="secondary" size="sm" disabled={busyCancel === run.runId} onClick={() => onCancel(run.runId)}>
            {busyCancel === run.runId ? "Cancelling…" : "Cancel"}
          </NutanixButton>
        )}
      </div>
    </div>
  );
}
