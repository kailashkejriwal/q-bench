// Package llm is a minimal client for the Nutanix AI (NAI) Gateway's OpenAI-compatible
// /models and /chat/completions endpoints. The NuToken is supplied per call, sent only as
// "Authorization: Bearer …", and never logged, stored, or included in returned errors.
// NAI diagnostics: [NAI] method status model corr body= Origin header: not forwarded Do not forward browser Origin
package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const maxResponseBytes = 4 << 20

// Message is one chat-completions message. Content is a pointer because assistant
// tool-call messages carry "content": null on the wire.
type Message struct {
	Role       string     `json:"role"`
	Content    *string    `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// Text returns a pointer to s, for building Message.Content.
func Text(s string) *string { return &s }

// Text returns the message content, or "" when it is null.
func (m Message) Text() string {
	if m.Content == nil {
		return ""
	}
	return *m.Content
}

func (m *Message) UnmarshalJSON(data []byte) error {
	var aux struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCalls  []ToolCall      `json:"tool_calls"`
		ToolCallID string          `json:"tool_call_id"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*m = Message{Role: aux.Role, ToolCalls: aux.ToolCalls, ToolCallID: aux.ToolCallID}
	if len(aux.Content) == 0 || string(aux.Content) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(aux.Content, &s); err == nil {
		m.Content = &s
		return nil
	}
	// Some OpenAI-compatible servers return content as an array of {type:"text", text:"…"} parts.
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(aux.Content, &parts); err != nil {
		return fmt.Errorf("message content is neither a string nor text parts")
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	s = b.String()
	m.Content = &s
	return nil
}

// ToolCall is the wire shape {"id","type":"function","function":{"name","arguments"}}.
// Arguments is kept exactly as received so it can be echoed back verbatim.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// UnmarshalJSON accepts arguments as the documented JSON string, or as a bare JSON
// object (which some gateways emit), keeping the object's raw text in that case.
func (f *FunctionCall) UnmarshalJSON(data []byte) error {
	var aux struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	f.Name = aux.Name
	f.Arguments = ""
	switch {
	case len(aux.Arguments) == 0 || string(aux.Arguments) == "null":
	case aux.Arguments[0] == '"':
		if err := json.Unmarshal(aux.Arguments, &f.Arguments); err != nil {
			return err
		}
	default:
		f.Arguments = string(aux.Arguments)
	}
	return nil
}

// Tool is a function tool: {"type":"function","function":{"name","description","parameters"}}.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type Response struct {
	ID      string   `json:"id"`
	Choices []Choice `json:"choices"`
}

// Choice tolerates finish_reason as string or null and stop_reason as number, string, or null.
type Choice struct {
	Index        int             `json:"index"`
	Message      Message         `json:"message"`
	FinishReason nullableString  `json:"finish_reason"`
	StopReason   json.RawMessage `json:"stop_reason,omitempty"`
}

type nullableString string

func (n *nullableString) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*n = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("finish_reason must be a string or null")
	}
	*n = nullableString(s)
	return nil
}

// ToolCallRequested reports whether the gateway signalled tool use.
func (c Choice) ToolCallRequested() bool {
	return c.FinishReason == "tool_calls" || len(c.Message.ToolCalls) > 0
}

type ModelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	// Alternative camelCase display name some gateways emit.
	DisplayNameAlt string `json:"displayName,omitempty"`
	// Type metadata used to filter non-chat models when the API provides it.
	Type      string   `json:"type,omitempty"`
	Object    string   `json:"object,omitempty"`
	ModelType string   `json:"model_type,omitempty"`
	Task      string   `json:"task,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	// Capabilities may also be emitted as a map of capability->bool; handled in UnmarshalJSON.
	rawCapabilities any `json:"-"`
}

// UnmarshalJSON tolerates capabilities as either []string or map[string]bool.
func (m *ModelInfo) UnmarshalJSON(data []byte) error {
	type alias ModelInfo
	var a struct {
		alias
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*m = ModelInfo{
		ID: a.alias.ID, Name: a.alias.Name, DisplayName: a.alias.DisplayName,
		DisplayNameAlt: a.alias.DisplayNameAlt, Type: a.alias.Type, Object: a.alias.Object,
		ModelType: a.alias.ModelType, Task: a.alias.Task, Tags: a.alias.Tags,
	}
	if len(a.Capabilities) == 0 || string(a.Capabilities) == "null" {
		return nil
	}
	var arr []string
	if err := json.Unmarshal(a.Capabilities, &arr); err == nil {
		m.Capabilities = arr
		return nil
	}
	var mp map[string]bool
	if err := json.Unmarshal(a.Capabilities, &mp); err == nil {
		for k, v := range mp {
			if v {
				m.Capabilities = append(m.Capabilities, k)
			}
		}
		return nil
	}
	// Unknown shape; ignore for forward compatibility.
	return nil
}

// DisplayNameOrID returns the best human name for the model.
func (m ModelInfo) DisplayNameOrID() string {
	if m.DisplayName != "" {
		return m.DisplayName
	}
	if m.DisplayNameAlt != "" {
		return m.DisplayNameAlt
	}
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

type Client struct {
	BaseURL   string
	MaxTokens int
	Timeout   time.Duration // per upstream request; 0 means 60s
	HTTP      *http.Client
}

type chatRequest struct {
	Model     string    `json:"model"`
	Messages  []Message `json:"messages"`
	Tools     []Tool    `json:"tools,omitempty"`
	MaxTokens int       `json:"max_tokens,omitempty"`
}

// ListModels returns all models the gateway reports for this token, fetching every
// page when the response indicates pagination. It never filters by ID prefix.
func (c *Client) ListModels(ctx context.Context, token string) ([]ModelInfo, error) {
	all, err := c.listModelsPaged(ctx, token, "/models")
	if err != nil {
		return nil, err
	}
	return all, nil
}

func (c *Client) listModelsPaged(ctx context.Context, token string, initialPath string) ([]ModelInfo, error) {
	var all []ModelInfo
	nextPath := initialPath
	seen := map[string]bool{}
	for nextPath != "" {
		if seen[nextPath] {
			break
		}
		seen[nextPath] = true
		body, hdr, err := c.doWithHeaders(ctx, token, http.MethodGet, nextPath, nil)
		if err != nil {
			return nil, err
		}
		chunk, next, perr := parseModelsPage(body, hdr)
		if perr != nil {
			return nil, perr
		}
		all = append(all, chunk...)
		if next == "" {
			break
		}
		nextPath = next
		// Guard against infinite loops with very large catalogs.
		if len(seen) > 20 {
			break
		}
	}
	return all, nil
}

func parseModelsPage(body []byte, hdr http.Header) ([]ModelInfo, string, error) {
	// Try envelope with data/models + pagination hints.
	var wrapped struct {
		Data   *[]ModelInfo `json:"data"`
		Models *[]ModelInfo `json:"models"`
		HasMore     *bool   `json:"has_more"`
		HasMoreAlt  *bool   `json:"hasMore"`
		Next        *string `json:"next"`
		NextPage    *string `json:"next_page"`
		NextURL     *string `json:"next_url"`
		NextCursor  *string `json:"next_cursor"`
		Cursor      *string `json:"cursor"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil {
		var chunk []ModelInfo
		if wrapped.Data != nil {
			chunk = *wrapped.Data
		} else if wrapped.Models != nil {
			chunk = *wrapped.Models
		} else {
			// Check if the body is a plain array; if so, handle below.
			goto tryArray
		}
		next := resolveNext(wrapped.HasMore, wrapped.HasMoreAlt, wrapped.Next, wrapped.NextPage, wrapped.NextURL, wrapped.NextCursor, wrapped.Cursor, hdr)
		return chunk, next, nil
	}
tryArray:
	var arr []ModelInfo
	if err := json.Unmarshal(body, &arr); err == nil {
		// Array response: pagination via Link header only.
		next := linkHeaderNext(hdr.Get("Link"))
		return arr, next, nil
	}
	return nil, "", &Error{Kind: KindMalformed, Status: http.StatusOK, Detail: "model list response was not in a recognised format"}
}

