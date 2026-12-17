// @vitest-environment jsdom
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { emptyDraft, isDatasetCompatible } from "@/lib/config";
import { pollTiming } from "@/lib/datasetStatus";
import { mockDatasets, mockSchema } from "@/lib/mock/data";
import type {
  BenchmarkSchema,
  CapacityEstimate,
  Dataset,
  DatasetLocalStatus,
  RunPayload,
  RunResponse,
} from "@/lib/types";
import { Wizard } from "./Wizard";

/** Host state as the service would report it; datasets not listed are ready. */
let server: Record<string, DatasetLocalStatus> = {};
let schema: BenchmarkSchema = mockSchema;
const local = (id: string): DatasetLocalStatus => server[id] ?? { status: "ready", verifiedAt: "2026-01-01T00:00:00Z" };
const view = (d: Dataset): Dataset => ({ ...d, downloadSizeBytes: 1000, local: local(d.id) });

const fetchDataset = vi.fn(async (id: string) => view(mockDatasets.find((d) => d.id === id)!));
const startDatasetDownload = vi.fn(async (id: string) => {
  const current = local(id).status;
  if (current !== "ready" && current !== "downloading") {
    server[id] = { status: "downloading", phase: "downloading", bytesDownloaded: 0, totalBytes: 1000 };
  }
  return view(mockDatasets.find((d) => d.id === id)!);
});
const estimate: CapacityEstimate = {
  source: "estimator",
  total: { cpuCores: 2, ramBytes: 1024 ** 3, diskBytes: 1024 ** 3 },
  assumptions: [],
  limitations: [],
};
const estimateCapacity = vi.fn(async (_payload: RunPayload) => estimate);
const submitRun = vi.fn(async (_payload: RunPayload): Promise<RunResponse> => ({ runId: "run_test", status: "queued" }));

vi.mock("@/lib/api", async () => ({
  ...(await vi.importActual<typeof import("@/lib/api")>("@/lib/api")),
  IS_MOCK: false,
  fetchSchema: async () => schema,
  fetchDatasets: async (queryType: string, filtering: string) =>
    mockDatasets.filter((d) => isDatasetCompatible(d, queryType as never, filtering as never)).map(view),
  fetchDataset: (id: string) => fetchDataset(id),
  startDatasetDownload: (id: string) => startDatasetDownload(id),
  estimateCapacity: (payload: RunPayload) => estimateCapacity(payload),
  submitRun: (payload: RunPayload) => submitRun(payload),
}));

type User = ReturnType<typeof userEvent.setup>;
const DEEP = "deep-image-96-angular";
const deep = mockDatasets.find((d) => d.id === DEEP)!;

const stepHeading = () => screen.getByRole("heading", { level: 2 }).textContent ?? "";
const continueButton = () => screen.getByRole<HTMLButtonElement>("button", { name: "Continue" });
const runButton = () => screen.getByRole<HTMLButtonElement>("button", { name: /Run benchmark/ });
const row = (name: string) => screen.getByRole("listitem", { name });
const liveRegion = () =>
  within(screen.getByRole("region", { name: "Availability on the benchmark host" })).getByRole("status");
const progress = (name: string) => within(row(name)).queryByRole("progressbar");

async function toDatasetStep(): Promise<User> {
  const user = userEvent.setup();
  render(<Wizard />);
  await screen.findByText("Where should the benchmark run?");
  await user.click(screen.getByRole("radio", { name: /^Standalone/ }));
  await user.click(continueButton());
  await user.click(screen.getByRole("radio", { name: /^Dense/ }));
  await user.click(continueButton());
  await user.click(screen.getByRole("radio", { name: /^Non-filtered/ }));
  await user.click(continueButton());
  await screen.findByRole("region", { name: "Availability on the benchmark host" });
  return user;
}

async function selectDataset(user: User, name: string) {
  await user.click(screen.getByRole("combobox", { name: "Dataset" }));
  await user.click(screen.getByRole("option", { name: new RegExp(name) }));
}

beforeEach(() => {
  server = {};
  schema = mockSchema;
  pollTiming.intervalMs = 20;
  pollTiming.maxBackoffMs = 80;
  localStorage.clear();
  fetchDataset.mockClear();
  startDatasetDownload.mockClear();
  estimateCapacity.mockClear();
  submitRun.mockClear();
});

