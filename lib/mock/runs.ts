import type { RunStatus, RunView } from "@/lib/types";

type MockRun = RunView & { _timers?: ReturnType<typeof setTimeout>[] };

const STATUS_FLOW: { status: RunStatus; holdMs: number; progress?: { stage: string; done: number; total: number } }[] = [
  { status: "queued", holdMs: 2000 },
  { status: "preparing", holdMs: 2500 },
  { status: "starting_qdrant", holdMs: 2000 },
  { status: "ingesting", holdMs: 6000, progress: { stage: "upload", done: 0, total: 100 } },
  { status: "warming_up", holdMs: 2500, progress: { stage: "warmup", done: 0, total: 100 } },
  { status: "benchmarking", holdMs: 8000, progress: { stage: "queries", done: 0, total: 100 } },
  { status: "scoring", holdMs: 1500 },
  { status: "completed", holdMs: 0 },
];

function nextTick(run: MockRun, idx: number) {
  if (run.status === "cancelled" || run.status === "failed" || run.status === "completed") return;
  const flowIdx = STATUS_FLOW.findIndex((s) => s.status === run.status);
  if (flowIdx === -1) return;
  const next = STATUS_FLOW[flowIdx + 1];
  if (!next) return;

  // Animate progress within stage if present
  const entry = STATUS_FLOW[flowIdx];
  let progressDelay = entry.holdMs;
  if (entry.progress) {
    const steps = 4;
    for (let i = 1; i <= steps; i++) {
      const t = setTimeout(() => {
        if (run.status !== entry.status) return;
        run.progress = { stage: entry.progress!.stage, done: Math.round((i / steps) * entry.progress!.total), total: entry.progress!.total };
      }, (entry.holdMs / steps) * i);
      run._timers?.push(t);
    }
    progressDelay = entry.holdMs;
  }

  const timer = setTimeout(() => {
    if (run.status === "cancelled" || run.status === "failed") return;
    run.status = next.status;
    if (next.progress) run.progress = { ...next.progress };
    else if (next.status === "completed") {
      run.finishedAt = new Date().toISOString();
      run.progress = undefined;
    } else {
      run.progress = undefined;
    }
    if (next.status === "ingesting" || next.status === "benchmarking" || next.status === "warming_up") {
      // progress will be animated on next tick entry
    }
    nextTick(run, flowIdx + 1);
  }, progressDelay);
  run._timers?.push(timer);
}

const g = globalThis as unknown as { __qbenchMockRuns?: Map<string, MockRun> };
function store(): Map<string, MockRun> {
  if (!g.__qbenchMockRuns) g.__qbenchMockRuns = new Map();
  return g.__qbenchMockRuns;
}

export function createMockRun(
  runId: string,
  status: RunStatus = "queued",
  overrides: Partial<Pick<MockRun, "datasetId" | "queryType" | "filterMode" | "startedAt" | "finishedAt">> = {},
): MockRun {
  const run: MockRun = {
    runId,
    status,
    createdAt: new Date().toISOString(),
    datasetId: overrides.datasetId ?? "glove-100-angular",
    queryType: overrides.queryType ?? "dense",
    filterMode: overrides.filterMode ?? "unfiltered",
    startedAt: overrides.startedAt,
    finishedAt: overrides.finishedAt,
    progress: undefined,
    _timers: [],
  };
  // Completed seeded runs should have finishedAt
  if (status === "completed" && !run.finishedAt) run.finishedAt = new Date().toISOString();
  store().set(runId, run);
  nextTick(run, 0);
  return run;
}

export function listMockRuns(): MockRun[] {
  return [...store().values()].sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime());
}

export function getMockRun(id: string): MockRun | undefined {
  return store().get(id);
}

export function cancelMockRun(id: string): MockRun | null {
  const run = store().get(id);
  if (!run) return null;
  if (run.status === "completed" || run.status === "failed" || run.status === "cancelled") return null;
  run._timers?.forEach(clearTimeout);
  run._timers = [];
  run.status = "cancelled";
  run.finishedAt = new Date().toISOString();
  run.error = "Cancelled by user";
  run.progress = undefined;
  return run;
}

// Seed a couple of example runs on first import if empty (so the page isn't blank in demo mode)
if (typeof globalThis !== "undefined" && store().size === 0) {
  const now = Date.now();
  const seed = (offsetMs: number, status: RunStatus, extra: Partial<MockRun> = {}): MockRun => {
    const r: MockRun = {
      runId: `run_${new Date(now - offsetMs).toISOString().slice(0, 19).replace(/[-:]/g, "").toLowerCase()}_${Math.random().toString(16).slice(2, 10)}`,
      status,
      createdAt: new Date(now - offsetMs).toISOString(),
      datasetId: extra.datasetId ?? (Math.random() > 0.5 ? "glove-100-angular" : "cohere-wiki-100k-768-angular"),
      queryType: extra.queryType ?? "dense",
      filterMode: extra.filterMode ?? (Math.random() > 0.5 ? "filtered" : "unfiltered"),
      _timers: [],
      ...extra,
    };
    if (status === "benchmarking") r.progress = { stage: "queries", done: 42, total: 100 };
    if (status === "ingesting") r.progress = { stage: "upload", done: 67, total: 100 };
    store().set(r.runId, r);
    if (status !== "completed" && status !== "failed" && status !== "cancelled") nextTick(r, STATUS_FLOW.findIndex((s) => s.status === status));
    return r;
  };
  seed(6 * 60_000, "benchmarking", { datasetId: "glove-100-angular", queryType: "dense", filterMode: "unfiltered" });
  seed(2 * 60_000, "queued", { datasetId: "dbpedia-openai-100k-1536", queryType: "dense", filterMode: "unfiltered" });
  // Completed runs for export demo
  const done = seed(15 * 60_000, "completed", { datasetId: "cohere-wiki-100k-768-angular", queryType: "dense", filterMode: "unfiltered" });
  done.finishedAt = new Date(now - 11 * 60_000).toISOString();
  done.startedAt = new Date(now - 14 * 60_000).toISOString();
  const done2 = seed(20 * 60_000, "completed", { datasetId: "laion-small-clip-100k-512-angular-filters", queryType: "dense", filterMode: "filtered" });
  done2.finishedAt = new Date(now - 16 * 60_000).toISOString();
  done2.startedAt = new Date(now - 19 * 60_000).toISOString();
}

export function clearMockRuns() {
  for (const r of store().values()) r._timers?.forEach(clearTimeout);
  store().clear();
}
