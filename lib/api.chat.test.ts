import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, confirmChatProposal, createAuthSession, fetchAuthSession, deleteAuthSession, fetchChatModels, sendChatMessage } from "./api";

const TOKEN = "placeholder-token";

function stubFetch(status: number, body: unknown) {
  const spy = vi.fn().mockResolvedValue({ ok: status < 300, status, json: async () => body } as Response);
  vi.stubGlobal("fetch", spy);
  return spy;
}

afterEach(() => vi.unstubAllGlobals());

describe("chat API client", () => {
  it("creates a session with token only in body and uses credentials include", async () => {
    const spy = stubFetch(201, { authenticated: true, expiresAt: "2026-12-17T00:00:00Z" });
    await createAuthSession(TOKEN);
    const [url, init] = spy.mock.calls[0];
    expect(url).toMatch(/\/auth\/session$/);
    expect(url).not.toContain(TOKEN);
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("include");
    expect(init.headers?.["X-NuToken"]).toBeUndefined();
    expect(JSON.parse(init.body as string)).toEqual({ token: TOKEN });
    expect(init.body).not.toContain("X-NuToken");
  });

  it("fetches auth status with credentials include and no token in URL", async () => {
    const spy = stubFetch(200, { authenticated: true });
    await fetchAuthSession();
    const [url, init] = spy.mock.calls[0];
    expect(url).toMatch(/\/auth\/session$/);
    expect(init.credentials).toBe("include");
  });

  it("deletes session with credentials include", async () => {
    const spy = stubFetch(200, { authenticated: false });
    await deleteAuthSession();
    const [url, init] = spy.mock.calls[0];
    expect(init.method).toBe("DELETE");
    expect(init.credentials).toBe("include");
  });

  it("sends chat messages via cookie (no header when token omitted) with credentials", async () => {
    const spy = stubFetch(200, { sessionId: "s", content: "ok", activities: [] });
    await sendChatMessage({ message: "hi", model: "m", sessionId: "s" });
    const [url, init] = spy.mock.calls[0];
    expect(url).not.toContain(TOKEN);
    expect(init.credentials).toBe("include");
    expect(init.headers?.["X-NuToken"]).toBeUndefined();
    expect(JSON.parse(init.body as string)).toEqual({ message: "hi", model: "m", sessionId: "s" });
  });

  it("still supports legacy header when token is provided (backward compat)", async () => {
    const spy = stubFetch(200, { sessionId: "s", content: "ok", activities: [] });
    await sendChatMessage({ message: "hi", model: "m", sessionId: "s" }, TOKEN);
    const [url, init] = spy.mock.calls[0];
    expect(url).not.toContain(TOKEN);
    expect(init.headers["X-NuToken"]).toBe(TOKEN);
  });

  it("requests a refreshed model list via cookie and sends proposal ID on confirm", async () => {
    const spy = stubFetch(200, { models: [], unverified: 0 });
    await fetchChatModels(undefined, true);
    expect(spy.mock.calls[0][0]).toMatch(/\/chat\/models\?refresh=1$/);
    expect(spy.mock.calls[0][1].credentials).toBe("include");
    stubFetch(201, { runId: "r", created: true });
    await confirmChatProposal("chat_1", "prop_1");
    const [url, init] = vi.mocked(fetch).mock.calls[0] as [string, RequestInit];
    expect(url).toMatch(/\/chat\/chat_1\/confirm$/);
    expect(init.credentials).toBe("include");
    expect(JSON.parse(init.body as string)).toEqual({ action: "confirm", proposalId: "prop_1" });
  });

  it("surfaces the service's error code", async () => {
    stubFetch(400, { message: "Too long", code: "context_limit" });
    const err = await sendChatMessage({ message: "x", model: "m" }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe("context_limit");
    expect(err.message).toBe("Too long");
  });

  it("rethrows aborts instead of reporting a network failure", async () => {
    const controller = new AbortController();
    vi.stubGlobal("fetch", vi.fn().mockImplementation(() => {
      controller.abort();
      return Promise.reject(new DOMException("aborted", "AbortError"));
    }));
    const err = await sendChatMessage({ message: "x", model: "m" }, undefined, controller.signal).catch((e) => e);
    expect(err).not.toBeInstanceOf(ApiError);
    expect(err.name).toBe("AbortError");
  });
});
