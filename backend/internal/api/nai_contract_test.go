package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"qbench/internal/api"
	"qbench/internal/chat"
	"qbench/internal/contract"
	"qbench/internal/llm"
	"qbench/internal/runs"
)

const testToken = "placeholder-nutoken-0000"

// fakeNAI is an httptest NAI gateway. chat receives each decoded /chat/completions body
// and returns the raw JSON response.
type fakeNAI struct {
	t        *testing.T
	mu       sync.Mutex
	models   string
	status   int
	errBody  string
	chat     []func(req map[string]any) string
	bodies   []string
	auth     []string
	modelHit int
}

func (f *fakeNAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	f.bodies = append(f.bodies, string(raw))
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if f.status != 0 {
		w.WriteHeader(f.status)
		io.WriteString(w, f.errBody)
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		f.modelHit++
		io.WriteString(w, f.models)
	case "/v1/chat/completions":
		if len(f.chat) == 0 {
			f.t.Errorf("unexpected chat completion")
			w.WriteHeader(500)
			return
		}
		var req map[string]any
		json.Unmarshal(raw, &req)
		step := f.chat[0]
		f.chat = f.chat[1:]
		io.WriteString(w, step(req))
	default:
		w.WriteHeader(404)
	}
}

type chatEnv struct {
	*env
	nai *fakeNAI
}

func newChatEnv(t *testing.T) *chatEnv {
	t.Helper()
	nai := &fakeNAI{t: t, models: `{"data":[{"id":"muse-spark-816b"},{"id":"other-model"},{"id":"embedder"}]}`}
	naiSrv := httptest.NewServer(nai)
	t.Cleanup(naiSrv.Close)

	e := &env{t: t, root: t.TempDir(), exec: &fakeExec{release: make(chan struct{}), started: make(chan string, 10)}}
	store := &fakeStore{status: map[string]contract.LocalState{"plain": contract.LocalReady}}
	schema := loadSchema(t)
	cat := fakeCatalog{datasetsFixture}
	mgr, err := runs.Open(runs.Deps{Root: e.root, Schema: schema, Catalog: cat, Datasets: store, Executor: e.exec, MaxConcurrent: 1})
	if err != nil {
		t.Fatal(err)
	}
	e.mgr = mgr
	gw := &llm.Client{BaseURL: naiSrv.URL + "/v1", MaxTokens: 256, Timeout: 5 * time.Second}
	cm := chat.NewManager(schema, cat, store, gw, chat.Options{DefaultModel: "muse-spark-816b", CompatibleModels: []string{"muse-spark-816b", "other-model"}})
	s := &api.Server{Schema: schema, Catalog: cat, Datasets: store, Runs: mgr, Chat: cm, CORSOrigins: []string{"http://localhost:3123"}}
	e.srv = httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		close(e.exec.release)
		_ = mgr.Shutdown(context.Background())
		e.srv.Close()
	})
	return &chatEnv{env: e, nai: nai}
}

func (c *chatEnv) send(body string) (int, map[string]any) {
	return c.do("POST", "/api/v1/chat", body, "X-NuToken", testToken, "Content-Type", "application/json")
}

func toolCallResp(id, name, args string) string {
	a, _ := json.Marshal(args)
	return `{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"` +
		id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(a) + `}}]},"finish_reason":"tool_calls","stop_reason":1}]}`
}

func textResp(s string) string {
	b, _ := json.Marshal(s)
	return `{"id":"y","choices":[{"index":0,"message":{"role":"assistant","content":` + string(b) + `},"finish_reason":"stop","stop_reason":null}]}`
}

func lastMessage(req map[string]any) map[string]any {
	msgs := req["messages"].([]any)
	return msgs[len(msgs)-1].(map[string]any)
}

func TestChatStatusAndDisabledMode(t *testing.T) {
	// Live chat is always enabled; even with Chat=nil, status should be live (no disabled mode).
	s := &api.Server{Schema: loadSchema(t), Catalog: fakeCatalog{datasetsFixture}, Datasets: &fakeStore{}, Chat: chat.NewManager(loadSchema(t), fakeCatalog{datasetsFixture}, &fakeStore{status: map[string]contract.LocalState{}}, &llm.Client{BaseURL: "http://example.com/v1"}, chat.Options{DefaultModel: "muse-spark-816b"})}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	e := &env{t: t, srv: srv}
	code, body := e.do("GET", "/api/v1/chat/status", "")
	if code != 200 || body["enabled"] != true || body["mode"] != "live" {
		t.Fatalf("%d %v", code, body)
	}
	// When Chat is nil, we now return internal error, not chat_disabled (live chat is always enabled).
	s2 := &api.Server{Schema: loadSchema(t), Catalog: fakeCatalog{datasetsFixture}, Datasets: &fakeStore{}}
	srv2 := httptest.NewServer(s2.Handler())
	defer srv2.Close()
	e2 := &env{t: t, srv: srv2}
	code, body = e2.do("POST", "/api/v1/chat", `{"message":"hi","model":"m"}`, "X-NuToken", testToken)
	if code != http.StatusInternalServerError {
		t.Fatalf("expected internal error when Chat nil, got %d %v", code, body)
	}

	c := newChatEnv(t)
	if code, body = c.do("GET", "/api/v1/chat/status", ""); body["enabled"] != true || body["mode"] != "live" {
		t.Fatalf("%d %v", code, body)
	}
}

