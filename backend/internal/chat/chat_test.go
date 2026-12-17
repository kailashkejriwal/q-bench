package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"qbench/internal/contract"
	"qbench/internal/llm"
)

const token = "fake-nutoken-for-tests"

type fakeCatalog []contract.CatalogDataset

func (c fakeCatalog) List() ([]contract.CatalogDataset, string) { return c, "test" }
func (c fakeCatalog) Get(id string) (contract.CatalogDataset, bool) {
	for _, d := range c {
		if d.ID == id {
			return d, true
		}
	}
	return contract.CatalogDataset{}, false
}

type fakeStore struct {
	mu    sync.Mutex
	ready map[string]bool
}

func (s *fakeStore) Status(d contract.CatalogDataset) contract.LocalStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready[d.ID] {
		return contract.LocalStatus{Status: contract.LocalReady}
	}
	return contract.LocalStatus{Status: contract.LocalNotDownloaded}
}

func ds(id string, n, size int64, filtering bool, quant ...string) contract.CatalogDataset {
	d := contract.CatalogDataset{ID: id, Version: "1", Name: "DS " + id, VectorCount: n, SupportedQueryTypes: []string{"dense"},
		SupportsFiltering: filtering, SupportedQuantization: quant,
		Vectors: []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: 8, Distance: "Cosine"}},
		Source:  contract.DatasetSource{SizeBytes: size}}
	if filtering {
		d.PayloadFields = []contract.PayloadField{{Name: "color", Type: "keyword", Filterable: true}, {Name: "blob", Type: "text"}}
	}
	return d
}

var testCatalog = fakeCatalog{
	ds("small-10k", 10_000, 5<<20, false, "scalar"),
	ds("mid-100k-a", 100_000, 300<<20, false, "scalar", "binary"),
	ds("mid-100k-b", 100_000, 200<<20, false),
	ds("filt-120k", 120_000, 400<<20, true, "scalar"),
	ds("big-1m", 1_000_000, 4<<30, false, "scalar"),
}

func loadSchema(t *testing.T) contract.Schema {
	t.Helper()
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

// fakeGateway replays scripted chat responses and records every request it receives.
type fakeGateway struct {
	mu         sync.Mutex
	models     []llm.ModelInfo
	modelCalls int
	modelErr   error
	script     []func(msgs []llm.Message) (*llm.Response, error)
	requests   [][]llm.Message
	usedModels []string
}

func (g *fakeGateway) ListModels(context.Context, string) ([]llm.ModelInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.modelCalls++
	return g.models, g.modelErr
}

func (g *fakeGateway) Chat(_ context.Context, tok, model string, msgs []llm.Message, tools []llm.Tool) (*llm.Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tok != token {
		return nil, &llm.Error{Kind: llm.KindAuth}
	}
	g.requests = append(g.requests, append([]llm.Message(nil), msgs...))
	g.usedModels = append(g.usedModels, model)
	if len(g.script) == 0 {
		return nil, fmt.Errorf("unexpected chat call %d", len(g.requests))
	}
	step := g.script[0]
	g.script = g.script[1:]
	return step(msgs)
}

func text(s string) func([]llm.Message) (*llm.Response, error) {
	return func([]llm.Message) (*llm.Response, error) {
		return &llm.Response{Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: llm.Text(s)}, FinishReason: "stop"}}}, nil
	}
}

type call struct{ id, name, args string }

