import { mockDelay } from "@/lib/mock/delay";
import { MOCK_MODELS, mockChatTurn } from "@/lib/mock/chat";
import { mockAuthCheck } from "@/lib/mock/auth";

export async function POST(request: Request) {
  await mockDelay(700);
  if (!mockAuthCheck(request)) {
    return Response.json({ code: "token_required", message: "Enter your NuToken to use the assistant." }, { status: 401 });
  }
  const body = (await request.json().catch(() => null)) as { message?: string; sessionId?: string; model?: string } | null;
  const message = body?.message?.trim();
  if (!message) return Response.json({ code: "bad_request", message: "Type a message first." }, { status: 400 });
  if (!body?.model) return Response.json({ code: "model_required", message: "Select a model before sending a message." }, { status: 400 });
  if (!MOCK_MODELS.some((m) => m.id === body.model)) {
    return Response.json({ code: "model_unavailable", message: `Model "${body.model}" is not available. Refresh the model list.` }, { status: 400 });
  }
  return Response.json(mockChatTurn(body.sessionId, message));
}
