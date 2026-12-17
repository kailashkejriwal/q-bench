package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"qbench/internal/api"
	"qbench/internal/contract"
	"qbench/internal/executor"
	"qbench/internal/runs"
)

// ---- fakes ----

type fakeCatalog struct{ ds []contract.CatalogDataset }

func (c fakeCatalog) List() ([]contract.CatalogDataset, string) { return c.ds, "test" }
func (c fakeCatalog) Get(id string) (contract.CatalogDataset, bool) {
	for _, d := range c.ds {
		if d.ID == id {
			return d, true
		}
	}
	return contract.CatalogDataset{}, false
}

type fakeStore struct {
	mu     sync.Mutex
	status map[string]contract.LocalState
}

func (s *fakeStore) Status(d contract.CatalogDataset) contract.LocalStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.status[d.ID]
	if !ok {
		st = contract.LocalNotDownloaded
	}
	return contract.LocalStatus{Status: st, TotalBytes: d.Source.SizeBytes}
}
func (s *fakeStore) StartDownload(d contract.CatalogDataset) contract.LocalStatus {
	s.mu.Lock()
	if s.status[d.ID] != contract.LocalReady {
		s.status[d.ID] = contract.LocalDownloading
	}
	s.mu.Unlock()
	return s.Status(d)
}
func (s *fakeStore) Cancel(d contract.CatalogDataset) (contract.LocalStatus, bool) {
	s.mu.Lock()
	active := s.status[d.ID] == contract.LocalDownloading
	if active {
		s.status[d.ID] = contract.LocalNotDownloaded
	}
	s.mu.Unlock()
	return s.Status(d), active
}
func (s *fakeStore) ReadyPath(contract.CatalogDataset) (string, error) { return "/data", nil }

// fakeExec emits a few events, then blocks until released (or cancelled).
type fakeExec struct {
	release chan struct{}
	started chan string
}

func (f *fakeExec) Mode() string { return "fake" }

func (f *fakeExec) Execute(ctx context.Context, spec contract.RunSpec, sink executor.EventSink) (*contract.Report, error) {
	f.started <- spec.RunID
	sink.State(contract.StatusPreparing, "preparing")
	sink.Progress(contract.Progress{Stage: "upload", Done: 1, Total: 2})
	sink.Metrics(contract.Sample{Time: time.Now(), Qdrant: &contract.ContainerSample{CPUPercent: 10}})
	rep := &contract.Report{RunID: spec.RunID, Config: spec.Payload, Resolved: spec.Resolved, Dataset: spec.Dataset, ExecutionMode: "fake"}
	select {
	case <-f.release:
	case <-ctx.Done():
		return rep, ctx.Err()
	}
	sink.State(contract.StatusScoring, "scoring")
	recall := 0.9
	rep.Accuracy = contract.Accuracy{Available: true, K: 10, Queries: 5, MeanRecall: &recall}
	return rep, nil
}

func loadSchema(t *testing.T) contract.Schema {
	raw, err := os.ReadFile("../../config/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s contract.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

var datasetsFixture = []contract.CatalogDataset{
	{ID: "plain", Version: "1", Name: "Plain", SupportedQueryTypes: []string{"dense"},
		Vectors: []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: 4, Distance: "Cosine"}},
		Source:  contract.DatasetSource{SizeBytes: 123, Checksum: "md5:x"}, SupportedQuantization: []string{"scalar"}},
	{ID: "filters", Version: "1", Name: "Filters", SupportedQueryTypes: []string{"dense"}, SupportsFiltering: true,
		Vectors:       []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: 4, Distance: "Cosine"}},
		PayloadFields: []contract.PayloadField{{Name: "a", Type: "integer", Filterable: true}},
		Source:        contract.DatasetSource{SizeBytes: 456, Checksum: "md5:y"}},
}

type env struct {
	t    *testing.T
	root string
	exec *fakeExec
	srv  *httptest.Server
	mgr  *runs.Manager
}

func newEnv(t *testing.T, root string, maxConcurrent int) *env {
	t.Helper()
	e := &env{t: t, root: root, exec: &fakeExec{release: make(chan struct{}), started: make(chan string, 10)}}
	store := &fakeStore{status: map[string]contract.LocalState{"plain": contract.LocalReady}}
	schema := loadSchema(t)
	mgr, err := runs.Open(runs.Deps{Root: root, Schema: schema, Catalog: fakeCatalog{datasetsFixture}, Datasets: store,
		Executor: e.exec, MaxConcurrent: maxConcurrent})
	if err != nil {
		t.Fatal(err)
	}
	e.mgr = mgr
	s := &api.Server{Schema: schema, Catalog: fakeCatalog{datasetsFixture}, Datasets: store, Runs: mgr,
		CORSOrigins: []string{"http://localhost:3000"}, Heartbeat: 50 * time.Millisecond}
	e.srv = httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		select {
		case <-e.exec.release:
		default:
			close(e.exec.release)
		}
		_ = mgr.Shutdown(context.Background())
		e.srv.Close()
	})
	return e
}

