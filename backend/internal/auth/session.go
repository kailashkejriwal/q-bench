// Package auth stores NuTokens in process memory keyed by crypto-random opaque session IDs.
// The token itself is never written to disk, logs, or cookies; only the opaque ID is
// sent to the browser in an HttpOnly cookie. Sessions expire after idleTimeout (default 30m)
// or absoluteLifetime (default 8h), whichever comes first. V1 is single-process, no DB.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

const (
	DefaultIdleTimeout      = 30 * time.Minute
	DefaultAbsoluteLifetime = 8 * time.Hour
	DefaultCookieName       = "qbench_session"
	maxSessionsDefault      = 1000
)

// Store is concurrency-safe and holds tokens only in memory.
type Store struct {
	idleTimeout      time.Duration
	absoluteLifetime time.Duration
	maxSessions      int
	now              func() time.Time

	mu       sync.RWMutex
	sessions map[string]*entry
}

type entry struct {
	token          string
	createdAt      time.Time
	absoluteExpiry time.Time
	lastActive     time.Time
}

type Options struct {
	IdleTimeout      time.Duration
	AbsoluteLifetime time.Duration
	MaxSessions      int
}

// New creates a Store with conservative defaults.
func New(opts Options) *Store {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = DefaultIdleTimeout
	}
	if opts.AbsoluteLifetime <= 0 {
		opts.AbsoluteLifetime = DefaultAbsoluteLifetime
	}
	if opts.MaxSessions <= 0 {
		opts.MaxSessions = maxSessionsDefault
	}
	return &Store{
		idleTimeout:      opts.IdleTimeout,
		absoluteLifetime: opts.AbsoluteLifetime,
		maxSessions:      opts.MaxSessions,
		now:              time.Now,
		sessions:         make(map[string]*entry),
	}
}

// Create stores token and returns the opaque session ID and its absolute expiry.
// Caller must validate token before calling Create.
func (s *Store) Create(token string) (id string, expiresAt time.Time) {
	now := s.now()
	exp := now.Add(s.absoluteLifetime)
	id = newSessionID()
	s.mu.Lock()
	defer s.mu.Unlock()
	// Evict expired and enforce max size (oldest first).
	s.evictExpiredLocked(now)
	if len(s.sessions) >= s.maxSessions {
		var oldestID string
		var oldest time.Time
		for k, e := range s.sessions {
			if oldestID == "" || e.lastActive.Before(oldest) {
				oldestID = k
				oldest = e.lastActive
			}
		}
		delete(s.sessions, oldestID)
	}
	s.sessions[id] = &entry{token: token, createdAt: now, absoluteExpiry: exp, lastActive: now}
	return id, exp
}

// Get returns the token for id if present and not expired, and updates lastActive.
// It returns the absolute expiry for the caller to surface safely.
func (s *Store) Get(id string) (token string, expiresAt time.Time, ok bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, exists := s.sessions[id]
	if !exists {
		return "", time.Time{}, false
	}
	if now.After(e.absoluteExpiry) || now.Sub(e.lastActive) > s.idleTimeout {
		delete(s.sessions, id)
		return "", time.Time{}, false
	}
	e.lastActive = now
	return e.token, e.absoluteExpiry, true
}

// Touch updates lastActive if not expired; used when a session is used via middleware.
func (s *Store) Touch(id string) (expiresAt time.Time, ok bool) {
	_, exp, ok := s.Get(id)
	return exp, ok
}

// Delete removes the session.
func (s *Store) Delete(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

// Count returns number of active sessions (for tests).
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// evictExpiredLocked removes entries past idle or absolute expiry; caller holds mu.
func (s *Store) evictExpiredLocked(now time.Time) {
	for k, e := range s.sessions {
		if now.After(e.absoluteExpiry) || now.Sub(e.lastActive) > s.idleTimeout {
			delete(s.sessions, k)
		}
	}
}

// SetNower overrides time source (tests).
func (s *Store) SetNower(fn func() time.Time) { s.now = fn }

func newSessionID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
