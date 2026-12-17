package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"qbench/internal/auth"
	"qbench/internal/llm"
)

const maxTokenBodyBytes = 8192

func (s *Server) ensureAuthStore() {
	if s.Auth == nil {
		s.Auth = auth.New(auth.Options{})
	}
}

func (s *Server) cookieSecure(r *http.Request) bool {
	if s.SessionCookieSecure != nil {
		return *s.SessionCookieSecure
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return true
}

func (s *Server) setAuthCookie(w http.ResponseWriter, r *http.Request, sid string, expiresAt time.Time) {
	name := s.sessionCookieName()
	secure := s.cookieSecure(r)
	c := &http.Cookie{
		Name:     name,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expiresAt,
		MaxAge:   int(time.Until(expiresAt).Seconds()),
	}
	http.SetCookie(w, c)
}

func (s *Server) clearAuthCookie(w http.ResponseWriter, r *http.Request) {
	name := s.sessionCookieName()
	secure := s.cookieSecure(r)
	c := &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	}
	http.SetCookie(w, c)
}

// resolveAuthToken returns the NuToken for the request via session cookie, falling back to X-NuToken header.
func (s *Server) resolveAuthToken(w http.ResponseWriter, r *http.Request) (token string, ok bool) {
	if s.Auth != nil {
		name := s.sessionCookieName()
		if ck, err := r.Cookie(name); err == nil && ck.Value != "" {
			if tok, _, found := s.Auth.Get(ck.Value); found {
				return tok, true
			}
			writeCoded(w, http.StatusUnauthorized, "token_expired", "Your session has expired. Enter your NuToken again.", nil)
			return "", false
		}
	}
	h := strings.TrimSpace(r.Header.Get(tokenHeader))
	if h != "" {
		return h, true
	}
	writeCoded(w, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.", nil)
	return "", false
}

// POST /api/v1/auth/session {token}
func (s *Server) authCreate(w http.ResponseWriter, r *http.Request) {
	// Diagnostics: log inbound Origin for NAI debugging (never log token/auth headers)
	inboundOrigin := r.Header.Get("Origin")
	if inboundOrigin != "" {
		log.Printf("[NAI] inbound POST /api/v1/auth/session Origin present: %q — not forwarded to NAI (verified contract does not require browser Origin)", llm.Redact(inboundOrigin, ""))
	} else {
		log.Printf("[NAI] inbound POST /api/v1/auth/session Origin absent — not forwarded to NAI")
	}
	// Live chat is always enabled; do not gate on QBENCH_LLM_ENABLED.
	if origin := r.Header.Get("Origin"); origin != "" && len(s.CORSOrigins) > 0 {
		allowed := false
		for _, o := range s.CORSOrigins {
			if o == origin || o == "*" {
				allowed = true
				break
			}
		}
		if !allowed {
			writeCoded(w, http.StatusForbidden, "cors_forbidden", "Origin not allowed.", nil)
			return
		}
	}
	s.ensureAuthStore()
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeCoded(w, http.StatusBadRequest, "bad_request", "Invalid request body.", nil)
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		writeCoded(w, http.StatusUnauthorized, "token_required", "Enter your NuToken to use the assistant.", nil)
		return
	}
	if len(token) > 4096 {
		writeCoded(w, http.StatusBadRequest, "token_too_large", "NuToken is too large.", nil)
		return
	}
	if _, err := s.Chat.Models(r.Context(), token, true); err != nil {
		writeChatError(w, err, token)
		return
	}
	sid, exp := s.Auth.Create(token)
	s.setAuthCookie(w, r, sid, exp)
	writeJSON(w, http.StatusCreated, map[string]any{
		"authenticated": true,
		"expiresAt":     exp.Format(time.RFC3339),
	})
}

// GET /api/v1/auth/session => {authenticated, expiresAt}
func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	// Always enabled; no disabled mode. If Chat is nil (tests), treat as not disabled.
	s.ensureAuthStore()
	name := s.sessionCookieName()
	ck, err := r.Cookie(name)
	if err != nil || ck.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	if _, exp, ok := s.Auth.Get(ck.Value); ok {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "expiresAt": exp.Format(time.RFC3339)})
		return
	}
	s.clearAuthCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "code": "token_expired"})
}

// DELETE /api/v1/auth/session
func (s *Server) authDestroy(w http.ResponseWriter, r *http.Request) {
	s.ensureAuthStore()
	if ck, err := r.Cookie(s.sessionCookieName()); err == nil && ck.Value != "" {
		s.Auth.Delete(ck.Value)
	}
	s.clearAuthCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}
