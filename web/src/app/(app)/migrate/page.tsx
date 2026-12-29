"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import {
  ArrowLeftIcon,
  ArrowRightIcon,
  CheckCircle2Icon,
  EyeIcon,
  FolderTreeIcon,
  LayersIcon,
  SearchIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { AccountAvatar } from "@/components/account-avatar";
import { FileIconTile } from "@/components/file-icon";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { apiBase, apiFetch, ApiError, loginUrl } from "@/lib/api";
import {
  mapAccount,
  mapDriveItem,
  type ApiAccount,
  type ApiDriveItem,
  type ApiEnvelope,
  type ApiStorage,
} from "@/lib/api-types";
import {
  formatBytes,
  isStorageFull,
  storagePercent,
  type Account,
  type DriveItem,
} from "@/lib/data";
import { cn } from "@/lib/utils";

type Crumb = { id: string | null; name: string };
const ROOT_CRUMB: Crumb = { id: null, name: "My Drive" };
const STEPS = ["Source", "Destination & mode", "Review"];
const PAGE_SIZE = 50;

interface CreatedInfo {
  migrationId: string;
  title: string;
}

export default function MigratePage() {
  const [step, setStep] = useState(0);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [accountsState, setAccountsState] = useState<"loading" | "ready" | "unauthenticated" | "error">("loading");
  const [sourceId, setSourceId] = useState("");
  const [destId, setDestId] = useState("");
  const [mode, setMode] = useState<"PRESERVE" | "FLATTEN">("PRESERVE");
  const [cleanup, setCleanup] = useState<"KEEP_SOURCE" | "TRASH_SOURCE">("KEEP_SOURCE");
  const [verifyChecksums, setVerifyChecksums] = useState(true);
  const [autoShare, setAutoShare] = useState(false);

  const [path, setPath] = useState<Crumb[]>([ROOT_CRUMB]);
  const [items, setItems] = useState<DriveItem[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [browsing, setBrowsing] = useState(true);
  const [browseError, setBrowseError] = useState<string | null>(null);
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<DriveItem[]>([]);
  const [preview, setPreview] = useState<DriveItem | null>(null);
  const [created, setCreated] = useState<CreatedInfo | null>(null);
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState<string | null>(null);
  // Minted lazily in startMigration (a useRef initializer calling
  // crypto.randomUUID() would run during SSR prerender and fail the build).
  const idempotencyKey = useRef("");
  const idempotencyFingerprint = useRef("");
  const aborted = useRef<AbortController | null>(null);
  const [previewBlob, setPreviewBlob] = useState<{ id: string; url: string } | null>(null);
  const [previewFailedId, setPreviewFailedId] = useState<string | null>(null);
  const previewUrl = preview && previewBlob?.id === preview.id ? previewBlob.url : null;
  const previewError = preview !== null && previewFailedId === preview.id;

  // Load accounts + storage.
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const accRes = await apiFetch<ApiEnvelope<ApiAccount>>("/api/v1/accounts");
        const storages = await Promise.allSettled(
          accRes.items.map((a) => apiFetch<ApiStorage>(`/api/v1/accounts/${a.id}/storage`)),
        );
        const mapped = accRes.items.map((a, i) =>
          mapAccount(a, storages[i].status === "fulfilled" ? storages[i].value : undefined),
        );
        if (cancelled) return;
        setAccounts(mapped);
        const src = mapped.find((a) => a.canSource && a.status === "ACTIVE");
        if (src) setSourceId(src.id);
        const dst = mapped.find(
          (a) => a.canDestination && a.status === "ACTIVE" && a.id !== src?.id && !isStorageFull(a),
        );
        if (dst) setDestId(dst.id);
        setAccountsState("ready");
      } catch (e) {
        if (cancelled) return;
        if (e instanceof ApiError && e.status === 401) setAccountsState("unauthenticated");
        else setAccountsState("error");
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  const source = accounts.find((a) => a.id === sourceId) ?? accounts.find((a) => a.canSource);
  const destination = accounts.find((a) => a.id === destId);

  const currentFolder = path[path.length - 1];
  const folderId = currentFolder.id;

  // Debounce search text.
  useEffect(() => {
    const t = window.setTimeout(() => setSearch(searchInput.trim()), 350);
    return () => window.clearTimeout(t);
  }, [searchInput]);

  // Load a page: search mode or folder listing, cursor-append when requested.
  async function loadPage(cursor: string | null, append: boolean) {
    if (!source) return;
    aborted.current?.abort();
    const controller = new AbortController();
    aborted.current = controller;
    setBrowsing(true);
    setBrowseError(null);
    try {
      const qs = new URLSearchParams({ pageSize: String(PAGE_SIZE) });
      if (cursor) qs.set("cursor", cursor);
      let url: string;
      if (search) {
        qs.set("q", search);
        url = `/api/v1/accounts/${source.id}/search?${qs.toString()}`;
      } else {
        if (folderId) qs.set("parentId", folderId);
        url = `/api/v1/accounts/${source.id}/files?${qs.toString()}`;
      }
      const res = await apiFetch<ApiEnvelope<ApiDriveItem>>(url, {
        signal: controller.signal,
      });
      if (controller.signal.aborted) return;
      const mapped = res.items.map(mapDriveItem);
      setItems((prev) => (append ? [...prev, ...mapped] : mapped));
      setNextCursor(res.nextCursor ?? null);
    } catch (e) {
      if (controller.signal.aborted) return;
      const msg = e instanceof Error ? e.message : "Could not load files.";
      if (e instanceof ApiError && e.code === "PAGE_TOKEN_INVALID") {
        // Folder changed under us — restart at page 1.
        setNextCursor(null);
        void loadPage(null, false);
        return;
      }
      setBrowseError(msg);
      if (!append) setItems([]);
    } finally {
      if (!controller.signal.aborted) setBrowsing(false);
    }
  }

  useEffect(() => {
    if (!source) return;
    void loadPage(null, false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source?.id, folderId, search]);

  const selectedIds = useMemo(() => new Set(selected.map((i) => i.id)), [selected]);
  const selectedFolders = selected.filter((i) => i.type === "FOLDER").map((i) => i.id);
  const ancestorOf = useRef<Map<string, string>>(new Map());
  const isLocked = (item: DriveItem) =>
    item.type !== "SHORTCUT" &&
    selectedFolders.some((f) => f !== item.id && ancestorOf.current.get(item.id) === f);
  const explicitRoots = useMemo(
    () => selected.filter((i) => !isLocked(i)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [selected, selectedFolders.join(",")],
  );
  const estimatedBytes = useMemo(
    () =>
      [...new Set(selected.map((i) => i.id))].reduce((sum, id) => {
        const item = selected.find((i) => i.id === id);
        return sum + (item?.type === "FILE" ? (item.sizeBytes ?? 0) : 0);
      }, 0),
    [selected],
  );

  function recordAncestors(folder: DriveItem, currentItems: DriveItem[]) {
    // Descendants of a just-browsed folder are marked via parent links when we
    // next render them: store folderId -> childId for locking display only.
    for (const child of currentItems) {
      if (child.id !== folder.id) ancestorOf.current.set(child.id, folder.id);
    }
  }

  function toggleItem(item: DriveItem) {
    if (item.type === "SHORTCUT" || isLocked(item)) return;
    if (item.type === "FOLDER") {
      const already = selectedIds.has(item.id);
      if (already) {
        setSelected((s) =>
          s.filter((i) => i.id !== item.id && ancestorOf.current.get(i.id) !== item.id),
        );
      } else {
        // Drop individually-selected descendants we know about; server dedupes the rest.
        const descendantIds = new Set(
          [...ancestorOf.current.entries()].filter(([, p]) => p === item.id).map(([c]) => c),
        );
        setSelected((s) => [...s.filter((i) => !descendantIds.has(i.id)), item]);
      }
      return;
    }
    setSelected((s) =>
      s.some((i) => i.id === item.id) ? s.filter((i) => i.id !== item.id) : [...s, item],
    );
  }

  function openFolder(item: DriveItem) {
    recordAncestors(item, items);
    setPath((p) => [...p, { id: item.id, name: item.name }]);
    setSearchInput("");
    setSearch("");
  }

  function jumpTo(index: number) {
    setPath((p) => p.slice(0, index + 1));
    setSearchInput("");
    setSearch("");
  }

  function pickSource(account: Account) {
    setSourceId(account.id);
    setSelected([]);
    ancestorOf.current.clear();
    setPath([ROOT_CRUMB]);
    setSearchInput("");
    setSearch("");
    if (destId === account.id) {
      setDestId(
        accounts.find((a) => a.canDestination && a.id !== account.id && !isStorageFull(a))?.id ?? "",
      );
    }
  }

  // Load a credentialed preview as a blob: a plain <img src> cross-origin
  // would not carry the SameSite=Lax session cookie and would 401.
  useEffect(() => {
    if (!preview || preview.type !== "FILE" || !source) return;
    let cancelled = false;
    let objectUrl: string | null = null;
    const previewId = preview.id;
    (async () => {
      try {
        const res = await fetch(
          `${apiBase}/api/v1/accounts/${source.id}/files/${preview.id}/preview`,
          { credentials: "include" },
        );
        if (!res.ok) throw new Error(String(res.status));
        const blob = await res.blob();
        if (cancelled) return;
        objectUrl = URL.createObjectURL(blob);
        setPreviewBlob({ id: previewId, url: objectUrl });
      } catch {
        if (!cancelled) setPreviewFailedId(previewId);
      }
    })();
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [preview, source]);

  async function startMigration() {
    if (!source || !destination || isStorageFull(destination) || starting) return;
    setStarting(true);
    setStartError(null);
    // Same key is only safe for a byte-identical retry; any payload change
    // (selection, accounts, mode, options) must mint a fresh key or the
    // API will correctly reject it as IDEMPOTENCY_CONFLICT.
    const fingerprint = JSON.stringify({
      s: source.id,
      d: destination.id,
      m: mode,
      c: cleanup,
      v: verifyChecksums,
      a: autoShare,
      items: explicitRoots.map((i) => i.id).sort(),
    });
    if (fingerprint !== idempotencyFingerprint.current || !idempotencyKey.current) {
      idempotencyFingerprint.current = fingerprint;
      idempotencyKey.current = crypto.randomUUID();
    }
    try {
      const res = await apiFetch<{ migrationId: string; status: string }>(
        "/api/v1/migrations",
        {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Idempotency-Key": idempotencyKey.current,
          },
          body: JSON.stringify({
            sourceAccountId: source.id,
            destinationAccountId: destination.id,
            destinationFolderId: null,
            folderStructure: mode,
            selectedItems: explicitRoots.map((i) => ({ id: i.id, type: i.type })),
            options: {
              verifyChecksumsWhenAvailable: verifyChecksums,
              includeShortcuts: false,
              sourceCleanup: cleanup,
              autoShareWithDestination: autoShare,
            },
          }),
        },
      );
      setCreated({
        migrationId: res.migrationId,
        title: `${source.displayName} → ${destination.displayName}`,
      });
      setStep(3);
    } catch (e) {
      const detail =
        e instanceof ApiError && Array.isArray(e.details)
          ? (e.details as { reason?: string }[]).map((d) => d.reason).filter(Boolean).join(" ")
          : "";
      setStartError(
        `${e instanceof Error ? e.message : "Could not start the migration."}${detail ? ` ${detail}` : ""}`,
      );
    } finally {
      setStarting(false);
    }
  }

  function resetWizard() {
    setStep(0);
    setSelected([]);
    ancestorOf.current.clear();
    setPath([ROOT_CRUMB]);
    setCreated(null);
    idempotencyFingerprint.current = "";
    idempotencyKey.current = crypto.randomUUID();
  }

  if (accountsState === "loading") {
    return (
      <>
        <Skeleton className="h-9 w-40" />
        <Skeleton className="h-24 rounded-xl" />
        <Skeleton className="h-80 rounded-xl" />
      </>
    );
  }

  if (accountsState === "unauthenticated") {
    return (
      <div className="flex flex-col items-center gap-4 py-16 text-center">
        <p className="text-lg font-medium">Sign in to migrate files</p>
        <p className="max-w-sm text-sm text-muted-foreground">
          Connect at least one source account — then browse it here and pick
          what to move.
        </p>
        <Button render={<a href={loginUrl("/migrate")} />}>Sign in with Google</Button>
      </div>
    );
  }

  if (accountsState === "error" || !source) {
    return (
      <Alert variant="destructive">
        <AlertTitle>No source account available</AlertTitle>
        <AlertDescription>
          Connect a Google account with read access (source) first, then come
          back to start a migration.
        </AlertDescription>
      </Alert>
    );
  }

  return (
    <>
      <div className="flex flex-col gap-1">
        <h1 className="text-3xl font-semibold tracking-[-0.03em]">Migrate</h1>
        <p className="text-sm text-muted-foreground">
          Pick a source, choose files and folders, then copy them — server-side —
          into another Drive account.
        </p>
      </div>

      <div className="flex items-center gap-2" aria-label="Migration steps">
        {STEPS.map((label, i) => (
          <div key={label} className="flex items-center gap-2">
            <span
              className={cn(
                "flex size-6 items-center justify-center rounded-full border text-xs font-medium",
                i < step || step === 3
                  ? "border-foreground bg-foreground text-background"
                  : i === step
                    ? "border-foreground bg-background text-foreground"
                    : "border-border text-muted-foreground",
              )}
            >
              {i + 1}
            </span>
            <span
              className={cn(
                "text-xs sm:text-sm",
                i === step ? "font-medium" : "hidden text-muted-foreground min-[480px]:inline",
              )}
            >
              {label}
            </span>
            {i < STEPS.length - 1 && (
              <span className={cn("mx-1 h-px w-8 sm:w-12", i < step ? "bg-foreground" : "bg-border")} />
            )}
          </div>
        ))}
      </div>

      {step === 3 && created ? (
        <Card className="glass mx-auto w-full max-w-xl">
          <CardHeader className="items-center text-center">
            <CheckCircle2Icon className="size-10" />
            <CardTitle>Migration queued</CardTitle>
            <CardDescription>
              {created.title} will run in the background — you can close this tab
              and watch it in History.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col items-center gap-4">
            <span className="font-mono text-xs text-muted-foreground">{created.migrationId}</span>
            <div className="flex gap-2">
              <Button variant="outline" onClick={resetWizard}>New migration</Button>
              <Button render={<Link href={`/history/${created.migrationId}`}>View in History</Link>} />
            </div>
          </CardContent>
        </Card>
      ) : step === 0 ? (
        <>
          <Card className="glass">
            <CardHeader>
              <CardTitle>Source account</CardTitle>
              <CardDescription>Files are read from this account.</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-wrap gap-2">
              {accounts
                .filter((a) => a.canSource && a.status !== "DISCONNECTED")
                .map((a) => (
                  <button
                    key={a.id}
                    type="button"
                    onClick={() => pickSource(a)}
                    aria-pressed={source.id === a.id}
                    className={cn(
                      "flex max-w-full items-center gap-2 rounded-lg border px-3 py-2 text-left text-sm transition-colors",
                      source.id === a.id
                        ? "border-foreground bg-foreground text-background"
                        : "border-border bg-background hover:border-foreground/40",
                    )}
                  >
                    <AccountAvatar email={a.email} displayName={a.displayName} className="size-6" />
                    <span className="flex min-w-0 flex-col">
                      <span className="truncate">{a.email}</span>
                      {isStorageFull(a) && (
                        <span className="text-[11px] opacity-70">Full — source only</span>
                      )}
                    </span>
                  </button>
                ))}
            </CardContent>
          </Card>

          <Card className="glass">
            <CardHeader className="gap-3">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex flex-col gap-1">
                  <CardTitle>Browse {source.displayName}</CardTitle>
                  <CardDescription>
                    Check files, or check a folder to include everything inside it.
                  </CardDescription>
                </div>
                <div className="relative w-full sm:w-64">
                  <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={searchInput}
                    onChange={(e) => setSearchInput(e.target.value)}
                    placeholder="Search by name"
                    className="pl-8"
                    aria-label="Search by name"
                  />
                </div>
              </div>
              {!search && (
                <nav aria-label="Breadcrumb" className="flex flex-wrap items-center gap-1 text-sm">
                  {path.map((crumb, i) => (
                    <span key={`${crumb.id ?? "root"}-${i}`} className="flex items-center gap-1">
                      {i > 0 && <span className="text-muted-foreground">/</span>}
                      <button
                        type="button"
                        onClick={() => jumpTo(i)}
                        className={cn("rounded px-1 py-0.5 hover:bg-muted", i === path.length - 1 && "font-medium")}
                      >
                        {crumb.name}
                      </button>
                    </span>
                  ))}
                </nav>
              )}
              {search && (
                <p className="text-sm text-muted-foreground">
                  Search results for “{search}” in {source.displayName}
                </p>
              )}
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              {browseError && (
                <Alert variant="destructive">
                  <AlertDescription>{browseError}</AlertDescription>
                </Alert>
              )}
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-10" />
                    <TableHead>Name</TableHead>
                    <TableHead className="hidden sm:table-cell">Size</TableHead>
                    <TableHead className="hidden md:table-cell">Modified</TableHead>
                    <TableHead className="w-20 text-right">Preview</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((item) => {
                    const locked = isLocked(item);
                    const checked = selectedIds.has(item.id);
                    return (
                      <TableRow key={item.id}>
                        <TableCell>
                          <Checkbox
                            checked={checked}
                            disabled={item.type === "SHORTCUT" || locked}
                            onCheckedChange={() => toggleItem(item)}
                            aria-label={`Select ${item.name}`}
                          />
                        </TableCell>
                        <TableCell>
                          <div className="flex items-center gap-2.5">
                            <FileIconTile name={item.name} mimeType={item.mimeType} />
                            {item.type === "FOLDER" && !search ? (
                              <button type="button" onClick={() => openFolder(item)} className="font-medium hover:underline">
                                {item.name}
                              </button>
                            ) : (
                              <span className="truncate">{item.name}</span>
                            )}
                            {item.type === "SHORTCUT" && <Badge variant="outline">Shortcut</Badge>}
                            {locked && <Badge variant="secondary">Included</Badge>}
                          </div>
                        </TableCell>
                        <TableCell className="hidden text-muted-foreground sm:table-cell">
                          {item.type === "FOLDER" ? "—" : formatBytes(item.sizeBytes)}
                        </TableCell>
                        <TableCell className="hidden text-muted-foreground md:table-cell">
                          {item.modified}
                        </TableCell>
                        <TableCell className="text-right">
                          <Button variant="ghost" size="icon-sm" aria-label={`Preview ${item.name}`} onClick={() => setPreview(item)}>
                            <EyeIcon data-icon="inline-start" />
                          </Button>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
              {browsing && items.length === 0 && (
                <div className="flex flex-col gap-2 py-2">
                  {Array.from({ length: 4 }).map((_, i) => (
                    <Skeleton key={i} className="h-10 w-full" />
                  ))}
                </div>
              )}
              {!browsing && items.length === 0 && !browseError && (
                <p className="py-6 text-center text-sm text-muted-foreground">
                  {search ? `Nothing matches “${search}”.` : "This folder is empty."}
                </p>
              )}
              {nextCursor && (
                <Button variant="outline" disabled={browsing} onClick={() => void loadPage(nextCursor, true)}>
                  {browsing ? "Loading…" : "Load more"}
                </Button>
              )}
            </CardContent>
          </Card>

          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-muted-foreground">
              {explicitRoots.length === 0
                ? "Nothing selected yet."
                : `${explicitRoots.length} selected — folders include all their contents · ≈ ${formatBytes(estimatedBytes)}`}
            </p>
            <Button disabled={explicitRoots.length === 0} onClick={() => setStep(1)}>
              Continue
              <ArrowRightIcon data-icon="inline-end" />
            </Button>
          </div>
        </>
      ) : step === 1 ? (
        <>
          <Card className="glass">
            <CardHeader>
              <CardTitle>Destination account</CardTitle>
              <CardDescription>
                Copies land in this account’s root. The source account can’t be
                its own destination.
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-2 sm:grid-cols-2">
              {accounts.map((a) => {
                const isDisconnected = a.status === "DISCONNECTED";
                const isSource = a.id === source.id;
                const full = isStorageFull(a);
                const disabled = isSource || !a.canDestination || isDisconnected || full;
                return (
                  <button
                    key={a.id}
                    type="button"
                    disabled={disabled}
                    aria-pressed={destination?.id === a.id}
                    onClick={() => setDestId(a.id)}
                    className={cn(
                      "flex flex-col gap-2 rounded-lg border p-3 text-left transition-colors",
                      destination?.id === a.id
                        ? "border-foreground bg-foreground text-background"
                        : "border-border bg-background hover:border-foreground/40",
                      disabled && "cursor-not-allowed opacity-50 hover:border-border",
                    )}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <AccountAvatar email={a.email} displayName={a.displayName} className="size-7" />
                      <span className="truncate text-sm font-medium">{a.email}</span>
                    </span>
                    <span
                      className={cn(
                        "text-xs",
                        destination?.id === a.id ? "text-background/70" : "text-muted-foreground",
                      )}
                    >
                      {isDisconnected
                        ? "Disconnected — reconnect from Accounts"
                        : isSource
                          ? "Current source — pick another account"
                          : full
                            ? "Storage full — free space needed before it can receive"
                            : !a.canDestination
                              ? "Not destination-ready (read-only connection)"
                              : a.storageAvailable
                                ? `${formatBytes(Math.max(0, (a.quotaTotalBytes ?? 0) - a.quotaUsedBytes))} free · ${storagePercent(a)}% used`
                                : "Free space unknown"}
                    </span>
                  </button>
                );
              })}
            </CardContent>
          </Card>

          {destination && (
            <Alert>
              <TriangleAlertIcon />
              <AlertTitle>Share the selected source with the destination</AlertTitle>
              <AlertDescription>
                Google copies server-to-server as the destination account, so it
                needs read access to your selected roots. Share them with{" "}
                <span className="font-mono font-medium text-foreground">{destination.email}</span>{" "}
                in Drive before starting — otherwise those items will fail with a
                permission error.
              </AlertDescription>
            </Alert>
          )}

          <Card className="glass">
            <CardHeader>
              <CardTitle>Folder organisation</CardTitle>
              <CardDescription>How the destination layout is built.</CardDescription>
            </CardHeader>
            <CardContent>
              <ToggleGroup
                value={[mode]}
                onValueChange={(v) => v[0] && setMode(v[0] as "PRESERVE" | "FLATTEN")}
                className="grid w-full grid-cols-1 gap-2 sm:grid-cols-2"
                aria-label="Folder organisation"
              >
                <>
                  <ToggleGroupItem
                    value="PRESERVE"
                    className="flex h-auto w-full flex-col items-start gap-1.5 rounded-lg border p-4 text-left whitespace-normal data-[state=on]:border-foreground data-[state=on]:bg-foreground data-[state=on]:text-background"
                  >
                    <span className="flex items-center gap-2 text-sm font-medium">
                      <FolderTreeIcon data-icon="inline-start" /> Preserve structure
                    </span>
                    <span className="text-xs opacity-70">
                      Recreate folders exactly as they are — including the path of
                      individually picked files.
                    </span>
                  </ToggleGroupItem>
                  <ToggleGroupItem
                    value="FLATTEN"
                    className="flex h-auto w-full flex-col items-start gap-1.5 rounded-lg border p-4 text-left whitespace-normal data-[state=on]:border-foreground data-[state=on]:bg-foreground data-[state=on]:text-background"
                  >
                    <span className="flex items-center gap-2 text-sm font-medium">
                      <LayersIcon data-icon="inline-start" /> Flatten to root
                    </span>
                    <span className="text-xs opacity-70">
                      Every file lands directly in the destination root. No
                      folders are created.
                    </span>
                  </ToggleGroupItem>
                </>
              </ToggleGroup>
            </CardContent>
          </Card>

          <div className="flex items-center justify-between">
            <Button variant="outline" onClick={() => setStep(0)}>
              <ArrowLeftIcon data-icon="inline-start" /> Back
            </Button>
            <Button disabled={!destination} onClick={() => setStep(2)}>
              Review
              <ArrowRightIcon data-icon="inline-end" />
            </Button>
          </div>
        </>
      ) : (
        <>
          <Card className="glass">
            <CardHeader>
              <CardTitle>Review migration</CardTitle>
              <CardDescription>Nothing is copied until you start.</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <dl className="grid gap-3 text-sm sm:grid-cols-2">
                <div>
                  <dt className="text-muted-foreground">From</dt>
                  <dd className="font-medium">{source.email}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">To (root)</dt>
                  <dd className="font-medium">{destination?.email ?? "—"}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">Organisation</dt>
                  <dd className="font-medium">
                    {mode === "PRESERVE" ? "Preserve structure" : "Flatten to root"}
                  </dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">Estimated size</dt>
                  <dd className="font-medium">≈ {formatBytes(estimatedBytes)}</dd>
                </div>
              </dl>
              <Separator />
              <div className="flex flex-col gap-2">
                <span className="text-sm font-medium">Selected</span>
                {explicitRoots.map((item) => (
                  <div key={item.id} className="flex items-center gap-2 text-sm">
                    <FileIconTile name={item.name} mimeType={item.mimeType} className="size-7" />
                    <span className="truncate">{item.name}</span>
                    <Badge variant="secondary">{item.type === "FOLDER" ? "Folder + contents" : "File"}</Badge>
                  </div>
                ))}
              </div>
              <Separator />
              <div className="flex flex-col gap-4">
                <div className="flex items-center justify-between gap-4">
                  <Label htmlFor="verify-switch" className="flex flex-col gap-1">
                    <span>Verify copied files</span>
                    <span className="text-xs font-normal text-muted-foreground">
                      Check name, location, and checksums where Google provides them.
                    </span>
                  </Label>
                  <Switch id="verify-switch" checked={verifyChecksums} onCheckedChange={setVerifyChecksums} />
                </div>
                <div className="flex items-center justify-between gap-4">
                  <Label htmlFor="autoshare-switch" className="flex flex-col gap-1">
                    <span>Share selected items with the destination automatically</span>
                    <span className="text-xs font-normal text-muted-foreground">
                      Google copies as the destination account, so it needs read
                      access. When on, DriveShift shares your selected folders
                      and files with {destination?.email ?? "the destination"}
                      as Viewer before starting. Leave off to share manually in
                      Google Drive instead.
                    </span>
                  </Label>
                  <Switch id="autoshare-switch" checked={autoShare} onCheckedChange={setAutoShare} />
                </div>
                <div className="flex flex-col gap-2">
                  <Label>After verification</Label>
                  <ToggleGroup
                    value={[cleanup]}
                    onValueChange={(v) => v[0] && setCleanup(v[0] as "KEEP_SOURCE" | "TRASH_SOURCE")}
                    aria-label="Source cleanup"
                  >
                    <ToggleGroupItem value="KEEP_SOURCE">Keep source files</ToggleGroupItem>
                    <ToggleGroupItem value="TRASH_SOURCE">Trash source after verified copy</ToggleGroupItem>
                  </ToggleGroup>
                  {cleanup === "TRASH_SOURCE" && (
                    <p className="text-xs text-muted-foreground">
                      Source items are only trashed after their copies verify —
                      and only with your separate approval on the result page.
                    </p>
                  )}
                </div>
              </div>
              {startError && (
                <Alert variant="destructive">
                  <AlertDescription>{startError}</AlertDescription>
                </Alert>
              )}
            </CardContent>
          </Card>
          <div className="flex items-center justify-between">
            <Button variant="outline" onClick={() => setStep(1)} disabled={starting}>
              <ArrowLeftIcon data-icon="inline-start" /> Back
            </Button>
            <Button onClick={() => void startMigration()} disabled={starting || !destination}>
              {starting ? "Starting…" : "Start migration"}
              <ArrowRightIcon data-icon="inline-end" />
            </Button>
          </div>
        </>
      )}

      <Dialog open={preview !== null} onOpenChange={(open) => !open && setPreview(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              {preview && <FileIconTile name={preview.name} mimeType={preview.mimeType} />}
              <span className="truncate">{preview?.name}</span>
            </DialogTitle>
            <DialogDescription>
              {preview?.type === "FOLDER"
                ? "Folder — selecting it includes everything inside."
                : preview?.type === "SHORTCUT"
                  ? "Shortcut — skipped in MVP migrations."
                  : "Preview only — this does not select the file."}
            </DialogDescription>
          </DialogHeader>
          {preview && (
            <div className="flex flex-col gap-3 text-sm">
              {preview.type === "FILE" ? (
                previewError ? (
                  <div className="flex aspect-video items-center justify-center rounded-lg border bg-muted/40 px-6 text-center text-sm text-muted-foreground">
                    Preview unavailable for this file type.
                  </div>
                ) : previewUrl ? (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img
                    src={previewUrl}
                    alt={`Preview of ${preview.name}`}
                    className="max-h-80 w-full rounded-lg border object-contain"
                  />
                ) : (
                  <div className="flex aspect-video items-center justify-center rounded-lg border bg-muted/40">
                    <Skeleton className="h-full w-full" />
                  </div>
                )
              ) : (
                <div className="flex aspect-video items-center justify-center rounded-lg border bg-muted/40">
                  <span className="font-mono text-xs text-muted-foreground">{preview.mimeType}</span>
                </div>
              )}
              <dl className="grid grid-cols-2 gap-2 text-xs">
                <div>
                  <dt className="text-muted-foreground">Type</dt>
                  <dd className="font-medium">{preview.type}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">Size</dt>
                  <dd className="font-medium">{formatBytes(preview.sizeBytes)}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">Modified</dt>
                  <dd className="font-medium">{preview.modified}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">Drive ID</dt>
                  <dd className="truncate font-mono font-medium">{preview.id}</dd>
                </div>
              </dl>
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setPreview(null)}>Close</Button>
            {preview && preview.type !== "SHORTCUT" && (
              <Button
                onClick={() => {
                  toggleItem(preview);
                  setPreview(null);
                }}
              >
                {selectedIds.has(preview.id) ? "Remove selection" : "Select to migrate"}
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
