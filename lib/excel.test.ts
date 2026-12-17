import { describe, it, expect } from "vitest";
import * as XLSX from "xlsx";
import {
  sanitizeSheetName,
  escapeFormulaText,
  buildWorkbook,
  workbookToArrayBuffer,
  EXCEL_MAX_ROWS,
  generateFilename,
  aoaToSheet,
  _internals,
} from "./excel";
import type { Report } from "./types";

function makeReport(overrides: Partial<Report> = {}): Report {
  const base: Report = {
    runId: "run_20261216t124747_0e45b10a",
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
      index: { overrides: {}, effective: { m: 16, ef_construct: 100 }, payloadIndexFields: [] },
      query: { overrides: {}, effective: { top_k: 10, hnsw_ef: 128 } },
    },
    resolved: {
      queryType: "dense",
      filterMode: "unfiltered",
      deploymentMode: "standalone",
      quantization: null,
      index: { m: 16 },
      payloadIndexFields: null,
      query: { top_k: 10 },
    },
    dataset: {
      id: "glove-100-angular",
      version: "1",
      checksum: "md5:abc",
      vectors: [{ name: "default", kind: "dense", dimensions: 100, distance: "Cosine" }],
      groundTruth: { neighbors: 10, filtered: false },
    },
    qdrantVersion: "1.13.4",
    qdrantImage: "qdrant/qdrant:v1.13.4",
    executionMode: "local-single-host",
    environmentNotes: [],
    startedAt: "2026-12-16T12:47:47.856931Z",
    finishedAt: "2026-12-16T12:48:08.664089Z",
    ingest: { points: 100000, uploadSeconds: 6.37, indexingSeconds: 8.08, indexedVectorCount: 97952 },
    benchmark: {
      queries: 5000,
      errors: 0,
      parallel: 8,
      durationSeconds: 2.53,
      throughputQps: 1971.0,
      latency: { count: 5000, meanMs: 4.05, p50Ms: 3.35, p95Ms: 7.69, p99Ms: 17.21, maxMs: 67.01 },
    },
    accuracy: { available: true, k: 10, queries: 1000, skippedQueries: 0, meanRecall: 0.93, meanNdcg: 0.91 },
    resources: {
      qdrantPeakCpuPercent: 459.79,
      qdrantPeakMemoryBytes: 488426700,
      qdrantStorageBytes: 337518592,
      unavailable: [],
    },
    timeSeries: [
      {
        time: "2026-12-16T12:47:50.378435Z",
        qdrant: { cpuPercent: 287.94, memoryBytes: 144074342, memoryLimitBytes: 16728897617, blockReadBytes: 0, blockWriteBytes: 6570000 },
        disk: { dataDirFsUsedBytes: 480390680576, dataDirFsFreeBytes: 13994115072, qdrantStorageBytes: 28762112 },
        loadGenerator: { cpuPercent: 0, maxRssBytes: 92733440 },
      },
      {
        time: "2026-12-16T12:47:52.378527Z",
        qdrant: { cpuPercent: 201.87, memoryBytes: 326841139, memoryLimitBytes: 16728897617, blockReadBytes: 0, blockWriteBytes: 74200000 },
        disk: { dataDirFsUsedBytes: 480454684672, dataDirFsFreeBytes: 13930110976, qdrantStorageBytes: 28762112 },
        loadGenerator: { cpuPercent: 60.41, maxRssBytes: 112803840 },
      },
    ],
    warnings: [],
    errors: [],
    ...overrides,
  };
  // Allow overriding nested fields via spread already done, but need deep merge for simple
  return { ...base, ...overrides } as Report;
}

describe("sanitizeSheetName", () => {
  it("replaces invalid characters", () => {
    const used = new Set<string>();
    expect(sanitizeSheetName("bad:sheet/name?", used)).toBe("bad_sheet_name_");
    expect(sanitizeSheetName("a[b]c*d", used)).toBe("a_b_c_d");
  });
  it("truncates to 31 characters", () => {
    const used = new Set<string>();
    const long = "a".repeat(40);
    const sanitized = sanitizeSheetName(long, used);
    expect(sanitized.length).toBe(31);
    expect(sanitized).toBe("a".repeat(31));
  });
  it("uniquifies duplicate names by appending _n within 31 chars", () => {
    const used = new Set<string>(["Runs Summary"]);
    expect(sanitizeSheetName("Runs Summary", used)).toBe("Runs Summary_1");
    used.add("Runs Summary_1");
    expect(sanitizeSheetName("Runs Summary", used)).toBe("Runs Summary_2");
  });
  it("handles long name uniqueness without exceeding 31", () => {
    const used = new Set<string>();
    const long = "a".repeat(31);
    used.add(sanitizeSheetName(long, used));
    const second = sanitizeSheetName(long, used);
    expect(second.length).toBe(31);
    expect(second.endsWith("_1")).toBe(true);
  });
  it("defaults empty to Sheet", () => {
    const used = new Set<string>();
    expect(sanitizeSheetName("", used)).toBe("Sheet");
    expect(sanitizeSheetName("   ", used)).toBe("Sheet");
  });
});

