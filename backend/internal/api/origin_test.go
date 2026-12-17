package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestIsLoopbackOrigin verifies strict parsed checks, no substring matching
func TestIsLoopbackOrigin(t *testing.T) {
	accept := []string{
		"https://127.0.0.1:3000",
		"https://127.0.0.1:4242",
		"https://127.0.0.1",              // no port
		"http://127.0.0.1:3000",           // http allowed
		"http://127.0.0.1",                // http no port
		"https://localhost:3000",
		"https://localhost:4242",          // forwarded port
		"http://localhost:3000",
		"http://localhost:8080",
		"https://localhost",               // no port
		"https://[::1]:3000",
		"https://[::1]",
		"http://[::1]:8080",
		"http://[::1]",
		"https://127.0.0.1:3000/",         // trailing slash allowed (Origin normalization)
	}
	for _, o := range accept {
		if !IsLoopbackOrigin(o) {
			t.Errorf("IsLoopbackOrigin(%q) = false, want true", o)
		}
	}

	reject := []string{
		"",                                           // empty
		"https://vectordb-benchmarking:3000",         // canonical VM origin is NOT loopback
		"https://evil.com:3000",
		"https://127.0.0.1.evil.com:3000",             // substring trap
		"https://localhost.evil.com:3000",             // substring trap
		"https://192.168.1.1:3000",                    // non-loopback IP
		"https://10.0.0.1:3000",
		"https://example.com",
		"https://vectordb-benchmarking.evil.com:3000", // substring of canonical
		"http://127.0.0.1.evil.com",
		"ftp://127.0.0.1:3000",          // wrong scheme
		"//127.0.0.1:3000",               // missing scheme
		"https://127.0.0.1:3000/path",   // path not allowed
		"https://127.0.0.1:3000?x=1",    // query not allowed
		"https://127.0.0.1:3000#frag",   // fragment not allowed
		"https://user:pass@127.0.0.1:3000", // userinfo not allowed
		"https://0.0.0.0:3000",          // not loopback
		"https://127.0.0.2:3000",        // strict: only 127.0.0.1, not other 127/8
		" https://127.0.0.1:3000",       // leading space
		"https://127.0.0.1:abc",         // invalid port
	}
	for _, o := range reject {
		if IsLoopbackOrigin(o) {
			t.Errorf("IsLoopbackOrigin(%q) = true, want false", o)
		}
	}
}

func TestIsOriginAllowed(t *testing.T) {
	s := &Server{
		CORSOrigins:          []string{"https://vectordb-benchmarking:3000"},
		AllowLoopbackOrigins: true,
	}
	// Canonical VM origin remains accepted
	if !s.isOriginAllowed("https://vectordb-benchmarking:3000") {
		t.Error("canonical VM origin should be allowed")
	}
	// Loopback forwarding origins accepted when enabled
	for _, o := range []string{"https://127.0.0.1:3000", "https://localhost:3000", "https://localhost:4242", "http://127.0.0.1:3000", "https://[::1]:3000"} {
		if !s.isOriginAllowed(o) {
			t.Errorf("loopback origin %q should be allowed when enabled", o)
		}
	}
	// External unrelated origin rejected
	if s.isOriginAllowed("https://evil.com:3000") {
		t.Error("external origin should be rejected")
	}
	if s.isOriginAllowed("https://127.0.0.1.evil.com:3000") {
		t.Error("substring evil should be rejected")
	}
	// When disabled, loopback rejected unless explicitly listed
	s.AllowLoopbackOrigins = false
	if s.isOriginAllowed("https://127.0.0.1:3000") {
		t.Error("loopback should be rejected when disabled")
	}
	if !s.isOriginAllowed("https://vectordb-benchmarking:3000") {
		t.Error("canonical should still be allowed when loopback disabled")
	}
	// Explicit loopback in CORSOrigins still allowed even when loopback disabled
	s.CORSOrigins = []string{"https://vectordb-benchmarking:3000", "https://127.0.0.1:3000"}
	if !s.isOriginAllowed("https://127.0.0.1:3000") {
		t.Error("explicit CORS origin should be allowed even when loopback disabled")
	}
	// Wildcard "*" allows any origin (echoed with credentials)
	s.CORSOrigins = []string{"*"}
	if !s.isOriginAllowed("https://evil.com:3000") {
		t.Error("wildcard * should allow arbitrary origins")
	}
	if !s.isOriginAllowed("https://127.0.0.1:3000") {
		t.Error("wildcard * should also allow loopback")
	}
	if !s.isOriginAllowed("https://vectordb-benchmarking:3000") {
		t.Error("wildcard * should allow canonical origin")
	}
	// Empty origin still rejected (no Origin header => no CORS)
	if s.isOriginAllowed("") {
		t.Error("empty origin should be rejected")
	}
}