afterEach(() => {
  cleanup();
  pollTiming.intervalMs = 1500;
  pollTiming.maxBackoffMs = 15000;
});

describe("dataset availability", () => {
  it("shows each dataset's host status and never starts a download on its own", async () => {
    server = {
      [DEEP]: { status: "not_downloaded", totalBytes: 1000 },
      "dbpedia-openai-100k-1536": { status: "failed", error: "checksum mismatch" },
      "h-and-m-2048-angular-filters": { status: "not_downloaded", error: "connection reset" },
      "random-range-100-angular-filters": { status: "downloading", phase: "verifying", bytesDownloaded: 1000, totalBytes: 1000 },
    };
    const user = await toDatasetStep();

    expect(within(row("glove-100-angular")).getByText("Ready")).toBeTruthy();
    expect(within(row("glove-100-angular")).queryByRole("button")).toBeNull();
    expect(within(row(DEEP)).getByText("Not downloaded")).toBeTruthy();
    expect(within(row(DEEP)).getByRole("button", { name: `Download: ${DEEP}` })).toBeTruthy();
    const failed = row("dbpedia-openai-100K-1536-angular");
    expect(within(failed).getByText("Failed")).toBeTruthy();
    expect(within(failed).getByText(/checksum mismatch/)).toBeTruthy();
    expect(within(failed).getByRole("button", { name: /^Retry download/ })).toBeTruthy();
    expect(within(row("h-and-m-2048-angular-filters")).getByRole("button", { name: /^Resume download/ })).toBeTruthy();
    const verifying = row("random-range-100-angular-filters");
    expect(within(verifying).getByText("Verifying checksum")).toBeTruthy();
    expect(within(verifying).getByRole("progressbar").hasAttribute("value")).toBe(false);

    await user.click(screen.getByRole("combobox", { name: "Dataset" }));
    const option = screen.getByRole("option", { name: new RegExp(DEEP) });
    expect(option.getAttribute("aria-disabled")).toBe("true");
    await user.click(option);
    expect(screen.queryByLabelText("Selected dataset details")).toBeNull();
    expect(startDatasetDownload).not.toHaveBeenCalled();
  });

  it("downloads on request, shows real byte progress through verification, then allows selection", async () => {
    server = { [DEEP]: { status: "not_downloaded", totalBytes: 1000 } };
    const user = await toDatasetStep();

    await user.click(screen.getByRole("button", { name: `Download: ${DEEP}` }));
    expect(startDatasetDownload).toHaveBeenCalledWith(DEEP);
    await waitFor(() => expect(progress(DEEP)?.getAttribute("value")).toBe("0"));
    expect(within(row(DEEP)).queryByRole("button")).toBeNull();

    act(() => {
      server[DEEP] = { status: "downloading", phase: "downloading", bytesDownloaded: 500, totalBytes: 1000 };
    });
    await waitFor(() => expect(progress(DEEP)?.getAttribute("value")).toBe("50"));
    expect(within(row(DEEP)).getByText("500 B of 1000 B (50%)")).toBeTruthy();
    await waitFor(() => expect(liveRegion().textContent).toContain(`${DEEP}: 50% downloaded.`));

    act(() => {
      server[DEEP] = { status: "downloading", phase: "verifying", bytesDownloaded: 1000, totalBytes: 1000 };
    });
    await waitFor(() => expect(within(row(DEEP)).getByText("Verifying checksum")).toBeTruthy());
    expect(progress(DEEP)!.hasAttribute("value")).toBe(false);

    act(() => {
      server[DEEP] = { status: "ready", verifiedAt: "2026-02-01T00:00:00Z" };
    });
    await waitFor(() => expect(within(row(DEEP)).getByText("Ready")).toBeTruthy());
    expect(progress(DEEP)).toBeNull();
    await waitFor(() => expect(liveRegion().textContent).toContain("ready to select"));

    await selectDataset(user, DEEP);
    expect(continueButton().disabled).toBe(false);
    await user.click(continueButton());
    expect(stepHeading()).toContain("Quantization");
    expect(startDatasetDownload).toHaveBeenCalledTimes(1);
  });

  it("shows an indeterminate indicator when the service reports no total", async () => {
    server = { [DEEP]: { status: "downloading", phase: "downloading", bytesDownloaded: 2048 } };
    await toDatasetStep();
    expect(progress(DEEP)!.hasAttribute("value")).toBe(false);
    expect(within(row(DEEP)).getByText("2 KiB downloaded")).toBeTruthy();
    expect(within(row(DEEP)).queryByText(/%/)).toBeNull();
  });

  it("prevents duplicate download submissions while a request is in flight", async () => {
    server = { [DEEP]: { status: "not_downloaded" } };
    let release!: () => void;
    startDatasetDownload.mockImplementationOnce(
      (id) =>
        new Promise((resolve) => {
          release = () => {
            server[id] = { status: "downloading", phase: "downloading", bytesDownloaded: 0, totalBytes: 1000 };
            resolve(view(deep));
          };
        }),
    );
    const user = await toDatasetStep();
    const button = within(row(DEEP)).getByRole<HTMLButtonElement>("button", { name: `Download: ${DEEP}` });
    await user.click(button);
    expect(button.disabled).toBe(true);
    expect(button.textContent).toBe("Starting…");
    await user.click(button);
    button.click();
    expect(startDatasetDownload).toHaveBeenCalledTimes(1);
    await act(async () => release());
    await waitFor(() => expect(progress(DEEP)).not.toBeNull());
    expect(startDatasetDownload).toHaveBeenCalledTimes(1);
  });

  it("surfaces a failed verification and retries on request", async () => {
    server = { [DEEP]: { status: "not_downloaded" } };
    const user = await toDatasetStep();
    await user.click(screen.getByRole("button", { name: `Download: ${DEEP}` }));
    await waitFor(() => expect(progress(DEEP)).not.toBeNull());

    act(() => {
      server[DEEP] = { status: "failed", error: "checksum mismatch" };
    });
    await waitFor(() => expect(within(row(DEEP)).getByText("Download failed: checksum mismatch")).toBeTruthy());
    await waitFor(() => expect(liveRegion().textContent).toContain("download failed"));

    await user.click(within(row(DEEP)).getByRole("button", { name: `Retry download: ${DEEP}` }));
    expect(startDatasetDownload).toHaveBeenCalledTimes(2);
    act(() => {
      server[DEEP] = { status: "ready" };
    });
    await waitFor(() => expect(within(row(DEEP)).getByText("Ready")).toBeTruthy());
  });

  it("keeps the configuration and offers a retry when the download request itself fails", async () => {
    server = { [DEEP]: { status: "not_downloaded" } };
    startDatasetDownload.mockRejectedValueOnce(new ApiError("Benchmark service unreachable.", 0));
    const user = await toDatasetStep();
    await user.click(screen.getByRole("button", { name: `Download: ${DEEP}` }));
    expect(await within(row(DEEP)).findByRole("alert")).toBeTruthy();
    expect(within(row(DEEP)).getByText(/Benchmark service unreachable/)).toBeTruthy();
    expect(stepHeading()).toContain("Dataset");

    await user.click(within(row(DEEP)).getByRole("button", { name: `Retry download: ${DEEP}` }));
    await waitFor(() => expect(progress(DEEP)).not.toBeNull());
    expect(within(row(DEEP)).queryByRole("alert")).toBeNull();
  });

  it("reconnects to a download already in progress when the step is opened", async () => {
    server = { [DEEP]: { status: "downloading", phase: "downloading", bytesDownloaded: 300, totalBytes: 1000 } };
    await toDatasetStep();
    expect(progress(DEEP)!.getAttribute("value")).toBe("30");
    act(() => {
      server[DEEP] = { status: "ready" };
    });
    await waitFor(() => expect(within(row(DEEP)).getByText("Ready")).toBeTruthy());
    expect(startDatasetDownload).not.toHaveBeenCalled();
  });
});

