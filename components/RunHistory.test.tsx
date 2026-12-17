/**
 * @vitest-environment jsdom
 */
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, within, cleanup } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { sortRuns } from "@/lib/sortRuns";
import { formatTimelineDate, formatCompactDate, formatDurationMs } from "@/lib/formatDate";
import type { RunView } from "@/lib/types";
import { RunsList } from "./RunsList";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

vi.mock("@/lib/api", async () => {
  const actual = await vi.importActual<typeof import("@/lib/api")>("@/lib/api");
  return { ...actual, fetchRuns: vi.fn(), fetchRun: vi.fn(), fetchReport: vi.fn(), fetchDataset: vi.fn(), fetchHostInfo: vi.fn(), fetchReports: vi.fn(), cancelRun: vi.fn() };
});
import { fetchRuns, fetchReport, fetchDataset } from "@/lib/api";

function mkRun(overrides: Partial<RunView> & { runId: string }): RunView {
  return {
    status: "completed",
    createdAt: new Date().toISOString(),
    ...overrides,
  } as RunView;
}

describe("sortRuns", () => {
  it("sorts newest-first by createdAt descending", () => {
    const a = mkRun({ runId: "run_a", createdAt: "2026-12-16T10:00:00Z" });
    const b = mkRun({ runId: "run_b", createdAt: "2026-12-17T10:00:00Z" });
    const c = mkRun({ runId: "run_c", createdAt: "2026-12-15T10:00:00Z" });
    expect(sortRuns([a, b, c]).map((r) => r.runId)).toEqual(["run_b", "run_a", "run_c"]);
  });
  it("tie-breaker by runId ascending stable across polling", () => {
    const ts = "2026-12-17T10:00:00Z";
    const r2 = mkRun({ runId: "run_002", createdAt: ts });
    const r1 = mkRun({ runId: "run_001", createdAt: ts });
    expect(sortRuns([r2, r1]).map((r) => r.runId)).toEqual(["run_001", "run_002"]);
    // does not mutate input
    const input = [r2, r1];
    sortRuns(input);
    expect(input[0].runId).toBe("run_002");
  });
});

describe("formatTimelineDate", () => {
  it("includes seconds and timezone with GMT offset and IANA zone", () => {
    const iso = "2026-12-17T07:38:34.000Z";
    const out = formatTimelineDate(iso);
    expect(out).toMatch(/\d{1,2}:\d{2}:\d{2} (AM|PM) GMT[+-]/);
    expect(out).toMatch(/\(.+\)/);
  });
  it("returns Not started / Unavailable for missing", () => {
    expect(formatTimelineDate(undefined, "Not started")).toBe("Not started");
    expect(formatTimelineDate(undefined, "Unavailable")).toBe("Unavailable");
    expect(formatTimelineDate(undefined)).toBe("Unavailable");
  });
  it("formatCompactDate is readable without seconds", () => {
    const out = formatCompactDate("2026-12-17T07:38:34.000Z");
    expect(out).toMatch(/\d{1,2} \w+ \d{4}, \d{1,2}:\d{2} (AM|PM)/);
    expect(out).not.toMatch(/:\d{2} (AM|PM) GMT/);
  });
  it("formatDurationMs handles null and calculates", () => {
    expect(formatDurationMs(undefined, undefined)).toBeNull();
    expect(formatDurationMs("2026-12-17T10:00:00Z", "2026-12-17T10:00:45Z")).toBe("45s");
    expect(formatDurationMs("2026-12-17T10:00:00Z", "2026-12-17T10:05:00Z")).toBe("5m");
  });
});

