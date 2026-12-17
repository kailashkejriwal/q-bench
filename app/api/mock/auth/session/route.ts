import { mockDelay } from "@/lib/mock/delay";
import { MOCK_AUTH_COOKIE, mockAuthCreate, mockAuthDelete, mockAuthStatus } from "@/lib/mock/auth";

export async function POST(request: Request) {
  await mockDelay(400);
  const body = (await request.json().catch(() => null)) as { token?: string } | null;
  const token = body?.token?.trim();
  if (!token) return Response.json({ code: "token_required", message: "Enter your NuToken to use the assistant." }, { status: 401 });
  if (token === "invalid-token") {
    return Response.json({ code: "nai_auth", message: "NAI rejected your NuToken; it may be expired or invalid. Enter a new token." }, { status: 401 });
  }
  if (token.length > 4096) return Response.json({ code: "token_too_large", message: "NuToken is too large." }, { status: 400 });
  const { id, expiresAt } = mockAuthCreate(token);
  const headers = new Headers();
  headers.set("Set-Cookie", `${MOCK_AUTH_COOKIE}=${encodeURIComponent(id)}; Path=/; HttpOnly; SameSite=Strict; Expires=${new Date(expiresAt).toUTCString()}`);
  return new Response(JSON.stringify({ authenticated: true, expiresAt }), { status: 201, headers });
}

export async function GET(request: Request) {
  await mockDelay(100);
  const status = mockAuthStatus(request);
  return Response.json(status);
}

export async function DELETE(request: Request) {
  await mockDelay(100);
  mockAuthDelete(request);
  const headers = new Headers();
  headers.set("Set-Cookie", `${MOCK_AUTH_COOKIE}=; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0; HttpOnly; SameSite=Strict`);
  return new Response(JSON.stringify({ authenticated: false }), { status: 200, headers });
}
