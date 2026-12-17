package api

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"unicode/utf8"

	"qbench/internal/chat"
	"qbench/internal/contract"
	"qbench/internal/llm"
	"qbench/internal/runs"
)

// The NuToken arrives only in this header and is passed straight to the chat manager,
// which uses it solely as the upstream bearer credential. It is never logged or echoed.
const tokenHeader = "X-NuToken"

const maxChatMessage = 4000

func writeCoded(w http.ResponseWriter, status int, code, msg string, fields []contract.FieldError) {
	body := map[string]any{"message": msg, "code": code}
	if len(fields) > 0 {
		body["fieldErrors"] = fields
	}
	writeJSON(w, status, body)
}

func (s *Server) chatEnabled(w http.ResponseWriter) bool {
	// Live chat is always enabled; no env flag required. Keep nil check as safety for tests, but do not return disabled.
	if s.Chat == nil {
		writeCoded(w, http.StatusInternalServerError, "internal", "Chat manager not initialized.", nil)
		return false
	}
	return true
}

func chatToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	t := strings.TrimSpace(r.Header.Get(tokenHeader))
	if t == "" {
		writeCoded(w, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.", nil)
		return "", false
	}
	return t, true
}

var chatErrorStatus = map[string]int{
	chat.CodeSessionNotFound: http.StatusNotFound,
	chat.CodeSessionOwner:    http.StatusForbidden,
	chat.CodeSessionBusy:     http.StatusConflict,
	chat.CodeModelRequired:   http.StatusBadRequest,
	chat.CodeModelUnavail:    http.StatusBadRequest,
	chat.CodeToolLoop:        http.StatusBadGateway,
	chat.CodeEmptyReply:      http.StatusBadGateway,
	chat.CodeMalformedReply:  http.StatusBadGateway,
	chat.CodeNoProposal:      http.StatusConflict,
	chat.CodeProposalStale:   http.StatusConflict,
	chat.CodeInvalidConfig:   http.StatusUnprocessableEntity,
}

// writeChatError maps chat and gateway failures to user-facing messages. Gateway details
// are already sanitized by the llm package; they are redacted again here as a backstop.
func writeChatError(w http.ResponseWriter, err error, token string) {
	if ce, ok := chat.IsUserError(err); ok {
		status, known := chatErrorStatus[ce.Code]
		if !known {
			status = http.StatusBadRequest
		}
		writeCoded(w, status, ce.Code, ce.Message, ce.Fields)
		return
	}
	var le *llm.Error
	if !errors.As(err, &le) {
		writeCoded(w, http.StatusInternalServerError, "internal", "The assistant hit an internal error. Try again.", nil)
		return
	}
	detail := llm.Redact(le.Detail, token)
	withDetail := func(msg string) string {
		if detail == "" {
			return msg
		}
		return msg + " (NAI: " + detail + ")"
	}
	switch le.Kind {
	case llm.KindAuth:
		writeCoded(w, http.StatusUnauthorized, "nai_auth", "NAI rejected your NuToken; it may be expired or invalid. Enter a new token.", nil)
	case llm.KindForbidden:
		writeCoded(w, http.StatusForbidden, "nai_forbidden", "Your NuToken does not have access to this model or endpoint.", nil)
	case llm.KindModelNotFound:
		writeCoded(w, http.StatusBadRequest, chat.CodeModelUnavail, withDetail("NAI does not recognise the selected model. Refresh the model list and choose another."), nil)
	case llm.KindContextLimit:
		writeCoded(w, http.StatusBadRequest, "context_limit", "This conversation is too long for the selected model's context window. Start a new conversation.", nil)
	case llm.KindToolsUnsupported:
		writeCoded(w, http.StatusBadRequest, "tools_unsupported", withDetail("The selected model or gateway rejected tool calling. Choose another model."), nil)
	case llm.KindBadRequest:
		writeCoded(w, http.StatusBadGateway, "nai_bad_request", withDetail("NAI rejected the request."), nil)
	case llm.KindRateLimited:
		writeCoded(w, http.StatusTooManyRequests, "nai_rate_limited", "NAI is rate limiting requests. Wait a moment and retry.", nil)
	case llm.KindTimeout:
		writeCoded(w, http.StatusGatewayTimeout, "nai_timeout", "NAI did not respond in time. Retry, or choose a faster model.", nil)
	case llm.KindCancelled:
		writeCoded(w, 499, "cancelled", "The request was cancelled.", nil)
	case llm.KindMalformed:
		writeCoded(w, http.StatusBadGateway, "nai_malformed", "NAI returned a response Q-Bench could not read. Retry or choose another model.", nil)
	default:
		writeCoded(w, http.StatusBadGateway, "nai_unavailable", "The NAI gateway is unavailable. Retry shortly.", nil)
	}
}

type chatStatusResponse struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // live | disabled
	Message string `json:"message,omitempty"`
}

