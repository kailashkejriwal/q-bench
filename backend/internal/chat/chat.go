// Package chat runs the Q-Bench configuration assistant. The LLM plans and phrases; Go owns
// every fact (schema, catalog, local dataset state), validates every proposal, and only the
// explicit confirm endpoint can turn a proposal into a run.
package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"qbench/internal/contract"
	"qbench/internal/llm"
	"qbench/internal/validate"
)

type CatalogReader interface {
	Get(id string) (contract.CatalogDataset, bool)
	List() ([]contract.CatalogDataset, string)
}

type DatasetStore interface {
	Status(d contract.CatalogDataset) contract.LocalStatus
}

// Gateway is the subset of the NAI client the manager needs; tests substitute a fake.
type Gateway interface {
	ListModels(ctx context.Context, token string) ([]llm.ModelInfo, error)
	Chat(ctx context.Context, token, model string, messages []llm.Message, tools []llm.Tool) (*llm.Response, error)
}

type Options struct {
	// DefaultModel is preselected only when the user's model list contains it.
	DefaultModel string
	// CompatibleModels is the reviewed list of model IDs verified for chat with tool calling.
	// It is used only to annotate tool support, not to hide models.
	CompatibleModels []string
	MaxToolRounds    int           // default 6
	ModelCacheTTL    time.Duration // default 2m
	SessionTTL       time.Duration // idle sessions are dropped after this; default 2h
	MaxSessions      int           // default 500
}

type Manager struct {
	schema  contract.Schema
	catalog CatalogReader
	store   DatasetStore
	gw      Gateway
	opts    Options
	now     func() time.Time

	mu       sync.Mutex
	sessions map[string]*Session
	models   map[string]modelCacheEntry // keyed by token fingerprint
}

type modelCacheEntry struct {
	list    ModelList
	fetched time.Time
}

func NewManager(schema contract.Schema, cat CatalogReader, store DatasetStore, gw Gateway, opts Options) *Manager {
	if opts.MaxToolRounds <= 0 {
		opts.MaxToolRounds = 6
	}
	if opts.ModelCacheTTL <= 0 {
		opts.ModelCacheTTL = 2 * time.Minute
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 2 * time.Hour
	}
	if opts.MaxSessions <= 0 {
		opts.MaxSessions = 500
	}
	return &Manager{schema: schema, catalog: cat, store: store, gw: gw, opts: opts, now: time.Now,
		sessions: map[string]*Session{}, models: map[string]modelCacheEntry{}}
}

func (m *Manager) DefaultModel() string { return m.opts.DefaultModel }

// ---- Errors ----

// Error is a user-safe failure with a stable code the UI can branch on.
type Error struct {
	Code    string
	Message string
	Fields  []contract.FieldError
}

func (e *Error) Error() string { return e.Message }

const (
	CodeSessionNotFound = "session_not_found"
	CodeSessionOwner    = "session_forbidden"
	CodeSessionBusy     = "session_busy"
	CodeModelRequired   = "model_required"
	CodeModelUnavail    = "model_unavailable"
	CodeToolLoop        = "tool_loop"
	CodeEmptyReply      = "empty_reply"
	CodeMalformedReply  = "malformed_reply"
	CodeNoProposal      = "no_proposal"
	CodeProposalStale   = "proposal_stale"
	CodeInvalidConfig   = "invalid_config"
)

// ---- Models ----

type ModelList struct {
	Models       []contract.ChatModel
	DefaultModel string // empty unless the default is in Models
	Unverified   int    // models not on the reviewed list (for backward compat)
	Diagnostics  *contract.ChatModelsDiagnostics
}