func newEnvWithCORS(t *testing.T, root string, cors []string, maxConcurrent int) *env {
	t.Helper()
	e := &env{t: t, root: root, exec: &fakeExec{release: make(chan struct{}), started: make(chan string, 10)}}
	store := &fakeStore{status: map[string]contract.LocalState{"plain": contract.LocalReady}}
	schema := loadSchema(t)
	mgr, err := runs.Open(runs.Deps{Root: root, Schema: schema, Catalog: fakeCatalog{datasetsFixture}, Datasets: store,
		Executor: e.exec, MaxConcurrent: maxConcurrent})
	if err != nil {
		t.Fatal(err)
	}
	e.mgr = mgr
	s := &api.Server{Schema: schema, Catalog: fakeCatalog{datasetsFixture}, Datasets: store, Runs: mgr,
		CORSOrigins: cors, Heartbeat: 50 * time.Millisecond}
	e.srv = httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		select {
		case <-e.exec.release:
		default:
			close(e.exec.release)
		}
		_ = mgr.Shutdown(context.Background())
		e.srv.Close()
	})
	return e
}

func (e *env) do(method, path, body string, hdr ...string) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func (e *env) waitStatus(id string, want contract.RunStatus) map[string]any {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, v := e.do("GET", "/api/v1/runs/"+id, "")
		if v["status"] == string(want) {
			return v
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("run %s: status %v, want %s", id, v["status"], want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func payload(topK int) string {
	return `{"schemaVersion":"1","qdrantVersion":"1.13.4","deployment":{"mode":"standalone"},"queryType":"dense",
	 "filterMode":"unfiltered","datasetId":"plain","quantization":{"technique":null,"overrides":{},"effective":{}},
	 "index":{"overrides":{},"effective":{},"payloadIndexFields":[]},
	 "query":{"overrides":{"top_k":` + itoa(topK) + `},"effective":{}}}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

type sseEvent struct {
	ID, Event string
	Data      contract.Event
}

func readSSE(t *testing.T, body io.Reader, out chan<- sseEvent) {
	sc := bufio.NewScanner(body)
	var cur sseEvent
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			cur.ID = line[4:]
		case strings.HasPrefix(line, "event: "):
			cur.Event = line[7:]
		case strings.HasPrefix(line, "data: "):
			_ = json.Unmarshal([]byte(line[6:]), &cur.Data)
		case line == "" && cur.Event != "":
			out <- cur
			cur = sseEvent{}
		}
	}
	close(out)
}

func openSSE(t *testing.T, url string, lastID string) <-chan sseEvent {
	req, _ := http.NewRequest("GET", url, nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type = %q", ct)
	}
	ch := make(chan sseEvent, 100)
	go func() { defer resp.Body.Close(); readSSE(t, resp.Body, ch) }()
	return ch
}

// ---- tests ----

func TestRunLifecycleSSEAndRestart(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, 1)

	code, created := e.do("POST", "/api/v1/runs", payload(10))
	if code != 201 || created["status"] != "queued" || created["runId"] == "" {
		t.Fatalf("create = %d %v", code, created)
	}
	id := created["runId"].(string)
	<-e.exec.started

	code, dup := e.do("POST", "/api/v1/runs", payload(10))
	if code != 409 || dup["runId"] != id {
		t.Fatalf("duplicate = %d %v", code, dup)
	}
	if code, _ := e.do("GET", "/api/v1/runs/"+id+"/report", ""); code != 404 {
		t.Fatalf("report before completion = %d", code)
	}

	stream := openSSE(t, e.srv.URL+"/api/v1/runs/"+id+"/events", "")
	var got []sseEvent
	timeout := time.After(5 * time.Second)
	released := false
	for done := false; !done; {
		select {
		case ev, ok := <-stream:
			if !ok {
				done = true
				break
			}
			got = append(got, ev)
			if ev.Event == "metrics" && !released {
				close(e.exec.release)
				released = true
			}
		case <-timeout:
			t.Fatalf("SSE did not finish; got %d events", len(got))
		}
	}
	types := []string{}
	for i, ev := range got {
		types = append(types, ev.Event)
		if ev.Data.Seq != int64(i+1) || ev.ID != itoa(i+1) {
			t.Fatalf("event %d has seq %d id %s", i, ev.Data.Seq, ev.ID)
		}
	}
	if strings.Join(types, ",") != "state,state,progress,metrics,state,state,complete" {
		t.Fatalf("event types = %v", types)
	}
	if last := got[len(got)-1].Data; last.Status != contract.StatusCompleted {
		t.Fatalf("last event = %+v", last)
	}

	v := e.waitStatus(id, contract.StatusCompleted)
	if v["report"] == nil || v["latestMetrics"] == nil {
		t.Fatalf("run view = %v", v)
	}

	// Reconnect: replay only events after Last-Event-ID, then the stream closes (run finished).
	var replay []sseEvent
	for ev := range openSSE(t, e.srv.URL+"/api/v1/runs/"+id+"/events", "4") {
		replay = append(replay, ev)
	}
	if len(replay) != 3 || replay[0].Data.Seq != 5 {
		t.Fatalf("replay = %+v", replay)
	}

	// Restart: completed runs and reports survive.
	e2 := newEnv(t, root, 1)
	code, rep := e2.do("GET", "/api/v1/runs/"+id+"/report", "")
	if code != 200 || rep["status"] != "completed" || rep["accuracy"].(map[string]any)["meanRecall"] != 0.9 {
		t.Fatalf("report after restart = %d %v", code, rep)
	}
}

func TestValidationErrorsUseUIShape(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	bad := strings.Replace(payload(10), `"top_k":10`, `"top_k":0`, 1)
	bad = strings.Replace(bad, `"datasetId":"plain"`, `"datasetId":"filters"`, 1) // not downloaded
	code, body := e.do("POST", "/api/v1/runs", bad)
	if code != 422 || body["message"] == "" {
		t.Fatalf("got %d %v", code, body)
	}
	steps := map[string]bool{}
	for _, fe := range body["fieldErrors"].([]any) {
		steps[fe.(map[string]any)["step"].(string)] = true
	}
	if !steps["dataset"] || !steps["review"] {
		t.Fatalf("field errors = %v", body["fieldErrors"])
	}
	if code, _ := e.do("POST", "/api/v1/runs", "{not json"); code != 400 {
		t.Fatalf("malformed JSON = %d", code)
	}
}

func TestCancel(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	_, created := e.do("POST", "/api/v1/runs", payload(10))
	id := created["runId"].(string)
	<-e.exec.started
	if code, _ := e.do("POST", "/api/v1/runs/"+id+"/cancel", ""); code != 202 {
		t.Fatalf("cancel = %d", code)
	}
	v := e.waitStatus(id, contract.StatusCancelled)
	if !strings.Contains(v["error"].(string), "requested by user") {
		t.Fatalf("view = %v", v)
	}
	if code, _ := e.do("POST", "/api/v1/runs/"+id+"/cancel", ""); code != 409 {
		t.Fatalf("second cancel = %d", code)
	}
	if code, _ := e.do("POST", "/api/v1/runs/nope/cancel", ""); code != 404 {
		t.Fatalf("unknown cancel = %d", code)
	}
}

func TestConcurrencyLimitQueuesRuns(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	_, a := e.do("POST", "/api/v1/runs", payload(10))
	<-e.exec.started
	_, b := e.do("POST", "/api/v1/runs", payload(5))
	time.Sleep(100 * time.Millisecond)
	if _, v := e.do("GET", "/api/v1/runs/"+b["runId"].(string), ""); v["status"] != "queued" {
		t.Fatalf("second run should wait for a slot, status = %v", v["status"])
	}
	close(e.exec.release)
	e.waitStatus(a["runId"].(string), contract.StatusCompleted)
	e.waitStatus(b["runId"].(string), contract.StatusCompleted)
}

func TestRestartMarksInterruptedRunsFailed(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run_interrupted")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	st := `{"runId":"run_interrupted","status":"benchmarking","createdAt":"2026-01-01T00:00:00Z","lastSeq":3}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(st), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, root, 1)
	code, v := e.do("GET", "/api/v1/runs/run_interrupted", "")
	if code != 200 || v["status"] != "failed" || !strings.Contains(v["error"].(string), "restarted") {
		t.Fatalf("got %d %v", code, v)
	}
	var evs []sseEvent
	for ev := range openSSE(t, e.srv.URL+"/api/v1/runs/run_interrupted/events", "") {
		evs = append(evs, ev)
	}
	if len(evs) != 2 || evs[0].Data.Seq != 4 || evs[1].Event != "complete" {
		t.Fatalf("events = %+v", evs)
	}
}

func TestDatasetsAndDownload(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	resp, err := http.Get(e.srv.URL + "/api/v1/datasets?queryType=dense&filtering=filtered")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Datasets []contract.Dataset `json:"datasets"` // shape expected by lib/api.ts fetchDatasets
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	list := body.Datasets
	if len(list) != 1 || list[0].ID != "filters" || list[0].Local.Status != contract.LocalNotDownloaded || list[0].DownloadSizeBytes != 456 {
		t.Fatalf("filtered list = %+v", list)
	}

	code, d := e.do("POST", "/api/v1/datasets/filters/download", "")
	if code != 202 || d["local"].(map[string]any)["status"] != "downloading" {
		t.Fatalf("download = %d %v", code, d)
	}
	if code, d := e.do("POST", "/api/v1/datasets/plain/download", ""); code != 200 || d["local"].(map[string]any)["status"] != "ready" {
		t.Fatalf("download ready = %d %v", code, d)
	}
	if code, _ := e.do("POST", "/api/v1/datasets/unknown/download", ""); code != 404 {
		t.Fatalf("unknown dataset = %d", code)
	}

	if code, d := e.do("POST", "/api/v1/datasets/filters/cancel", ""); code != 202 || d["id"] != "filters" {
		t.Fatalf("cancel = %d %v", code, d)
	}
	code, conflict := e.do("POST", "/api/v1/datasets/filters/cancel", "")
	if code != 409 || conflict["message"] == "" || conflict["dataset"].(map[string]any)["local"].(map[string]any)["status"] != "not_downloaded" {
		t.Fatalf("cancel with nothing in flight = %d %v", code, conflict)
	}
	if code, _ := e.do("POST", "/api/v1/datasets/plain/cancel", ""); code != 409 {
		t.Fatalf("cancelling a ready dataset = %d, want 409", code)
	}
	if code, _ := e.do("POST", "/api/v1/datasets/unknown/cancel", ""); code != 404 {
		t.Fatalf("cancel unknown dataset = %d", code)
	}
}

func TestCapacityIsExplicitlyUnavailable(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	code, body := e.do("POST", "/api/v1/capacity-estimates", payload(10))
	if code != 501 || body["code"] != "estimator_unavailable" {
		t.Fatalf("got %d %v", code, body)
	}
	for _, k := range []string{"total", "cpu", "ramBytes"} {
		if _, ok := body[k]; ok {
			t.Fatalf("capacity response contains a number field %q", k)
		}
	}
}

func TestSchemaAndCORS(t *testing.T) {
	e := newEnv(t, t.TempDir(), 1)
	code, s := e.do("GET", "/api/v1/schema", "")
	if code != 200 || s["schemaVersion"] != "1" {
		t.Fatalf("schema = %d", code)
	}
	req, _ := http.NewRequest("OPTIONS", e.srv.URL+"/api/v1/runs", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Fatalf("preflight = %d %v", resp.StatusCode, resp.Header)
	}
	req, _ = http.NewRequest("GET", e.srv.URL+"/api/v1/schema", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS allowed an unlisted origin")
	}
}

// VM same-origin: public origin must be allowed and same-origin without Origin must still serve healthz
func TestVMPublicOriginCORSAndHealthz(t *testing.T) {
	root := t.TempDir()
	e := newEnvWithCORS(t, root, []string{"https://vm.example.com:3000"}, 1)
	// Healthz without Origin (same-origin fetch) should succeed
	if code, _ := e.do("GET", "/healthz", ""); code != 200 {
		t.Fatalf("healthz without Origin = %d", code)
	}
	// Healthz via proxy path /healthz with Origin = public origin should allow CORS
	req, _ := http.NewRequest("GET", e.srv.URL+"/healthz", nil)
	req.Header.Set("Origin", "https://vm.example.com:3000")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://vm.example.com:3000" {
		t.Fatalf("public origin not allowed: %v", resp.Header)
	}
	// Preflight for POST /api/v1/runs from public origin
	req, _ = http.NewRequest("OPTIONS", e.srv.URL+"/api/v1/runs", nil)
	req.Header.Set("Origin", "https://vm.example.com:3000")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "https://vm.example.com:3000" {
		t.Fatalf("public origin preflight = %d %v", resp.StatusCode, resp.Header)
	}
	// Ensure credentials header present for allowed origin
	if resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatal("missing Allow-Credentials for public origin")
	}
	// Evil origin must not get CORS
	req, _ = http.NewRequest("GET", e.srv.URL+"/api/v1/schema", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if 	resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS allowed evil origin with VM config")
	}
}
