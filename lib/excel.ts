import type { HostInfo, Report } from "./types";
import * as XLSX from "xlsx";

export const EXCEL_MAX_ROWS = 1_048_576;
export const EXCEL_MAX_COLS = 16_384;

// ---- Human-readable unit conversion (highest possible unit) ----
import { formatBytes as _formatBytesIEC, BYTE_UNITS } from "./bytes";
export { BYTE_UNITS };
export function formatBytesHighest(bytes: number): string {
  return _formatBytesIEC(bytes);
}

export function formatCpuHighest(percent: number): string {
  if (!Number.isFinite(percent)) return String(percent);
  const cores = percent / 100;
  return `${cores.toFixed(2)} cores (${percent.toFixed(2)}%)`;
}

export function formatDurationHighest(seconds: number): string {
  if (!Number.isFinite(seconds)) return String(seconds);
  if (seconds === 0) return "0 s";
  const abs = Math.abs(seconds);
  if (abs < 1) return `${(seconds * 1000).toFixed(2)} ms`;
  if (abs < 60) return `${seconds.toFixed(2)} s`;
  if (abs < 3600) return `${(seconds / 60).toFixed(2)} min`;
  return `${(seconds / 3600).toFixed(2)} h`;
}

export function formatThroughputHighest(qps: number): string {
  if (!Number.isFinite(qps)) return String(qps);
  if (qps >= 1_000_000) return `${(qps / 1_000_000).toFixed(2)}M qps`;
  if (qps >= 1000) return `${(qps / 1000).toFixed(2)}K qps`;
  return `${qps.toFixed(2)} qps`;
}

export function formatCountHighest(n: number): string {
  if (!Number.isFinite(n)) return String(n);
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(2)}K`;
  return String(n);
}

const INVALID_SHEET_CHARS = /[:\\/?*[\]]/g;

/**
 * Sanitize a sheet name for Excel: 31 chars max, no : \ / ? * [ ],
 * not empty, and unique within the workbook.
 * Keeps the name readable; truncates and appends _n for uniqueness.
 */
export function sanitizeSheetName(raw: string, used: Set<string>): string {
  let base = raw.replace(INVALID_SHEET_CHARS, "_").trim();
  if (!base) base = "Sheet";
  // Excel also forbids single quotes at ends? Trim them.
  base = base.replace(/^'+|'+$/g, "");
  if (!base) base = "Sheet";
  // Initial truncate to 31
  if (base.length > 31) base = base.slice(0, 31).trimEnd();
  if (!used.has(base)) return base;
  // Deduplicate: append _1, _2 ... ensuring total <=31
  let counter = 1;
  while (true) {
    const suffix = `_${counter}`;
    const truncatedBase = base.slice(0, 31 - suffix.length);
    const candidate = truncatedBase + suffix;
    if (!used.has(candidate)) return candidate;
    counter++;
    if (counter > 999) throw new Error("Too many duplicate sheet names");
  }
}

/**
 * Prevent Excel formula injection: labels starting with = + - @ tab CR should be treated as text.
 * Prefix with single quote so Excel shows them literally.
 */
export function escapeFormulaText(value: string): string {
  if (!value) return value;
  const first = value[0];
  if (first === "=" || first === "+" || first === "-" || first === "@" || first === "\t" || first === "\r") {
    return `'${value}`;
  }
  return value;
}

// Helper to build a typed cell for SheetJS. Supports hyperlink formula objects {f,v}.
function toCell(value: unknown): XLSX.CellObject {
  if (value === null || value === undefined) return { v: "", t: "s" } as XLSX.CellObject;
  if (typeof value === "object" && value !== null && "f" in (value as Record<string, unknown>)) {
    const obj = value as { f: string; v?: string };
    // Formula cells must not be escaped; preserve raw formula for internal links.
    return { f: obj.f, v: obj.v ?? "", t: "s" } as unknown as XLSX.CellObject;
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) return { v: String(value), t: "s" } as XLSX.CellObject;
    return { v: value, t: "n" } as XLSX.CellObject;
  }
  if (typeof value === "boolean") return { v: value ? "true" : "false", t: "s" } as XLSX.CellObject;
  const s = String(value);
  return { v: escapeFormulaText(s), t: "s" } as XLSX.CellObject;
}

function hyperlinkFormula(sheetName: string, display: string): { f: string; v: string } {
  // Excel internal sheet reference needs single quotes when name contains space.
  const escaped = sheetName.replace(/'/g, "''");
  return { f: `HYPERLINK("#'${escaped}'!A1","${display.replace(/"/g, '""')}")`, v: display };
}

function sectionHeader(label: string, cols: number): unknown[] {
  // Use uppercase to imply hierarchy where cell styling is unavailable.
  const row = [label, ...Array(cols - 1).fill("")];
  return row;
}

export function aoaToSheet(aoa: unknown[][]): XLSX.WorkSheet {
  const rows: XLSX.CellObject[][] = aoa.map((row) => row.map((v) => toCell(v)));
  // SheetJS aoa_to_sheet expects raw values; we construct sheet manually for typed cells
  const ws: XLSX.WorkSheet = {};
  let maxCols = 0;
  for (let r = 0; r < rows.length; r++) {
    const row = rows[r];
    maxCols = Math.max(maxCols, row.length);
    for (let c = 0; c < row.length; c++) {
      const addr = XLSX.utils.encode_cell({ r, c });
      ws[addr] = row[c];
    }
  }
  if (rows.length > 0) {
    ws["!ref"] = XLSX.utils.encode_range({ s: { r: 0, c: 0 }, e: { r: rows.length - 1, c: maxCols - 1 } });
    // Freeze top row and add autofilter
    ws["!freeze"] = { xSplit: "0", ySplit: "1", topLeftCell: "A2", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
    // SheetJS uses !autofilter for filter
    ws["!autofilter"] = { ref: XLSX.utils.encode_range({ s: { r: 0, c: 0 }, e: { r: 0, c: maxCols - 1 } }) };
    // Auto width approximation
    ws["!cols"] = Array.from({ length: maxCols }, () => ({ wch: 18 }));
  }
  return ws;
}

function formatISO(iso: string): string {
  try {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toISOString();
  } catch {
    return iso;
  }
}

function durationSeconds(start: string, end: string): number | "" {
  const s = new Date(start).getTime();
  const e = new Date(end).getTime();
  if (Number.isNaN(s) || Number.isNaN(e)) return "";
  return (e - s) / 1000;
}

function truncateForSuffix(id: string, suffix: string, maxPrefix: number): string {
  const prefix = id.slice(0, maxPrefix);
  return `${prefix}${suffix}`;
}

function buildMachineSpecsSheet(hostInfo: HostInfo | null | undefined): XLSX.WorkSheet {
  const headers = ["Property", "Value", "Notes"];
  const aoa: unknown[][] = [headers];
  if (!hostInfo) {
    aoa.push(["Host Info", "Unavailable", "Backend did not return /host-info; check backend availability"]);
  } else {
    const push = (prop: string, value: string | number, notes = "") => aoa.push([prop, value, notes]);
    push("Hostname", hostInfo.hostname || "—");
    push("OS", hostInfo.os);
    push("Arch", hostInfo.arch);
    push("CPU Cores", String(hostInfo.cpuCores));
    if (hostInfo.cpuModel) push("CPU Model", hostInfo.cpuModel);
    if (hostInfo.memoryTotalBytes) push("Memory Total", formatBytesHighest(hostInfo.memoryTotalBytes));
    if (hostInfo.memoryAvailableBytes) push("Memory Available", formatBytesHighest(hostInfo.memoryAvailableBytes));
    if (hostInfo.diskTotalBytes) push("Disk Total", formatBytesHighest(hostInfo.diskTotalBytes));
    if (hostInfo.diskFreeBytes) push("Disk Free", formatBytesHighest(hostInfo.diskFreeBytes));
    if (hostInfo.diskUsedBytes) push("Disk Used", formatBytesHighest(hostInfo.diskUsedBytes));
    if (hostInfo.goVersion) push("Go Version", hostInfo.goVersion);
    if (hostInfo.qdrantCpus) push("Qdrant CPUs Limit", hostInfo.qdrantCpus);
    if (hostInfo.qdrantMemory) push("Qdrant Memory Limit", hostInfo.qdrantMemory);
    push("Info Source", "GET /api/v1/host-info", "Fetched at export time from backend");
  }
  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 24 };
    ws["!cols"][1] = { wch: 32 };
    ws["!cols"][2] = { wch: 40 };
  }
  return ws;
}

