"use client";

import { useEffect, useId, useState } from "react";
import { formatValue, validateParam } from "@/lib/config";
import type { ParamSpec, ParamValue } from "@/lib/types";

interface Props {
  spec: ParamSpec;
  value: ParamValue | undefined;
  onChange: (value: ParamValue | undefined) => void;
}

export function SourceBadge({ source }: { source: "default" | "override" }) {
  return <span className={`badge badge-${source}`}>{source === "default" ? "Default" : "Override"}</span>;
}

export function ParamField({ spec, value, onChange }: Props) {
  const id = useId();
  const isOverride = value !== undefined;
  const error = isOverride ? validateParam(spec, value) : null;
  const helpId = `${id}-help`;
  const errorId = `${id}-error`;

  return (
    <div className="field">
      <div className="field-header">
        <label htmlFor={id} className="field-label">
          {spec.label}
        </label>
        <SourceBadge source={isOverride ? "override" : "default"} />
        {isOverride && (
          <button type="button" className="link-button" onClick={() => onChange(undefined)}>
            Reset to default<span className="visually-hidden"> for {spec.label}</span>
          </button>
        )}
      </div>
      {spec.type === "integer" || spec.type === "number" ? (
        <NumberInput
          id={id}
          spec={spec}
          value={typeof value === "number" ? value : undefined}
          onChange={onChange}
          describedBy={`${helpId}${error ? ` ${errorId}` : ""}`}
          invalid={!!error}
        />
      ) : (
        <select
          id={id}
          value={value === undefined ? "" : String(value)}
          aria-describedby={`${helpId}${error ? ` ${errorId}` : ""}`}
          aria-invalid={!!error}
          onChange={(e) => {
            const raw = e.target.value;
            if (raw === "") onChange(undefined);
            else onChange(spec.type === "boolean" ? raw === "true" : raw);
          }}
        >
          <option value="">
            Default ({spec.type === "enum" ? spec.options.find((o) => o.value === spec.default)?.label : formatValue(spec.default)})
          </option>
          {spec.type === "enum" ? (
            spec.options.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))
          ) : (
            <>
              <option value="true">true</option>
              <option value="false">false</option>
            </>
          )}
        </select>
      )}
      <p id={helpId} className="help">
        {spec.description}
        {(spec.type === "integer" || spec.type === "number") && (
          <>
            {" "}
            Range {spec.min}–{spec.max}; default {spec.default}.
          </>
        )}
      </p>
      {error && (
        <p id={errorId} className="error-text" role="alert">
          {error}
        </p>
      )}
    </div>
  );
}

function NumberInput({
  id,
  spec,
  value,
  onChange,
  describedBy,
  invalid,
}: {
  id: string;
  spec: Extract<ParamSpec, { type: "integer" | "number" }>;
  value: number | undefined;
  onChange: (value: ParamValue | undefined) => void;
  describedBy: string;
  invalid: boolean;
}) {
  const [text, setText] = useState(value === undefined ? "" : String(value));

  useEffect(() => {
    setText((prev) => {
      const parsed = prev.trim() === "" ? undefined : Number(prev);
      return parsed === value ? prev : value === undefined ? "" : String(value);
    });
  }, [value]);

  return (
    <input
      id={id}
      type="text"
      inputMode={spec.type === "integer" ? "numeric" : "decimal"}
      placeholder={`Default: ${spec.default}`}
      value={text}
      aria-describedby={describedBy}
      aria-invalid={invalid}
      onChange={(e) => {
        const raw = e.target.value;
        setText(raw);
        onChange(raw.trim() === "" ? undefined : Number(raw));
      }}
    />
  );
}
