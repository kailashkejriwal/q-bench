import type {
  ApiFieldError,
  BenchmarkSchema,
  Dataset,
  DraftConfig,
  FilterMode,
  OptionDescriptor,
  Overrides,
  ParamSpec,
  ParamValue,
  PayloadField,
  QuantizationTechnique,
  QueryType,
  ResolvedParam,
  DeploymentMode,
  DeploymentPayload,
  RunPayload,
  StepId,
  TopologyField,
} from "./types";

export interface StepMeta {
  id: StepId;
  title: string;
  short: string;
}

export const ALL_STEPS: StepMeta[] = [
  { id: "deployment", title: "Deployment mode", short: "Deploy" },
  { id: "clusterTopology", title: "Cluster topology", short: "Topology" },
  { id: "queryType", title: "Query type", short: "Query" },
  { id: "filtering", title: "Filtering", short: "Filter" },
  { id: "dataset", title: "Dataset", short: "Dataset" },
  { id: "quantization", title: "Quantization", short: "Quant." },
  { id: "index", title: "Index configuration", short: "Index" },
  { id: "review", title: "Query configuration & review", short: "Review" },
];

/** Steps for the selected deployment path. Cluster topology is only part of the cluster path. */
export function stepPath(mode: DeploymentMode | null): StepMeta[] {
  return ALL_STEPS.filter((s) => s.id !== "clusterTopology" || mode === "cluster");
}

export const TOPOLOGY_FIELDS: { key: TopologyField; label: string; description: string }[] = [
  {
    key: "shard_number",
    label: "Number of shards",
    description: "Maps to Qdrant shard_number: how many shards the benchmark collection is split into across the cluster.",
  },
  {
    key: "replication_factor",
    label: "Replicas per shard",
    description:
      "Maps to Qdrant replication_factor: total copies of each shard, including the original. 1 means no additional replicas.",
  },
];

export function emptyDraft(): DraftConfig {
  return {
    deploymentMode: null,
    topology: { shard_number: null, replication_factor: null },
    queryType: null,
    filterMode: null,
    dataset: null,
    quantization: { technique: null, overrides: {} },
    index: { overrides: {}, payloadFields: [] },
    query: { overrides: {} },
  };
}

export function compareVersions(a: string, b: string): number {
  const pa = a.split(".").map((n) => parseInt(n, 10) || 0);
  const pb = b.split(".").map((n) => parseInt(n, 10) || 0);
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (pa[i] ?? 0) - (pb[i] ?? 0);
    if (d !== 0) return d;
  }
  return 0;
}

export function isDatasetCompatible(
  dataset: Dataset,
  queryType: QueryType | null,
  filterMode: FilterMode | null,
): boolean {
  if (queryType && !dataset.supportedQueryTypes.includes(queryType)) return false;
  if (filterMode === "filtered" && !dataset.supportsFiltering) return false;
  return true;
}

export function availableTechniques(
  schema: BenchmarkSchema,
  queryType: QueryType | null,
  dataset: Dataset | null,
): QuantizationTechnique[] {
  if (!queryType || !dataset) return [];
  return schema.quantization.techniques.filter(
    (t) =>
      t.appliesTo.includes(queryType) &&
      dataset.supportedQuantization.includes(t.id) &&
      compareVersions(schema.qdrantVersion, t.minQdrantVersion) >= 0,
  );
}

export function applicableParams(
  specs: ParamSpec[],
  ctx: { queryType: QueryType | null; quantizationEnabled?: boolean },
): ParamSpec[] {
  return specs.filter(
    (s) =>
      (!s.appliesTo || (ctx.queryType !== null && s.appliesTo.includes(ctx.queryType))) &&
      (!s.requiresQuantization || ctx.quantizationEnabled),
  );
}

export function selectablePayloadFields(dataset: Dataset | null, filterMode: FilterMode | null): PayloadField[] {
  if (!dataset) return [];
  return filterMode === "filtered" ? dataset.payloadFields.filter((f) => f.filterable) : dataset.payloadFields;
}

export function techniqueFor(schema: BenchmarkSchema, draft: DraftConfig): QuantizationTechnique | null {
  if (!draft.quantization.technique) return null;
  return schema.quantization.techniques.find((t) => t.id === draft.quantization.technique) ?? null;
}

