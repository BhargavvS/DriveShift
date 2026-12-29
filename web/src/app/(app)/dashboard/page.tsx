"use client";

import Link from "next/link";
import {
  CheckCircle2Icon,
  FolderSyncIcon,
  HardDriveIcon,
  Link2Icon,
  PlusIcon,
} from "lucide-react";
import { ConnectedAccounts } from "@/components/connected-accounts";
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

      {activeMigration ? (
        <MigrationHero migration={activeMigration} initialDetail={activeDetail} />
      ) : (
        <Card className="glass">
          <CardContent className="flex flex-col items-center gap-3 py-10 text-center">
            <p className="text-sm font-medium">No migration running</p>
            <p className="max-w-sm text-sm text-muted-foreground">
              Start one from Migrate — it keeps running server-side even if you
              close this tab.
            </p>
            <Button render={<Link href="/migrate" />}>
              <PlusIcon data-icon="inline-start" />
              New migration
            </Button>
          </CardContent>
        </Card>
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

        <Card className="glass xl:col-span-2">
          <CardHeader>
            <CardTitle>Storage distribution</CardTitle>
            <CardDescription>Used space per connected account.</CardDescription>
          </CardHeader>
          <CardContent>
            <StorageDonut accounts={accounts} />
          </CardContent>
        </Card>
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
