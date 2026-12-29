import { apiBase } from "@/lib/api";

/** Start the Google connect flow and navigate the browser to Google. */
export async function startConnect(
  role: "source" | "destination",
  reconnectAccountId?: string,
): Promise<void> {
  const res = await fetch(`${apiBase}/api/v1/accounts/google/connect?format=json`, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      role,
      returnTo: "/accounts",
      ...(reconnectAccountId ? { reconnectAccountId } : {}),
    }),
  });
  if (!res.ok) throw new Error(`Connect failed (${res.status})`);
  const body = (await res.json()) as { authorizationUrl?: string };
  if (!body.authorizationUrl) throw new Error("Connect failed: no authorization URL");
  window.location.href = body.authorizationUrl;
}
