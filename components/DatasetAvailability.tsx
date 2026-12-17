"use client";

import { useEffect, useRef, useState } from "react";
import { formatBytes } from "@/lib/config";
import {
  datasetView,
  downloadPercent,
  isInProgress,
  progressText,
  VIEW_LABEL,
  type DatasetStatusStore,
  type DatasetView,
} from "@/lib/datasetStatus";
import type { Dataset, DatasetLocalStatus } from "@/lib/types";

function announcement(name: string, view: DatasetView, local: DatasetLocalStatus | undefined, pct: number | null): string {
  switch (view) {
    case "downloading":
      return pct === null ? `${name}: downloading.` : `${name}: ${pct}% downloaded.`;
    case "verifying":
      return `${name}: download complete, verifying checksum.`;
    case "extracting":
      return `${name}: extracting and checking files.`;
    case "ready":
      return `${name} is downloaded, verified and ready to select.`;
    case "failed":
      return `${name}: download failed.${local?.error ? ` ${local.error}` : ""}`;
    case "interrupted":
      return `${name}: download interrupted.`;
    default:
      return `${name}: ${VIEW_LABEL[view].toLowerCase()}.`;
  }
}

function actionLabel(view: DatasetView, requestError: string | undefined): string | null {
  if (view === "ready" || isInProgress(view)) return null;
  if (view === "unknown") return requestError ? "Check status" : null;
  if (view === "interrupted") return "Resume download";
  if (view === "failed" || requestError) return "Retry download";
  return "Download";
}

interface Props {
  datasets: Dataset[];
  store: DatasetStatusStore;
}

export function DatasetAvailability({ datasets, store }: Props) {
  const { statuses, requestErrors, starting, download, refresh } = store;
  const previous = useRef<Record<string, string>>({});
  const [live, setLive] = useState("");

  // Announce phase changes and 25% milestones only; announcing every poll would flood screen readers.
  useEffect(() => {
    const messages: string[] = [];
    for (const d of datasets) {
      const local = statuses[d.id];
      const view = datasetView(local);
      const pct = downloadPercent(local);
      const token = pct === null ? view : `${view}:${Math.floor(pct / 25) * 25}`;
      const before = previous.current[d.id];
      previous.current[d.id] = token;
      if (before !== undefined && before !== token) messages.push(announcement(d.name, view, local, pct));
    }
    if (messages.length) setLive(messages.join(" "));
  }, [datasets, statuses]);

  return (
    <section className="dataset-availability" aria-labelledby="dataset-availability-title">
      <h3 id="dataset-availability-title" className="field-label">
        Availability on the benchmark host
      </h3>
      <p className="help">
        Only downloaded and verified datasets can be selected. Downloads start only when you ask for them.
      </p>
      <ul className="dataset-status-list">
        {datasets.map((d) => {
          const local = statuses[d.id];
          const view = datasetView(local);
          const pct = downloadPercent(local);
          const requestError = requestErrors[d.id];
          const action = actionLabel(view, requestError);
          const isStarting = !!starting[d.id];
          const titleId = `dataset-status-${d.id}`;
          return (
            <li key={d.id} className="dataset-status" aria-labelledby={titleId}>
              <div className="dataset-status-head">
                <span id={titleId} className="option-name">
                  {d.name}
                </span>
                <span className={`status-pill status-${view}`}>{VIEW_LABEL[view]}</span>
              </div>
              <p className="option-meta">
                {d.downloadSizeBytes ? `${formatBytes(d.downloadSizeBytes)} download` : "Download size unknown"}
                {view === "ready" && local?.verifiedAt ? ` · verified ${new Date(local.verifiedAt).toLocaleString()}` : ""}
              </p>
              {isInProgress(view) && (
                <div className="dataset-progress">
                  {pct !== null ? (
                    <progress
                      max={100}
                      value={pct}
                      aria-label={`Download progress for ${d.name}`}
                      aria-valuetext={progressText(local)}
                    />
                  ) : (
                    <progress aria-label={`${VIEW_LABEL[view]} ${d.name}`} aria-valuetext={progressText(local)} />
                  )}
                  <span className="option-meta">{progressText(local)}</span>
                </div>
              )}
              {(view === "failed" || view === "interrupted") && local?.error && (
                <p className="error-text">
                  {view === "failed" ? "Download failed: " : "Last attempt stopped: "}
                  {local.error}
                </p>
              )}
              {requestError && (
                <p className="error-text" role="alert">
                  {isInProgress(view) ? "Lost contact while checking progress (retrying): " : "Request failed: "}
                  {requestError}
                </p>
              )}
              {action && (
                <button
                  type="button"
                  className="button secondary"
                  disabled={isStarting}
                  aria-busy={isStarting || undefined}
                  aria-label={`${action}: ${d.name}`}
                  onClick={() => (view === "unknown" ? refresh(d.id) : download(d.id))}
                >
                  {isStarting ? "Starting…" : action}
                </button>
              )}
            </li>
          );
        })}
      </ul>
      <div className="visually-hidden" role="status" aria-live="polite">
        {live}
      </div>
    </section>
  );
}