func tools(calls ...call) func([]llm.Message) (*llm.Response, error) {
	return func([]llm.Message) (*llm.Response, error) {
		var tcs []llm.ToolCall
		for _, c := range calls {
			tcs = append(tcs, llm.ToolCall{ID: c.id, Type: "function", Function: llm.FunctionCall{Name: c.name, Arguments: c.args}})
		}
		return &llm.Response{Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", ToolCalls: tcs}, FinishReason: "tool_calls"}}}, nil
	}
}

func newTestManager(t *testing.T, g *fakeGateway, ready ...string) *Manager {
	t.Helper()
	if g.models == nil {
		g.models = []llm.ModelInfo{{ID: "muse-spark-816b"}, {ID: "tool-model"}, {ID: "embed-only"}}
	}
	st := &fakeStore{ready: map[string]bool{}}
	for _, r := range ready {
		st.ready[r] = true
	}
	return NewManager(loadSchema(t), testCatalog, st, g, Options{DefaultModel: "muse-spark-816b",
		CompatibleModels: []string{"muse-spark-816b", "tool-model"}})
}

func lastToolResult(t *testing.T, msgs []llm.Message) map[string]any {
	t.Helper()
	m := msgs[len(msgs)-1]
	if m.Role != "tool" {
		t.Fatalf("last message role %q, want tool", m.Role)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(m.Text()), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// ---- models ----

func TestModelsFilteredToReviewedListAndCached(t *testing.T) {
	g := &fakeGateway{}
	m := newTestManager(t, g)
	list, err := m.Models(context.Background(), token, false)
	if err != nil {
		t.Fatal(err)
	}
	// All chat models are now offered; unverified counts those not on the reviewed list.
	if len(list.Models) != 3 || list.Unverified != 1 || list.DefaultModel != "muse-spark-816b" {
		t.Fatalf("list %+v", list)
	}
	if list.Diagnostics == nil || list.Diagnostics.RawCount != 3 || list.Diagnostics.OfferedCount != 3 || list.Diagnostics.FilteredNonChat != 0 || list.Diagnostics.Source != "live" {
		t.Fatalf("diagnostics %+v", list.Diagnostics)
	}
	m.Models(context.Background(), token, false)
	if g.modelCalls != 1 {
		t.Fatalf("cache miss: %d gateway calls", g.modelCalls)
	}
	m.Models(context.Background(), token, true)
	if g.modelCalls != 2 {
		t.Fatalf("refresh did not refetch: %d", g.modelCalls)
	}
	m.Models(context.Background(), "other-token", false)
	if g.modelCalls != 3 {
		t.Fatal("cache shared across tokens")
	}
}

func TestDefaultModelOnlyWhenReturned(t *testing.T) {
	g := &fakeGateway{models: []llm.ModelInfo{{ID: "tool-model"}}}
	list, err := newTestManager(t, g).Models(context.Background(), token, false)
	if err != nil || list.DefaultModel != "" || len(list.Models) != 1 {
		t.Fatalf("list %+v %v", list, err)
	}
	g = &fakeGateway{models: []llm.ModelInfo{}}
	list, _ = newTestManager(t, g).Models(context.Background(), token, false)
	if len(list.Models) != 0 || list.DefaultModel != "" {
		t.Fatalf("empty: %+v", list)
	}
}

func TestValidateModelRefreshesBeforeRejecting(t *testing.T) {
	g := &fakeGateway{}
	m := newTestManager(t, g)
	if err := m.ValidateModel(context.Background(), token, ""); code(err) != CodeModelRequired {
		t.Fatalf("empty model: %v", err)
	}
	// Unverified chat models are now available; only non-chat metadata or unknown IDs are rejected.
	if err := m.ValidateModel(context.Background(), token, "embed-only"); err != nil {
		t.Fatalf("unverified chat model should be available: %v", err)
	}
	// Non-chat models via explicit API metadata should not be offered.
	g2 := &fakeGateway{models: []llm.ModelInfo{{ID: "text-embedding-ada", Type: "embedding"}, {ID: "muse-spark-816b"}}}
	m2 := newTestManager(t, g2)
	if err := m2.ValidateModel(context.Background(), token, "text-embedding-ada"); code(err) != CodeModelUnavail {
		t.Fatalf("non-chat model should be rejected: %v", err)
	}
	// Stale cache: the model is removed upstream after the list was cached.
	m.Models(context.Background(), token, false)
	g.mu.Lock()
	g.models = []llm.ModelInfo{{ID: "tool-model"}}
	g.mu.Unlock()
	if err := m.ValidateModel(context.Background(), token, "muse-spark-816b"); err != nil {
		t.Fatalf("cached model rejected before TTL: %v", err)
	}
	if err := m.ValidateModel(context.Background(), token, "brand-new"); code(err) != CodeModelUnavail {
		t.Fatalf("want model_unavailable, got %v", err)
	}
	if list, _ := m.Models(context.Background(), token, false); len(list.Models) != 1 {
		t.Fatalf("rejection did not refresh the cached list: %+v", list)
	}
	g.modelErr = &llm.Error{Kind: llm.KindAuth}
	if _, err := m.Models(context.Background(), token, true); err == nil {
		t.Fatal("auth error swallowed")
	}
}

func TestModelsShowsEveryChatModelWithDiagnostics(t *testing.T) {
	g := &fakeGateway{models: []llm.ModelInfo{
		{ID: "muse-spark-816b", DisplayName: "Muse Spark"}, {ID: "ntnx-muse-spark"}, {ID: "llama-70b"}, {ID: "dup"}, {ID: "dup"},
		{ID: "embed-1", Type: "embedding"},
	}}
	m := newTestManager(t, g)
	list, err := m.Models(context.Background(), token, false)
	if err != nil {
		t.Fatal(err)
	}
	// dup should be deduped, embed-1 filtered as non-chat via explicit type
	if len(list.Models) != 4 {
		t.Fatalf("expected 4 offered (dup deduped, embed filtered), got %d %+v", len(list.Models), list.Models)
	}
	if list.Diagnostics.RawCount != 6 || list.Diagnostics.OfferedCount != 4 || list.Diagnostics.FilteredDuplicate != 1 || list.Diagnostics.FilteredNonChat != 1 {
		t.Fatalf("diagnostics %+v", list.Diagnostics)
	}
	// IDs must be exact
	ids := map[string]bool{}
	for _, cm := range list.Models {
		ids[cm.ID] = true
		if cm.ID == "muse-spark-816b" && cm.DisplayName != "Muse Spark" {
			t.Fatalf("displayName not preserved %+v", cm)
		}
		if cm.ID == "muse-spark-816b" && cm.ToolSupport != "verified" {
			t.Fatalf("verified should be marked verified %+v", cm)
		}
		if cm.ID == "ntnx-muse-spark" && cm.ToolSupport != "unverified" {
			t.Fatalf("unverified marking %+v", cm)
		}
	}
	for _, want := range []string{"muse-spark-816b", "ntnx-muse-spark", "llama-70b", "dup"} {
		if !ids[want] {
			t.Fatalf("missing %q", want)
		}
	}
	if ids["embed-1"] {
		t.Fatal("non-chat should be filtered")
	}
}

func TestModelsUnknownToolCapabilityRemainsOffered(t *testing.T) {
	// No capabilities metadata; treat as chat and offer even if tool support unverified.
	g := &fakeGateway{models: []llm.ModelInfo{{ID: "new-chat-model"}}}
	m := newTestManager(t, g)
	list, _ := m.Models(context.Background(), token, false)
	if len(list.Models) != 1 || list.Models[0].ToolSupport != "unverified" {
		t.Fatalf("unknown capability should be offered as unverified %+v", list)
	}
}

func TestModelsRefreshClearsStaleAndRequiresNewSelection(t *testing.T) {
	g := &fakeGateway{models: []llm.ModelInfo{{ID: "a"}, {ID: "b"}}}
	m := newTestManager(t, g)
	list, _ := m.Models(context.Background(), token, false)
	if len(list.Models) != 2 {
		t.Fatalf("initial %v", list)
	}
	g.mu.Lock()
	g.models = []llm.ModelInfo{{ID: "b"}, {ID: "c"}}
	g.mu.Unlock()
	// Without refresh, cached list still has a
	list2, _ := m.Models(context.Background(), token, false)
	if len(list2.Models) != 2 {
		t.Fatalf("cached %v", list2)
	}
	// With refresh, stale 'a' gone, 'c' appears
	list3, _ := m.Models(context.Background(), token, true)
	if len(list3.Models) != 2 {
		t.Fatalf("refreshed %v", list3)
	}
	for _, cm := range list3.Models {
		if cm.ID == "a" {
			t.Fatal("stale model still offered")
		}
	}
}

func TestModelsHandlesPaginationViaGateway(t *testing.T) {
	// Simulate gateway that would paginate but our fake just returns all; ensure manager handles any count.
	g := &fakeGateway{models: func() []llm.ModelInfo {
		var out []llm.ModelInfo
		for i := 0; i < 25; i++ {
			out = append(out, llm.ModelInfo{ID: fmt.Sprintf("model-%02d", i)})
		}
		return out
	}()}
	m := newTestManager(t, g)
	list, _ := m.Models(context.Background(), token, false)
	if len(list.Models) != 25 || list.Diagnostics.RawCount != 25 {
		t.Fatalf("many models %+v", list.Diagnostics)
	}
}

// ---- turns ----

func TestFullListDatasetsRoundTrip(t *testing.T) {
	args := `{"targetVectorCount":100000,"queryType":"dense","filterMode":"unfiltered","quantization":"none","preference":"smallest"}`
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		tools(call{"call_abc123", "list_datasets", args}),
		func(msgs []llm.Message) (*llm.Response, error) {
			asst := msgs[len(msgs)-2]
			if asst.Role != "assistant" || asst.Content != nil || len(asst.ToolCalls) != 1 ||
				asst.ToolCalls[0].ID != "call_abc123" || asst.ToolCalls[0].Function.Arguments != args {
				return nil, fmt.Errorf("assistant tool-call turn not preserved: %+v", asst)
			}
			if msgs[len(msgs)-1].ToolCallID != "call_abc123" {
				return nil, fmt.Errorf("tool_call_id mismatch")
			}
			return text("**DS mid-100k-b** has exactly 100,000 vectors and is the smallest download.")(msgs)
		},
	}}
	m := newTestManager(t, g)
	res, err := m.Send(context.Background(), "", token, "muse-spark-816b", "Benchmark 100k vectors; dense; unfiltered; no quantization; recommend the smallest.")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.SessionID, "chat_") || len(res.SessionID) != len("chat_")+32 {
		t.Fatalf("session id %q", res.SessionID)
	}
	if len(res.Activities) != 1 || res.Activities[0].Status != "ok" || !strings.Contains(res.Activities[0].Label, "3 matches") {
		t.Fatalf("activities %+v", res.Activities)
	}
	result := lastToolResult(t, g.requests[1])
	if result["recommended"] != "mid-100k-b" {
		t.Fatalf("recommended %v (result %v)", result["recommended"], result)
	}
	ids := []string{}
	for _, d := range result["datasets"].([]any) {
		ids = append(ids, d.(map[string]any)["id"].(string))
	}
	if strings.Join(ids, ",") != "mid-100k-b,mid-100k-a,filt-120k" {
		t.Fatalf("order %v", ids)
	}
	for _, mdl := range g.usedModels {
		if mdl != "muse-spark-816b" {
			t.Fatalf("model substituted: %q", mdl)
		}
	}
	s := m.sessions[res.SessionID]
	if s.criteria.TargetVectorCount != 100000 || s.criteria.Preference != "smallest" || s.criteria.Quantization != "none" {
		t.Fatalf("criteria %+v", s.criteria)
	}
}

