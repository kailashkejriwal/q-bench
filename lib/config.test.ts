import { describe, expect, it } from "vitest";
import {
  availableTechniques,
  buildPayload,
  configFingerprint,
  emptyDraft,
  formatBytes,
  isDatasetCompatible,
  queryParams,
  reconcile,
  stepPath,
  validateConfig,
} from "./config";
import { mockDatasets, mockSchema } from "./mock/data";
import type { BenchmarkSchema, DraftConfig } from "./types";

const ds = (id: string) => mockDatasets.find((d) => d.id === id)!;

function validHybridFiltered(): DraftConfig {
  return {
    ...emptyDraft(),
    deploymentMode: "standalone",
    queryType: "hybrid",
    filterMode: "filtered",
    dataset: ds("wiki-hybrid-768-1m-filters"),
  };
}

describe("dataset compatibility", () => {
  it("excludes datasets that don't support the query type or filtering", () => {
    expect(isDatasetCompatible(ds("glove-100-angular"), "sparse", "unfiltered")).toBe(false);
    expect(isDatasetCompatible(ds("glove-100-angular"), "dense", "filtered")).toBe(false);
    expect(isDatasetCompatible(ds("h-and-m-2048-angular-filters"), "dense", "filtered")).toBe(true);
  });
});

describe("availableTechniques", () => {
  it("filters by dataset support and Qdrant version", () => {
    const ids = availableTechniques(mockSchema, "dense", ds("dbpedia-openai-100k-1536")).map((t) => t.id);
    expect(ids).toEqual(["scalar", "product", "binary"]);
  });

  it("returns nothing for sparse workloads", () => {
    expect(availableTechniques(mockSchema, "sparse", ds("msmarco-splade-500k"))).toEqual([]);
  });
});

describe("validateConfig", () => {
  it("defaults are valid once workload and dataset are chosen", () => {
    expect(validateConfig(mockSchema, validHybridFiltered())).toEqual([]);
  });

  it("reports missing selections against the right step", () => {
    const steps = validateConfig(mockSchema, emptyDraft()).map((e) => e.step);
    expect(steps).toEqual(["deployment", "queryType", "filtering", "dataset"]);
  });

  it("enforces ranges and integer constraints from the schema", () => {
    const draft = validHybridFiltered();
    draft.index.overrides = { m: 2.5 };
    draft.query.overrides = { top_k: 5000 };
    const errors = validateConfig(mockSchema, draft);
    expect(errors).toEqual([
      expect.objectContaining({ step: "index", field: "m" }),
      expect.objectContaining({ step: "review", field: "top_k" }),
    ]);
  });

  it("requires a payload index only when the schema says so", () => {
    const draft = validHybridFiltered();
    expect(validateConfig(mockSchema, draft)).toEqual([]);
    const strict = structuredClone(mockSchema);
    strict.index.payloadIndex.requiredWhenFiltered = true;
    expect(validateConfig(strict, draft)).toEqual([expect.objectContaining({ step: "index", field: "payloadFields" })]);
  });

  it("rejects options the service marks unavailable, using its reason", () => {
    const schema = structuredClone(mockSchema);
    schema.queryTypes = schema.queryTypes.map((q) =>
      q.id === "hybrid" ? { ...q, available: false, unavailableReason: "Hybrid execution is not implemented." } : q,
    );
    expect(validateConfig(schema, validHybridFiltered())).toContainEqual({
      step: "queryType",
      field: "queryType",
      message: "Hybrid execution is not implemented.",
    });
  });
});

describe("reconcile: unavailable options", () => {
  it("clears a restored selection the service no longer offers or can't run", () => {
    const schema = structuredClone(mockSchema);
    schema.deploymentModes = schema.deploymentModes.map((m) =>
      m.id === "cluster" ? { ...m, available: false } : m,
    );
    schema.filterModes = schema.filterModes.filter((m) => m.id !== "filtered");
    const { draft, resets } = reconcile(schema, { ...validHybridFiltered(), deploymentMode: "cluster" });
    expect(draft.deploymentMode).toBeNull();
    expect(draft.filterMode).toBeNull();
    expect(resets).toContain('Deployment mode "Cluster" was cleared: Not available on this benchmark service.');
    expect(resets.some((r) => r.startsWith('Filtering mode "filtered" was cleared'))).toBe(true);
  });
});

