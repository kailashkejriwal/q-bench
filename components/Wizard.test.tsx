// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { isDatasetCompatible } from "@/lib/config";
import { mockDatasets, mockSchema } from "@/lib/mock/data";
import { ApiError } from "@/lib/api";
import type { CapacityEstimate, RunPayload, RunResponse } from "@/lib/types";
import { Wizard } from "./Wizard";

const GiB = 1024 ** 3;
const realEstimate: CapacityEstimate = {
  source: "estimator",
  estimatorVersion: "test-1",
  total: { cpuCores: 4, ramBytes: 8 * GiB, diskBytes: 50 * GiB },
  assumptions: ["Assumes float32 vectors."],
  limitations: ["CPU excludes ingestion load."],
};

const submitRun = vi.fn(async (_payload: RunPayload): Promise<RunResponse> => ({ runId: "run_test", status: "queued" }));
const estimateCapacity = vi.fn(async (_payload: RunPayload): Promise<CapacityEstimate> => realEstimate);

vi.mock("@/lib/api", async () => ({
  ...(await vi.importActual<typeof import("@/lib/api")>("@/lib/api")),
  IS_MOCK: false,
  CAPACITY_ESTIMATION_ENABLED: true,
  fetchSchema: async () => mockSchema,
  fetchDatasets: async (queryType: string, filtering: string) =>
    mockDatasets
      .filter((d) => isDatasetCompatible(d, queryType as never, filtering as never))
      .map((d) => ({ ...d, local: { status: "ready" } })),
  fetchDataset: async (id: string) => ({ ...mockDatasets.find((d) => d.id === id)!, local: { status: "ready" } }),
  submitRun: (payload: RunPayload) => submitRun(payload),
  estimateCapacity: (payload: RunPayload) => estimateCapacity(payload),
}));

type User = ReturnType<typeof userEvent.setup>;

const stepHeading = () => screen.getByRole("heading", { level: 2 }).textContent ?? "";
const continueButton = () => screen.getByRole<HTMLButtonElement>("button", { name: "Continue" });
const back = (user: User) => user.click(screen.getByRole("button", { name: "Back" }));
const next = (user: User) => user.click(continueButton());
const shards = () => screen.getByLabelText<HTMLInputElement>("Number of shards");
const replicas = () => screen.getByLabelText<HTMLInputElement>("Replicas per shard");
const summaryRow = (label: string) => {
  const rows = Array.from(document.querySelectorAll(".summary-row"));
  const row = rows.find((r) => r.querySelector("dt")?.textContent?.startsWith(label));
  if (!row) throw new Error(`No summary row labelled "${label}"`);
  return row.textContent ?? "";
};

async function renderWizard() {
  const user = userEvent.setup();
  render(<Wizard />);
  await screen.findByText("Where should the benchmark run?");
  return user;
}

async function chooseMode(user: User, mode: "Standalone" | "Cluster") {
  await user.click(screen.getByRole("radio", { name: new RegExp(`^${mode}`) }));
}

async function enterTopology(user: User, shardValue: string, replicaValue: string) {
  await user.clear(shards());
  if (shardValue) await user.type(shards(), shardValue);
  await user.clear(replicas());
  if (replicaValue) await user.type(replicas(), replicaValue);
}

/** From the Query type step, completes the existing workload steps and lands on review. */
async function completeWorkloadToReview(user: User) {
  await user.click(screen.getByRole("radio", { name: /^Dense/ }));
  await next(user);
  await user.click(screen.getByRole("radio", { name: /^Non-filtered/ }));
  await next(user);
  await user.click(await screen.findByRole("combobox", { name: "Dataset" }));
  await user.click(screen.getByRole("option", { name: /glove-100-angular/ }));
  await next(user);
  await next(user);
  await next(user);
  expect(stepHeading()).toContain("Query configuration & review");
}

const runButton = () => screen.getByRole<HTMLButtonElement>("button", { name: /Run benchmark|Retry run|Starting run/ });
const calculateButton = () =>
  screen.getByRole<HTMLButtonElement>("button", {
    name: /Calculate capacity|Calculating capacity|Recalculate capacity|Retry capacity calculation/,
  });
const confirmBox = () =>
  screen.queryByRole<HTMLInputElement>("checkbox", {
    name: "I have checked that the target machine has at least these resources.",
  });

async function calculate(user: User) {
  await user.click(calculateButton());
  await screen.findByText("Estimated total requirements");
}

