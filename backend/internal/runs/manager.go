// Package runs owns run lifecycle: validation, persistence, concurrency, cancellation, and event fan-out.
//
// Layout under root (one directory per run):
//
//	<runId>/spec.json     immutable RunSpec submitted to the executor
//	<runId>/state.json    latest status, progress and metrics
//	<runId>/events.jsonl  append-only event log (SSE replay source)
//	<runId>/report.json   final report, written before the terminal event
package runs

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"qbench/internal/catalog"
	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/executor"
	"qbench/internal/validate"
)

var (
	ErrNotFound  = errors.New("run not found")
	ErrNotActive = errors.New("run is not active")
	ErrNoReport  = errors.New("report not available")
)

// DuplicateError is returned when an identical configuration is already queued or running.
type DuplicateError struct{ RunID string }

func (e *DuplicateError) Error() string {
	return "an identical run is already in progress: " + e.RunID
}

// ValidationError carries field errors in the UI's format.
type ValidationError struct{ Fields []contract.FieldError }

func (e *ValidationError) Error() string { return "configuration is invalid" }

type state struct {
	RunID         string             `json:"runId"`
	Status        contract.RunStatus `json:"status"`
	CreatedAt     time.Time          `json:"createdAt"`
	StartedAt     *time.Time         `json:"startedAt,omitempty"`
	FinishedAt    *time.Time         `json:"finishedAt,omitempty"`
	Error         string             `json:"error,omitempty"`
	Fingerprint   string             `json:"fingerprint"`
	LastSeq       int64              `json:"lastSeq"`
	LatestMetrics *contract.Sample   `json:"latestMetrics,omitempty"`
	Progress      *contract.Progress `json:"progress,omitempty"`
}

type run struct {
	st     state
	events *os.File
	subs   map[chan contract.Event]struct{}
	cancel context.CancelFunc
	reason string
}

type Deps struct {
	Root          string
	Schema        contract.Schema
	Catalog       catalog.Catalog
	Datasets      datasets.Store
	Executor      executor.RunExecutor
	MaxConcurrent int
}

type Manager struct {
	d    Deps
	sem  chan struct{}
	mu   sync.Mutex
	runs map[string]*run
	wg   sync.WaitGroup
}

