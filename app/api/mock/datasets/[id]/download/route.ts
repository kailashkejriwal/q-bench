import { mockDatasets } from "@/lib/mock/data";
import { mockDelay } from "@/lib/mock/delay";
import { startMockDownload, withMockLocal } from "@/lib/mock/downloads";

export async function POST(_request: Request, { params }: { params: Promise<{ id: string }> }) {
  await mockDelay(300);
  const { id } = await params;
  const dataset = mockDatasets.find((d) => d.id === id);
  if (!dataset) return Response.json({ message: `unknown dataset "${id}"` }, { status: 404 });
  const local = startMockDownload(dataset);
  return Response.json(withMockLocal(dataset), { status: local.status === "ready" ? 200 : 202 });
}
