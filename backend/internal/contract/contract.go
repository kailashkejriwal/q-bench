// Package contract defines the JSON shapes shared with the Next.js UI (see lib/types.ts) and between
// backend components. Field names follow the UI so it can adopt this backend without renaming anything.
package contract

import "time"

// ---- Schema (GET /schema) ----

type ParamSpec struct {
	Key                  string       `json:"key"`
	Label                string       `json:"label"`
	Description          string       `json:"description"`
	Type                 string       `json:"type"` // integer | number | boolean | enum
	Min                  *float64     `json:"min,omitempty"`
	Max                  *float64     `json:"max,omitempty"`
	Step                 *float64     `json:"step,omitempty"`
	Default              any          `json:"default"`
	Options              []EnumOption `json:"options,omitempty"`
	AppliesTo            []string     `json:"appliesTo,omitempty"`
	RequiresQuantization bool         `json:"requiresQuantization,omitempty"`
}

type EnumOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	// Available is false for options the UI should show but this backend cannot run yet; nil means available.
	Available         *bool  `json:"available,omitempty"`
	UnavailableReason string `json:"unavailableReason,omitempty"`
}

func (o Option) IsAvailable() bool { return o.Available == nil || *o.Available }

type QuantizationTechnique struct {
	ID               string      `json:"id"`
	Label            string      `json:"label"`
	Description      string      `json:"description"`
	MinQdrantVersion string      `json:"minQdrantVersion"`
	AppliesTo        []string    `json:"appliesTo"`
	Options          []ParamSpec `json:"options"`
}

type Schema struct {
	SchemaVersion   string   `json:"schemaVersion"`
	QdrantVersion   string   `json:"qdrantVersion"`
	DeploymentModes []Option `json:"deploymentModes"`
	QueryTypes      []Option `json:"queryTypes"`
	FilterModes     []Option `json:"filterModes"`
	Quantization    struct {
		Techniques []QuantizationTechnique `json:"techniques"`
	} `json:"quantization"`
	Index struct {
		Params       []ParamSpec `json:"params"`
		PayloadIndex struct {
			RequiredWhenFiltered bool `json:"requiredWhenFiltered"`
		} `json:"payloadIndex"`
	} `json:"index"`
	Query struct {
		Params []ParamSpec `json:"params"`
	} `json:"query"`
}

// ---- Catalog / datasets ----

type SparseVectorParams struct {
	Encoder    string `json:"encoder,omitempty"`    // e.g. "SPLADE", "BM25"
	Model      string `json:"model,omitempty"`      // model id or BM25 implementation
	Version    string `json:"version,omitempty"`    // model/artifact version
	Tokenizer  string `json:"tokenizer,omitempty"`  // tokenizer/vocabulary id
	Vocabulary string `json:"vocabulary,omitempty"` // vocabulary checksum or size
	IDF        string `json:"idf,omitempty"`        // e.g. "dataset_idf", "none", "server_bm25"
}

type DatasetVector struct {
	Name       string               `json:"name"`
	Kind       string               `json:"kind"` // dense | sparse
	Dimensions int                  `json:"dimensions,omitempty"`
	Distance   string               `json:"distance,omitempty"` // Cosine | Dot | Euclid | Manhattan
	Sparse     *SparseVectorParams  `json:"sparse,omitempty"`
}

type PayloadField struct {
	Name       string `json:"name"`
	Type       string `json:"type"` // keyword | integer | float | bool | geo | datetime | text
	Filterable bool   `json:"filterable"`
}

type DatasetSource struct {
	URL       string `json:"url"`
	SizeBytes int64  `json:"sizeBytes"`
	// Checksum is "<algo>:<value>"; md5 values are base64 (as published by GCS x-goog-hash), sha256 values are hex.
	Checksum string `json:"checksum"`
	Format   string `json:"format"` // qdrant-benchmark-tgz
}

type GroundTruth struct {
	// Neighbors is the maximum number of exact nearest neighbours stored per test query. Filtered
	// queries may store fewer when their filter matches fewer points.
	Neighbors int `json:"neighbors"`
	// Filtered means the ground truth was computed with each query's filter conditions applied.
	Filtered bool `json:"filtered"`
}

