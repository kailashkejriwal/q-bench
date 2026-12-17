"use client";

import { ChoiceGroup, optionChoices } from "@/components/ChoiceGroup";
import type { StepProps } from "./types";

export function QueryTypeStep({ schema, draft, update, errors, showErrors }: StepProps) {
  return (
    <ChoiceGroup
      legend="Which query workload do you want to benchmark?"
      name="queryType"
      value={draft.queryType}
      choices={optionChoices(schema.queryTypes)}
      onChange={(queryType) => update((d) => ({ ...d, queryType }))}
      error={showErrors ? errors.find((e) => e.field === "queryType")?.message : undefined}
    />
  );
}
