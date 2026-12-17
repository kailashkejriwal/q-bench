export type DeploymentMode = "standalone" | "cluster";
export type QueryType = "dense" | "sparse" | "hybrid";
export type FilterMode = "filtered" | "unfiltered";
export type TopologyField = "shard_number" | "replication_factor";
export type ParamValue = number | boolean | string;

interface ParamBase {
  key: string;
  label: string;
  description: string;
  /** Query types the parameter applies to. Omitted means all. */
  appliesTo?: QueryType[];
  /** Only shown when a quantization technique is enabled. */
  requiresQuantization?: boolean;
}

export interface NumberParamSpec extends ParamBase {
  type: "integer" | "number";
  min: number;
  max: number;
  step?: number;
  default: number;
}

export interface BooleanParamSpec extends ParamBase {
  type: "boolean";
  default: boolean;
}

export interface EnumParamSpec extends ParamBase {
  type: "enum";
  options: { value: string; label: string }[];
  default: string;
}

export type ParamSpec = NumberParamSpec | BooleanParamSpec | EnumParamSpec;

export interface QuantizationTechnique {
  id: string;
  label: string;
  description: string;
  minQdrantVersion: string;
  appliesTo: QueryType[];
  options: ParamSpec[];
}

export interface OptionDescriptor<T extends string> {
  id: T;
  label: string;
  description: string;
  /** False when the service advertises the option but cannot run it yet. Omitted means available. */
  available?: boolean;
  unavailableReason?: string;
}

/**
 * Optional service-provided constraints for a cluster topology field. Every property is optional:
 * when absent, the UI only requires a positive integer and never pre-fills a value.
 */
export interface TopologyConstraint {
  min?: number;
  max?: number;
  default?: number;
}

export interface BenchmarkSchema {
  schemaVersion: string;
  qdrantVersion: string;
  deploymentModes: OptionDescriptor<DeploymentMode>[];
  // TODO: the benchmark service has not defined shard/replica limits or defaults yet. Populate this
  // (e.g. from cluster node count) once it does; the UI already enforces whatever is provided here.
  clusterTopology?: Partial<Record<TopologyField, TopologyConstraint>>;
  queryTypes: OptionDescriptor<QueryType>[];
  filterModes: OptionDescriptor<FilterMode>[];
  quantization: { techniques: QuantizationTechnique[] };
  index: {
    params: ParamSpec[];
    payloadIndex: { requiredWhenFiltered: boolean };
  };
  query: { params: ParamSpec[] };
}

export interface SparseVectorParams {
  encoder?: string;
  model?: string;
  version?: string;
  tokenizer?: string;
  vocabulary?: string;
  idf?: string;
}

export interface DatasetVector {
  name: string;
  kind: "dense" | "sparse";
  dimensions?: number;
  distance?: "Cosine" | "Dot" | "Euclid" | "Manhattan";
  sparse?: SparseVectorParams;
}

export interface HybridProfile {
  fusion?: string;
  prefetchLimit?: number;
  denseVector?: string;
  sparseVector?: string;
}

export interface PayloadField {
  name: string;
  type: "keyword" | "integer" | "float" | "bool" | "geo" | "datetime" | "text";
  filterable: boolean;
}

export type DatasetLocalState = "ready" | "not_downloaded" | "downloading" | "failed";

/** Availability of a dataset on the benchmark host, as reported by GET /datasets and GET /datasets/{id}. */
export interface DatasetLocalStatus {
  status: DatasetLocalState;
  bytesDownloaded?: number;
  totalBytes?: number;
  /** Narrows "downloading". */
  phase?: "downloading" | "verifying" | "extracting";
  error?: string;
  verifiedAt?: string;
}

export interface Dataset {
  id: string;
  version?: string;
  name: string;
  description?: string;
  vectorCount: number;
  vectors: DatasetVector[];
  supportedQueryTypes: QueryType[];
  supportsFiltering: boolean;
  payloadFields: PayloadField[];
  supportedQuantization: string[];
  downloadSizeBytes?: number;
  sparseProfile?: SparseVectorParams;
  hybridProfile?: HybridProfile;
  /** Live host state; not persisted in the draft because the service is the source of truth. */
  local?: DatasetLocalStatus;
}