func TestAuthSessionLoopbackOrigins(t *testing.T) {
	// Server with canonical VM origin + loopback enabled
	s := &Server{
		CORSOrigins:          []string{"https://vectordb-benchmarking:3000"},
		AllowLoopbackOrigins: true,
	}
	// Use a dummy Chat that will fail token validation but not CORS; we need to avoid NAI call.
	// For CORS test, empty token will be caught after origin check with token_required, not cors_forbidden.
	// So we can test origin acceptance by checking cors_forbidden vs not.
	handler := s.Handler()

	tests := []struct {
		name       string
		origin     string
		method     string
		wantCORS   bool // whether Access-Control-Allow-Origin should be set on preflight/non-preflight allowed
		wantForbid bool // whether POST should be 403 cors_forbidden
	}{
		// Valid loopback forwarding via https://127.0.0.1:3000 — should NOT be cors_forbidden
		{name: "loopback 127.0.0.1 https", origin: "https://127.0.0.1:3000", method: "POST", wantForbid: false, wantCORS: true},
		{name: "loopback localhost forwarded port", origin: "https://localhost:4242", method: "POST", wantForbid: false, wantCORS: true},
		{name: "loopback http localhost", origin: "http://localhost:3000", method: "POST", wantForbid: false, wantCORS: true},
		{name: "loopback ::1", origin: "https://[::1]:3000", method: "POST", wantForbid: false, wantCORS: true},
		// Canonical VM origin still accepted
		{name: "canonical VM origin", origin: "https://vectordb-benchmarking:3000", method: "POST", wantForbid: false, wantCORS: true},
		// Unrelated external origin rejected
		{name: "evil external", origin: "https://evil.com:3000", method: "POST", wantForbid: true, wantCORS: false},
		{name: "substring evil", origin: "https://127.0.0.1.evil.com:3000", method: "POST", wantForbid: true, wantCORS: false},
	}

	for _, tc := range tests {
		t.Run(tc.name+" POST", func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/auth/session", strings.NewReader(`{"token":"dummy"}`))
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if tc.wantForbid {
				if w.Code != http.StatusForbidden {
					t.Fatalf("expected 403 cors_forbidden for Origin %q, got %d %s", tc.origin, w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), "cors_forbidden") {
					t.Errorf("expected cors_forbidden body, got %q", w.Body.String())
				}
				if w.Header().Get("Access-Control-Allow-Origin") != "" {
					t.Errorf("forbidden origin should not get Allow-Origin header, got %q", w.Header().Get("Access-Control-Allow-Origin"))
				}
			} else {
				if w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "cors_forbidden") {
					t.Fatalf("unexpected cors_forbidden for allowed Origin %q, body %q", tc.origin, w.Body.String())
				}
				// Should pass origin check (may still fail with token validation, but not CORS)
				// For allowed, POST should get CORS header
				if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.origin {
					// For same-origin? Actually handler's CORS middleware sets header when allowed
					// Need to check via separate GET that would pass? authCreate doesn't set CORS header itself,
					// but cors middleware should have set it before handler. Check that.
					// If not set, could be handler didn't set because it returned before middleware? But middleware sets before next.
					// So we check.
					if tc.wantCORS && got != tc.origin {
						t.Errorf("allowed origin %q should get Access-Control-Allow-Origin %q, got %q", tc.origin, tc.origin, got)
					}
				}
				// Never reflect * and never Vary missing
				if got := w.Header().Get("Access-Control-Allow-Origin"); got == "*" {
					t.Error("should never return * for credentialed")
				}
			}
		})

		// Preflight OPTIONS
		t.Run(tc.name+" preflight", func(t *testing.T) {
			req := httptest.NewRequest("OPTIONS", "/api/v1/auth/session", nil)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Access-Control-Request-Method", "POST")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if tc.wantForbid {
				if w.Code != http.StatusForbidden {
					t.Fatalf("preflight expected 403 for %q, got %d", tc.origin, w.Code)
				}
				if w.Header().Get("Access-Control-Allow-Origin") != "" {
					t.Error("forbidden preflight should not allow origin")
				}
			} else {
				if w.Code != http.StatusNoContent {
					t.Fatalf("preflight expected 204 for allowed %q, got %d %s", tc.origin, w.Code, w.Body.String())
				}
				if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.origin {
					t.Fatalf("preflight allowed origin %q should echo, got %q", tc.origin, got)
				}
				if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
					t.Errorf("preflight should have Allow-Credentials true, got %q", got)
				}
				if got := w.Header().Get("Vary"); !strings.Contains(got, "Origin") {
					t.Errorf("preflight should have Vary: Origin, got %q", got)
				}
			}
		})
	}
}