async function calculateAndConfirm(user: User) {
  await calculate(user);
  await user.click(confirmBox()!);
}

beforeEach(() => {
  localStorage.clear();
  submitRun.mockReset();
  submitRun.mockImplementation(async () => ({ runId: "run_test", status: "queued" }));
  estimateCapacity.mockReset();
  estimateCapacity.mockImplementation(async () => realEstimate);
});

afterEach(cleanup);

describe("deployment mode step", () => {
  it("is the first step and blocks Continue until a mode is selected", async () => {
    const user = await renderWizard();
    expect(stepHeading()).toContain("Step 1 of 7");
    expect(stepHeading()).toContain("Deployment mode");
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText("Select a deployment mode to continue.")).toBeTruthy();

    await chooseMode(user, "Standalone");
    expect(continueButton().disabled).toBe(false);
  });
});

describe("standalone path", () => {
  it("skips cluster topology, goes straight to Query type, and Back preserves the selection", async () => {
    const user = await renderWizard();
    await chooseMode(user, "Standalone");
    await next(user);

    expect(stepHeading()).toContain("Step 2 of 7");
    expect(stepHeading()).toContain("Query type");
    expect(screen.queryByRole("button", { name: /Cluster topology/ })).toBeNull();

    await back(user);
    expect(stepHeading()).toContain("Deployment mode");
    expect((screen.getByRole("radio", { name: /^Standalone/ }) as HTMLInputElement).checked).toBe(true);
  });
});

describe("cluster path", () => {
  it("shows the topology step, requires valid positive integers, and keeps values across Back", async () => {
    const user = await renderWizard();
    await chooseMode(user, "Cluster");
    expect(screen.getByRole("button", { name: /Cluster topology/ })).toBeTruthy();
    await next(user);

    expect(stepHeading()).toContain("Step 2 of 8");
    expect(stepHeading()).toContain("Cluster topology");
    expect(shards().value).toBe("");
    expect(replicas().value).toBe("");
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText("Enter valid shard and replica values to continue.")).toBeTruthy();

    for (const bad of ["0", "-2", "1.5", "abc"]) {
      await enterTopology(user, bad, "2");
      expect(screen.getByText("Number of shards must be a positive whole number.")).toBeTruthy();
      expect(continueButton().disabled).toBe(true);
    }

    await enterTopology(user, "4", "");
    expect(continueButton().disabled).toBe(true);

    await enterTopology(user, "4", "2");
    expect(continueButton().disabled).toBe(false);
    await next(user);
    expect(stepHeading()).toContain("Step 3 of 8");
    expect(stepHeading()).toContain("Query type");

    await back(user);
    expect(stepHeading()).toContain("Cluster topology");
    expect(shards().value).toBe("4");
    expect(replicas().value).toBe("2");

    await back(user);
    expect(stepHeading()).toContain("Deployment mode");
    expect((screen.getByRole("radio", { name: /^Cluster/ }) as HTMLInputElement).checked).toBe(true);
  });
});

describe("switching modes", () => {
  it("clears invalid topology on switch to standalone and restores only valid values on switch back", async () => {
    const user = await renderWizard();
    await chooseMode(user, "Cluster");
    await next(user);
    await enterTopology(user, "4", "0");
    await back(user);

    await chooseMode(user, "Standalone");
    expect(screen.getByText("Replicas per shard (0) was cleared because it isn't a valid value.")).toBeTruthy();
    expect(stepHeading()).toContain("Step 1 of 7");
    await next(user);
    expect(stepHeading()).toContain("Query type");
    await back(user);

    await chooseMode(user, "Cluster");
    expect(stepHeading()).toContain("Step 1 of 8");
    await next(user);
    expect(shards().value).toBe("4");
    expect(replicas().value).toBe("");
    expect(continueButton().disabled).toBe(true);
  });

  it("does not leak previously entered cluster topology into a standalone run", async () => {
    const user = await renderWizard();
    await chooseMode(user, "Cluster");
    await next(user);
    await enterTopology(user, "6", "3");
    await back(user);
    await chooseMode(user, "Standalone");
    await next(user);
    await completeWorkloadToReview(user);

    expect(summaryRow("Mode")).toContain("Standalone");
    expect(screen.queryByText(/Number of shards/)).toBeNull();
    expect(screen.queryByText(/Replicas per shard/)).toBeNull();

    await calculateAndConfirm(user);
    expect(estimateCapacity.mock.calls[0][0].deployment).toEqual({ mode: "standalone" });
    await user.click(screen.getByRole("button", { name: "Run benchmark" }));
    await screen.findByText("Benchmark run submitted");
    const payload = submitRun.mock.calls[0][0];
    expect(payload.deployment).toEqual({ mode: "standalone" });
    expect(JSON.stringify(payload)).not.toMatch(/shard_number|replication_factor/);
  });
});

