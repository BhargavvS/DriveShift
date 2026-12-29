"use client";

import Link from "next/link";
import {
  ArrowRightIcon,
  CheckCircle2Icon,
  FolderSyncIcon,
  HardDriveIcon,
  Link2Icon,
  PlusIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { ConnectedAccounts } from "@/components/connected-accounts";
import { StatusBadge } from "@/components/status-badge";
import { MigrationHero } from "@/components/migration-hero";
import { RecentMigrations } from "@/components/recent-migrations";
import { StorageDonut } from "@/components/storage-donut";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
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
import { Skeleton } from "@/components/ui/skeleton";
import { loginUrl } from "@/lib/api";
import { startConnect } from "@/lib/connect";
import { useDashboardData } from "@/hooks/use-dashboard";
import { canReceiveMigrations, formatBytes } from "@/lib/data";

export default function DashboardPage() {
  const { state, accounts, migrations, activeDetail, error, retry } =
    useDashboardData();
  void retry;

  if (state === "loading") {
    return (
      <>
        <Skeleton className="h-9 w-48" />
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-28 rounded-xl" />
          ))}
        </div>
        <Skeleton className="h-64 rounded-xl" />
        <div className="grid gap-4 xl:grid-cols-5">
          <Skeleton className="h-72 rounded-xl xl:col-span-3" />
          <Skeleton className="h-72 rounded-xl xl:col-span-2" />
        </div>
      </>
    );
  }

  if (state === "unauthenticated") {
    return (
      <Empty className="glass border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <Link2Icon />
          </EmptyMedia>
          <EmptyTitle>Sign in to see your dashboard</EmptyTitle>
          <EmptyDescription>
            Connect your Google Drive accounts to track storage and migrations
            here.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button render={<a href={loginUrl("/dashboard")} />}>Sign in with Google</Button>
        </EmptyContent>
      </Empty>
    );
  }

  if (state === "error") {
    return (
      <Alert variant="destructive">
        <AlertTitle>Couldn’t load your dashboard</AlertTitle>
        <AlertDescription className="flex flex-col gap-3">
          <span>{error}</span>
          <span>
            <Button variant="outline" size="sm" onClick={retry}>
              Retry
            </Button>
          </span>
        </AlertDescription>
      </Alert>
    );
  }

  const activeMigration = migrations.find((m) =>
    ["QUEUED", "SCANNING", "IN_PROGRESS"].includes(m.status),
  );
  const completedCount = migrations.filter((m) => m.status === "COMPLETED").length;
  const filesTransferred = migrations.reduce((s, m) => s + m.filesVerified, 0);
  const storageTracked = accounts
    .filter((a) => a.storageAvailable)
    .reduce((s, a) => s + a.quotaUsedBytes, 0);
  // Migrations/accounts that need the user's action, shown under the
  // storage card so the right-hand column is filled with signal, not space.
  const attentionMigrations = migrations.filter((m) =>
    ["ACTION_REQUIRED", "AWAITING_APPROVAL", "FAILED", "PARTIALLY_COMPLETED", "PAUSED"].includes(
      m.status,
    ),
  );
  const ACTION_HINTS: Record<string, string> = {
    ACTION_REQUIRED: "Reconnect the account, then resume",
    AWAITING_APPROVAL: "Approve source cleanup to finish",
    PAUSED: "Resume when ready",
    FAILED: "Review and retry",
    PARTIALLY_COMPLETED: "Review and retry failed items",
  };
  const reauthAccounts = accounts.filter((a) => a.status === "REAUTH_REQUIRED");

  const stats = [
    {
      label: "Connected accounts",
      value: String(accounts.length),
      hint: `${accounts.filter((a) => a.canSource).length} source-ready · ${accounts.filter((a) => canReceiveMigrations(a)).length} destination-ready`,
      icon: Link2Icon,
    },
    {
      label: "Files transferred",
      value: filesTransferred.toLocaleString(),
      hint: "verified at destination",
      icon: FolderSyncIcon,
    },
    {
      label: "Migrations completed",
      value: `${completedCount} / ${migrations.length}`,
      hint: "all-time",
      icon: CheckCircle2Icon,
    },
    {
      label: "Storage tracked",
      value: formatBytes(storageTracked),
      hint: "across connected accounts",
      icon: HardDriveIcon,
    },
  ];

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-[-0.03em]">Dashboard</h1>
          <p className="text-sm text-muted-foreground">
            Your accounts, storage, and where every migration stands.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={() => void startConnect("destination")}>
            <Link2Icon data-icon="inline-start" />
            Connect account
          </Button>
          <Button render={<Link href="/migrate" />}>
            <PlusIcon data-icon="inline-start" />
            New migration
          </Button>
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {stats.map((s) => (
          <Card key={s.label} className="glass">
            <CardHeader className="pb-2">
              <div className="flex items-center justify-between">
                <CardDescription>{s.label}</CardDescription>
                <s.icon className="size-4 text-muted-foreground" />
              </div>
              <CardTitle className="text-2xl">{s.value}</CardTitle>
            </CardHeader>
            <CardContent>
              <p className="text-xs text-muted-foreground">{s.hint}</p>
            </CardContent>
          </Card>
        ))}
      </div>

      {activeMigration && (
        <MigrationHero migration={activeMigration} initialDetail={activeDetail} />
      )}

      <div className="grid items-start gap-4 xl:grid-cols-5">
        <Card id="accounts" className="glass xl:col-span-3">
          <CardHeader>
            <CardTitle>Connected accounts</CardTitle>
            <CardDescription>
              Google identities DriveShift can read from and write to. Click an
              account for details.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ConnectedAccounts accounts={accounts} onChanged={retry} />
          </CardContent>
        </Card>

        <div className="flex flex-col gap-4 xl:col-span-2">
          <Card className="glass">
            <CardHeader>
              <CardTitle>Storage distribution</CardTitle>
              <CardDescription>Used space per connected account.</CardDescription>
            </CardHeader>
            <CardContent>
              <StorageDonut accounts={accounts} />
            </CardContent>
          </Card>

          <Card className="glass">
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <TriangleAlertIcon className="size-4 text-muted-foreground" />
                Needs attention
                {(attentionMigrations.length > 0 || reauthAccounts.length > 0) && (
                  <span className="rounded-full bg-destructive px-1.5 py-0.5 text-[10px] font-semibold text-white">
                    {attentionMigrations.length + reauthAccounts.length}
                  </span>
                )}
              </CardTitle>
              <CardDescription>
                Migrations waiting on you, and accounts needing reconnect.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-1">
              {attentionMigrations.length === 0 && reauthAccounts.length === 0 ? (
                <div className="relative flex items-center gap-3 overflow-hidden rounded-xl border border-emerald-500/20 bg-gradient-to-br from-emerald-500/12 via-transparent to-cyan-500/12 px-3.5 py-3">
                  <div className="pointer-events-none absolute -top-8 -right-8 size-20 rounded-full bg-emerald-400/15 blur-2xl" />
                  <span className="relative flex size-9 shrink-0 items-center justify-center rounded-full bg-emerald-500/15 ring-1 ring-emerald-500/30">
                    <CheckCircle2Icon className="size-4 text-emerald-500" />
                  </span>
                  <div className="relative min-w-0">
                    <p className="text-sm font-semibold">You&apos;re all caught up</p>
                    <p className="truncate text-xs text-muted-foreground">
                      {completedCount} completed ·{" "}
                      {accounts.filter((a) => a.status === "ACTIVE").length} accounts
                      healthy · {filesTransferred.toLocaleString()} files verified
                    </p>
                  </div>
                </div>
              ) : (
                <>
                  {attentionMigrations.map((m) => (
                    <Link
                      key={m.id}
                      href={`/history/${m.id}`}
                      className="group flex items-center gap-3 rounded-lg px-2 py-2 hover:bg-muted/60"
                    >
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span className="truncate text-sm font-medium">{m.title}</span>
                        <span className="truncate font-mono text-xs text-muted-foreground">
                          {m.sourceEmail} → {m.destinationEmail}
                        </span>
                        <span
                          className={
                            m.status === "ACTION_REQUIRED" || m.status === "AWAITING_APPROVAL"
                              ? "text-[11px] font-medium text-amber-600 dark:text-amber-400"
                              : "text-[11px] text-muted-foreground"
                          }
                        >
                          {ACTION_HINTS[m.status]}
                        </span>
                      </span>
                      <StatusBadge status={m.status} />
                      <ArrowRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
                    </Link>
                  ))}
                  {reauthAccounts.map((a) => (
                    <Link
                      key={a.id}
                      href="/accounts"
                      className="group flex items-center gap-3 rounded-lg px-2 py-2 hover:bg-muted/60"
                    >
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span className="truncate text-sm font-medium">{a.email}</span>
                        <span className="text-xs text-muted-foreground">
                          Reconnect required — credentials rejected by Google
                        </span>
                      </span>
                      <span className="shrink-0 rounded-full bg-amber-500/15 px-2 py-0.5 text-[10px] font-semibold text-amber-600 ring-1 ring-amber-500/30 dark:text-amber-400">
                        Reconnect
                      </span>
                      <ArrowRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
                    </Link>
                  ))}
                </>
              )}
            </CardContent>
          </Card>
        </div>
      </div>

      <Card className="glass">
        <CardHeader>
          <div className="flex items-center justify-between">
            <CardTitle>Recent migrations</CardTitle>
            <Button variant="ghost" size="sm" render={<Link href="/history" />}>
              View all
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <RecentMigrations migrations={migrations} />
        </CardContent>
      </Card>
    </>
  );
}
