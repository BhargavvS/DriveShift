"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { ArrowLeftRightIcon, CheckIcon } from "lucide-react";
import { StatusBadge } from "@/components/status-badge";
import { VelocitySparkline, type VelocityPoint } from "@/components/velocity-sparkline";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { useMigrationDetail, type MigrationDetail } from "@/hooks/use-dashboard";
import type { MigrationRecord } from "@/lib/data";
import { cn } from "@/lib/utils";

const PHASES = [
  { key: "SCAN", label: "Scan" },
  { key: "FOLDERS", label: "Folders" },
  { key: "COPY", label: "Copy" },
  { key: "VERIFY", label: "Verify" },
  { key: "DONE", label: "Done" },
] as const;

function phaseIndex(phase: string, status: string): number {
  if (status === "COMPLETED" || phase === "DONE") return 4;
  if (phase === "SCAN") return 0;
  if (phase === "FOLDER_CREATE" || phase === "FOLDER_VERIFY") return 1;
  if (phase === "FILE_COPY") return 2;
  if (phase === "FILE_VERIFY") return 3;
  return 4; // FINALIZE / SOURCE_CLEANUP — verification done, wrapping up
}

export function MigrationHero({
  migration,
  initialDetail,
}: {
  migration: MigrationRecord;
  initialDetail: MigrationDetail | null;
}) {
  const [seed] = useState<MigrationDetail | null>(initialDetail);
  const [points, setPoints] = useState<VelocityPoint[]>(() => {
    const done =
      (initialDetail?.progress?.verifiedFiles ?? migration.filesVerified) +
      (initialDetail?.progress?.verifiedFolders ?? migration.foldersVerified);
    return [{ t: Date.now(), done }];
  });
  const sampleRef = useRef<string>("");
  const { detail: polled } = useMigrationDetail(migration.id);
  const detail = polled ?? seed;
  const progress = detail?.progress;
  const doneCount =
    (progress?.verifiedFiles ?? migration.filesVerified) +
    (progress?.verifiedFolders ?? migration.foldersVerified);
  const totalCount = progress
    ? progress.totalFiles + progress.totalFolders
    : migration.filesTotal + migration.foldersTotal;
  const scanComplete = progress?.scanComplete ?? totalCount > 0;
  const pct = totalCount > 0 ? Math.round((doneCount / totalCount) * 100) : 0;
  const active = ["QUEUED", "SCANNING", "IN_PROGRESS"].includes(migration.status);
  const currentPhase = phaseIndex(detail?.currentPhase ?? migration.phase, migration.status);

  // Poll detail every 3s while active; derive the displayed detail and
  // append a velocity sample whenever a *new* poll result arrives.
  useEffect(() => {
    if (!polled?.progress) return;
    const key = `${polled.status}:${polled.progress.verifiedFiles + polled.progress.verifiedFolders}`;
    if (sampleRef.current === key) return;
    sampleRef.current = key;
    const done = polled.progress.verifiedFiles + polled.progress.verifiedFolders;
    setPoints((prev) => [...prev, { t: Date.now(), done }].slice(-40));
  }, [polled]);

  // Speed (items/min over the sampled window) + ETA.
  let speedLabel = "Measuring speed…";
  if (points.length >= 2 && active) {
    const first = points[0];
    const last = points[points.length - 1];
    const minutes = Math.max(0.05, (last.t - first.t) / 60000);
    const rate = (last.done - first.done) / minutes;
    if (rate > 0.5) {
      const etaMin = Math.ceil((totalCount - last.done) / rate);
      speedLabel = `≈ ${rate.toFixed(0)} items/min · ETA ${etaMin}m`;
    }
  } else if (!active && migration.status === "COMPLETED") {
    speedLabel = "Finished";
  }

  return (
    <Card className="glass lift-card">
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <CardTitle className="flex items-center gap-2">
              <ArrowLeftRightIcon data-icon="inline-start" />
              {migration.title}
            </CardTitle>
            <CardDescription className="font-mono text-xs break-all sm:break-normal">
              {migration.sourceEmail} → {migration.destinationEmail} · {migration.mode}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <StatusBadge status={migration.status} />
            <Button variant="outline" size="sm" render={<Link href={`/history/${migration.id}`}>View details</Link>} />
          </div>
        </div>
      </CardHeader>

      <CardContent className="flex flex-col gap-5">
        {/* Phase stepper */}
        <ol className="flex items-center" aria-label="Migration phases">
          {PHASES.map((p, i) => {
            const state = i < currentPhase || (currentPhase === 4 && migration.status === "COMPLETED")
              ? "done"
              : i === currentPhase
                ? "current"
                : "upcoming";
            return (
              <li key={p.key} className={cn("flex items-center", i < PHASES.length - 1 && "flex-1")}>
                <span className="flex flex-col items-center gap-1.5">
                  <span
                    className={cn(
                      "flex size-7 items-center justify-center rounded-full border text-[11px] font-medium transition-colors duration-300",
                      state === "done" && "border-transparent bg-[#10b981] text-white dark:bg-[#34d399] dark:text-black",
                      state === "current" && "border-foreground bg-foreground font-semibold text-background",
                      state === "upcoming" && "border-border text-muted-foreground",
                    )}
                  >
                    {state === "done" ? <CheckIcon className="size-3.5" /> : i + 1}
                  </span>
                  <span
                    className={cn(
                      "font-mono text-[10px] tracking-wide uppercase",
                      state === "upcoming" ? "text-muted-foreground" : "font-medium",
                    )}
                  >
                    {p.label}
                  </span>
                </span>
                {i < PHASES.length - 1 && (
                  <span
                    className={cn(
                      "mx-2 mb-5 h-px flex-1 transition-colors duration-500",
                      i < currentPhase ? "bg-[#10b981] dark:bg-[#34d399]" : "bg-border",
                    )}
                  />
                )}
              </li>
            );
          })}
        </ol>

        {/* Animated progress: indeterminate while scanning, gradient otherwise */}
        {scanComplete ? (
          <Progress value={pct} className="progress-brand" />
        ) : (
          <div
            className="h-2 overflow-hidden rounded-full bg-muted"
            role="progressbar"
            aria-label="Scanning source drive"
            aria-valuemin={0}
            aria-valuemax={100}
          >
            <div className="progress-slide-bar h-full w-1/3 rounded-full" />
          </div>
        )}
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1 text-sm text-muted-foreground">
          <span>
            Files{" "}
            <span className="font-medium text-foreground tabular-nums">
              {progress?.verifiedFiles ?? migration.filesVerified}/
              {progress?.totalFiles ?? migration.filesTotal}
            </span>
          </span>
          <span>
            Folders{" "}
            <span className="font-medium text-foreground tabular-nums">
              {progress?.verifiedFolders ?? migration.foldersVerified}/
              {progress?.totalFolders ?? migration.foldersTotal}
            </span>
          </span>
          <span className="ml-auto flex items-center gap-3">
            <span className="hidden text-xs sm:inline">{scanComplete ? speedLabel : "Scanning…"}</span>
            <span className="font-mono text-sm font-medium whitespace-nowrap text-foreground tabular-nums">
              {scanComplete ? `${pct}%` : "—"}
            </span>
          </span>
        </div>

        <div className="flex flex-col gap-1">
          <span className="font-mono text-[10px] tracking-wide text-muted-foreground uppercase">
            Transfer velocity
          </span>
          <VelocitySparkline points={points} />
        </div>
      </CardContent>
    </Card>
  );
}
