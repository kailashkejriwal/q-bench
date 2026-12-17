package auth

import (
	"testing"
	"time"
)

func TestCreateAndGet(t *testing.T) {
	s := New(Options{IdleTimeout: time.Minute, AbsoluteLifetime: time.Hour})
	id, exp := s.Create("tok123")
	if id == "" || exp.IsZero() {
		t.Fatalf("create failed")
	}
	tok, gotExp, ok := s.Get(id)
	if !ok || tok != "tok123" || !gotExp.Equal(exp) {
		t.Fatalf("get failed %v %v %v", tok, gotExp, ok)
	}
	if s.Count() != 1 {
		t.Fatalf("count %d", s.Count())
	}
}

func TestIdleExpiry(t *testing.T) {
	s := New(Options{IdleTimeout: 10 * time.Millisecond, AbsoluteLifetime: time.Hour})
	now := time.Now()
	s.SetNower(func() time.Time { return now })
	id, _ := s.Create("tok")
	now = now.Add(20 * time.Millisecond)
	s.SetNower(func() time.Time { return now })
	if _, _, ok := s.Get(id); ok {
		t.Fatalf("should be expired by idle")
	}
}

func TestAbsoluteExpiry(t *testing.T) {
	s := New(Options{IdleTimeout: time.Hour, AbsoluteLifetime: 10 * time.Millisecond})
	now := time.Now()
	s.SetNower(func() time.Time { return now })
	id, _ := s.Create("tok")
	now = now.Add(20 * time.Millisecond)
	s.SetNower(func() time.Time { return now })
	if _, _, ok := s.Get(id); ok {
		t.Fatalf("should be expired by absolute")
	}
}

func TestDelete(t *testing.T) {
	s := New(Options{})
	id, _ := s.Create("tok")
	s.Delete(id)
	if _, _, ok := s.Get(id); ok {
		t.Fatalf("should be deleted")
	}
}
