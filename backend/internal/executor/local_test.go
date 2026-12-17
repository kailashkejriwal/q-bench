package executor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"qbench/internal/contract"
	"qbench/internal/fixture"
	"qbench/internal/runtime"
)

// fakeQdrant is an in-memory, exact (brute-force) Qdrant stand-in for the REST calls the executor makes.
type fakeQdrant struct {
	mu             sync.Mutex
	collection     map[string]any
	payloadIndexes map[string]string
	vectors        [][]float32
	payloads       []map[string]any
	queries        []map[string]any
	failCreate     bool
}

func (f *fakeQdrant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"result": v, "status": "ok"}) }
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/":
		_ = json.NewEncoder(w).Encode(map[string]any{"title": "qdrant", "version": "1.13.4"})
	case r.Method == "PUT" && r.URL.Path == "/collections/benchmark":
		if f.failCreate {
			http.Error(w, `{"status":{"error":"Wrong input: bad config"}}`, http.StatusBadRequest)
			return
		}
		f.collection = body
		reply(true)
	case r.Method == "PUT" && r.URL.Path == "/collections/benchmark/index":
		f.payloadIndexes[body["field_name"].(string)] = body["field_schema"].(string)
		reply(true)
	case r.Method == "PUT" && r.URL.Path == "/collections/benchmark/points":
		for _, p := range body["points"].([]any) {
			pm := p.(map[string]any)
			id := int(pm["id"].(float64))
			for len(f.vectors) <= id {
				f.vectors = append(f.vectors, nil)
				f.payloads = append(f.payloads, nil)
			}
			f.vectors[id] = toF32(pm["vector"])
			if pl, ok := pm["payload"].(map[string]any); ok {
				f.payloads[id] = pl
			}
		}
		reply(map[string]any{"status": "completed"})
	case r.Method == "GET" && r.URL.Path == "/collections/benchmark":
		n := len(f.vectors)
		reply(map[string]any{"status": "green", "optimizer_status": "ok", "points_count": n, "indexed_vectors_count": n})
	case r.Method == "POST" && r.URL.Path == "/collections/benchmark/points/query":
		f.queries = append(f.queries, body)
		filter, _ := body["filter"].(map[string]any)
		ids := fixture.ExactNeighbors(f.vectors, toF32(body["query"]), int(body["limit"].(float64)), func(i int) bool {
			return matches(filter, f.payloads[i])
		})
		points := make([]map[string]any, len(ids))
		for i, id := range ids {
			points[i] = map[string]any{"id": id, "score": 1}
		}
		reply(map[string]any{"points": points})
	default:
		http.NotFound(w, r)
	}
}

func matches(filter map[string]any, payload map[string]any) bool {
	cond := func(c any) bool {
		m := c.(map[string]any)
		if _, nested := m["key"]; !nested {
			return matches(m, payload)
		}
		return payload[m["key"].(string)] == m["match"].(map[string]any)["value"]
	}
	if must, ok := filter["must"].([]any); ok {
		for _, c := range must {
			if !cond(c) {
				return false
			}
		}
	}
	if should, ok := filter["should"].([]any); ok {
		for _, c := range should {
			if cond(c) {
				return true
			}
		}
		return false
	}
	return true
}

func toF32(v any) []float32 {
	raw := v.([]any)
	out := make([]float32, len(raw))
	for i, x := range raw {
		out[i] = float32(x.(float64))
	}
	return out
}

type fakeRuntime struct {
	port    int
	mu      sync.Mutex
	started []runtime.ContainerSpec
	removed []string
}

func (f *fakeRuntime) Start(_ context.Context, s runtime.ContainerSpec) (runtime.Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, s)
	return runtime.Container{ID: "ctr-1", HostPort: f.port}, nil
}
func (f *fakeRuntime) Stats(context.Context, string) (*contract.ContainerSample, error) {
	return &contract.ContainerSample{CPUPercent: 42, MemoryBytes: 100 << 20}, nil
}
func (f *fakeRuntime) PathSize(context.Context, string, string) (int64, error) { return 4096, nil }
func (f *fakeRuntime) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}
func (f *fakeRuntime) RemoveManaged(context.Context) error { return nil }

type recorder struct {
	mu       sync.Mutex
	states   []contract.RunStatus
	progress []contract.Progress
	metrics  int
	warnings []string
	onState  func(contract.RunStatus)
}

