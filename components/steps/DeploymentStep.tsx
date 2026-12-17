"use client";

import { ChoiceGroup, optionChoices } from "@/components/ChoiceGroup";
import type { StepProps } from "./types";

export function DeploymentStep({ schema, draft, update, errors, showErrors }: StepProps) {
  return (
    <ChoiceGroup
      legend="Where should the benchmark run?"
      name="deploymentMode"
      value={draft.deploymentMode}
      choices={optionChoices(schema.deploymentModes)}
      onChange={(deploymentMode) => update((d) => ({ ...d, deploymentMode }))}
      error={showErrors ? errors.find((e) => e.field === "deploymentMode")?.message : undefined}
    />
  );
}