export function indexParams(schema: BenchmarkSchema, draft: DraftConfig): ParamSpec[] {
  return applicableParams(schema.index.params, { queryType: draft.queryType });
}

export function queryParams(schema: BenchmarkSchema, draft: DraftConfig): ParamSpec[] {
  return applicableParams(schema.query.params, {
    queryType: draft.queryType,
    quantizationEnabled: draft.quantization.technique !== null,
  });
}

export function resolveParams(specs: ParamSpec[], overrides: Overrides): Record<string, ResolvedParam> {
  const out: Record<string, ResolvedParam> = {};
  for (const s of specs) {
    out[s.key] =
      s.key in overrides ? { value: overrides[s.key], source: "override" } : { value: s.default, source: "default" };
  }
  return out;
}

export function validateParam(spec: ParamSpec, value: ParamValue): string | null {
  switch (spec.type) {
    case "integer":
    case "number":
      if (typeof value !== "number" || Number.isNaN(value)) return `${spec.label} must be a number.`;
      if (spec.type === "integer" && !Number.isInteger(value)) return `${spec.label} must be a whole number.`;
      if (value < spec.min || value > spec.max) return `${spec.label} must be between ${spec.min} and ${spec.max}.`;
      return null;
    case "boolean":
      return typeof value === "boolean" ? null : `${spec.label} must be true or false.`;
    case "enum":
      return spec.options.some((o) => o.value === value) ? null : `${spec.label} has an unsupported value.`;
  }
}

export function topologyLabel(field: TopologyField): string {
  return TOPOLOGY_FIELDS.find((f) => f.key === field)!.label;
}

/** The value that will be submitted: the user's entry, else a schema-provided default, else null (required). */
export function resolveTopology(
  schema: BenchmarkSchema,
  draft: DraftConfig,
  field: TopologyField,
): { value: number; source: "default" | "override" } | null {
  const entered = draft.topology[field];
  if (entered !== null) return { value: entered, source: "override" };
  const fallback = schema.clusterTopology?.[field]?.default;
  return fallback === undefined ? null : { value: fallback, source: "default" };
}

export function validateTopologyValue(schema: BenchmarkSchema, field: TopologyField, value: number | null): string | null {
  const label = topologyLabel(field);
  if (value === null) return `${label} is required.`;
  if (!Number.isSafeInteger(value) || value < 1) return `${label} must be a positive whole number.`;
  const { min, max } = schema.clusterTopology?.[field] ?? {};
  if (min !== undefined && value < min) return `${label} must be at least ${min}.`;
  if (max !== undefined && value > max) return `${label} must be at most ${max}.`;
  return null;
}

function validateOverrides(step: StepId, specs: ParamSpec[], overrides: Overrides): ApiFieldError[] {
  const errors: ApiFieldError[] = [];
  for (const [key, value] of Object.entries(overrides)) {
    const spec = specs.find((s) => s.key === key);
    if (!spec) {
      errors.push({ step, field: key, message: `${key} is not supported for this configuration.` });
      continue;
    }
    const msg = validateParam(spec, value);
    if (msg) errors.push({ step, field: key, message: msg });
  }
  return errors;
}

export const UNAVAILABLE_OPTION_REASON = "Not available on this benchmark service.";

/** Why a selected schema option can't be submitted, or null when it is offered and available. */
function optionProblem(options: OptionDescriptor<string>[], id: string | null, noun: string): string | null {
  if (!id) return null;
  const option = options.find((o) => o.id === id);
  if (!option) return `The selected ${noun} isn't offered by the benchmark service.`;
  if (option.available === false) return option.unavailableReason || UNAVAILABLE_OPTION_REASON;
  return null;
}

const MODE_FIELDS = [
  { field: "deploymentMode", step: "deployment", noun: "deployment mode", options: (s: BenchmarkSchema) => s.deploymentModes },
  { field: "queryType", step: "queryType", noun: "query type", options: (s: BenchmarkSchema) => s.queryTypes },
  { field: "filterMode", step: "filtering", noun: "filtering mode", options: (s: BenchmarkSchema) => s.filterModes },
] as const;

