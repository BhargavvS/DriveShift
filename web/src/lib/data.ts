// Placeholder data layer. Shapes mirror apiDesign.md; swap these functions
// for fetch() calls against the Go API (/api/v1/...) once the backend lands.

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
  subject: string;
  grantedScopes: string[];
  connectedSince: string;
  lastValidatedAt: string;
}

export type MigrationStatus =
  | "QUEUED"
  | "SCANNING"
  | "IN_PROGRESS"
  | "PAUSED"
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

export const currentUser = {
  name: "Bhargav S",
  email: "bhargav.personal@gmail.com",
  initials: "BS",
};

export const accounts: Account[] = [
  {
    id: "acc-personal",
    email: "bhargav.personal@gmail.com",
    displayName: "Personal",
    status: "ACTIVE",
    canSource: true,
    canDestination: true,
    roleNote: "Source + destination ready",
    quotaUsedBytes: 9.2 * 1024 ** 3,
    quotaTotalBytes: 15 * 1024 ** 3,
    storageAvailable: true,
    subject: "110298475610293847501",
    grantedScopes: ["openid", "profile", "email", "drive.readonly", "drive.file"],
    connectedSince: "Dec 18, 2026",
    lastValidatedAt: "Dec 25, 2026 · 09:12",
  },
  {
    id: "acc-work",
    email: "bhargav.work@gmail.com",
    displayName: "Work",
    status: "ACTIVE",
    canSource: true,
    canDestination: true,
    roleNote: "Source + destination ready",
    quotaUsedBytes: 2.1 * 1024 ** 3,
    quotaTotalBytes: 15 * 1024 ** 3,
    storageAvailable: true,
    subject: "110298475610293847502",
    grantedScopes: ["openid", "profile", "email", "drive.readonly", "drive.file"],
    connectedSince: "Dec 21, 2026",
    lastValidatedAt: "Dec 25, 2026 · 09:12",
  },
  {
    id: "acc-college",
    email: "college.drive@gmail.com",
    displayName: "College",
    status: "ACTIVE",
    canSource: true,
    canDestination: true,
    roleNote: "Source only · storage full",
    quotaUsedBytes: 15 * 1024 ** 3,
    quotaTotalBytes: 15 * 1024 ** 3,
    storageAvailable: true,
    subject: "110298475610293847503",
    grantedScopes: ["openid", "profile", "email", "drive.readonly"],
    connectedSince: "Dec 19, 2026",
    lastValidatedAt: "Dec 25, 2026 · 08:47",
  },
];

export const mockMigrations: MigrationRecord[] = [
  {
    id: "mig_8f2c1",
    title: "College → Personal",
    sourceEmail: "college.drive@gmail.com",
    destinationEmail: "bhargav.personal@gmail.com",
    mode: "PRESERVE",
    status: "IN_PROGRESS",
    phase: "FILE_COPY",
    foldersTotal: 14,
    foldersVerified: 14,
    filesTotal: 186,
    filesVerified: 127,
    failed: 0,
    sizeLabel: "4.8 GB",
    createdAt: "2026-12-25T09:14:00Z",
  },
  {
    id: "mig_51ad9",
    title: "Photos 2025 → Work",
    sourceEmail: "bhargav.personal@gmail.com",
    destinationEmail: "bhargav.work@gmail.com",
    mode: "FLATTEN",
    status: "COMPLETED",
    phase: "DONE",
    foldersTotal: 0,
    foldersVerified: 0,
    filesTotal: 412,
    filesVerified: 412,
    failed: 0,
    sizeLabel: "12.1 GB",
    createdAt: "2026-12-24T18:02:00Z",
  },
  {
    id: "mig_77b3e",
    title: "Personal → Work (docs)",
    sourceEmail: "bhargav.personal@gmail.com",
    destinationEmail: "bhargav.work@gmail.com",
    mode: "PRESERVE",
    status: "PARTIALLY_COMPLETED",
    phase: "DONE",
    foldersTotal: 6,
    foldersVerified: 6,
    filesTotal: 58,
    filesVerified: 55,
    failed: 3,
    sizeLabel: "860 MB",
    createdAt: "2026-12-23T11:40:00Z",
  },
  {
    id: "mig_09c4a",
    title: "College → Work",
    sourceEmail: "college.drive@gmail.com",
    destinationEmail: "bhargav.work@gmail.com",
    mode: "PRESERVE",
    status: "ACTION_REQUIRED",
    phase: "SCAN",
    foldersTotal: 0,
    foldersVerified: 0,
    filesTotal: 0,
    filesVerified: 0,
    failed: 1,
    sizeLabel: "—",
    createdAt: "2026-12-22T08:05:00Z",
  },
];

const file = (
  id: string,
  name: string,
  mimeType: string,
  sizeMB: number,
  modified: string,
): DriveItem => ({
  id,
  name,
  type: "FILE",
  mimeType,
  sizeBytes: Math.round(sizeMB * 1024 * 1024),
  modified,
});

const folder = (id: string, name: string, modified: string): DriveItem => ({
  id,
  name,
  type: "FOLDER",
  mimeType: "application/vnd.google-apps.folder",
  sizeBytes: null,
  modified,
});

