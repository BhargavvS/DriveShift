import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useMigrationsList } from "@/hooks/use-migrations";

// Hook <-> API integration: a fake fetch router serves the exact Go
// endpoints the hook calls (/accounts, /accounts/{id}/storage,
// /migrations with page/pageSize) and we assert the mapped state.

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const ACCOUNTS = {
  items: [
    {
      id: "acc-src",
      provider: "GOOGLE",
      email: "college@gmail.com",
      displayName: "College",
      status: "ACTIVE",
      grantedScopes: ["https://www.googleapis.com/auth/drive.readonly"],
      canSource: true,
      canDestination: false,
      createdAt: "2026-12-01T00:00:00Z",
      lastValidatedAt: null,
      lastTokenRefreshAt: null,
    },
    {
      id: "acc-dst",
      provider: "GOOGLE",
      email: "personal@gmail.com",
      displayName: "Personal",
      status: "ACTIVE",
      grantedScopes: ["https://www.googleapis.com/auth/drive.file"],
      canSource: false,
      canDestination: true,
      createdAt: "2026-12-02T00:00:00Z",
      lastValidatedAt: null,
      lastTokenRefreshAt: null,
    },
  ],
};

const STORAGE = {
  quotaBytesTotal: "16106127360",
  quotaBytesUsed: "2147483648",
  quotaBytesFree: "13958643712",
  unlimited: false,
  overQuota: false,
  storageAvailable: true,
  retrievedAt: "2026-12-26T00:00:00Z",
};

function migrationRow(id: string, n: number) {
  return {
    id,
    status: "COMPLETED",
    currentPhase: "DONE",
    folderStructure: "PRESERVE",
    sourceAccountId: "acc-src",
    destinationAccountId: "acc-dst",
    sourceEmail: "college@gmail.com",
    destinationEmail: "personal@gmail.com",
    totalItems: 10,
    totalFiles: 8,
    totalFolders: 2,
    verifiedFiles: 8,
    verifiedFolders: 2,
    failedItems: 0,
    createdAt: `2026-12-${String(n).padStart(2, "0")}T00:00:00Z`,
  };
}

function installFetch(overrides: {
  accountsStatus?: number;
  migrationsStatus?: number;
} = {}) {
  const calls: string[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    calls.push(url);
    if (url.includes("/api/v1/accounts/") && url.endsWith("/storage")) {
      return json(200, STORAGE);
    }
    if (url.includes("/api/v1/accounts")) {
      const status = overrides.accountsStatus ?? 200;
      return status === 200
        ? json(200, ACCOUNTS)
        : json(status, { error: { code: "UNAUTHENTICATED", message: "A valid DriveShift session is required." } });
    }
    if (url.includes("/api/v1/migrations")) {
      const status = overrides.migrationsStatus ?? 200;
      if (status !== 200) {
        return json(status, { error: { code: "UPSTREAM_UNAVAILABLE", message: "boom" } });
      }
      const page = Number(new URL(url).searchParams.get("page") ?? "1");
      const items = page === 1 ? [migrationRow("m1", 25)] : [migrationRow("m2", 24)];
      return json(200, {
        items,
        pagination: { page, pageSize: 50, total: 2 },
      });
    }
    return json(404, { error: { code: "NOT_FOUND", message: "nope" } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, calls };
}

afterEach(() => vi.restoreAllMocks());

describe("useMigrationsList (API integration)", () => {
  it("loads accounts+storage+migrations and maps them end-to-end (FR16 list)", async () => {
    const { calls } = installFetch();
    const { result } = renderHook(() => useMigrationsList());

    await waitFor(() => expect(result.current.state).toBe("ready"));

    expect(result.current.accounts).toHaveLength(2);
    expect(result.current.accounts[0].email).toBe("college@gmail.com");
    expect(result.current.accounts[0].quotaUsedBytes).toBe(2147483648);
    expect(result.current.accounts[0].connectedSince).toContain("2026");

    expect(result.current.migrations).toHaveLength(1);
    expect(result.current.migrations[0].id).toBe("m1");
    expect(result.current.migrations[0].title).toBe("college → personal");
    expect(result.current.migrations[0].filesTotal).toBe(8);
    expect(result.current.total).toBe(2);
    expect(result.current.hasMore).toBe(true);

    expect(calls.some((u) => u.includes("/api/v1/accounts/acc-src/storage"))).toBe(true);
    expect(calls.some((u) => u.includes("/api/v1/migrations?page=1"))).toBe(true);
  });

  it("loadMore appends the next page and clears hasMore", async () => {
    installFetch();
    const { result } = renderHook(() => useMigrationsList());
    await waitFor(() => expect(result.current.state).toBe("ready"));

    await act(async () => {
      await result.current.loadMore();
    });

    expect(result.current.migrations.map((m) => m.id)).toEqual(["m1", "m2"]);
    expect(result.current.hasMore).toBe(false);
  });

  it("maps a 401 to the unauthenticated state (sign-in prompt)", async () => {
    installFetch({ accountsStatus: 401 });
    const { result } = renderHook(() => useMigrationsList());

    await waitFor(() => expect(result.current.state).toBe("unauthenticated"));
    expect(result.current.migrations).toEqual([]);
  });

  it("maps a 500 to error state and retry re-fetches", async () => {
    const { fetchMock } = installFetch({ migrationsStatus: 500 });
    const { result } = renderHook(() => useMigrationsList());

    await waitFor(() => expect(result.current.state).toBe("error"));
    expect(result.current.error).toContain("boom");

    const before = fetchMock.mock.calls.length;
    act(() => result.current.retry());
    await waitFor(() =>
      expect(fetchMock.mock.calls.length).toBeGreaterThan(before),
    );
  });
});
