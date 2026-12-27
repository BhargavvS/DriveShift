"use client";

import { useParams, useRouter } from "next/navigation";
import { ArrowLeftIcon, ArrowLeftRightIcon, HistoryIcon } from "lucide-react";
import { StatusBadge, VerifiedBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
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
import { useAllMigrations } from "@/hooks/use-all-migrations";
import {
  migrationPercent,
  type MigrationStatus,
} from "@/lib/data";
import { useState } from "react";

function fmtDateTime(iso: string, offsetSec = 0): string {
  const d = new Date(new Date(iso).getTime() + offsetSec * 1000);
  return new Intl.DateTimeFormat("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
  }).format(d);
}

const ITEM_NAMES = [
  "Projects/Project1.pdf",
  "Projects/Project2.pdf",
  "Projects/source-code.zip",
  "resume.pdf",
  "Semester notes/os-notes.pdf",
  "Semester notes/dbms-notes.pdf",
  "timetable-fall.pdf",
  "Photos 2025/IMG_001.jpg",
];

function itemState(index: number, status: MigrationStatus): string {
  if (status === "COMPLETED") return "Verified";
  if (status === "PARTIALLY_COMPLETED")
    return index >= ITEM_NAMES.length - 2 ? "Failed" : "Verified";
  if (status === "IN_PROGRESS") return index < 3 ? "Verified" : index === 3 ? "Copying" : "Pending";
  if (status === "ACTION_REQUIRED") return index === 0 ? "Failed" : "Pending";
  return "Pending";
}