func TestListDatasetsNoMatchOffersNearest(t *testing.T) {
	m := newTestManager(t, &fakeGateway{})
	s := &Session{}
	res := m.listDatasets(s, listArgs{TargetVectorCount: 400_000, QueryType: "dense"})
	if len(res.Datasets) != 0 || res.Note == "" || len(res.Nearest) == 0 || res.Nearest[0].ID != "filt-120k" {
		t.Fatalf("result %+v", res)
	}
	res = m.listDatasets(&Session{}, listArgs{Quantization: "binary", Preference: "smallest"})
	if len(res.Datasets) != 1 || res.Recommended != "mid-100k-a" {
		t.Fatalf("quantization filter: %+v", res)
	}
}

func TestMultipleToolCallsInOneResponse(t *testing.T) {
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		tools(call{"c1", "get_capabilities", `{}`}, call{"c2", "get_dataset", `{"datasetId":"small-10k"}`}),
		func(msgs []llm.Message) (*llm.Response, error) {
			n := len(msgs)
			if msgs[n-2].ToolCallID != "c1" || msgs[n-1].ToolCallID != "c2" {
				return nil, fmt.Errorf("tool results out of order")
			}
			return text("Dense only.")(msgs)
		},
	}}
	res, err := newTestManager(t, g).Send(context.Background(), "", token, "tool-model", "what can you do?")
	if err != nil || len(res.Activities) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestUnknownToolAndMalformedArgumentsBecomeToolErrors(t *testing.T) {
	cases := []struct{ name, tool, args, wantErr string }{
		{"unknown tool", "run_shell", `{"cmd":"ls"}`, "unknown_tool"},
		{"invalid json", "list_datasets", `{"queryType":`, "invalid_arguments"},
		{"bad enum", "list_datasets", `{"queryType":"sparse-ish"}`, "invalid_arguments"},
		{"extra field", "list_datasets", `{"foo":1}`, "invalid_arguments"},
		{"out of range", "list_datasets", `{"targetVectorCount":5}`, "invalid_arguments"},
		{"not integer", "list_datasets", `{"targetVectorCount":1.5}`, "invalid_arguments"},
		{"missing required", "get_dataset", `{}`, "invalid_arguments"},
		{"unknown dataset", "get_dataset", `{"datasetId":"nope"}`, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
				tools(call{"x1", tc.tool, tc.args}),
				func(msgs []llm.Message) (*llm.Response, error) {
					got = lastToolResult(t, msgs)
					return text("Sorry, let me try that differently.")(msgs)
				},
			}}
			res, err := newTestManager(t, g).Send(context.Background(), "", token, "tool-model", "hi")
			if err != nil {
				t.Fatal(err)
			}
			if got["error"] != tc.wantErr || res.Activities[0].Status != "error" {
				t.Fatalf("result %v activities %+v", got, res.Activities)
			}
		})
	}
}

