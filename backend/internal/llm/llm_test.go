package llm_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"qbench/internal/llm"
)

const fakeToken = "test-token-not-real-123"

func gateway(t *testing.T, h http.HandlerFunc) *llm.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &llm.Client{BaseURL: srv.URL + "/", MaxTokens: 512, Timeout: 2 * time.Second}
}

func kindOf(t *testing.T, err error) llm.ErrorKind {
	t.Helper()
	var e *llm.Error
	if !errors.As(err, &e) {
		t.Fatalf("want *llm.Error, got %T %v", err, err)
	}
	if strings.Contains(e.Error(), fakeToken) {
		t.Fatalf("error leaks token: %v", e)
	}
	return e.Kind
}

func TestListModelsResponseShapes(t *testing.T) {
	for name, body := range map[string]string{
		"data":   `{"object":"list","data":[{"id":"a"},{"id":"b","name":"B"}]}`,
		"models": `{"models":[{"id":"a"},{"id":"b"}]}`,
		"array":  `[{"id":"a"},{"id":"b"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models" || r.Method != http.MethodGet {
					t.Errorf("%s %s", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+fakeToken {
					t.Errorf("Authorization %q", got)
				}
				io.WriteString(w, body)
			})
			got, err := c.ListModels(context.Background(), fakeToken)
			if err != nil || len(got) != 2 || got[0].ID != "a" {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":[]}`) })
	if got, err := c.ListModels(context.Background(), fakeToken); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %+v %v", got, err)
	}
}

func TestListModelsFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   llm.ErrorKind
	}{
		{"unauthorized echoes token", 401, `{"error":{"message":"invalid token ` + fakeToken + `"}}`, llm.KindAuth},
		{"forbidden", 403, `{"message":"no access"}`, llm.KindForbidden},
		{"unavailable html", 503, `<html>Bearer ` + fakeToken + `</html>`, llm.KindUnavailable},
		{"malformed", 200, `{"unexpected":true}`, llm.KindMalformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			_, err := c.ListModels(context.Background(), fakeToken)
			if got := kindOf(t, err); got != tc.want {
				t.Fatalf("kind %s want %s (%v)", got, tc.want, err)
			}
			if strings.Contains(err.Error(), "<html>") {
				t.Fatalf("raw body echoed: %v", err)
			}
		})
	}
}

func TestListModelsPagination(t *testing.T) {
	calls := 0
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.Contains(r.URL.Path, "/models") {
			if calls == 1 {
				w.Header().Set("Link", `<`+r.Host+`/models?after=cursor123>; rel="next"`)
				io.WriteString(w, `{"data":[{"id":"a"},{"id":"b"}],"has_more":true,"next":"/models?after=cursor123"}`)
				return
			}
			io.WriteString(w, `{"data":[{"id":"c"}]}`)
			return
		}
		t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
	})
	got, err := c.ListModels(context.Background(), fakeToken)
	if err != nil || len(got) != 3 || got[2].ID != "c" {
		t.Fatalf("paginated got %+v %v calls=%d", got, err, calls)
	}
	if calls != 2 {
		t.Fatalf("expected 2 pages, got %d", calls)
	}
}

func TestListModelsPreservesExactIDs(t *testing.T) {
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"ntnx-muse-spark-816b","display_name":"Muse Spark"},{"id":"llama-3.1-70b"},{"id":"mistral-large"}]}`)
	})
	got, err := c.ListModels(context.Background(), fakeToken)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %+v %v", got, err)
	}
	if got[0].ID != "ntnx-muse-spark-816b" || got[0].DisplayName != "Muse Spark" {
		t.Fatalf("exact ID/displayName not preserved: %+v", got[0])
	}
	if got[1].ID != "llama-3.1-70b" {
		t.Fatalf("id %q", got[1].ID)
	}
}

func TestListModelsNonChatMetadata(t *testing.T) {
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"chat-a"},{"id":"embed-b","type":"embedding"},{"id":"img-c","capabilities":["image"]}]}`)
	})
	// Client itself returns all; filtering is in chat manager, but verify metadata is parsed.
	got, _ := c.ListModels(context.Background(), fakeToken)
	if len(got) != 3 || got[1].Type != "embedding" {
		t.Fatalf("metadata %+v", got)
	}
}

