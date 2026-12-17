import { mockReportForRun } from "@/lib/mock/report";
import { getMockRun } from "@/lib/mock/runs";

export async function GET(_request: Request, { params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const run = getMockRun(id);
  if (!run) return Response.json({ message: "Run not found." }, { status: 404 });
  if (run.status !== "completed") return Response.json({ message: "The report is not available yet; it is written when the run finishes." }, { status: 404 });
  return Response.json(mockReportForRun(run));
}
