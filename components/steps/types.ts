import type { ApiFieldError, BenchmarkSchema, DraftConfig } from "@/lib/types";

export interface StepProps {
  schema: BenchmarkSchema;
  draft: DraftConfig;
  update: (fn: (draft: DraftConfig) => DraftConfig) => void;
  errors: ApiFieldError[];
  showErrors: boolean;
}
