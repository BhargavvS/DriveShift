"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { HistoryIcon, PlusIcon, SearchIcon } from "lucide-react";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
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
import { migrationPercent, type MigrationRecord } from "@/lib/data";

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

export default function HistoryPage() {
  const migrations = useAllMigrations();
  const [filter, setFilter] = useState<Filter>("ALL");
  const [search, setSearch] = useState("");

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
        <Empty className="glass border">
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
        <Card className="glass lift-card">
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
                      <div className="flex min-w-0 flex-col gap-0.5">
                        <span className="font-medium">{m.title}</span>
                        <span className="font-mono text-xs break-all text-muted-foreground">
                          {m.sourceEmail} → {m.destinationEmail} · {m.mode}
                        </span>
                        <span className="pt-1 sm:hidden">
                          <StatusBadge status={m.status} />
                        </span>
                      </div>
                    </TableCell>
                    <TableCell className="hidden w-48 lg:table-cell">
                      <div className="flex items-center gap-2">
                        <Progress value={migrationPercent(m)} className="flex-1" />
                        <span className="w-10 font-mono text-xs text-muted-foreground tabular-nums">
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
                        render={<Link href={`/history/${m.id}`} />}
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
    </>
  );
}
