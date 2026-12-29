// Real API client (apiDesign.md). Base comes from NEXT_PUBLIC_API_BASE_URL;
// default 8080 matches the Go API's default HTTP_ADDR (see root .env.example).
const BASE = (
  process.env.NEXT_PUBLIC_API_BASE_URL ?? "http://localhost:8080"
).replace(/\/$/, "");

export class ApiError extends Error {
  status: number;
  code: string;
  details?: unknown;
  constructor(status: number, code: string, message: string, details?: unknown) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const { headers: initHeaders, ...rest } = init ?? {};
  const res = await fetch(BASE + path, {
    credentials: "include",
    ...rest,
    headers: { Accept: "application/json", ...(initHeaders ?? {}) },
  });
  if (res.status === 204) return undefined as T;
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = (body as { error?: { code?: string; message?: string; details?: unknown } })?.error;
    throw new ApiError(
      res.status,
      err?.code ?? "UPSTREAM_UNAVAILABLE",
      err?.message ?? `Request failed (${res.status})`,
      err?.details,
    );
  }
  return body as T;
}

export async function apiPost<T>(path: string, payload?: unknown): Promise<T> {
  return apiFetch<T>(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: payload === undefined ? undefined : JSON.stringify(payload),
  });
}

export const apiBase = BASE;
export const loginUrl = (returnTo = "/dashboard") =>
  `${BASE}/api/v1/auth/login?returnTo=${encodeURIComponent(returnTo)}`;
export const connectUrl = `${BASE}/api/v1/accounts/google/connect`;