func TestToolLoopIsBoundedAndRolledBack(t *testing.T) {
	same := tools(call{"c", "get_capabilities", `{}`})
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){same, same, same, same}}
	m := newTestManager(t, g)
	_, err := m.Send(context.Background(), "", token, "tool-model", "loop please")
	if code(err) != CodeToolLoop {
		t.Fatalf("want tool_loop, got %v", err)
	}
	for _, s := range m.sessions {
		if len(s.history) != 0 {
			t.Fatalf("history not rolled back: %d messages", len(s.history))
		}
	}

	var steps []func([]llm.Message) (*llm.Response, error)
	for i := 0; i < 6; i++ {
		steps = append(steps, tools(call{fmt.Sprint("c", i), "get_dataset", fmt.Sprintf(`{"datasetId":"d%d"}`, i)}))
	}
	g = &fakeGateway{script: steps}
	if _, err := newTestManager(t, g).Send(context.Background(), "", token, "tool-model", "x"); code(err) != CodeToolLoop {
		t.Fatalf("round limit: %v", err)
	}
	if len(g.requests) != 6 {
		t.Fatalf("made %d requests, want 6", len(g.requests))
	}
}

func TestBadRepliesRejectedAndSessionUnchanged(t *testing.T) {
	cases := map[string]struct {
		step func([]llm.Message) (*llm.Response, error)
		want string
	}{
		"empty":         {text("   "), CodeEmptyReply},
		"raw tool json": {text(`{"name":"list_datasets","arguments":{}}`), CodeMalformedReply},
		"no choices":    {func([]llm.Message) (*llm.Response, error) { return &llm.Response{}, nil }, CodeMalformedReply},
		"tool_calls, empty": {func([]llm.Message) (*llm.Response, error) {
			return &llm.Response{Choices: []llm.Choice{{FinishReason: "tool_calls"}}}, nil
		}, CodeMalformedReply},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){text("First answer."), tc.step}}
			m := newTestManager(t, g)
			res, err := m.Send(context.Background(), "", token, "tool-model", "one")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Send(context.Background(), res.SessionID, token, "tool-model", "two"); code(err) != tc.want {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
			if n := len(m.sessions[res.SessionID].history); n != 2 {
				t.Fatalf("history has %d messages after failed turn, want 2", n)
			}
		})
	}
}