// isChatModel reports whether the gateway metadata indicates a chat model.
// When the API provides no explicit type, the model is treated as chat.
// Only explicit non-chat types (embedding, image, audio, etc.) are filtered.
func isChatModel(info llm.ModelInfo) bool {
	normalize := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	typeLower := normalize(info.Type)
	objLower := normalize(info.Object)
	mtLower := normalize(info.ModelType)
	taskLower := normalize(info.Task)

	nonChatExact := map[string]bool{
		"embedding": true, "embeddings": true, "image": true, "images": true,
		"audio": true, "speech": true, "tts": true, "stt": true,
		"moderation": true, "rerank": true, "reranker": true, "vector": true,
		"guard": true, "guardrail": true,
	}
	for _, v := range []string{typeLower, objLower, mtLower, taskLower} {
		if v == "" {
			continue
		}
		if nonChatExact[v] {
			return false
		}
		// Some gateways use "text-embedding-ada-002" style Type; check substring safely for known non-chat tokens.
		for k := range nonChatExact {
			if strings.Contains(v, k) && !strings.Contains(v, "chat") {
				// Avoid false positives like "chat" containing "hat", hence check full token.
				return false
			}
		}
	}

	// Check capabilities/tags for explicit non-chat-only signals.
	hasChatCap := false
	hasNonChatOnly := false
	for _, c := range info.Capabilities {
		cl := normalize(c)
		if cl == "chat" || cl == "chat.completions" || cl == "chat.completion" || cl == "completion" || cl == "completions" || cl == "conversational" || cl == "text-generation" || cl == "function_calling" || cl == "tool_calls" || cl == "tools" {
			hasChatCap = true
		}
		if cl == "embedding" || cl == "embeddings" || cl == "image" || cl == "audio" {
			hasNonChatOnly = true
		}
		// Some APIs use prefixed capabilities like "capability:chat"
		if strings.Contains(cl, "chat") || strings.Contains(cl, "completion") {
			hasChatCap = true
		}
	}
	for _, t := range info.Tags {
		tl := normalize(t)
		if strings.Contains(tl, "chat") || strings.Contains(tl, "completion") {
			hasChatCap = true
		}
		if tl == "embedding" || tl == "embeddings" {
			hasNonChatOnly = true
		}
	}
	if len(info.Capabilities) > 0 || len(info.Tags) > 0 {
		if hasChatCap {
			return true
		}
		if hasNonChatOnly {
			return false
		}
	}
	return true
}

// Models returns every chat model available to this token, preserving exact IDs.
// Results are cached per token fingerprint; refresh bypasses the cache.
func (m *Manager) Models(ctx context.Context, token string, refresh bool) (ModelList, error) {
	key := fingerprint(token)
	m.mu.Lock()
	e, ok := m.models[key]
	m.mu.Unlock()
	if ok && !refresh && m.now().Sub(e.fetched) < m.opts.ModelCacheTTL {
		return e.list, nil
	}
	raw, err := m.gw.ListModels(ctx, token)
	if err != nil {
		return ModelList{}, err
	}
	var list ModelList
	diag := &contract.ChatModelsDiagnostics{RawCount: len(raw), Source: "live"}
	seen := map[string]bool{}
	for _, r := range raw {
		if r.ID == "" {
			continue
		}
		if seen[r.ID] {
			diag.FilteredDuplicate++
			continue
		}
		seen[r.ID] = true
		if !isChatModel(r) {
			diag.FilteredNonChat++
			if diag.FilterReason == "" {
				diag.FilterReason = "filtered non-chat model type via explicit API metadata"
			}
			continue
		}
		name := r.DisplayName
		if name == "" {
			name = r.Name
		}
		if name == "" {
			name = r.DisplayNameAlt
		}
		toolSupport := "unverified"
		if slices.Contains(m.opts.CompatibleModels, r.ID) {
			toolSupport = "verified"
		}
		list.Models = append(list.Models, contract.ChatModel{ID: r.ID, DisplayName: name, ToolSupport: toolSupport})
		if r.ID == m.opts.DefaultModel {
			list.DefaultModel = r.ID
		}
	}
	// Offered count and unverified counts
	diag.OfferedCount = len(list.Models)
	for _, cm := range list.Models {
		if cm.ToolSupport == "unverified" {
			diag.UnverifiedToolCount++
		}
	}
	list.Unverified = diag.UnverifiedToolCount
	list.Diagnostics = diag
	m.mu.Lock()
	now := m.now()
	for k, v := range m.models {
		if now.Sub(v.fetched) > m.opts.ModelCacheTTL {
			delete(m.models, k)
		}
	}
	m.models[key] = modelCacheEntry{list: list, fetched: now}
	m.mu.Unlock()
	return list, nil
}

