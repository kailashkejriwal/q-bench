import type { RunView } from "./types";

/**
 * Sort runs newest-first by authoritative creation timestamp descending.
 * Tie-breaker: runId lexicographic ascending for deterministic order.
 * Does not mutate input.
 */
export function sortRuns(runs: RunView[]): RunView[] {
  return [...runs].sort((a, b) => {
    const ta = a.createdAt ? new Date(a.createdAt).getTime() : 0;
    const tb = b.createdAt ? new Date(b.createdAt).getTime() : 0;
    if (tb !== ta) return tb - ta;
    return a.runId.localeCompare(b.runId);
  });
}
