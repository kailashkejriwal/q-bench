"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { cancelRun, fetchDataset, fetchHostInfo, fetchReports, fetchRun, fetchRuns } from "@/lib/api";
import type { Dataset, HostInfo, Report, RunStatus, RunView } from "@/lib/types";
import { formatExpandedDate } from "@/lib/formatDate";
import { ExcelExportModal } from "./ExcelExportModal";
import { NutanixBadge, NutanixButton, NutanixCallout } from "@/components/ui/NutanixComponents";

const STATUS_LABEL: Record<RunStatus, string> = {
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

const STATUS_CLASS: Record<RunStatus, string> = {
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

function isTerminal(s: RunStatus) {
  return s === "completed" || s === "failed" || s === "cancelled";
}
function isActiveRun(s: RunStatus) {
  return !isTerminal(s);
}

function formatTime(iso?: string) {
  if (!iso) return "—";
  return formatExpandedDate(iso);
}

function relativeTime(iso: string) {
  const diff = Date.now() - new Date(iso).getTime();
  if (diff < 60_000) return "just now";
  if (diff < 3600_000) return `${Math.floor(diff / 60_000)}m ago`;
  if (diff < 86400_000) return `${Math.floor(diff / 3600_000)}h ago`;
  return formatExpandedDate(iso);
}

function useDatasetNameMap(runs: RunView[] | null) {
  const [map, setMap] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!runs) return;
    const ids = [...new Set(runs.map((r) => r.datasetId).filter(Boolean) as string[])].filter((id) => !(id in map));
    if (ids.length === 0) return;
    let cancelled = false;
    Promise.allSettled(
      ids.map(async (id) => {
        try {
          const ds: Dataset = await fetchDataset(id);
          return { id, name: ds.name || id };
        } catch {
          return { id, name: id };
        }
      }),
    ).then((results) => {
      if (cancelled) return;
      const next: Record<string, string> = {};
      for (const r of results) {
        if (r.status === "fulfilled") next[r.value.id] = r.value.name;
      }
      if (Object.keys(next).length) setMap((prev) => ({ ...prev, ...next }));
    });
    return () => {
      cancelled = true;
    };
  }, [runs]);
  return map;
}

