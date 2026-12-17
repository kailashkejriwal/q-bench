import { mockDatasets } from "@/lib/mock/data";
import { withMockLocal } from "@/lib/mock/downloads";

export async function GET(_request: Request, { params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const dataset = mockDatasets.find((d) => d.id === id);
  if (!dataset) return Response.json({ message: `unknown dataset "${id}"` }, { status: 404 });
  return Response.json(withMockLocal(dataset));
}
