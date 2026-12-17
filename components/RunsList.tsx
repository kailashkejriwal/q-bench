"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { cancelRun, fetchDataset, fetchHostInfo, fetchReports, fetchRun, fetchRuns } from "@/lib/api";
import type { Dataset, HostInfo, Report, RunStatus, RunView } from "@/lib/types";
import { ExcelExportModal } from "./ExcelExportModal";
import { RunCard } from "./RunCard";
import { RunDetailsModal } from "./RunDetailsModal";
import { sortRuns } from "@/lib/sortRuns";
import { NutanixButton, NutanixCallout } from "@/components/ui/NutanixComponents";

function isTerminal(s: RunStatus) {
  return s === "completed" || s === "failed" || s === "cancelled";
}
function isActiveRun(s: RunStatus) {
  return !isTerminal(s);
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
  const [busyCancel, setBusyCancel] = useState<string | null>(null);
  const [showExport, setShowExport] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [exportState, setExportState] = useState<{ loading: boolean; error: string | null; progress: string | null }>({
    loading: false,
    error: null,
    progress: null,
  });

  // Modal state
  const [detailsRunId, setDetailsRunId] = useState<string | null>(null);
  const [report, setReport] = useState<Report | null>(null);
  const [reportErr, setReportErr] = useState<string | null>(null);
  const detailsTriggerRef = useRef<HTMLElement | null>(null);
  const detailsButtonRefs = useRef<Record<string, HTMLButtonElement | null>>({});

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

  // Keep latest runs in a ref so polling effects don't recreate on every list update (prevents modal blink).
  const runsRef = useRef<RunView[] | null>(null);
  useEffect(() => {
    runsRef.current = runs;
  }, [runs]);

  // When modal is open, poll the selected run for live progress. Only re-create when the modal target changes,
  // not on every background list poll — otherwise the modal content remounts and appears to blink.
  useEffect(() => {
    if (!detailsRunId) return;
    // First check current status from ref; don't start polling if already terminal (avoids needless interval).
    const initial = runsRef.current?.find((r) => r.runId === detailsRunId);
    if (initial && isTerminal(initial.status)) return;
    const t = setInterval(async () => {
      try {
        const detail = await fetchRun(detailsRunId);
        setRuns((prev) => (prev ? prev.map((r) => (r.runId === detail.runId ? { ...r, ...detail } : r)) : prev));
        // If it just became terminal, stop polling and let the report effect handle fetching.
        if (isTerminal(detail.status)) clearInterval(t);
      } catch {}
    }, 2000);
    return () => clearInterval(t);
  }, [detailsRunId]);

  // Fetch report once when the modal opens (not on every background poll). Clearing report on every
  // `runs` change caused the modal to flash empty every 2.5–10s.
  useEffect(() => {
    if (!detailsRunId) {
      setReport(null);
      setReportErr(null);
      return;
    }
    const run = runsRef.current?.find((r) => r.runId === detailsRunId);
    if (run && run.status !== "completed") {
      setReport(null);
      setReportErr(null);
      return;
    }
    let cancelled = false;
    setReport(null);
    setReportErr(null);
    import("@/lib/api").then(({ fetchReport }) =>
      fetchReport(detailsRunId)
        .then((r) => {
          if (!cancelled) setReport(r as Report);
        })
        .catch((e: Error) => {
          if (cancelled) return;
          // Active/queued runs 404 on /report — not an error, just not ready yet.
          const msg = e.message ?? "";
          if (/404|not available|report not available/i.test(msg)) {
            setReport(null);
            setReportErr(null);
          } else {
            setReportErr(msg);
          }
        }),
    );
    return () => {
      cancelled = true;
    };
  }, [detailsRunId]);

  // If the run was active when the modal opened and later completes, fetch the report once without
  // clearing the already-rendered modal content.
  const selectedRunStatus = runs?.find((r) => r.runId === detailsRunId)?.status ?? null;
  useEffect(() => {
    if (!detailsRunId || selectedRunStatus !== "completed" || report) return;
    let cancelled = false;
    import("@/lib/api").then(({ fetchReport }) =>
      fetchReport(detailsRunId)
        .then((r) => {
          if (!cancelled) setReport(r as Report);
        })
        .catch((e: Error) => {
          if (!cancelled) setReportErr(e.message);
        }),
    );
    return () => {
      cancelled = true;
    };
  }, [selectedRunStatus, detailsRunId, report]);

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
    const completedIds = ids.filter((id) => runs?.find((r) => r.runId === id)?.status === "completed");
    if (completedIds.length === 0) {
      setExportState({ loading: false, error: "No completed runs selected. Only completed runs can be exported.", progress: null });
      return;
    }
    setExportState({ loading: true, error: null, progress: `Fetching ${completedIds.length} report${completedIds.length === 1 ? "" : "s"}…` });
    try {
      const rawReports = (await fetchReports(completedIds)) as Report[];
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
        hostInfo = null;
      }
      setExportState({ loading: true, error: null, progress: `Building workbook for ${rawReports.length} run${rawReports.length === 1 ? "" : "s"}…` });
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
      setTimeout(() => {
        setShowExport(false);
        setExportState({ loading: false, error: null, progress: null });
      }, 1200);
    } catch (e) {
      setExportState({ loading: false, error: (e as Error).message, progress: null });
    }
  };

  const sortedRuns = useMemo(() => (runs ? sortRuns(runs) : []), [runs]);
  const activeCount = runs ? runs.filter((r) => isActiveRun(r.status)).length : 0;
  const completedCount = runs ? runs.filter((r) => r.status === "completed").length : 0;
  const selectedRun = detailsRunId ? sortedRuns.find((r) => r.runId === detailsRunId) ?? null : null;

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

  const openDetails = (runId: string) => {
    detailsTriggerRef.current = detailsButtonRefs.current[runId] ?? null;
    setDetailsRunId(runId);
  };
  const closeDetails = () => setDetailsRunId(null);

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

      <div className="runs-grid" role="list" data-testid="runs-grid">
        {sortedRuns.map((run) => {
          const datasetLabel = run.datasetId ? datasetNames[run.datasetId] ?? run.datasetId : null;
          return (
            <RunCard
              key={run.runId}
              run={run}
              datasetLabel={datasetLabel}
              onDetails={() => openDetails(run.runId)}
              onCancel={onCancel}
              busyCancel={busyCancel}
              detailsBtnRef={(el) => {
                detailsButtonRefs.current[run.runId] = el;
              }}
            />
          );
        })}
      </div>

      {selectedRun && (
        <RunDetailsModal
          run={selectedRun}
          datasetLabel={selectedRun.datasetId ? datasetNames[selectedRun.datasetId] ?? selectedRun.datasetId : null}
          report={report}
          reportErr={reportErr}
          onClose={closeDetails}
          onRefresh={async () => {
            try {
              const d = await fetchRun(selectedRun.runId);
              setRuns((prev) => (prev ? prev.map((r) => (r.runId === d.runId ? { ...r, ...d } : r)) : prev));
              if (d.status === "completed") {
                const { fetchReport } = await import("@/lib/api");
                try {
                  const rep = (await fetchReport(d.runId)) as Report;
                  setReport(rep);
                  setReportErr(null);
                } catch (e) {
                  setReportErr((e as Error).message);
                }
              }
            } catch {}
          }}
          triggerRef={detailsTriggerRef}
        />
      )}

      {showExport && (
        <ExcelExportModal
          runs={sortedRuns}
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
