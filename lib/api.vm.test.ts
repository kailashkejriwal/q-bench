import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";

// Test that lib/api.ts uses relative same-origin /api/v1 in VM mode and never embeds localhost,
// and that requests preserve cookies/credentials for session auth.

describe("VM same-origin API routing", () => {
  beforeEach(() => vi.resetModules());
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
    vi.resetModules();
  });

  it("uses relative /api/v1 when NEXT_PUBLIC_BENCH_API_BASE=/api/v1 (no CORS, no localhost in bundle)", async () => {
    vi.stubEnv("NEXT_PUBLIC_BENCH_API_BASE", "/api/v1");
    const api = await import("./api");
    expect(api.API_BASE).toBe("/api/v1");
    expect(api.IS_MOCK).toBe(false);
    expect(api.API_BASE).not.toContain("localhost");
    expect(api.API_BASE).not.toContain("http://");
  });

  it("falls back to /api/mock only when no base is configured", async () => {
    vi.stubEnv("NEXT_PUBLIC_BENCH_API_BASE", "");
    const api = await import("./api");
    expect(api.API_BASE).toBe("/api/mock");
    expect(api.IS_MOCK).toBe(true);
  });

  it("sends requests with credentials include and relative URL for VM proxy", async () => {
    vi.stubEnv("NEXT_PUBLIC_BENCH_API_BASE", "/api/v1");
    const api = await import("./api");
    const spy = vi.fn().mockResolvedValue({ ok: true, status: 200, json: async () => ({ schemaVersion: "1" }) } as Response);
    vi.stubGlobal("fetch", spy);
    await api.fetchSchema();
    const [url, init] = spy.mock.calls[0];
    expect(url).toBe("/api/v1/schema");
    expect(url).not.toContain("localhost");
    expect(url).not.toContain("127.0.0.1");
    expect(init.credentials).toBe("include");
  });

  it("preserves SSE streaming path and does not buffer (proxy must forward)", async () => {
    vi.stubEnv("NEXT_PUBLIC_BENCH_API_BASE", "/api/v1");
    const api = await import("./api");
    expect(api.API_BASE).toBe("/api/v1");
    // SSE path is /api/v1/runs/{id}/events handled by Go; proxy must stream without buffering
    // We verify the URL shape, actual SSE is integration-tested with backend server_test
  });
});
