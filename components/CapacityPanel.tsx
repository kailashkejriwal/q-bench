"use client";

import { formatBytes } from "@/lib/config";
import type { CapacityEstimate, ResourceRequirements, RunPayload } from "@/lib/types";

export type CapacityState =
  | { status: "idle"; invalidated?: boolean }
  | { status: "pending"; key: string }
  | { status: "success"; key: string; payload: RunPayload; estimate: CapacityEstimate; confirmed: boolean }
  | { status: "error"; key: string; message: string; unavailable: boolean };

interface Props {
  state: CapacityState;
  configReady: boolean;
  disabled: boolean;
  onCalculate: () => void;
  onConfirmChange: (confirmed: boolean) => void;
}

function ResourceRows({ label, r }: { label: string; r: ResourceRequirements }) {
  return (
    <div className="summary-group">
      <h4>{label}</h4>
      <dl>
        <div className="summary-row">
          <dt>Estimated CPU</dt>
          <dd>{r.cpuCores} vCPU</dd>
        </div>
        <div className="summary-row">
          <dt>Estimated RAM</dt>
          <dd>{formatBytes(r.ramBytes)}</dd>
        </div>
        <div className="summary-row">
          <dt>Estimated disk</dt>
          <dd>{formatBytes(r.diskBytes)}</dd>
        </div>
      </dl>
    </div>
  );
}

export function CapacityPanel({ state, configReady, disabled, onCalculate, onConfirmChange }: Props) {
  const pending = state.status === "pending";

  return (
    <section className="subsection capacity" aria-labelledby="capacity-heading">
      <h3 id="capacity-heading">Capacity check</h3>
      {!configReady ? (
        <p className="help">Complete and fix the configuration above to calculate capacity requirements.</p>
      ) : (
        <>
          <p className="help">
            Estimate the CPU, RAM, and disk the target Qdrant deployment needs for exactly this configuration. Run stays
            disabled until an estimate for the current configuration succeeds and you confirm it.
          </p>

          {state.status === "idle" && state.invalidated && (
            <div className="callout callout-info" role="status">
              <p>The configuration changed after the last estimate, so it was cleared. Recalculate and confirm again.</p>
            </div>
          )}

          {state.status === "error" && (
            <div className="callout callout-error" role="alert">
              <p>
                <strong>
                  {state.unavailable
                    ? "Capacity estimation isn't available from the benchmark service."
                    : "Capacity couldn't be calculated."}
                </strong>{" "}
                {state.unavailable ? "Run stays disabled until an estimate succeeds." : state.message} Your configuration
                is unchanged.
              </p>
            </div>
          )}

          {state.status === "success" && (
            <div className="stack" aria-live="polite">
              {state.estimate.source === "mock" && (
                <div className="callout callout-warning" role="note">
                  <p>
                    <strong>Mock estimate — not a real capacity calculation.</strong> Production capacity estimation is
                    unavailable. These placeholder values come from the development mock and do not reflect this
                    configuration.
                  </p>
                </div>
              )}
              <ResourceRows label="Estimated total requirements" r={state.estimate.total} />
              {state.estimate.perNode && <ResourceRows label="Estimated per node" r={state.estimate.perNode} />}
              {state.estimate.assumptions.length > 0 && (
                <div>
                  <h4 className="capacity-subheading">Assumptions</h4>
                  <ul className="capacity-notes">
                    {state.estimate.assumptions.map((a) => (
                      <li key={a}>{a}</li>
                    ))}
                  </ul>
                </div>
              )}
              {state.estimate.limitations.length > 0 && (
                <div>
                  <h4 className="capacity-subheading">Limitations</h4>
                  <ul className="capacity-notes">
                    {state.estimate.limitations.map((l) => (
                      <li key={l}>{l}</li>
                    ))}
                  </ul>
                </div>
              )}
              {state.estimate.estimatorVersion && (
                <p className="help">Estimator version: {state.estimate.estimatorVersion}</p>
              )}
              <label className="checkbox confirm">
                <input
                  type="checkbox"
                  checked={state.confirmed}
                  disabled={disabled}
                  onChange={(e) => onConfirmChange(e.target.checked)}
                />
                <span>I have checked that the target machine has at least these resources.</span>
              </label>
            </div>
          )}

          <div>
            <button type="button" className="button secondary" onClick={onCalculate} disabled={pending || disabled}>
              {pending ? (
                <>
                  <span className="spinner" aria-hidden="true" /> Calculating capacity…
                </>
              ) : state.status === "success" ? (
                "Recalculate capacity"
              ) : state.status === "error" ? (
                "Retry capacity calculation"
              ) : (
                "Calculate capacity"
              )}
            </button>
            {pending && (
              <span className="visually-hidden" role="status">
                Calculating capacity
              </span>
            )}
          </div>
        </>
      )}
    </section>
  );
}