export function validateConfig(schema: BenchmarkSchema, draft: DraftConfig): ApiFieldError[] {
  const errors: ApiFieldError[] = [];
  for (const m of MODE_FIELDS) {
    const message = optionProblem(m.options(schema), draft[m.field], m.noun);
    if (message) errors.push({ step: m.step, field: m.field, message });
  }
  if (!draft.deploymentMode) {
    errors.push({ step: "deployment", field: "deploymentMode", message: "Select a deployment mode." });
  } else if (draft.deploymentMode === "cluster") {
    for (const { key } of TOPOLOGY_FIELDS) {
      const message = validateTopologyValue(schema, key, resolveTopology(schema, draft, key)?.value ?? null);
      if (message) errors.push({ step: "clusterTopology", field: key, message });
    }
  }
  if (!draft.queryType) errors.push({ step: "queryType", field: "queryType", message: "Select a query type." });
  if (!draft.filterMode) errors.push({ step: "filtering", field: "filterMode", message: "Select a filtering mode." });
  if (!draft.dataset) {
    errors.push({ step: "dataset", field: "dataset", message: "Select a dataset." });
  } else if (!isDatasetCompatible(draft.dataset, draft.queryType, draft.filterMode)) {
    errors.push({ step: "dataset", field: "dataset", message: "Selected dataset is not compatible with this workload." });
  }

  const technique = techniqueFor(schema, draft);
  if (draft.quantization.technique) {
    const allowed = availableTechniques(schema, draft.queryType, draft.dataset);
    if (!technique || !allowed.some((t) => t.id === technique.id)) {
      errors.push({ step: "quantization", field: "technique", message: "Quantization technique is not supported." });
    }
  }
  errors.push(...validateOverrides("quantization", technique?.options ?? [], draft.quantization.overrides));

  errors.push(...validateOverrides("index", indexParams(schema, draft), draft.index.overrides));
  const allowedFields = new Set(selectablePayloadFields(draft.dataset, draft.filterMode).map((f) => f.name));
  for (const f of draft.index.payloadFields) {
    if (!allowedFields.has(f)) errors.push({ step: "index", field: "payloadFields", message: `Payload field "${f}" is not available.` });
  }
  if (
    draft.filterMode === "filtered" &&
    schema.index.payloadIndex.requiredWhenFiltered &&
    draft.index.payloadFields.length === 0
  ) {
    errors.push({ step: "index", field: "payloadFields", message: "Select at least one payload field to index for filtered runs." });
  }

  errors.push(...validateOverrides("review", queryParams(schema, draft), draft.query.overrides));
  return errors;
}

function pick(overrides: Overrides, keys: Set<string>): { kept: Overrides; dropped: string[] } {
  const kept: Overrides = {};
  const dropped: string[] = [];
  for (const [k, v] of Object.entries(overrides)) {
    if (keys.has(k)) kept[k] = v;
    else dropped.push(k);
  }
  return { kept, dropped };
}

/**
 * Prunes downstream values that are no longer compatible with upstream choices.
 * Returns the cleaned draft plus human-readable descriptions of what was reset.
 */
