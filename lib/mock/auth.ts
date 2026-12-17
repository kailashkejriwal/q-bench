export const MOCK_AUTH_COOKIE = "qbench_session";

type MockAuthEntry = { token: string; expiresAt: string };

const store = globalThis as unknown as { __qbenchMockAuth?: Map<string, MockAuthEntry> };
function sessions() {
  return (store.__qbenchMockAuth ??= new Map<string, MockAuthEntry>());
}

function getCookieToken(request: Request): string | null {
  const cookie = request.headers.get("cookie");
  if (!cookie) return null;
  for (const part of cookie.split(";")) {
    const [k, v] = part.trim().split("=");
    if (k === MOCK_AUTH_COOKIE && v) return decodeURIComponent(v);
  }
  return null;
}

export function mockAuthCheck(request: Request): boolean {
  const fromCookie = getCookieToken(request);
  if (fromCookie && sessions().has(fromCookie)) return true;
  // Fallback to header for backward compat / tests.
  if (request.headers.get("X-NuToken")) return true;
  return false;
}

export function mockAuthCreate(token: string): { id: string; expiresAt: string } {
  const id = `mock_${crypto.randomUUID().replace(/-/g, "")}`;
  const exp = new Date(Date.now() + 8 * 60 * 60 * 1000).toISOString();
  sessions().set(id, { token, expiresAt: exp });
  return { id, expiresAt: exp };
}

export function mockAuthStatus(request: Request): { authenticated: boolean; expiresAt?: string } {
  const id = getCookieToken(request);
  if (id && sessions().has(id)) {
    return { authenticated: true, expiresAt: sessions().get(id)!.expiresAt };
  }
  return { authenticated: false };
}

export function mockAuthDelete(request: Request): void {
  const id = getCookieToken(request);
  if (id) sessions().delete(id);
}

export function mockAuthReset() {
  sessions().clear();
}
