"use client";

import { useId } from "react";
import { UNAVAILABLE_OPTION_REASON } from "@/lib/config";
import type { OptionDescriptor } from "@/lib/types";

export interface Choice<T extends string> {
  value: T;
  label: string;
  description: string;
  disabled?: boolean;
  disabledReason?: string;
}

/** Schema options as choices; options the service marks unavailable stay visible but can't be picked. */
export function optionChoices<T extends string>(options: OptionDescriptor<T>[]): Choice<T>[] {
  return options.map((o) => ({
    value: o.id,
    label: o.label,
    description: o.description,
    disabled: o.available === false,
    disabledReason: o.available === false ? o.unavailableReason || UNAVAILABLE_OPTION_REASON : undefined,
  }));
}

interface Props<T extends string> {
  legend: string;
  name: string;
  value: T | null;
  choices: Choice<T>[];
  onChange: (value: T) => void;
  error?: string;
}

export function ChoiceGroup<T extends string>({ legend, name, value, choices, onChange, error }: Props<T>) {
  const id = useId();
  return (
    <fieldset className="choice-group" aria-describedby={error ? `${id}-error` : undefined}>
      <legend className="field-label">{legend}</legend>
      <div className="choices">
        {choices.map((c) => (
          <label key={c.value} className={`choice${value === c.value ? " selected" : ""}${c.disabled ? " disabled" : ""}`}>
            <input
              type="radio"
              name={name}
              value={c.value}
              checked={value === c.value}
              disabled={c.disabled}
              onChange={() => onChange(c.value)}
            />
            <span className="choice-body">
              <span className="choice-title">{c.label}</span>
              <span className="choice-desc">{c.description}</span>
              {c.disabled && c.disabledReason && <span className="choice-reason">{c.disabledReason}</span>}
            </span>
          </label>
        ))}
      </div>
      {error && (
        <p id={`${id}-error`} className="error-text" role="alert">
          {error}
        </p>
      )}
    </fieldset>
  );
}