export type Overrides = Record<string, ParamValue>;

export interface DraftConfig {
  deploymentMode: DeploymentMode | null;
  /** Retained while in standalone mode so switching back can restore valid values; never submitted for standalone. */
  topology: Record<TopologyField, number | null>;
  queryType: QueryType | null;
  filterMode: FilterMode | null;
  dataset: Dataset | null;
  quantization: { technique: string | null; overrides: Overrides };
  index: { overrides: Overrides; payloadFields: string[] };
  query: { overrides: Overrides };
}

export interface ResolvedParam {
  value: ParamValue;
  source: "default" | "override";
}

// TODO: confirm with the benchmark service that `deployment` is accepted and whether adding it
// requires bumping `schemaVersion`.
export type DeploymentPayload =
  | { mode: "standalone" }
  | { mode: "cluster"; shard_number: number; replication_factor: number };

export interface RunPayload {
  schemaVersion: string;
  qdrantVersion: string;
  deployment: DeploymentPayload;
  queryType: QueryType;
  filterMode: FilterMode;
  datasetId: string;
  quantization: {
    technique: string | null;
    overrides: Overrides;
    effective: Record<string, ParamValue>;
  };
  index: {
    overrides: Overrides;
    effective: Record<string, ParamValue>;
    payloadIndexFields: string[];
  };
  query: {
    overrides: Overrides;
    effective: Record<string, ParamValue>;
  };
}

export interface ResourceRequirements {
  cpuCores: number;
  ramBytes: number;
  diskBytes: number;
}

/**
 * Response of POST {base}/capacity-estimates for a RunPayload.
 * TODO: no production estimator exists yet. The benchmark service needs to own this endpoint; reliable
 * estimates also need inputs the catalog/config don't carry today (average payload size, vector datatype,
 * sparse non-zero counts, storage placement, and a load target such as QPS/concurrency for CPU).
 */
export interface CapacityEstimate {
  /** "mock" responses are development placeholders and must never be presented as real estimates. */
  source: "estimator" | "mock";
  estimatorVersion?: string;
  /** Total requirements for the whole deployment. */
  total: ResourceRequirements;
  /** Per-node requirements, when the estimator models a cluster topology. */
  perNode?: ResourceRequirements;
  assumptions: string[];
  limitations: string[];
}

export interface RunResponse {
  runId: string;
  status: string;
}

export type RunStatus =
  | "queued"
  | "preparing"
  | "starting_qdrant"
  | "ingesting"
  | "warming_up"
  | "benchmarking"
  | "scoring"
  | "completed"
  | "failed"
  | "cancelled";

export interface RunProgress {
  stage: string;
  done: number;
  total: number;
}

export interface RunView {
  runId: string;
  status: RunStatus;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  error?: string;
  datasetId?: string;
  queryType?: string;
  filterMode?: string;
  progress?: RunProgress;
  latestMetrics?: unknown;
  report?: unknown;
}

export interface HostInfo {
  hostname?: string;
  os: string;
  arch: string;
  cpuCores: number;
  cpuModel?: string;
  memoryTotalBytes?: number;
  memoryAvailableBytes?: number;
  diskTotalBytes?: number;
  diskFreeBytes?: number;
  diskUsedBytes?: number;
  goVersion?: string;
  qdrantCpus?: string;
  qdrantMemory?: string;
}

