import { validateConfig } from "@/lib/config";
import { mockSchema } from "@/lib/mock/data";
import { mockDelay } from "@/lib/mock/delay";
import { draftFromPayload } from "@/lib/mock/payload";
import { createMockRun, listMockRuns } from "@/lib/mock/runs";
import type { RunPayload } from "@/lib/types";

export async function GET() {
  await mockDelay(300);
  return Response.json({ runs: listMockRuns() });
}

export async function POST(request: Request) {
  await mockDelay(1200);
  const payload = (await request.json().catch(() => null)) as RunPayload | null;
  if (!payload) return Response.json({ message: "Request body must be JSON." }, { status: 400 });

  if (payload.schemaVersion !== mockSchema.schemaVersion) {
    return Response.json(
      { message: `Schema version ${payload.schemaVersion} is not supported. Reload the page to fetch the latest schema.` },
      { status: 409 },
    );
  }

  const deployment = payload.deployment;
  const fieldErrors = validateConfig(mockSchema, draftFromPayload(payload));
  if (deployment?.mode === "standalone") {
    for (const field of ["shard_number", "replication_factor"]) {
      if (field in deployment) {
        fieldErrors.push({ step: "deployment", field, message: `${field} is only valid for cluster deployments.` });
      }
    }
  }
  if (fieldErrors.length) {
    return Response.json({ message: "The configuration is invalid.", fieldErrors }, { status: 422 });
  }

  const runId = `run_${new Date().toISOString().slice(0, 19).replace(/[-:]/g, "").toLowerCase()}_${crypto.randomUUID().slice(0, 8)}`;
  createMockRun(runId, "queued");
  return Response.json({ runId, status: "queued" }, { status: 201 });
}