func TestListModelsMalformedAndUnauthorized(t *testing.T) {
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		io.WriteString(w, `{"error":{"message":"invalid token"}}`)
	})
	_, err := c.ListModels(context.Background(), fakeToken)
	if kindOf(t, err) != llm.KindAuth {
		t.Fatalf("auth %v", err)
	}
	c2 := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"weird":123}`)
	})
	_, err = c2.ListModels(context.Background(), fakeToken)
	if kindOf(t, err) != llm.KindMalformed {
		t.Fatalf("malformed %v", err)
	}
}

// The outbound request must carry the exact model, nested function tools, and replay an
// assistant tool-call turn plus its tool result exactly as the gateway documents.
func TestChatOutboundRequestShape(t *testing.T) {
	var got map[string]any
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+fakeToken || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers %v", r.Header)
		}
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop","stop_reason":null}]}`)
	})
	args := `{"queryType": "dense"}`
	msgs := []llm.Message{
		{Role: "system", Content: llm.Text("sys")},
		{Role: "user", Content: llm.Text("hi")},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "call_1", Type: "function", Function: llm.FunctionCall{Name: "list_datasets", Arguments: args}}}},
		{Role: "tool", ToolCallID: "call_1", Content: llm.Text(`{"datasets":[]}`)},
	}
	tools := []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "list_datasets", Description: "d", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}}}}
	if _, err := c.Chat(context.Background(), fakeToken, "muse-spark-816b", msgs, tools); err != nil {
		t.Fatal(err)
	}
	if got["model"] != "muse-spark-816b" || got["max_tokens"] != float64(512) {
		t.Fatalf("model/max_tokens: %v %v", got["model"], got["max_tokens"])
	}
	tool := got["tools"].([]any)[0].(map[string]any)
	fn := tool["function"].(map[string]any)
	if tool["type"] != "function" || fn["name"] != "list_datasets" || fn["parameters"] == nil {
		t.Fatalf("tool shape %v", tool)
	}
	m := got["messages"].([]any)
	asst := m[2].(map[string]any)
	if v, ok := asst["content"]; !ok || v != nil {
		t.Fatalf("assistant tool-call content must be null: %v", asst)
	}
	call := asst["tool_calls"].([]any)[0].(map[string]any)
	if call["id"] != "call_1" || call["type"] != "function" || call["function"].(map[string]any)["arguments"] != args {
		t.Fatalf("tool call not echoed verbatim: %v", call)
	}
	toolMsg := m[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != `{"datasets":[]}` {
		t.Fatalf("tool message %v", toolMsg)
	}
	if strings.Contains(mustJSON(got), fakeToken) {
		t.Fatal("token appears in request body")
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestChatDecodesResponseVariants(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		text     string
		toolCall bool
		args     string
	}{
		{"text, null stop_reason", `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop","stop_reason":null}]}`, "hello", false, ""},
		{"text, numeric stop_reason", `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop","stop_reason":106}]}`, "hi", false, ""},
		{"text, string stop_reason", `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop","stop_reason":"eos"}]}`, "hi", false, ""},
		{"null finish_reason", `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":null}]}`, "hi", false, ""},
		{"content parts", `{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]},"finish_reason":"stop"}]}`, "ab", false, ""},
		{"tool call, null content, numeric stop_reason",
			`{"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_abc","type":"function","function":{"name":"list_datasets","arguments":"{\"queryType\":\"dense\"}"}}]},"finish_reason":"tool_calls","stop_reason":1}]}`,
			"", true, `{"queryType":"dense"}`},
		{"tool call with object arguments",
			`{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"get_capabilities","arguments":{}}}]},"finish_reason":"tool_calls"}]}`,
			"", true, `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := gateway(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.body) })
			resp, err := c.Chat(context.Background(), fakeToken, "m", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			ch := resp.Choices[0]
			if ch.Message.Text() != tc.text || ch.ToolCallRequested() != tc.toolCall {
				t.Fatalf("text %q toolCall %v", ch.Message.Text(), ch.ToolCallRequested())
			}
			if tc.toolCall {
				if ch.Message.Content != nil {
					t.Fatal("null content decoded as text")
				}
				if got := ch.Message.ToolCalls[0].Function.Arguments; got != tc.args {
					t.Fatalf("arguments %q want %q", got, tc.args)
				}
			}
		})
	}
}

func TestChatErrorClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   llm.ErrorKind
	}{
		{"context limit", 400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`, llm.KindContextLimit},
		{"tools rejected", 400, `{"error":{"message":"tools[0].function: field required"}}`, llm.KindToolsUnsupported},
		{"unknown model", 404, `{"error":{"message":"model not found"}}`, llm.KindModelNotFound},
		{"bad request", 400, `{"detail":"temperature invalid"}`, llm.KindBadRequest},
		{"rate limited", 429, `{}`, llm.KindRateLimited},
		{"unauthorized", 401, `{"message":"expired"}`, llm.KindAuth},
	}
	tools := []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "x"}}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			_, err := c.Chat(context.Background(), fakeToken, "m", nil, tools)
			if got := kindOf(t, err); got != tc.want {
				t.Fatalf("kind %s want %s (%v)", got, tc.want, err)
			}
		})
	}
}

func TestChatTimeoutAndCancel(t *testing.T) {
	block := make(chan struct{})
	c := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(block) })
	c.Timeout = 50 * time.Millisecond
	if _, err := c.Chat(context.Background(), fakeToken, "m", nil, nil); kindOf(t, err) != llm.KindTimeout {
		t.Fatalf("want timeout, got %v", err)
	}
	c.Timeout = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	if _, err := c.Chat(ctx, fakeToken, "m", nil, nil); kindOf(t, err) != llm.KindCancelled {
		t.Fatalf("want cancelled, got %v", err)
	}
}

func TestRedact(t *testing.T) {
	got := llm.Redact("auth Bearer abc.def failed for "+fakeToken, fakeToken)
	if strings.Contains(got, "abc.def") || strings.Contains(got, fakeToken) {
		t.Fatalf("not redacted: %q", got)
	}
}
