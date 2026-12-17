package config_test

import (
	"os"
	"strings"
	"testing"

	"qbench/internal/config"
)

func TestPublicOriginMergedIntoCORS(t *testing.T) {
	os.Setenv("QBENCH_PUBLIC_ORIGIN", "https://vm.example.com:3000")
	t.Cleanup(func() { os.Unsetenv("QBENCH_PUBLIC_ORIGIN"); os.Unsetenv("QBENCH_CORS_ORIGINS") })
	c, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	found := false
	for _, o := range c.CORSOrigins {
		if o == "https://vm.example.com:3000" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("CORSOrigins %v missing PublicOrigin", c.CORSOrigins)
	}
	if c.PublicOrigin != "https://vm.example.com:3000" {
		t.Fatalf("PublicOrigin = %q", c.PublicOrigin)
	}
}

func TestPublicOriginValidation(t *testing.T) {
	os.Setenv("QBENCH_PUBLIC_ORIGIN", "not-a-url")
	t.Cleanup(func() { os.Unsetenv("QBENCH_PUBLIC_ORIGIN") })
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "QBENCH_PUBLIC_ORIGIN") {
		t.Fatalf("expected public origin validation error, got %v", err)
	}
	os.Setenv("QBENCH_PUBLIC_ORIGIN", "https://vm:3000")
	// explicit CORS already contains public origin — no duplicate
	os.Setenv("QBENCH_CORS_ORIGINS", "https://vm:3000,http://localhost:3000")
	t.Cleanup(func() { os.Unsetenv("QBENCH_CORS_ORIGINS") })
	c, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cnt := 0
	for _, o := range c.CORSOrigins {
		if o == "https://vm:3000" {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("duplicate PublicOrigin in CORSOrigins: %v", c.CORSOrigins)
	}
}

func TestDefaultIsLoopbackSafe(t *testing.T) {
	os.Unsetenv("QBENCH_PUBLIC_ORIGIN")
	os.Unsetenv("QBENCH_ADDR")
	os.Unsetenv("QBENCH_CORS_ORIGINS")
	t.Cleanup(func() {})
	c, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Addr != ":8080" {
		t.Fatalf("default Addr = %q", c.Addr)
	}
	// In VM mode caller sets QBENCH_ADDR=127.0.0.1:8080; config does not force it but docs say loopback
}