describe("reconcile", () => {
  it("clears an incompatible dataset and everything that depended on it", () => {
    const draft = validHybridFiltered();
    draft.quantization = { technique: "scalar", overrides: { always_ram: true } };
    draft.index = { overrides: { m: 32 }, payloadFields: ["language"] };
    draft.query.overrides = { quantization_oversampling: 2, fusion: "dbsf", top_k: 20 };

    const { draft: next, resets } = reconcile(mockSchema, { ...draft, queryType: "dense", filterMode: "unfiltered" });
    // wiki-hybrid supports dense + unfiltered, so only hybrid-only query params go.
    expect(next.dataset?.id).toBe("wiki-hybrid-768-1m-filters");
    expect(next.query.overrides).toEqual({ quantization_oversampling: 2, top_k: 20 });
    expect(resets).toEqual(["Query overrides reset: fusion."]);

    const sparse = reconcile(mockSchema, { ...draft, queryType: "sparse", dataset: ds("msmarco-splade-500k") });
    expect(sparse.draft.dataset).toBeNull();
    expect(sparse.draft.quantization).toEqual({ technique: null, overrides: {} });
    expect(sparse.draft.index).toEqual({ overrides: {}, payloadFields: [] });
    expect(sparse.draft.query.overrides).toEqual({ top_k: 20 });
    expect(sparse.resets.length).toBeGreaterThanOrEqual(4);
  });

  it("drops payload fields that aren't filterable when switching to filtered mode", () => {
    const draft: DraftConfig = {
      ...emptyDraft(),
      queryType: "dense",
      filterMode: "unfiltered",
      dataset: ds("h-and-m-2048-angular-filters"),
      index: { overrides: {}, payloadFields: ["price", "detail_desc"] },
    };
    const { draft: next, resets } = reconcile(mockSchema, { ...draft, filterMode: "filtered" });
    expect(next.index.payloadFields).toEqual(["price"]);
    expect(resets).toEqual(["Payload index fields removed: detail_desc."]);
  });

  it("removes quantization-only query params when quantization is turned off", () => {
    const draft = validHybridFiltered();
    draft.quantization.technique = "binary";
    draft.query.overrides = { quantization_rescore: false };
    expect(queryParams(mockSchema, draft).some((p) => p.key === "quantization_rescore")).toBe(true);
    const { draft: next } = reconcile(mockSchema, { ...draft, quantization: { technique: null, overrides: {} } });
    expect(next.query.overrides).toEqual({});
  });
});

