import { describe, expect, it } from "vitest";
import { mapAccount, mapDriveItem, mapMigration } from "@/lib/api-types";
import type { Account } from "@/lib/data";

// Mapping tests pinned to the real Go response shapes:
// - accounts.Account  (canSource/canDestination booleans, createdAt)
// - accounts.StorageSnapshot (byte counts are decimal strings, nullable)
// - migrations.MigrationSummary (source/destination emails + totals)
// - accounts.BrowseItem (sizeBytes is a string or null)

const DRIVE = "https://www.googleapis.com/auth/drive";
const READONLY = "https://www.googleapis.com/auth/drive.readonly";
const DRIVE_FILE = "https://www.googleapis.com/auth/drive.file";

describe("mapAccount", () => {
  it("derives capabilities from scopes when booleans are absent", () => {
    const a = mapAccount({
      id: "a1",
      email: "src@example.com",
      status: "ACTIVE",
      grantedScopes: [READONLY],
      createdAt: "2026-12-01T10:00:00Z",
    });
    expect(a.canSource).toBe(true);
    expect(a.canDestination).toBe(false);
    expect(a.connectedSince).toContain("2026");
  });

  it("prefers the server-provided capability booleans", () => {
    const a = mapAccount({
      id: "a2",
      email: "dst@example.com",
      status: "ACTIVE",
      grantedScopes: [],
      canSource: false,
      canDestination: true,
    });
    expect(a.canDestination).toBe(true);
    expect(a.canSource).toBe(false);
  });

  it("parses string byte counts and null totals (unlimited)", () => {
    const a = mapAccount(
      { id: "a3", email: "u@example.com", status: "ACTIVE", grantedScopes: [DRIVE] },
      {
        quotaBytesTotal: null,
        quotaBytesUsed: "1234567",
        unlimited: true,
        storageAvailable: true,
      },
    );
    expect(a.quotaUsedBytes).toBe(1234567);
    expect(a.quotaTotalBytes).toBeNull();
  });

  it("treats a null usage pointer as zero, not NaN", () => {
    const a = mapAccount(
      { id: "a4", email: "n@example.com", status: "ACTIVE", grantedScopes: [DRIVE_FILE] },
      { quotaBytesTotal: "100", quotaBytesUsed: null, storageAvailable: false },
    );
    expect(a.quotaUsedBytes).toBe(0);
    expect(Number.isNaN(a.quotaUsedBytes)).toBe(false);
  });
});

describe("mapMigration", () => {
  const accounts = new Map<string, Account>();

  it("uses summary emails and total files/folders from the list row", () => {
    const m = mapMigration(
      {
        id: "m1",
        status: "IN_PROGRESS",
        currentPhase: "FILE_COPY",
        folderStructure: "PRESERVE",
        sourceAccountId: "acc-src",
        destinationAccountId: "acc-dst",
        sourceEmail: "college@gmail.com",
        destinationEmail: "personal@gmail.com",
        totalItems: 200,
        totalFiles: 186,
        totalFolders: 14,
        verifiedFiles: 127,
        verifiedFolders: 14,
        failedItems: 0,
        createdAt: "2026-12-25T09:14:00Z",
      },
      accounts,
    );
    expect(m.sourceEmail).toBe("college@gmail.com");
    expect(m.destinationEmail).toBe("personal@gmail.com");
    expect(m.title).toBe("college → personal");
    expect(m.filesTotal).toBe(186);
    expect(m.foldersTotal).toBe(14);
    expect(m.filesVerified).toBe(127);
  });

  it("falls back to the account map when emails are missing", () => {
    const byId = new Map<string, Account>([
      [
        "acc-src",
        {
          id: "acc-src",
          email: "from@example.com",
          displayName: "From",
          status: "ACTIVE",
          canSource: true,
          canDestination: false,
          roleNote: "",
          quotaUsedBytes: 0,
          quotaTotalBytes: null,
          storageAvailable: false,
          grantedScopes: [],
          connectedSince: "—",
          lastValidatedAt: "—",
        },
      ],
    ]);
    const m = mapMigration(
      {
        id: "m2",
        status: "QUEUED",
        currentPhase: "SCAN",
        folderStructure: "FLATTEN",
        sourceAccountId: "acc-src",
        destinationAccountId: "acc-dst",
      },
      byId,
    );
    expect(m.sourceEmail).toBe("from@example.com");
    expect(m.destinationEmail).toBe("acc-dst");
  });
});

describe("mapDriveItem", () => {
  it("parses string sizeBytes and formats modifiedTime", () => {
    const item = mapDriveItem({
      id: "f1",
      name: "report.pdf",
      mimeType: "application/pdf",
      type: "FILE",
      sizeBytes: "2048",
      modifiedTime: "2026-12-20T12:00:00Z",
    });
    expect(item.sizeBytes).toBe(2048);
    expect(item.modified).toContain("2026");
    expect(item.type).toBe("FILE");
  });

  it("keeps null size for folders/native files", () => {
    const item = mapDriveItem({
      id: "f2",
      name: "Docs",
      mimeType: "application/vnd.google-apps.folder",
      type: "FOLDER",
      sizeBytes: null,
      modifiedTime: null,
    });
    expect(item.sizeBytes).toBeNull();
    expect(item.modified).toBe("—");
  });
});