// ValidateModel checks id against the token's model list, refreshing once before rejecting
// so a model added since the last fetch is accepted and a removed one is caught.
func (m *Manager) ValidateModel(ctx context.Context, token, id string) error {
	if id == "" {
		return &Error{Code: CodeModelRequired, Message: "Select a model before sending a message."}
	}
	for _, refresh := range []bool{false, true} {
		list, err := m.Models(ctx, token, refresh)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(list.Models, func(c contract.ChatModel) bool { return c.ID == id }) {
			return nil
		}
	}
	return &Error{Code: CodeModelUnavail, Message: fmt.Sprintf("Model %q is not available for your NuToken. Refresh the model list and choose another model.", id)}
}

// ---- Sessions ----

// Criteria is what the user has told the assistant so far. It is replayed to the model
// every turn so answered questions are not asked again.
type Criteria struct {
	Goal              string `json:"goal,omitempty"`
	QueryType         string `json:"queryType,omitempty"`
	FilterMode        string `json:"filterMode,omitempty"`
	TargetVectorCount int64  `json:"targetVectorCount,omitempty"`
	Quantization      string `json:"quantization,omitempty"`
	Preference        string `json:"preference,omitempty"`
	DatasetID         string `json:"datasetId,omitempty"`
}

type proposal struct {
	id      string
	payload contract.RunPayload
}

type runRef struct {
	RunID      string
	ProposalID string
}

type Session struct {
	mu       sync.Mutex
	id       string
	owner    string
	lastUsed time.Time
	history  []llm.Message
	criteria Criteria
	proposal *proposal
	run      *runRef
}

func fingerprint(token string) string {
	sum := sha256.Sum256([]byte("qbench-chat-owner:" + token))
	return hex.EncodeToString(sum[:])
}

func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "chat_" + hex.EncodeToString(b)
}

// session returns the caller's session, creating one when id is empty.
func (m *Manager) session(id, token string) (*Session, error) {
	owner := fingerprint(token)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if id == "" {
		for k, s := range m.sessions {
			if now.Sub(s.lastUsed) > m.opts.SessionTTL {
				delete(m.sessions, k)
			}
		}
		if len(m.sessions) >= m.opts.MaxSessions {
			var oldest *Session
			for _, s := range m.sessions {
				if oldest == nil || s.lastUsed.Before(oldest.lastUsed) {
					oldest = s
				}
			}
			delete(m.sessions, oldest.id)
		}
		s := &Session{id: newSessionID(), owner: owner, lastUsed: now}
		m.sessions[s.id] = s
		return s, nil
	}
	s, ok := m.sessions[id]
	if !ok || now.Sub(s.lastUsed) > m.opts.SessionTTL {
		delete(m.sessions, id)
		return nil, &Error{Code: CodeSessionNotFound, Message: "This conversation is no longer available on the server (it expired or the backend restarted). Start a new conversation."}
	}
	if s.owner != owner {
		return nil, &Error{Code: CodeSessionOwner, Message: "This conversation was started with a different NuToken. Start a new conversation."}
	}
	s.lastUsed = now
	return s, nil
}

// ---- Turns ----

type Activity struct {
	Tool   string `json:"tool"`
	Label  string `json:"label"`
	Status string `json:"status"` // ok | error
}

type ProposalView struct {
	ID       string                  `json:"id"`
	Payload  contract.RunPayload     `json:"payload"`
	Resolved contract.ResolvedConfig `json:"resolved"`
	Dataset  contract.Dataset        `json:"dataset"`
	// Ready is true when the configuration passes full validation including local dataset state.
	Ready    bool                  `json:"ready"`
	Blockers []contract.FieldError `json:"blockers,omitempty"`
}

type TurnResult struct {
	SessionID  string        `json:"sessionId"`
	Content    string        `json:"content"`
	Activities []Activity    `json:"activities"`
	Proposal   *ProposalView `json:"proposal,omitempty"`
	RunID      string        `json:"runId,omitempty"`
}