// Open loads persisted runs. Runs that were active when the backend stopped are marked failed;
// the caller is responsible for removing their containers.
func Open(d Deps) (*Manager, error) {
	if err := os.MkdirAll(d.Root, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{d: d, sem: make(chan struct{}, max(1, d.MaxConcurrent)), runs: map[string]*run{}}
	entries, err := os.ReadDir(d.Root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var st state
		raw, err := os.ReadFile(filepath.Join(d.Root, e.Name(), "state.json"))
		if err == nil {
			err = json.Unmarshal(raw, &st)
		}
		if err != nil {
			log.Printf("runs: skipping %s: %v", e.Name(), err)
			continue
		}
		r := &run{st: st}
		m.runs[st.RunID] = r
		if !st.Status.Terminal() {
			if r.events, err = m.openEvents(st.RunID); err != nil {
				return nil, err
			}
			m.terminate(r, contract.StatusFailed, "The backend restarted while this run was in progress; its Qdrant container was removed.")
		}
	}
	return m, nil
}

func (m *Manager) dir(id string) string { return filepath.Join(m.d.Root, id) }

func (m *Manager) openEvents(id string) (*os.File, error) {
	return os.OpenFile(filepath.Join(m.dir(id), "events.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

// Create validates the payload and enqueues a run.
func (m *Manager) Create(p contract.RunPayload) (contract.RunView, error) {
	var ds *contract.CatalogDataset
	local := contract.LocalStatus{Status: contract.LocalNotDownloaded}
	if d, ok := m.d.Catalog.Get(p.DatasetID); ok {
		ds = &d
		local = m.d.Datasets.Status(d)
	}
	resolved, fieldErrs := validate.Run(m.d.Schema, p, ds, local)
	if len(fieldErrs) > 0 {
		return contract.RunView{}, &ValidationError{Fields: fieldErrs}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return contract.RunView{}, err
	}
	sum := sha256.Sum256(raw)
	fingerprint := hex.EncodeToString(sum[:])

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.st.Fingerprint == fingerprint && !r.st.Status.Terminal() {
			return contract.RunView{}, &DuplicateError{RunID: r.st.RunID}
		}
	}
	id := newRunID()
	spec := contract.RunSpec{
		SpecVersion: contract.RunSpecVersion, RunID: id, Payload: p, Resolved: resolved,
		Dataset: contract.DatasetRef{ID: ds.ID, Version: ds.Version, Checksum: ds.Source.Checksum, Vectors: ds.Vectors, GroundTruth: ds.GroundTruth, SparseProfile: ds.SparseProfile, HybridProfile: ds.HybridProfile},
	}
	if err := os.MkdirAll(m.dir(id), 0o755); err != nil {
		return contract.RunView{}, err
	}
	specJSON, _ := json.MarshalIndent(spec, "", "  ")
	if err := writeAtomic(filepath.Join(m.dir(id), "spec.json"), specJSON); err != nil {
		return contract.RunView{}, err
	}
	events, err := m.openEvents(id)
	if err != nil {
		return contract.RunView{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{st: state{RunID: id, Status: contract.StatusQueued, CreatedAt: time.Now().UTC(), Fingerprint: fingerprint},
		events: events, subs: map[chan contract.Event]struct{}{}, cancel: cancel}
	m.runs[id] = r
	m.emitLocked(r, contract.Event{Type: contract.EventState, Status: contract.StatusQueued, Message: "Run queued"})

	m.wg.Add(1)
	go m.execute(ctx, r, spec)
	return m.viewLocked(r), nil
}

func (m *Manager) execute(ctx context.Context, r *run, spec contract.RunSpec) {
	defer m.wg.Done()
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		m.finish(r, nil, ctx.Err())
		return
	}
	m.mu.Lock()
	now := time.Now().UTC()
	r.st.StartedAt = &now
	m.mu.Unlock()
	rep, err := m.d.Executor.Execute(ctx, spec, &sink{m: m, r: r})
	if err != nil && ctx.Err() != nil {
		err = context.Canceled
	}
	m.finish(r, rep, err)
}

func (m *Manager) finish(r *run, rep *contract.Report, err error) {
	status, msg := contract.StatusCompleted, "Run completed"
	switch {
	case errors.Is(err, context.Canceled):
		status, msg = contract.StatusCancelled, "Run cancelled"
		m.mu.Lock()
		if r.reason != "" {
			msg += ": " + r.reason
		}
		m.mu.Unlock()
	case err != nil:
		status, msg = contract.StatusFailed, err.Error()
	}
	if rep != nil {
		rep.Status = status
		raw, _ := json.MarshalIndent(rep, "", "  ")
		if werr := writeAtomic(filepath.Join(m.dir(r.st.RunID), "report.json"), raw); werr != nil {
			log.Printf("runs: write report %s: %v", r.st.RunID, werr)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.terminate(r, status, msg)
}

// terminate records the terminal state and closes subscribers. Caller holds m.mu (or is in Open).
func (m *Manager) terminate(r *run, status contract.RunStatus, msg string) {
	now := time.Now().UTC()
	r.st.FinishedAt = &now
	if status != contract.StatusCompleted {
		r.st.Error = msg
	}
	m.emitLocked(r, contract.Event{Type: contract.EventState, Status: status, Message: msg})
	m.emitLocked(r, contract.Event{Type: contract.EventComplete, Status: status, Message: msg})
	for ch := range r.subs {
		close(ch)
	}
	r.subs = nil
	if r.events != nil {
		r.events.Close()
		r.events = nil
	}
	r.cancel = nil
}

// emitLocked sequences, persists, and broadcasts an event. Caller holds m.mu.
func (m *Manager) emitLocked(r *run, ev contract.Event) {
	r.st.LastSeq++
	ev.Seq, ev.RunID, ev.Time = r.st.LastSeq, r.st.RunID, time.Now().UTC()
	switch ev.Type {
	case contract.EventState:
		r.st.Status = ev.Status
	case contract.EventProgress:
		p := ev.Data.(contract.Progress)
		r.st.Progress = &p
	case contract.EventMetrics:
		s := ev.Data.(contract.Sample)
		r.st.LatestMetrics = &s
	}
	if r.events != nil {
		line, _ := json.Marshal(ev)
		if _, err := r.events.Write(append(line, '\n')); err != nil {
			log.Printf("runs: append event %s: %v", r.st.RunID, err)
		}
	}
	raw, _ := json.MarshalIndent(r.st, "", "  ")
	if err := writeAtomic(filepath.Join(m.dir(r.st.RunID), "state.json"), raw); err != nil {
		log.Printf("runs: write state %s: %v", r.st.RunID, err)
	}
	for ch := range r.subs {
		select {
		case ch <- ev:
		default: // slow subscriber: drop it; it reconnects with Last-Event-ID and replays from disk
			close(ch)
			delete(r.subs, ch)
		}
	}
}

type sink struct {
	m *Manager
	r *run
}

func (s *sink) emit(ev contract.Event) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.r.st.Status.Terminal() {
		return
	}
	s.m.emitLocked(s.r, ev)
}

func (s *sink) State(status contract.RunStatus, message string) {
	if status.Terminal() {
		return // terminal states are owned by the manager
	}
	s.emit(contract.Event{Type: contract.EventState, Status: status, Message: message})
}
func (s *sink) Progress(p contract.Progress) {
	s.emit(contract.Event{Type: contract.EventProgress, Data: p})
}
func (s *sink) Metrics(x contract.Sample) {
	s.emit(contract.Event{Type: contract.EventMetrics, Data: x})
}
func (s *sink) Warning(msg string) { s.emit(contract.Event{Type: contract.EventWarning, Message: msg}) }

func (m *Manager) Get(id string) (contract.RunView, error) {
	m.mu.Lock()
	r, ok := m.runs[id]
	if !ok {
		m.mu.Unlock()
		return contract.RunView{}, ErrNotFound
	}
	v := m.viewLocked(r)
	m.mu.Unlock()
	if v.Status.Terminal() {
		v.Report, _ = m.Report(id)
	}
	return v, nil
}

func (m *Manager) List() []contract.RunView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.RunView, 0, len(m.runs))
	for _, r := range m.runs {
		v := m.viewLocked(r)
		// Enrich with spec metadata for export UI (best-effort; ignore read errors).
		if spec, err := m.readSpec(v.RunID); err == nil {
			v.DatasetID = spec.Dataset.ID
			v.QueryType = spec.Resolved.QueryType
			v.FilterMode = spec.Resolved.FilterMode
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b contract.RunView) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out
}

func (m *Manager) viewLocked(r *run) contract.RunView {
	v := contract.RunView{RunID: r.st.RunID, Status: r.st.Status, CreatedAt: r.st.CreatedAt, StartedAt: r.st.StartedAt,
		FinishedAt: r.st.FinishedAt, Error: r.st.Error, LatestMetrics: r.st.LatestMetrics, Progress: r.st.Progress}
	if spec, err := m.readSpec(r.st.RunID); err == nil {
		v.DatasetID = spec.Dataset.ID
		v.QueryType = spec.Resolved.QueryType
		v.FilterMode = spec.Resolved.FilterMode
	}
	return v
}

func (m *Manager) readSpec(id string) (contract.RunSpec, error) {
	raw, err := os.ReadFile(filepath.Join(m.dir(id), "spec.json"))
	if err != nil {
		return contract.RunSpec{}, err
	}
	var s contract.RunSpec
	return s, json.Unmarshal(raw, &s)
}

func (m *Manager) Report(id string) (*contract.Report, error) {
	m.mu.Lock()
	r, ok := m.runs[id]
	terminal := ok && r.st.Status.Terminal()
	m.mu.Unlock()
	if !ok {
		return nil, ErrNotFound
	}
	if !terminal {
		return nil, ErrNoReport
	}
	raw, err := os.ReadFile(filepath.Join(m.dir(id), "report.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoReport
	}
	if err != nil {
		return nil, err
	}
	var rep contract.Report
	return &rep, json.Unmarshal(raw, &rep)
}

func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return ErrNotFound
	}
	if r.cancel == nil {
		return ErrNotActive
	}
	r.reason = "requested by user"
	r.cancel()
	return nil
}

// Subscribe returns persisted events with seq > after and, for active runs, a channel of live events.
// The channel is closed when the run ends or the subscriber falls behind. ch is nil for finished runs.
func (m *Manager) Subscribe(id string, after int64) (replay []contract.Event, ch <-chan contract.Event, unsubscribe func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return nil, nil, nil, ErrNotFound
	}
	if replay, err = m.readEvents(id, after); err != nil {
		return nil, nil, nil, err
	}
	if r.subs == nil {
		return replay, nil, func() {}, nil
	}
	c := make(chan contract.Event, 256)
	r.subs[c] = struct{}{}
	return replay, c, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := r.subs[c]; ok {
			delete(r.subs, c)
			close(c)
		}
	}, nil
}

func (m *Manager) readEvents(id string, after int64) ([]contract.Event, error) {
	f, err := os.Open(filepath.Join(m.dir(id), "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []contract.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var ev contract.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue // a torn final line after a crash
		}
		if ev.Seq > after {
			out = append(out, ev)
		}
	}
	return out, sc.Err()
}

// Shutdown cancels active runs and waits for executors to clean up.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	for _, r := range m.runs {
		if r.cancel != nil {
			r.reason = "backend shutting down"
			r.cancel()
		}
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newRunID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "run_" + strings.ToLower(time.Now().UTC().Format("20060102t150405")) + "_" + hex.EncodeToString(b)
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("publish %s: %w", path, err)
	}
	return nil
}
