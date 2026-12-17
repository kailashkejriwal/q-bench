package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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
// inbound POST /api/v1/chat Origin — not forwarded to NAI (diagnostics retained for foreground logging tests)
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
	writeChatErrorWithCorr(w, err, token, "")
}

func writeChatErrorWithCorr(w http.ResponseWriter, err error, token, corrID string) {
	logWithCorr := func(status int, code, msg string) {
		if corrID != "" {
			logUIResponse(corrID, status, code, msg)
		}
	}
	if ce, ok := chat.IsUserError(err); ok {
		status, known := chatErrorStatus[ce.Code]
		if !known {
			status = http.StatusBadRequest
		}
		writeCoded(w, status, ce.Code, ce.Message, ce.Fields)
		logWithCorr(status, ce.Code, ce.Message)
		return
	}
	var le *llm.Error
	if !errors.As(err, &le) {
		writeCoded(w, http.StatusInternalServerError, "internal", "The assistant hit an internal error. Try again.", nil)
		logWithCorr(http.StatusInternalServerError, "internal", "The assistant hit an internal error. Try again.")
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
		logWithCorr(http.StatusUnauthorized, "nai_auth", "NAI rejected your NuToken; it may be expired or invalid. Enter a new token.")
	case llm.KindForbidden:
		writeCoded(w, http.StatusForbidden, "nai_forbidden", "Your NuToken does not have access to this model or endpoint.", nil)
		logWithCorr(http.StatusForbidden, "nai_forbidden", "Your NuToken does not have access to this model or endpoint.")
	case llm.KindModelNotFound:
		writeCoded(w, http.StatusBadRequest, chat.CodeModelUnavail, withDetail("NAI does not recognise the selected model. Refresh the model list and choose another."), nil)
		logWithCorr(http.StatusBadRequest, chat.CodeModelUnavail, withDetail("NAI does not recognise the selected model. Refresh the model list and choose another."))
	case llm.KindContextLimit:
		writeCoded(w, http.StatusBadRequest, "context_limit", "This conversation is too long for the selected model's context window. Start a new conversation.", nil)
		logWithCorr(http.StatusBadRequest, "context_limit", "This conversation is too long for the selected model's context window. Start a new conversation.")
	case llm.KindToolsUnsupported:
		writeCoded(w, http.StatusBadRequest, "tools_unsupported", withDetail("The selected model or gateway rejected tool calling. Choose another model."), nil)
		logWithCorr(http.StatusBadRequest, "tools_unsupported", withDetail("The selected model or gateway rejected tool calling. Choose another model."))
	case llm.KindBadRequest:
		writeCoded(w, http.StatusBadGateway, "nai_bad_request", withDetail("NAI rejected the request."), nil)
		logWithCorr(http.StatusBadGateway, "nai_bad_request", withDetail("NAI rejected the request."))
	case llm.KindRateLimited:
		writeCoded(w, http.StatusTooManyRequests, "nai_rate_limited", "NAI is rate limiting requests. Wait a moment and retry.", nil)
		logWithCorr(http.StatusTooManyRequests, "nai_rate_limited", "NAI is rate limiting requests. Wait a moment and retry.")
	case llm.KindTimeout:
		writeCoded(w, http.StatusGatewayTimeout, "nai_timeout", "NAI did not respond in time. Retry, or choose a faster model.", nil)
		logWithCorr(http.StatusGatewayTimeout, "nai_timeout", "NAI did not respond in time. Retry, or choose a faster model.")
	case llm.KindCancelled:
		writeCoded(w, 499, "cancelled", "The request was cancelled.", nil)
		logWithCorr(499, "cancelled", "The request was cancelled.")
	case llm.KindMalformed:
		writeCoded(w, http.StatusBadGateway, "nai_malformed", "NAI returned a response Q-Bench could not read. Retry or choose another model.", nil)
		logWithCorr(http.StatusBadGateway, "nai_malformed", "NAI returned a response Q-Bench could not read. Retry or choose another model.")
	default:
		writeCoded(w, http.StatusBadGateway, "nai_unavailable", "The NAI gateway is unavailable. Retry shortly.", nil)
		logWithCorr(http.StatusBadGateway, "nai_unavailable", "The NAI gateway is unavailable. Retry shortly.")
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
	ctx, corrID := ensureCorrID(r.Context())
	r = r.WithContext(ctx)
	// Full incoming logging: method, route, headers (redacted), body (GET has no body)
	headers := llm.RedactHeadersString(r.Header, "")
	route := r.URL.Path
	if r.URL.RawQuery != "" {
		route += "?" + r.URL.RawQuery
	}
	log.Printf("[NAI corr=%s] INCOMING method=GET route=%s headers: %s body: (no body)", corrID, route, headers)
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		logUIResponse(corrID, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	list, err := s.Chat.Models(ctx, token, refresh)
	if err != nil {
		writeChatErrorWithCorr(w, err, token, corrID)
		return
	}
	models := list.Models
	if models == nil {
		models = []contract.ChatModel{}
	}
	resp := contract.ChatModelsResponse{Models: models, DefaultModel: list.DefaultModel, Unverified: list.Unverified, Diagnostics: list.Diagnostics}
	// Log UI response with full sanitized body (redacted headers already, body contains no secrets)
	bodyBytes, _ := json.Marshal(resp)
	log.Printf("[NAI corr=%s] UI RESPONSE status=200 route=%s body: %s", corrID, route, llm.RedactBodyString(bodyBytes, token))
	writeJSON(w, http.StatusOK, resp)
	logUIResponse(corrID, http.StatusOK, "models", "models returned")
}

func (s *Server) chatCheckModel(w http.ResponseWriter, r *http.Request) {
	if !s.chatEnabled(w) {
		return
	}
	ctx, corrID := ensureCorrID(r.Context())
	r = r.WithContext(ctx)
	// Read body for full incoming logging (redacted)
	bodyBytes, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	log.Printf("[NAI corr=%s] INCOMING method=POST route=/api/v1/chat/model headers: %s body: %s", corrID, llm.RedactHeadersString(r.Header, ""), llm.RedactBodyString(bodyBytes, ""))
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		logUIResponse(corrID, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		logUIResponse(corrID, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Chat.ValidateModel(ctx, token, req.Model); err != nil {
		writeChatErrorWithCorr(w, err, token, corrID)
		return
	}
	respBody, _ := json.Marshal(map[string]string{"model": req.Model})
	log.Printf("[NAI corr=%s] UI RESPONSE status=200 route=/api/v1/chat/model body: %s", corrID, llm.RedactBodyString(respBody, token))
	writeJSON(w, http.StatusOK, map[string]string{"model": req.Model})
	logUIResponse(corrID, http.StatusOK, "model_ok", "model validated")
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
	ctx, corrID := ensureCorrID(r.Context())
	r = r.WithContext(ctx)
	bodyBytes, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	log.Printf("[NAI corr=%s] INCOMING method=POST route=/api/v1/chat headers: %s body: %s", corrID, llm.RedactHeadersString(r.Header, ""), llm.RedactBodyString(bodyBytes, ""))
	token, ok := s.resolveAuthToken(w, r)
	if !ok {
		logUIResponse(corrID, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.")
		return
	}
	var req chatRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		logUIResponse(corrID, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	switch {
	case req.Message == "":
		writeCoded(w, http.StatusBadRequest, "bad_request", "Type a message first.", nil)
		logUIResponse(corrID, http.StatusBadRequest, "bad_request", "Type a message first.")
		return
	case utf8.RuneCountInString(req.Message) > maxChatMessage:
		writeCoded(w, http.StatusBadRequest, "bad_request", "That message is too long; keep it under 4000 characters.", nil)
		logUIResponse(corrID, http.StatusBadRequest, "bad_request", "That message is too long; keep it under 4000 characters.")
		return
	case strings.Contains(req.Message, token):
		writeCoded(w, http.StatusBadRequest, "token_in_message", "Your message contains your NuToken. It was not sent. Remove it and enter the token only in the token field.", nil)
		logUIResponse(corrID, http.StatusBadRequest, "token_in_message", "Your message contains your NuToken. It was not sent.")
		return
	}
	log.Printf("[NAI corr=%s] CHAT TURN model=%q session=%s message_len=%d (full body already logged as incoming, prompt may be shown terminal-only)", corrID, llm.Redact(req.Model, token), req.SessionID, len(req.Message))
	res, err := s.Chat.Send(ctx, req.SessionID, token, req.Model, req.Message)
	if err != nil {
		writeChatErrorWithCorr(w, err, token, corrID)
		return
	}
	respBytes, _ := json.Marshal(res)
	log.Printf("[NAI corr=%s] UI RESPONSE status=200 route=/api/v1/chat body: %s", corrID, llm.RedactBodyString(respBytes, token))
	writeJSON(w, http.StatusOK, res)
	logUIResponse(corrID, http.StatusOK, "chat_ok", "chat response returned")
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