func resolveNext(hasMore, hasMoreAlt *bool, next, nextPage, nextURL, nextCursor, cursor *string, hdr http.Header) string {
	// Prefer explicit next URL fields when present.
	for _, v := range []*string{nextURL, next, nextPage, nextCursor, cursor} {
		if v != nil && strings.TrimSpace(*v) != "" {
			return normalizeNextPath(strings.TrimSpace(*v))
		}
	}
	// Some APIs use has_more + Link header.
	if hasMore != nil && *hasMore || hasMoreAlt != nil && *hasMoreAlt {
		if lh := linkHeaderNext(hdr.Get("Link")); lh != "" {
			return lh
		}
		// No next URL available; treat as end. Caller will stop.
	}
	if lh := linkHeaderNext(hdr.Get("Link")); lh != "" {
		return lh
	}
	return ""
}

func normalizeNextPath(v string) string {
	// Accept absolute URLs, absolute paths, or bare query strings.
	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		if u, err := stringsParse(v); err == nil && u.Path != "" {
			if u.RawQuery != "" {
				return u.Path + "?" + u.RawQuery
			}
			return u.Path
		}
		return v
	}
	if strings.HasPrefix(v, "/") {
		return v
	}
	// Bare cursor value: treat as ?after=cursor
	if !strings.Contains(v, "=") && !strings.Contains(v, "/") {
		return "/models?after=" + v
	}
	// Already a query string
	if strings.HasPrefix(v, "?") {
		return "/models" + v
	}
	return v
}

// stringsParse avoids importing net/url at top level again; we already handle base URL elsewhere.
func stringsParse(s string) (*struct{ Path, RawQuery string }, error) {
	idx := strings.Index(s, "://")
	if idx == -1 {
		return nil, fmt.Errorf("not absolute")
	}
	rest := s[idx+3:]
	slash := strings.Index(rest, "/")
	if slash == -1 {
		return &struct{ Path, RawQuery string }{Path: "/", RawQuery: ""}, nil
	}
	pathAndQuery := rest[slash:]
	q := ""
	if qi := strings.Index(pathAndQuery, "?"); qi != -1 {
		q = pathAndQuery[qi+1:]
		pathAndQuery = pathAndQuery[:qi]
	}
	return &struct{ Path, RawQuery string }{Path: pathAndQuery, RawQuery: q}, nil
}

func linkHeaderNext(header string) string {
	// Link: <https://…/models?after=xyz>; rel="next"
	if header == "" {
		return ""
	}
	parts := strings.Split(header, ",")
	for _, p := range parts {
		if !strings.Contains(strings.ToLower(p), `rel="next"`) {
			continue
		}
		start := strings.Index(p, "<")
		end := strings.Index(p, ">")
		if start == -1 || end == -1 || end <= start {
			continue
		}
		raw := strings.TrimSpace(p[start+1 : end])
		return normalizeNextPath(raw)
	}
	return ""
}

// Chat sends one chat-completions request using exactly the given model ID.
func (c *Client) Chat(ctx context.Context, token, model string, messages []Message, tools []Tool) (*Response, error) {
	if model == "" {
		return nil, &Error{Kind: KindBadRequest, Detail: "no model selected"}
	}
	raw, err := json.Marshal(chatRequest{Model: model, Messages: messages, Tools: tools, MaxTokens: c.MaxTokens})
	if err != nil {
		return nil, fmt.Errorf("encode chat request: %w", err)
	}
	body, err := c.do(ctx, token, http.MethodPost, "/chat/completions", raw)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && len(tools) > 0 && e.Kind == KindBadRequest && mentionsTools(e.Detail) {
			e.Kind = KindToolsUnsupported
		}
		return nil, err
	}
	var r Response
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, &Error{Kind: KindMalformed, Status: http.StatusOK, Detail: "chat response could not be decoded"}
	}
	return &r, nil
}

func (c *Client) do(ctx context.Context, token, method, path string, payload []byte) ([]byte, error) {
	body, _, err := c.doWithHeaders(ctx, token, method, path, payload)
	return body, err
}

// correlationIDKey is the context key for the NAI correlation ID linking incoming Q-Bench request through NAI exchange.
type correlationIDKey struct{}

func NewCorrelationID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "nai-" + hex.EncodeToString(b)
}

func ContextWithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationIDKey{}, id)
}

func CorrelationIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(correlationIDKey{}).(string); ok && v != "" {
		return v
	}
	return ""
}

func ensureCorrelationID(ctx context.Context) (context.Context, string) {
	if id := CorrelationIDFromContext(ctx); id != "" {
		return ctx, id
	}
	id := NewCorrelationID()
	return ContextWithCorrelationID(ctx, id), id
}