// Full report shape mirrored from backend/internal/contract.Report for Excel export.
export interface ReportIngestResult {
  points: number;
  uploadSeconds: number;
  indexingSeconds: number;
  indexedVectorCount: number;
}
export interface ReportLatencySummary {
  count: number;
  meanMs: number;
  p50Ms: number;
  p95Ms: number;
  p99Ms: number;
  maxMs: number;
}
export interface ReportBenchmarkResult {
  queries: number;
  errors: number;
  parallel: number;
  durationSeconds: number;
  throughputQps: number;
  latency: ReportLatencySummary;
}
export interface ReportAccuracy {
  available: boolean;
  reason?: string;
  k?: number;
  queries?: number;
  skippedQueries?: number;
  meanRecall?: number;
  meanNdcg?: number;
}
export interface ReportResourceSummary {
  qdrantPeakCpuPercent?: number;
  qdrantPeakMemoryBytes?: number;
  qdrantStorageBytes?: number;
  hostPeakCpuPercent?: number;
  hostPeakMemoryBytes?: number;
  loadGeneratorPeakCpuPercent?: number;
  loadGeneratorMaxRssBytes?: number;
  unavailable?: string[];
}
export interface ReportSample {
  time: string;
  qdrant?: { cpuPercent: number; memoryBytes: number; memoryLimitBytes?: number; blockReadBytes: number; blockWriteBytes: number };
  host?: { cpuPercent: number; memoryUsedBytes: number; memoryTotalBytes: number };
  disk?: { dataDirFsUsedBytes: number; dataDirFsFreeBytes: number; qdrantStorageBytes?: number; readBytes?: number; writeBytes?: number };
  loadGenerator?: { cpuPercent: number; maxRssBytes: number };
}
export interface Report {
  runId: string;
  specVersion: string;
  status: RunStatus;
  config: RunPayload;
  resolved: {
    queryType: string;
    filterMode: string;
    deploymentMode: string;
    quantization?: { technique: string; options: Record<string, ParamValue> } | null;
    index: Record<string, ParamValue>;
    payloadIndexFields?: { name: string; type: string }[] | null;
    query: Record<string, ParamValue>;
  };
  dataset: {
    id: string;
    version: string;
    checksum: string;
    vectors: DatasetVector[];
    groundTruth?: { neighbors: number; filtered: boolean };
    sparseProfile?: SparseVectorParams;
    hybridProfile?: HybridProfile;
  };
  qdrantVersion?: string;
  qdrantImage?: string;
  executionMode: string;
  environmentNotes: string[];
  startedAt: string;
  finishedAt: string;
  ingest?: ReportIngestResult;
  benchmark?: ReportBenchmarkResult;
  accuracy: ReportAccuracy;
  resources: ReportResourceSummary;
  timeSeries: ReportSample[];
  warnings: string[];
  errors: string[];
}

export interface ApiFieldError {
  step: StepId;
  field: string;
  message: string;
}

export type StepId =
  | "deployment"
  | "clusterTopology"
  | "queryType"
  | "filtering"
  | "dataset"
  | "quantization"
  | "index"
  | "review";

// ---- Chat assistant (GET/POST /chat/*) ----

export interface ChatStatus {
  enabled: boolean;
  mode: "live" | "mock" | "disabled";
  message?: string;
}

export interface ChatModel {
  id: string;
  displayName?: string;
  toolSupport?: "verified" | "unverified" | "unsupported";
}

export interface ChatModelsDiagnostics {
  rawCount: number;
  offeredCount: number;
  filteredNonChat: number;
  filteredDuplicate: number;
  unverifiedToolCount: number;
  source: string;
  filterReason?: string;
}

/** Every chat model the gateway reports for the current NuToken; unverified counts models not on the reviewed tool list. */
export interface ChatModelsResponse {
  models: ChatModel[];
  defaultModel?: string;
  unverified: number;
  diagnostics?: ChatModelsDiagnostics;
}

/** A backend tool call that actually ran during the turn. */
export interface ChatActivity {
  tool: string;
  label: string;
  status: "ok" | "error";
}

export interface ChatProposal {
  id: string;
  payload: RunPayload;
  dataset: Dataset;
  /** True when the configuration passes full validation, including the dataset being downloaded. */
  ready: boolean;
  blockers?: ApiFieldError[];
}

export interface ChatTurn {
  sessionId: string;
  content: string;
  activities: ChatActivity[];
  proposal?: ChatProposal;
  runId?: string;
}

export interface ChatConfirmResult {
  runId: string;
  status?: string;
  created: boolean;
}

