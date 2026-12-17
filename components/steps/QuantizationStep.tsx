"use client";

import { ChoiceGroup, type Choice } from "@/components/ChoiceGroup";
import { ParamField } from "@/components/ParamField";
import { availableTechniques, compareVersions, techniqueFor } from "@/lib/config";
import type { StepProps } from "./types";

const NONE = "__none__";

export function QuantizationStep({ schema, draft, update }: StepProps) {
  const available = new Set(availableTechniques(schema, draft.queryType, draft.dataset).map((t) => t.id));
  const technique = techniqueFor(schema, draft);

  const choices: Choice<string>[] = [
    { value: NONE, label: "None (default)", description: "Store and search full-precision vectors." },
    ...schema.quantization.techniques.map((t) => {
      let reason: string | undefined;
      if (draft.queryType && !t.appliesTo.includes(draft.queryType)) reason = `Not applicable to ${draft.queryType} vectors.`;
      else if (compareVersions(schema.qdrantVersion, t.minQdrantVersion) < 0)
        reason = `Requires Qdrant ${t.minQdrantVersion}+ (running ${schema.qdrantVersion}).`;
      else if (!available.has(t.id)) reason = "Not supported by the selected dataset.";
      return { value: t.id, label: t.label, description: t.description, disabled: !!reason, disabledReason: reason };
    }),
  ];

  return (
    <div className="stack">
      {available.size === 0 && (
        <div className="callout" role="note">
          <p>No quantization techniques are available for this dataset and query type, so vectors will be stored unquantized.</p>
        </div>
      )}
      <ChoiceGroup
        legend="Quantization technique"
        name="quantization"
        value={draft.quantization.technique ?? NONE}
        choices={choices}
        onChange={(v) => update((d) => ({ ...d, quantization: { technique: v === NONE ? null : v, overrides: {} } }))}
      />
      {technique && technique.options.length > 0 && (
        <fieldset className="subsection">
          <legend>{technique.label} options</legend>
          {technique.options.map((spec) => (
            <ParamField
              key={spec.key}
              spec={spec}
              value={draft.quantization.overrides[spec.key]}
              onChange={(value) =>
                update((d) => {
                  const overrides = { ...d.quantization.overrides };
                  if (value === undefined) delete overrides[spec.key];
                  else overrides[spec.key] = value;
                  return { ...d, quantization: { ...d.quantization, overrides } };
                })
              }
            />
          ))}
        </fieldset>
      )}
    </div>
  );
}
