import { mockSchema } from "@/lib/mock/data";
import { mockDelay } from "@/lib/mock/delay";

export async function GET() {
  await mockDelay();
  return Response.json(mockSchema);
}