func (r *recorder) State(s contract.RunStatus, _ string) {
	r.mu.Lock()
	r.states = append(r.states, s)
	cb := r.onState
	r.mu.Unlock()
	if cb != nil {
		cb(s)
	}
}
func (r *recorder) Progress(p contract.Progress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = append(r.progress, p)
}
func (r *recorder) Metrics(contract.Sample) { r.mu.Lock(); r.metrics++; r.mu.Unlock() }
func (r *recorder) Warning(m string)        { r.mu.Lock(); r.warnings = append(r.warnings, m); r.mu.Unlock() }

type harness struct {
	exec *Local
	q    *fakeQdrant
	rt   *fakeRuntime
	spec contract.RunSpec
}

func newHarness(t *testing.T, filteredData, filteredRun bool) *harness {
	t.Helper()
	q := &fakeQdrant{payloadIndexes: map[string]string{}}
	srv := httptest.NewServer(q)
	t.Cleanup(srv.Close)
	_, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	dir := t.TempDir()
	fixture.Small(200, 8, 20, 10, filteredData).Write(t, dir)
	rt := &fakeRuntime{port: port}
	exec := &Local{
		Runtime: rt,
		Resolve: func(contract.DatasetRef) (string, error) { return dir, nil },
		Cfg: LocalConfig{
			Image: "qdrant/qdrant:v1.13.4", DataDir: t.TempDir(), SearchParallel: 4, WarmupQueries: 5,
			UploadBatch: 32, UploadParallel: 2, SampleInterval: 10 * time.Millisecond,
			IndexingTimeout: 10 * time.Second, ReadyTimeout: 5 * time.Second,
		},
	}
	filterMode := "unfiltered"
	var payloadIdx []contract.PayloadField
	if filteredRun {
		filterMode = "filtered"
		payloadIdx = []contract.PayloadField{{Name: "a", Type: "integer", Filterable: true}}
	}
	spec := contract.RunSpec{
		SpecVersion: contract.RunSpecVersion, RunID: "run_test",
		Payload: contract.RunPayload{QdrantVersion: "1.13.4"},
		Resolved: contract.ResolvedConfig{
			QueryType: "dense", FilterMode: filterMode, DeploymentMode: "standalone",
			Quantization:       &contract.Quantization{Technique: "scalar", Options: map[string]any{"quantile": 0.99, "always_ram": false}},
			Index:              map[string]any{"m": int64(16), "ef_construct": int64(100), "full_scan_threshold": int64(10000), "hnsw_on_disk": false},
			PayloadIndexFields: payloadIdx,
			Query:              map[string]any{"top_k": int64(10), "hnsw_ef": int64(128), "exact": false, "quantization_rescore": true, "quantization_oversampling": 1.0},
		},
		Dataset: contract.DatasetRef{ID: "small", Version: "1", Vectors: []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: 8, Distance: "Cosine"}}},
	}
	return &harness{exec: exec, q: q, rt: rt, spec: spec}
}

