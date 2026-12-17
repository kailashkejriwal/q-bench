import { mockDatasets } from "@/lib/mock/data";
import type { DraftConfig, RunPayload } from "@/lib/types";

export function draftFromPayload(payload: RunPayload): DraftConfig {
  const deployment = payload.deployment;
  return {
    deploymentMode: deployment?.mode ?? null,
    topology:
      deployment?.mode === "cluster"
        ? { shard_number: deployment.shard_number ?? null, replication_factor: deployment.replication_factor ?? null }
        : { shard_number: null, replication_factor: null },
    queryType: payload.queryType,
    filterMode: payload.filterMode,
    dataset: mockDatasets.find((d) => d.id === payload.datasetId) ?? null,
    quantization: { technique: payload.quantization?.technique ?? null, overrides: payload.quantization?.overrides ?? {} },
    index: { overrides: payload.index?.overrides ?? {}, payloadFields: payload.index?.payloadIndexFields ?? [] },
    query: { overrides: payload.query?.overrides ?? {} },
  };
}