// Build Runs Summary sheet
function buildSummarySheet(reports: Report[]): XLSX.WorkSheet {
  const headers = [
    "Run ID",
    "Status",
    "Dataset",
    "Dataset Version",
    "Query Type",
    "Filter Mode",
    "Deployment Mode",
    "Quantization",
    "Started At",
    "Finished At",
    "Duration",
    "Points",
    "Upload",
    "Indexing",
    "Indexed Vectors",
    "Queries",
    "Errors",
    "Parallel",
    "Benchmark Duration",
    "Throughput",
    "Latency Mean",
    "Latency p50",
    "Latency p95",
    "Latency p99",
    "Latency Max",
    "Accuracy Available",
    "Accuracy K",
    "Queries Scored",
    "Skipped",
    "Mean Recall",
    "Mean NDCG",
    "Qdrant Peak CPU",
    "Qdrant Peak Mem",
    "Qdrant Storage",
    "Host Peak CPU",
    "Host Peak Mem",
    "LoadGen Peak CPU",
    "LoadGen Max RSS",
    "Warnings",
    "Errors",
  ];

  const aoa: unknown[][] = [headers];
  for (const r of reports) {
    const dur = r.startedAt && r.finishedAt ? durationSeconds(r.startedAt, r.finishedAt) : "";
    const durHuman = typeof dur === "number" ? formatDurationHighest(dur) : dur;
    aoa.push([
      r.runId,
      r.status,
      r.dataset.id,
      r.dataset.version,
      r.resolved.queryType,
      r.resolved.filterMode,
      r.resolved.deploymentMode,
      r.resolved.quantization?.technique ?? "",
      r.startedAt ? formatISO(r.startedAt) : "",
      r.finishedAt ? formatISO(r.finishedAt) : "",
      durHuman,
      r.ingest?.points !== undefined ? formatCountHighest(r.ingest.points) : "",
      r.ingest?.uploadSeconds !== undefined ? formatDurationHighest(r.ingest.uploadSeconds) : "",
      r.ingest?.indexingSeconds !== undefined ? formatDurationHighest(r.ingest.indexingSeconds) : "",
      r.ingest?.indexedVectorCount !== undefined ? formatCountHighest(r.ingest.indexedVectorCount) : "",
      r.benchmark?.queries !== undefined ? formatCountHighest(r.benchmark.queries) : "",
      r.benchmark?.errors ?? "",
      r.benchmark?.parallel ?? "",
      r.benchmark?.durationSeconds !== undefined ? formatDurationHighest(r.benchmark.durationSeconds) : "",
      r.benchmark?.throughputQps !== undefined ? formatThroughputHighest(r.benchmark.throughputQps) : "",
      r.benchmark?.latency.meanMs !== undefined ? formatDurationHighest(r.benchmark.latency.meanMs / 1000) : "",
      r.benchmark?.latency.p50Ms !== undefined ? formatDurationHighest(r.benchmark.latency.p50Ms / 1000) : "",
      r.benchmark?.latency.p95Ms !== undefined ? formatDurationHighest(r.benchmark.latency.p95Ms / 1000) : "",
      r.benchmark?.latency.p99Ms !== undefined ? formatDurationHighest(r.benchmark.latency.p99Ms / 1000) : "",
      r.benchmark?.latency.maxMs !== undefined ? formatDurationHighest(r.benchmark.latency.maxMs / 1000) : "",
      r.accuracy.available ? "true" : "false",
      r.accuracy.k ?? "",
      r.accuracy.queries !== undefined ? formatCountHighest(r.accuracy.queries) : "",
      r.accuracy.skippedQueries !== undefined ? String(r.accuracy.skippedQueries) : "",
      r.accuracy.meanRecall ?? "",
      r.accuracy.meanNdcg ?? "",
      r.resources.qdrantPeakCpuPercent !== undefined ? formatCpuHighest(r.resources.qdrantPeakCpuPercent) : "",
      r.resources.qdrantPeakMemoryBytes !== undefined ? formatBytesHighest(r.resources.qdrantPeakMemoryBytes) : "",
      r.resources.qdrantStorageBytes !== undefined ? formatBytesHighest(r.resources.qdrantStorageBytes) : "",
      r.resources.hostPeakCpuPercent !== undefined ? formatCpuHighest(r.resources.hostPeakCpuPercent) : "",
      r.resources.hostPeakMemoryBytes !== undefined ? formatBytesHighest(r.resources.hostPeakMemoryBytes) : "",
      r.resources.loadGeneratorPeakCpuPercent !== undefined ? formatCpuHighest(r.resources.loadGeneratorPeakCpuPercent) : "",
      r.resources.loadGeneratorMaxRssBytes !== undefined ? formatBytesHighest(r.resources.loadGeneratorMaxRssBytes) : "",
      r.warnings.join("; "),
      r.errors.join("; "),
    ]);
  }
  const ws = aoaToSheet(aoa);
  // Widen first column for runId
  if (ws["!cols"]) ws["!cols"][0] = { wch: 28 };
  return ws;
}

function buildConfigSheet(report: Report): XLSX.WorkSheet {
  const headers = ["Category", "Parameter", "Value", "Source"];
  const aoa: unknown[][] = [headers];

  const push = (cat: string, key: string, value: unknown, source: string = "") => {
    aoa.push([cat, key, value ?? "", source]);
  };

  push("Run", "runId", report.runId);
  push("Run", "specVersion", report.specVersion);
  push("Run", "status", report.status);
  push("Run", "executionMode", report.executionMode);
  push("Run", "qdrantVersion", report.qdrantVersion ?? "");
  push("Run", "qdrantImage", report.qdrantImage ?? "");

  push("Dataset", "id", report.dataset.id);
  push("Dataset", "version", report.dataset.version);
  push("Dataset", "checksum", report.dataset.checksum);
  for (const v of report.dataset.vectors) {
    push("Dataset Vector", `${v.name} kind`, v.kind);
    if (v.dimensions) push("Dataset Vector", `${v.name} dimensions`, v.dimensions);
    if (v.distance) push("Dataset Vector", `${v.name} distance`, v.distance);
  }
  if (report.dataset.groundTruth) {
    push("GroundTruth", "neighbors", report.dataset.groundTruth.neighbors);
    push("GroundTruth", "filtered", String(report.dataset.groundTruth.filtered));
  }

  push("Payload", "schemaVersion", report.config.schemaVersion);
  push("Payload", "qdrantVersion", report.config.qdrantVersion);
  push("Payload", "datasetId", report.config.datasetId);
  push("Payload", "queryType", report.config.queryType);
  push("Payload", "filterMode", report.config.filterMode);
  push("Payload", "deployment", JSON.stringify(report.config.deployment));

  if (report.config.quantization) {
    push("Quantization", "technique", report.config.quantization.technique ?? "none");
    for (const [k, v] of Object.entries(report.config.quantization.effective ?? {})) push("Quantization effective", k, String(v));
    for (const [k, v] of Object.entries(report.config.quantization.overrides ?? {})) push("Quantization override", k, String(v), "override");
  }
  for (const [k, v] of Object.entries(report.config.index.effective ?? {})) push("Index effective", k, String(v));
  for (const [k, v] of Object.entries(report.config.index.overrides ?? {})) push("Index override", k, String(v), "override");
  push("Index", "payloadIndexFields", (report.config.index.payloadIndexFields ?? []).join(", "));
  for (const [k, v] of Object.entries(report.config.query.effective ?? {})) push("Query effective", k, String(v));
  for (const [k, v] of Object.entries(report.config.query.overrides ?? {})) push("Query override", k, String(v), "override");

  // Resolved
  push("Resolved", "queryType", report.resolved.queryType);
  push("Resolved", "filterMode", report.resolved.filterMode);
  push("Resolved", "deploymentMode", report.resolved.deploymentMode);
  if (report.resolved.quantization) {
    push("Resolved Quantization", "technique", report.resolved.quantization.technique);
    for (const [k, v] of Object.entries(report.resolved.quantization.options ?? {})) push("Resolved Quantization", k, String(v));
  }
  for (const [k, v] of Object.entries(report.resolved.index ?? {})) push("Resolved Index", k, String(v));
  for (const [k, v] of Object.entries(report.resolved.query ?? {})) push("Resolved Query", k, String(v));

  if (report.environmentNotes.length) {
    for (const note of report.environmentNotes) push("Environment", "note", note);
  }
  if (report.warnings.length) for (const w of report.warnings) push("Warnings", "warning", w);
  if (report.errors.length) for (const e of report.errors) push("Errors", "error", e);

  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 22 };
    ws["!cols"][1] = { wch: 32 };
    ws["!cols"][2] = { wch: 50 };
    ws["!cols"][3] = { wch: 12 };
  }
  return ws;
}

