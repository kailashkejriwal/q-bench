"use client";
import { useEffect, useRef, useState } from "react";
import type { Report, RunView } from "@/lib/types";
import { formatBytes } from "@/lib/bytes";
import { formatTimelineDate, formatDurationMs } from "@/lib/formatDate";
import { NutanixBadge, NutanixButton, NutanixCallout } from "@/components/ui/NutanixComponents";

function isTerminal(s: string) {
  return s === "completed" || s === "failed" || s === "cancelled";
}

function workloadLabel(r: Report | null, run: RunView): string {
  if (r?.resolved) return `${r.resolved.queryType} · ${r.resolved.filterMode}`;
  const parts = [run.queryType, run.filterMode].filter(Boolean);
  return parts.join(" · ") || "Unavailable";
}

function safe(n: unknown): number | null {
  return typeof n === "number" && Number.isFinite(n) ? n : null;
}

export function RunDetailsModal({
  run,
  datasetLabel,
  report,
  reportErr,
  onClose,
  onRefresh,
  triggerRef,
}: {
  run: RunView;
  datasetLabel?: string | null;
  report: Report | null;
  reportErr: string | null;
  onClose: () => void;
  onRefresh: () => void;
  triggerRef?: React.MutableRefObject<HTMLElement | null>;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const closeBtnRef = useRef<HTMLButtonElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);
  const [showLogs, setShowLogs] = useState(false);

  useEffect(() => {
    prevFocus.current = document.activeElement as HTMLElement | null;
    // Also try triggerRef for more reliable restore
    const trigger = triggerRef?.current ?? null;
    closeBtnRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        onClose();
      }
      if (e.key === "Tab" && dialogRef.current) {
        const focusable = dialogRef.current.querySelectorAll<HTMLElement>(
          'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
        );
        if (focusable.length === 0) return;
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener("keydown", onKey);
    // prevent background scroll
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prevOverflow;
      // restore focus to trigger if available else previous
      const toFocus = (triggerRef?.current ?? prevFocus.current) as HTMLElement | null;
      if (toFocus && typeof toFocus.focus === "function") {
        toFocus.focus();
      }
    };
  }, [onClose, triggerRef]);

  const term = isTerminal(run.status);
  const duration = formatDurationMs(run.startedAt, run.finishedAt);

  // Headline metrics
  const tiles: Array<{ label: string; value: string; hint?: string }> = [];
  if (report?.benchmark) {
    const qps = safe(report.benchmark.throughputQps);
    if (qps !== null) tiles.push({ label: "Throughput", value: `${qps.toFixed(1)} QPS` });
    const p95 = safe(report.benchmark.latency?.p95Ms);
    if (p95 !== null) tiles.push({ label: "p95 latency", value: `${p95.toFixed(2)} ms` });
    const p99 = safe(report.benchmark.latency?.p99Ms);
    if (p99 !== null) tiles.push({ label: "p99 latency", value: `${p99.toFixed(2)} ms` });
    const dur = safe(report.benchmark.durationSeconds);
    if (dur !== null) tiles.push({ label: "Benchmark duration", value: `${dur.toFixed(1)} s` });
    if (typeof report.benchmark.queries === "number")
      tiles.push({ label: "Completed queries", value: String(report.benchmark.queries) });
    if (typeof report.benchmark.errors === "number" && report.benchmark.errors > 0)
      tiles.push({ label: "Failed queries", value: String(report.benchmark.errors) });
  }
  if (report?.resources) {
    const cpu = safe(report.resources.qdrantPeakCpuPercent);
    if (cpu !== null) tiles.push({ label: "Peak Qdrant CPU", value: `${cpu.toFixed(1)}%` });
    const mem = report.resources.qdrantPeakMemoryBytes;
    if (typeof mem === "number" && Number.isFinite(mem)) tiles.push({ label: "Peak Qdrant RAM", value: formatBytes(mem) });
  }
  if (report?.ingest) {
    tiles.push({ label: "Ingested points", value: String(report.ingest.points) });
  }

  return (
    <div className="modal-overlay" onClick={onClose} data-testid="run-details-overlay">
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="run-details-title"
        className="modal run-details-modal"
        onClick={(e) => e.stopPropagation()}
      >
        <div
          className="modal-header run-details-header"
          style={{ borderTop: "4px solid var(--primary)", background: "linear-gradient(90deg, #0f1e2e 0%, #0364b8 100%)", color: "white", position: "sticky", top: 0, zIndex: 1 }}
        >
          <div>
            <h2 id="run-details-title" style={{ color: "white", margin: 0 }}>
              Run details
            </h2>
            <code style={{ color: "rgba(255,255,255,0.9)", fontSize: "0.75rem", wordBreak: "break-all" }}>{run.runId}</code>
            <div style={{ marginTop: 6 }}>
              <NutanixBadge variant={run.status === "completed" ? "success" : run.status === "failed" || run.status === "cancelled" ? "danger" : "info"}>
                {run.status}
              </NutanixBadge>
            </div>
          </div>
          <button ref={closeBtnRef} type="button" className="button ghost" onClick={onClose} aria-label="Close run details" style={{ color: "white" }}>
            ×
          </button>
        </div>

        <div className="modal-body run-details-body" style={{ overflowY: "auto", padding: "16px 20px", display: "flex", flexDirection: "column", gap: 16 }}>
          {/* Overview */}
          <section aria-labelledby="details-overview">
            <h3 id="details-overview" className="run-details-section-title">Overview</h3>
            <dl className="details run-details-dl">
              <dt>Run ID</dt>
              <dd>
                <code style={{ wordBreak: "break-all" }}>{run.runId}</code>
              </dd>
              <dt>Status</dt>
              <dd>{run.status}</dd>
              <dt>Dataset</dt>
              <dd title={run.datasetId}>{datasetLabel ?? run.datasetId ?? "Unavailable"}</dd>
              <dt>Workload</dt>
              <dd>{workloadLabel(report, run)}</dd>
              {report?.dataset?.vectors?.[0]?.dimensions != null && (
                <>
                  <dt>Vector dimension</dt>
                  <dd>{String(report.dataset.vectors[0].dimensions)}</dd>
                </>
              )}
              {report?.resolved?.queryType && (
                <>
                  <dt>Query type</dt>
                  <dd>{report.resolved.queryType}</dd>
                </>
              )}
              {report?.resolved?.filterMode && (
                <>
                  <dt>Filters</dt>
                  <dd>{report.resolved.filterMode}</dd>
                </>
              )}
              {report?.dataset?.vectors?.[0]?.distance && (
                <>
                  <dt>Distance</dt>
                  <dd>{report.dataset.vectors[0].distance}</dd>
                </>
              )}
            </dl>
          </section>

          {/* Headline metrics */}
          {tiles.length > 0 && (
            <section aria-labelledby="details-metrics">
              <h3 id="details-metrics" className="run-details-section-title">Performance</h3>
              <div className="run-details-metrics">
                {tiles.map((t) => (
                  <div key={t.label} className="metric-tile">
                    <div className="metric-label">{t.label}</div>
                    <div className="metric-value">{t.value}</div>
                    {t.hint && <div className="option-meta">{t.hint}</div>}
                  </div>
                ))}
              </div>
            </section>
          )}

          {/* Timeline */}
          <section aria-labelledby="details-timeline">
            <h3 id="details-timeline" className="run-details-section-title">Timeline</h3>
            <dl className="details run-details-dl">
              <dt>Created</dt>
              <dd title={run.createdAt}>{formatTimelineDate(run.createdAt, "Unavailable")}</dd>
              <dt>Started</dt>
              <dd title={run.startedAt ?? undefined}>{run.startedAt ? formatTimelineDate(run.startedAt, "Unavailable") : "Not started"}</dd>
              <dt>Finished</dt>
              <dd title={run.finishedAt ?? undefined}>{run.finishedAt ? formatTimelineDate(run.finishedAt, "Unavailable") : term ? "Unavailable" : "Running…"}</dd>
              {duration && (
                <>
                  <dt>Duration</dt>
                  <dd>{duration}</dd>
                </>
              )}
            </dl>
          </section>

          {/* Reliability */}
          {(report?.benchmark || report?.accuracy || reportErr) && (
            <section aria-labelledby="details-reliability">
              <h3 id="details-reliability" className="run-details-section-title">Reliability and query outcomes</h3>
              {report?.benchmark ? (
                <dl className="details run-details-dl">
                  <dt>Submitted queries</dt>
                  <dd>{typeof report.benchmark.queries === "number" ? String(report.benchmark.queries) : "Unavailable"}</dd>
                  <dt>Completed queries</dt>
                  <dd>{typeof report.benchmark.queries === "number" ? String(report.benchmark.queries - (report.benchmark.errors ?? 0)) : "Unavailable"}</dd>
                  <dt>Failed queries</dt>
                  <dd>{typeof report.benchmark.errors === "number" ? String(report.benchmark.errors) : "Unavailable"}</dd>
                  <dt>Error rate</dt>
                  <dd>
                    {typeof report.benchmark.queries === "number" && report.benchmark.queries > 0 && typeof report.benchmark.errors === "number"
                      ? `${((report.benchmark.errors / report.benchmark.queries) * 100).toFixed(2)}%`
                      : "Unavailable"}
                  </dd>
                  {report.accuracy?.available === false && report.accuracy.reason && (
                    <>
                      <dt>Accuracy</dt>
                      <dd>{report.accuracy.reason}</dd>
                    </>
                  )}
                  {report.accuracy?.available && typeof report.accuracy.meanRecall === "number" && (
                    <>
                      <dt>Mean recall</dt>
                      <dd>{report.accuracy.meanRecall.toFixed(4)}</dd>
                    </>
                  )}
                </dl>
              ) : (
                <p className="help">Unavailable</p>
              )}
              {reportErr && <p className="error-text">{reportErr}</p>}
            </section>
          )}

          {/* Resources */}
          <section aria-labelledby="details-resources">
            <h3 id="details-resources" className="run-details-section-title">Resource measurements</h3>
            {report?.resources ? (
              <div className="run-details-resources">
                <div>
                  <h4>Qdrant</h4>
                  <dl className="details run-details-dl">
                    <dt>Peak CPU</dt>
                    <dd>{safe(report.resources.qdrantPeakCpuPercent) !== null ? `${safe(report.resources.qdrantPeakCpuPercent)!.toFixed(1)}%` : "Unavailable"}</dd>
                    <dt>Peak memory</dt>
                    <dd>{typeof report.resources.qdrantPeakMemoryBytes === "number" ? formatBytes(report.resources.qdrantPeakMemoryBytes) : "Unavailable"}</dd>
                    <dt>Storage</dt>
                    <dd>{typeof report.resources.qdrantStorageBytes === "number" ? formatBytes(report.resources.qdrantStorageBytes) : "Unavailable"}</dd>
                  </dl>
                </div>
                <div>
                  <h4>Host</h4>
                  <dl className="details run-details-dl">
                    <dt>Peak CPU</dt>
                    <dd>{safe(report.resources.hostPeakCpuPercent) !== null ? `${safe(report.resources.hostPeakCpuPercent)!.toFixed(1)}%` : "Unavailable"}</dd>
                    <dt>Peak memory</dt>
                    <dd>{typeof report.resources.hostPeakMemoryBytes === "number" ? formatBytes(report.resources.hostPeakMemoryBytes) : "Unavailable"}</dd>
                  </dl>
                </div>
                <div>
                  <h4>Load generator</h4>
                  <dl className="details run-details-dl">
                    <dt>Peak CPU</dt>
                    <dd>{safe(report.resources.loadGeneratorPeakCpuPercent) !== null ? `${safe(report.resources.loadGeneratorPeakCpuPercent)!.toFixed(1)}%` : "Unavailable"}</dd>
                    <dt>Max RSS</dt>
                    <dd>{typeof report.resources.loadGeneratorMaxRssBytes === "number" ? formatBytes(report.resources.loadGeneratorMaxRssBytes) : "Unavailable"}</dd>
                  </dl>
                </div>
              </div>
            ) : (
              <p className="help">{run.status === "completed" ? "Unavailable" : "Not available while run is active"}</p>
            )}
          </section>

          {/* Configuration */}
          {(report?.config || report?.qdrantVersion || report?.qdrantImage) && (
            <section aria-labelledby="details-config">
              <h3 id="details-config" className="run-details-section-title">Configuration and environment</h3>
              <dl className="details run-details-dl">
                {report.qdrantVersion && (
                  <>
                    <dt>Qdrant version</dt>
                    <dd>{report.qdrantVersion}</dd>
                  </>
                )}
                {report.qdrantImage && (
                  <>
                    <dt>Qdrant image</dt>
                    <dd style={{ wordBreak: "break-all" }}>{report.qdrantImage}</dd>
                  </>
                )}
                {report.executionMode && (
                  <>
                    <dt>Execution mode</dt>
                    <dd>{report.executionMode}</dd>
                  </>
                )}
                {report.resolved?.deploymentMode && (
                  <>
                    <dt>Deployment mode</dt>
                    <dd>{report.resolved.deploymentMode}</dd>
                  </>
                )}
                {report.resolved?.quantization?.technique && (
                  <>
                    <dt>Quantization</dt>
                    <dd>{report.resolved.quantization.technique}</dd>
                  </>
                )}
                {report.specVersion && (
                  <>
                    <dt>Spec version</dt>
                    <dd>{report.specVersion}</dd>
                  </>
                )}
              </dl>
              {report.resolved && (
                <details className="advanced" style={{ marginTop: 8 }}>
                  <summary>Effective parameters</summary>
                  <dl className="details run-details-dl" style={{ marginTop: 8 }}>
                    {Object.entries(report.resolved.index ?? {}).map(([k, v]) => (
                      <span key={`idx-${k}`} style={{ display: "contents" }}>
                        <dt>{k}</dt>
                        <dd style={{ wordBreak: "break-all" }}>{String(v) === "" ? "Unavailable" : String(v)}</dd>
                      </span>
                    ))}
                    {Object.entries(report.resolved.query ?? {}).map(([k, v]) => (
                      <span key={`qry-${k}`} style={{ display: "contents" }}>
                        <dt>{k}</dt>
                        <dd style={{ wordBreak: "break-all" }}>{String(v) === "" ? "Unavailable" : String(v)}</dd>
                      </span>
                    ))}
                  </dl>
                </details>
              )}
              {report.environmentNotes?.length ? (
                <ul style={{ marginTop: 8 }}>
                  {report.environmentNotes.map((n, i) => (
                    <li key={i} style={{ wordBreak: "break-word" }}>
                      {n}
                    </li>
                  ))}
                </ul>
              ) : null}
            </section>
          )}

          {/* Logs */}
          <section aria-labelledby="details-logs">
            <h3 id="details-logs" className="run-details-section-title">Logs and activity</h3>
            {report ? (
              <>
                {(report.warnings.length > 0 || report.errors.length > 0) ? (
                  <>
                    <button type="button" className="link-button" onClick={() => setShowLogs((v) => !v)} aria-expanded={showLogs}>
                      {showLogs ? "Hide logs" : `Show logs (${report.warnings.length + report.errors.length})`}
                    </button>
                    {showLogs && (
                      <div className="run-details-logs" style={{ maxHeight: 240, overflowY: "auto", border: "1px solid var(--border)", borderRadius: "var(--radius)", padding: 8, marginTop: 8 }}>
                        {report.warnings.map((w, i) => (
                          <div key={`w-${i}`} style={{ fontSize: "0.8125rem", padding: "4px 0", borderBottom: "1px solid var(--border)" }}>
                            <span style={{ fontWeight: 600 }}>warning</span>: <span style={{ wordBreak: "break-word" }}>{w}</span>
                          </div>
                        ))}
                        {report.errors.map((e, i) => (
                          <div key={`e-${i}`} style={{ fontSize: "0.8125rem", padding: "4px 0", color: "var(--error)" }}>
                            <span style={{ fontWeight: 600 }}>error</span>: <span style={{ wordBreak: "break-word" }}>{e}</span>
                          </div>
                        ))}
                      </div>
                    )}
                  </>
                ) : (
                  <p className="help">No warnings or errors reported.</p>
                )}
                {report.timeSeries?.length ? (
                  <p className="option-meta" style={{ marginTop: 8 }}>
                    {report.timeSeries.length} resource sample{report.timeSeries.length !== 1 ? "s" : ""} recorded
                  </p>
                ) : null}
              </>
            ) : (
              <p className="help">{term ? "Unavailable" : "Logs will appear after completion"}</p>
            )}
          </section>

          <div className="modal-actions" style={{ borderTop: "1px solid var(--border)", marginTop: 8 }}>
            <NutanixButton variant="secondary" onClick={onRefresh}>
              Refresh
            </NutanixButton>
            <div className="spacer" />
            <NutanixButton variant="secondary" onClick={onClose}>
              Close
            </NutanixButton>
          </div>
        </div>
      </div>
    </div>
  );
}
