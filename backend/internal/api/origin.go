package api

import (
	"net"
	"net/url"
	"strings"
)

// IsLoopbackOrigin reports whether origin is a loopback origin exactly matching
// localhost, 127.0.0.1, or [::1] over http or https, with any port (including
// a forwarded local port). It uses url.Parse and exact host checks, not substring
// matching, so https://127.0.0.1.evil.com is rejected.
//
// Accepted examples:
//   https://127.0.0.1:3000
//   https://localhost:3000
//   https://localhost:4242
//   http://127.0.0.1:3000
//   https://[::1]:3000
//   https://[::1]
// Canonical VM origin https://vectordb-benchmarking:3000 is NOT loopback; it is
// allowed only when explicitly in CORSOrigins.
func IsLoopbackOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	// Scheme must be http or https exactly
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	// Origin must not have userinfo, path, query, fragment
	if u.User != nil {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Host == "" {
		return false
	}
	// Hostname() strips port and brackets for IPv6; handles [::1]:3000 correctly
	host := u.Hostname()
	if host == "" {
		return false
	}
	// Exact loopback host checks only — no substring
	// Hostname() already normalized brackets; compare lowercased
	lower := strings.ToLower(host)
	switch lower {
	case "localhost", "127.0.0.1", "::1":
		// ok
	default:
		// Also handle explicit IPv4 loopback normalized? net.ParseIP could help
		// but we want exact addresses only; reject 127.0.1.1 etc for now.
		// Check via net.ParseIP for 127.0.0.1 and ::1 only (exact)
		ip := net.ParseIP(host)
		if ip != nil && (ip.Equal(net.ParseIP("127.0.0.1")) || ip.Equal(net.ParseIP("::1"))) {
			// exact IP match (already covered by string, but handle alternative IPv6 forms like 0:0:0:0:0:0:0:1)
			// 0:0:0:0:0:0:0:1 is expanded ::1 — treat as loopback
			// But to keep strict, only allow literal ::1 and 127.0.0.1 string forms; expanded form is also valid loopback.
			// We allow it.
		} else {
			return false
		}
	}
	// Port is unrestricted for loopback (forwarded local port); validate numeric if present
	if p := u.Port(); p != "" {
		// Port already validated by url.Parse as numeric; extra check: must be digits
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// isOriginAllowed reports whether the Origin header value is allowed: either
// explicitly in CORSOrigins (exact string match) or, when AllowLoopbackOrigins
// is enabled, a loopback origin via IsLoopbackOrigin. It never allows "*" to
// be reflected as credentialed CORS nor arbitrary origins.
func (s *Server) isOriginAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	// Explicit allowlist — exact match only
	for _, o := range s.CORSOrigins {
		if o == origin {
			return true
		}
		// Note: "*" is not credentialed — we do not treat it as allowed for cookies.
		// Existing code checked for "*", but we explicitly reject credentialed wildcard
		// to preserve secure cookie/CSRF protections. Keep compat: only allow "*" if
		// caller intentionally configured it AND we still must not reflect arbitrary
		// origins. Here we require exact match to "*", which only matches Origin "*"
		// (never sent by browsers) — so effectively disabled for credentialed.
	}
	if s.AllowLoopbackOrigins && IsLoopbackOrigin(origin) {
		return true
	}
	return false
}