function buildResultsSheet(report: Report): XLSX.WorkSheet {
  const headers = ["Metric", "Value", "Unit", "Notes"];
  const aoa: unknown[][] = [headers];
  const row = (metric: string, value: unknown, unit = "", notes = "") => aoa.push([metric, value ?? "", unit, notes]);

  if (report.ingest) {
    row("Ingest Points", formatCountHighest(report.ingest.points), "points");
    row("Ingest Upload", formatDurationHighest(report.ingest.uploadSeconds), "s");
    row("Ingest Indexing", formatDurationHighest(report.ingest.indexingSeconds), "s");
    row("Indexed Vectors", formatCountHighest(report.ingest.indexedVectorCount), "vectors");
  } else {
    row("Ingest", "", "", "no ingest data");
  }

  if (report.benchmark) {
    row("Benchmark Queries", formatCountHighest(report.benchmark.queries), "queries");
    row("Benchmark Errors", report.benchmark.errors, "errors");
    row("Benchmark Parallel", report.benchmark.parallel, "parallel");
    row("Benchmark Duration", formatDurationHighest(report.benchmark.durationSeconds), "s");
    row("Throughput", formatThroughputHighest(report.benchmark.throughputQps), "qps");
    row("Latency Count", formatCountHighest(report.benchmark.latency.count), "samples");
    row("Latency Mean", formatDurationHighest(report.benchmark.latency.meanMs / 1000), "ms");
    row("Latency p50", formatDurationHighest(report.benchmark.latency.p50Ms / 1000), "ms");
    row("Latency p95", formatDurationHighest(report.benchmark.latency.p95Ms / 1000), "ms");
    row("Latency p99", formatDurationHighest(report.benchmark.latency.p99Ms / 1000), "ms");
    row("Latency Max", formatDurationHighest(report.benchmark.latency.maxMs / 1000), "ms");
  } else {
    row("Benchmark", "", "", "no benchmark data");
  }

  row("Accuracy Available", report.accuracy.available ? "true" : "false");
  if (report.accuracy.available) {
    if (report.accuracy.k !== undefined) row("Accuracy K", report.accuracy.k);
    if (report.accuracy.queries !== undefined) row("Accuracy Queries", formatCountHighest(report.accuracy.queries));
    if (report.accuracy.skippedQueries !== undefined) row("Skipped Queries", report.accuracy.skippedQueries);
    if (report.accuracy.meanRecall !== undefined) row("Mean Recall", report.accuracy.meanRecall);
    if (report.accuracy.meanNdcg !== undefined) row("Mean NDCG", report.accuracy.meanNdcg);
  } else if (report.accuracy.reason) {
    row("Accuracy Reason", report.accuracy.reason);
  }

  const res = report.resources;
  if (res.qdrantPeakCpuPercent !== undefined) row("Qdrant Peak CPU", formatCpuHighest(res.qdrantPeakCpuPercent), "% → cores");
  if (res.qdrantPeakMemoryBytes !== undefined) row("Qdrant Peak Mem", formatBytesHighest(res.qdrantPeakMemoryBytes), "bytes → highest");
  if (res.qdrantStorageBytes !== undefined) row("Qdrant Storage", formatBytesHighest(res.qdrantStorageBytes), "bytes → highest");
  if (res.hostPeakCpuPercent !== undefined) row("Host Peak CPU", formatCpuHighest(res.hostPeakCpuPercent), "% → cores");
  if (res.hostPeakMemoryBytes !== undefined) row("Host Peak Mem", formatBytesHighest(res.hostPeakMemoryBytes), "bytes → highest");
  if (res.loadGeneratorPeakCpuPercent !== undefined) row("LoadGen Peak CPU", formatCpuHighest(res.loadGeneratorPeakCpuPercent), "% → cores");
  if (res.loadGeneratorMaxRssBytes !== undefined) row("LoadGen Max RSS", formatBytesHighest(res.loadGeneratorMaxRssBytes), "bytes → highest");
  if (res.unavailable?.length) row("Resources Unavailable", res.unavailable.join("; "));

  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 28 };
    ws["!cols"][1] = { wch: 20 };
    ws["!cols"][2] = { wch: 12 };
    ws["!cols"][3] = { wch: 30 };
  }
  return ws;
}