describe("run gating", () => {
  function persistReviewDraft(dataset: Dataset) {
    const draft = { ...emptyDraft(), deploymentMode: "standalone", queryType: "dense", filterMode: "unfiltered", dataset };
    localStorage.setItem(
      "q-bench:draft",
      JSON.stringify({
        schemaVersion: mockSchema.schemaVersion,
        draft,
        currentStep: "review",
        visited: ["deployment", "queryType", "filtering", "dataset", "quantization", "index", "review"],
      }),
    );
  }

  it("re-checks the selected dataset after reload and keeps Run disabled until it is verified", async () => {
    persistReviewDraft(deep);
    server = { [DEEP]: { status: "downloading", phase: "downloading", bytesDownloaded: 100, totalBytes: 1000 } };
    const user = userEvent.setup();
    render(<Wizard />);
    await screen.findByText(/still being prepared/);
    expect(stepHeading()).toContain("Query configuration & review");
    expect(fetchDataset).toHaveBeenCalledWith(DEEP);
    expect(runButton().disabled).toBe(true);
    expect(screen.queryByRole("button", { name: /Calculate capacity/ })).toBeNull();

    act(() => {
      server[DEEP] = { status: "failed", error: "disk full" };
    });
    await screen.findByText(/failed to download or verify: disk full/);
    expect(runButton().disabled).toBe(true);

    act(() => {
      server[DEEP] = { status: "ready" };
    });
    await user.click(screen.getByRole("button", { name: /Step 4 · Dataset/ }));
    await waitFor(() => expect(within(row(DEEP)).getByText("Ready")).toBeTruthy());
    expect(screen.getByRole<HTMLInputElement>("combobox", { name: "Dataset" }).value).toBe(DEEP);
    expect(continueButton().disabled).toBe(false);
  });

  it("enables Run once the selected dataset is ready, without a capacity check while estimation is disabled", async () => {
    persistReviewDraft(deep);
    server = { [DEEP]: { status: "not_downloaded" } };
    const user = userEvent.setup();
    render(<Wizard />);
    await screen.findByText(/is not downloaded on the benchmark host/);
    expect(runButton().disabled).toBe(true);

    server[DEEP] = { status: "ready" };
    await user.click(screen.getByRole("button", { name: /Step 4 · Dataset/ }));
    await waitFor(() => expect(continueButton().disabled).toBe(false));
    await user.click(screen.getByRole("button", { name: /^Query configuration & review/ }));
    expect(screen.queryByRole("region", { name: "Capacity check" })).toBeNull();
    expect(runButton().disabled).toBe(false);

    await user.click(runButton());
    await screen.findByRole("heading", { name: "Benchmark run submitted" });
    expect(submitRun).toHaveBeenCalledTimes(1);
    expect(submitRun.mock.calls[0][0]).toMatchObject({ datasetId: DEEP, deployment: { mode: "standalone" } });
    expect(estimateCapacity).not.toHaveBeenCalled();
  });
});

