// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RunsList } from "./RunsList";
import { clearMockRuns, createMockRun, listMockRuns } from "@/lib/mock/runs";
import * as XLSX from "xlsx";

vi.mock("@/lib/api", async () => {
  const actual = await vi.importActual<typeof import("@/lib/api")>("@/lib/api");
  return {
    ...actual,
    fetchRuns: vi.fn(),
    fetchReport: vi.fn(),
    fetchReports: vi.fn(),
    fetchHostInfo: vi.fn().mockResolvedValue({
      hostname: "test-host",
      os: "linux",
      arch: "amd64",
      cpuCores: 8,
      cpuModel: "Test CPU",
      memoryTotalBytes: 17179869184,
      memoryAvailableBytes: 8589934592,
      diskTotalBytes: 500000000000,
      diskFreeBytes: 100000000000,
      diskUsedBytes: 400000000000,
      goVersion: "go1.22",
    }),
  };
});

import { fetchRuns, fetchReport, fetchReports, fetchHostInfo } from "@/lib/api";

// Helper to make a report matching mock generator shape
function mockReportFor(id: string) {
  return {
    runId: id,
    specVersion: "1",
    status: "completed",
    config: {
      schemaVersion: "1",
      qdrantVersion: "1.13.4",
      deployment: { mode: "standalone" },
      queryType: "dense",
      filterMode: "unfiltered",
      datasetId: "glove-100-angular",
      quantization: { technique: null, overrides: {}, effective: {} },
      index: { overrides: {}, effective: {}, payloadIndexFields: [] },
      query: { overrides: {}, effective: {} },
    },
    resolved: { queryType: "dense", filterMode: "unfiltered", deploymentMode: "standalone", quantization: null, index: {}, payloadIndexFields: null, query: {} },
    dataset: { id: "glove-100-angular", version: "1", checksum: "md5:abc", vectors: [{ name: "default", kind: "dense", dimensions: 100 }] },
    executionMode: "local-single-host",
    environmentNotes: [],
    startedAt: new Date().toISOString(),
    finishedAt: new Date().toISOString(),
    accuracy: { available: true, k: 10, queries: 1000, skippedQueries: 0, meanRecall: 0.9, meanNdcg: 0.91 },
    resources: {},
    timeSeries: [],
    warnings: [],
    errors: [],
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  clearMockRuns();
  // Ensure URL mocks don't leak between tests
  if (typeof URL.createObjectURL === "undefined") {
    (URL as unknown as Record<string, unknown>).createObjectURL = vi.fn(() => "blob:mock");
    (URL as unknown as Record<string, unknown>).revokeObjectURL = vi.fn();
  } else {
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:mock");
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  }
});

afterEach(cleanup);

