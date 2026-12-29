import { afterEach, describe, expect, it, vi } from "vitest";
import { apiFetch, apiPost, ApiError, loginUrl } from "@/lib/api";

// Integration contract tests for the API client against the documented
// backend envelope ({error:{code,message,details,requestId}}).

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

afterEach(() => vi.restoreAllMocks());

describe("apiFetch", () => {
  it("sends credentials and merges caller headers with Accept", async () => {
    const fetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    await apiFetch("/api/v1/me", {
      headers: { "Idempotency-Key": "key-1" },
    });

    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toContain("/api/v1/me");
    expect(init?.credentials).toBe("include");
    const headers = init?.headers as Record<string, string>;
    expect(headers.Accept).toBe("application/json");
    expect(headers["Idempotency-Key"]).toBe("key-1");
  });

  it("passes AbortSignal through to fetch", async () => {
    const fetchMock = vi.fn(async () => jsonResponse(200, {}));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();

    await apiFetch("/api/v1/accounts/x/files", { signal: controller.signal });

    expect((fetchMock.mock.calls[0] as unknown as [string, RequestInit])[1]?.signal).toBe(controller.signal);
  });

  it("parses the error envelope into ApiError with status/code/details", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        jsonResponse(409, {
          error: {
            code: "STATE_CONFLICT",
            message: "Account is used by active migrations.",
            details: [{ field: "accountId", reason: "active migrations exist" }],
            requestId: "req_1",
          },
        }),
      ),
    );

    await expect(apiFetch("/api/v1/accounts/a1", { method: "DELETE" })).rejects.toMatchObject({
      status: 409,
      code: "STATE_CONFLICT",
      message: "Account is used by active migrations.",
    });
    await expect(
      apiFetch("/api/v1/accounts/a1", { method: "DELETE" }),
    ).rejects.toBeInstanceOf(ApiError);
  });

  it("returns undefined for 204 No Content (logout)", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(null, { status: 204 })));
    await expect(apiFetch("/api/v1/auth/logout", { method: "POST" })).resolves.toBeUndefined();
  });
});

describe("apiPost", () => {
  it("POSTs JSON with Content-Type", async () => {
    const fetchMock = vi.fn(async () => jsonResponse(202, { migrationId: "m1" }));
    vi.stubGlobal("fetch", fetchMock);

    const res = await apiPost<{ migrationId: string }>("/api/v1/migrations/m1/pause", {});

    expect(res.migrationId).toBe("m1");
    const init = (fetchMock.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual({});
    expect((init?.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
  });
});

describe("loginUrl", () => {
  it("encodes returnTo", () => {
    expect(decodeURIComponent(loginUrl("/history/abc?x=1"))).toContain(
      "returnTo=/history/abc?x=1",
    );
  });
});