func TestChatModelsEndpoint(t *testing.T) {
	c := newChatEnv(t)
	code, body := c.do("GET", "/api/v1/chat/models", "")
	if code != 401 || body["code"] != "token_required" {
		t.Fatalf("missing token: %d %v", code, body)
	}
	code, body = c.do("GET", "/api/v1/chat/models", "", "X-NuToken", testToken)
	models := body["models"].([]any)
	if code != 200 || len(models) != 3 || body["defaultModel"] != "muse-spark-816b" || body["unverified"] != float64(1) {
		t.Fatalf("%d %v", code, body)
	}
	diag, ok := body["diagnostics"].(map[string]any)
	if !ok || diag["rawCount"] != float64(3) || diag["offeredCount"] != float64(3) {
		t.Fatalf("diagnostics %v", body["diagnostics"])
	}
	if c.nai.auth[0] != "Bearer "+testToken {
		t.Fatalf("upstream Authorization %q", c.nai.auth[0])
	}
	c.do("GET", "/api/v1/chat/models", "", "X-NuToken", testToken)
	c.do("GET", "/api/v1/chat/models?refresh=1", "", "X-NuToken", testToken)
	if c.nai.modelHit != 2 {
		t.Fatalf("want cached + one refresh = 2 upstream calls, got %d", c.nai.modelHit)
	}

	c.nai.status, c.nai.errBody = 401, `{"error":{"message":"bad token `+testToken+`"}}`
	code, body = c.do("GET", "/api/v1/chat/models?refresh=1", "", "X-NuToken", testToken)
	if code != 401 || body["code"] != "nai_auth" {
		t.Fatalf("upstream 401: %d %v", code, body)
	}
	c.nai.status, c.nai.errBody = 503, `<html>down</html>`
	code, body = c.do("GET", "/api/v1/chat/models?refresh=1", "", "X-NuToken", testToken)
	if code != 502 || body["code"] != "nai_unavailable" {
		t.Fatalf("upstream 503: %d %v", code, body)
	}
	c.nai.status, c.nai.models = 0, `{"data":[]}`
	code, body = c.do("GET", "/api/v1/chat/models?refresh=1", "", "X-NuToken", testToken)
	if code != 200 || len(body["models"].([]any)) != 0 || body["defaultModel"] != nil {
		t.Fatalf("empty: %d %v", code, body)
	}
}