// Send runs one user turn: it calls the model, executes any allowlisted tool calls, feeds
// results back, and repeats until the model answers in text or the round limit is hit.
// A failed turn leaves the session exactly as it was so the user can retry.
func (m *Manager) Send(ctx context.Context, sessionID, token, model, text string) (*TurnResult, error) {
	if err := m.ValidateModel(ctx, token, model); err != nil {
		return nil, err
	}
	s, err := m.session(sessionID, token)
	if err != nil {
		return nil, err
	}
	if !s.mu.TryLock() {
		return nil, &Error{Code: CodeSessionBusy, Message: "The previous message is still being processed. Wait for it to finish or cancel it."}
	}
	defer s.mu.Unlock()

	snapHistory, snapCriteria, snapProposal := len(s.history), s.criteria, s.proposal
	rollback := func() {
		s.history = s.history[:snapHistory:snapHistory]
		s.criteria, s.proposal = snapCriteria, snapProposal
	}
	if s.criteria.Goal == "" {
		s.criteria.Goal = truncate(strings.TrimSpace(text), 500)
	}
	s.history = append(s.history, llm.Message{Role: "user", Content: llm.Text(text)})

	tools := m.tools()
	var activities []Activity
	repeats := map[string]int{}
	for round := 0; round < m.opts.MaxToolRounds; round++ {
		msgs := append([]llm.Message{{Role: "system", Content: llm.Text(m.systemPrompt(s))}}, s.history...)
		resp, err := m.gw.Chat(ctx, token, model, msgs, tools)
		if err != nil {
			rollback()
			return nil, err
		}
		if len(resp.Choices) == 0 {
			rollback()
			return nil, &Error{Code: CodeMalformedReply, Message: "The model returned no answer. Try again."}
		}
		choice := resp.Choices[0]
		msg := choice.Message
		if choice.ToolCallRequested() {
			if len(msg.ToolCalls) == 0 {
				rollback()
				return nil, &Error{Code: CodeMalformedReply, Message: "The model asked to use a tool but did not say which one. Try again or choose another model."}
			}
			assistant := llm.Message{Role: "assistant", Content: msg.Content, ToolCalls: slices.Clone(msg.ToolCalls)}
			for i := range assistant.ToolCalls {
				tc := &assistant.ToolCalls[i]
				if tc.ID == "" {
					tc.ID = fmt.Sprintf("call_qb_%d_%d", round, i)
				}
				if tc.Type == "" {
					tc.Type = "function"
				}
			}
			s.history = append(s.history, assistant)
			for _, tc := range assistant.ToolCalls {
				key := tc.Function.Name + "\x00" + tc.Function.Arguments
				if repeats[key]++; repeats[key] > 2 {
					rollback()
					return nil, &Error{Code: CodeToolLoop, Message: "The assistant kept repeating the same lookup without answering. Rephrase your request or choose another model."}
				}
				result, act := m.dispatch(s, tc)
				activities = append(activities, act)
				content, _ := json.Marshal(result)
				s.history = append(s.history, llm.Message{Role: "tool", ToolCallID: tc.ID, Content: llm.Text(string(content))})
			}
			continue
		}
		reply := strings.TrimSpace(msg.Text())
		if reply == "" {
			rollback()
			return nil, &Error{Code: CodeEmptyReply, Message: "The model returned an empty reply. Try again or choose another model."}
		}
		if looksLikeToolJSON(reply) {
			rollback()
			return nil, &Error{Code: CodeMalformedReply, Message: "The model replied with a raw tool request instead of an answer. It may not support tool calling; choose another model."}
		}
		reply = FormatAssistantProse(reply)
		if reply == "" {
			rollback()
			return nil, &Error{Code: CodeEmptyReply, Message: "The model returned an empty reply. Try again or choose another model."}
		}
		s.history = append(s.history, llm.Message{Role: "assistant", Content: llm.Text(reply)})
		out := &TurnResult{SessionID: s.id, Content: reply, Activities: activities, Proposal: m.proposalView(s)}
		if out.Activities == nil {
			out.Activities = []Activity{}
		}
		if s.run != nil && s.proposal != nil && s.run.ProposalID == s.proposal.id {
			out.RunID = s.run.RunID
		}
		return out, nil
	}
	rollback()
	return nil, &Error{Code: CodeToolLoop, Message: fmt.Sprintf("The assistant used %d rounds of tool calls without answering. Rephrase your request or choose another model.", m.opts.MaxToolRounds)}
}