describe("escapeFormulaText", () => {
  it("prefixes dangerous leading characters", () => {
    expect(escapeFormulaText("=1+1")).toBe("'=1+1");
    expect(escapeFormulaText("+2+2")).toBe("'+2+2");
    expect(escapeFormulaText("-3")).toBe("'-3");
    expect(escapeFormulaText("@SUM(A1:A10)")).toBe("'@SUM(A1:A10)");
  });
  it("leaves safe strings unchanged", () => {
    expect(escapeFormulaText("hello")).toBe("hello");
    expect(escapeFormulaText("123")).toBe("123");
    expect(escapeFormulaText("a=b")).toBe("a=b");
  });
});

describe("aoaToSheet numeric handling", () => {
  it("stores numbers as numeric cells and strings as text", () => {
    const ws = aoaToSheet([["Header1", "Header2"], [123, "hello"], [45.6, "=MALICIOUS()"]]);
    expect(ws["A2"]?.t).toBe("n");
    expect(ws["A2"]?.v).toBe(123);
    expect(ws["B2"]?.t).toBe("s");
    expect(ws["A3"]?.v).toBe(45.6);
    // Formula injection escaped
    expect(ws["B3"]?.v).toBe("'=MALICIOUS()");
    expect(ws["B3"]?.t).toBe("s");
  });
  it("adds frozen header and autofilter", () => {
    const ws = aoaToSheet([["A", "B"], [1, 2]]);
    expect(ws["!freeze"]).toBeDefined();
    expect((ws["!freeze"] as unknown as { ySplit: string })?.ySplit).toBe("1");
    expect(ws["!autofilter"]).toBeDefined();
  });
});

describe("format human units", () => {
  it("converts bytes to highest unit", () => {
    const { formatBytesHighest } = _internals;
    expect(formatBytesHighest(0)).toBe("0 B");
    expect(formatBytesHighest(500)).toBe("500 B");
    expect(formatBytesHighest(1024)).toBe("1 KiB");
    expect(formatBytesHighest(488426700)).toBe("465.8 MiB");
    expect(formatBytesHighest(480390680576)).toBe("447.4 GiB");
  });
  it("converts cpu percent to cores", () => {
    const { formatCpuHighest } = _internals;
    expect(formatCpuHighest(459.79)).toBe("4.60 cores (459.79%)");
    expect(formatCpuHighest(0)).toBe("0.00 cores (0.00%)");
  });
  it("converts duration to highest unit", () => {
    const { formatDurationHighest } = _internals;
    expect(formatDurationHighest(0.005)).toBe("5.00 ms");
    expect(formatDurationHighest(2.53)).toBe("2.53 s");
    expect(formatDurationHighest(120)).toBe("2.00 min");
    expect(formatDurationHighest(7200)).toBe("2.00 h");
  });
});