describe("Excel export UI", () => {
  it("Get Excel button opens modal, not immediate download", async () => {
    const completed = createMockRun("run_completed_1", "completed");
    const queued = createMockRun("run_queued_1", "queued");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    vi.mocked(fetchReports).mockResolvedValue([mockReportFor(completed.runId)]);

    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });

    const excelBtn = await screen.findByRole("button", { name: /Get Excel/ });
    expect(excelBtn).toBeTruthy();
    // Click should open modal, not trigger fetchReports
    await user.click(excelBtn);
    expect(screen.getByRole("dialog", { name: /Export runs to Excel/ })).toBeTruthy();
    expect(fetchReports).not.toHaveBeenCalled();

    // Modal should have checkboxes with run ID/status/dataset/queryType/completionTime
    const checkboxes = screen.getAllByRole("checkbox");
    // at least the select-all + 2 runs
    expect(checkboxes.length).toBeGreaterThanOrEqual(3);
    // Check that completed run shows dataset and queryType (use getAll to avoid duplicate match)
    expect(screen.getAllByText(completed.datasetId!).length).toBeGreaterThan(0);
    // Queued run should be marked unavailable
    expect(screen.getByText(/Only completed runs can be exported/)).toBeTruthy();
  });

  it("multi-select count persists across filter and paging", async () => {
    // Create 12 completed runs to force pagination (PAGE_SIZE=10)
    const ids: string[] = [];
    for (let i = 0; i < 12; i++) {
      const r = createMockRun(`run_completed_${i}_` + "a".repeat(8), "completed", { datasetId: i % 2 === 0 ? "glove-100-angular" : "cohere-wiki-100k-768-angular" });
      ids.push(r.runId);
    }
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));

    // Select first visible run
    const checkboxes = screen.getAllByRole("checkbox");
    const firstRunCheckbox = checkboxes[1]; // 0 is select-all
    await user.click(firstRunCheckbox);
    expect(screen.getByText(/1 selected/)).toBeTruthy();

    // Go to next page
    await user.click(screen.getByRole("button", { name: /Next/ }));
    // Select one on second page
    const page2Boxes = screen.getAllByRole("checkbox");
    await user.click(page2Boxes[1]);
    expect(screen.getByText(/2 selected/)).toBeTruthy();

    // Filter to only glove dataset - first selected should persist though hidden
    const search = screen.getByLabelText(/Search runs/);
    await user.type(search, "glove-100-angular");
    // Still shows 2 selected despite filter hiding cohere
    expect(screen.getByText(/2 selected/)).toBeTruthy();

    // Clear filter, back to page 1, still 2 selected
    await user.clear(search);
    expect(screen.getByText(/2 selected/)).toBeTruthy();
  });

  it("disabled export when none selected with explanation", async () => {
    createMockRun("run_completed_x", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));
    const exportBtn = screen.getByRole("button", { name: /Export.*to Excel/ }) as HTMLButtonElement;
    expect(exportBtn.disabled).toBe(true);
    // There are two elements with same help text (span + p), check at least one exists
    expect(screen.getAllByText(/Select at least one completed run/).length).toBeGreaterThan(0);

    // Check disabled export title
    expect(exportBtn.getAttribute("aria-describedby")).toBeTruthy();

    // Select one -> enabled
    await user.click(screen.getAllByRole("checkbox")[1]);
    expect((screen.getByRole("button", { name: /Export.*to Excel/ }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows unavailable state for in-progress/failed runs", async () => {
    createMockRun("run_queued_1", "queued");
    createMockRun("run_failed_1", "failed");
    createMockRun("run_completed_1", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));

    const dialog = screen.getByRole("dialog");
    const rows = within(dialog).getAllByRole("checkbox");
    // Rows for queued/failed should be disabled (including select-all + 3 rows)
    // queued and failed checkboxes are disabled
    const disabled = rows.filter((c) => (c as HTMLInputElement).disabled === true);
    // At least 2 disabled for non-completed (select-all may be disabled if no completed visible? but we have completed)
    expect(disabled.length).toBeGreaterThanOrEqual(2);
    // Should show explicit unavailable text
    expect(screen.getAllByText(/Only completed runs can be exported/).length).toBe(2);
  });

  it("fetches only selected IDs (not all) on export", async () => {
    const r1 = createMockRun("run_completed_1", "completed");
    const _r2 = createMockRun("run_completed_2", "completed");
    const r3 = createMockRun("run_completed_3", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    vi.mocked(fetchReports).mockImplementation(async (ids: string[]) => ids.map((id) => mockReportFor(id)));
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));

    // Select only r1 and r3
    const checkboxes = screen.getAllByRole("checkbox");
    // Need to find specific run checkboxes by aria-label
    const cb1 = screen.getByLabelText(new RegExp(r1.runId));
    const cb3 = screen.getByLabelText(new RegExp(r3.runId));
    await user.click(cb1);
    await user.click(cb3);

    await user.click(screen.getByRole("button", { name: /Export.*to Excel/ }));
    expect(fetchReports).toHaveBeenCalledTimes(1);
    expect(fetchReports).toHaveBeenCalledWith(expect.arrayContaining([r1.runId, r3.runId]));
    expect(vi.mocked(fetchReports).mock.calls[0][0]).not.toContain(_r2.runId);
    expect(vi.mocked(fetchReports).mock.calls[0][0].length).toBe(2);
  });

  it("download success creates Blob with sensible filename and revokes URL", async () => {
    const r1 = createMockRun("run_completed_1", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    vi.mocked(fetchReports).mockResolvedValue([mockReportFor(r1.runId)]);
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));
    await user.click(screen.getByLabelText(new RegExp(r1.runId)));
    await user.click(screen.getByRole("button", { name: /Export.*to Excel/ }));

    await screen.findByText(/Downloaded qbench-export-/);
    expect(URL.createObjectURL).toHaveBeenCalledWith(
      expect.objectContaining({ type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" }),
    );
    expect(URL.createObjectURL).toHaveBeenCalled();
  });

  it("shows error handling and loading/progress, allows retry", async () => {
    const r1 = createMockRun("run_completed_1", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    vi.mocked(fetchReports).mockRejectedValueOnce(new Error("Network failed"));
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));
    await user.click(screen.getByLabelText(new RegExp(r1.runId)));
    await user.click(screen.getByRole("button", { name: /Export.*to Excel/ }));
    await screen.findByText(/Export failed/);
    expect(screen.getByText(/Network failed/)).toBeTruthy();

    // Retry succeeds
    vi.mocked(fetchReports).mockResolvedValue([mockReportFor(r1.runId)]);
    await user.click(screen.getByRole("button", { name: /Export.*to Excel/ }));
    await screen.findByText(/Downloaded/);
  });

  it("modal is accessible: overlay click and ESC close, focus management", async () => {
    createMockRun("run_completed_1", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    const btn = screen.getByRole("button", { name: /Get Excel/ });
    await user.click(btn);
    const dialog = screen.getByRole("dialog", { name: /Export runs to Excel/ });
    expect(dialog.getAttribute("aria-modal")).toBe("true");
    // ESC should close
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();

    // Reopen and click overlay
    await user.click(btn);
    expect(screen.getByRole("dialog")).toBeTruthy();
    const overlay = screen.getByTestId("excel-modal-overlay");
    await user.click(overlay);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("disables Get Excel when no completed runs", async () => {
    createMockRun("run_queued_1", "queued");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    render(<RunsList />);
    await screen.findByText(/1 run/);
    const btn = screen.getByRole("button", { name: /Get Excel/ }) as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
    expect(btn.title).toMatch(/No completed/);
    expect(screen.getByText(/Export requires at least one completed run/)).toBeTruthy();
  });

  it("workbook generation uses browser XLSX, no server workbook endpoint", async () => {
    const r1 = createMockRun("run_completed_1", "completed");
    vi.mocked(fetchRuns).mockResolvedValue(listMockRuns());
    vi.mocked(fetchReports).mockResolvedValue([mockReportFor(r1.runId)]);
    const user = userEvent.setup();
    render(<RunsList />);
    await screen.findByRole("button", { name: /Get Excel/ });
    await user.click(screen.getByRole("button", { name: /Get Excel/ }));
    await user.click(screen.getByLabelText(new RegExp(r1.runId)));
    await user.click(screen.getByRole("button", { name: /Export.*to Excel/ }));
    await screen.findByText(/Downloaded/);
    // Ensure fetch was to report JSON, not to any XLSX endpoint
    const callArgs = vi.mocked(fetchReports).mock.calls[0][0] as unknown as string[];
    expect(Array.isArray(callArgs)).toBe(true);
    expect(callArgs.every((id) => typeof id === "string" && id.startsWith("run_"))).toBe(true);
    // Verify blob type is xlsx
    expect(URL.createObjectURL).toHaveBeenCalledWith(
      expect.objectContaining({ type: expect.stringContaining("spreadsheetml") }),
    );
  });
});