// looksLikeToolJSON catches models that print a tool invocation as text instead of using tool_calls.
func looksLikeToolJSON(s string) bool {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "```json"), "```"))
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return false
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return false
	}
	obj, _ := v.(map[string]any)
	if arr, ok := v.([]any); ok && len(arr) > 0 {
		obj, _ = arr[0].(map[string]any)
	}
	if obj == nil {
		return false
	}
	_, hasCalls := obj["tool_calls"]
	_, hasName := obj["name"]
	_, hasArgs := obj["arguments"]
	_, hasParams := obj["parameters"]
	return hasCalls || (hasName && (hasArgs || hasParams))
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// proposalView re-evaluates the stored proposal against current local dataset state.
func (m *Manager) proposalView(s *Session) *ProposalView {
	if s.proposal == nil {
		return nil
	}
	d, ok := m.catalog.Get(s.proposal.payload.DatasetID)
	if !ok {
		return nil
	}
	local := m.store.Status(d)
	resolved, errs := validate.Run(m.schema, s.proposal.payload, &d, local)
	return &ProposalView{ID: s.proposal.id, Payload: s.proposal.payload, Resolved: resolved, Dataset: d.View(local),
		Ready: len(errs) == 0, Blockers: errs}
}

// Proposal returns the session's current proposal for the caller.
func (m *Manager) Proposal(sessionID, token string) (*ProposalView, error) {
	s, err := m.session(sessionID, token)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.proposalView(s), nil
}

// ---- Confirmation ----

type ConfirmResult struct {
	RunID   string
	Status  contract.RunStatus
	Created bool // false when an earlier confirmation or an identical active run is reused
}

// CreateRun abstracts runs.Manager.Create so this package does not import it. existingID
// is non-empty when an identical run is already active.
type CreateRun func(contract.RunPayload) (view contract.RunView, existingID string, err error)

// Confirm turns the proposal the user reviewed into exactly one run. proposalID must match
// the current proposal, so a change made after the user looked at it cannot be confirmed.
func (m *Manager) Confirm(sessionID, token, proposalID string, create CreateRun) (ConfirmResult, error) {
	s, err := m.session(sessionID, token)
	if err != nil {
		return ConfirmResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run != nil && s.run.ProposalID == proposalID {
		return ConfirmResult{RunID: s.run.RunID}, nil
	}
	if s.proposal == nil {
		return ConfirmResult{}, &Error{Code: CodeNoProposal, Message: "There is no proposed configuration to confirm."}
	}
	if s.proposal.id != proposalID {
		return ConfirmResult{}, &Error{Code: CodeProposalStale, Message: "The configuration changed since you reviewed it. Review the latest proposal and confirm again."}
	}
	view := m.proposalView(s)
	if view == nil {
		return ConfirmResult{}, &Error{Code: CodeInvalidConfig, Message: "The proposed dataset is no longer in the catalog."}
	}
	if !view.Ready {
		return ConfirmResult{}, &Error{Code: CodeInvalidConfig, Message: "The configuration cannot run yet.", Fields: view.Blockers}
	}
	rv, existing, err := create(s.proposal.payload)
	switch {
	case err != nil:
		return ConfirmResult{}, err
	case existing != "":
		s.run = &runRef{RunID: existing, ProposalID: proposalID}
		return ConfirmResult{RunID: existing}, nil
	}
	s.run = &runRef{RunID: rv.RunID, ProposalID: proposalID}
	return ConfirmResult{RunID: rv.RunID, Status: rv.Status, Created: true}, nil
}

// Discard drops the current proposal (the user chose to edit or cancel it).
func (m *Manager) Discard(sessionID, token string) error {
	s, err := m.session(sessionID, token)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proposal = nil
	return nil
}

func proposalID(p contract.RunPayload) string {
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	return "prop_" + hex.EncodeToString(sum[:8])
}

// IsUserError reports whether err is a chat.Error.
func IsUserError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}