describe("buildWorkbook", () => {
  it("creates Runs Summary plus per-run detail sheets and Machine Specs", () => {
    const r1 = makeReport({ runId: "run_20261216t124747_0e45b10a" });
    const r2 = makeReport({ runId: "run_20261216t134813_61afbf75", dataset: { ...r1.dataset, id: "cohere-wiki-100k-768-angular" } });
    const hostInfo = { hostname: "test-host", os: "linux", arch: "amd64", cpuCores: 8, cpuModel: "Intel Xeon", memoryTotalBytes: 17179869184, memoryAvailableBytes: 8589934592, diskTotalBytes: 500000000000, diskFreeBytes: 100000000000, diskUsedBytes: 400000000000, goVersion: "go1.22" };
    const wb = buildWorkbook({ reports: [r1, r2], hostInfo });
    expect(wb.SheetNames).toContain("Machine Specs");
    expect(wb.SheetNames).toContain("Runs Summary");
    // Each report yields Config + Results + TimeSeries = 3 sheets + summary + machine specs = 8 total
    expect(wb.SheetNames.length).toBe(8);
    expect(wb.SheetNames.filter((n) => n.includes("Config")).length).toBe(2);
    expect(wb.SheetNames.filter((n) => n.includes("Results")).length).toBe(2);
    expect(wb.SheetNames.filter((n) => n.includes("TimeSeries")).length).toBe(2);
  });

  it("stores human-readable units in summary", () => {
    const r = makeReport();
    const r2 = makeReport({ runId: "run_20261216t134813_61afbf75" });
    const wb = buildWorkbook({ reports: [r, r2] });
    const ws = wb.Sheets["Runs Summary"];
    expect(ws).toBeDefined();
    const range = XLSX.utils.decode_range(ws["!ref"]!);
    const headerRow: string[] = [];
    for (let c = range.s.c; c <= range.e.c; c++) {
      const addr = XLSX.utils.encode_cell({ r: 0, c });
      headerRow.push(ws[addr]?.v as string);
    }
    const throughputIdx = headerRow.indexOf("Throughput");
    expect(throughputIdx).toBeGreaterThan(-1);
    const cellAddr = XLSX.utils.encode_cell({ r: 1, c: throughputIdx });
    // Throughput is now human string like "1.97K qps"
    expect(ws[cellAddr]?.t).toBe("s");
    expect(ws[cellAddr]?.v).toBe("1.97K qps");
    // Memory should be human readable
    const memIdx = headerRow.indexOf("Qdrant Peak Mem");
    expect(ws[XLSX.utils.encode_cell({ r: 1, c: memIdx })]?.v).toBe("465.8 MiB");
    const cpuIdx = headerRow.indexOf("Qdrant Peak CPU");
    expect(ws[XLSX.utils.encode_cell({ r: 1, c: cpuIdx })]?.v).toBe("4.60 cores (459.79%)");
  });

  it("preserves units and timestamps, human cells in time series", () => {
    const r = makeReport();
    // For single-run, time series is in Resources sheet; for multi-run it's TimeSeries sheets
    const wbSingle = buildWorkbook({ reports: [r] });
    const resSheet = wbSingle.Sheets["Resources"];
    expect(resSheet).toBeDefined();
    let range = XLSX.utils.decode_range(resSheet["!ref"]!);
    let headers: string[] = [];
    // Find the plot-ready table header row inside Resources (contains Timestamp)
    let tsHeaderRow = -1;
    for (let rr = 0; rr <= range.e.r; rr++) {
      const rowVals: string[] = [];
      for (let c = range.s.c; c <= range.e.c; c++) rowVals.push(resSheet[XLSX.utils.encode_cell({ r: rr, c })]?.v as string);
      if (rowVals.includes("Timestamp (ISO)")) { tsHeaderRow = rr; headers = rowVals; break; }
    }
    expect(headers).toContain("Timestamp (ISO)");
    expect(headers).toContain("Qdrant CPU");
    expect(headers).toContain("Qdrant Mem");

    const wbMulti = buildWorkbook({ reports: [r, makeReport({ runId: "run_other" })] });
    const tsSheetName = wbMulti.SheetNames.find((n) => n.includes("TimeSeries"))!;
    const ws = wbMulti.Sheets[tsSheetName];
    range = XLSX.utils.decode_range(ws["!ref"]!);
    headers = [];
    for (let c = range.s.c; c <= range.e.c; c++) headers.push(ws[XLSX.utils.encode_cell({ r: 0, c })]?.v as string);
    expect(headers).toContain("Timestamp (ISO)");
    const tsAddr = XLSX.utils.encode_cell({ r: 1, c: 0 });
    expect(ws[tsAddr]?.t).toBe("s");
    expect(ws[tsAddr]?.v).toBe("2026-12-16T12:47:50.378Z");
    const elapsedAddr = XLSX.utils.encode_cell({ r: 1, c: 1 });
    expect(ws[elapsedAddr]?.t).toBe("s");
    expect(ws[elapsedAddr]?.v).toBe("0 s");
    const cpuAddr = XLSX.utils.encode_cell({ r: 1, c: 2 });
    expect(ws[cpuAddr]?.t).toBe("s");
    expect(ws[cpuAddr]?.v).toBe("2.88 cores (287.94%)");
    const memAddr = XLSX.utils.encode_cell({ r: 1, c: 3 });
    expect(ws[memAddr]?.v).toBe("137.4 MiB");
  });

  it("sanitizes and uniquifies sheet names for colliding runIds", () => {
    const r1 = makeReport({ runId: "run:bad/id?*1" });
    const r2 = makeReport({ runId: "run:bad/id?*1" }); // same raw -> sanitized collides
    const wb = buildWorkbook({ reports: [r1, r2] });
    const names = wb.SheetNames;
    // All names must be unique
    expect(new Set(names).size).toBe(names.length);
    // No invalid chars in any name
    for (const n of names) expect(n).not.toMatch(/[:\\/?*[\]]/);
    for (const n of names) expect(n.length).toBeLessThanOrEqual(31);
  });

  it("handles large time series without silent drop by splitting sheets", () => {
    // Test splitting logic with a small overridden row limit to avoid creating 1M rows in test
    const { buildTimeSeriesSheets } = _internals;
    const bigSeries = Array.from({ length: 12 }, (_, i) => ({
      time: new Date(Date.UTC(2026, 0, 1, 0, 0, i)).toISOString(),
      qdrant: { cpuPercent: i % 100, memoryBytes: 1000 + i, memoryLimitBytes: 2000, blockReadBytes: 0, blockWriteBytes: i },
      disk: { dataDirFsUsedBytes: i, dataDirFsFreeBytes: 1000, qdrantStorageBytes: 500 },
      loadGenerator: { cpuPercent: 10, maxRssBytes: 1000 },
    }));
    const r = makeReport({ runId: "run_big_series", timeSeries: bigSeries as Report["timeSeries"] });
    const used = new Set<string>();
    const sheets = buildTimeSeriesSheets(r, "run_big_series TimeSeries", used, 6); // 6 rows total including header => 5 data max per sheet
    // 12 rows with max 5 per sheet => 3 sheets (5+5+2)
    expect(sheets.length).toBe(3);
    let totalDataRows = 0;
    for (const { sheet } of sheets) {
      const range = XLSX.utils.decode_range(sheet["!ref"]!);
      totalDataRows += range.e.r; // header + data rows
    }
    expect(totalDataRows).toBe(12);
    // Also test via buildWorkbook with override still works (via direct helper)
  });

  it("treats labels as text to prevent formula evaluation", () => {
    const r = makeReport({
      dataset: { id: "=evil", version: "1", checksum: "x", vectors: [{ name: "default", kind: "dense", dimensions: 10 }], groundTruth: { neighbors: 10, filtered: false } },
    });
    // Multi-run path still has Runs Summary with injection protection
    const wb = buildWorkbook({ reports: [r, makeReport({ runId: "run_other" })] });
    const ws = wb.Sheets["Runs Summary"];
    const range = XLSX.utils.decode_range(ws["!ref"]!);
    const headers: string[] = [];
    for (let c = range.s.c; c <= range.e.c; c++) headers.push(ws[XLSX.utils.encode_cell({ r: 0, c })]?.v as string);
    const datasetIdx = headers.indexOf("Dataset");
    const cell = ws[XLSX.utils.encode_cell({ r: 1, c: datasetIdx })];
    expect(cell?.t).toBe("s");
    expect(cell?.v).toBe("'=evil");
    // Single-run also protects (Run Brief)
    const wb1 = buildWorkbook({ reports: [r] });
    const brief = wb1.Sheets["Run Brief"];
    // Find dataset cell in brief (dataset appears as "'=evil v1" with version)
    let found = false;
    const br = XLSX.utils.decode_range(brief["!ref"]!);
    for (let rr = 0; rr <= br.e.r; rr++) {
      for (let cc = 0; cc <= br.e.c; cc++) {
        const v = String(brief[XLSX.utils.encode_cell({ r: rr, c: cc })]?.v ?? "");
        if (v.includes("'=evil")) found = true;
      }
    }
    expect(found).toBe(true);
  });

  it("rejects non-completed runs for multi-run, handles single gracefully", () => {
    const bad = makeReport({ runId: "run_bad", status: "benchmarking" as Report["status"] });
    expect(() => buildWorkbook({ reports: [bad, makeReport({ runId: "run_other" })] })).toThrow(/not completed/);
    // Single-run should not crash even if not completed, but produce a brief
    const wb = buildWorkbook({ reports: [bad] });
    expect(wb.SheetNames).toContain("Run Brief");
  });

  it("produces buffer that can be written", () => {
    const r = makeReport();
    const wb = buildWorkbook({ reports: [r] });
    const buf = workbookToArrayBuffer(wb);
    expect(buf.byteLength).toBeGreaterThan(1000);
    // Can be read back
    const wb2 = XLSX.read(buf, { type: "array" });
    expect(wb2.SheetNames).toContain("Run Brief");
    // Multi-run buffer still contains Runs Summary
    const wbMulti = buildWorkbook({ reports: [r, makeReport({ runId: "run_other" })] });
    const buf2 = workbookToArrayBuffer(wbMulti);
    const wb3 = XLSX.read(buf2, { type: "array" });
    expect(wb3.SheetNames).toContain("Runs Summary");
  });
});

