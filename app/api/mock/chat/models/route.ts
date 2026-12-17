import { mockDelay } from "@/lib/mock/delay";
import { MOCK_MODELS } from "@/lib/mock/chat";
import { mockAuthCheck } from "@/lib/mock/auth";

export async function GET(request: Request) {
  await mockDelay(300);
  if (!mockAuthCheck(request)) return Response.json({ code: "token_required", message: "Enter your NuToken to use the assistant." }, { status: 401 });
  const token = request.headers.get("X-NuToken") ?? "mock-session-token";
  if (token === "invalid-token") {
    return Response.json({ code: "nai_auth", message: "NAI rejected your NuToken; it may be expired or invalid. Enter a new token." }, { status: 401 });
  }
  return Response.json({
    models: MOCK_MODELS.map((m) => ({ ...m, toolSupport: "verified" as const })),
    defaultModel: MOCK_MODELS[0].id,
    unverified: 0,
    diagnostics: { rawCount: MOCK_MODELS.length, offeredCount: MOCK_MODELS.length, filteredNonChat: 0, filteredDuplicate: 0, unverifiedToolCount: 0, source: "mock" },
  });
}