func TestUpstreamErrorPreservesSessionForRetry(t *testing.T) {
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		text("Which query type?"),
		func([]llm.Message) (*llm.Response, error) {
			return nil, &llm.Error{Kind: llm.KindUnavailable, Status: 503}
		},
		text("Got it: dense."),
	}}
	m := newTestManager(t, g)
	res, _ := m.Send(context.Background(), "", token, "tool-model", "benchmark something")
	if _, err := m.Send(context.Background(), res.SessionID, token, "tool-model", "dense"); err == nil {
		t.Fatal("want upstream error")
	}
	res2, err := m.Send(context.Background(), res.SessionID, token, "tool-model", "dense")
	if err != nil || res2.SessionID != res.SessionID {
		t.Fatalf("retry: %+v %v", res2, err)
	}
	if n := len(g.requests[2]); n != 4 { // system + user + assistant + retried user
		t.Fatalf("retry sent %d messages, want 4", n)
	}
}

// A clarification answer continues the same conversation: the earlier goal and
// question are resent and the goal is pinned in the system prompt.
func TestClarificationKeepsGoalAndHistory(t *testing.T) {
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		text("Do you want filtered or unfiltered search?"),
		text("Great, unfiltered it is."),
	}}
	m := newTestManager(t, g)
	res, err := m.Send(context.Background(), "", token, "tool-model", "I want to benchmark 100k vectors")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(context.Background(), res.SessionID, token, "tool-model", "unfiltered"); err != nil {
		t.Fatal(err)
	}
	second := g.requests[1]
	if len(second) != 4 || second[1].Text() != "I want to benchmark 100k vectors" || second[3].Text() != "unfiltered" {
		t.Fatalf("history not carried: %+v", second)
	}
	if !strings.Contains(second[0].Text(), "I want to benchmark 100k vectors") {
		t.Fatal("goal missing from system prompt")
	}
}