func (c *Client) doWithHeaders(ctx context.Context, token, method, path string, payload []byte) ([]byte, http.Header, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Correlation ID: use incoming if present, else generate one for this exchange
	ctx, corrID := ensureCorrelationID(ctx)
	if corrID == "" {
		corrID = NewCorrelationID()
		ctx = ContextWithCorrelationID(ctx, corrID)
	}

	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	fullURL := strings.TrimRight(c.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, fullURL, rd)
	if err != nil {
		log.Printf("[NAI corr=%s] OUTBOUND FAILED request construction: method=%s url=%s path=%s model=%s error=%q", corrID, method, fullURL, path, extractModel(payload), Redact(err.Error(), token))
		return nil, nil, &Error{Kind: KindUnavailable, Detail: "invalid gateway URL"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Do not forward browser Origin header to NAI; verified contract does not require it.
	// Inspect actual outbound request: log whether Origin is present (it should be absent)
	outboundOrigin := req.Header.Get("Origin")
	originState := "Origin: (not sent)"
	if outboundOrigin != "" {
		originState = "Origin: " + RedactHeaderValue("Origin", outboundOrigin, token)
	}
	// Also ensure we never send Origin even if caller tried to set it: delete if somehow set
	if req.Header.Get("Origin") != "" {
		log.Printf("[NAI corr=%s] WARNING outbound Origin header unexpectedly present: %q — deleting before send (contract does not require forwarding browser Origin)", corrID, Redact(outboundOrigin, token))
		req.Header.Del("Origin")
		originState = "Origin: (deleted, not forwarded)"
	}

	// Log complete outbound request live: method, exact URL/path, model, all headers, Origin state, full body (redacted)
	selectedModel := extractModel(payload)
	reqHeadersLogged := redactHeadersString(req.Header, token)
	reqBodyLogged := redactBodyString(payload, token)
	// Log outbound with correlation ID — do not truncate bodies
	log.Printf("[NAI corr=%s] OUTBOUND method=%s url=%s path=%s model=%s\n  headers: %s\n  %s\n  body: %s", corrID, method, fullURL, path, selectedModel, reqHeadersLogged, originState, reqBodyLogged)
	if payload != nil {
		// Also note TLS verification is enabled (DefaultTransport does it); we never disable
		log.Printf("[NAI corr=%s] TLS verification: enabled (default transport)", corrID)
	}

	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		// Classify failure: DNS, connection, TLS, timeout, cancellation, etc.
		errMsg := Redact(err.Error(), token)
		var errKind string
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			errKind = "cancelled"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			errKind = "timeout"
		case strings.Contains(strings.ToLower(errMsg), "no such host"), strings.Contains(strings.ToLower(errMsg), "name resolution"), strings.Contains(strings.ToLower(errMsg), "dns"):
			errKind = "dns"
		case strings.Contains(strings.ToLower(errMsg), "tls"), strings.Contains(strings.ToLower(errMsg), "certificate"), strings.Contains(strings.ToLower(errMsg), "x509"):
			errKind = "tls"
		case strings.Contains(strings.ToLower(errMsg), "connection refused"), strings.Contains(strings.ToLower(errMsg), "connection reset"), strings.Contains(strings.ToLower(errMsg), "network is unreachable"):
			errKind = "connection"
		default:
			errKind = "transport"
		}
		log.Printf("[NAI corr=%s] OUTBOUND FAILED %s: method=%s url=%s model=%s kind=%s error=%q\n  headers: %s\n  %s\n  request body: %s", corrID, errKind, method, fullURL, selectedModel, errKind, errMsg, reqHeadersLogged, originState, reqBodyLogged)
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			return nil, nil, &Error{Kind: KindCancelled}
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return nil, nil, &Error{Kind: KindTimeout}
		}
		return nil, nil, &Error{Kind: KindUnavailable, Detail: "could not reach the NAI gateway"}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		gwCorr := correlationID(resp.Header)
		respHeadersLogged := redactHeadersString(resp.Header, token)
		log.Printf("[NAI corr=%s] GATEWAY RESPONSE FAILED body read: status=%d gateway_corr=%s error=%q\n  response headers: %s\n  partial body: %s", corrID, resp.StatusCode, gwCorr, Redact(err.Error(), token), respHeadersLogged, redactBodyString(body, token))
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, nil, &Error{Kind: KindTimeout}
		}
		return nil, nil, &Error{Kind: KindUnavailable, Detail: "gateway response was interrupted"}
	}
	gwCorr := correlationID(resp.Header)
	respHeadersLogged := redactHeadersString(resp.Header, token)
	respBodyLogged := redactBodyString(body, token)
	upstreamShort := Redact(upstreamMessage(body), token)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// Log complete error response with all details
		log.Printf("[NAI corr=%s] GATEWAY RESPONSE ERROR status=%d gateway_corr=%s model=%s\n  response headers: %s\n  upstream message: %q\n  response body: %s", corrID, resp.StatusCode, gwCorr, selectedModel, respHeadersLogged, upstreamShort, respBodyLogged)
		return nil, nil, classify(resp.StatusCode, upstreamShort)
	}
	// Success: log complete response
	log.Printf("[NAI corr=%s] GATEWAY RESPONSE OK status=%d gateway_corr=%s model=%s\n  response headers: %s\n  response body: %s", corrID, resp.StatusCode, gwCorr, selectedModel, respHeadersLogged, respBodyLogged)
	return body, resp.Header, nil
}

