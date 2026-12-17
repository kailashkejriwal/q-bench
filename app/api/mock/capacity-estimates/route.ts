import { validateConfig } from "@/lib/config";
import { mockSchema } from "@/lib/mock/data";
import { mockDelay } from "@/lib/mock/delay";
import { draftFromPayload } from "@/lib/mock/payload";
import type { CapacityEstimate, RunPayload } from "@/lib/types";

const GiB = 1024 ** 3;

/**
 * Development-only stand-in for the benchmark service's capacity estimator. The numbers are fixed
 * placeholders that ignore the configuration; the response is tagged `source: "mock"` so the UI
 * labels it as such.
 */
export async function POST(request: Request) {
  await mockDelay(800);
  const payload = (await request.json().catch(() => null)) as RunPayload | null;
  if (!payload) return Response.json({ message: "Request body must be JSON." }, { status: 400 });

  const fieldErrors = validateConfig(mockSchema, draftFromPayload(payload));
  if (fieldErrors.length) {
    return Response.json({ message: "The configuration is invalid.", fieldErrors }, { status: 422 });
  }

  const estimate: CapacityEstimate = {
    source: "mock",
    estimatorVersion: "mock-0",
    total: { cpuCores: 4, ramBytes: 8 * GiB, diskBytes: 50 * GiB },
    assumptions: ["Placeholder values from the development mock; they do not depend on the selected configuration."],
    limitations: ["No production capacity estimator is connected. Do not use these values to size a machine."],
  };
  return Response.json(estimate);
}