func TestTokenNeverSentToModel(t *testing.T) {
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		tools(call{"c", "list_datasets", `{}`}),
		text("ok"),
	}}
	if _, err := newTestManager(t, g).Send(context.Background(), "", token, "tool-model", "hello"); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(g.requests)
	if strings.Contains(string(b), token) {
		t.Fatal("token found in model messages")
	}
}

func TestSessionsAreOwnedAndUnguessable(t *testing.T) {
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){text("a"), text("b")}}
	m := newTestManager(t, g)
	r1, _ := m.Send(context.Background(), "", token, "tool-model", "x")
	r2, _ := m.Send(context.Background(), "", token, "tool-model", "y")
	if r1.SessionID == r2.SessionID {
		t.Fatal("session ids collide")
	}
	if _, err := m.session(r1.SessionID, "someone-else"); code(err) != CodeSessionOwner {
		t.Fatalf("other token: %v", err)
	}
	if _, err := m.session("chat_doesnotexist", token); code(err) != CodeSessionNotFound {
		t.Fatalf("unknown: %v", err)
	}
}

func TestToolsAreReadOnlyAllowlist(t *testing.T) {
	m := newTestManager(t, &fakeGateway{})
	var names []string
	for _, tl := range m.tools() {
		if tl.Type != "function" || tl.Function.Parameters["type"] != "object" {
			t.Fatalf("tool shape %+v", tl)
		}
		names = append(names, tl.Function.Name)
	}
	if strings.Join(names, ",") != "get_capabilities,list_datasets,get_dataset,propose_run" {
		t.Fatalf("tools %v", names)
	}
}

// ---- proposals and confirmation ----

func propose(t *testing.T, m *Manager, args string) (*TurnResult, map[string]any) {
	t.Helper()
	var result map[string]any
	g := m.gw.(*fakeGateway)
	g.script = append(g.script, tools(call{"p", "propose_run", args}), func(msgs []llm.Message) (*llm.Response, error) {
		result = lastToolResult(t, msgs)
		return text("Please review the configuration.")(msgs)
	})
	res, err := m.Send(context.Background(), "", token, "tool-model", "propose")
	if err != nil {
		t.Fatal(err)
	}
	return res, result
}