type ErrorKind string

const (
	KindAuth             ErrorKind = "auth"              // 401: token missing, invalid, or expired
	KindForbidden        ErrorKind = "forbidden"         // 403: token lacks access
	KindModelNotFound    ErrorKind = "model_not_found"   // selected model is unknown to the gateway
	KindContextLimit     ErrorKind = "context_limit"     // conversation exceeds the model context window
	KindToolsUnsupported ErrorKind = "tools_unsupported" // model or gateway rejected the tool definitions
	KindBadRequest       ErrorKind = "bad_request"
	KindRateLimited      ErrorKind = "rate_limited"
	KindUnavailable      ErrorKind = "unavailable"
	KindTimeout          ErrorKind = "timeout"
	KindCancelled        ErrorKind = "cancelled"
	KindMalformed        ErrorKind = "malformed"
)

// Error is a sanitized gateway failure. Detail is a short upstream message with
// credentials redacted; raw response bodies are never included.
type Error struct {
	Kind   ErrorKind
	Status int
	Detail string
}

func (e *Error) Error() string {
	s := "NAI gateway: " + string(e.Kind)
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

func classify(status int, detail string) *Error {
	lower := strings.ToLower(detail)
	kind := KindBadRequest
	switch {
	case status == http.StatusUnauthorized:
		kind = KindAuth
	case status == http.StatusForbidden:
		kind = KindForbidden
	case status == http.StatusTooManyRequests:
		kind = KindRateLimited
	case status >= 500:
		kind = KindUnavailable
	case containsAny(lower, "context length", "context window", "maximum context", "too many tokens", "prompt is too long", "max_tokens"):
		kind = KindContextLimit
	case status == http.StatusNotFound || (strings.Contains(lower, "model") && containsAny(lower, "not found", "does not exist", "unknown model", "not available")):
		kind = KindModelNotFound
	case status == http.StatusRequestEntityTooLarge:
		kind = KindContextLimit
	}
	return &Error{Kind: kind, Status: status, Detail: detail}
}

func mentionsTools(detail string) bool {
	return containsAny(strings.ToLower(detail), "tool", "function call", "function_call")
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// upstreamMessage extracts a short human message from an error body. Non-JSON bodies
// (HTML error pages, proxies) yield "" so they are never echoed.
func upstreamMessage(body []byte) string {
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	msg := v.Message
	if msg == "" && len(v.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(v.Error, &nested) == nil && nested.Message != "" {
			msg = nested.Message
		} else {
			_ = json.Unmarshal(v.Error, &msg)
		}
	}
	if msg == "" && len(v.Detail) > 0 {
		_ = json.Unmarshal(v.Detail, &msg)
	}
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	msg = strings.TrimSpace(msg)
	if r := []rune(msg); len(r) > 240 {
		msg = string(r[:240]) + "…"
	}
	return msg
}

var bearerRE = regexp.MustCompile(`(?i)(bearer\s+)[^\s"',]+`)

// Redact removes the token and any bearer credential from s.
func Redact(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "[redacted]")
	}
	return bearerRE.ReplaceAllString(s, "${1}[redacted]")
}

