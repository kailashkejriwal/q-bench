import { mockDelay } from "@/lib/mock/delay";
import { cancelMockRun, getMockRun } from "@/lib/mock/runs";

export async function POST(_request: Request, { params }: { params: Promise<{ id: string }> }) {
  await mockDelay(300);
  const { id } = await params;
  const run = getMockRun(id);
  if (!run) return Response.json({ message: "Run not found." }, { status: 404 });
  const cancelled = cancelMockRun(id);
  if (!cancelled) return Response.json({ message: "The run has already finished." }, { status: 409 });
  return Response.json({ status: "cancelled" }, { status: 202 });
}
