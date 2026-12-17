package api_test

import (
	"net/http"
	"strings"
	"testing"

	"qbench/internal/auth"
)

func TestAuthSessionLifecycle(t *testing.T) {
	c := newChatEnv(t)

	// Initially not authenticated
	code, body := c.do("GET", "/api/v1/auth/session", "")
	if code != 200 || body["authenticated"] != false {
		t.Fatalf("initial status %d %v", code, body)
	}

	// Create with invalid token should fail 401
	code, body = c.do("POST", "/api/v1/auth/session", `{"token":"invalid-token"}`, "Content-Type", "application/json", "Origin", "http://localhost:3123")
	// The fake NAI will treat any token as valid except we need to simulate invalid via upstream 401.
	// Instead set NAI to return 401 for models.
	c.nai.status, c.nai.errBody = 401, `{"error":{"message":"bad token"}}`
	code, body = c.do("POST", "/api/v1/auth/session", `{"token":"bad-token-xyz"}`, "Content-Type", "application/json", "Origin", "http://localhost:3123")
	if code != 401 || body["code"] != "nai_auth" {
		t.Fatalf("invalid token should be 401 nai_auth got %d %v", code, body)
	}
	c.nai.status = 0
	// Check that response does not contain token
	raw := body["message"].(string)
	if strings.Contains(raw, "bad-token-xyz") {
		t.Fatalf("token leaked in error %q", raw)
	}

	// Create with valid token
	code, body = c.do("POST", "/api/v1/auth/session", `{"token":"`+testToken+`"}`, "Content-Type", "application/json", "Origin", "http://localhost:3123")
	if code != 201 || body["authenticated"] != true || body["expiresAt"] == nil {
		t.Fatalf("create %d %v", code, body)
	}
	// Extract cookie from last response? Use helper to get cookie via direct handler not easy via do helper.
	// Instead test via cookie flow using direct Server handler with httptest.

	// Test cookie attributes via direct request
	req, _ := http.NewRequest("POST", c.srv.URL+"/api/v1/auth/session", strings.NewReader(`{"token":"`+testToken+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:3123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cookies := resp.Cookies()
	resp.Body.Close()
	if len(cookies) == 0 {
		t.Fatalf("no Set-Cookie")
	}
	ck := cookies[0]
	if ck.Name != auth.DefaultCookieName || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" {
		t.Fatalf("cookie attrs %v", ck)
	}
	if ck.Value == testToken || strings.Contains(ck.Value, testToken) {
		t.Fatalf("token in cookie value")
	}
	if resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("CORS credentials not set %v", resp.Header)
	}

	// Use cookie to get models without header
	req, _ = http.NewRequest("GET", c.srv.URL+"/api/v1/chat/models", nil)
	req.AddCookie(ck)
	req.Header.Set("Origin", "http://localhost:3123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("cookie auth models %d", resp.StatusCode)
	}
	resp.Body.Close()

	// GET status with cookie should be authenticated
	req, _ = http.NewRequest("GET", c.srv.URL+"/api/v1/auth/session", nil)
	req.AddCookie(ck)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status with cookie %d", resp.StatusCode)
	}
	resp.Body.Close()

	// DELETE should clear
	req, _ = http.NewRequest("DELETE", c.srv.URL+"/api/v1/auth/session", nil)
	req.AddCookie(ck)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cookies = resp.Cookies()
	if len(cookies) == 0 || cookies[0].MaxAge != -1 {
		t.Fatalf("delete should clear cookie %v", cookies)
	}
	resp.Body.Close()

	// After delete, models with same cookie should be 401 token_expired
	req, _ = http.NewRequest("GET", c.srv.URL+"/api/v1/chat/models", nil)
	req.AddCookie(ck)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 401 {
		t.Fatalf("after delete should be 401 got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// CORS preflight with credentials
	req, _ = http.NewRequest("OPTIONS", c.srv.URL+"/api/v1/auth/session", nil)
	req.Header.Set("Origin", "http://localhost:3123")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3123" || resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("preflight headers %v", resp.Header)
	}
	resp.Body.Close()
}

func TestAuthCORSOriginRejected(t *testing.T) {
	c := newChatEnv(t)
	code, body := c.do("POST", "/api/v1/auth/session", `{"token":"`+testToken+`"}`, "Content-Type", "application/json", "Origin", "http://evil.com")
	if code != 403 {
		t.Fatalf("evil origin should be rejected %d %v", code, body)
	}
}
