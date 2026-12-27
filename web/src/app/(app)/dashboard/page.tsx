import Link from "next/link";
import {
  ArrowLeftRightIcon,
  CheckCircle2Icon,
  FolderSyncIcon,
  HardDriveIcon,
  Link2Icon,
  PlusIcon,
} from "lucide-react";
import { ConnectedAccounts } from "@/components/connected-accounts";
import { RecentMigrations } from "@/components/recent-migrations";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import {
  accounts,
  canReceiveMigrations,
  formatBytes,
  migrationPercent,
  mockMigrations,
} from "@/lib/data";

const active = mockMigrations.find((m) => m.status === "IN_PROGRESS") ?? mockMigrations[0];
const completedCount = mockMigrations.filter((m) => m.status === "COMPLETED").length;
const filesTransferred = mockMigrations.reduce((sum, m) => sum + m.filesVerified, 0);

const STATS = [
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
    value: `${completedCount} / ${mockMigrations.length}`,
    hint: "all-time in this demo workspace",
    icon: CheckCircle2Icon,
  },
  {
    label: "Storage tracked",
    value: formatBytes(accounts.reduce((s, a) => s + a.quotaUsedBytes, 0)),
    hint: "across connected accounts",
    icon: HardDriveIcon,
  },
];

export default function DashboardPage() {
  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-2xl font-semibold tracking-[-0.02em]">Dashboard</h1>
          <p className="text-sm text-muted-foreground">
            Your accounts, storage, and where every migration stands.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" render={<a href="#accounts" />}>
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
        {STATS.map((s) => (
          <Card key={s.label} className="glass lift-card">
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

      <Card className="glass lift-card">
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-1 flex-col gap-1">
              <CardTitle className="flex items-center gap-2">
                <ArrowLeftRightIcon data-icon="inline-start" />
                {active.title}
              </CardTitle>
              <CardDescription className="font-mono text-xs">
                {active.sourceEmail} → {active.destinationEmail} · {active.mode} ·{" "}
                {active.phase}
              </CardDescription>
            </div>
            <StatusBadge status={active.status} />
          </div>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <Progress value={migrationPercent(active)} />
          <div className="flex flex-wrap gap-x-6 gap-y-1 text-sm text-muted-foreground">
            <span>
              Files{" "}
              <span className="font-medium text-foreground">
                {active.filesVerified}/{active.filesTotal}
              </span>
            </span>
            <span>
              Folders{" "}
              <span className="font-medium text-foreground">
                {active.foldersVerified}/{active.foldersTotal}
              </span>
            </span>
            <span>
              Size{" "}
              <span className="font-medium text-foreground">{active.sizeLabel}</span>
            </span>
            <span className="ml-auto shrink-0 font-mono text-sm font-medium whitespace-nowrap text-foreground tabular-nums">
              {migrationPercent(active)}%
            </span>
          </div>
        </CardContent>
      </Card>

      <div className="grid items-start gap-4 xl:grid-cols-5">
        <Card id="accounts" className="glass lift-card xl:col-span-3">
          <CardHeader>
            <CardTitle>Connected accounts</CardTitle>
            <CardDescription>
              Google identities DriveShift can read from and write to.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ConnectedAccounts />
          </CardContent>
        </Card>

        <Card className="glass lift-card xl:col-span-2">
          <CardHeader>
            <div className="flex items-center justify-between">
              <CardTitle>Recent migrations</CardTitle>
              <Button variant="ghost" size="sm" render={<Link href="/history" />}>
                View all
              </Button>
            </div>
          </CardHeader>
          <CardContent>
            <RecentMigrations />
          </CardContent>
        </Card>
      </div>
    </>
  );
}
