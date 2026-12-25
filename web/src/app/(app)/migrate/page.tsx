"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import {
  ArrowLeftIcon,
  ArrowRightIcon,
  CheckCircle2Icon,
  EyeIcon,
  FileArchiveIcon,
  FileIcon,
  FileImageIcon,
  FileSpreadsheetIcon,
  FileTextIcon,
  FileVideoIcon,
  FolderIcon,
  FolderTreeIcon,
  LayersIcon,
  Link2Icon,
  SearchIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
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
import { useDisconnectedAccountIds } from "@/hooks/use-disconnected-accounts";
import {
  accounts,
  descendantIds,
  driveTree,
  findItem,
  formatBytes,
  isStorageFull,
  saveUserMigration,
  storagePercent,
  type Account,
  type DriveItem,
  type MigrationRecord,
} from "@/lib/data";
import { cn } from "@/lib/utils";

const PAGE_SIZE = 4;
type Crumb = { id: string; name: string };
const ROOT_CRUMB: Crumb = { id: "root", name: "My Drive" };

function itemIcon(item: DriveItem) {
  if (item.type === "FOLDER") return FolderIcon;
  if (item.type === "SHORTCUT") return Link2Icon;
  if (item.mimeType === "application/pdf") return FileTextIcon;
  if (item.mimeType.startsWith("image/")) return FileImageIcon;
  if (item.mimeType.startsWith("video/")) return FileVideoIcon;
  if (item.mimeType.includes("zip")) return FileArchiveIcon;
  if (item.mimeType.includes("spreadsheet") || item.mimeType.includes("sheet"))
    return FileSpreadsheetIcon;
  return FileIcon;
}

const STEPS = ["Source", "Destination & mode", "Review"];