// extractModel returns the model ID from a chat payload, if present.
func extractModel(payload []byte) string {
	if len(payload) == 0 {
		return "-"
	}
	var v struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(payload, &v); err == nil && v.Model != "" {
		return v.Model
	}
	return "-"
}

// correlationID returns the first gateway correlation/request ID header, if any.
func correlationID(h http.Header) string {
	for _, k := range []string{"x-request-id", "x-correlation-id", "x-nai-request-id", "x-requestid", "request-id", "x-amz-request-id", "x-ms-request-id", "x-nai-correlation-id", "x-trace-id", "traceparent"} {
		if v := strings.TrimSpace(h.Get(k)); v != "" {
			return v
		}
	}
	if v := h.Get("X-Request-Id"); v != "" {
		return v
	}
	return "-"
}

// isSecretHeader reports whether a header name bears secrets and must be redacted.
func isSecretHeader(name string) bool {
	lower := strings.ToLower(name)
	secretHeaders := []string{"authorization", "proxy-authorization", "cookie", "set-cookie", "x-nutoken", "x-api-key", "api-key", "x-auth-token", "authentication"}
	for _, h := range secretHeaders {
		if lower == h || strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

// RedactHeaderValue redacts a single header value if it is secret.
func RedactHeaderValue(name, value, token string) string {
	if isSecretHeader(name) {
		return "[redacted]"
	}
	return Redact(value, token)
}

// RedactHeadersString returns all headers as a sorted, redacted string for logging (exported for API layer).
func RedactHeadersString(h http.Header, token string) string { return redactHeadersString(h, token) }
func redactHeadersString(h http.Header, token string) string {
	if len(h) == 0 {
		return "(no headers)"
	}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		vals := h[k]
		for _, v := range vals {
			if i > 0 || b.Len() > 0 {
				b.WriteString("; ")
			}
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(RedactHeaderValue(k, v, token))
		}
	}
	if b.Len() == 0 {
		return "(no headers)"
	}
	return b.String()
}

// isSecretJSONKey reports whether a JSON field name bears secrets.
func isSecretJSONKey(key string) bool {
	lower := strings.ToLower(key)
	secretKeys := []string{"token", "nutoken", "authorization", "proxy_authorization", "proxy-authorization", "cookie", "set_cookie", "set-cookie", "api_key", "apikey", "api-key", "secret", "password", "passwd", "credential", "access_token", "refresh_token", "bearer", "auth", "session", "x-nutoken"}
	for _, sk := range secretKeys {
		if lower == sk || strings.Contains(lower, sk) {
			return true
		}
	}
	return false
}

// redactAny recursively redacts secret-bearing fields in decoded JSON.
func redactAny(v any, token string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSecretJSONKey(k) {
				out[k] = "[redacted]"
			} else {
				out[k] = redactAny(val, token)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redactAny(e, token)
		}
		return out
	case string:
		// Also redact bearer strings inside string values
		return Redact(x, token)
	default:
		return v
	}
}

// redactJSONBytes redacts secret fields in a JSON body and returns the redacted JSON string.
func redactJSONBytes(body []byte, token string) (string, bool) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "", false
	}
	redacted := redactAny(v, token)
	out, err := json.Marshal(redacted)
	if err != nil {
		return "", false
	}
	// Also apply bearer redaction to the marshalled output in case of embedded tokens
	return Redact(string(out), token), true
}

// RedactBodyString is exported for API layer to log incoming bodies without truncation.
func RedactBodyString(body []byte, token string) string { return redactBodyString(body, token) }
func redactBodyString(body []byte, token string) string {
	if len(body) == 0 {
		return "(empty)"
	}
	// Try JSON redaction first
	if s, ok := redactJSONBytes(body, token); ok {
		// Preserve full body, do not truncate — log complete exchange
		return s
	}
	// Non-JSON: redact bearer strings and raw token, sanitize controls minimally
	s := Redact(string(body), token)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" {
		return "(empty)"
	}
	return s
}

// boundedBody is kept for backward compat but now delegates to full redaction without truncation.
func boundedBody(body []byte, token string) string {
	return redactBodyString(body, token)
}
