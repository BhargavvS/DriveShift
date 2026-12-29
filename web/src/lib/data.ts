// Shared display types + pure helpers. All data comes from the Go API
// (/api/v1/...) via lib/api.ts + hooks in hooks/ — there is no mock data.

export type AccountStatus = "ACTIVE" | "REAUTH_REQUIRED" | "DISCONNECTED";

export interface Account {
  id: string;
  email: string;
  displayName: string;
  status: AccountStatus;
  canSource: boolean;
  canDestination: boolean;
  roleNote: string;
  quotaUsedBytes: number;
  quotaTotalBytes: number | null;
  storageAvailable: boolean;
  grantedScopes: string[];
  connectedSince: string;
  lastValidatedAt: string;
}

export type MigrationStatus =
  | "QUEUED"
  | "SCANNING"
  | "IN_PROGRESS"
  | "PAUSED"
  | "CANCEL_REQUESTED"
  | "ACTION_REQUIRED"
  | "AWAITING_APPROVAL"
  | "COMPLETED"
  | "PARTIALLY_COMPLETED"
  | "FAILED"
  | "CANCELLED";

export interface MigrationRecord {
  id: string;
  title: string;
  sourceEmail: string;
  destinationEmail: string;
  mode: "PRESERVE" | "FLATTEN";
  status: MigrationStatus;
  phase: string;
  foldersTotal: number;
  foldersVerified: number;
  filesTotal: number;
  filesVerified: number;
  failed: number;
  sizeLabel: string;
  createdAt: string;
}

export interface DriveItem {
  id: string;
  name: string;
  type: "FILE" | "FOLDER" | "SHORTCUT";
  mimeType: string;
  sizeBytes: number | null;
  modified: string;
}

export function formatBytes(bytes: number | null): string {
  if (bytes === null) return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = bytes;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u += 1;
  }
  return `${v >= 100 || u === 0 ? Math.round(v) : v.toFixed(1)} ${units[u]}`;
}

/** Quota completely used up — can still be a source, cannot receive copies. */
export function isStorageFull(account: Account): boolean {
  return (
    account.storageAvailable &&
    account.quotaTotalBytes !== null &&
    account.quotaUsedBytes >= account.quotaTotalBytes
  );
}

/** Destination-eligible: capable, and with free space to receive files. */
export function canReceiveMigrations(account: Account): boolean {
  return account.canDestination && !isStorageFull(account);
}

/** Storage bar colour thresholds: <80 normal, 80–&lt;90 yellow, ≥90 red. */
export function storageBarClass(percent: number): string {
  if (percent >= 90) return "[&_[data-slot=progress-indicator]]:bg-red-500";
  if (percent >= 80) return "[&_[data-slot=progress-indicator]]:bg-yellow-500";
  return "";
}

export function storagePercent(account: Account): number {
  if (!account.storageAvailable || account.quotaTotalBytes === null) return 0;
  return Math.min(100, Math.round((account.quotaUsedBytes / account.quotaTotalBytes) * 100));
}

export function migrationPercent(m: MigrationRecord): number {
  const total = m.filesTotal + m.foldersTotal;
  if (total === 0) return m.status === "COMPLETED" ? 100 : 0;
  const done = m.filesVerified + m.foldersVerified;
  return Math.min(100, Math.round((done / total) * 100));
}
