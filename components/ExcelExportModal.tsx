"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import type { RunStatus, RunView } from "@/lib/types";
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

function isCompleted(s: RunStatus) {
  return s === "completed";
}

function formatTime(iso?: string) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString();
}

export interface ExcelExportModalProps {
  runs: RunView[];
  selectedIds: Set<string>;
  onSelectionChange: (next: Set<string>) => void;
  onClose: () => void;
  onExport: (ids: string[]) => Promise<void>;
  exportState: { loading: boolean; error: string | null; progress: string | null };
}

const PAGE_SIZE = 10;

export function ExcelExportModal({ runs, selectedIds, onSelectionChange, onClose, onExport, exportState }: ExcelExportModalProps) {
  const [statusFilter, setStatusFilter] = useState<RunStatus | "all">("all");
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const dialogRef = useRef<HTMLDivElement>(null);
  const closeBtnRef = useRef<HTMLButtonElement>(null);

  // Focus management: focus close button on open, trap, ESC, restore
  const prevFocus = useRef<HTMLElement | null>(null);
  useEffect(() => {
    prevFocus.current = document.activeElement as HTMLElement | null;
    closeBtnRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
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
    return () => {
      document.removeEventListener("keydown", onKey);
      prevFocus.current?.focus();
    };
  }, [onClose]);

  const filtered = useMemo(() => {
    return runs.filter((r) => {
      if (statusFilter !== "all" && r.status !== statusFilter) return false;
      if (search) {
        const q = search.toLowerCase();
        if (
          !r.runId.toLowerCase().includes(q) &&
          !(r.datasetId ?? "").toLowerCase().includes(q) &&
          !(r.queryType ?? "").toLowerCase().includes(q)
        )
          return false;
      }
      return true;
    });
  }, [runs, statusFilter, search]);

  useEffect(() => setPage(1), [statusFilter, search]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const paged = filtered.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE);

  const completedVisible = paged.filter((r) => isCompleted(r.status));
  const allVisibleCompletedSelected = completedVisible.length > 0 && completedVisible.every((r) => selectedIds.has(r.runId));

  const toggleOne = (id: string, checked: boolean) => {
    const next = new Set(selectedIds);
    if (checked) next.add(id);
    else next.delete(id);
    onSelectionChange(next);
  };

  const toggleAllVisible = (checked: boolean) => {
    const next = new Set(selectedIds);
    for (const r of completedVisible) {
      if (checked) next.add(r.runId);
      else next.delete(r.runId);
    }
    onSelectionChange(next);
  };

  const selectedCount = selectedIds.size;
  const completedSelectedCount = [...selectedIds].filter((id) => runs.find((r) => r.runId === id)?.status === "completed").length;
  const hasSelectable = runs.some((r) => isCompleted(r.status));

  return (
    <div className="modal-overlay" onClick={onClose} data-testid="excel-modal-overlay">
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="excel-modal-title"
        className="modal"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="modal-header" style={{ borderTop: "4px solid var(--primary)", background: "linear-gradient(90deg, #0f1e2e 0%, #0364b8 100%)", color: "white" }}>
          <h2 id="excel-modal-title" style={{ color: "white" }}>Export runs to Excel</h2>
          <button ref={closeBtnRef} type="button" className="button ghost" onClick={onClose} aria-label="Close dialog" style={{ color: "white" }}>
            ×
          </button>
        </div>

        <p className="help" style={{ padding: "8px 20px 0" }}>Select completed runs to export. One workbook with a Runs Summary sheet and detail sheets per run. Only selected completed runs are fetched.</p>

        {!hasSelectable && (
          <NutanixCallout variant="warning" role="alert" style={{ margin: "12px 20px 0" }}>
            <p>No completed runs available to export. Completed runs appear once scoring finishes.</p>
          </NutanixCallout>
        )}

        <div className="modal-filters">
          <label>
            Status
            <select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value as typeof statusFilter)} aria-label="Filter by status">
              <option value="all">All statuses</option>
              <option value="completed">Completed only</option>
              <option value="queued">Queued</option>
              <option value="preparing">Preparing</option>
              <option value="starting_qdrant">Starting Qdrant</option>
              <option value="ingesting">Ingesting</option>
              <option value="warming_up">Warming up</option>
              <option value="benchmarking">Benchmarking</option>
              <option value="scoring">Scoring</option>
              <option value="failed">Failed</option>
              <option value="cancelled">Cancelled</option>
            </select>
          </label>
          <label>
            Search
            <input
              type="text"
              placeholder="Run ID, dataset, query type"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              aria-label="Search runs"
            />
          </label>
        </div>

        <div className="modal-select-all">
          <label className="checkbox">
            <input
              type="checkbox"
              checked={allVisibleCompletedSelected}
              disabled={completedVisible.length === 0}
              onChange={(e) => toggleAllVisible(e.target.checked)}
              aria-label="Select all completed runs on this page"
            />
            Select all on page ({completedVisible.length} completed)
          </label>
          <span className="option-meta" aria-live="polite">
            {selectedCount} selected{selectedCount !== completedSelectedCount ? ` (${completedSelectedCount} completed)` : ""} — persists across filter/paging
          </span>
        </div>

        <div className="modal-list" role="group" aria-label="Runs">
          {paged.length === 0 ? (
            <p className="help">No runs match the current filter.</p>
          ) : (
            paged.map((run) => {
              const completed = isCompleted(run.status);
              const checked = selectedIds.has(run.runId);
              return (
                <label key={run.runId} className={`modal-row ${!completed ? "unavailable" : ""}`}>
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={!completed}
                    onChange={(e) => toggleOne(run.runId, e.target.checked)}
                    aria-label={`Select ${run.runId} — ${STATUS_LABEL[run.status] ?? run.status}`}
                  />
                  <code className="run-id">{run.runId.slice(0, 24)}…</code>
                  <NutanixBadge variant={completed ? "success" : run.status === "failed" || run.status === "cancelled" ? "danger" : "info"} className={completed ? "status-ready" : run.status === "failed" || run.status === "cancelled" ? "status-failed" : "status-queued"}>
                    {STATUS_LABEL[run.status] ?? run.status}
                  </NutanixBadge>
                  <span className="option-meta">{run.datasetId ?? "—"}</span>
                  <span className="option-meta">{run.queryType ?? "—"}</span>
                  <span className="option-meta">{formatTime(run.finishedAt ?? run.createdAt)}</span>
                  {!completed && <span className="error-text">Only completed runs can be exported</span>}
                </label>
              );
            })
          )}
        </div>

        <div className="modal-pagination">
          <NutanixButton variant="secondary" disabled={page <= 1} onClick={() => setPage((p) => Math.max(1, p - 1))}>
            Previous
          </NutanixButton>
          <span className="option-meta">
            Page {page} of {totalPages} — {filtered.length} run{filtered.length !== 1 ? "s" : ""}
          </span>
          <NutanixButton variant="secondary" disabled={page >= totalPages} onClick={() => setPage((p) => Math.min(totalPages, p + 1))}>
            Next
          </NutanixButton>
        </div>

        {exportState.error && (
          <NutanixCallout variant="error" role="alert">
            <p>
              <strong>Export failed.</strong> {exportState.error}
            </p>
          </NutanixCallout>
        )}
        {exportState.progress && !exportState.error && (
          <NutanixCallout variant="info" role="status">
            <p>
              <span className="spinner" aria-hidden="true" /> {exportState.progress}
            </p>
          </NutanixCallout>
        )}

        <div className="modal-actions">
          <NutanixButton variant="secondary" onClick={onClose} disabled={exportState.loading}>
            Cancel
          </NutanixButton>
          <div className="spacer" />
          {selectedCount === 0 && <span className="help">Select at least one completed run to export.</span>}
          <NutanixButton
            variant="primary"
            disabled={selectedCount === 0 || exportState.loading}
            onClick={() => onExport([...selectedIds])}
            aria-describedby={selectedCount === 0 ? "export-help" : undefined}
          >
            {exportState.loading ? "Exporting…" : `Export ${selectedCount} run${selectedCount !== 1 ? "s" : ""} to Excel`}
          </NutanixButton>
        </div>
        {selectedCount === 0 && (
          <p id="export-help" className="help">
            Select at least one completed run to enable export. Only completed runs are included.
          </p>
        )}
        {exportState.loading && <progress style={{ width: "100%" }} />}
      </div>
    </div>
  );
}