func TestFilteredRunEndToEnd(t *testing.T) {
	h := newHarness(t, true, true)
	rec := &recorder{}
	rep, err := h.exec.Execute(context.Background(), h.spec, rec)
	if err != nil {
		t.Fatalf("execute: %v (report errors %v)", err, rep.Errors)
	}

	want := []contract.RunStatus{contract.StatusPreparing, contract.StatusStartingQdrant, contract.StatusIngesting,
		contract.StatusWarmingUp, contract.StatusBenchmarking, contract.StatusScoring}
	if strings.Join(statuses(rec.states), ",") != strings.Join(statuses(want), ",") {
		t.Fatalf("states = %v", rec.states)
	}
	if rep.Status != contract.StatusCompleted || rep.QdrantVersion != "1.13.4" || len(rep.Warnings) != 0 {
		t.Fatalf("report = status %s version %s warnings %v", rep.Status, rep.QdrantVersion, rep.Warnings)
	}
	if rep.Ingest == nil || rep.Ingest.Points != 200 || rep.Ingest.IndexedVectorCount != 200 {
		t.Fatalf("ingest = %+v", rep.Ingest)
	}
	if rep.Benchmark == nil || rep.Benchmark.Queries != 20 || rep.Benchmark.Errors != 0 || rep.Benchmark.ThroughputQPS <= 0 {
		t.Fatalf("benchmark = %+v", rep.Benchmark)
	}
	if !rep.Accuracy.Available || *rep.Accuracy.MeanRecall != 1 || *rep.Accuracy.MeanNDCG != 1 || rep.Accuracy.K != 10 {
		t.Fatalf("accuracy = %+v", rep.Accuracy)
	}

	hnsw := h.q.collection["hnsw_config"].(map[string]any)
	quant := h.q.collection["quantization_config"].(map[string]any)["scalar"].(map[string]any)
	vectors := h.q.collection["vectors"].(map[string]any)
	if hnsw["m"] != 16.0 || hnsw["on_disk"] != false || quant["type"] != "int8" || quant["quantile"] != 0.99 ||
		vectors["size"] != 8.0 || vectors["distance"] != "Cosine" {
		t.Fatalf("collection config = %v", h.q.collection)
	}
	if h.q.payloadIndexes["a"] != "integer" {
		t.Fatalf("payload indexes = %v", h.q.payloadIndexes)
	}
	last := h.q.queries[len(h.q.queries)-1]
	if _, ok := last["filter"].(map[string]any)["must"]; !ok {
		t.Fatalf("filter not translated: %v", last["filter"])
	}
	if len(h.q.queries) != 25 { // 5 warm-up + 20 measured
		t.Fatalf("queries sent = %d", len(h.q.queries))
	}

	s := h.rt.started[0]
	if s.Labels[runtime.ManagedLabel] != "true" || s.Labels["qbench.run"] != "run_test" || s.Volumes[0] != "/qdrant/storage" {
		t.Fatalf("container spec = %+v", s)
	}
	if len(h.rt.removed) != 1 {
		t.Fatalf("container not removed: %v", h.rt.removed)
	}
	if rep.Resources.QdrantPeakCPUPercent == nil || *rep.Resources.QdrantStorageBytes != 4096 || len(rep.TimeSeries) == 0 {
		t.Fatalf("resources = %+v samples=%d", rep.Resources, len(rep.TimeSeries))
	}
	if rec.metrics == 0 || len(rec.progress) == 0 {
		t.Fatalf("no metrics/progress events emitted")
	}
}

func TestUnfilteredRunOnFilteredGroundTruthReportsAccuracyUnavailable(t *testing.T) {
	h := newHarness(t, true, false)
	rec := &recorder{}
	rep, err := h.exec.Execute(context.Background(), h.spec, rec)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Accuracy.Available || rep.Accuracy.MeanRecall != nil || !strings.Contains(rep.Accuracy.Reason, "filter") {
		t.Fatalf("accuracy = %+v", rep.Accuracy)
	}
	for _, q := range h.q.queries {
		if _, ok := q["filter"]; ok {
			t.Fatal("unfiltered run sent a filter")
		}
	}
	if len(rec.warnings) == 0 {
		t.Fatal("expected a warning explaining the missing accuracy")
	}
}

func TestFailureStillRemovesContainer(t *testing.T) {
	h := newHarness(t, false, false)
	h.q.failCreate = true
	rep, err := h.exec.Execute(context.Background(), h.spec, &recorder{})
	if err == nil || !strings.Contains(err.Error(), "create collection") {
		t.Fatalf("err = %v", err)
	}
	if len(rep.Errors) == 0 || rep.FinishedAt.IsZero() {
		t.Fatalf("report = %+v", rep)
	}
	if len(h.rt.removed) != 1 {
		t.Fatalf("container not removed after failure")
	}
}

func TestCancellationStopsRunAndCleansUp(t *testing.T) {
	h := newHarness(t, false, false)
	ctx, cancel := context.WithCancel(context.Background())
	rec := &recorder{onState: func(s contract.RunStatus) {
		if s == contract.StatusIngesting {
			cancel()
		}
	}}
	_, err := h.exec.Execute(ctx, h.spec, rec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(h.rt.removed) != 1 {
		t.Fatal("container not removed after cancellation")
	}
}

func TestRejectsUnsupportedVectorKinds(t *testing.T) {
	h := newHarness(t, false, false)
	h.spec.Dataset.Vectors[0].Kind = "sparse"
	if _, err := h.exec.Execute(context.Background(), h.spec, &recorder{}); err == nil {
		t.Fatal("expected error")
	}
	if len(h.rt.started) != 0 {
		t.Fatal("Qdrant started for an unsupported spec")
	}
}

func statuses(s []contract.RunStatus) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = string(x)
	}
	return out
}
