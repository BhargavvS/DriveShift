"use client";

import { ArrowRightIcon } from "lucide-react";
import { StatusBadge } from "@/components/status-badge";
import { Progress } from "@/components/ui/progress";
import { useAllMigrations } from "@/hooks/use-all-migrations";
import { migrationPercent } from "@/lib/data";

export function RecentMigrations() {
  const migrations = useAllMigrations();

  if (migrations.length === 0) {
    return <p className="text-sm text-muted-foreground">Loading migrations…</p>;
  }

  return (
    <div className="flex flex-col divide-y">
      {migrations.slice(0, 5).map((m) => (
        <div
          key={m.id}
          className="flex flex-col gap-2 py-3.5 first:pt-0 last:pb-0 sm:flex-row sm:items-center sm:gap-4"
        >
          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="truncate text-sm font-medium">{m.title}</span>
            <span className="font-mono text-xs break-all text-muted-foreground">
              {m.sourceEmail} → {m.destinationEmail}
            </span>
          </div>
          <div className="flex items-center gap-3">
            <Progress value={migrationPercent(m)} className="w-24" />
            <span className="w-10 font-mono text-xs text-muted-foreground tabular-nums">
              {migrationPercent(m)}%
            </span>
            <StatusBadge status={m.status} />
            <ArrowRightIcon className="size-4 text-muted-foreground" />
          </div>
        </div>
      ))}
    </div>
  );
}