// CatalogDataset is an approved dataset as declared in the catalog manifest.
type CatalogDataset struct {
	ID                    string          `json:"id"`
	Version               string          `json:"version"`
	Name                  string          `json:"name"`
	Description           string          `json:"description,omitempty"`
	VectorCount           int64           `json:"vectorCount,omitempty"`
	Vectors               []DatasetVector `json:"vectors"`
	SupportedQueryTypes   []string        `json:"supportedQueryTypes"`
	SupportsFiltering     bool            `json:"supportsFiltering"`
	PayloadFields         []PayloadField  `json:"payloadFields"`
	SupportedQuantization []string        `json:"supportedQuantization"`
	Source                DatasetSource   `json:"source"`
	GroundTruth           *GroundTruth    `json:"groundTruth,omitempty"`
	// Sparse/hybrid representation metadata (optional, versioned per PRD).
	SparseProfile *SparseVectorParams `json:"sparseProfile,omitempty"`
	HybridProfile *HybridProfile      `json:"hybridProfile,omitempty"`
}

type HybridProfile struct {
	Fusion        string `json:"fusion,omitempty"` // rrf | dbsf
	PrefetchLimit int    `json:"prefetchLimit,omitempty"`
	DenseVector   string `json:"denseVector,omitempty"`
	SparseVector  string `json:"sparseVector,omitempty"`
}

type LocalState string

const (
	LocalReady         LocalState = "ready"
	LocalNotDownloaded LocalState = "not_downloaded"
	LocalDownloading   LocalState = "downloading"
	LocalFailed        LocalState = "failed"
)