export default function MigratePage() {
  const [step, setStep] = useState(0);
  const [sourceId, setSourceId] = useState(
    accounts.find((a) => a.canSource)?.id ?? accounts[0].id,
  );
  const [destId, setDestId] = useState(
    accounts.find(
      (a) => a.canDestination && a.id !== sourceId && !isStorageFull(a),
    )?.id ?? "",
  );
  const [mode, setMode] = useState<"PRESERVE" | "FLATTEN">("PRESERVE");
  const [cleanup, setCleanup] = useState<"KEEP_SOURCE" | "TRASH_SOURCE">("KEEP_SOURCE");
  const [verifyChecksums, setVerifyChecksums] = useState(true);

  const [path, setPath] = useState<Crumb[]>([ROOT_CRUMB]);
  const [visibleCount, setVisibleCount] = useState(PAGE_SIZE);
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [preview, setPreview] = useState<DriveItem | null>(null);
  const [created, setCreated] = useState<MigrationRecord | null>(null);

  const disconnectedIds = useDisconnectedAccountIds();
  const source =
    accounts.find((a) => a.id === sourceId && !disconnectedIds.includes(a.id)) ??
    accounts.find((a) => a.canSource && !disconnectedIds.includes(a.id)) ??
    accounts[0];
  const destIsUsable =
    destId &&
    !disconnectedIds.includes(destId) &&
    !isStorageFull(accounts.find((a) => a.id === destId) ?? accounts[0]);
  const effectiveDestId = destIsUsable
    ? destId
    : (accounts.find(
        (a) =>
          a.canDestination &&
          a.id !== source.id &&
          !disconnectedIds.includes(a.id) &&
          !isStorageFull(a),
      )?.id ?? "");
  const destination = accounts.find((a) => a.id === effectiveDestId);

  const currentFolder = path[path.length - 1];
  const allItems = useMemo(
    () => driveTree[currentFolder.id] ?? [],
    [currentFolder.id],
  );
  const visibleItems = useMemo(() => {
    const q = search.trim().toLowerCase();
    const pool = q
      ? allItems.filter((i) => i.name.toLowerCase().includes(q))
      : allItems;
    return pool.slice(0, q ? pool.length : visibleCount);
  }, [allItems, search, visibleCount]);
  const hasMore = !search && visibleCount < allItems.length;

  const selectedFolders = selected.filter(
    (id) => findItem(id)?.type === "FOLDER",
  );
  const isLocked = (item: DriveItem) =>
    item.type !== "SHORTCUT" &&
    selectedFolders.some(
      (f) => f !== item.id && descendantIds(f).includes(item.id),
    );
  const explicitRoots = useMemo(
    () => selected.filter((id) => !isLocked(findItem(id) ?? ({} as DriveItem))),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [selected],
  );
  const estimatedBytes = useMemo(
    () =>
      [...new Set(selected)].reduce((sum, id) => {
        const item = findItem(id);
        return sum + (item?.type === "FILE" ? (item.sizeBytes ?? 0) : 0);
      }, 0),
    [selected],
  );

  function toggleItem(item: DriveItem) {
    if (item.type === "SHORTCUT" || isLocked(item)) return;
    if (item.type === "FOLDER") {
      if (selected.includes(item.id)) {
        const remove = new Set([item.id, ...descendantIds(item.id)]);
        setSelected((s) => s.filter((id) => !remove.has(id)));
      } else {
        setSelected((s) => [
          ...s.filter((id) => !descendantIds(item.id).includes(id)),
          item.id,
          ...descendantIds(item.id),
        ]);
      }
      return;
    }
    setSelected((s) =>
      s.includes(item.id) ? s.filter((id) => id !== item.id) : [...s, item.id],
    );
  }

  function openFolder(item: DriveItem) {
    setPath((p) => [...p, { id: item.id, name: item.name }]);
    setVisibleCount(PAGE_SIZE);
    setSearch("");
  }

  function jumpTo(index: number) {
    setPath((p) => p.slice(0, index + 1));
    setVisibleCount(PAGE_SIZE);
    setSearch("");
  }

  function pickSource(account: Account) {
    setSourceId(account.id);
    setSelected([]);
    if (destId === account.id) {
      setDestId(
        accounts.find(
          (a) =>
            a.canDestination && a.id !== account.id && !isStorageFull(a),
        )?.id ?? "",
      );
    }
  }

  function startMigration() {
    if (!destination || isStorageFull(destination)) return;
    const ids = new Set(selected);
    const folders = [...ids].filter((id) => findItem(id)?.type === "FOLDER").length;
    const files = [...ids].filter((id) => findItem(id)?.type === "FILE").length;
    const record: MigrationRecord = {
      id: `mig_${Math.random().toString(16).slice(2, 7)}`,
      title: `${source.displayName} → ${destination.displayName}`,
      sourceEmail: source.email,
      destinationEmail: destination.email,
      mode,
      status: "QUEUED",
      phase: "SCAN",
      foldersTotal: folders,
      foldersVerified: 0,
      filesTotal: files,
      filesVerified: 0,
      failed: 0,
      sizeLabel: formatBytes(estimatedBytes),
      createdAt: new Date().toISOString(),
    };
    saveUserMigration(record);
    setCreated(record);
    setStep(3);
  }

  function resetWizard() {
    setStep(0);
    setSelected([]);
    setPath([ROOT_CRUMB]);
    setCreated(null);
  }

  return (
    <>
      <div className="flex flex-col gap-1">
        <h1 className="text-2xl font-semibold tracking-[-0.02em]">Migrate</h1>
        <p className="text-sm text-muted-foreground">
          Pick a source, choose files and folders, then copy them — server-side —
          into another Drive account.
        </p>
      </div>

      {/* Stepper */}
      <div className="flex items-center gap-2">
        {STEPS.map((label, i) => (
          <div key={label} className="flex items-center gap-2">
            <span
              className={cn(
                "flex size-6 items-center justify-center rounded-full border text-xs font-medium",
                i < step || (step === 3)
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
                i === step
                  ? "font-medium"
                  : "hidden text-muted-foreground min-[480px]:inline",
              )}
            >
              {label}
            </span>
            {i < STEPS.length - 1 && (
              <span
                className={cn(
                  "mx-1 h-px w-8 sm:w-12",
                  i < step ? "bg-foreground" : "bg-border",
                )}
              />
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
            <span className="font-mono text-xs text-muted-foreground">{created.id}</span>
            <div className="flex gap-2">
              <Button variant="outline" onClick={resetWizard}>
                New migration
              </Button>
              <Button render={<Link href="/history" />}>View in History</Button>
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
                .filter((a) => a.canSource && !disconnectedIds.includes(a.id))
                .map((a) => (
                  <button
                    key={a.id}
                    type="button"
                    onClick={() => pickSource(a)}
                    aria-pressed={source.id === a.id}
                    className={cn(
                      "flex items-center gap-2 rounded-lg border px-3 py-2 text-left text-sm transition-colors",
                      source.id === a.id
                        ? "border-foreground bg-foreground text-background"
                        : "border-border bg-background hover:border-foreground/40",
                    )}
                  >
                    <Avatar className="size-6">
                      <AvatarFallback
                        className={cn(
                          "text-[10px]",
                          source.id === a.id
                            ? "bg-background text-foreground"
                            : "bg-muted text-foreground",
                        )}
                      >
                        {a.displayName.slice(0, 2).toUpperCase()}
                      </AvatarFallback>
                    </Avatar>
                    <span className="flex flex-col">
                      <span>{a.email}</span>
                      {isStorageFull(a) && (
                        <span className="text-[11px] opacity-70">
                          Full — source only
                        </span>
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
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Search by name"
                    className="pl-8"
                    aria-label="Search by name"
                  />
                </div>
              </div>
              <nav aria-label="Breadcrumb" className="flex flex-wrap items-center gap-1 text-sm">
                {path.map((crumb, i) => (
                  <span key={crumb.id} className="flex items-center gap-1">
                    {i > 0 && <span className="text-muted-foreground">/</span>}
                    <button
                      type="button"
                      onClick={() => jumpTo(i)}
                      className={cn(
                        "rounded px-1 py-0.5 hover:bg-muted",
                        i === path.length - 1 && "font-medium",
                      )}
                    >
                      {crumb.name}
                    </button>
                  </span>
                ))}
              </nav>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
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
                  {visibleItems.map((item) => {
                    const Icon = itemIcon(item);
                    const locked = isLocked(item);
                    const checked = selected.includes(item.id);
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
                            <span className="flex size-8 shrink-0 items-center justify-center rounded-md border bg-muted/60">
                              <Icon className="size-4" />
                            </span>
                            {item.type === "FOLDER" ? (
                              <button
                                type="button"
                                onClick={() => openFolder(item)}
                                className="font-medium hover:underline"
                              >
                                {item.name}
                              </button>
                            ) : (
                              <span className="truncate">{item.name}</span>
                            )}
                            {item.type === "SHORTCUT" && (
                              <Badge variant="outline">Shortcut</Badge>
                            )}
                            {locked && (
                              <Badge variant="secondary">Included</Badge>
                            )}
                          </div>
                        </TableCell>
                        <TableCell className="hidden text-muted-foreground sm:table-cell">
                          {item.type === "FOLDER" ? "—" : formatBytes(item.sizeBytes)}
                        </TableCell>
                        <TableCell className="hidden text-muted-foreground md:table-cell">
                          {item.modified}
                        </TableCell>
                        <TableCell className="text-right">
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={`Preview ${item.name}`}
                            onClick={() => setPreview(item)}
                          >
                            <EyeIcon data-icon="inline-start" />
                          </Button>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
              {visibleItems.length === 0 && (
                <p className="py-6 text-center text-sm text-muted-foreground">
                  Nothing matches “{search}” here.
                </p>
              )}
              {hasMore && (
                <Button
                  variant="outline"
                  onClick={() => setVisibleCount((c) => c + PAGE_SIZE)}
                >
                  Load more ({allItems.length - visibleCount} remaining)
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
            <Button
              disabled={explicitRoots.length === 0}
              onClick={() => setStep(1)}
            >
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
                const isDisconnected = disconnectedIds.includes(a.id);
                const isSource = a.id === source.id;
                const full = isStorageFull(a);
                const disabled =
                  isSource || !a.canDestination || isDisconnected || full;
                return (
                  <button
                    key={a.id}
                    type="button"
                    disabled={disabled}
                    aria-pressed={effectiveDestId === a.id}
                    onClick={() => setDestId(a.id)}
                    className={cn(
                      "flex flex-col gap-2 rounded-lg border p-3 text-left transition-colors",
                      effectiveDestId === a.id
                        ? "border-foreground bg-foreground text-background"
                        : "border-border bg-background hover:border-foreground/40",
                      disabled && "cursor-not-allowed opacity-50 hover:border-border",
                    )}
                  >
                    <span className="flex items-center gap-2">
                      <Avatar className="size-7">
                        <AvatarFallback
                          className={cn(
                            "text-[10px]",
                            effectiveDestId === a.id
                              ? "bg-background text-foreground"
                              : "bg-muted text-foreground",
                          )}
                        >
                          {a.displayName.slice(0, 2).toUpperCase()}
                        </AvatarFallback>
                      </Avatar>
                      <span className="truncate text-sm font-medium">{a.email}</span>
                    </span>
                    <span
                      className={cn(
                        "text-xs",
                        effectiveDestId === a.id ? "text-background/70" : "text-muted-foreground",
                      )}
                    >
                      {isDisconnected
                        ? "Disconnected — reconnect from the Dashboard"
                        : isSource
                          ? "Current source — pick another account"
                          : full
                            ? "Storage full — free space needed before it can receive"
                            : !a.canDestination
                              ? "Not destination-ready (read-only connection)"
                              : `${formatBytes(
                                  Math.max(0, (a.quotaTotalBytes ?? 0) - a.quotaUsedBytes),
                                )} free · ${storagePercent(a)}% used`}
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
                <span className="font-mono font-medium text-foreground">
                  {destination.email}
                </span>{" "}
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
                onValueChange={(v) =>
                  v[0] && setMode(v[0] as "PRESERVE" | "FLATTEN")
                }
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
                  <dd className="font-medium">{destination?.email}</dd>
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
                {explicitRoots.map((id) => {
                  const item = findItem(id);
                  if (!item) return null;
                  const Icon = itemIcon(item);
                  return (
                    <div key={id} className="flex items-center gap-2 text-sm">
                      <Icon className="size-4 text-muted-foreground" />
                      <span className="truncate">{item.name}</span>
                      <Badge variant="secondary">{item.type === "FOLDER" ? "Folder + contents" : "File"}</Badge>
                    </div>
                  );
                })}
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
                  <Switch
                    id="verify-switch"
                    checked={verifyChecksums}
                    onCheckedChange={setVerifyChecksums}
                  />
                </div>
                <div className="flex flex-col gap-2">
                  <Label>After verification</Label>
                  <ToggleGroup
                    value={[cleanup]}
                    onValueChange={(v) =>
                      v[0] && setCleanup(v[0] as "KEEP_SOURCE" | "TRASH_SOURCE")
                    }
                    aria-label="Source cleanup"
                  >
                    <ToggleGroupItem value="KEEP_SOURCE">Keep source files</ToggleGroupItem>
                    <ToggleGroupItem value="TRASH_SOURCE">
                      Trash source after verified copy
                    </ToggleGroupItem>
                  </ToggleGroup>
                  {cleanup === "TRASH_SOURCE" && (
                    <p className="text-xs text-muted-foreground">
                      Source items are only trashed after their copies verify —
                      and only with your separate approval on the result page.
                    </p>
                  )}
                </div>
              </div>
            </CardContent>
          </Card>
          <div className="flex items-center justify-between">
            <Button variant="outline" onClick={() => setStep(1)}>
              <ArrowLeftIcon data-icon="inline-start" /> Back
            </Button>
            <Button onClick={startMigration}>
              Start migration
              <ArrowRightIcon data-icon="inline-end" />
            </Button>
          </div>
        </>
      )}

      <Dialog open={preview !== null} onOpenChange={(open) => !open && setPreview(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              {preview && (() => {
                const Icon = itemIcon(preview);
                return <Icon className="size-5" />;
              })()}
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
              <div className="flex aspect-video items-center justify-center rounded-lg border bg-muted/40">
                <span className="font-mono text-xs text-muted-foreground">
                  {preview.mimeType}
                </span>
              </div>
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
            <Button variant="outline" onClick={() => setPreview(null)}>
              Close
            </Button>
            {preview && preview.type !== "SHORTCUT" && (
              <Button
                onClick={() => {
                  toggleItem(preview);
                  setPreview(null);
                }}
              >
                {selected.includes(preview.id) ? "Remove selection" : "Select to migrate"}
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
