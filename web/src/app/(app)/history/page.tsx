"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { ArrowLeftRightIcon, HistoryIcon, PlusIcon, SearchIcon } from "lucide-react";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Progress } from "@/components/ui/progress";
import { Separator } from "@/components/ui/separator";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useAllMigrations } from "@/hooks/use-all-migrations";
import {
  migrationPercent,
  type MigrationRecord,
  type MigrationStatus,
} from "@/lib/data";
import { cn } from "@/lib/utils";

type Filter = "ALL" | "ACTIVE" | "COMPLETED" | "NEEDS_ATTENTION";

const FILTERS: { value: Filter; label: string }[] = [
  { value: "ALL", label: "All" },
  { value: "ACTIVE", label: "Active" },
  { value: "COMPLETED", label: "Completed" },
  { value: "NEEDS_ATTENTION", label: "Needs attention" },
];

function matchesFilter(m: MigrationRecord, f: Filter): boolean {
  if (f === "ALL") return true;
  if (f === "ACTIVE")
    return ["QUEUED", "SCANNING", "IN_PROGRESS"].includes(m.status);
  if (f === "COMPLETED") return m.status === "COMPLETED";
  return ["ACTION_REQUIRED", "FAILED", "PARTIALLY_COMPLETED"].includes(m.status);
}

const SAMPLE_ITEMS = [
  { name: "Projects/Project1.pdf", status: "Verified" },
  { name: "Projects/Project2.pdf", status: "Verified" },
  { name: "resume.pdf", status: "Verified" },
  { name: "source-code.zip", status: "Copying" },
];

const AUDIT = [
  { action: "Migration created", at: "09:14:02" },
  { action: "Scan completed — 200 items discovered", at: "09:14:19" },
  { action: "Folders created and verified (14)", at: "09:15:03" },
  { action: "File copy in progress", at: "09:16:41" },
];

