import { mockDelay } from "@/lib/mock/delay";
import { getMockRun } from "@/lib/mock/runs";

export async function GET(_request: Request, { params }: { params: Promise<{ id: string }> }) {
  await mockDelay(200);
  const { id } = await params;
  const run = getMockRun(id);
  if (!run) return Response.json({ message: "Run not found." }, { status: 404 });
  const { _timers: _t, ...view } = run;
  return Response.json(view);
}
