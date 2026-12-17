"use client";

import { useCallback, useEffect, useState } from "react";
import { DatasetAvailability } from "@/components/DatasetAvailability";
import { DatasetCombobox, describeVectors } from "@/components/DatasetCombobox";
import { fetchDatasets } from "@/lib/api";
import { formatCount } from "@/lib/config";
import { datasetView, VIEW_LABEL, type DatasetStatusStore } from "@/lib/datasetStatus";
import type { Dataset } from "@/lib/types";
import type { StepProps } from "./types";

type LoadState = { status: "loading" } | { status: "error"; message: string } | { status: "ready"; datasets: Dataset[] };

interface Props extends StepProps {
  datasetStatus: DatasetStatusStore;
}

export function DatasetStep({ draft, update, errors, showErrors, datasetStatus }: Props) {
  const { queryType, filterMode } = draft;
  const [state, setState] = useState<LoadState>({ status: "loading" });
  const { ingest, statuses } = datasetStatus;

  const load = useCallback(() => {
    if (!queryType || !filterMode) return () => {};
    let cancelled = false;
    setState({ status: "loading" });
    fetchDatasets(queryType, filterMode)
      .then((datasets) => {
        if (cancelled) return;
        ingest(datasets);
        setState({ status: "ready", datasets });
      })
      .catch((e: Error) => !cancelled && setState({ status: "error", message: e.message }));
    return () => {
      cancelled = true;
    };
  }, [queryType, filterMode, ingest]);

  useEffect(() => load(), [load]);

  const error = showErrors ? errors.find((e) => e.field === "dataset")?.message : undefined;
  const availability = errors.find((e) => e.field === "datasetAvailability")?.message;
  const context = `${queryType} · ${filterMode === "filtered" ? "filtered" : "non-filtered"}`;

  if (state.status === "loading") {
    return (
      <p className="status" role="status" aria-live="polite">
        <span className="spinner" aria-hidden="true" /> Loading datasets compatible with {context}…
      </p>
    );
  }

  if (state.status === "error") {
    return (
      <div className="callout callout-error" role="alert">
        <p>
          <strong>Couldn&apos;t load the dataset catalog.</strong> {state.message}
        </p>
        <button type="button" className="button secondary" onClick={load}>
          Retry
        </button>
      </div>
    );
  }

  if (state.datasets.length === 0) {
    return (
      <div className="callout callout-warning" role="status">
        <p>
          <strong>No datasets support {context} workloads.</strong> Go back and change the query type or filtering mode.
        </p>
      </div>
    );
  }

  const selected = draft.dataset;
  const unavailableReason = (d: Dataset) => {
    const view = datasetView(statuses[d.id]);
    return view === "ready" ? null : `${VIEW_LABEL[view]} — download it below to select`;
  };
  return (
    <div className="stack">
      <p className="help">
        Showing {state.datasets.length} dataset{state.datasets.length === 1 ? "" : "s"} compatible with {context}.
      </p>
      <DatasetCombobox
        datasets={state.datasets}
        selectedId={selected?.id ?? null}
        onSelect={({ local: _local, ...dataset }) => update((d) => ({ ...d, dataset }))}
        invalid={!!error || !!availability}
        describedBy={error ? "dataset-error" : availability ? "dataset-availability-error" : undefined}
        unavailableReason={unavailableReason}
      />
      {error && (
        <p id="dataset-error" className="error-text" role="alert">
          {error}
        </p>
      )}
      {availability && (
        <p id="dataset-availability-error" className="callout callout-warning" role="status">
          {availability}
        </p>
      )}
      {selected && (
        <dl className="details" aria-label="Selected dataset details">
          <dt>Name</dt>
          <dd>{selected.name}</dd>
          {selected.description && (
            <>
              <dt>Description</dt>
              <dd>{selected.description}</dd>
            </>
          )}
          <dt>Vectors</dt>
          <dd>{formatCount(selected.vectorCount)} ({selected.vectorCount.toLocaleString()})</dd>
          <dt>Vector types</dt>
          <dd>{describeVectors(selected)}</dd>
          <dt>Filtering</dt>
          <dd>{selected.supportsFiltering ? "Supported" : "Not supported"}</dd>
          <dt>Payload fields</dt>
          <dd>{selected.payloadFields.length ? selected.payloadFields.map((f) => `${f.name} (${f.type})`).join(", ") : "None"}</dd>
        </dl>
      )}
      <DatasetAvailability datasets={state.datasets} store={datasetStatus} />
    </div>
  );
}