describe("schema-driven availability", () => {
  it("shows options the service marks unavailable with its reason and prevents selecting them", async () => {
    schema = {
      ...mockSchema,
      deploymentModes: mockSchema.deploymentModes.map((m) =>
        m.id === "cluster" ? { ...m, available: false, unavailableReason: "Cluster provisioning is not implemented yet." } : m,
      ),
      queryTypes: mockSchema.queryTypes.map((q) =>
        q.id === "dense" ? q : { ...q, available: false, unavailableReason: `No ${q.id} execution in this service.` },
      ),
    };
    const user = userEvent.setup();
    render(<Wizard />);
    await screen.findByText("Where should the benchmark run?");
    const cluster = screen.getByRole<HTMLInputElement>("radio", { name: /^Cluster/ });
    expect(cluster.disabled).toBe(true);
    expect(screen.getByText("Cluster provisioning is not implemented yet.")).toBeTruthy();

    await user.click(screen.getByRole("radio", { name: /^Standalone/ }));
    await user.click(continueButton());
    expect(screen.getByRole<HTMLInputElement>("radio", { name: /^Sparse/ }).disabled).toBe(true);
    expect(screen.getByRole<HTMLInputElement>("radio", { name: /^Hybrid/ }).disabled).toBe(true);
    expect(screen.getByText("No hybrid execution in this service.")).toBeTruthy();
    expect(screen.getByRole<HTMLInputElement>("radio", { name: /^Dense/ }).disabled).toBe(false);
  });
});