describe("review and submission", () => {
  it("summarizes and submits cluster topology alongside the existing workload config", async () => {
    const user = await renderWizard();
    await chooseMode(user, "Cluster");
    await next(user);
    await enterTopology(user, "6", "2");
    await next(user);
    await completeWorkloadToReview(user);

    expect(summaryRow("Mode")).toContain("Cluster");
    expect(summaryRow("Number of shards")).toContain("6");
    expect(summaryRow("Number of shards")).toContain("shard_number");
    expect(summaryRow("Replicas per shard")).toContain("2");
    expect(summaryRow("Replicas per shard")).toContain("replication_factor");
    expect(summaryRow("Dataset")).toContain("glove-100-angular");

    await calculateAndConfirm(user);
    expect(estimateCapacity.mock.calls[0][0].deployment).toEqual({
      mode: "cluster",
      shard_number: 6,
      replication_factor: 2,
    });
    await user.click(screen.getByRole("button", { name: "Run benchmark" }));
    await screen.findByText("Benchmark run submitted");
    expect(submitRun).toHaveBeenCalledTimes(1);
    const payload = submitRun.mock.calls[0][0];
    expect(payload).toMatchObject({
      deployment: { mode: "cluster", shard_number: 6, replication_factor: 2 },
      queryType: "dense",
      filterMode: "unfiltered",
      datasetId: "glove-100-angular",
      quantization: { technique: null },
    });
  });
});