describe("RunsList grid and modal", () => {
  beforeEach(() => {
    vi.mocked(fetchDataset).mockResolvedValue({ id: "ds1", name: "Dataset One", vectorCount: 1, vectors: [], supportedQueryTypes: [], supportsFiltering: false, payloadFields: [], supportedQuantization: [] } as any);
  });

  it("renders responsive grid 3/2/1 newest-first and Details opens modal not inline expand", async () => {
    const old = mkRun({ runId: "run_old", createdAt: "2026-12-16T10:00:00Z", datasetId: "ds1", queryType: "dense", filterMode: "filtered", status: "completed" });
    const neu = mkRun({ runId: "run_new", createdAt: "2026-12-17T12:00:00Z", datasetId: "ds1", queryType: "dense", filterMode: "filtered", status: "queued" });
    const mid = mkRun({ runId: "run_mid", createdAt: "2026-12-17T10:00:00Z", datasetId: "ds1", queryType: "sparse", filterMode: "unfiltered", status: "failed", error: "out of memory" });
    // provide unsorted to verify sorting does not mutate but displays sorted
    vi.mocked(fetchRuns).mockResolvedValue([old, mid, neu]);

    render(<RunsList />);
    await screen.findByText(/3 runs/);
    const grid = screen.getByTestId("runs-grid");
    expect(grid.className).toContain("runs-grid");
    const cards = within(grid).getAllByTestId("run-card");
    expect(cards).toHaveLength(3);
    // newest first: neu, mid, old
    expect(cards[0].getAttribute("data-run-id")).toBe("run_new");
    expect(cards[1].getAttribute("data-run-id")).toBe("run_mid");
    expect(cards[2].getAttribute("data-run-id")).toBe("run_old");

    // no inline expand prior to Details click
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByText("Report")).toBeNull();

    // card shows Copy and Details, dataset, workload label, created compact
    expect(within(cards[0]).getByRole("button", { name: "Copy run ID" })).toBeTruthy();
    expect(within(cards[0]).getByRole("button", { name: "Details" })).toBeTruthy();
    expect(within(cards[0]).getByText(/Dataset One|ds1/)).toBeTruthy();

    // click Details opens dialog, not inline expand
    const user = userEvent.setup();
    const detailsBtn = within(cards[0]).getByRole("button", { name: "Details" });
    await user.click(detailsBtn);

    const dialog = await screen.findByRole("dialog", { name: /Run details/ });
    expect(dialog).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: /Close run details/ })).toBeTruthy();
    // timeline shows Not started for queued run with seconds+tz
    expect(within(dialog).getByText("Not started")).toBeTruthy();
    // ensure Created shows seconds+GMT
    expect(within(dialog).getAllByText(/GMT/).length).toBeGreaterThan(0);

    // Esc closes and returns focus to Details opener, preserves scroll position (no page navigation)
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(detailsBtn);
  });

  it("modal shows metric tiles only when present and Unavailable for missing values", async () => {
    const run = mkRun({
      runId: "run_completed",
      createdAt: "2026-12-17T10:00:00Z",
      startedAt: "2026-12-17T10:01:00Z",
      finishedAt: "2026-12-17T10:05:00Z",
      datasetId: "ds1",
      queryType: "dense",
      status: "completed",
    });
    vi.mocked(fetchRuns).mockResolvedValue([run]);
    vi.mocked(fetchReport).mockResolvedValue({
      runId: "run_completed",
      status: "completed",
      specVersion: "1",
      config: { datasetId: "ds1" } as any,
      resolved: { queryType: "dense", filterMode: "filtered", deploymentMode: "standalone", index: {}, query: {} },
      dataset: { id: "ds1", version: "1", checksum: "x", vectors: [{ name: "v", kind: "dense", dimensions: 128, distance: "Cosine" }] },
      startedAt: "2026-12-17T10:01:00Z",
      finishedAt: "2026-12-17T10:05:00Z",
      benchmark: { queries: 1000, errors: 10, parallel: 4, durationSeconds: 60, throughputQps: 123.4, latency: { count: 1000, meanMs: 5, p50Ms: 4, p95Ms: 8.5, p99Ms: 12, maxMs: 30 } },
      accuracy: { available: false, reason: "no ground truth" },
      resources: { qdrantPeakCpuPercent: 80, qdrantPeakMemoryBytes: 1024 * 1024 * 512 },
      timeSeries: [],
      warnings: ["disk high"],
      errors: [],
      environmentNotes: [],
      executionMode: "docker",
      qdrantVersion: "v1.13.4",
    } as any);

    const { container } = render(<RunsList />);
    await screen.findByText(/1 run/);
    const user = userEvent.setup();
    const grid2 = screen.getByTestId("runs-grid");
    await user.click(within(grid2).getByRole("button", { name: "Details" }));
    const dialog = await screen.findByRole("dialog");
    // metric tiles: QPS, p95, etc. but not fabricating missing
    expect(within(dialog).getByText("Throughput")).toBeTruthy();
    expect(within(dialog).getByText(/123\.4 QPS/)).toBeTruthy();
    expect(within(dialog).getByText("p95 latency")).toBeTruthy();
    // error rate displayed
    expect(within(dialog).getByText("Error rate")).toBeTruthy();
    expect(within(dialog).getByText("1.00%")).toBeTruthy();
    // missing storage shows Unavailable, not zero
    expect(within(dialog).getAllByText("Unavailable").length).toBeGreaterThan(0);
    // logs collapsible
    expect(within(dialog).getByRole("button", { name: /Show logs/ })).toBeTruthy();
    // close buttons visible (header × has aria-label Close run details, footer has text Close)
    expect(within(dialog).getByRole("button", { name: /Close run details/ })).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Close" })).toBeTruthy();
    // backdrop click also closes
    const overlay = screen.getByTestId("run-details-overlay");
    await user.click(overlay);
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});
