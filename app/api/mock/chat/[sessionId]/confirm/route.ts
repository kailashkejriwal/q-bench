import { mockDelay } from "@/lib/mock/delay";
import { mockConfirm, mockDiscard } from "@/lib/mock/chat";
import { mockAuthCheck } from "@/lib/mock/auth";

export async function POST(request: Request, { params }: { params: Promise<{ sessionId: string }> }) {
  await mockDelay(600);
  if (!mockAuthCheck(request)) return Response.json({ code: "token_required", message: "Enter your NuToken to use the assistant." }, { status: 401 });
  const { sessionId } = await params;
  const body = (await request.json().catch(() => null)) as { action?: string; proposalId?: string } | null;
  if (body?.action === "cancel") {
    return mockDiscard(sessionId)
      ? Response.json({ status: "cancelled" })
      : Response.json({ code: "session_not_found", message: "This conversation is no longer available." }, { status: 404 });
  }
  if (body?.action !== "confirm") return Response.json({ code: "bad_request", message: 'action must be "confirm" or "cancel".' }, { status: 400 });
  const res = mockConfirm(sessionId, body.proposalId ?? "");
  if (!res.ok) return Response.json({ code: res.code, message: res.message }, { status: res.status });
  return Response.json({ runId: res.runId, created: res.created, status: res.created ? "queued" : undefined }, { status: res.created ? 201 : 200 });
}