type LocalStatus struct {
	Status          LocalState `json:"status"`
	BytesDownloaded int64      `json:"bytesDownloaded,omitempty"`
	TotalBytes      int64      `json:"totalBytes,omitempty"`
	// Phase narrows "downloading": downloading | verifying | extracting | cancelling.
	Phase string `json:"phase,omitempty"`
	// Cancelled marks a not_downloaded dataset whose last download was cancelled by a user; partial data is kept
	// unverified so a retry can resume.
	Cancelled  bool       `json:"cancelled,omitempty"`
	Error      string     `json:"error,omitempty"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
}

// Dataset is the API view: catalog metadata (UI Dataset shape) plus local availability.
type Dataset struct {
	ID                    string          `json:"id"`
	Version               string          `json:"version"`
	Name                  string          `json:"name"`
	Description           string          `json:"description,omitempty"`
	VectorCount           int64           `json:"vectorCount,omitempty"`
	Vectors               []DatasetVector `json:"vectors"`
	SupportedQueryTypes   []string        `json:"supportedQueryTypes"`
	SupportsFiltering     bool            `json:"supportsFiltering"`
	PayloadFields         []PayloadField  `json:"payloadFields"`
	SupportedQuantization []string        `json:"supportedQuantization"`
	DownloadSizeBytes     int64           `json:"downloadSizeBytes,omitempty"`
	GroundTruth           *GroundTruth    `json:"groundTruth,omitempty"`
	Local                 LocalStatus     `json:"local"`
}

func (d CatalogDataset) View(local LocalStatus) Dataset {
	return Dataset{
		ID: d.ID, Version: d.Version, Name: d.Name, Description: d.Description, VectorCount: d.VectorCount,
		Vectors: d.Vectors, SupportedQueryTypes: d.SupportedQueryTypes, SupportsFiltering: d.SupportsFiltering,
		PayloadFields: d.PayloadFields, SupportedQuantization: d.SupportedQuantization,
		DownloadSizeBytes: d.Source.SizeBytes, GroundTruth: d.GroundTruth, Local: local,
	}
}

// ---- Run submission (POST /runs) — mirrors RunPayload in the UI ----

type Deployment struct {
	Mode              string `json:"mode"`
	ShardNumber       *int   `json:"shard_number,omitempty"`
	ReplicationFactor *int   `json:"replication_factor,omitempty"`
}

type RunPayload struct {
	SchemaVersion string     `json:"schemaVersion"`
	QdrantVersion string     `json:"qdrantVersion"`
	Deployment    Deployment `json:"deployment"`
	QueryType     string     `json:"queryType"`
	FilterMode    string     `json:"filterMode"`
	DatasetID     string     `json:"datasetId"`
	Quantization  struct {
		Technique *string        `json:"technique"`
		Overrides map[string]any `json:"overrides"`
		Effective map[string]any `json:"effective"`
	} `json:"quantization"`
	Index struct {
		Overrides          map[string]any `json:"overrides"`
		Effective          map[string]any `json:"effective"`
		PayloadIndexFields []string       `json:"payloadIndexFields"`
	} `json:"index"`
	Query struct {
		Overrides map[string]any `json:"overrides"`
		Effective map[string]any `json:"effective"`
	} `json:"query"`
}

type FieldError struct {
	Step    string `json:"step"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ResolvedConfig is the server-side effective configuration derived from the payload and schema defaults.
// It is what executors act on; the raw payload is retained alongside it for reproducibility.
type ResolvedConfig struct {
	QueryType          string         `json:"queryType"`
	FilterMode         string         `json:"filterMode"`
	DeploymentMode     string         `json:"deploymentMode"`
	Quantization       *Quantization  `json:"quantization"`
	Index              map[string]any `json:"index"`
	PayloadIndexFields []PayloadField `json:"payloadIndexFields"`
	Query              map[string]any `json:"query"`
}

type Quantization struct {
	Technique string         `json:"technique"`
	Options   map[string]any `json:"options"`
}

// RunSpec is the versioned, executor-agnostic unit of work. A remote executor receives exactly this.
type RunSpec struct {
	SpecVersion string         `json:"specVersion"`
	RunID       string         `json:"runId"`
	Payload     RunPayload     `json:"payload"`
	Resolved    ResolvedConfig `json:"resolved"`
	Dataset     DatasetRef     `json:"dataset"`
}

type DatasetRef struct {
	ID            string               `json:"id"`
	Version       string               `json:"version"`
	Checksum      string               `json:"checksum"`
	Vectors       []DatasetVector      `json:"vectors"`
	GroundTruth   *GroundTruth         `json:"groundTruth,omitempty"`
	SparseProfile *SparseVectorParams  `json:"sparseProfile,omitempty"`
	HybridProfile *HybridProfile       `json:"hybridProfile,omitempty"`
}

const RunSpecVersion = "1"

// ---- Runs, events, reports ----

type RunStatus string

const (
	StatusQueued         RunStatus = "queued"
	StatusPreparing      RunStatus = "preparing"
	StatusStartingQdrant RunStatus = "starting_qdrant"
	StatusIngesting      RunStatus = "ingesting"
	StatusWarmingUp      RunStatus = "warming_up"
	StatusBenchmarking   RunStatus = "benchmarking"
	StatusScoring        RunStatus = "scoring"
	StatusCompleted      RunStatus = "completed"
	StatusFailed         RunStatus = "failed"
	StatusCancelled      RunStatus = "cancelled"
)

func (s RunStatus) Terminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusCancelled
}

type EventType string

const (
	EventState    EventType = "state"
	EventProgress EventType = "progress"
	EventMetrics  EventType = "metrics"
	EventWarning  EventType = "warning"
	EventError    EventType = "error"
	EventComplete EventType = "complete"
)

type Event struct {
	Seq   int64     `json:"seq"`
	RunID string    `json:"runId"`
	Time  time.Time `json:"time"`
	Type  EventType `json:"type"`
	// Status is set on state events.
	Status  RunStatus `json:"status,omitempty"`
	Message string    `json:"message,omitempty"`
	Data    any       `json:"data,omitempty"`
}