describe("deployment mode", () => {
  const cluster = (shard_number: number | null, replication_factor: number | null): DraftConfig => ({
    ...validHybridFiltered(),
    deploymentMode: "cluster",
    topology: { shard_number, replication_factor },
  });
  const topologyErrors = (draft: DraftConfig, schema: BenchmarkSchema = mockSchema) =>
    validateConfig(schema, draft).filter((e) => e.step === "clusterTopology");

  it("includes the cluster topology step only on the cluster path", () => {
    const ids = (mode: Parameters<typeof stepPath>[0]) => stepPath(mode).map((s) => s.id);
    expect(ids("standalone")).toEqual(["deployment", "queryType", "filtering", "dataset", "quantization", "index", "review"]);
    expect(ids("cluster")).toEqual([
      "deployment",
      "clusterTopology",
      "queryType",
      "filtering",
      "dataset",
      "quantization",
      "index",
      "review",
    ]);
    expect(ids(null)).toEqual(ids("standalone"));
  });

  it("requires both topology values for cluster mode and supplies no defaults", () => {
    expect(topologyErrors(cluster(null, null))).toEqual([
      { step: "clusterTopology", field: "shard_number", message: "Number of shards is required." },
      { step: "clusterTopology", field: "replication_factor", message: "Replicas per shard is required." },
    ]);
    expect(topologyErrors(cluster(4, 2))).toEqual([]);
  });

  it.each([0, -1, 1.5, Number.NaN])("rejects %s as a non-positive-integer topology value", (value) => {
    expect(topologyErrors(cluster(value, 1))).toEqual([
      expect.objectContaining({ field: "shard_number", message: "Number of shards must be a positive whole number." }),
    ]);
  });

  it("applies limits and defaults only when the schema provides them", () => {
    const schema: BenchmarkSchema = {
      ...mockSchema,
      clusterTopology: { shard_number: { max: 8 }, replication_factor: { min: 2, default: 3 } },
    };
    expect(topologyErrors(cluster(16, 1), schema).map((e) => e.message)).toEqual([
      "Number of shards must be at most 8.",
      "Replicas per shard must be at least 2.",
    ]);
    expect(topologyErrors(cluster(4, null), schema)).toEqual([]);
    expect(buildPayload(schema, cluster(4, null)).deployment).toEqual({
      mode: "cluster",
      shard_number: 4,
      replication_factor: 3,
    });
  });

  it("ignores topology values while standalone", () => {
    expect(validateConfig(mockSchema, { ...cluster(null, null), deploymentMode: "standalone" })).toEqual([]);
  });

  it("keeps valid topology but clears invalid values when switching to standalone", () => {
    const { draft, resets } = reconcile(mockSchema, { ...cluster(4, 0), deploymentMode: "standalone" });
    expect(draft.topology).toEqual({ shard_number: 4, replication_factor: null });
    expect(resets).toEqual(["Replicas per shard (0) was cleared because it isn't a valid value."]);

    const back = reconcile(mockSchema, { ...draft, deploymentMode: "cluster" });
    expect(back.draft.topology).toEqual({ shard_number: 4, replication_factor: null });
    expect(back.resets).toEqual([]);
  });

  it("does not prune invalid values while the user is still editing them in cluster mode", () => {
    expect(reconcile(mockSchema, cluster(0, 2)).draft.topology).toEqual({ shard_number: 0, replication_factor: 2 });
  });

  it("serializes cluster topology and omits it for standalone", () => {
    expect(buildPayload(mockSchema, cluster(6, 2)).deployment).toEqual({
      mode: "cluster",
      shard_number: 6,
      replication_factor: 2,
    });
    const standalone = buildPayload(mockSchema, { ...cluster(6, 2), deploymentMode: "standalone" });
    expect(standalone.deployment).toEqual({ mode: "standalone" });
    expect(JSON.stringify(standalone)).not.toMatch(/shard_number|replication_factor/);
  });

  it("refuses to build a payload without a deployment mode", () => {
    expect(() => buildPayload(mockSchema, { ...validHybridFiltered(), deploymentMode: null })).toThrow();
  });
});

describe("configFingerprint", () => {
  it("is null for incomplete configs and changes with any submitted setting", () => {
    expect(configFingerprint(mockSchema, emptyDraft())).toBeNull();
    const draft = validHybridFiltered();
    const base = configFingerprint(mockSchema, draft);
    expect(base).toBe(JSON.stringify(buildPayload(mockSchema, draft)));
    expect(configFingerprint(mockSchema, validHybridFiltered())).toBe(base);
    expect(configFingerprint(mockSchema, { ...draft, query: { overrides: { top_k: 11 } } })).not.toBe(base);
    expect(configFingerprint(mockSchema, { ...draft, index: { ...draft.index, payloadFields: ["language"] } })).not.toBe(base);
  });

  it("ignores topology retained while standalone, since it isn't submitted", () => {
    const draft = validHybridFiltered();
    expect(configFingerprint(mockSchema, { ...draft, topology: { shard_number: 3, replication_factor: 2 } })).toBe(
      configFingerprint(mockSchema, draft),
    );
  });
});

describe("formatBytes", () => {
  it("formats binary units", () => {
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(8 * 1024 ** 3)).toBe("8 GiB");
    expect(formatBytes(1.5 * 1024 ** 4)).toBe("1.5 TiB");
  });
});

describe("buildPayload", () => {
  it("separates overrides from effective values", () => {
    const draft = validHybridFiltered();
    draft.index.overrides = { m: 32 };
    const payload = buildPayload(mockSchema, draft);
    expect(payload.index.overrides).toEqual({ m: 32 });
    expect(payload.index.effective).toMatchObject({ m: 32, ef_construct: 100 });
    expect(payload.quantization).toEqual({ technique: null, overrides: {}, effective: {} });
    expect(payload.query.effective).toMatchObject({ top_k: 10, fusion: "rrf" });
    expect(payload.index.payloadIndexFields).toEqual([]);
  });
});
