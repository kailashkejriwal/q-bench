"use client";

import { useState } from "react";
import { ParamField } from "@/components/ParamField";
import { formatValue, indexParams, selectablePayloadFields } from "@/lib/config";
import type { StepProps } from "./types";

export function IndexStep({ schema, draft, update, errors, showErrors }: StepProps) {
  const params = indexParams(schema, draft);
  const fields = selectablePayloadFields(draft.dataset, draft.filterMode);
  const overrideCount = Object.keys(draft.index.overrides).length;
  const [advancedOpen, setAdvancedOpen] = useState(overrideCount > 0);
  const filtered = draft.filterMode === "filtered";
  const required = filtered && schema.index.payloadIndex.requiredWhenFiltered;
  const payloadError = showErrors ? errors.find((e) => e.field === "payloadFields")?.message : undefined;

  const toggleField = (name: string, checked: boolean) =>
    update((d) => ({
      ...d,
      index: {
        ...d.index,
        payloadFields: checked ? [...d.index.payloadFields, name] : d.index.payloadFields.filter((f) => f !== name),
      },
    }));

  return (
    <div className="stack">
      <fieldset className="subsection" aria-describedby="payload-help">
        <legend>
          Payload indexes {required ? <span className="required">(at least one required)</span> : <span className="optional">(optional)</span>}
        </legend>
        <p id="payload-help" className="help">
          {filtered
            ? "Only filterable payload fields from the dataset are listed. None are selected by default."
            : "Indexing payload fields is optional for non-filtered runs. None are selected by default."}
        </p>
        {fields.length === 0 ? (
          <p className="muted">The selected dataset has no {filtered ? "filterable " : ""}payload fields.</p>
        ) : (
          <div className="checkbox-list">
            {fields.map((f) => (
              <label key={f.name} className="checkbox">
                <input
                  type="checkbox"
                  checked={draft.index.payloadFields.includes(f.name)}
                  onChange={(e) => toggleField(f.name, e.target.checked)}
                />
                <span>{f.name}</span>
                <span className="badge">{f.type}</span>
              </label>
            ))}
          </div>
        )}
        {filtered && !required && fields.length > 0 && draft.index.payloadFields.length === 0 && (
          <div className="callout callout-warning" role="note">
            <p>
              No payload indexes selected. Filtered queries will still run, but Qdrant must evaluate filter conditions without
              an index, which typically increases latency and can reduce HNSW recall under restrictive filters.
            </p>
          </div>
        )}
        {payloadError && (
          <p className="error-text" role="alert">
            {payloadError}
          </p>
        )}
      </fieldset>

      {params.length > 0 && (
        <details className="advanced" open={advancedOpen} onToggle={(e) => setAdvancedOpen(e.currentTarget.open)}>
          <summary>
            Advanced index settings{" "}
            <span className="muted">
              {overrideCount > 0 ? `(${overrideCount} override${overrideCount === 1 ? "" : "s"})` : "(using Qdrant defaults)"}
            </span>
          </summary>
          <ul className="default-list" aria-label="Current index settings">
            {params.map((p) => (
              <li key={p.key}>
                <code>{p.key}</code> = {formatValue(draft.index.overrides[p.key] ?? p.default)}
              </li>
            ))}
          </ul>
          <p className="help">Leave a field empty to keep the Qdrant/service default.</p>
          {params.map((spec) => (
            <ParamField
              key={spec.key}
              spec={spec}
              value={draft.index.overrides[spec.key]}
              onChange={(value) =>
                update((d) => {
                  const overrides = { ...d.index.overrides };
                  if (value === undefined) delete overrides[spec.key];
                  else overrides[spec.key] = value;
                  return { ...d, index: { ...d.index, overrides } };
                })
              }
            />
          ))}
        </details>
      )}
    </div>
  );
}
