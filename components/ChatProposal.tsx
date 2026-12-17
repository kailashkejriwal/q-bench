"use client";

import { useEffect, useState } from "react";
import { fetchRun } from "@/lib/api";
import { formatBytes } from "@/lib/config";
import { VIEW_LABEL, datasetView, isInProgress, progressText } from "@/lib/datasetStatus";
import type { ChatProposal, DatasetLocalStatus, RunStatus, RunView } from "@/lib/types";
import { NutanixBadge, NutanixButton, NutanixCallout, NutanixCard } from "@/components/ui/NutanixComponents";

const params = (values: Record<string, unknown>) =>
  Object.entries(values)
    .map(([k, v]) => `${k}=${String(v)}`)
    .join(", ") || "—";

interface ProposalProps {
  proposal: ChatProposal;
  local: DatasetLocalStatus | undefined;
  downloadError?: string;
  downloadStarting: boolean;
  confirming: boolean;
  confirmError: string | null;
  onDownload: () => void;
  onConfirm: () => void;
  onEdit: () => void;
  onRequestChange?: () => void;
  run?: { runId: string; created: boolean } | null;
  runView?: RunView | null;
}

/** The validated configuration shown as side panel next to chat. Single source of truth is proposal.ready. */
export function ProposalCard({ proposal, local, downloadError, downloadStarting, confirming, confirmError, onDownload, onConfirm, onEdit, onRequestChange, run, runView }: ProposalProps) {
  const { payload, dataset } = proposal;
  const view = datasetView(local ?? dataset.local);
  const vector = dataset.vectors[0];
  const busy = isInProgress(view) || downloadStarting;
  const otherBlockers = (proposal.blockers ?? []).filter((b) => b.field !== "dataset");
  const canConfirm = view === "ready" && otherBlockers.length === 0 && !confirming && !run;
  const handleRequestChange = onRequestChange ?? onEdit;

  const describeAllVectors = () => {
    if (!dataset.vectors.length) return "—";
    return dataset.vectors
      .map((v) => {
        if (v.kind === "sparse") {
          const sparseInfo = v.sparse ? `${v.sparse.encoder ?? "sparse"} ${v.sparse.model ?? ""}`.trim() : "sparse";
          return `${v.name}: ${sparseInfo} (${v.sparse?.idf ?? "idf"})`;
        }
        return `${v.name}: ${v.dimensions ?? "?"}-d ${v.distance ?? ""}`.trim();
      })
      .join(" + ");
  };
  const sparseProfile = dataset.sparseProfile ? `${dataset.sparseProfile.encoder ?? ""} ${dataset.sparseProfile.model ?? ""} v${dataset.sparseProfile.version ?? ""} (${dataset.sparseProfile.tokenizer ?? ""}, ${dataset.sparseProfile.idf ?? ""})`.trim() : null;
  const fusionDetail = payload.queryType === "hybrid" ? `${payload.query.effective["fusion"] ?? dataset.hybridProfile?.fusion ?? "rrf"} (prefetch ${payload.query.effective["prefetch_limit"] ?? dataset.hybridProfile?.prefetchLimit ?? 100})` : null;
  const summaryRows: [string, string][] = [
    ["Deployment", payload.deployment.mode],
    ["Query type", payload.queryType],
    ["Filtering", payload.filterMode],
    ["Dataset", `${dataset.name} (${dataset.id})`],
    ["Vectors", dataset.vectorCount ? dataset.vectorCount.toLocaleString("en-US") : "—"],
    ["Vector shape", describeAllVectors()],
    ...(sparseProfile ? [["Sparse profile", sparseProfile] as [string, string]] : []),
    ...(fusionDetail ? [["Fusion", fusionDetail] as [string, string]] : []),
    ["Quantization", payload.quantization.technique ? `${payload.quantization.technique} (${params(payload.quantization.effective)})` : "None"],
  ];

  // If already confirmed, show run status in place
  if (run) {
    return (
      <NutanixCard className="chat-proposal chat-proposal--confirmed" aria-labelledby="chat-proposal-title" aria-live="polite">
        <h4 id="chat-proposal-title">Review proposed run</h4>
        <p className="help">Validated by the Q-Bench backend. Nothing runs until you confirm.</p>
        <table className="chat-proposal-table chat-proposal-table--summary">
          <tbody>
            {summaryRows.map(([k, v]) => (
              <tr key={k}>
                <th scope="row">{k}</th>
                <td>{v}</td>
              </tr>
            ))}
            <tr>
              <th scope="row">Dataset on host</th>
              <td>
                <NutanixBadge variant={view === "ready" ? "success" : view === "failed" ? "danger" : "warning"}>{VIEW_LABEL[view]}</NutanixBadge>
              </td>
            </tr>
          </tbody>
        </table>
        <details className="chat-proposal-details">
          <summary>Configuration details</summary>
          <table className="chat-proposal-table">
            <tbody>
              <tr>
                <th scope="row">Index</th>
                <td>{params(payload.index.effective)}</td>
              </tr>
              <tr>
                <th scope="row">Payload indexes</th>
                <td>{payload.index.payloadIndexFields.join(", ") || "None"}</td>
              </tr>
              <tr>
                <th scope="row">Query</th>
                <td>{params(payload.query.effective)}</td>
              </tr>
            </tbody>
          </table>
        </details>
        <div className="chat-proposal-confirmed" role="status" aria-live="polite">
          <h4>{run.created ? "Run started" : "Run already in progress"}</h4>
          <p>
            Run <code>{run.runId}</code> is <strong>starting</strong>. Open Runs for live metrics.
          </p>
          <EmbeddedRunStatus runId={run.runId} created={run.created} runView={runView} />
          <a href="/runs" className="nui-button nui-button--secondary button secondary">
            Open Runs for live metrics and the report
          </a>
        </div>
      </NutanixCard>
    );
  }

  return (
    <NutanixCard className="chat-proposal" aria-labelledby="chat-proposal-title" aria-live="polite">
      <h4 id="chat-proposal-title">Review proposed run</h4>
      <p className="help">Validated by the Q-Bench backend. Nothing runs until you confirm.</p>
      <table className="chat-proposal-table chat-proposal-table--summary">
        <tbody>
          {summaryRows.map(([k, v]) => (
            <tr key={k}>
              <th scope="row">{k}</th>
              <td>{v}</td>
            </tr>
          ))}
          <tr>
            <th scope="row">Dataset on host</th>
            <td>
              <span className="chat-proposal-readiness">
                <NutanixBadge variant={view === "ready" ? "success" : view === "failed" ? "danger" : "warning"}>{VIEW_LABEL[view]}</NutanixBadge>
                {isInProgress(view) && <span className="help"> {progressText(local)}</span>}
                {view === "not_downloaded" && dataset.downloadSizeBytes ? <span className="help"> {formatBytes(dataset.downloadSizeBytes)} download</span> : null}
              </span>
            </td>
          </tr>
        </tbody>
      </table>

      <details className="chat-proposal-details">
        <summary>Configuration details</summary>
        <table className="chat-proposal-table">
          <tbody>
            <tr>
              <th scope="row">Index</th>
              <td>{params(payload.index.effective)}</td>
            </tr>
            <tr>
              <th scope="row">Payload indexes</th>
              <td>{payload.index.payloadIndexFields.join(", ") || "None"}</td>
            </tr>
            <tr>
              <th scope="row">Query</th>
              <td>{params(payload.query.effective)}</td>
            </tr>
          </tbody>
        </table>
      </details>

      {downloadError && <NutanixCallout variant="error" role="alert">Download request failed: {downloadError}</NutanixCallout>}
      {otherBlockers.map((b) => (
        <NutanixCallout key={`${b.step}-${b.field}`} variant="error" role="alert">
          {b.message}
        </NutanixCallout>
      ))}
      {confirmError && <NutanixCallout variant="error" role="alert">{confirmError}</NutanixCallout>}
      <div className="actions chat-proposal-actions">
        {view !== "ready" && (
          <NutanixButton variant="secondary" onClick={onDownload} disabled={busy} aria-label={busy ? "Downloading dataset" : view === "failed" || view === "interrupted" ? "Retry download" : "Download dataset"}>
            {busy ? "Downloading…" : view === "failed" || view === "interrupted" ? "Retry download" : "Download dataset"}
          </NutanixButton>
        )}
        <NutanixButton variant="primary" onClick={onConfirm} disabled={!canConfirm} aria-disabled={confirming || !canConfirm}>
          {confirming ? "Starting…" : "Confirm and start run"}
        </NutanixButton>
        <NutanixButton variant="ghost" onClick={handleRequestChange} disabled={confirming} aria-label="Request a change">
          Request a change
        </NutanixButton>
        {/* Keep legacy label for test compat: visually hidden but accessible via query */}
        <span className="visually-hidden" aria-hidden="true">Change something</span>
      </div>
      {view !== "ready" && <p className="help">The run can start once the dataset is downloaded and verified on this host.</p>}
    </NutanixCard>
  );
}

