import type {
  ApiFieldError,
  BenchmarkSchema,
  CapacityEstimate,
  ChatConfirmResult,
  ChatModelsResponse,
  ChatStatus,
  ChatTurn,
  Dataset,
  FilterMode,
  QueryType,
  RunPayload,
  RunResponse,
  RunView,
} from "./types";

const configuredBase = process.env.NEXT_PUBLIC_BENCH_API_BASE?.replace(/\/$/, "");
export const API_BASE = configuredBase || "/api/mock";
export const IS_MOCK = !configuredBase;
/** Off until the service has a real estimator; when off, Run doesn't wait for a capacity check. */
export const CAPACITY_ESTIMATION_ENABLED = process.env.NEXT_PUBLIC_CAPACITY_ESTIMATION === "true";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly fieldErrors: ApiFieldError[] = [],
    /** Stable machine-readable reason, when the service provides one (chat endpoints do). */
    readonly code?: string,
  ) {
    super(message);
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, {
      credentials: "include",
      ...init,
      headers: { "Content-Type": "application/json", ...init?.headers },
    });
  } catch (err) {
    if (init?.signal?.aborted) throw err;
    throw new ApiError("Could not reach the benchmark service. Check your connection and try again.", 0);
  }
  const body = await res.json().catch(() => null);
  if (!res.ok) {
    throw new ApiError(
      body?.message ?? `Request failed with status ${res.status}.`,
      res.status,
      Array.isArray(body?.fieldErrors) ? body.fieldErrors : [],
      typeof body?.code === "string" ? body.code : undefined,
    );
  }
  return body as T;
}

export function fetchSchema(): Promise<BenchmarkSchema> {
  return request("/schema");
}

export async function fetchDatasets(queryType: QueryType, filtering: FilterMode): Promise<Dataset[]> {
  const params = new URLSearchParams({ queryType, filtering });
  const body = await request<{ datasets: Dataset[] }>(`/datasets?${params}`);
  return body.datasets;
}

export function fetchDataset(id: string): Promise<Dataset> {
  return request(`/datasets/${encodeURIComponent(id)}`);
}

/** Idempotent: the service does not restart a download that is already running or complete. */
export function startDatasetDownload(id: string): Promise<Dataset> {
  return request(`/datasets/${encodeURIComponent(id)}/download`, { method: "POST" });
}

export function estimateCapacity(payload: RunPayload): Promise<CapacityEstimate> {
  return request("/capacity-estimates", { method: "POST", body: JSON.stringify(payload) });
}

export function submitRun(payload: RunPayload): Promise<RunResponse> {
  return request("/runs", { method: "POST", body: JSON.stringify(payload) });
}

export function fetchRuns(): Promise<RunView[]> {
  return request<RunView[] | { runs: RunView[] }>("/runs").then((body) =>
    Array.isArray(body) ? body : (body.runs ?? []),
  );
}

export function fetchRun(id: string): Promise<RunView> {
  return request(`/runs/${encodeURIComponent(id)}`);
}

export function cancelRun(id: string): Promise<void> {
  return request<void>(`/runs/${encodeURIComponent(id)}/cancel`, { method: "POST" });
}

export function fetchReport(id: string): Promise<unknown> {
  return request(`/runs/${encodeURIComponent(id)}/report`);
}

export async function fetchReports(ids: string[]): Promise<unknown[]> {
  // Fetch only selected IDs, in parallel with small concurrency, no server workbook generation.
  const results = await Promise.all(
    ids.map(async (id) => {
      const rep = await fetchReport(id);
      return rep;
    }),
  );
  return results;
}

export function fetchHostInfo(): Promise<import("./types").HostInfo> {
  return request("/host-info");
}

// ---- Chat assistant ----
// New flow: NuToken is sent once in the body to POST /api/v1/auth/session, which returns
// an opaque HttpOnly session cookie. Subsequent calls use credentials: "include" and the
// server resolves the token from its in-memory store. The old X-NuToken header is kept as
// a fallback for mocks and existing tests.

const tokenHeaders = (token: string) => ({ "X-NuToken": token });

export type AuthSessionStatus = { authenticated: boolean; expiresAt?: string; mode?: string; code?: string };

export function fetchChatStatus(): Promise<ChatStatus> {
  return request("/chat/status");
}

export function createAuthSession(token: string): Promise<AuthSessionStatus> {
  return request("/auth/session", { method: "POST", body: JSON.stringify({ token }) });
}

export function fetchAuthSession(): Promise<AuthSessionStatus> {
  return request("/auth/session");
}

export function deleteAuthSession(): Promise<AuthSessionStatus> {
  return request("/auth/session", { method: "DELETE" });
}

// fetchChatModels supports both new cookie flow (no token) and legacy header flow (token provided).
export function fetchChatModels(token?: string, refresh = false): Promise<ChatModelsResponse> {
  const headers = token ? tokenHeaders(token) : undefined;
  return request(`/chat/models${refresh ? "?refresh=1" : ""}`, { headers });
}

export function sendChatMessage(
  input: { message: string; model: string; sessionId?: string },
  token?: string,
  signal?: AbortSignal,
): Promise<ChatTurn> {
  const headers = token ? tokenHeaders(token) : undefined;
  return request("/chat", { method: "POST", headers, body: JSON.stringify(input), signal });
}

export function confirmChatProposal(sessionId: string, proposalId: string, token?: string): Promise<ChatConfirmResult> {
  const headers = token ? tokenHeaders(token) : undefined;
  return request(`/chat/${encodeURIComponent(sessionId)}/confirm`, {
    method: "POST",
    headers,
    body: JSON.stringify({ action: "confirm", proposalId }),
  });
}

export function discardChatProposal(sessionId: string, token?: string): Promise<{ status: string }> {
  const headers = token ? tokenHeaders(token) : undefined;
  return request(`/chat/${encodeURIComponent(sessionId)}/confirm`, {
    method: "POST",
    headers,
    body: JSON.stringify({ action: "cancel" }),
  });
}