export default function HistoryPage() {
  const stored = useAllMigrations();
  const [overrides, setOverrides] = useState<Partial<Record<string, MigrationStatus>>>({});
  const migrations = useMemo(
    () => stored.map((m) => (overrides[m.id] ? { ...m, status: overrides[m.id]! } : m)),
    [stored, overrides],
  );
  const [filter, setFilter] = useState<Filter>("ALL");
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<MigrationRecord | null>(null);
  const [cleanupChoice, setCleanupChoice] = useState<string | null>(null);

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase();
    return migrations.filter(
      (m) =>
        matchesFilter(m, filter) &&
        (!q ||
          m.title.toLowerCase().includes(q) ||
          m.sourceEmail.toLowerCase().includes(q) ||
          m.destinationEmail.toLowerCase().includes(q)),
    );
  }, [migrations, filter, search]);

  function updateStatus(id: string, status: MigrationStatus) {
    setOverrides((o) => ({ ...o, [id]: status }));
    setSelected((sel) => (sel && sel.id === id ? { ...sel, status } : sel));
  }

  const sel = selected ? migrations.find((m) => m.id === selected.id) ?? selected : null;

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-2xl font-semibold tracking-[-0.02em]">History</h1>
          <p className="text-sm text-muted-foreground">
            Every migration, its progress, and what happened along the way.
          </p>
        </div>
        <Button render={<Link href="/migrate" />}>
          <PlusIcon data-icon="inline-start" />
          New migration
        </Button>
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <ToggleGroup
          className="max-w-full overflow-x-auto"
          value={[filter]}
          onValueChange={(v) => v[0] && setFilter(v[0] as Filter)}
          aria-label="Filter migrations"
        >
          {FILTERS.map((f) => (
            <ToggleGroupItem key={f.value} value={f.value}>
              {f.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <div className="relative w-full sm:ml-auto sm:w-64">
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search migrations"
            className="pl-8"
            aria-label="Search migrations"
          />
        </div>
      </div>

      {visible.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <HistoryIcon />
            </EmptyMedia>
            <EmptyTitle>No migrations found</EmptyTitle>
            <EmptyDescription>
              {migrations.length === 0
                ? "Nothing has run yet. Start your first migration to see it here."
                : "No migrations match this filter and search."}
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button render={<Link href="/migrate" />}>
              <PlusIcon data-icon="inline-start" />
              New migration
            </Button>
          </EmptyContent>
        </Empty>
      ) : (
        <Card className="glass overflow-hidden">
          <CardContent className="px-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Migration</TableHead>
                  <TableHead className="hidden lg:table-cell">Progress</TableHead>
                  <TableHead className="hidden md:table-cell">Size</TableHead>
                  <TableHead className="hidden sm:table-cell">Status</TableHead>
                  <TableHead className="text-right">Details</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {visible.map((m) => (
                  <TableRow key={m.id}>
                    <TableCell>
                      <div className="flex flex-col gap-0.5">
                        <span className="font-medium">{m.title}</span>
                        <span className="font-mono text-xs break-all text-muted-foreground">
                          {m.sourceEmail} → {m.destinationEmail} · {m.mode}
                        </span>
                        <span className="pt-1 sm:hidden">
                          <StatusBadge status={m.status} />
                        </span>
                      </div>
                    </TableCell>
                    <TableCell className="hidden w-44 lg:table-cell">
                      <div className="flex items-center gap-2">
                        <Progress value={migrationPercent(m)} className="flex-1" />
                        <span className="font-mono text-xs text-muted-foreground">
                          {migrationPercent(m)}%
                        </span>
                      </div>
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground md:table-cell">
                      {m.sizeLabel}
                    </TableCell>
                    <TableCell className="hidden sm:table-cell">
                      <StatusBadge status={m.status} />
                    </TableCell>
                    <TableCell className="text-right">
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => {
                          setSelected(m);
                          setCleanupChoice(null);
                        }}
                      >
                        View
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}

      <Dialog open={sel !== null} onOpenChange={(open) => !open && setSelected(null)}>
        <DialogContent className="max-w-2xl">
          {sel && (
            <>
              <DialogHeader>
                <DialogTitle className="flex flex-wrap items-center gap-2">
                  <ArrowLeftRightIcon data-icon="inline-start" />
                  {sel.title}
                </DialogTitle>
                <DialogDescription className="font-mono text-xs">
                  {sel.id} · {sel.sourceEmail} → {sel.destinationEmail} · {sel.mode} ·{" "}
                  {sel.phase}
                </DialogDescription>
              </DialogHeader>

              <div className="flex flex-col gap-4">
                <div className="flex items-center gap-3">
                  <StatusBadge status={sel.status} />
                  <Progress value={migrationPercent(sel)} className="flex-1" />
                  <span className="font-mono text-sm">{migrationPercent(sel)}%</span>
                </div>

                <div className="grid grid-cols-3 gap-3 text-center">
                  {[
                    { label: "Files verified", value: `${sel.filesVerified}/${sel.filesTotal}` },
                    { label: "Folders verified", value: `${sel.foldersVerified}/${sel.foldersTotal}` },
                    { label: "Failed", value: String(sel.failed) },
                  ].map((s) => (
                    <div key={s.label} className="rounded-lg border p-3">
                      <p className="text-lg font-semibold">{s.value}</p>
                      <p className="text-xs text-muted-foreground">{s.label}</p>
                    </div>
                  ))}
                </div>

                {sel.status === "ACTION_REQUIRED" && (
                  <Alert>
                    <AlertDescription>
                      Action needed: the source account needs reconnecting before
                      this migration can continue. Reconnect it from the Dashboard,
                      then resume.
                    </AlertDescription>
                  </Alert>
                )}

                <Separator />

                <div className="flex flex-col gap-2">
                  <span className="text-sm font-medium">Items</span>
                  {SAMPLE_ITEMS.map((item) => (
                    <div key={item.name} className="flex items-center justify-between gap-3 text-sm">
                      <span className="min-w-0 flex-1 truncate">{item.name}</span>
                      <Badge
                        variant={item.status === "Verified" ? "secondary" : "outline"}
                        className="font-normal"
                      >
                        {item.status}
                      </Badge>
                    </div>
                  ))}
                  <span className="text-xs text-muted-foreground">
                    Showing recent items — full list loads from the API.
                  </span>
                </div>

                <Separator />

                <div className="flex flex-col gap-2">
                  <span className="text-sm font-medium">Audit timeline</span>
                  {AUDIT.map((a) => (
                    <div key={a.action} className="flex items-center justify-between text-sm">
                      <span>{a.action}</span>
                      <span className="font-mono text-xs text-muted-foreground">{a.at}</span>
                    </div>
                  ))}
                </div>

                {(sel.status === "COMPLETED" || sel.status === "PARTIALLY_COMPLETED") && (
                  <div className="flex flex-col gap-2 rounded-lg border p-3">
                    <span className="text-sm font-medium">Source cleanup</span>
                    {cleanupChoice ? (
                      <p className="text-sm text-muted-foreground">
                        Decision recorded:{" "}
                        <span className="font-medium text-foreground">
                          {cleanupChoice === "TRASH"
                            ? "trash verified source items"
                            : "keep source files"}
                        </span>
                        .
                      </p>
                    ) : (
                      <>
                        <p className="text-sm text-muted-foreground">
                          Copies are verified. You can keep the originals, or trash
                          the verified source items (recoverable from Drive trash).
                        </p>
                        <div className="flex gap-2">
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => setCleanupChoice("KEEP")}
                          >
                            Keep source
                          </Button>
                          <Button size="sm" onClick={() => setCleanupChoice("TRASH")}>
                            Trash source
                          </Button>
                        </div>
                      </>
                    )}
                  </div>
                )}
              </div>

              <DialogFooter className="flex flex-wrap justify-between sm:justify-between">
                <div className="flex gap-2">
                  {sel.status === "IN_PROGRESS" && (
                    <Button variant="outline" onClick={() => updateStatus(sel.id, "PAUSED")}>
                      Pause
                    </Button>
                  )}
                  {sel.status === "PAUSED" && (
                    <Button variant="outline" onClick={() => updateStatus(sel.id, "QUEUED")}>
                      Resume
                    </Button>
                  )}
                  {(sel.status === "PARTIALLY_COMPLETED" || sel.status === "FAILED") && (
                    <Button
                      variant="outline"
                      onClick={() => updateStatus(sel.id, "QUEUED")}
                    >
                      Retry failed items
                    </Button>
                  )}
                </div>
                <div className="flex gap-2">
                  {["QUEUED", "SCANNING", "IN_PROGRESS", "PAUSED"].includes(sel.status) && (
                    <Button
                      variant="outline"
                      className={cn(sel.failed > 0 && "text-destructive")}
                      onClick={() => updateStatus(sel.id, "CANCELLED")}
                    >
                      Cancel
                    </Button>
                  )}
                  <Button onClick={() => setSelected(null)}>Done</Button>
                </div>
              </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