// Full live-mode flow against a fake gateway: list datasets, propose, answer, confirm,
// and observe exactly one run.
func TestChatEndToEndWithFakeNAI(t *testing.T) {
	c := newChatEnv(t)
	c.nai.chat = []func(map[string]any) string{
		func(req map[string]any) string {
			if req["model"] != "muse-spark-816b" {
				t.Errorf("model %v", req["model"])
			}
			tools := req["tools"].([]any)
			for _, tl := range tools {
				m := tl.(map[string]any)
				if m["type"] != "function" || m["function"].(map[string]any)["name"] == "create_run" {
					t.Errorf("bad tool %v", m)
				}
			}
			return toolCallResp("call_123", "list_datasets", `{"queryType":"dense","filterMode":"unfiltered","preference":"smallest"}`)
		},
		func(req map[string]any) string {
			tool := lastMessage(req)
			if tool["role"] != "tool" || tool["tool_call_id"] != "call_123" || !strings.Contains(tool["content"].(string), `"recommended":"plain"`) {
				t.Errorf("tool message %v", tool)
			}
			return textResp("The smallest is **Plain**. Unfiltered and no quantization?")
		},
		func(req map[string]any) string {
			if n := len(req["messages"].([]any)); n != 6 { // system, user, assistant(tool), tool, assistant, user
				t.Errorf("second turn sent %d messages", n)
			}
			return toolCallResp("call_456", "propose_run", `{"datasetId":"plain","queryType":"dense","filterMode":"unfiltered","quantization":"none"}`)
		},
		func(req map[string]any) string {
			if !strings.Contains(lastMessage(req)["content"].(string), `"status":"proposed"`) {
				t.Errorf("propose result %v", lastMessage(req))
			}
			return textResp("Here is the configuration. Review it and press **Confirm**.")
		},
	}
	code, r1 := c.send(`{"message":"Benchmark the smallest dense dataset","model":"muse-spark-816b"}`)
	if code != 200 || r1["sessionId"] == nil || r1["content"] == "" {
		t.Fatalf("turn 1: %d %v", code, r1)
	}
	acts := r1["activities"].([]any)
	if len(acts) != 1 || acts[0].(map[string]any)["tool"] != "list_datasets" {
		t.Fatalf("activities %v", acts)
	}
	sid := r1["sessionId"].(string)
	code, r2 := c.send(`{"message":"yes","model":"muse-spark-816b","sessionId":"` + sid + `"}`)
	if code != 200 || r2["sessionId"] != sid {
		t.Fatalf("turn 2: %d %v", code, r2)
	}
	prop := r2["proposal"].(map[string]any)
	if prop["ready"] != true || prop["payload"].(map[string]any)["datasetId"] != "plain" {
		t.Fatalf("proposal %v", prop)
	}
	if runsList := c.mgr.List(); len(runsList) != 0 {
		t.Fatalf("a run exists before confirmation: %v", runsList)
	}

	confirm := `{"action":"confirm","proposalId":"` + prop["id"].(string) + `"}`
	code, cr := c.do("POST", "/api/v1/chat/"+sid+"/confirm", confirm, "X-NuToken", testToken)
	if code != 201 || cr["runId"] == nil || cr["created"] != true {
		t.Fatalf("confirm: %d %v", code, cr)
	}
	code, cr2 := c.do("POST", "/api/v1/chat/"+sid+"/confirm", confirm, "X-NuToken", testToken)
	if code != 200 || cr2["runId"] != cr["runId"] || cr2["created"] != false {
		t.Fatalf("repeat confirm: %d %v", code, cr2)
	}
	if n := len(c.mgr.List()); n != 1 {
		t.Fatalf("%d runs created, want 1", n)
	}
	c.waitStatus(cr["runId"].(string), contract.StatusPreparing)

	for i, b := range c.nai.bodies {
		if strings.Contains(b, testToken) {
			t.Fatalf("upstream body %d contains token", i)
		}
	}
	for _, a := range c.nai.auth {
		if a != "Bearer "+testToken {
			t.Fatalf("Authorization %q", a)
		}
	}
}

func TestChatRequestValidationAndErrors(t *testing.T) {
	c := newChatEnv(t)
	cases := []struct {
		name, body string
		status     int
		code       string
	}{
		{"no model", `{"message":"hi"}`, 400, "model_required"},
		{"unverified model", `{"message":"hi","model":"unknown-model-xyz"}`, 400, "model_unavailable"},
		{"empty message", `{"message":"  ","model":"muse-spark-816b"}`, 400, "bad_request"},
		{"token pasted in chat", `{"message":"my token is ` + testToken + `","model":"muse-spark-816b"}`, 400, "token_in_message"},
		{"unknown session", `{"message":"hi","model":"muse-spark-816b","sessionId":"chat_nope"}`, 404, "session_not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := c.send(tc.body)
			if code != tc.status || body["code"] != tc.code {
				t.Fatalf("%d %v", code, body)
			}
		})
	}

	upstream := []struct {
		name, errBody string
		status        int
		wantStatus    int
		code          string
	}{
		{"context limit", `{"error":{"message":"maximum context length exceeded"}}`, 400, 400, "context_limit"},
		{"bad request leaking token", `{"error":{"message":"rejected Bearer ` + testToken + `"}}`, 400, 502, "nai_bad_request"},
		{"auth", `{}`, 401, 401, "nai_auth"},
		{"gateway down", `oops`, 502, 502, "nai_unavailable"},
	}
	for _, tc := range upstream {
		t.Run(tc.name, func(t *testing.T) {
			c.nai.mu.Lock()
			c.nai.chat = []func(map[string]any) string{func(map[string]any) string { return "" }}
			c.nai.mu.Unlock()
			// Warm the model cache before making the gateway fail.
			c.do("GET", "/api/v1/chat/models", "", "X-NuToken", testToken)
			c.nai.mu.Lock()
			c.nai.status, c.nai.errBody = tc.status, tc.errBody
			c.nai.mu.Unlock()
			defer func() { c.nai.mu.Lock(); c.nai.status = 0; c.nai.chat = nil; c.nai.mu.Unlock() }()
			code, body := c.send(`{"message":"hi","model":"muse-spark-816b"}`)
			raw, _ := json.Marshal(body)
			if code != tc.wantStatus || body["code"] != tc.code || strings.Contains(string(raw), testToken) {
				t.Fatalf("%d %s", code, raw)
			}
		})
	}
}

func TestChatCORSAllowsTokenHeader(t *testing.T) {
	c := newChatEnv(t)
	req, _ := http.NewRequest("OPTIONS", c.srv.URL+"/api/v1/chat", nil)
	req.Header.Set("Origin", "http://localhost:3123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3123" ||
		!strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), "X-NuToken") {
		t.Fatalf("headers %v", resp.Header)
	}
}
