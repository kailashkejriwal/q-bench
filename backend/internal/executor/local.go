package executor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"qbench/internal/bench"
	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/metrics"
	"qbench/internal/qdrant"
	"qbench/internal/runtime"
)

const (
	collectionName    = "benchmark"
	qdrantStoragePath = "/qdrant/storage"
	qdrantPort        = 6333
)

type LocalConfig struct {
	Image           string
	CPUs            string
	Memory          string
	DataDir         string
	SearchParallel  int
	MaxQueries      int
	WarmupQueries   int
	UploadBatch     int
	UploadParallel  int
	SampleInterval  time.Duration
	IndexingTimeout time.Duration
	ReadyTimeout    time.Duration
	KeepContainer   bool
}

// Local runs Qdrant in a container and the load generator in this process, on the same host.
type Local struct {
	Cfg     LocalConfig
	Runtime runtime.Runtime
	Resolve DatasetResolver
	// NewClient is overridable in tests.
	NewClient func(baseURL string) *qdrant.Client
}

func (l *Local) Mode() string { return "local-single-host" }

func (l *Local) Execute(ctx context.Context, spec contract.RunSpec, sink EventSink) (rep *contract.Report, err error) {
	rep = &contract.Report{
		RunID: spec.RunID, SpecVersion: spec.SpecVersion, Status: contract.StatusPreparing,
		Config: spec.Payload, Resolved: spec.Resolved, Dataset: spec.Dataset,
		QdrantImage: l.Cfg.Image, ExecutionMode: l.Mode(), Environment: l.environmentNotes(),
		StartedAt: time.Now().UTC(), TimeSeries: []contract.Sample{}, Warnings: []string{}, Errors: []string{},
		Accuracy: contract.Accuracy{Reason: "The run did not reach scoring."},
	}
	defer func() {
		rep.FinishedAt = time.Now().UTC()
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
		}
	}()
	warn := func(msg string) {
		rep.Warnings = append(rep.Warnings, msg)
		sink.Warning(msg)
	}

	// ---- preparing ----
	sink.State(contract.StatusPreparing, "Checking dataset and building the query workload")
	// Validate executor can handle this query type/vector combination.
	switch spec.Resolved.QueryType {
	case "dense":
		if len(spec.Dataset.Vectors) != 1 || spec.Dataset.Vectors[0].Kind != "dense" {
			return rep, errors.New("dense runs require a single dense vector")
		}
	case "sparse":
		if len(spec.Dataset.Vectors) != 1 || spec.Dataset.Vectors[0].Kind != "sparse" {
			return rep, errors.New("sparse runs require a single sparse vector")
		}
	case "hybrid":
		if len(spec.Dataset.Vectors) != 2 {
			return rep, errors.New("hybrid runs require paired dense and sparse vectors")
		}
		hasDense, hasSparse := false, false
		for _, v := range spec.Dataset.Vectors {
			if v.Kind == "dense" {
				hasDense = true
			}
			if v.Kind == "sparse" {
				hasSparse = true
			}
		}
		if !hasDense || !hasSparse {
			return rep, errors.New("hybrid runs require one dense and one sparse vector")
		}
	default:
		return rep, fmt.Errorf("unsupported query type %q", spec.Resolved.QueryType)
	}
	dir, err := l.Resolve(spec.Dataset)
	if err != nil {
		return rep, fmt.Errorf("dataset unavailable: %w", err)
	}
	layout, err := datasets.InspectVectors(dir)
	if err != nil {
		return rep, fmt.Errorf("dataset %s@%s is unreadable: %w", spec.Dataset.ID, spec.Dataset.Version, err)
	}
	// Validate layout matches catalog vector declarations.
	for _, v := range spec.Dataset.Vectors {
		if v.Kind == "dense" && v.Dimensions > 0 && layout.Dims != int64(v.Dimensions) {
			return rep, fmt.Errorf("dataset has %d dimensions, catalog declares %d", layout.Dims, v.Dimensions)
		}
		if v.Kind == "dense" && !layout.HasDenseVectors {
			return rep, fmt.Errorf("dataset %s declares dense vectors but archive has no %s", spec.Dataset.ID, datasets.VectorsFile)
		}
		if v.Kind == "sparse" && !layout.HasSparseVectors {
			return rep, fmt.Errorf("dataset %s declares sparse vectors but archive has no %s", spec.Dataset.ID, datasets.SparseVectorsFile)
		}
	}
	tests, err := datasets.ReadTests(filepath.Join(dir, datasets.TestsFile), l.Cfg.MaxQueries)
	if err != nil {
		return rep, err
	}
	// Validate query vectors match required mode.
	for i, t := range tests {
		switch spec.Resolved.QueryType {
		case "dense":
			if len(t.Query) == 0 {
				return rep, fmt.Errorf("test query %d: dense query vector is missing", i)
			}
		case "sparse":
			if !t.HasSparseQuery() {
				return rep, fmt.Errorf("test query %d: sparse query vector is missing", i)
			}
		case "hybrid":
			if len(t.Query) == 0 || !t.HasSparseQuery() {
				return rep, fmt.Errorf("test query %d: hybrid query requires both dense and sparse vectors", i)
			}
		}
	}
	filtered := spec.Resolved.FilterMode == "filtered"
	if filtered && (len(tests) == 0 || !tests[0].Filtered()) {
		return rep, errors.New("filtered run requested but the dataset's test queries have no filter conditions")
	}
	bodies := make([]map[string]any, len(tests))
	for i, t := range tests {
		if bodies[i], err = bench.QueryBodyForMode(t, spec.Resolved.Query, filtered, spec.Resolved.Quantization != nil, spec.Resolved.QueryType, spec.Dataset.Vectors); err != nil {
			return rep, fmt.Errorf("test query %d: %w", i, err)
		}
	}
	collection, err := collectionConfigWithVectors(spec.Dataset.Vectors, spec.Resolved)
	if err != nil {
		return rep, err
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// ---- starting_qdrant ----
	sink.State(contract.StatusStartingQdrant, "Starting Qdrant "+l.Cfg.Image)
	ctr, err := l.Runtime.Start(ctx, runtime.ContainerSpec{
		Name:  "qbench-" + spec.RunID,
		Image: l.Cfg.Image,
		Labels: map[string]string{
			runtime.ManagedLabel: "true",
			"qbench.run":         spec.RunID,
		},
		Volumes:       []string{qdrantStoragePath},
		Env:           map[string]string{"QDRANT__TELEMETRY_DISABLED": "true"},
		CPUs:          l.Cfg.CPUs,
		Memory:        l.Cfg.Memory,
		ContainerPort: qdrantPort,
	})
	if ctr.ID != "" && !l.Cfg.KeepContainer {
		defer func() {
			cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if rmErr := l.Runtime.Remove(cctx, ctr.ID); rmErr != nil {
				rep.Warnings = append(rep.Warnings, "failed to remove Qdrant container "+ctr.ID+": "+rmErr.Error())
			}
		}()
	}
	if err != nil {
		return rep, fmt.Errorf("start Qdrant: %w", err)
	}
	newClient := l.NewClient
	if newClient == nil {
		newClient = qdrant.New
	}
	client := newClient(fmt.Sprintf("http://127.0.0.1:%d", ctr.HostPort))
	readyTimeout := l.Cfg.ReadyTimeout
	if readyTimeout == 0 {
		readyTimeout = 2 * time.Minute
	}
	version, err := client.WaitReady(ctx, readyTimeout)
	if err != nil {
		return rep, err
	}
	rep.QdrantVersion = version
	if version != spec.Payload.QdrantVersion {
		warn(fmt.Sprintf("Configuration targets Qdrant %s but the running image reports %s.", spec.Payload.QdrantVersion, version))
	}

	sampler := &metrics.Sampler{Runtime: l.Runtime, ContainerID: ctr.ID, DataDir: l.Cfg.DataDir, StoragePath: qdrantStoragePath, Interval: l.Cfg.SampleInterval}
	sampleCtx, stopSampling := context.WithCancel(ctx)
	var samplesWG sync.WaitGroup
	var samples []contract.Sample
	samplesWG.Add(1)
	go func() {
		defer samplesWG.Done()
		samples = sampler.Run(sampleCtx, sink.Metrics)
	}()
	defer func() {
		stopSampling()
		samplesWG.Wait()
		rep.TimeSeries = samples
		rep.Resources = metrics.Summarize(samples)
		if size := sampler.FinalStorageSize(context.Background()); size > 0 {
			rep.Resources.QdrantStorageBytes = &size
		}
	}()

	if err := client.CreateCollection(ctx, collectionName, collection); err != nil {
		return rep, fmt.Errorf("create collection: %w", err)
	}
	for _, f := range spec.Resolved.PayloadIndexFields {
		if err := client.CreatePayloadIndex(ctx, collectionName, f.Name, f.Type); err != nil {
			return rep, fmt.Errorf("create payload index on %q: %w", f.Name, err)
		}
	}

	// ---- ingesting ----
	sink.State(contract.StatusIngesting, fmt.Sprintf("Uploading %d points", layout.Rows))
	uploadStart := time.Now()
	points, err := bench.IngestWithVectors(ctx, client, collectionName, dir, layout, spec.Dataset.Vectors, l.Cfg.UploadBatch, l.Cfg.UploadParallel, throttled(sink, "upload"))
	if err != nil {
		return rep, fmt.Errorf("ingest: %w", err)
	}
	ingest := &contract.IngestResult{Points: points, UploadSeconds: time.Since(uploadStart).Seconds()}
	rep.Ingest = ingest
	indexStart := time.Now()
	indexProgress := throttled(sink, "indexing")
	info, err := bench.WaitIndexed(ctx, client, collectionName, l.Cfg.IndexingTimeout, func(i qdrant.CollectionInfo) {
		indexProgress(i.IndexedVectorsCount, i.PointsCount)
	})
	ingest.IndexingSeconds = time.Since(indexStart).Seconds()
	ingest.IndexedVectorCount = info.IndexedVectorsCount
	if err != nil {
		return rep, fmt.Errorf("indexing: %w", err)
	}

	// ---- warming_up ----
	if n := min(l.Cfg.WarmupQueries, len(bodies)); n > 0 {
		sink.State(contract.StatusWarmingUp, fmt.Sprintf("Running %d warm-up queries", n))
		warm, _ := bench.Search(ctx, client, collectionName, bodies[:n], l.Cfg.SearchParallel, throttled(sink, "warmup"))
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if firstErr, all := queryErrors(warm); all {
			return rep, fmt.Errorf("all warm-up queries failed: %w", firstErr)
		}
	}

	// ---- benchmarking ----
	sink.State(contract.StatusBenchmarking, fmt.Sprintf("Running %d queries with parallelism %d", len(bodies), l.Cfg.SearchParallel))
	results, elapsed := bench.Search(ctx, client, collectionName, bodies, l.Cfg.SearchParallel, throttled(sink, "queries"))
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	summary := bench.Summarize(results, elapsed, l.Cfg.SearchParallel)
	rep.Benchmark = &summary
	if firstErr, all := queryErrors(results); all {
		return rep, fmt.Errorf("all benchmark queries failed: %w", firstErr)
	} else if firstErr != nil {
		warn(fmt.Sprintf("%d of %d queries failed; first error: %v", summary.Errors, len(results), firstErr))
	}

	// ---- scoring ----
	sink.State(contract.StatusScoring, "Computing recall and NDCG")
	topK := toInt(spec.Resolved.Query["top_k"])
	rep.Accuracy = bench.Score(tests, results, topK, filtered)
	if !rep.Accuracy.Available {
		warn("Accuracy not computed: " + rep.Accuracy.Reason)
	}
	rep.Status = contract.StatusCompleted
	return rep, nil
}

