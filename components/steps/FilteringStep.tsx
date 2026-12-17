"use client";

import { ChoiceGroup, optionChoices } from "@/components/ChoiceGroup";
import type { StepProps } from "./types";

export function FilteringStep({ schema, draft, update, errors, showErrors }: StepProps) {
  return (
    <ChoiceGroup
      legend="Should queries apply payload filters?"
      name="filterMode"
      value={draft.filterMode}
      choices={optionChoices(schema.filterModes)}
      onChange={(filterMode) => update((d) => ({ ...d, filterMode }))}
      error={showErrors ? errors.find((e) => e.field === "filterMode")?.message : undefined}
    />
  );
}