func TestAuthSessionLoopbackCookieAttributes(t *testing.T) {
	// Ensure Secure cookie preserved and not weakened by loopback flag
	// When loopback enabled, session cookie should still be Secure, HttpOnly, SameSite Strict
	// This test uses a minimal auth store and checks Set-Cookie header on successful creation.
	// We can't hit real NAI, so we mock Chat.Manager to skip NAI call? Instead we test cookieSecure logic directly.
	s := &Server{
		CORSOrigins:          []string{"https://vectordb-benchmarking:3000"},
		AllowLoopbackOrigins: true,
		SessionCookieSecure:  boolPtr(true),
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Origin", "https://127.0.0.1:3000")
	// cookieSecure should remain true for https loopback (preserve Secure)
	if !s.cookieSecure(req) {
		t.Error("cookieSecure should be true for secure loopback forwarding (preserve Secure)")
	}
	// For http loopback when TLS not secure, explicit false should be respected
	s.SessionCookieSecure = boolPtr(false)
	if s.cookieSecure(req) {
		t.Error("cookieSecure false should be respected for http pilot")
	}
}

func boolPtr(b bool) *bool { return &b }

func TestPreflightNeverAllowsStar(t *testing.T) {
	// Without wildcard, evil origin is rejected and we never return literal "*"
	s := &Server{
		CORSOrigins:          []string{"https://vectordb-benchmarking:3000"},
		AllowLoopbackOrigins: true,
	}
	handler := s.Handler()
	req := httptest.NewRequest("OPTIONS", "/api/v1/auth/session", nil)
	req.Header.Set("Origin", "https://evil.com:3000")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatal("should never return literal * for credentialed preflight (must echo origin)")
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("evil origin should not be allowed without wildcard, got %q", w.Header().Get("Access-Control-Allow-Origin"))
	}

	// With wildcard, any origin is allowed but still echoed (not "*")
	s2 := &Server{
		CORSOrigins: []string{"*"},
	}
	handler2 := s2.Handler()
	req2 := httptest.NewRequest("OPTIONS", "/api/v1/auth/session", nil)
	req2.Header.Set("Origin", "https://evil.com:3000")
	w2 := httptest.NewRecorder()
	handler2.ServeHTTP(w2, req2)
	if w2.Header().Get("Access-Control-Allow-Origin") != "https://evil.com:3000" {
		t.Fatalf("wildcard should echo Origin, got %q", w2.Header().Get("Access-Control-Allow-Origin"))
	}
	if w2.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatal("wildcard should echo origin, not return literal * with credentials")
	}
}
