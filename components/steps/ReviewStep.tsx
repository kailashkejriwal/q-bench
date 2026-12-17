"use client";

import { ParamField, SourceBadge } from "@/components/ParamField";
import {
  formatCount,
  formatValue,
  indexParams,
  queryParams,
  resolveParams,
  resolveTopology,
  stepPath,
  techniqueFor,
  TOPOLOGY_FIELDS,
} from "@/lib/config";
import type { ApiFieldError, ParamSpec, Overrides, StepId } from "@/lib/types";
import { describeVectors } from "@/components/DatasetCombobox";
import type { StepProps } from "./types";

interface Props extends StepProps {
  allErrors: ApiFieldError[];
  onGoToStep: (step: StepId) => void;
}

function ResolvedRows({ specs, overrides }: { specs: ParamSpec[]; overrides: Overrides }) {
  const resolved = resolveParams(specs, overrides);
  return (
    <>
      {specs.map((s) => (
        <div className="summary-row" key={s.key}>
          <dt>
            <code>{s.key}</code>
          </dt>
          <dd>
            {formatValue(resolved[s.key].value)} <SourceBadge source={resolved[s.key].source} />
          </dd>
        </div>
      ))}
    </>
  );
}

export function ReviewStep({ schema, draft, update, allErrors, onGoToStep }: Props) {
  const qParams = queryParams(schema, draft);
  const iParams = indexParams(schema, draft);
  const technique = techniqueFor(schema, draft);
  const queryTypeLabel = schema.queryTypes.find((q) => q.id === draft.queryType)?.label ?? "—";
  const filterLabel = schema.filterModes.find((m) => m.id === draft.filterMode)?.label ?? "—";
  const deploymentLabel = schema.deploymentModes.find((m) => m.id === draft.deploymentMode)?.label ?? "—";
  const steps = stepPath(draft.deploymentMode);

  return (
    <div className="stack">
      <fieldset className="subsection">
        <legend>Query settings</legend>
        {qParams.map((spec) => (
          <ParamField
            key={spec.key}
            spec={spec}
            value={draft.query.overrides[spec.key]}
            onChange={(value) =>
              update((d) => {
                const overrides = { ...d.query.overrides };
                if (value === undefined) delete overrides[spec.key];
                else overrides[spec.key] = value;
                return { ...d, query: { overrides } };
              })
            }
          />
        ))}
      </fieldset>

      <section aria-labelledby="summary-heading" className="summary">
        <h3 id="summary-heading">Configuration summary</h3>
        <p className="help">
          <SourceBadge source="default" /> values come from Qdrant {schema.qdrantVersion} / service defaults and are not
          sent as overrides. <SourceBadge source="override" /> values were set explicitly.
        </p>

        <div className="summary-group">
          <h4>Deployment</h4>
          <dl>
            <div className="summary-row">
              <dt>Mode</dt>
              <dd>{deploymentLabel}</dd>
            </div>
            {draft.deploymentMode === "cluster" &&
              TOPOLOGY_FIELDS.map((f) => {
                const resolved = resolveTopology(schema, draft, f.key);
                return (
                  <div className="summary-row" key={f.key}>
                    <dt>
                      {f.label} (<code>{f.key}</code>)
                    </dt>
                    <dd>{resolved ? <>{resolved.value} <SourceBadge source={resolved.source} /></> : "—"}</dd>
                  </div>
                );
              })}
          </dl>
        </div>

        <div className="summary-group">
          <h4>Workload</h4>
          <dl>
            <div className="summary-row">
              <dt>Query type</dt>
              <dd>{queryTypeLabel}</dd>
            </div>
            <div className="summary-row">
              <dt>Filtering</dt>
              <dd>{filterLabel}</dd>
            </div>
            <div className="summary-row">
              <dt>Dataset</dt>
              <dd>
                {draft.dataset
                  ? `${draft.dataset.name} (${formatCount(draft.dataset.vectorCount)} vectors, ${describeVectors(draft.dataset)})`
                  : "—"}
              </dd>
            </div>
            {draft.dataset?.sparseProfile && (
              <div className="summary-row">
                <dt>Sparse profile</dt>
                <dd>
                  {draft.dataset.sparseProfile.encoder} {draft.dataset.sparseProfile.model} v{draft.dataset.sparseProfile.version} ({draft.dataset.sparseProfile.tokenizer}, {draft.dataset.sparseProfile.idf})
                </dd>
              </div>
            )}
            {draft.dataset?.hybridProfile && draft.queryType === "hybrid" && (
              <div className="summary-row">
                <dt>Fusion</dt>
                <dd>
                  {draft.dataset.hybridProfile.fusion} (prefetch {draft.dataset.hybridProfile.prefetchLimit}) via {draft.dataset.hybridProfile.denseVector} + {draft.dataset.hybridProfile.sparseVector}
                </dd>
              </div>
            )}
            {draft.queryType === "hybrid" && draft.dataset && (
              <div className="summary-row">
                <dt>Effective fusion</dt>
                <dd>
                  {String(resolveParams(queryParams(schema, draft), draft.query.overrides)["fusion"]?.value ?? draft.dataset.hybridProfile?.fusion ?? "rrf")} / prefetch {String(resolveParams(queryParams(schema, draft), draft.query.overrides)["prefetch_limit"]?.value ?? draft.dataset.hybridProfile?.prefetchLimit ?? 100)}
                </dd>
              </div>
            )}
          </dl>
        </div>

        <div className="summary-group">
          <h4>Quantization</h4>
          <dl>
            <div className="summary-row">
              <dt>Technique</dt>
              <dd>
                {technique ? technique.label : "None"} <SourceBadge source={technique ? "override" : "default"} />
              </dd>
            </div>
            {technique && <ResolvedRows specs={technique.options} overrides={draft.quantization.overrides} />}
          </dl>
        </div>

        <div className="summary-group">
          <h4>Index</h4>
          <dl>
            <ResolvedRows specs={iParams} overrides={draft.index.overrides} />
            <div className="summary-row">
              <dt>Payload indexes</dt>
              <dd>
                {draft.index.payloadFields.length ? draft.index.payloadFields.join(", ") : "None"}{" "}
                <SourceBadge source={draft.index.payloadFields.length ? "override" : "default"} />
              </dd>
            </div>
          </dl>
        </div>

        <div className="summary-group">
          <h4>Query</h4>
          <dl>
            <ResolvedRows specs={qParams} overrides={draft.query.overrides} />
          </dl>
        </div>
      </section>

      {allErrors.length > 0 && (
        <div className="callout callout-error" role="alert" aria-labelledby="validation-heading">
          <p id="validation-heading">
            <strong>Fix the following before running:</strong>
          </p>
          <ul>
            {allErrors.map((e, i) => {
              const stepIndex = steps.findIndex((s) => s.id === e.step);
              return (
                <li key={`${e.step}-${e.field}-${i}`}>
                  <button type="button" className="link-button" onClick={() => onGoToStep(e.step)}>
                    Step {stepIndex + 1} · {steps[stepIndex]?.title ?? e.step}
                  </button>
                  {" — "}
                  <code>{e.field}</code>: {e.message}
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </div>
  );
}