func TestProposeRunValidatesAndBuildsDefaults(t *testing.T) {
	m := newTestManager(t, &fakeGateway{}, "mid-100k-b")
	res, result := propose(t, m, `{"datasetId":"filt-120k","queryType":"dense","filterMode":"filtered","payloadIndexFields":["blob"]}`)
	if result["status"] != "invalid" || res.Proposal != nil {
		t.Fatalf("non-filterable index field: %v", result)
	}
	if fields := result["filterablePayloadFields"].([]any); len(fields) != 1 || fields[0] != "color" {
		t.Fatalf("fields %v", fields)
	}

	res, result = propose(t, m, `{"datasetId":"mid-100k-b","queryType":"dense","filterMode":"unfiltered","quantization":"none"}`)
	if result["status"] != "proposed" || res.Proposal == nil || !res.Proposal.Ready {
		t.Fatalf("valid proposal: %v %+v", result, res.Proposal)
	}
	p := res.Proposal.Payload
	if p.Deployment.Mode != "standalone" || p.Quantization.Technique != nil || len(p.Index.Effective) == 0 || len(p.Query.Effective) == 0 {
		t.Fatalf("payload %+v", p)
	}

	res, result = propose(t, m, `{"datasetId":"small-10k","queryType":"dense","filterMode":"unfiltered","quantization":"scalar"}`)
	if result["datasetReady"] != false || res.Proposal == nil || res.Proposal.Ready || len(res.Proposal.Blockers) == 0 {
		t.Fatalf("not-downloaded dataset: %v %+v", result, res.Proposal)
	}
}

func TestConfirmCreatesExactlyOneRun(t *testing.T) {
	m := newTestManager(t, &fakeGateway{}, "mid-100k-b")
	res, _ := propose(t, m, `{"datasetId":"mid-100k-b","queryType":"dense","filterMode":"unfiltered"}`)
	creates := 0
	create := func(p contract.RunPayload) (contract.RunView, string, error) {
		creates++
		if p.DatasetID != "mid-100k-b" {
			t.Fatalf("payload %+v", p)
		}
		return contract.RunView{RunID: "run_1", Status: contract.StatusQueued}, "", nil
	}
	if _, err := m.Confirm(res.SessionID, token, "prop_wrong", create); code(err) != CodeProposalStale {
		t.Fatalf("stale: %v", err)
	}
	if _, err := m.Confirm(res.SessionID, "other", res.Proposal.ID, create); code(err) != CodeSessionOwner {
		t.Fatalf("owner: %v", err)
	}
	r1, err := m.Confirm(res.SessionID, token, res.Proposal.ID, create)
	if err != nil || !r1.Created || r1.RunID != "run_1" {
		t.Fatalf("confirm: %+v %v", r1, err)
	}
	r2, err := m.Confirm(res.SessionID, token, res.Proposal.ID, create)
	if err != nil || r2.Created || r2.RunID != "run_1" || creates != 1 {
		t.Fatalf("second confirm: %+v %v creates=%d", r2, err, creates)
	}
}

func TestConfirmRejectsUnreadyAndReusesDuplicate(t *testing.T) {
	m := newTestManager(t, &fakeGateway{}, "mid-100k-b")
	if _, err := m.Confirm("", token, "x", nil); code(err) != CodeNoProposal {
		t.Fatalf("no proposal: %v", err)
	}
	res, _ := propose(t, m, `{"datasetId":"small-10k","queryType":"dense","filterMode":"unfiltered"}`)
	_, err := m.Confirm(res.SessionID, token, res.Proposal.ID, func(contract.RunPayload) (contract.RunView, string, error) {
		t.Fatal("create called for a dataset that is not downloaded")
		return contract.RunView{}, "", nil
	})
	if e, _ := IsUserError(err); e == nil || e.Code != CodeInvalidConfig || len(e.Fields) == 0 {
		t.Fatalf("unready: %v", err)
	}

	res, _ = propose(t, m, `{"datasetId":"mid-100k-b","queryType":"dense","filterMode":"unfiltered"}`)
	r, err := m.Confirm(res.SessionID, token, res.Proposal.ID, func(contract.RunPayload) (contract.RunView, string, error) {
		return contract.RunView{}, "run_existing", nil
	})
	if err != nil || r.Created || r.RunID != "run_existing" {
		t.Fatalf("duplicate: %+v %v", r, err)
	}
}