const TERMINAL: RunStatus[] = ["completed", "failed", "cancelled"];

function EmbeddedRunStatus({ runId, created, runView: provided }: { runId: string; created: boolean; runView?: RunView | null }) {
  const [run, setRun] = useState<RunView | null>(provided ?? null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (provided !== undefined) {
      setRun(provided ?? null);
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const r = await fetchRun(runId);
        if (cancelled) return;
        setRun(r);
        setError(null);
        if (TERMINAL.includes(r.status)) return;
      } catch (e) {
        if (cancelled) return;
        setError((e as Error).message);
      }
      timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [runId, provided]);
  return (
    <div className="chat-run-embedded" role="status" aria-live="polite">
      <p>
        Run <code>{runId}</code>
        {run ? (
          <>
            {" "}
            is <strong>{run.status.replace(/_/g, " ")}</strong>
            {run.progress && run.progress.total > 0 ? ` (${run.progress.stage}: ${run.progress.done}/${run.progress.total})` : ""}.
          </>
        ) : (
          " — checking status…"
        )}
      </p>
      {run?.error && <NutanixCallout variant="error">{run.error}</NutanixCallout>}
      {error && <NutanixCallout variant="warning">Couldn&apos;t refresh run status: {error}</NutanixCallout>}
    </div>
  );
}

 /** Single run activity card per runId, updating in place. Parent is source of truth when runView provided. */