function buildTimeSeriesSheets(report: Report, baseName: string, used: Set<string>, maxRowsOverride?: number): Array<{ name: string; sheet: XLSX.WorkSheet }> {
  const headers = [
    "Timestamp (ISO)",
    "Elapsed",
    "Qdrant CPU",
    "Qdrant Mem",
    "Qdrant Mem Limit",
    "Block Read",
    "Block Write",
    "Disk Used",
    "Disk Free",
    "Qdrant Storage",
    "Disk Read",
    "Disk Write",
    "LoadGen CPU",
    "LoadGen RSS",
    "Host CPU",
    "Host Mem Used",
    "Host Mem Total",
  ];

  const startMs = report.timeSeries.length ? new Date(report.timeSeries[0].time).getTime() : null;

  const rows: unknown[][] = [];
  for (const s of report.timeSeries) {
    const tMs = new Date(s.time).getTime();
    const elapsed = startMs !== null && !Number.isNaN(tMs) ? (tMs - startMs) / 1000 : "";
    rows.push([
      formatISO(s.time),
      typeof elapsed === "number" ? formatDurationHighest(elapsed) : elapsed,
      s.qdrant?.cpuPercent !== undefined ? formatCpuHighest(s.qdrant.cpuPercent) : "",
      s.qdrant?.memoryBytes !== undefined ? formatBytesHighest(s.qdrant.memoryBytes) : "",
      s.qdrant?.memoryLimitBytes !== undefined ? formatBytesHighest(s.qdrant.memoryLimitBytes) : "",
      s.qdrant?.blockReadBytes !== undefined ? formatBytesHighest(s.qdrant.blockReadBytes) : "",
      s.qdrant?.blockWriteBytes !== undefined ? formatBytesHighest(s.qdrant.blockWriteBytes) : "",
      s.disk?.dataDirFsUsedBytes !== undefined ? formatBytesHighest(s.disk.dataDirFsUsedBytes) : "",
      s.disk?.dataDirFsFreeBytes !== undefined ? formatBytesHighest(s.disk.dataDirFsFreeBytes) : "",
      s.disk?.qdrantStorageBytes !== undefined ? formatBytesHighest(s.disk.qdrantStorageBytes) : "",
      s.disk?.readBytes !== undefined ? formatBytesHighest(s.disk.readBytes) : "",
      s.disk?.writeBytes !== undefined ? formatBytesHighest(s.disk.writeBytes) : "",
      s.loadGenerator?.cpuPercent !== undefined ? formatCpuHighest(s.loadGenerator.cpuPercent) : "",
      s.loadGenerator?.maxRssBytes !== undefined ? formatBytesHighest(s.loadGenerator.maxRssBytes) : "",
      s.host?.cpuPercent !== undefined ? formatCpuHighest(s.host.cpuPercent) : "",
      s.host?.memoryUsedBytes !== undefined ? formatBytesHighest(s.host.memoryUsedBytes) : "",
      s.host?.memoryTotalBytes !== undefined ? formatBytesHighest(s.host.memoryTotalBytes) : "",
    ]);
  }

  if (rows.length === 0) {
    const ws = aoaToSheet([headers, ["No time series data", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", ""]]);
    const name = sanitizeSheetName(baseName, used);
    used.add(name);
    return [{ name, sheet: ws }];
  }

  // Handle Excel row limit: 1,048,576 rows including header. If too many, split.
  const maxDataRowsPerSheet = (maxRowsOverride ?? EXCEL_MAX_ROWS) - 1; // minus header
  const chunks: unknown[][][] = [];
  for (let i = 0; i < rows.length; i += maxDataRowsPerSheet) {
    chunks.push(rows.slice(i, i + maxDataRowsPerSheet));
  }

  const out: Array<{ name: string; sheet: XLSX.WorkSheet }> = [];
  const truncated = rows.length > maxDataRowsPerSheet;
  chunks.forEach((chunk, idx) => {
    const rawName = idx === 0 ? baseName : `${baseName} (${idx + 1})`;
    const sheetName = sanitizeSheetName(rawName, used);
    used.add(sheetName);
    const aoa: unknown[][] = [headers, ...chunk];
    if (truncated && idx === chunks.length - 1 && rows.length > maxDataRowsPerSheet) {
      // Add notice in last row if truncated across sheets? Already split, so no loss. But add warning sheet? We'll add note in first sheet's second row if needed.
    }
    const ws = aoaToSheet(aoa);
    // Freeze and filter already applied in aoaToSheet
    out.push({ name: sheetName, sheet: ws });
  });

  // If original had more than limit, we split without loss. If we wanted to signal truncation, we'd add info.
  // To satisfy "handle row limits without silent drop", splitting is the non-loss approach.
  // If even chunking still exceeds? Already handled.

  return out;
}

/** Helpers for single-run polished report */

function availabilityLabel(value: unknown, fmt?: string): string {
  if (value === null || value === undefined || value === "") return "Unavailable";
  if (fmt) return fmt;
  return String(value);
}

function neutralSummary(report: Report): string {
  const parts: string[] = [];
  parts.push(`Run ${report.runId} completed with status ${report.status}.`);
  if (report.startedAt && report.finishedAt) {
    const dur = durationSeconds(report.startedAt, report.finishedAt);
    if (typeof dur === "number") parts.push(`Wall time ${formatDurationHighest(dur)} from ${formatISO(report.startedAt)} to ${formatISO(report.finishedAt)}.`);
  }
  if (report.dataset?.id) parts.push(`Dataset ${report.dataset.id}${report.dataset.version ? ` v${report.dataset.version}` : ""} on Qdrant ${report.qdrantVersion ?? report.config.qdrantVersion ?? "unknown"}.`);
  if (report.benchmark) {
    parts.push(`Benchmark issued ${formatCountHighest(report.benchmark.queries)} queries with parallelism ${report.benchmark.parallel} over ${formatDurationHighest(report.benchmark.durationSeconds)} at ${formatThroughputHighest(report.benchmark.throughputQps)} with ${report.benchmark.errors} errors.`);
    parts.push(`Latency: mean ${formatDurationHighest(report.benchmark.latency.meanMs / 1000)}, p50 ${formatDurationHighest(report.benchmark.latency.p50Ms / 1000)}, p95 ${formatDurationHighest(report.benchmark.latency.p95Ms / 1000)}, p99 ${formatDurationHighest(report.benchmark.latency.p99Ms / 1000)}, max ${formatDurationHighest(report.benchmark.latency.maxMs / 1000)}.`);
  }
  if (report.ingest) {
    parts.push(`Ingest recorded ${formatCountHighest(report.ingest.points)} points, upload ${formatDurationHighest(report.ingest.uploadSeconds)}, indexing ${formatDurationHighest(report.ingest.indexingSeconds)}, indexed ${formatCountHighest(report.ingest.indexedVectorCount)} vectors.`);
    if (report.ingest.points !== report.ingest.indexedVectorCount) {
      const diff = report.ingest.points - report.ingest.indexedVectorCount;
      parts.push(`Indexed count differs from ingested count by ${diff} vectors; see Performance sheet for review.`);
    }
  }
  return parts.join(" ");
}

function buildRunBriefSheet(report: Report, hostInfo: HostInfo | null | undefined): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  // Title
  aoa.push([`Q-Bench Run Brief — ${report.runId}`]);
  aoa.push([`Dataset ${report.dataset.id} • Qdrant ${report.qdrantVersion ?? report.config.qdrantVersion ?? "unknown"} • ${report.resolved.deploymentMode} • ${report.resolved.queryType}/${report.resolved.filterMode}`]);
  aoa.push([""]); // spacer
  // Section: Run Identity
  aoa.push(sectionHeader("RUN IDENTITY", 4));
  aoa.push(["Property", "Value", "Unit / State", "Notes"]);
  const addIdentity = (prop: string, value: unknown, unit = "", notes = "") => {
    const display = value === undefined || value === null || value === "" ? "Unavailable" : String(value);
    aoa.push([prop, display, unit, notes]);
  };
  addIdentity("Run ID", report.runId, "", "Unique identifier");
  addIdentity("Status", report.status);
  addIdentity("Started At", report.startedAt ? formatISO(report.startedAt) : "Unavailable", "ISO 8601");
  addIdentity("Finished At", report.finishedAt ? formatISO(report.finishedAt) : "Unavailable", "ISO 8601");
  const wall = report.startedAt && report.finishedAt ? durationSeconds(report.startedAt, report.finishedAt) : "";
  addIdentity("Wall Time", typeof wall === "number" ? formatDurationHighest(wall) : "Unavailable");
  addIdentity("Qdrant Version", report.qdrantVersion ?? report.config.qdrantVersion ?? "Unavailable");
  addIdentity("Qdrant Image", report.qdrantImage ?? "Unavailable");
  addIdentity("Execution Mode", report.executionMode ?? "Unavailable");
  addIdentity("Spec Version", report.specVersion);
  addIdentity("Dataset", `${report.dataset.id} v${report.dataset.version}`, "", report.dataset.checksum ? `Checksum ${report.dataset.checksum}` : "");
  // Representation: named vectors and sparse/hybrid metadata for reproducibility
  for (const v of report.dataset.vectors ?? []) {
    if (v.kind === "sparse" && v.sparse) {
      addIdentity(`Vector ${v.name} (sparse)`, `${v.sparse.encoder ?? "sparse"} ${v.sparse.model ?? ""} v${v.sparse.version ?? ""}`.trim(), v.kind, `Tokenizer ${v.sparse.tokenizer ?? "—"} IDF ${v.sparse.idf ?? "—"}`);
    } else if (v.kind === "dense") {
      addIdentity(`Vector ${v.name} (dense)`, `${v.dimensions ?? "?"}-d ${v.distance ?? ""}`.trim(), v.kind, "");
    } else {
      addIdentity(`Vector ${v.name}`, v.kind, "", "");
    }
  }
  if (report.dataset.sparseProfile) {
    const sp = report.dataset.sparseProfile;
    addIdentity("Sparse Profile", `${sp.encoder ?? ""} ${sp.model ?? ""} v${sp.version ?? ""}`.trim(), "sparse", `Tokenizer ${sp.tokenizer ?? "—"} Vocab ${sp.vocabulary ?? "—"} IDF ${sp.idf ?? "—"}`);
  }
  if (report.dataset.hybridProfile) {
    const hp = report.dataset.hybridProfile;
    addIdentity("Hybrid Fusion", hp.fusion ?? "rrf", "fusion", `Prefetch ${hp.prefetchLimit ?? 100} via ${hp.denseVector ?? "dense"} + ${hp.sparseVector ?? "sparse"}`);
  }
  addIdentity("Deployment", report.resolved.deploymentMode);
  addIdentity("Query Type", report.resolved.queryType);
  addIdentity("Filter Mode", report.resolved.filterMode);
  // Fusion/prefetch explicit for hybrid runs
  if (report.resolved.queryType === "hybrid") {
    addIdentity("Fusion Method", String(report.resolved.query["fusion"] ?? report.dataset.hybridProfile?.fusion ?? "rrf"), "fusion", "Backend-defined RRF baseline");
    addIdentity("Prefetch Limit", String(report.resolved.query["prefetch_limit"] ?? report.dataset.hybridProfile?.prefetchLimit ?? 100), "vectors/branch", "Distinct from top_k");
  }
  if (report.resolved.index["sparse_on_disk"] !== undefined) addIdentity("Sparse On-Disk", String(report.resolved.index["sparse_on_disk"]), "bool", "Inverted index mmap");
  if (report.resolved.queryType === "sparse" || report.resolved.queryType === "hybrid") {
    addIdentity("Sparse Query", "versioned sparse artifact", "", "Encoder/tokenizer recorded in dataset manifest; not inferred from model name");
  }
  addIdentity("Quantization", report.resolved.quantization?.technique ?? "none", "", report.resolved.quantization ? JSON.stringify(report.resolved.quantization.options) : "");
  if (report.resolved.queryType === "sparse") addIdentity("Quantization Notes", "Not applicable to sparse inverted index", "", "");
  aoa.push([""]);
  // Summary
  aoa.push(sectionHeader("PERFORMANCE SUMMARY (NEUTRAL)", 4));
  aoa.push([neutralSummary(report)]);
  aoa.push([""]); // spacer
  // KPI Cards
  aoa.push(sectionHeader("KEY PERFORMANCE INDICATORS", 4));
  aoa.push(["KPI", "Value", "Unit", "Availability / Notes"]);
  const kpi = (name: string, val: unknown, unit: string, notes = "") => {
    const v = val === undefined || val === null || val === "" ? "Unavailable" : String(val);
    aoa.push([name, v, unit, notes]);
  };
  kpi("Throughput", report.benchmark ? formatThroughputHighest(report.benchmark.throughputQps) : "Unavailable", "queries/s", report.benchmark ? "" : "Benchmark data not present");
  kpi("p95 Latency", report.benchmark ? formatDurationHighest(report.benchmark.latency.p95Ms / 1000) : "Unavailable", "ms", "");
  kpi("p99 Latency", report.benchmark ? formatDurationHighest(report.benchmark.latency.p99Ms / 1000) : "Unavailable", "ms", "");
  kpi("Mean Latency", report.benchmark ? formatDurationHighest(report.benchmark.latency.meanMs / 1000) : "Unavailable", "ms", "");
  kpi("Benchmark Errors", report.benchmark ? String(report.benchmark.errors) : "Unavailable", "errors", "");
  kpi("Points Ingested", report.ingest ? formatCountHighest(report.ingest.points) : "Unavailable", "points", "");
  kpi("Vectors Indexed", report.ingest ? formatCountHighest(report.ingest.indexedVectorCount) : "Unavailable", "vectors", report.ingest && report.ingest.points !== report.ingest.indexedVectorCount ? `Differs from ingested by ${report.ingest.points - report.ingest.indexedVectorCount}` : "");
  kpi("Upload Duration", report.ingest ? formatDurationHighest(report.ingest.uploadSeconds) : "Unavailable", "s", "");
  kpi("Indexing Duration", report.ingest ? formatDurationHighest(report.ingest.indexingSeconds) : "Unavailable", "s", "");
  kpi("Qdrant Peak CPU", report.resources.qdrantPeakCpuPercent !== undefined ? formatCpuHighest(report.resources.qdrantPeakCpuPercent) : "Unavailable", "cores / %", "Observed peak, not average");
  kpi("Qdrant Peak Memory", report.resources.qdrantPeakMemoryBytes !== undefined ? formatBytesHighest(report.resources.qdrantPeakMemoryBytes) : "Unavailable", "bytes", "Observed peak");
  aoa.push([""]);
  // Resource peaks additional
  aoa.push(sectionHeader("RESOURCE PEAKS (OBSERVED)", 4));
  aoa.push(["Metric", "Value", "Unit", "Notes"]);
  const res = report.resources;
  const addRes = (metric: string, value: number | undefined, fmt: (n: number) => string, unit: string) => {
    if (value === undefined) aoa.push([metric, "Unavailable", unit, "Backend did not provide measurement"]);
    else aoa.push([metric, fmt(value), unit, "Observed peak"]);
  };
  addRes("Qdrant CPU", res.qdrantPeakCpuPercent, formatCpuHighest, "percent → cores");
  addRes("Qdrant Memory", res.qdrantPeakMemoryBytes, formatBytesHighest, "bytes");
  addRes("Qdrant Storage", res.qdrantStorageBytes, formatBytesHighest, "bytes");
  addRes("Host CPU", res.hostPeakCpuPercent, formatCpuHighest, "percent → cores");
  addRes("Host Memory", res.hostPeakMemoryBytes, formatBytesHighest, "bytes");
  addRes("LoadGen CPU", res.loadGeneratorPeakCpuPercent, formatCpuHighest, "percent → cores");
  addRes("LoadGen RSS", res.loadGeneratorMaxRssBytes, formatBytesHighest, "bytes");
  if (res.unavailable?.length) aoa.push(["Unavailable Resources", res.unavailable.join("; "), "", "See Warnings sheet"]);
  aoa.push([""]);
  // Limitations
  const hasLimitations = !report.accuracy.available || (res.unavailable && res.unavailable.length > 0) || report.environmentNotes.length > 0;
  if (hasLimitations) {
    aoa.push(sectionHeader("RUN LIMITATIONS", 4));
    aoa.push(["Category", "Detail", "", "Impact"]);
    if (!report.accuracy.available) aoa.push(["Accuracy", report.accuracy.reason ?? "Unavailable", "", "Accuracy not computed; see Warnings sheet"]);
    if (res.unavailable?.length) aoa.push(["Host Metrics", res.unavailable.join("; "), "", "Missing measurements affect resource interpretation"]);
    for (const note of report.environmentNotes) aoa.push(["Environment", note, "", "May affect interpretation"]);
    aoa.push([""]);
  } else {
    aoa.push(sectionHeader("RUN LIMITATIONS", 4));
    aoa.push(["No limitations reported for this run."]);
    aoa.push([""]);
  }
  // Navigation
  aoa.push(sectionHeader("NAVIGATION — SUPPORTING SHEETS", 4));
  aoa.push(["Sheet", "Purpose", "Link", ""]);
  aoa.push(["Performance", "Throughput, latency, ingest phases", hyperlinkFormula("Performance", "Go to Performance"), "KPI and phase data"]);
  aoa.push(["Resources", "Time-series charts and plot-ready data", hyperlinkFormula("Resources", "Go to Resources"), "CPU/memory/storage over time"]);
  aoa.push(["Configuration", "Requested vs effective settings", hyperlinkFormula("Configuration", "Go to Configuration"), "Reproducibility"]);
  aoa.push(["Warnings and Data Quality", "Accuracy, unavailable, env notes", hyperlinkFormula("Warnings and Data Quality", "Go to Warnings"), "Caveats"]);
  aoa.push(["Raw Data", "Authorized JSON source values", hyperlinkFormula("Raw Data", "Go to Raw Data"), "Traceable source"]);
  const ws = aoaToSheet(aoa);
  // Adjust column widths for readability
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 28 };
    ws["!cols"][1] = { wch: 36 };
    ws["!cols"][2] = { wch: 18 };
    ws["!cols"][3] = { wch: 40 };
  }
  // Merges for titles and section headers (span across 4 columns)
  const merges: XLSX.Range[] = [];
  const mergeRow = (r: number) => merges.push({ s: { r, c: 0 }, e: { r, c: 3 } });
  // Title rows 0,1,3, etc. Identify rows where first col is section header or title
  aoa.forEach((row, idx) => {
    const first = String(row[0] ?? "");
    if (first.startsWith("Q-Bench Run Brief") || first === "" || first.startsWith("RUN ") || first.startsWith("PERFORMANCE SUMMARY") || first.startsWith("KEY PERFORMANCE") || first.startsWith("RESOURCE PEAKS") || first.startsWith("RUN LIMITATIONS") || first.startsWith("NAVIGATION") || first.startsWith("Performance summary:")) {
      // Only merge rows that are headers/titles spanning
      if (row[1] === "" && row[2] === "" && row[3] === "") {
        // It's a section header row with single value
        if (first.startsWith("RUN ") || first.startsWith("PERFORMANCE") || first.startsWith("KEY ") || first.startsWith("RESOURCE") || first.startsWith("NAVIGATION")) {
          // Keep as header but merge to span
          mergeRow(idx);
        }
      }
    }
    if (idx === 0 || idx === 1) mergeRow(idx);
  });
  // Also merge the neutral summary row which is single cell
  const summaryIdx = aoa.findIndex((r) => typeof r[0] === "string" && (r[0] as string).startsWith("Run ") && (r[0] as string).includes("completed with status"));
  if (summaryIdx !== -1) mergeRow(summaryIdx);
  if (merges.length) ws["!merges"] = merges;
  // Freeze after header rows for readability
  ws["!freeze"] = { xSplit: "0", ySplit: "2", topLeftCell: "A3", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

function buildPerformanceSheet(report: Report): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  aoa.push(["Q-Bench Performance — Throughput and Latency"]);
  aoa.push(["Run", report.runId]);
  aoa.push([""]);
  aoa.push(sectionHeader("THROUGHPUT (QUERIES PER SECOND) — DISTINCT KPI", 4));
  aoa.push(["Metric", "Value", "Unit", "Notes"]);
  if (report.benchmark) {
    aoa.push(["Throughput", formatThroughputHighest(report.benchmark.throughputQps), "qps", "Do not compare latency on same axis"]);
  } else {
    aoa.push(["Throughput", "Unavailable", "qps", "Benchmark data not present"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("LATENCY PERCENTILES (MILLISECONDS) — TABLE, NOT HISTOGRAM", 4));
  aoa.push(["Percentile", "Value", "Unit", "Notes"]);
  if (report.benchmark) {
    const l = report.benchmark.latency;
    aoa.push(["Mean", formatDurationHighest(l.meanMs / 1000), "ms", `Sample count ${l.count}`]);
    aoa.push(["p50", formatDurationHighest(l.p50Ms / 1000), "ms", ""]);
    aoa.push(["p95", formatDurationHighest(l.p95Ms / 1000), "ms", ""]);
    aoa.push(["p99", formatDurationHighest(l.p99Ms / 1000), "ms", ""]);
    aoa.push(["Max", formatDurationHighest(l.maxMs / 1000), "ms", ""]);
    aoa.push(["Latency chart", "See latency percentiles table above; histogram not inferred from summary", "", "Do not draw histogram from percentiles"]);
  } else {
    aoa.push(["Latency", "Unavailable", "ms", "Benchmark data not present"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("BENCHMARK PHASE METRICS", 4));
  aoa.push(["Metric", "Value", "Unit", "Notes"]);
  if (report.benchmark) {
    aoa.push(["Queries", formatCountHighest(report.benchmark.queries), "queries", ""]);
    aoa.push(["Errors", String(report.benchmark.errors), "errors", ""]);
    aoa.push(["Parallel", String(report.benchmark.parallel), "parallel workers", ""]);
    aoa.push(["Duration", formatDurationHighest(report.benchmark.durationSeconds), "s", "Benchmark duration only; not additive with ingest"]);
    aoa.push(["Sample Count", formatCountHighest(report.benchmark.latency.count), "samples", ""]);
  } else {
    aoa.push(["Benchmark", "Unavailable", "", "No benchmark data"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("INGEST PHASES", 4));
  aoa.push(["Metric", "Value", "Unit", "Notes"]);
  if (report.ingest) {
    aoa.push(["Points", formatCountHighest(report.ingest.points), "points", "Ingested"]);
    aoa.push(["Indexed Vectors", formatCountHighest(report.ingest.indexedVectorCount), "vectors", "Indexed"]);
    if (report.ingest.points !== report.ingest.indexedVectorCount) {
      aoa.push(["Difference", String(report.ingest.points - report.ingest.indexedVectorCount), "vectors", "Review without asserting data loss unless backend confirms"]);
    }
    aoa.push(["Upload Duration", formatDurationHighest(report.ingest.uploadSeconds), "s", ""]);
    aoa.push(["Indexing Duration", formatDurationHighest(report.ingest.indexingSeconds), "s", "Phases labeled; not implied additive if overlapping"]);
  } else {
    aoa.push(["Ingest", "Unavailable", "", "No ingest data"]);
  }
  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 22 };
    ws["!cols"][1] = { wch: 20 };
    ws["!cols"][2] = { wch: 12 };
    ws["!cols"][3] = { wch: 44 };
  }
  const merges: XLSX.Range[] = [{ s: { r: 0, c: 0 }, e: { r: 0, c: 3 } }];
  // Merge section headers
  aoa.forEach((row, idx) => {
    const first = String(row[0] ?? "");
    if (first.startsWith("THROUGHPUT") || first.startsWith("LATENCY") || first.startsWith("BENCHMARK") || first.startsWith("INGEST")) {
      merges.push({ s: { r: idx, c: 0 }, e: { r: idx, c: 3 } });
    }
  });
  ws["!merges"] = merges;
  ws["!freeze"] = { xSplit: "0", ySplit: "1", topLeftCell: "A2", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

function buildResourcesSheet(report: Report): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  aoa.push(["Q-Bench Resources — Telemetry Over Time"]);
  aoa.push(["Run", report.runId]);
  aoa.push(["Note", "Values above 100% for CPU are valid for multi-core usage; not clamped. Core equivalents labeled explicitly."]);
  aoa.push([""]);
  aoa.push(sectionHeader("PEAK VALUES (OBSERVED, NOT AVERAGES)", 4));
  aoa.push(["Metric", "Value", "Unit", "Notes"]);
  const r = report.resources;
  const addPeak = (name: string, val: number | undefined, fmt: (n: number) => string, unit: string) => {
    if (val === undefined) aoa.push([name, "Unavailable", unit, r.unavailable?.join("; ") ?? ""]);
    else aoa.push([name, fmt(val), unit, "Observed peak"]);
  };
  addPeak("Qdrant Peak CPU", r.qdrantPeakCpuPercent, formatCpuHighest, "percent → cores");
  addPeak("Qdrant Peak Memory", r.qdrantPeakMemoryBytes, formatBytesHighest, "bytes");
  addPeak("Qdrant Storage", r.qdrantStorageBytes, formatBytesHighest, "bytes");
  addPeak("Host Peak CPU", r.hostPeakCpuPercent, formatCpuHighest, "percent → cores");
  addPeak("Host Peak Memory", r.hostPeakMemoryBytes, formatBytesHighest, "bytes");
  addPeak("LoadGen Peak CPU", r.loadGeneratorPeakCpuPercent, formatCpuHighest, "percent → cores");
  addPeak("LoadGen RSS", r.loadGeneratorMaxRssBytes, formatBytesHighest, "bytes");
  if (r.unavailable?.length) aoa.push(["Unavailable", r.unavailable.join("; "), "", "Backend-provided reason"]);
  aoa.push([""]);
  aoa.push(sectionHeader("TIME-SERIES — PLOT-READY DATA (ELAPSED TIME OR ISO TIMESTAMP)", 4));
  aoa.push(["Timestamps use elapsed time from first sample and ISO timestamp; Qdrant and LoadGen CPU plotted separately with explicit labels."]);
  // Headers for plot-ready table (same as legacy but with explicit units note)
  const headers = [
    "Timestamp (ISO)",
    "Elapsed",
    "Qdrant CPU",
    "Qdrant Mem",
    "Qdrant Mem Limit",
    "Block Read",
    "Block Write",
    "Disk Used",
    "Disk Free",
    "Qdrant Storage",
    "Disk Read",
    "Disk Write",
    "LoadGen CPU",
    "LoadGen RSS",
    "Host CPU",
    "Host Mem Used",
    "Host Mem Total",
  ];
  aoa.push(headers);
  // Data rows
  const startMs = report.timeSeries.length ? new Date(report.timeSeries[0].time).getTime() : null;
  if (report.timeSeries.length === 0) {
    aoa.push(["No time series data", "Unavailable", ...Array(headers.length - 2).fill("Unavailable")]);
  } else {
    for (const s of report.timeSeries) {
      const tMs = new Date(s.time).getTime();
      const elapsed = startMs !== null && !Number.isNaN(tMs) ? (tMs - startMs) / 1000 : "";
      aoa.push([
        formatISO(s.time),
        typeof elapsed === "number" ? formatDurationHighest(elapsed) : "Unavailable",
        s.qdrant?.cpuPercent !== undefined ? formatCpuHighest(s.qdrant.cpuPercent) : "Unavailable",
        s.qdrant?.memoryBytes !== undefined ? formatBytesHighest(s.qdrant.memoryBytes) : "Unavailable",
        s.qdrant?.memoryLimitBytes !== undefined ? formatBytesHighest(s.qdrant.memoryLimitBytes) : "Unavailable",
        s.qdrant?.blockReadBytes !== undefined ? formatBytesHighest(s.qdrant.blockReadBytes) : "Unavailable",
        s.qdrant?.blockWriteBytes !== undefined ? formatBytesHighest(s.qdrant.blockWriteBytes) : "Unavailable",
        s.disk?.dataDirFsUsedBytes !== undefined ? formatBytesHighest(s.disk.dataDirFsUsedBytes) : "Unavailable",
        s.disk?.dataDirFsFreeBytes !== undefined ? formatBytesHighest(s.disk.dataDirFsFreeBytes) : "Unavailable",
        s.disk?.qdrantStorageBytes !== undefined ? formatBytesHighest(s.disk.qdrantStorageBytes) : "Unavailable",
        s.disk?.readBytes !== undefined ? formatBytesHighest(s.disk.readBytes) : "Unavailable",
        s.disk?.writeBytes !== undefined ? formatBytesHighest(s.disk.writeBytes) : "Unavailable",
        s.loadGenerator?.cpuPercent !== undefined ? formatCpuHighest(s.loadGenerator.cpuPercent) : "Unavailable",
        s.loadGenerator?.maxRssBytes !== undefined ? formatBytesHighest(s.loadGenerator.maxRssBytes) : "Unavailable",
        s.host?.cpuPercent !== undefined ? formatCpuHighest(s.host.cpuPercent) : "Unavailable",
        s.host?.memoryUsedBytes !== undefined ? formatBytesHighest(s.host.memoryUsedBytes) : "Unavailable",
        s.host?.memoryTotalBytes !== undefined ? formatBytesHighest(s.host.memoryTotalBytes) : "Unavailable",
      ]);
    }
  }
  const ws = aoaToSheet(aoa);
  // Override autofilter to target the plot-ready table header (last header row), not first title row
  const headerRowIdx = aoa.findIndex((row) => row[0] === "Timestamp (ISO)");
  if (headerRowIdx !== -1) {
    ws["!autofilter"] = { ref: XLSX.utils.encode_range({ s: { r: headerRowIdx, c: 0 }, e: { r: headerRowIdx, c: headers.length - 1 } }) };
  }
  if (ws["!cols"]) {
    ws["!cols"] = headers.map(() => ({ wch: 18 }));
    ws["!cols"][0] = { wch: 26 };
  }
  // Merges for titles
  ws["!merges"] = [
    { s: { r: 0, c: 0 }, e: { r: 0, c: 3 } },
    { s: { r: 2, c: 0 }, e: { r: 2, c: 3 } },
  ];
  ws["!freeze"] = { xSplit: "0", ySplit: "4", topLeftCell: "A5", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

function buildSingleRunConfigurationSheet(report: Report, hostInfo: HostInfo | null | undefined): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  aoa.push([`Q-Bench Configuration — ${report.runId}`]);
  aoa.push(["This sheet preserves requested overrides and effective settings for reproducibility. Empty overrides are shown as empty, not as explicit defaults."]);
  aoa.push([""]);
  aoa.push(sectionHeader("DATASET METADATA", 4));
  aoa.push(["Category", "Parameter", "Value", "Source / Notes"]);
  aoa.push(["Dataset", "id", report.dataset.id, "Checksum distinguishes version"]);
  aoa.push(["Dataset", "version", report.dataset.version, ""]);
  aoa.push(["Dataset", "checksum", report.dataset.checksum, "Integrity"]);
  for (const v of report.dataset.vectors) {
    aoa.push(["Dataset Vector", `${v.name} kind`, v.kind, ""]);
    if (v.dimensions) aoa.push(["Dataset Vector", `${v.name} dimensions`, String(v.dimensions), ""]);
    if (v.distance) aoa.push(["Dataset Vector", `${v.name} distance`, v.distance, ""]);
    if (v.sparse) {
      if (v.sparse.encoder) aoa.push(["Dataset Vector", `${v.name} encoder`, v.sparse.encoder, ""]);
      if (v.sparse.model) aoa.push(["Dataset Vector", `${v.name} model`, v.sparse.model, ""]);
      if (v.sparse.version) aoa.push(["Dataset Vector", `${v.name} version`, v.sparse.version, ""]);
      if (v.sparse.tokenizer) aoa.push(["Dataset Vector", `${v.name} tokenizer`, v.sparse.tokenizer, ""]);
      if (v.sparse.vocabulary) aoa.push(["Dataset Vector", `${v.name} vocabulary`, v.sparse.vocabulary, ""]);
      if (v.sparse.idf) aoa.push(["Dataset Vector", `${v.name} idf`, v.sparse.idf, "IDF applied exactly once per manifest"]);
    }
  }
  if (report.dataset.sparseProfile) {
    const sp = report.dataset.sparseProfile;
    if (sp.encoder) aoa.push(["Sparse Profile", "encoder", sp.encoder, ""]);
    if (sp.model) aoa.push(["Sparse Profile", "model", sp.model, ""]);
    if (sp.version) aoa.push(["Sparse Profile", "version", sp.version, ""]);
    if (sp.tokenizer) aoa.push(["Sparse Profile", "tokenizer", sp.tokenizer, ""]);
    if (sp.vocabulary) aoa.push(["Sparse Profile", "vocabulary", sp.vocabulary, ""]);
    if (sp.idf) aoa.push(["Sparse Profile", "idf", sp.idf, ""]);
  }
  if (report.dataset.hybridProfile) {
    const hp = report.dataset.hybridProfile;
    if (hp.fusion) aoa.push(["Hybrid Profile", "fusion", hp.fusion, "Backend-defined fusion, RRF baseline"]);
    if (hp.prefetchLimit) aoa.push(["Hybrid Profile", "prefetchLimit", String(hp.prefetchLimit), ""]);
    if (hp.denseVector) aoa.push(["Hybrid Profile", "denseVector", hp.denseVector, ""]);
    if (hp.sparseVector) aoa.push(["Hybrid Profile", "sparseVector", hp.sparseVector, ""]);
  }
  if (report.dataset.groundTruth) {
    aoa.push(["GroundTruth", "neighbors", String(report.dataset.groundTruth.neighbors), ""]);
    aoa.push(["GroundTruth", "filtered", String(report.dataset.groundTruth.filtered), report.dataset.groundTruth.filtered ? "Filtered ground truth" : "Unfiltered ground truth"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("DEPLOYMENT, QUERY, FILTER, QUANTIZATION", 4));
  aoa.push(["Category", "Parameter", "Value", "Source"]);
  aoa.push(["Deployment", "mode", report.resolved.deploymentMode, report.config.deployment ? JSON.stringify(report.config.deployment) : ""]);
  aoa.push(["Query", "queryType", report.resolved.queryType, `Payload ${report.config.queryType}`]);
  aoa.push(["Filter", "filterMode", report.resolved.filterMode, `Payload ${report.config.filterMode}`]);
  const quantTech = report.resolved.quantization?.technique ?? report.config.quantization?.technique ?? "none";
  aoa.push(["Quantization", "technique", quantTech ?? "none", "Effective vs requested below"]);
  // Quantization options (preserve always_ram etc.)
  if (report.resolved.quantization?.options) {
    for (const [k, v] of Object.entries(report.resolved.quantization.options)) aoa.push(["Resolved Quantization", k, String(v), "effective"]);
  }
  if (report.config.quantization?.effective) {
    for (const [k, v] of Object.entries(report.config.quantization.effective)) {
      if (!report.resolved.quantization?.options || !(k in report.resolved.quantization.options)) aoa.push(["Quantization Effective", k, String(v), "effective"]);
    }
  }
  if (report.config.quantization?.overrides && Object.keys(report.config.quantization.overrides).length) {
    for (const [k, v] of Object.entries(report.config.quantization.overrides)) aoa.push(["Quantization Override", k, String(v), "override (user requested)"]);
  } else {
    aoa.push(["Quantization Override", "(none)", "Unavailable", "No user overrides; effective values are defaults"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("INDEX SETTINGS — OVERRIDES vs EFFECTIVE", 4));
  aoa.push(["Category", "Parameter", "Value", "Source"]);
  for (const [k, v] of Object.entries(report.resolved.index ?? {})) aoa.push(["Resolved Index", k, String(v), "effective"]);
  for (const [k, v] of Object.entries(report.config.index.effective ?? {})) {
    if (!(k in (report.resolved.index ?? {}))) aoa.push(["Index Effective", k, String(v), "effective"]);
  }
  if (Object.keys(report.config.index.overrides ?? {}).length) {
    for (const [k, v] of Object.entries(report.config.index.overrides ?? {})) aoa.push(["Index Override", k, String(v), "override"]);
  } else {
    aoa.push(["Index Override", "(none)", "Unavailable", "No user overrides"]);
  }
  aoa.push(["Index", "payloadIndexFields", (report.config.index.payloadIndexFields ?? []).join(", ") || "Unavailable", (report.resolved.payloadIndexFields as unknown as string[] | null)?.join(", ") ?? ""]);
  aoa.push([""]);
  aoa.push(sectionHeader("QUERY SETTINGS — PRESERVE QUANTIZATION OPTIONS", 4));
  aoa.push(["Category", "Parameter", "Value", "Source"]);
  for (const [k, v] of Object.entries(report.resolved.query ?? {})) aoa.push(["Resolved Query", k, String(v), "effective; includes quantization_oversampling, quantization_rescore when present"]);
  for (const [k, v] of Object.entries(report.config.query.effective ?? {})) {
    if (!(k in (report.resolved.query ?? {}))) aoa.push(["Query Effective", k, String(v), "effective"]);
  }
  if (Object.keys(report.config.query.overrides ?? {}).length) {
    for (const [k, v] of Object.entries(report.config.query.overrides ?? {})) aoa.push(["Query Override", k, String(v), "override"]);
  } else {
    aoa.push(["Query Override", "(none)", "Unavailable", "No user overrides"]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("VERSIONS AND TIMESTAMPS", 4));
  aoa.push(["Category", "Parameter", "Value", "Notes"]);
  aoa.push(["Version", "specVersion", report.specVersion, ""]);
  aoa.push(["Version", "schemaVersion", report.config.schemaVersion, ""]);
  aoa.push(["Version", "qdrantVersion", report.qdrantVersion ?? report.config.qdrantVersion ?? "Unavailable", ""]);
  aoa.push(["Version", "qdrantImage", report.qdrantImage ?? "Unavailable", ""]);
  aoa.push(["Execution", "executionMode", report.executionMode, ""]);
  aoa.push(["Time", "startedAt", report.startedAt ? formatISO(report.startedAt) : "Unavailable", "ISO 8601"]);
  aoa.push(["Time", "finishedAt", report.finishedAt ? formatISO(report.finishedAt) : "Unavailable", "ISO 8601"]);
  aoa.push([""]);
  aoa.push(sectionHeader("MACHINE SPECS (FROM /host-info AT EXPORT TIME)", 4));
  aoa.push(["Property", "Value", "Notes", ""]);
  if (!hostInfo) {
    aoa.push(["Host Info", "Unavailable", "Backend did not return /host-info; check backend availability", ""]);
  } else {
    const push = (prop: string, value: string | number, notes = "") => aoa.push([prop, value, notes, ""]);
    push("Hostname", hostInfo.hostname || "—");
    push("OS", hostInfo.os);
    push("Arch", hostInfo.arch);
    push("CPU Cores", String(hostInfo.cpuCores));
    if (hostInfo.cpuModel) push("CPU Model", hostInfo.cpuModel);
    if (hostInfo.memoryTotalBytes) push("Memory Total", formatBytesHighest(hostInfo.memoryTotalBytes));
    if (hostInfo.memoryAvailableBytes) push("Memory Available", formatBytesHighest(hostInfo.memoryAvailableBytes));
    if (hostInfo.diskTotalBytes) push("Disk Total", formatBytesHighest(hostInfo.diskTotalBytes));
    if (hostInfo.diskFreeBytes) push("Disk Free", formatBytesHighest(hostInfo.diskFreeBytes));
    if (hostInfo.diskUsedBytes) push("Disk Used", formatBytesHighest(hostInfo.diskUsedBytes));
    if (hostInfo.goVersion) push("Go Version", hostInfo.goVersion);
    if (hostInfo.qdrantCpus) push("Qdrant CPUs Limit", hostInfo.qdrantCpus);
    if (hostInfo.qdrantMemory) push("Qdrant Memory Limit", hostInfo.qdrantMemory);
    push("Info Source", "GET /api/v1/host-info", "Fetched at export time");
  }
  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 24 };
    ws["!cols"][1] = { wch: 28 };
    ws["!cols"][2] = { wch: 36 };
    ws["!cols"][3] = { wch: 30 };
  }
  ws["!merges"] = [{ s: { r: 0, c: 0 }, e: { r: 0, c: 3 } }, { s: { r: 1, c: 0 }, e: { r: 1, c: 3 } }];
  ws["!freeze"] = { xSplit: "0", ySplit: "2", topLeftCell: "A3", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

function buildWarningsSheet(report: Report): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  aoa.push([`Q-Bench Warnings and Data Quality — ${report.runId}`]);
  aoa.push(["This sheet explains caveats using exact backend-provided text. Missing values are labeled, not converted to zero."]);
  aoa.push([""]);
  aoa.push(sectionHeader("ACCURACY", 4));
  aoa.push(["Field", "Value", "Unit", "Notes"]);
  aoa.push(["Available", report.accuracy.available ? "true" : "false", "", report.accuracy.available ? "Computed" : "Not computed"]);
  if (report.accuracy.available) {
    aoa.push(["K", report.accuracy.k !== undefined ? String(report.accuracy.k) : "Unavailable", "", ""]);
    aoa.push(["Queries Scored", report.accuracy.queries !== undefined ? formatCountHighest(report.accuracy.queries) : "Unavailable", "", ""]);
    aoa.push(["Skipped Queries", report.accuracy.skippedQueries !== undefined ? String(report.accuracy.skippedQueries) : "Unavailable", "", ""]);
    aoa.push(["Mean Recall", report.accuracy.meanRecall !== undefined ? String(report.accuracy.meanRecall) : "Unavailable", "", ""]);
    aoa.push(["Mean NDCG", report.accuracy.meanNdcg !== undefined ? String(report.accuracy.meanNdcg) : "Unavailable", "", ""]);
  } else {
    aoa.push(["Reason", report.accuracy.reason ?? "Unavailable", "", "Exact backend reason; do not infer"]);
    if (report.accuracy.reason && report.accuracy.reason.includes("ground truth")) {
      aoa.push(["Interpretation", "Run and ground truth filter settings do not match; accuracy omitted per backend logic", "", "Not a failure"]);
    }
  }
  aoa.push([""]);
  aoa.push(sectionHeader("UNAVAILABLE MEASUREMENTS", 4));
  aoa.push(["Resource", "Reason", "", ""]);
  if (report.resources.unavailable?.length) {
    for (const u of report.resources.unavailable) aoa.push([u, "Backend listed as unavailable", "", "See Resources sheet for missing series"]);
  } else {
    aoa.push(["(none)", "All resource measurements reported as available by backend", "", ""]);
  }
  // Explicit per-field unavailable checks
  const checkUnavailable = (label: string, val: unknown) => {
    if (val === undefined) aoa.push([label, "Unavailable", "", "Field not present in report JSON"]);
  };
  checkUnavailable("hostPeakCpuPercent", report.resources.hostPeakCpuPercent);
  checkUnavailable("hostPeakMemoryBytes", report.resources.hostPeakMemoryBytes);
  checkUnavailable("qdrantPeakCpuPercent", report.resources.qdrantPeakCpuPercent);
  aoa.push([""]);
  aoa.push(sectionHeader("ENVIRONMENT NOTES (AFFECT INTERPRETATION)", 4));
  if (report.environmentNotes.length) {
    for (const n of report.environmentNotes) aoa.push([n, "", "", "From backend; see Configuration sheet for context"]);
  } else {
    aoa.push(["No environment notes for this run.", "", "", ""]);
  }
  aoa.push([""]);
  aoa.push(sectionHeader("WARNINGS AND ERRORS (VERBATIM)", 4));
  aoa.push(["Type", "Message", "", ""]);
  if (report.warnings.length) for (const w of report.warnings) aoa.push(["Warning", w, "", ""]);
  else aoa.push(["Warning", "Unavailable", "", "No warnings reported"]);
  if (report.errors.length) for (const e of report.errors) aoa.push(["Error", e, "", ""]);
  else aoa.push(["Error", "Unavailable", "", "No errors reported"]);
  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 22 };
    ws["!cols"][1] = { wch: 60 };
    ws["!cols"][2] = { wch: 14 };
    ws["!cols"][3] = { wch: 36 };
  }
  ws["!merges"] = [{ s: { r: 0, c: 0 }, e: { r: 0, c: 3 } }, { s: { r: 1, c: 0 }, e: { r: 1, c: 3 } }];
  ws["!freeze"] = { xSplit: "0", ySplit: "2", topLeftCell: "A3", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

function buildRawDataSheet(report: Report): XLSX.WorkSheet {
  const aoa: unknown[][] = [];
  aoa.push([`Q-Bench Raw Data — ${report.runId}`]);
  aoa.push(["This sheet preserves authorized JSON source values; charts and summaries do not replace traceable data."]);
  aoa.push([""]);
  aoa.push(sectionHeader("SUMMARY JSON PRESERVED", 4));
  aoa.push(["Field", "JSON Value", "Notes", ""]);
  const addJson = (field: string, value: unknown) => {
    aoa.push([field, value === undefined ? "Unavailable" : JSON.stringify(value), "From /api/v1/runs/{id}/report", ""]);
  };
  addJson("runId", report.runId);
  addJson("specVersion", report.specVersion);
  addJson("status", report.status);
  addJson("startedAt", report.startedAt);
  addJson("finishedAt", report.finishedAt);
  addJson("qdrantVersion", report.qdrantVersion);
  addJson("qdrantImage", report.qdrantImage);
  addJson("executionMode", report.executionMode);
  addJson("environmentNotes", report.environmentNotes);
  addJson("config", report.config);
  addJson("resolved", report.resolved);
  addJson("dataset", report.dataset);
  addJson("ingest", report.ingest);
  addJson("benchmark", report.benchmark);
  addJson("accuracy", report.accuracy);
  addJson("resources", report.resources);
  addJson("warnings", report.warnings);
  addJson("errors", report.errors);
  addJson("timeSeries length", report.timeSeries.length);
  // Full JSON pretty printed as wrapped cell
  aoa.push([""]);
  aoa.push(sectionHeader("FULL REPORT JSON (PRETTY PRINTED, WRAPPED)", 4));
  try {
    const pretty = JSON.stringify(report, null, 2);
    // Split into chunks of ~32000 chars to avoid Excel cell limit (32767)
    const maxChunk = 32000;
    for (let i = 0; i < pretty.length; i += maxChunk) {
      const chunk = pretty.slice(i, i + maxChunk);
      aoa.push([i === 0 ? "report.json" : `report.json (cont ${i / maxChunk + 1})`, chunk, "Authorized source; do not edit chart data without updating this source", ""]);
    }
  } catch {
    aoa.push(["report.json", "Unavailable", "Failed to stringify", ""]);
  }
  const ws = aoaToSheet(aoa);
  if (ws["!cols"]) {
    ws["!cols"][0] = { wch: 22 };
    ws["!cols"][1] = { wch: 80 };
    ws["!cols"][2] = { wch: 30 };
    ws["!cols"][3] = { wch: 18 };
  }
  ws["!merges"] = [{ s: { r: 0, c: 0 }, e: { r: 0, c: 3 } }, { s: { r: 1, c: 0 }, e: { r: 1, c: 3 } }];
  // Enable text wrap for JSON cells via style if supported; fallback to wide column
  ws["!freeze"] = { xSplit: "0", ySplit: "2", topLeftCell: "A3", activePane: "bottomLeft", state: "frozen" } as unknown as XLSX.WorkSheet["!freeze"];
  return ws;
}

export interface BuildWorkbookOptions {
  reports: Report[];
  hostInfo?: HostInfo | null;
}

/**
 * Build an Excel workbook for the given reports.
 * All generation happens in-browser; no server workbook creation.
 * Returns a SheetJS WorkBook object; caller writes to ArrayBuffer.
 */
export function buildWorkbook({ reports, hostInfo }: BuildWorkbookOptions): XLSX.WorkBook {
  if (reports.length === 0) throw new Error("No reports to export");
  // For single-run we allow non-completed but handle gracefully; multi-run still requires completed for meaningful comparison.
  const isSingle = reports.length === 1;
  if (!isSingle) {
    for (const r of reports) {
      if (r.status !== "completed") throw new Error(`Run ${r.runId} is not completed (status: ${r.status})`);
    }
  } else {
    // Single-run: do not crash on missing fields; status can be any, but report must be present.
    if (!reports[0].runId) throw new Error("Report missing runId");
  }

  const wb = XLSX.utils.book_new();
  const usedNames = new Set<string>();

  if (isSingle) {
    const r = reports[0];
    // Tab order per PRD: Run Brief → Performance → Resources → Configuration → Warnings → Raw Data
    const briefName = sanitizeSheetName("Run Brief", usedNames);
    usedNames.add(briefName);
    XLSX.utils.book_append_sheet(wb, buildRunBriefSheet(r, hostInfo), briefName);

    const perfName = sanitizeSheetName("Performance", usedNames);
    usedNames.add(perfName);
    XLSX.utils.book_append_sheet(wb, buildPerformanceSheet(r), perfName);

    const resName = sanitizeSheetName("Resources", usedNames);
    usedNames.add(resName);
    XLSX.utils.book_append_sheet(wb, buildResourcesSheet(r), resName);

    const confName = sanitizeSheetName("Configuration", usedNames);
    usedNames.add(confName);
    XLSX.utils.book_append_sheet(wb, buildSingleRunConfigurationSheet(r, hostInfo), confName);

    const warnName = sanitizeSheetName("Warnings and Data Quality", usedNames);
    usedNames.add(warnName);
    XLSX.utils.book_append_sheet(wb, buildWarningsSheet(r), warnName);

    const rawName = sanitizeSheetName("Raw Data", usedNames);
    usedNames.add(rawName);
    XLSX.utils.book_append_sheet(wb, buildRawDataSheet(r), rawName);

    // Workbook properties
    wb.Props = {
      Title: `Q-Bench Export - ${r.runId}`,
      CreatedDate: new Date(),
    };
    return wb;
  }

  // Machine Specs (first sheet for visibility) — multi-run path unchanged
  const machineName = sanitizeSheetName("Machine Specs", usedNames);
  usedNames.add(machineName);
  XLSX.utils.book_append_sheet(wb, buildMachineSpecsSheet(hostInfo), machineName);

  // Summary
  const summaryName = sanitizeSheetName("Runs Summary", usedNames);
  usedNames.add(summaryName);
  const summarySheet = buildSummarySheet(reports);
  XLSX.utils.book_append_sheet(wb, summarySheet, summaryName);

  // Per-run sheets
  for (const report of reports) {
    // Keep readable prefix while respecting 31-char limit per suffix
    const configBase = truncateForSuffix(report.runId, " Config", 24);
    const configName = sanitizeSheetName(configBase, usedNames);
    usedNames.add(configName);
    XLSX.utils.book_append_sheet(wb, buildConfigSheet(report), configName);

    const resultsBase = truncateForSuffix(report.runId, " Results", 23);
    const resultsName = sanitizeSheetName(resultsBase, usedNames);
    usedNames.add(resultsName);
    XLSX.utils.book_append_sheet(wb, buildResultsSheet(report), resultsName);

    const tsBase = truncateForSuffix(report.runId, " TimeSeries", 20);
    const tsSheets = buildTimeSeriesSheets(report, tsBase, usedNames);
    for (const { name, sheet } of tsSheets) {
      XLSX.utils.book_append_sheet(wb, sheet, name);
    }
  }

  // Workbook properties
  wb.Props = {
    Title: `Q-Bench Export - ${reports.length} runs`,
    CreatedDate: new Date(),
  };

  return wb;
}

export function workbookToArrayBuffer(wb: XLSX.WorkBook): ArrayBuffer {
  const out = XLSX.write(wb, { type: "array", bookType: "xlsx" });
  // XLSX.write with type array returns Uint8Array or ArrayBuffer depending on version
  if (out instanceof ArrayBuffer) return out;
  // Convert Uint8Array to ArrayBuffer slice
  const u8 = out as unknown as Uint8Array;
  return u8.buffer.slice(u8.byteOffset, u8.byteOffset + u8.byteLength) as ArrayBuffer;
}

export function generateFilename(count: number): string {
  const ts = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
  return `qbench-export-${ts}-${count}run${count === 1 ? "" : "s"}.xlsx`;
}

export async function downloadWorkbook(wb: XLSX.WorkBook, filename: string): Promise<string> {
  const buffer = workbookToArrayBuffer(wb);
  const blob = new Blob([buffer], {
    type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  // Revoke after a short delay to allow download to start (spec says revoke URLs)
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
  return url;
}

// For tests: expose internals
export const _internals = {
  toCell,
  formatISO,
  durationSeconds,
  buildSummarySheet,
  buildConfigSheet,
  buildResultsSheet,
  buildTimeSeriesSheets,
  buildMachineSpecsSheet,
  buildRunBriefSheet,
  buildPerformanceSheet,
  buildResourcesSheet,
  buildSingleRunConfigurationSheet,
  buildWarningsSheet,
  buildRawDataSheet,
  formatBytesHighest,
  formatCpuHighest,
  formatDurationHighest,
  formatThroughputHighest,
  formatCountHighest,
};
