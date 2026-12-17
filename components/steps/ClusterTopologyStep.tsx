"use client";

import { useEffect, useId, useState } from "react";
import { SourceBadge } from "@/components/ParamField";
import { resolveTopology, TOPOLOGY_FIELDS, validateTopologyValue } from "@/lib/config";
import type { TopologyField } from "@/lib/types";
import type { StepProps } from "./types";

export function ClusterTopologyStep({ schema, draft, update }: StepProps) {
  const setValue = (key: TopologyField, value: number | null) =>
    update((d) => ({ ...d, topology: { ...d.topology, [key]: value } }));

  return (
    <fieldset className="subsection">
      <legend>Collection topology</legend>
      <p className="help">Both values are required and must be positive whole numbers.</p>
      {TOPOLOGY_FIELDS.map((f) => (
        <TopologyInput
          key={f.key}
          field={f}
          entered={draft.topology[f.key]}
          constraint={schema.clusterTopology?.[f.key]}
          resolved={resolveTopology(schema, draft, f.key)}
          error={draft.topology[f.key] === null ? null : validateTopologyValue(schema, f.key, draft.topology[f.key])}
          onChange={(v) => setValue(f.key, v)}
        />
      ))}
    </fieldset>
  );
}

function TopologyInput({
  field,
  entered,
  constraint,
  resolved,
  error,
  onChange,
}: {
  field: (typeof TOPOLOGY_FIELDS)[number];
  entered: number | null;
  constraint?: { min?: number; max?: number; default?: number };
  resolved: { value: number; source: "default" | "override" } | null;
  error: string | null;
  onChange: (value: number | null) => void;
}) {
  const id = useId();
  const [text, setText] = useState(entered === null ? "" : String(entered));

  useEffect(() => {
    setText((prev) => {
      const parsed = prev.trim() === "" ? null : Number(prev);
      return Object.is(parsed, entered) ? prev : entered === null ? "" : String(entered);
    });
  }, [entered]);

  const limits = [
    constraint?.min !== undefined && `min ${constraint.min}`,
    constraint?.max !== undefined && `max ${constraint.max}`,
    constraint?.default !== undefined && `default ${constraint.default}`,
  ].filter(Boolean);

  return (
    <div className="field">
      <div className="field-header">
        <label htmlFor={id} className="field-label">
          {field.label}
        </label>
        {resolved ? <SourceBadge source={resolved.source} /> : <span className="required">Required</span>}
      </div>
      <input
        id={id}
        name={field.key}
        type="text"
        inputMode="numeric"
        required={constraint?.default === undefined}
        placeholder={constraint?.default !== undefined ? `Default: ${constraint.default}` : "Enter a positive whole number"}
        value={text}
        aria-describedby={`${id}-help${error ? ` ${id}-error` : ""}`}
        aria-invalid={!!error}
        onChange={(e) => {
          const raw = e.target.value;
          setText(raw);
          onChange(raw.trim() === "" ? null : Number(raw));
        }}
      />
      <p id={`${id}-help`} className="help">
        {field.description}
        {limits.length > 0 && <> Allowed: {limits.join(", ")}.</>}
      </p>
      {error && (
        <p id={`${id}-error`} className="error-text" role="alert">
          {error}
        </p>
      )}
    </div>
  );
}