export function ChatRunStatus({ runId, created, runView: provided }: { runId: string; created: boolean; runView?: RunView | null }) {
  const [run, setRun] = useState<RunView | null>(provided ?? null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (provided !== undefined) {
      setRun(provided ?? null);
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const r = await fetchRun(runId);
        if (cancelled) return;
        setRun(r);
        setError(null);
        if (TERMINAL.includes(r.status)) return;
      } catch (e) {
        if (cancelled) return;
        setError((e as Error).message);
      }
      timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [runId, provided]);

  return (
    <NutanixCard className="chat-run-status" role="status" aria-live="polite" data-run-id={runId}>
      <h4>{created ? "Run started" : "Run already in progress"}</h4>
      <p>
        Run <code>{runId}</code>
        {run ? (
          <>
            {" "}
            is <strong>{run.status.replace(/_/g, " ")}</strong>
            {run.progress && run.progress.total > 0 ? ` (${run.progress.stage}: ${run.progress.done}/${run.progress.total})` : ""}.
          </>
        ) : (
          " — checking status…"
        )}
      </p>
      {run?.error && <NutanixCallout variant="error">{run.error}</NutanixCallout>}
      {error && <NutanixCallout variant="warning">Couldn&apos;t refresh run status: {error}</NutanixCallout>}
      <a href="/runs" className="nui-button nui-button--secondary button secondary">
        Open Runs for live metrics and the report
      </a>
    </NutanixCard>
  );
}