export default function MigrationDetailPage() {
  const router = useRouter();
  const { id } = useParams<{ id: string }>();
  const migrations = useAllMigrations();
  const migration = migrations.find((m) => m.id === id);
  const [override, setOverride] = useState<MigrationStatus | null>(null);
  const [cleanupChoice, setCleanupChoice] = useState<string | null>(null);

  if (!migration) {
    return (
      <Empty className="glass border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <HistoryIcon />
          </EmptyMedia>
          <EmptyTitle>Migration not found</EmptyTitle>
          <EmptyDescription>
            This migration may have been removed, or the link is stale.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button onClick={() => router.push("/history")}>Back to History</Button>
        </EmptyContent>
      </Empty>
    );
  }

  const status = override ?? migration.status;
  const shown = { ...migration, status };
  const pct = migrationPercent(shown);
  const audit = [
    { action: "Migration created", offset: 0 },
    { action: `Scan completed — ${migration.filesTotal + migration.foldersTotal} items discovered`, offset: 17 },
    { action: `Folders created and verified (${migration.foldersVerified})`, offset: 61 },
    { action: "File copy in progress", offset: 159 },
    ...(migration.failed > 0
      ? [{ action: `${migration.failed} item(s) failed permanently`, offset: 240 }]
      : []),
  ];

  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="outline" size="sm" onClick={() => router.back()}>
          <ArrowLeftIcon data-icon="inline-start" />
          Back to History
        </Button>
        <span className="font-mono text-xs text-muted-foreground">{migration.id}</span>
      </div>

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <h1 className="flex items-center gap-2 text-2xl font-semibold tracking-[-0.02em]">
            <ArrowLeftRightIcon data-icon="inline-start" />
            {migration.title}
          </h1>
          <p className="font-mono text-xs break-all text-muted-foreground">
            {migration.sourceEmail} → {migration.destinationEmail} · {migration.mode} ·{" "}
            {migration.phase}
          </p>
          <p className="text-sm text-muted-foreground">
            Created {fmtDateTime(migration.createdAt)}
          </p>
        </div>
        <StatusBadge status={status} />
      </div>

      {status === "ACTION_REQUIRED" && (
        <Alert>
          <AlertDescription>
            Action needed: the source account needs reconnecting before this
            migration can continue. Reconnect it from Accounts, then resume.
          </AlertDescription>
        </Alert>
      )}

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle>Progress</CardTitle>
          <CardDescription>
            {migration.filesVerified + migration.foldersVerified} of{" "}
            {migration.filesTotal + migration.foldersTotal} items verified ·{" "}
            {migration.sizeLabel}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <div className="flex items-center gap-3">
            <Progress value={pct} className="flex-1" />
            <span className="font-mono text-lg font-medium tabular-nums">{pct}%</span>
          </div>
          <div className="grid grid-cols-3 gap-3 text-center">
            {[
              { label: "Files verified", value: `${migration.filesVerified}/${migration.filesTotal}` },
              { label: "Folders verified", value: `${migration.foldersVerified}/${migration.foldersTotal}` },
              { label: "Failed", value: String(migration.failed) },
            ].map((s) => (
              <div key={s.label} className="rounded-lg border bg-card/60 p-3 backdrop-blur">
                <p className="text-lg font-semibold tabular-nums">{s.value}</p>
                <p className="text-xs text-muted-foreground">{s.label}</p>
              </div>
            ))}
          </div>
        </CardContent>
      </Card>

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle>Items</CardTitle>
        </CardHeader>
        <CardContent className="px-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="text-right">Verification</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {ITEM_NAMES.map((name, i) => {
                const state = itemState(i, status);
                return (
                  <TableRow key={name}>
                    <TableCell className="max-w-0">
                      <span className="block truncate">{name}</span>
                    </TableCell>
                    <TableCell className="text-right">
                      {state === "Verified" ? (
                        <VerifiedBadge />
                      ) : state === "Failed" ? (
                        <Badge
                          variant="destructive"
                          className="border-transparent bg-red-600! font-normal text-white hover:bg-red-600/90"
                        >
                          <span className="size-1.5 rounded-full bg-white" />
                          {state}
                        </Badge>
                      ) : state === "Pending" ? (
                        <Badge
                          variant="outline"
                          className="border-transparent bg-yellow-400 font-normal text-black hover:bg-yellow-400/90"
                        >
                          <span className="size-1.5 rounded-full bg-white" />
                          {state}
                        </Badge>
                      ) : (
                        <Badge variant="outline" className="font-normal">
                          {state}
                        </Badge>
                      )}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle>Audit log</CardTitle>
          <CardDescription>Every recorded event for this migration.</CardDescription>
        </CardHeader>
        <CardContent className="px-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Event</TableHead>
                <TableHead className="text-right">Date &amp; time</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {audit.map((a) => (
                <TableRow key={a.action}>
                  <TableCell>{a.action}</TableCell>
                  <TableCell className="text-right font-mono text-xs whitespace-nowrap text-muted-foreground">
                    {fmtDateTime(migration.createdAt, a.offset)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {(status === "COMPLETED" || status === "PARTIALLY_COMPLETED") && (
        <Card className="glass lift-card">
          <CardHeader>
            <CardTitle>Source cleanup</CardTitle>
            <CardDescription>
              Copies are verified. Trash only touches verified source items.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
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
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" onClick={() => setCleanupChoice("KEEP")}>
                  Keep source
                </Button>
                <Button onClick={() => setCleanupChoice("TRASH")}>Trash source</Button>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      <Separator />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap gap-2">
          {status === "IN_PROGRESS" && (
            <Button variant="outline" onClick={() => setOverride("PAUSED")}>
              Pause
            </Button>
          )}
          {status === "PAUSED" && (
            <Button variant="outline" onClick={() => setOverride("QUEUED")}>
              Resume
            </Button>
          )}
          {(status === "PARTIALLY_COMPLETED" || status === "FAILED") && (
            <Button variant="outline" onClick={() => setOverride("QUEUED")}>
              Retry failed items
            </Button>
          )}
        </div>
        {["QUEUED", "SCANNING", "IN_PROGRESS", "PAUSED"].includes(status) && (
          <Button
            className="border-transparent bg-red-600 text-white hover:bg-red-600/90"
            onClick={() => setOverride("CANCELLED")}
          >
            Cancel migration
          </Button>
        )}
      </div>
    </>
  );
}