type Progress struct {
	Stage string `json:"stage"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

// Sample is one resource measurement. Each source is kept separate; nil means unavailable.
type Sample struct {
	Time    time.Time        `json:"time"`
	Qdrant  *ContainerSample `json:"qdrant,omitempty"`
	Host    *HostSample      `json:"host,omitempty"`
	Disk    *DiskSample      `json:"disk,omitempty"`
	LoadGen *ProcessSample   `json:"loadGenerator,omitempty"`
}

type ContainerSample struct {
	CPUPercent      float64 `json:"cpuPercent"`
	MemoryBytes     int64   `json:"memoryBytes"`
	MemoryLimit     int64   `json:"memoryLimitBytes,omitempty"`
	BlockReadBytes  int64   `json:"blockReadBytes"`
	BlockWriteBytes int64   `json:"blockWriteBytes"`
}

type HostSample struct {
	CPUPercent       float64 `json:"cpuPercent"`
	MemoryUsedBytes  int64   `json:"memoryUsedBytes"`
	MemoryTotalBytes int64   `json:"memoryTotalBytes"`
}

type DiskSample struct {
	DataDirUsedBytes  int64 `json:"dataDirFsUsedBytes"`
	DataDirFreeBytes  int64 `json:"dataDirFsFreeBytes"`
	QdrantStorageSize int64 `json:"qdrantStorageBytes,omitempty"`
	// Cumulative bytes read/written by host block devices since the run started (Linux only).
	ReadBytes  *int64 `json:"readBytes,omitempty"`
	WriteBytes *int64 `json:"writeBytes,omitempty"`
}

type ProcessSample struct {
	CPUPercent  float64 `json:"cpuPercent"`
	MaxRSSBytes int64   `json:"maxRssBytes"`
}

type LatencySummary struct {
	Count  int64   `json:"count"`
	MeanMs float64 `json:"meanMs"`
	P50Ms  float64 `json:"p50Ms"`
	P95Ms  float64 `json:"p95Ms"`
	P99Ms  float64 `json:"p99Ms"`
	MaxMs  float64 `json:"maxMs"`
}

type BenchmarkResult struct {
	Queries         int64          `json:"queries"`
	Errors          int64          `json:"errors"`
	Parallel        int            `json:"parallel"`
	DurationSeconds float64        `json:"durationSeconds"`
	ThroughputQPS   float64        `json:"throughputQps"`
	Latency         LatencySummary `json:"latency"`
}

type IngestResult struct {
	Points             int64   `json:"points"`
	UploadSeconds      float64 `json:"uploadSeconds"`
	IndexingSeconds    float64 `json:"indexingSeconds"`
	IndexedVectorCount int64   `json:"indexedVectorCount"`
}

type Accuracy struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	K         int    `json:"k,omitempty"`
	Queries   int64  `json:"queries,omitempty"`
	// Skipped counts queries excluded from scoring: failed queries and queries whose filter matches no points.
	Skipped int64 `json:"skippedQueries,omitempty"`
	// MeanRecall is mean recall@k against the dataset's exact nearest neighbours.
	MeanRecall *float64 `json:"meanRecall,omitempty"`
	// MeanNDCG is mean NDCG@k with binary relevance (a hit is any id in the exact top-k).
	MeanNDCG *float64 `json:"meanNdcg,omitempty"`
}

type ResourceSummary struct {
	QdrantPeakCPUPercent  *float64 `json:"qdrantPeakCpuPercent,omitempty"`
	QdrantPeakMemoryBytes *int64   `json:"qdrantPeakMemoryBytes,omitempty"`
	QdrantStorageBytes    *int64   `json:"qdrantStorageBytes,omitempty"`
	HostPeakCPUPercent    *float64 `json:"hostPeakCpuPercent,omitempty"`
	HostPeakMemoryBytes   *int64   `json:"hostPeakMemoryBytes,omitempty"`
	LoadGenPeakCPUPercent *float64 `json:"loadGeneratorPeakCpuPercent,omitempty"`
	LoadGenMaxRSSBytes    *int64   `json:"loadGeneratorMaxRssBytes,omitempty"`
	Unavailable           []string `json:"unavailable,omitempty"`
}

type Report struct {
	RunID         string           `json:"runId"`
	SpecVersion   string           `json:"specVersion"`
	Status        RunStatus        `json:"status"`
	Config        RunPayload       `json:"config"`
	Resolved      ResolvedConfig   `json:"resolved"`
	Dataset       DatasetRef       `json:"dataset"`
	QdrantVersion string           `json:"qdrantVersion,omitempty"`
	QdrantImage   string           `json:"qdrantImage,omitempty"`
	ExecutionMode string           `json:"executionMode"`
	Environment   []string         `json:"environmentNotes"`
	StartedAt     time.Time        `json:"startedAt"`
	FinishedAt    time.Time        `json:"finishedAt"`
	Ingest        *IngestResult    `json:"ingest,omitempty"`
	Benchmark     *BenchmarkResult `json:"benchmark,omitempty"`
	Accuracy      Accuracy         `json:"accuracy"`
	Resources     ResourceSummary  `json:"resources"`
	TimeSeries    []Sample         `json:"timeSeries"`
	Warnings      []string         `json:"warnings"`
	Errors        []string         `json:"errors"`
}

// HostInfo is the GET /host-info response: static machine specs for the benchmark host.
// Fields are best-effort; missing values are omitted so the UI can fall back to per-run samples.
type HostInfo struct {
	Hostname             string `json:"hostname,omitempty"`
	OS                   string `json:"os"`
	Arch                 string `json:"arch"`
	CPUCores             int    `json:"cpuCores"`
	CPUModel             string `json:"cpuModel,omitempty"`
	MemoryTotalBytes     int64  `json:"memoryTotalBytes,omitempty"`
	MemoryAvailableBytes int64  `json:"memoryAvailableBytes,omitempty"`
	DiskTotalBytes       int64  `json:"diskTotalBytes,omitempty"`
	DiskFreeBytes        int64  `json:"diskFreeBytes,omitempty"`
	DiskUsedBytes        int64  `json:"diskUsedBytes,omitempty"`
	GoVersion            string `json:"goVersion,omitempty"`
	QdrantCPUs           string `json:"qdrantCpus,omitempty"`
	QdrantMemory         string `json:"qdrantMemory,omitempty"`
}

// ChatModel describes an NAI model available to the authenticated user.
type ChatModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	// ToolSupport indicates whether this model is verified for tool calling.
	// "verified" means it is on the reviewed list; "unverified" means chat-capable
	// but not on the list and may not support Q-Bench tool actions.
	ToolSupport string `json:"toolSupport,omitempty"`
}

// ChatModelsDiagnostics carries safe counts for debugging model availability.
type ChatModelsDiagnostics struct {
	RawCount            int    `json:"rawCount"`
	OfferedCount        int    `json:"offeredCount"`
	FilteredNonChat     int    `json:"filteredNonChat"`
	FilteredDuplicate   int    `json:"filteredDuplicate"`
	UnverifiedToolCount int    `json:"unverifiedToolCount"`
	Source              string `json:"source"`
	FilterReason        string `json:"filterReason,omitempty"`
}

// ChatModelsResponse is GET /api/v1/chat/models. It now returns every chat model
// the gateway reports for the current NuToken (no hardcoded allowlist filtering).
// Unverified counts models not on the-reviewed tool-calling list; Diagnostics
// exposes received/offered/filtered counts for debugging.
type ChatModelsResponse struct {
	Models       []ChatModel            `json:"models"`
	DefaultModel string                 `json:"defaultModel,omitempty"`
	Unverified   int                    `json:"unverified"`
	Diagnostics  *ChatModelsDiagnostics `json:"diagnostics,omitempty"`
}

// RunView is the GET /runs/{id} response. DatasetID/QueryType/FilterMode are populated from the
// immutable spec.json so the Runs list can show dataset and workload without fetching reports.
type RunView struct {
	RunID         string     `json:"runId"`
	Status        RunStatus  `json:"status"`
	CreatedAt     time.Time  `json:"createdAt"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	Error         string     `json:"error,omitempty"`
	DatasetID     string     `json:"datasetId,omitempty"`
	QueryType     string     `json:"queryType,omitempty"`
	FilterMode    string     `json:"filterMode,omitempty"`
	LatestMetrics *Sample    `json:"latestMetrics,omitempty"`
	Progress      *Progress  `json:"progress,omitempty"`
	Report        *Report    `json:"report,omitempty"`
}