func (s *Server) chatStatus(w http.ResponseWriter, _ *http.Request) {
	// Always enabled; QBENCH_LLM_ENABLED flag is deprecated.
	if s.Chat == nil {
		writeJSON(w, http.StatusOK, chatStatusResponse{Enabled: true, Mode: "live", Message: "Chat manager not initialized; treating as live."})
		return
	}
	writeJSON(w, http.StatusOK, chatStatusResponse{Enabled: true, Mode: "live"})
}

func (s *Server) chatModels(w http.ResponseWriter, r *http.Request) {
	if !s.chatEnabled(w) {
		return
	}
	// NAI diagnostics: log inbound Origin (never forwarded)
	if o := r.Header.Get("Origin"); o != "" {
		log.Printf("[NAI] inbound GET /api/v1/chat/models Origin present: %q — not forwarded to NAI", llm.Redact(o, ""))
	} else {
		log.Printf("[NAI] inbound GET /api/v1/chat/models Origin absent — not forwarded to NAI")
	}
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	list, err := s.Chat.Models(r.Context(), token, refresh)
	if err != nil {
		writeChatError(w, err, token)
		return
	}
	models := list.Models
	if models == nil {
		models = []contract.ChatModel{}
	}
	// Safe diagnostics: no token, only counts and latency captured at caller if needed.
	resp := contract.ChatModelsResponse{Models: models, DefaultModel: list.DefaultModel, Unverified: list.Unverified, Diagnostics: list.Diagnostics}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) chatCheckModel(w http.ResponseWriter, r *http.Request) {
	if !s.chatEnabled(w) {
		return
	}
	if o := r.Header.Get("Origin"); o != "" {
		log.Printf("[NAI] inbound POST /api/v1/chat/check-model Origin present: %q — not forwarded to NAI", llm.Redact(o, ""))
	} else {
		log.Printf("[NAI] inbound POST /api/v1/chat/check-model Origin absent — not forwarded to NAI")
	}
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := decode(r, &req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if err := s.Chat.ValidateModel(r.Context(), token, req.Model); err != nil {
		writeChatError(w, err, token)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"model": req.Model})
}

type chatRequest struct {
	Message   string `json:"message"`
	SessionID string `json:"sessionId"`
	Model     string `json:"model"`
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	if !s.chatEnabled(w) {
		return
	}
	if o := r.Header.Get("Origin"); o != "" {
		log.Printf("[NAI] inbound POST /api/v1/chat Origin present: %q model=%q — not forwarded to NAI", llm.Redact(o, ""), llm.Redact(r.Header.Get("X-Model"), ""))
	} else {
		log.Printf("[NAI] inbound POST /api/v1/chat Origin absent — not forwarded to NAI")
	}
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		return
	}
	var req chatRequest
	if err := decode(r, &req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	switch {
	case req.Message == "":
		writeCoded(w, http.StatusBadRequest, "bad_request", "Type a message first.", nil)
		return
	case utf8.RuneCountInString(req.Message) > maxChatMessage:
		writeCoded(w, http.StatusBadRequest, "bad_request", "That message is too long; keep it under 4000 characters.", nil)
		return
	case strings.Contains(req.Message, token):
		writeCoded(w, http.StatusBadRequest, "token_in_message", "Your message contains your NuToken. It was not sent. Remove it and enter the token only in the token field.", nil)
		return
	}
	log.Printf("[NAI] chat turn model=%q session=%s — outbound POST /chat/completions will follow (Origin not forwarded)", llm.Redact(req.Model, token), req.SessionID)
	res, err := s.Chat.Send(r.Context(), req.SessionID, token, req.Model, req.Message)
	if err != nil {
		writeChatError(w, err, token)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type chatConfirmRequest struct {
	Action     string `json:"action"` // confirm | cancel
	ProposalID string `json:"proposalId"`
}

func (s *Server) chatConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.chatEnabled(w) {
		return
	}
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		return
	}
	var req chatConfirmRequest
	if err := decode(r, &req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	id := r.PathValue("id")
	switch req.Action {
	case "cancel":
		if err := s.Chat.Discard(id, token); err != nil {
			writeChatError(w, err, token)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
	case "confirm":
		res, err := s.Chat.Confirm(id, token, req.ProposalID, func(p contract.RunPayload) (contract.RunView, string, error) {
			v, err := s.Runs.Create(p)
			var dup *runs.DuplicateError
			if errors.As(err, &dup) {
				return contract.RunView{}, dup.RunID, nil
			}
			return v, "", err
		})
		var verr *runs.ValidationError
		switch {
		case errors.As(err, &verr):
			writeCoded(w, http.StatusUnprocessableEntity, chat.CodeInvalidConfig, "The configuration is invalid.", verr.Fields)
		case err != nil:
			writeChatError(w, err, token)
		case res.Created:
			writeJSON(w, http.StatusCreated, map[string]any{"runId": res.RunID, "status": res.Status, "created": true})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"runId": res.RunID, "created": false})
		}
	default:
		writeCoded(w, http.StatusBadRequest, "bad_request", `action must be "confirm" or "cancel".`, nil)
	}
}