export function reconcile(schema: BenchmarkSchema, input: DraftConfig): { draft: DraftConfig; resets: string[] } {
  const resets: string[] = [];
  const draft: DraftConfig = structuredClone(input);

  for (const m of MODE_FIELDS) {
    const problem = optionProblem(m.options(schema), draft[m.field], m.noun);
    if (problem) {
      const label = m.options(schema).find((o) => o.id === draft[m.field])?.label ?? draft[m.field];
      resets.push(`${m.noun[0].toUpperCase()}${m.noun.slice(1)} "${label}" was cleared: ${problem}`);
      draft[m.field] = null;
    }
  }

  // Hidden topology values can't be corrected outside cluster mode, so only valid ones are kept for a switch back.
  if (draft.deploymentMode !== "cluster") {
    for (const { key } of TOPOLOGY_FIELDS) {
      const value = draft.topology[key];
      if (value !== null && validateTopologyValue(schema, key, value)) {
        resets.push(`${topologyLabel(key)} (${value}) was cleared because it isn't a valid value.`);
        draft.topology[key] = null;
      }
    }
  }

  if (draft.dataset && !isDatasetCompatible(draft.dataset, draft.queryType, draft.filterMode)) {
    resets.push(`Dataset "${draft.dataset.name}" was cleared because it doesn't support this query type or filtering mode.`);
    draft.dataset = null;
  }

  if (draft.quantization.technique) {
    const allowed = availableTechniques(schema, draft.queryType, draft.dataset);
    if (!allowed.some((t) => t.id === draft.quantization.technique)) {
      const label = techniqueFor(schema, draft)?.label ?? draft.quantization.technique;
      resets.push(`Quantization was reset to none because ${label} is not supported for the current selection.`);
      draft.quantization = { technique: null, overrides: {} };
    }
  }
  const technique = techniqueFor(schema, draft);
  const q = pick(draft.quantization.overrides, new Set((technique?.options ?? []).map((o) => o.key)));
  if (q.dropped.length && draft.quantization.technique) {
    resets.push(`Quantization options reset: ${q.dropped.join(", ")}.`);
  }
  draft.quantization.overrides = q.kept;

  const idx = pick(draft.index.overrides, new Set(indexParams(schema, draft).map((p) => p.key)));
  if (idx.dropped.length) resets.push(`Index overrides reset: ${idx.dropped.join(", ")}.`);
  draft.index.overrides = idx.kept;

  const allowedFields = new Set(selectablePayloadFields(draft.dataset, draft.filterMode).map((f) => f.name));
  const droppedFields = draft.index.payloadFields.filter((f) => !allowedFields.has(f));
  if (droppedFields.length) {
    resets.push(`Payload index fields removed: ${droppedFields.join(", ")}.`);
    draft.index.payloadFields = draft.index.payloadFields.filter((f) => allowedFields.has(f));
  }

  const qp = pick(draft.query.overrides, new Set(queryParams(schema, draft).map((p) => p.key)));
  if (qp.dropped.length) resets.push(`Query overrides reset: ${qp.dropped.join(", ")}.`);
  draft.query.overrides = qp.kept;

  return { draft, resets };
}

function buildDeployment(schema: BenchmarkSchema, draft: DraftConfig): DeploymentPayload {
  if (draft.deploymentMode === "standalone") return { mode: "standalone" };
  const shards = resolveTopology(schema, draft, "shard_number");
  const replicas = resolveTopology(schema, draft, "replication_factor");
  if (draft.deploymentMode !== "cluster" || !shards || !replicas) {
    throw new Error("Cannot build payload from an incomplete configuration.");
  }
  return { mode: "cluster", shard_number: shards.value, replication_factor: replicas.value };
}

export function buildPayload(schema: BenchmarkSchema, draft: DraftConfig): RunPayload {
  if (!draft.queryType || !draft.filterMode || !draft.dataset) {
    throw new Error("Cannot build payload from an incomplete configuration.");
  }
  const deployment = buildDeployment(schema, draft);
  const effective = (specs: ParamSpec[], overrides: Overrides) =>
    Object.fromEntries(Object.entries(resolveParams(specs, overrides)).map(([k, r]) => [k, r.value]));
  const technique = techniqueFor(schema, draft);
  return {
    schemaVersion: schema.schemaVersion,
    qdrantVersion: schema.qdrantVersion,
    deployment,
    queryType: draft.queryType,
    filterMode: draft.filterMode,
    datasetId: draft.dataset.id,
    quantization: {
      technique: draft.quantization.technique,
      overrides: { ...draft.quantization.overrides },
      effective: technique ? effective(technique.options, draft.quantization.overrides) : {},
    },
    index: {
      overrides: { ...draft.index.overrides },
      effective: effective(indexParams(schema, draft), draft.index.overrides),
      payloadIndexFields: [...draft.index.payloadFields],
    },
    query: {
      overrides: { ...draft.query.overrides },
      effective: effective(queryParams(schema, draft), draft.query.overrides),
    },
  };
}

/**
 * Identity of a complete configuration as it would be submitted, or null while invalid.
 * Any change to the submitted payload changes the fingerprint, which invalidates a capacity estimate.
 */
export function configFingerprint(schema: BenchmarkSchema, draft: DraftConfig): string | null {
  if (validateConfig(schema, draft).length > 0) return null;
  return JSON.stringify(buildPayload(schema, draft));
}

export { formatBytes } from "./bytes";

export function formatValue(value: ParamValue): string {
  if (typeof value === "boolean") return value ? "true" : "false";
  return String(value);
}

export function formatCount(n: number): string {
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${+(n / 1_000).toFixed(1)}K`;
  return String(n);
}