export function RunsList() {
  const [runs, setRuns] = useState<RunView[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [busyCancel, setBusyCancel] = useState<string | null>(null);
  const [showExport, setShowExport] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [exportState, setExportState] = useState<{ loading: boolean; error: string | null; progress: string | null }>({
    loading: false,
    error: null,
    progress: null,
  });

  const load = useCallback(async (showErrors = true) => {
    try {
      const data = await fetchRuns();
      setRuns(data);
      setError(null);
    } catch (e) {
      if (showErrors) setError((e as Error).message);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  // Poll while any run is active; back off when all terminal
  const hasActive = runs?.some((r) => isActiveRun(r.status)) ?? false;
  const intervalMs = hasActive ? 2500 : 10000;

  useEffect(() => {
    if (runs === null) return;
    const id = setInterval(() => load(false), intervalMs);
    return () => clearInterval(id);
  }, [runs, intervalMs, load]);

  // When an active run's card is expanded, poll its detail for progress
  const expandedRef = useRef(expanded);
  expandedRef.current = expanded;
  useEffect(() => {
    if (!expanded || !runs?.find((r) => r.runId === expanded && isActiveRun(r.status))) return;
    const t = setInterval(async () => {
      try {
        const detail = await fetchRun(expandedRef.current!);
        setRuns((prev) => (prev ? prev.map((r) => (r.runId === detail.runId ? { ...r, ...detail } : r)) : prev));
      } catch {}
    }, 2000);
    return () => clearInterval(t);
  }, [expanded, runs]);

  const onCancel = async (id: string) => {
    setBusyCancel(id);
    try {
      await cancelRun(id);
      await load(false);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusyCancel(null);
    }
  };

  const datasetNames = useDatasetNameMap(runs);

  const handleExport = async (ids: string[]) => {
    // Filter to only completed runs that are actually selected
    const completedIds = ids.filter((id) => runs?.find((r) => r.runId === id)?.status === "completed");
    if (completedIds.length === 0) {
      setExportState({ loading: false, error: "No completed runs selected. Only completed runs can be exported.", progress: null });
      return;
    }
    setExportState({ loading: true, error: null, progress: `Fetching ${completedIds.length} report${completedIds.length === 1 ? "" : "s"}…` });
    try {
      // Fetch only selected IDs — reuse existing report JSON APIs, no server workbook generation
      const rawReports = (await fetchReports(completedIds)) as Report[];
      // Validate shape
      if (rawReports.length !== completedIds.length) throw new Error("Failed to fetch all reports.");
      for (const rep of rawReports) {
        if (!rep || typeof (rep as Report).runId !== "string") throw new Error("Invalid report data received.");
        if ((rep as Report).status !== "completed") throw new Error(`Run ${(rep as Report).runId} is not completed.`);
      }
      setExportState({ loading: true, error: null, progress: `Fetching machine specs…` });
      let hostInfo: HostInfo | null = null;
      try {
        hostInfo = await fetchHostInfo();
      } catch {
        // Host info is best-effort; workbook will show unavailable note
        hostInfo = null;
      }
      setExportState({ loading: true, error: null, progress: `Building workbook for ${rawReports.length} run${rawReports.length === 1 ? "" : "s"}…` });
      // Lazy import XLSX generation to keep modal responsive; use browser-only generation
      const { buildWorkbook, workbookToArrayBuffer, generateFilename } = await import("@/lib/excel");
      const wb = buildWorkbook({ reports: rawReports as Report[], hostInfo });
      const buffer = workbookToArrayBuffer(wb);
      const filename = generateFilename(rawReports.length);
      const blob = new Blob([buffer], { type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = filename;
      a.style.display = "none";
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
      setExportState({ loading: false, error: null, progress: `Downloaded ${filename}` });
      // Keep modal open briefly to show success, then close
      setTimeout(() => {
        setShowExport(false);
        setExportState({ loading: false, error: null, progress: null });
      }, 1200);
    } catch (e) {
      setExportState({ loading: false, error: (e as Error).message, progress: null });
    }
  };

  if (error) {
    return (
      <NutanixCallout variant="error" role="alert">
        <p>
          <strong>Couldn&apos;t load runs.</strong> {error}
        </p>
        <NutanixButton variant="secondary" onClick={() => load()}>
          Retry
        </NutanixButton>
      </NutanixCallout>
    );
  }

  if (runs === null) {
    return (
      <p className="status" role="status">
        <span className="spinner" aria-hidden="true" /> Loading runs…
      </p>
    );
  }

  if (runs.length === 0) {
    return (
      <NutanixCallout variant="info" role="status">
        <p>
          <strong>No runs yet.</strong> Configure a benchmark on the <a href="/">Configure</a> page to create one.
        </p>
      </NutanixCallout>
    );
  }

  const activeCount = runs.filter((r) => isActiveRun(r.status)).length;
  const completedCount = runs.filter((r) => r.status === "completed").length;

  return (
    <div className="stack">
      <div className="export-bar">
        <p className="help">
          {runs.length} run{runs.length !== 1 ? "s" : ""} — {activeCount} active, {runs.length - activeCount} finished.
          {hasActive ? " Updating every few seconds." : ""}
        </p>
        <NutanixButton
          variant="primary"
          onClick={() => {
            setExportState({ loading: false, error: null, progress: null });
            setShowExport(true);
          }}
          disabled={completedCount === 0}
          title={completedCount === 0 ? "No completed runs to export" : `Export ${completedCount} completed run${completedCount === 1 ? "" : "s"} to Excel`}
        >
          Get Excel
        </NutanixButton>
      </div>
      {completedCount === 0 && <p className="help">Export requires at least one completed run. Run a benchmark to completion to enable Excel export.</p>}

      <div className="runs-list" role="list">
        {runs.map((run) => {
          const term = isTerminal(run.status);
          const pct = run.progress && run.progress.total > 0 ? Math.round((run.progress.done / run.progress.total) * 100) : null;
          const datasetLabel = run.datasetId ? datasetNames[run.datasetId] ?? run.datasetId : null;
          const copyId = async () => {
            try {
              await navigator.clipboard.writeText(run.runId);
            } catch {}
          };
          return (
            <div key={run.runId} className="run-card" role="listitem">
              <div className="run-head">
                <code className="run-id" title={run.runId} style={{ wordBreak: "break-all", overflowWrap: "anywhere" }}>
                  {run.runId}
                </code>
                <NutanixButton variant="ghost" size="sm" onClick={copyId} aria-label="Copy run ID" title={run.runId}>
                  Copy
                </NutanixButton>
                <NutanixBadge variant={run.status === "completed" ? "success" : run.status === "failed" || run.status === "cancelled" ? "danger" : "info"} className={STATUS_CLASS[run.status] ?? ""}>{STATUS_LABEL[run.status] ?? run.status}</NutanixBadge>
                <span className="option-meta" title={run.createdAt}>{relativeTime(run.createdAt)}</span>
                <span className="spacer" />
                <button
                  type="button"
                  className="link-button"
                  onClick={() => setExpanded((e) => (e === run.runId ? null : run.runId))}
                  aria-expanded={expanded === run.runId}
                >
                  {expanded === run.runId ? "Hide" : "Details"}
                </button>
                {!term && (
                  <NutanixButton
                    variant="secondary"
                    size="sm"
                    disabled={busyCancel === run.runId}
                    onClick={() => onCancel(run.runId)}
                  >
                    {busyCancel === run.runId ? "Cancelling…" : "Cancel"}
                  </NutanixButton>
                )}
              </div>

              {datasetLabel && (
                <div className="run-dataset">
                  <span className="help" style={{ fontWeight: 600 }}>Dataset:</span> <span className="run-dataset-name" title={run.datasetId}>{datasetLabel}</span>
                  {run.datasetId && datasetLabel !== run.datasetId && <span className="option-meta"> ({run.datasetId})</span>}
                </div>
              )}

              <div className="run-meta">
                <span className="option-meta" title={run.createdAt}>Created {formatTime(run.createdAt)}</span>
                {run.startedAt && <span className="option-meta" title={run.startedAt}>Started {formatTime(run.startedAt)}</span>}
                {run.finishedAt && <span className="option-meta" title={run.finishedAt}>Finished {formatTime(run.finishedAt)}</span>}
                {run.error && !term && <span className="error-text">{run.error}</span>}
              </div>

              {run.progress && (
                <div className="dataset-progress" aria-label={`Progress: ${run.progress.stage}`}>
                  <span className="help">
                    {run.progress.stage} — {run.progress.done} / {run.progress.total}
                    {pct !== null ? ` (${pct}%)` : ""}
                  </span>
                  {pct !== null && <progress value={pct} max={100} />}
                </div>
              )}

              {run.error && term && <p className="error-text" role="alert">{run.error}</p>}

              {expanded === run.runId && (
                <RunDetail run={run} datasetLabel={datasetLabel} onRefresh={async () => {
                  try {
                    const d = await fetchRun(run.runId);
                    setRuns((prev) => (prev ? prev.map((r) => (r.runId === d.runId ? { ...r, ...d } : r)) : prev));
                  } catch {}
                }} />
              )}
            </div>
          );
        })}
      </div>
      {showExport && (
        <ExcelExportModal
          runs={runs}
          selectedIds={selectedIds}
          onSelectionChange={setSelectedIds}
          onClose={() => {
            if (!exportState.loading) {
              setShowExport(false);
              setExportState({ loading: false, error: null, progress: null });
            }
          }}
          onExport={handleExport}
          exportState={exportState}
        />
      )}
    </div>
  );
}

function RunDetail({ run, datasetLabel, onRefresh }: { run: RunView; datasetLabel?: string | null; onRefresh: () => void }) {
  const [report, setReport] = useState<string | null>(null);
  const [reportErr, setReportErr] = useState<string | null>(null);

  useEffect(() => {
    if (run.status !== "completed") return;
    let cancelled = false;
    import("@/lib/api").then(({ fetchReport }) =>
      fetchReport(run.runId)
        .then((r) => !cancelled &&       setReport(JSON.stringify(r, null, 2)))
        .catch((e: Error) => !cancelled && setReportErr(e.message)),
    );
    return () => {
      cancelled = true;
    };
  }, [run.runId, run.status]);

  return (
    <div className="run-detail">
      <dl className="details">
        <dt>Run ID</dt>
        <dd>
          <code style={{ wordBreak: "break-all", overflowWrap: "anywhere" }}>{run.runId}</code>
        </dd>
        {datasetLabel && (
          <>
            <dt>Dataset</dt>
            <dd title={run.datasetId}>{datasetLabel} {run.datasetId && datasetLabel !== run.datasetId ? `(${run.datasetId})` : ""}</dd>
          </>
        )}
        <dt>Status</dt>
        <dd>{run.status}</dd>
        {run.progress && (
          <>
            <dt>Stage</dt>
            <dd>
              {run.progress.stage} {run.progress.done}/{run.progress.total}
            </dd>
          </>
        )}
        {run.error && (
          <>
            <dt>Error</dt>
            <dd>{run.error}</dd>
          </>
        )}
      </dl>
      <div className="actions" style={{ borderTop: "none", marginTop: 12, paddingTop: 0 }}>
        <NutanixButton variant="secondary" onClick={onRefresh}>
          Refresh
        </NutanixButton>
        {run.status === "completed" && report && (
          <details className="advanced" style={{ flex: 1 }}>
            <summary>Report</summary>
            <pre className="code-block">{report}</pre>
          </details>
        )}
        {reportErr && <p className="error-text">{reportErr}</p>}
      </div>
    </div>
  );
}