describe("generateFilename", () => {
  it("produces sensible filename with count", () => {
    const name = generateFilename(3);
    expect(name).toMatch(/^qbench-export-.*-3runs\.xlsx$/);
    const single = generateFilename(1);
    expect(single).toMatch(/1run\.xlsx$/);
  });
});

describe("single-run polished report", () => {
  it("creates Run Brief first with KPI cards and limitations", () => {
    const r = makeReport();
    const wb = buildWorkbook({ reports: [r] });
    expect(wb.SheetNames[0]).toBe("Run Brief");
    expect(wb.SheetNames).toEqual(["Run Brief", "Performance", "Resources", "Configuration", "Warnings and Data Quality", "Raw Data"]);
    const brief = wb.Sheets["Run Brief"];
    const range = XLSX.utils.decode_range(brief["!ref"]!);
    const allVals: string[] = [];
    for (let rr = 0; rr <= range.e.r; rr++) for (let cc = 0; cc <= range.e.c; cc++) allVals.push(String(brief[XLSX.utils.encode_cell({ r: rr, c: cc })]?.v ?? ""));
    expect(allVals.some((v) => v.includes(r.runId))).toBe(true);
    expect(allVals.some((v) => v.includes("Throughput"))).toBe(true);
    expect(allVals.some((v) => v.includes("1.97K qps"))).toBe(true);
    expect(allVals.some((v) => v.includes("p95"))).toBe(true);
    expect(allVals.some((v) => v.includes("4.60 cores"))).toBe(true);
    // Neutral summary, not pass/fail
    expect(allVals.some((v) => v.includes("completed with status"))).toBe(true);
    expect(allVals.every((v) => !/good|bad|pass|fail/i.test(v) || v.includes("Q-Bench"))).toBe(true);
    // Links to other sheets via HYPERLINK formula
    let hasHyperlink = false;
    for (let rr = 0; rr <= range.e.r; rr++) for (let cc = 0; cc <= range.e.c; cc++) {
      const cell = brief[XLSX.utils.encode_cell({ r: rr, c: cc })] as unknown as { f?: string };
      if (cell?.f?.includes("HYPERLINK")) hasHyperlink = true;
    }
    expect(hasHyperlink).toBe(true);
  });

  it("shows Run limitations when accuracy unavailable or host metrics unavailable", () => {
    const r = makeReport({ accuracy: { available: false, reason: "ground truth filtered" }, resources: { unavailable: ["host_cpu_ram: requires Linux /proc"] } as Report["resources"], environmentNotes: ["Qdrant and load generator share host"] });
    const wb = buildWorkbook({ reports: [r] });
    const brief = wb.Sheets["Run Brief"];
    const txt = JSON.stringify(brief);
    expect(txt).toContain("RUN LIMITATIONS");
    expect(txt).toContain("ground truth filtered");
    const warn = wb.Sheets["Warnings and Data Quality"];
    expect(JSON.stringify(warn)).toContain("ground truth filtered");
    expect(JSON.stringify(warn)).toContain("host_cpu_ram");
  });

  it("presents throughput distinct from latency and ingest diff", () => {
    const r = makeReport({ ingest: { points: 100000, uploadSeconds: 6.37, indexingSeconds: 8.08, indexedVectorCount: 90000 } });
    const wb = buildWorkbook({ reports: [r] });
    const perf = wb.Sheets["Performance"];
    const txt = JSON.stringify(perf);
    expect(txt).toContain("THROUGHPUT");
    expect(txt).toContain("1.97K qps");
    expect(txt).toContain("LATENCY PERCENTILES");
    expect(txt).toContain("p95");
    expect(txt).toContain("Ingest");
    expect(txt).toContain("100.00K");
    expect(txt).toContain("90.00K");
    expect(txt).toContain("Difference");
    // Do not assert histogram
    expect(txt).not.toContain("histogram inferred");
  });

  it("plots resources with plot-ready table and peak labels, unavailable explicit", () => {
    const r = makeReport();
    const wb = buildWorkbook({ reports: [r] });
    const resSheet = wb.Sheets["Resources"];
    const txt = JSON.stringify(resSheet);
    expect(txt).toContain("Qdrant Peak CPU");
    expect(txt).toContain("4.60 cores");
    expect(txt).toContain("Observed peak");
    expect(txt).toContain("Timestamp (ISO)");
    expect(txt).toContain("Elapsed");
    // Host unavailable should be labeled
    const r2 = makeReport({ resources: { qdrantPeakCpuPercent: 100, qdrantPeakMemoryBytes: 1000, unavailable: ["host_cpu_ram: requires Linux /proc"] } as Report["resources"] });
    const wb2 = buildWorkbook({ reports: [r2] });
    expect(JSON.stringify(wb2.Sheets["Resources"])).toContain("Unavailable");
  });

  it("preserves overrides vs effective and quantization options", () => {
    const r = makeReport({
      config: {
        schemaVersion: "1", qdrantVersion: "1.13.4", deployment: { mode: "standalone" }, queryType: "dense", filterMode: "unfiltered", datasetId: "glove-100-angular",
        quantization: { technique: "binary", overrides: { always_ram: true }, effective: { always_ram: true } },
        index: { overrides: { m: 32 }, effective: { m: 32, ef_construct: 100 }, payloadIndexFields: [] },
        query: { overrides: { hnsw_ef: 64 }, effective: { hnsw_ef: 64, top_k: 10, quantization_rescore: true, quantization_oversampling: 2 }, payloadIndexFields: [] } as unknown as Report["config"]["query"],
      } as Report["config"],
      resolved: {
        queryType: "dense", filterMode: "unfiltered", deploymentMode: "standalone", quantization: { technique: "binary", options: { always_ram: true } }, index: { m: 32 }, payloadIndexFields: null, query: { hnsw_ef: 64, top_k: 10, quantization_rescore: true, quantization_oversampling: 2 },
      },
    });
    const wb = buildWorkbook({ reports: [r] });
    const conf = wb.Sheets["Configuration"];
    const txt = JSON.stringify(conf);
    expect(txt).toContain("always_ram");
    expect(txt).toContain("quantization_oversampling");
    expect(txt).toContain("quantization_rescore");
    expect(txt).toContain("Override");
    expect(txt).toContain("effective");
    expect(txt).toContain("m");
    expect(txt).toContain("glove-100-angular");
    expect(txt).toContain("md5:abc");
  });

  it("keeps raw JSON and handles missing fields/empty series without crash", () => {
    const r = makeReport({ benchmark: undefined as unknown as Report["benchmark"], ingest: undefined as unknown as Report["ingest"], resources: {} as Report["resources"], timeSeries: [], accuracy: { available: false, reason: "no ground truth" }, warnings: [], errors: [] });
    const wb = buildWorkbook({ reports: [r] });
    expect(wb.SheetNames).toContain("Raw Data");
    const raw = wb.Sheets["Raw Data"];
    expect(JSON.stringify(raw)).toContain("report.json");
    const res = wb.Sheets["Resources"];
    expect(JSON.stringify(res)).toContain("No time series data");
    const perf = wb.Sheets["Performance"];
    expect(JSON.stringify(perf)).toContain("Unavailable");
  });

  it("does not claim win/regression and preserves multi-run path", () => {
    const r = makeReport();
    const wb1 = buildWorkbook({ reports: [r] });
    const all = JSON.stringify(wb1.Sheets);
    // Should not contain subjective claims
    expect(all.toLowerCase()).not.toContain("performance win");
    expect(all.toLowerCase()).not.toContain("regression detected");
    expect(all).not.toContain("Outstanding performance");
    // Multi-run still has old sheets
    const r2 = makeReport({ runId: "run_other" });
    const wb2 = buildWorkbook({ reports: [r, r2] });
    expect(wb2.SheetNames).toContain("Machine Specs");
    expect(wb2.SheetNames).toContain("Runs Summary");
    expect(wb2.SheetNames.some((n) => n.includes("Config"))).toBe(true);
  });
});
