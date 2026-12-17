import type { Report } from "@/lib/types";
import type { RunView } from "@/lib/types";

function sampleReport(run: RunView): Report {
  const now = run.finishedAt ? new Date(run.finishedAt) : new Date();
  const started = run.startedAt ? new Date(run.startedAt) : new Date(now.getTime() - 21000);
  const datasetId = run.datasetId ?? "glove-100-angular";
  const isFiltered = run.filterMode === "filtered";
  const timeSeries: Report["timeSeries"] = [];
  const steps = 9;
  for (let i = 0; i < steps; i++) {
    const t = new Date(started.getTime() + (i * (now.getTime() - started.getTime())) / steps);
    timeSeries.push({
      time: t.toISOString(),
      qdrant: {
        cpuPercent: 200 + Math.random() * 100,
        memoryBytes: 300_000_000 + Math.round(Math.random() * 50_000_000),
        memoryLimitBytes: 16_728_897_617,
        blockReadBytes: 0,
        blockWriteBytes: 100_000_000 + i * 60_000_000,
      },
      disk: {
        dataDirFsUsedBytes: 480_000_000_000 + i * 50_000_000,
        dataDirFsFreeBytes: 13_000_000_000,
        qdrantStorageBytes: 28762112 + i * 50000000,
      },
      loadGenerator: {
        cpuPercent: Math.random() * 80,
        maxRssBytes: 112_803_840,
      },
    });
  }

  return {
    runId: run.runId,
    specVersion: "1",
    status: "completed",
    config: {
      schemaVersion: "1",
      qdrantVersion: "1.13.4",
      deployment: { mode: "standalone" },
      queryType: (run.queryType as "dense" | "sparse" | "hybrid") ?? "dense",
      filterMode: (run.filterMode as "filtered" | "unfiltered") ?? "unfiltered",
      datasetId,
      quantization: { technique: null, overrides: {}, effective: {} },
      index: {
        overrides: {},
        effective: { m: 16, ef_construct: 100, full_scan_threshold: 10000, hnsw_on_disk: false },
        payloadIndexFields: [],
      },
      query: {
        overrides: {},
        effective: { hnsw_ef: 128, top_k: 10, exact: false },
      },
    },
    resolved: {
      queryType: run.queryType ?? "dense",
      filterMode: run.filterMode ?? "unfiltered",
      deploymentMode: "standalone",
      quantization: null,
      index: { m: 16, ef_construct: 100, full_scan_threshold: 10000, hnsw_on_disk: false },
      payloadIndexFields: null,
      query: { hnsw_ef: 128, top_k: 10, exact: false, quantization_rescore: true, quantization_oversampling: 1 },
    },
    dataset: {
      id: datasetId,
      version: "1",
      checksum: "md5:abc",
      vectors: [{ name: "default", kind: "dense", dimensions: 100, distance: "Cosine" }],
      groundTruth: isFiltered ? { neighbors: 10, filtered: true } : { neighbors: 10, filtered: false },
    },
    qdrantVersion: "1.13.4",
    qdrantImage: "qdrant/qdrant:v1.13.4",
    executionMode: "local-single-host",
    environmentNotes: [
      "Qdrant and the load generator run on the same host, so load-generator CPU competes with Qdrant.",
      "Qdrant storage uses a Docker volume that is deleted with the container after the run.",
    ],
    startedAt: started.toISOString(),
    finishedAt: now.toISOString(),
    ingest: {
      points: 1_000_000,
      uploadSeconds: 6.37,
      indexingSeconds: 8.08,
      indexedVectorCount: 999_999,
    },
    benchmark: {
      queries: 5000,
      errors: 0,
      parallel: 8,
      durationSeconds: 2.53,
      throughputQps: 1971.0,
      latency: { count: 5000, meanMs: 4.05, p50Ms: 3.35, p95Ms: 7.69, p99Ms: 17.21, maxMs: 67.01 },
    },
    accuracy: isFiltered
      ? { available: true, k: 10, queries: 1000, skippedQueries: 0, meanRecall: 0.93, meanNdcg: 0.91 }
      : { available: false, reason: "The dataset's ground truth was computed with filter conditions, so a non-filtered run cannot be scored against it." },
    resources: {
      qdrantPeakCpuPercent: 459.79,
      qdrantPeakMemoryBytes: 488_426_700,
      qdrantStorageBytes: 337_518_592,
      hostPeakCpuPercent: undefined,
      hostPeakMemoryBytes: undefined,
      loadGeneratorPeakCpuPercent: 79.5,
      loadGeneratorMaxRssBytes: 112_803_840,
      unavailable: ["host_cpu_ram: requires Linux /proc"],
    },
    timeSeries,
    warnings: [],
    errors: [],
  };
}

export function mockReportForRun(run: RunView): Report {
  // Include edge label testing for formula injection
  const rep = sampleReport(run);
  // Add a warning with potential formula injection to test text handling
  if (run.runId.includes("inject")) {
    rep.warnings.push("=MALICIOUS()");
  }
  return rep;
}