describe("capacity gate", () => {
  async function toReview() {
    const user = await renderWizard();
    await chooseMode(user, "Standalone");
    await next(user);
    await completeWorkloadToReview(user);
    return user;
  }

  function deferred<T>() {
    let resolve!: (v: T) => void;
    let reject!: (e: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }

  it("keeps Run disabled until an estimate succeeds, with confirmation unchecked by default", async () => {
    const user = await toReview();
    expect(runButton().disabled).toBe(true);
    expect(screen.getByText(/Calculate capacity and confirm/)).toBeTruthy();
    expect(confirmBox()).toBeNull();

    await calculate(user);
    expect(confirmBox()!.checked).toBe(false);
    expect(runButton().disabled).toBe(true);

    await user.click(confirmBox()!);
    expect(runButton().disabled).toBe(false);

    await user.click(confirmBox()!);
    expect(runButton().disabled).toBe(true);
  });

  it("shows CPU, RAM, and disk estimates with units, assumptions, and limitations", async () => {
    const user = await toReview();
    await calculate(user);

    expect(summaryRow("Estimated CPU")).toContain("4 vCPU");
    expect(summaryRow("Estimated RAM")).toContain("8 GiB");
    expect(summaryRow("Estimated disk")).toContain("50 GiB");
    expect(screen.getByText("Assumes float32 vectors.")).toBeTruthy();
    expect(screen.getByText("CPU excludes ingestion load.")).toBeTruthy();
    expect(screen.queryByText(/Mock estimate/)).toBeNull();
    expect(estimateCapacity).toHaveBeenCalledTimes(1);
  });

  it("labels mock estimator responses as not real", async () => {
    estimateCapacity.mockImplementation(async () => ({ ...realEstimate, source: "mock" }));
    const user = await toReview();
    await calculate(user);
    expect(screen.getByText(/Mock estimate — not a real capacity calculation/)).toBeTruthy();
    expect(screen.getByText(/Production capacity estimation is unavailable/)).toBeTruthy();
  });

  it("disables duplicate calculations and form edits while pending", async () => {
    const pending = deferred<CapacityEstimate>();
    estimateCapacity.mockImplementation(() => pending.promise);
    const user = await toReview();

    await user.click(calculateButton());
    expect(calculateButton().disabled).toBe(true);
    expect(calculateButton().textContent).toContain("Calculating capacity");
    expect(screen.getByLabelText("top_k").matches(":disabled")).toBe(true);
    expect(runButton().disabled).toBe(true);
    await user.click(calculateButton());
    expect(estimateCapacity).toHaveBeenCalledTimes(1);

    pending.resolve(realEstimate);
    await screen.findByText("Estimated total requirements");
    expect(screen.getByLabelText("top_k").matches(":disabled")).toBe(false);
  });

  it("surfaces estimator failures, keeps inputs, and allows retry", async () => {
    estimateCapacity.mockRejectedValueOnce(new ApiError("Estimator timed out.", 503));
    const user = await toReview();
    await user.type(screen.getByLabelText("top_k"), "25");

    await user.click(calculateButton());
    await screen.findByText("Capacity couldn't be calculated.");
    expect(screen.getByText(/Estimator timed out\./)).toBeTruthy();
    expect(screen.getByLabelText<HTMLInputElement>("top_k").value).toBe("25");
    expect(runButton().disabled).toBe(true);
    expect(confirmBox()).toBeNull();

    await calculate(user);
    expect(estimateCapacity).toHaveBeenCalledTimes(2);
    expect(estimateCapacity.mock.calls[1][0].query.overrides).toEqual({ top_k: 25 });
  });

  it("reports when the service has no capacity estimator", async () => {
    estimateCapacity.mockRejectedValueOnce(new ApiError("Not Found", 404));
    const user = await toReview();
    await user.click(calculateButton());
    await screen.findByText("Capacity estimation isn't available from the benchmark service.");
    expect(runButton().disabled).toBe(true);
  });

  it("invalidates the estimate and unchecks confirmation when a setting changes", async () => {
    const user = await toReview();
    await calculateAndConfirm(user);
    expect(runButton().disabled).toBe(false);

    await user.type(screen.getByLabelText("top_k"), "5");
    expect(screen.getByText(/configuration changed after the last estimate/)).toBeTruthy();
    expect(screen.queryByText("Estimated total requirements")).toBeNull();
    expect(confirmBox()).toBeNull();
    expect(runButton().disabled).toBe(true);

    await calculate(user);
    expect(confirmBox()!.checked).toBe(false);
    expect(runButton().disabled).toBe(true);
  });

  it("invalidates the estimate when an earlier step's setting changes", async () => {
    const user = await toReview();
    await calculateAndConfirm(user);

    await user.click(screen.getByRole("button", { name: /Index configuration/ }));
    await user.click(screen.getByText("Advanced index settings"));
    await user.type(screen.getByLabelText("m", { exact: true }), "32");
    await next(user);

    expect(screen.getByText(/configuration changed after the last estimate/)).toBeTruthy();
    expect(runButton().disabled).toBe(true);
  });

  it("keeps a confirmed estimate across Back navigation when nothing changes", async () => {
    const user = await toReview();
    await calculateAndConfirm(user);

    await back(user);
    expect(stepHeading()).toContain("Index configuration");
    await next(user);

    expect(confirmBox()!.checked).toBe(true);
    expect(runButton().disabled).toBe(false);
    expect(estimateCapacity).toHaveBeenCalledTimes(1);
  });

  it("submits exactly the estimated configuration, once", async () => {
    const run = deferred<RunResponse>();
    submitRun.mockImplementation(() => run.promise);
    const user = await toReview();
    await user.type(screen.getByLabelText("top_k"), "20");
    await calculateAndConfirm(user);

    await user.click(runButton());
    expect(runButton().disabled).toBe(true);
    await user.click(runButton());
    run.resolve({ runId: "run_test", status: "queued" });
    await screen.findByText("Benchmark run submitted");

    expect(submitRun).toHaveBeenCalledTimes(1);
    expect(submitRun.mock.calls[0][0]).toEqual(estimateCapacity.mock.calls[0][0]);
  });

  it("keeps inputs and the confirmed estimate when the run fails, so it can be retried", async () => {
    submitRun.mockRejectedValueOnce(new ApiError("Scheduler unavailable.", 503));
    const user = await toReview();
    await user.type(screen.getByLabelText("top_k"), "20");
    await calculateAndConfirm(user);

    await user.click(runButton());
    await screen.findByText(/Scheduler unavailable\./);
    expect(screen.getByLabelText<HTMLInputElement>("top_k").value).toBe("20");
    expect(confirmBox()!.checked).toBe(true);
    expect(runButton().textContent).toBe("Retry run");
    expect(runButton().disabled).toBe(false);

    await user.click(runButton());
    await screen.findByText("Benchmark run submitted");
    expect(submitRun).toHaveBeenCalledTimes(2);
    expect(estimateCapacity).toHaveBeenCalledTimes(1);
  });
});