/** Mock Drive tree: children keyed by folder id ("root" for My Drive root). */
export const driveTree: Record<string, DriveItem[]> = {
  root: [
    folder("f-college", "College", "Dec 24, 2026"),
    folder("f-photos", "Photos 2025", "Dec 20, 2026"),
    folder("f-archive", "Archive", "Nov 30, 2026"),
    file("resume-final.pdf", "resume-final.pdf", "application/pdf", 0.4, "Dec 18, 2026"),
    file("budget-2025.xlsx", "budget-2025.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", 1.2, "Dec 15, 2026"),
    file("trip-video.mp4", "trip-video.mp4", "video/mp4", 842, "Nov 28, 2026"),
    file("notes-backup.zip", "notes-backup.zip", "application/zip", 96, "Nov 21, 2026"),
    {
      id: "shortcut-shared",
      name: "Team Shared (shortcut)",
      type: "SHORTCUT",
      mimeType: "application/vnd.google-apps.shortcut",
      sizeBytes: null,
      modified: "Nov 10, 2026",
    },
  ],
  "f-college": [
    folder("f-projects", "Projects", "Dec 22, 2026"),
    folder("f-semester", "Semester notes", "Dec 19, 2026"),
    file("college-resume.pdf", "resume.pdf", "application/pdf", 0.3, "Dec 17, 2026"),
    file("timetable-fall.pdf", "timetable-fall.pdf", "application/pdf", 0.8, "Sep 2, 2026"),
  ],
  "f-projects": [
    file("project1.pdf", "Project1.pdf", "application/pdf", 2.4, "Dec 20, 2026"),
    file("project2.pdf", "Project2.pdf", "application/pdf", 3.1, "Dec 21, 2026"),
    file("project-source.zip", "source-code.zip", "application/zip", 48, "Dec 22, 2026"),
    file("demo-screenshot.png", "demo-screenshot.png", "image/png", 1.8, "Dec 22, 2026"),
  ],
  "f-semester": [
    file("os-notes.pdf", "os-notes.pdf", "application/pdf", 5.6, "Dec 12, 2026"),
    file("dbms-notes.pdf", "dbms-notes.pdf", "application/pdf", 4.2, "Dec 11, 2026"),
    file("cn-lab-record.docx", "cn-lab-record.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", 0.9, "Dec 9, 2026"),
  ],
  "f-photos": [
    file("img-001.jpg", "IMG_001.jpg", "image/jpeg", 3.8, "Dec 1, 2026"),
    file("img-002.jpg", "IMG_002.jpg", "image/jpeg", 4.1, "Dec 1, 2026"),
    file("img-003.jpg", "IMG_003.jpg", "image/jpeg", 3.5, "Dec 2, 2026"),
    file("family-trip.mp4", "family-trip.mp4", "video/mp4", 1240, "Dec 3, 2026"),
  ],
  "f-archive": [
    file("old-backup-2024.zip", "old-backup-2024.zip", "application/zip", 2100, "Jan 5, 2026"),
  ],
};

export function findItem(id: string): DriveItem | undefined {
  for (const items of Object.values(driveTree)) {
    const hit = items.find((i) => i.id === id);
    if (hit) return hit;
  }
  return undefined;
}

/** All descendant item IDs of a folder in the mock tree (FR5 subsumption). */
export function descendantIds(folderId: string): string[] {
  const out: string[] = [];
  const walk = (id: string) => {
    for (const item of driveTree[id] ?? []) {
      out.push(item.id);
      if (item.type === "FOLDER") walk(item.id);
    }
  };
  walk(folderId);
  return out;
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

export const STORE_KEY = "driveshift.migrations.v1";

/** Migrations created in this browser session (until the API replaces this). */
export function loadUserMigrations(): MigrationRecord[] {
  try {
    const raw = localStorage.getItem(STORE_KEY);
    return raw ? (JSON.parse(raw) as MigrationRecord[]) : [];
  } catch {
    return [];
  }
}

export function saveUserMigration(m: MigrationRecord): void {
  try {
    const existing = loadUserMigrations();
    localStorage.setItem(STORE_KEY, JSON.stringify([m, ...existing]));
  } catch {
    // storage unavailable (private mode) — migration simply won't persist locally
  }
}

export function allMigrations(): MigrationRecord[] {
  return [...loadUserMigrations(), ...mockMigrations];
}

export const DISCONNECTED_STORE_KEY = "driveshift.disconnectedAccounts.v1";

export function loadDisconnectedIds(): string[] {
  try {
    const raw = localStorage.getItem(DISCONNECTED_STORE_KEY);
    return raw ? (JSON.parse(raw) as string[]) : [];
  } catch {
    return [];
  }
}

export function persistDisconnectedIds(ids: string[]): void {
  try {
    localStorage.setItem(DISCONNECTED_STORE_KEY, JSON.stringify(ids));
    window.dispatchEvent(new Event("driveshift:accounts-changed"));
  } catch {
    // storage unavailable — disconnect applies to this session only
  }
}

export function disconnectAccountId(id: string): void {
  persistDisconnectedIds([...new Set([...loadDisconnectedIds(), id])]);
}

export function reconnectAccountId(id: string): void {
  persistDisconnectedIds(loadDisconnectedIds().filter((x) => x !== id));
}

