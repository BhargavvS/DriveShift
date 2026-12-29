import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ConnectedAccounts } from "@/components/connected-accounts";
import { RecentMigrations } from "@/components/recent-migrations";
import { StatusBadge } from "@/components/status-badge";
import DashboardPage from "@/app/(app)/dashboard/page";
import type { Account, MigrationRecord } from "@/lib/data";

// Component <-> API integration: components render only what the API hook
// hands them (no local/mock fallback), and actions call the real endpoints
// (fetch is stubbed at the network boundary with Go-shaped responses).

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const MIGRATIONS: MigrationRecord[] = [
  {
    id: "m1",
    title: "college → personal",
    sourceEmail: "college@gmail.com",
    destinationEmail: "personal@gmail.com",
    mode: "PRESERVE",
    status: "IN_PROGRESS",
    phase: "FILE_COPY",
    foldersTotal: 2,
    foldersVerified: 2,
    filesTotal: 8,
    filesVerified: 4,
    failed: 0,
    sizeLabel: "—",
    createdAt: "2026-12-25T00:00:00Z",
  },
];

const ACCOUNT: Account = {
  id: "acc-1",
  email: "college@gmail.com",
  displayName: "College",
  status: "ACTIVE",
  canSource: true,
  canDestination: false,
  roleNote: "",
  quotaUsedBytes: 1024,
  quotaTotalBytes: 2048,
  storageAvailable: true,
  grantedScopes: ["https://www.googleapis.com/auth/drive.readonly"],
  connectedSince: "Dec 1, 2026",
  lastValidatedAt: "—",
};

describe("RecentMigrations (API-fed)", () => {
  it("renders provided migrations with links + percent, no mock fallback", () => {
    render(<RecentMigrations migrations={MIGRATIONS} />);
    expect(screen.getByText("college → personal")).toBeInTheDocument();
    expect(screen.getByText("60%")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: /details/i });
    expect(link).toHaveAttribute("href", "/history/m1");
  });

  it("shows an honest empty state for an empty API list", () => {
    render(<RecentMigrations migrations={[]} />);
    expect(screen.getByText("No migrations yet.")).toBeInTheDocument();
  });
});

describe("StatusBadge", () => {
  it("labels CANCEL_REQUESTED (backend reportedStatus) as Cancelling", () => {
    render(<StatusBadge status="CANCEL_REQUESTED" />);
    expect(screen.getByText("Cancelling")).toBeInTheDocument();
  });
});

describe("ConnectedAccounts disconnect (API integration)", () => {
  it("DELETEs with {confirm:true} and refreshes on success", async () => {
    const fetchMock = vi.fn(async () => json(200, { ...ACCOUNT, status: "DISCONNECTED" }));
    vi.stubGlobal("fetch", fetchMock);
    const onChanged = vi.fn();

    render(<ConnectedAccounts accounts={[ACCOUNT]} onChanged={onChanged} />);
    fireEvent.click(screen.getByRole("button", { name: /disconnect college/i }));
    const confirm = await screen.findByRole("button", { name: /^disconnect$/i });
    fireEvent.click(confirm);

    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(String(url)).toContain("/api/v1/accounts/acc-1");
    expect(init?.method).toBe("DELETE");
    expect(JSON.parse(String(init?.body))).toEqual({ confirm: true });
  });

  it("surfaces a 409 STATE_CONFLICT and does not refresh", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        json(409, {
          error: {
            code: "STATE_CONFLICT",
            message: "Account is used by active migrations. Finish or cancel them first.",
          },
        }),
      ),
    );
    const onChanged = vi.fn();

    render(<ConnectedAccounts accounts={[ACCOUNT]} onChanged={onChanged} />);
    fireEvent.click(screen.getByRole("button", { name: /disconnect college/i }));
    fireEvent.click(await screen.findByRole("button", { name: /^disconnect$/i }));

    expect(
      await screen.findByText(/used by active migrations/i),
    ).toBeInTheDocument();
    expect(onChanged).not.toHaveBeenCalled();
  });
});

describe("Dashboard unauthenticated (API integration)", () => {
  it("shows the sign-in prompt when /me returns 401", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        json(401, { error: { code: "UNAUTHENTICATED", message: "A valid DriveShift session is required." } }),
      ),
    );
    render(<DashboardPage />);

    expect(await screen.findByText("Sign in to see your dashboard")).toBeInTheDocument();
    // shadcn Button rendered as <a> exposes role="button", not "link".
    const link = screen.getByRole("button", { name: /sign in with google/i });
    expect(link).toHaveAttribute("href", expect.stringContaining("/api/v1/auth/login"));
  });
});
