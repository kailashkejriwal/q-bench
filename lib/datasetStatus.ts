import { useCallback, useEffect, useRef, useState } from "react";
import { fetchDataset, startDatasetDownload } from "./api";
import { formatBytes } from "./config";
import type { Dataset, DatasetLocalStatus } from "./types";

/** The service has no dataset event stream, so progress comes from GET /datasets/{id}. */
export const pollTiming = { intervalMs: 1500, maxBackoffMs: 15000 };

export type DatasetView =
  | "ready"
  | "not_downloaded"
  | "interrupted"
  | "downloading"
  | "verifying"
  | "extracting"
  | "failed"
  | "unknown";

export function datasetView(local: DatasetLocalStatus | undefined): DatasetView {
  if (!local) return "unknown";
  switch (local.status) {
    case "ready":
      return "ready";
    case "failed":
      return "failed";
    case "not_downloaded":
      return local.error ? "interrupted" : "not_downloaded";
    case "downloading":
      if (local.phase === "verifying") return "verifying";
      if (local.phase === "extracting") return "extracting";
      return "downloading";
  }
}

export const VIEW_LABEL: Record<DatasetView, string> = {
  ready: "Ready",
  not_downloaded: "Not downloaded",
  interrupted: "Download interrupted",
  downloading: "Downloading",
  verifying: "Verifying checksum",
  extracting: "Extracting and checking files",
  failed: "Failed",
  unknown: "Status unknown",
};

export const isInProgress = (v: DatasetView) => v === "downloading" || v === "verifying" || v === "extracting";

/** Whole-number percentage, or null when the service hasn't reported a total (never estimated). */
export function downloadPercent(local: DatasetLocalStatus | undefined): number | null {
  if (!local || datasetView(local) !== "downloading" || !local.totalBytes || local.totalBytes <= 0) return null;
  const pct = Math.floor(((local.bytesDownloaded ?? 0) / local.totalBytes) * 100);
  return Math.min(100, Math.max(0, pct));
}

export function progressText(local: DatasetLocalStatus | undefined): string {
  const view = datasetView(local);
  if (view === "verifying") return "Download complete. Verifying the checksum…";
  if (view === "extracting") return "Checksum verified. Extracting and checking files…";
  if (view !== "downloading" || !local) return "";
  const done = formatBytes(local.bytesDownloaded ?? 0);
  const pct = downloadPercent(local);
  if (pct === null) return `${done} downloaded`;
  return `${done} of ${formatBytes(local.totalBytes!)} (${pct}%)`;
}

/** Why the selected dataset can't be used yet, or null when it is downloaded and verified. */
export function availabilityError(
  name: string,
  local: DatasetLocalStatus | undefined,
  requestError: string | undefined,
): string | null {
  const view = datasetView(local);
  if (view === "ready") return null;
  if (view === "unknown") {
    return requestError
      ? `Couldn't confirm that dataset "${name}" is available on the benchmark host: ${requestError} Open the Dataset step to retry.`
      : `Checking whether dataset "${name}" is available on the benchmark host…`;
  }
  if (isInProgress(view)) return `Dataset "${name}" is still being prepared (${VIEW_LABEL[view].toLowerCase()}). Run is available once it is verified.`;
  if (view === "failed") return `Dataset "${name}" failed to download or verify${local?.error ? `: ${local.error}` : "."} Retry the download in the Dataset step.`;
  return `Dataset "${name}" is not downloaded on the benchmark host. Download it in the Dataset step.`;
}

export interface DatasetStatusStore {
  statuses: Record<string, DatasetLocalStatus>;
  /** Failed download requests or status refreshes; the last known status is kept alongside. */
  requestErrors: Record<string, string>;
  starting: Record<string, boolean>;
  /** Record statuses that arrived with a dataset list. */
  ingest: (datasets: Dataset[]) => void;
  refresh: (id: string) => void;
  download: (id: string) => void;
}

/**
 * Tracks host availability for datasets. The service is the source of truth: statuses are only ever
 * taken from its responses, and in-progress downloads are re-polled until they settle.
 * `watch` limits which in-progress datasets are polled (e.g. only the selected one off the Dataset step).
 */
export function useDatasetStatuses(watch: (id: string) => boolean): DatasetStatusStore {
  const [statuses, setStatuses] = useState<Record<string, DatasetLocalStatus>>({});
  const [requestErrors, setRequestErrors] = useState<Record<string, string>>({});
  const [starting, setStarting] = useState<Record<string, boolean>>({});
  const startingRef = useRef(new Set<string>());
  const statusesRef = useRef(statuses);
  statusesRef.current = statuses;
  const backoff = useRef(pollTiming.intervalMs);
  const [tick, setTick] = useState(0);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const setError = useCallback((id: string, message: string | null) => {
    setRequestErrors((e) => {
      if (message === null) {
        if (!(id in e)) return e;
        const { [id]: _drop, ...rest } = e;
        return rest;
      }
      return { ...e, [id]: message };
    });
  }, []);

  const apply = useCallback(
    (d: Dataset) => {
      if (!mounted.current || !d.local) return;
      setStatuses((s) => ({ ...s, [d.id]: d.local! }));
      setError(d.id, null);
    },
    [setError],
  );

  const ingest = useCallback((datasets: Dataset[]) => {
    setStatuses((s) => {
      const next = { ...s };
      for (const d of datasets) if (d.local) next[d.id] = d.local;
      return next;
    });
  }, []);

  const refresh = useCallback(
    (id: string) => {
      fetchDataset(id)
        .then(apply)
        .catch((e: Error) => mounted.current && setError(id, e.message));
    },
    [apply, setError],
  );

  const download = useCallback(
    (id: string) => {
      if (startingRef.current.has(id) || isInProgress(datasetView(statusesRef.current[id]))) return;
      startingRef.current.add(id);
      setStarting((s) => ({ ...s, [id]: true }));
      setError(id, null);
      startDatasetDownload(id)
        .then(apply)
        .catch((e: Error) => mounted.current && setError(id, e.message))
        .finally(() => {
          startingRef.current.delete(id);
          if (mounted.current) setStarting(({ [id]: _drop, ...rest }) => rest);
        });
    },
    [apply, setError],
  );

  const watchRef = useRef(watch);
  watchRef.current = watch;
  const polled = Object.keys(statuses)
    .filter((id) => isInProgress(datasetView(statuses[id])) && watchRef.current(id))
    .sort()
    .join("|");

  useEffect(() => {
    if (!polled) {
      backoff.current = pollTiming.intervalMs;
      return;
    }
    let cancelled = false;
    const timer = setTimeout(async () => {
      const ids = polled.split("|");
      const results = await Promise.allSettled(ids.map((id) => fetchDataset(id)));
      if (cancelled) return;
      let failed = false;
      results.forEach((r, i) => {
        if (r.status === "fulfilled") apply(r.value);
        else {
          failed = true;
          setError(ids[i], (r.reason as Error).message);
        }
      });
      backoff.current = failed ? Math.min(backoff.current * 2, pollTiming.maxBackoffMs) : pollTiming.intervalMs;
      setTick((t) => t + 1);
    }, backoff.current);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [polled, tick, apply, setError]);

  return { statuses, requestErrors, starting, ingest, refresh, download };
}
