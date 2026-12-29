import type {
  Account,
  DriveItem,
  MigrationRecord,
  MigrationStatus,
} from "@/lib/data";

export interface ApiEnvelope<T> {
  items: T[];
  pagination?: { page: number; pageSize: number; total: number };
  nextCursor?: string | null;
}

export interface ApiAccount {
  id: string;
  provider?: string;
  email: string;
  displayName?: string;
  status: Account["status"];
  grantedScopes?: string[];
  canSource?: boolean;
  canDestination?: boolean;
  lastValidatedAt?: string | null;
  lastTokenRefreshAt?: string | null;
  createdAt?: string | null;
}

export interface ApiStorage {
  quotaBytesTotal: string | null;
  quotaBytesUsed: string | null;
  quotaBytesUsedInDrive?: string;
  quotaBytesUsedTrash?: string;
  quotaBytesFree?: string | null;
  unlimited?: boolean;
  overQuota?: boolean;
  storageAvailable?: boolean;
  retrievedAt?: string;
}

export interface ApiMigration {
  id: string;
  status: MigrationStatus;
  currentPhase: string;
  folderStructure: "PRESERVE" | "FLATTEN";
  scanStatus?: string;
  sourceAccountId?: string;
  destinationAccountId?: string;
  destinationFolderId?: string;
  sourceEmail?: string;
  destinationEmail?: string;
  totalItems?: number;
  totalFiles?: number;
  totalFolders?: number;
  verifiedFiles?: number;
  verifiedFolders?: number;
  failedItems?: number;
  blockedItems?: number;
  pendingItems?: number;
  createdAt?: string;
  startedAt?: string | null;
  completedAt?: string | null;
  progress?: {
    scanComplete: boolean;
    totalItems: number;
    totalFiles: number;
    totalFolders: number;
    verifiedFiles: number;
    verifiedFolders: number;
    failedItems: number;
    blockedItems: number;
    pendingItems: number;
  };
  warnings?: { code: string; message: string }[];
  cleanup?: {
    intent: string;
    action: string | null;
    cleanupStatus: string;
    trashed: number;
    skipped: number;
    failed: number;
  };
}

export interface ApiDriveItem {
  id: string;
  name: string;
  mimeType?: string;
  type?: "FILE" | "FOLDER" | "SHORTCUT";
  sizeBytes?: string | number | null;
  modifiedTime?: string | null;
  parents?: string[];
  thumbnailUrl?: string | null;
  webViewLink?: string | null;
}

export interface ApiItem {
  id: string;
  sourceEntryId?: string;
  name: string;
  type?: string;
  entryType?: string;
  copyStatus?: string;
  verificationStatus?: string;
  cleanupStatus?: string;
  destinationEntryId?: string | null;
  attemptCount?: number;
  nextRetryAt?: string | null;
  lastError?: { code?: string; message?: string } | null;
}

export interface ApiAudit {
  id: string;
  actor?: string;
  action: string;
  details?: Record<string, unknown>;
  createdAt: string;
}

export function mapAccount(a: ApiAccount, s?: ApiStorage): Account {
  const scopes = a.grantedScopes ?? [];
  const has = (x: string) => scopes.includes(x);
  const drive = "https://www.googleapis.com/auth/drive";
  return {
    id: a.id,
    email: a.email,
    displayName: a.displayName || a.email.split("@")[0],
    status: a.status,
    canSource:
      a.canSource ??
      (has("https://www.googleapis.com/auth/drive.readonly") || has(drive)),
    canDestination:
      a.canDestination ??
      (has("https://www.googleapis.com/auth/drive.file") || has(drive)),
    roleNote: "",
    quotaUsedBytes: s?.quotaBytesUsed ? Number(s.quotaBytesUsed) : 0,
    quotaTotalBytes: s?.quotaBytesTotal ? Number(s.quotaBytesTotal) : null,
    storageAvailable: s?.storageAvailable ?? Boolean(s),
    grantedScopes: scopes,
    connectedSince: a.createdAt
      ? new Date(a.createdAt).toLocaleDateString("en-US", {
          month: "short",
          day: "numeric",
          year: "numeric",
        })
      : "—",
    lastValidatedAt: a.lastValidatedAt
      ? new Date(a.lastValidatedAt).toLocaleString()
      : "—",
  };
}

export function mapMigration(
  m: ApiMigration,
  byId: Map<string, Account>,
): MigrationRecord {
  const p = m.progress;
  const src =
    m.sourceEmail ??
    byId.get(m.sourceAccountId ?? "")?.email ??
    m.sourceAccountId ??
    "Source";
  const dst =
    m.destinationEmail ??
    byId.get(m.destinationAccountId ?? "")?.email ??
    m.destinationAccountId ??
    "Destination";
  return {
    id: m.id,
    title: `${src.split("@")[0]} → ${dst.split("@")[0]}`,
    sourceEmail: src,
    destinationEmail: dst,
    mode: m.folderStructure,
    status: m.status,
    phase: m.currentPhase,
    foldersTotal: p?.totalFolders ?? m.totalFolders ?? 0,
    foldersVerified: p?.verifiedFolders ?? m.verifiedFolders ?? 0,
    filesTotal: p?.totalFiles ?? m.totalFiles ?? 0,
    filesVerified: p?.verifiedFiles ?? m.verifiedFiles ?? 0,
    failed: p?.failedItems ?? m.failedItems ?? 0,
    sizeLabel: "—",
    createdAt: m.createdAt ?? new Date().toISOString(),
  };
}

export function mapDriveItem(i: ApiDriveItem): DriveItem {
  return {
    id: i.id,
    name: i.name,
    type: i.type ?? "FILE",
    mimeType: i.mimeType ?? "application/octet-stream",
    sizeBytes:
      i.sizeBytes === null || i.sizeBytes === undefined
        ? null
        : Number(i.sizeBytes),
    modified: i.modifiedTime
      ? new Date(i.modifiedTime).toLocaleDateString("en-US", {
          month: "short",
          day: "numeric",
          year: "numeric",
        })
      : "—",
  };
}

export function fmtDateTime(iso: string): string {
  return new Intl.DateTimeFormat("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
  }).format(new Date(iso));
}
