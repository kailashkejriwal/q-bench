import type { Dataset, DatasetLocalStatus } from "@/lib/types";

/** Mock-only simulation of the service's dataset download lifecycle (downloading → verifying → extracting → ready). */
const DOWNLOAD_MS = 12_000;
const VERIFY_MS = 2_000;
const EXTRACT_MS = 1_500;
const MOCK_VERIFIED_AT = "2026-01-01T00:00:00Z";

const NOT_DOWNLOADED = new Set([
  "deep-image-96-angular",
  "random-range-100-angular-filters",
  "random-match-keyword-100-angular-filters",
  "msmarco-splade-500k",
]);
/** Fails its first checksum verification so the retry path can be exercised. */
const FAILS_FIRST_ATTEMPT = "random-match-keyword-100-angular-filters";

interface Job {
  startedAt: number;
  attempt: number;
}

const store = globalThis as typeof globalThis & { __qbenchMockDownloads?: Map<string, Job> };
const jobs = (store.__qbenchMockDownloads ??= new Map<string, Job>());

export function mockDownloadSize(d: Dataset): number {
  const dims = d.vectors.reduce((n, v) => n + (v.dimensions ?? 100), 0);
  return d.vectorCount * dims * 4;
}

export function mockLocalStatus(d: Dataset, now = Date.now()): DatasetLocalStatus {
  if (!NOT_DOWNLOADED.has(d.id)) return { status: "ready", verifiedAt: MOCK_VERIFIED_AT };
  const total = mockDownloadSize(d);
  const job = jobs.get(d.id);
  if (!job) return { status: "not_downloaded", totalBytes: total };
  const t = now - job.startedAt;
  if (t < DOWNLOAD_MS) {
    return { status: "downloading", phase: "downloading", bytesDownloaded: Math.floor((total * t) / DOWNLOAD_MS), totalBytes: total };
  }
  if (t < DOWNLOAD_MS + VERIFY_MS) return { status: "downloading", phase: "verifying", bytesDownloaded: total, totalBytes: total };
  if (d.id === FAILS_FIRST_ATTEMPT && job.attempt === 1) {
    return { status: "failed", error: "checksum mismatch: archive md5 does not match the catalog (mock failure; retry succeeds)" };
  }
  if (t < DOWNLOAD_MS + VERIFY_MS + EXTRACT_MS) {
    return { status: "downloading", phase: "extracting", bytesDownloaded: total, totalBytes: total };
  }
  return { status: "ready", verifiedAt: new Date(job.startedAt + DOWNLOAD_MS + VERIFY_MS + EXTRACT_MS).toISOString() };
}

/** Idempotent like the service: running or completed downloads are left alone. */
export function startMockDownload(d: Dataset): DatasetLocalStatus {
  const current = mockLocalStatus(d);
  if (current.status === "ready" || current.status === "downloading") return current;
  jobs.set(d.id, { startedAt: Date.now(), attempt: (jobs.get(d.id)?.attempt ?? 0) + 1 });
  return mockLocalStatus(d);
}

export function withMockLocal(d: Dataset): Dataset {
  return { ...d, downloadSizeBytes: mockDownloadSize(d), local: mockLocalStatus(d) };
}