func (l *Local) environmentNotes() []string {
	notes := []string{
		"Qdrant and the load generator run on the same host, so load-generator CPU competes with Qdrant.",
		"Qdrant storage uses a Docker volume that is deleted with the container after the run.",
	}
	if l.Cfg.CPUs == "" && l.Cfg.Memory == "" {
		notes = append(notes, "The Qdrant container has no CPU or memory limit.")
	} else {
		notes = append(notes, fmt.Sprintf("Qdrant container limits: cpus=%q memory=%q.", l.Cfg.CPUs, l.Cfg.Memory))
	}
	return notes
}

// collectionConfig maps the resolved configuration onto Qdrant's collection API.
func collectionConfig(vec contract.DatasetVector, r contract.ResolvedConfig) (map[string]any, error) {
	return collectionConfigWithVectors([]contract.DatasetVector{vec}, r)
}

// collectionConfigWithVectors handles dense, sparse, and hybrid collections.
func collectionConfigWithVectors(vectors []contract.DatasetVector, r contract.ResolvedConfig) (map[string]any, error) {
	hnsw := map[string]any{}
	var sparseOnDisk any
	for k, v := range r.Index {
		switch k {
		case "m", "ef_construct", "full_scan_threshold":
			hnsw[k] = v
		case "hnsw_on_disk":
			hnsw["on_disk"] = v
		case "sparse_on_disk":
			sparseOnDisk = v
		default:
			return nil, fmt.Errorf("index parameter %q is not supported by the local executor", k)
		}
	}

	// Detect mode from vectors.
	hasDense, hasSparse := false, false
	var denseVec, sparseVec *contract.DatasetVector
	for i := range vectors {
		if vectors[i].Kind == "dense" {
			hasDense = true
			denseVec = &vectors[i]
		}
		if vectors[i].Kind == "sparse" {
			hasSparse = true
			sparseVec = &vectors[i]
		}
	}

	body := map[string]any{}
	switch {
	case hasDense && !hasSparse:
		// Dense-only: legacy single vector (unnamed for backward compat)
		body["vectors"] = map[string]any{"size": denseVec.Dimensions, "distance": denseVec.Distance}
		if len(hnsw) > 0 {
			body["hnsw_config"] = hnsw
		}
		if sparseOnDisk != nil {
			return nil, fmt.Errorf("sparse_on_disk is not applicable to dense-only collections")
		}
	case !hasDense && hasSparse:
		// Sparse-only
		body["sparse_vectors"] = map[string]any{sparseVec.Name: map[string]any{}}
		if len(hnsw) > 0 {
			return nil, fmt.Errorf("HNSW parameters are not applicable to sparse-only collections")
		}
		// Qdrant sparse vectors in 1.13 do not expose a dedicated on_disk flag; we record sparse_on_disk in effective config for reproducibility.
		if sparseOnDisk != nil {
			// Store for provenance; not sent to Qdrant as it has no API field in this version.
		}
	case hasDense && hasSparse:
		// Hybrid: named vectors + sparse vectors
		body["vectors"] = map[string]any{denseVec.Name: map[string]any{"size": denseVec.Dimensions, "distance": denseVec.Distance}}
		body["sparse_vectors"] = map[string]any{sparseVec.Name: map[string]any{}}
		if len(hnsw) > 0 {
			body["hnsw_config"] = hnsw
		}
		if sparseOnDisk != nil {
			// Recorded for reproducibility; no Qdrant field in 1.13.
		}
	default:
		return nil, fmt.Errorf("no vectors declared for collection")
	}

	if q := r.Quantization; q != nil {
		if !hasDense {
			return nil, fmt.Errorf("quantization is not applicable to sparse-only collections")
		}
		opts := map[string]any{}
		for k, v := range q.Options {
			switch k {
			case "quantile", "always_ram", "compression":
				opts[k] = v
			default:
				return nil, fmt.Errorf("quantization option %q is not supported by the local executor", k)
			}
		}
		switch q.Technique {
		case "scalar":
			opts["type"] = "int8"
		case "product", "binary":
		default:
			return nil, fmt.Errorf("quantization technique %q is not supported by the local executor", q.Technique)
		}
		body["quantization_config"] = map[string]any{q.Technique: opts}
	}
	return body, nil
}

// throttled emits progress at most once per second, plus the final update.
func throttled(sink EventSink, stage string) bench.ProgressFunc {
	var mu sync.Mutex
	var last time.Time
	return func(done, total int64) {
		mu.Lock()
		defer mu.Unlock()
		if done < total && time.Since(last) < time.Second {
			return
		}
		last = time.Now()
		sink.Progress(contract.Progress{Stage: stage, Done: done, Total: total})
	}
}

func queryErrors(rs []bench.QueryResult) (first error, all bool) {
	n, failed := 0, 0
	for _, r := range rs {
		if !r.Done {
			continue
		}
		n++
		if r.Err != nil {
			failed++
			if first == nil {
				first = r.Err
			}
		}
	}
	return first, n > 0 && failed == n
}

func toInt(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}
