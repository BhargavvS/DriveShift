"use client";

import { useEffect, useRef, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeftIcon, ArrowLeftRightIcon, HistoryIcon } from "lucide-react";
import { FileIconTile } from "@/components/file-icon";
import { StatusBadge, VerifiedBadge } from "@/components/status-badge";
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
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { apiFetch, apiPost, ApiError } from "@/lib/api";
import {
  fmtDateTime,
  type ApiAudit,
  type ApiEnvelope,
  type ApiItem,
} from "@/lib/api-types";
import { loginUrl } from "@/lib/api";
import { useMigrationDetail } from "@/hooks/use-dashboard";
import type { MigrationStatus } from "@/lib/data";

function verificationPill(item: ApiItem) {
  if (item.verificationStatus === "VERIFIED") return <VerifiedBadge />;
  if (item.verificationStatus === "FAILED" || item.copyStatus === "FAILED_PERMANENT")
    return (
      <Badge
        variant="destructive"
        className="border-transparent bg-red-600! font-normal text-white hover:bg-red-600/90"
      >
        <span className="size-1.5 rounded-full bg-white" />
        Failed
      </Badge>
    );
  if (item.copyStatus === "SKIPPED")
    return <Badge variant="outline" className="font-normal">Skipped</Badge>;
  if (item.copyStatus === "BLOCKED")
    return <Badge variant="outline" className="font-normal">Blocked</Badge>;
  if (item.copyStatus === "IN_PROGRESS" || item.copyStatus === "COPIED")
    return <Badge variant="outline" className="font-normal">Copying</Badge>;
  return (
    <Badge
      variant="outline"
      className="border-transparent bg-yellow-400 font-normal text-black hover:bg-yellow-400/90"
    >
      <span className="size-1.5 rounded-full bg-white" />
      Pending
    </Badge>
  );
}

export default function MigrationDetailPage() {
  const router = useRouter();
  const { id } = useParams<{ id: string }>();

  const [loading, setLoading] = useState(true);
  const [unauth, setUnauth] = useState(false);
  const [notFound, setNotFound] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [items, setItems] = useState<ApiItem[]>([]);
  const [audit, setAudit] = useState<ApiAudit[]>([]);
  const [busy, setBusy] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [itemsRes, auditRes] = await Promise.all([
          apiFetch<ApiEnvelope<ApiItem>>(`/api/v1/migrations/${id}/items?pageSize=50`),
          apiFetch<ApiEnvelope<ApiAudit>>(`/api/v1/migrations/${id}/audit?pageSize=50`),
        ]);
        if (cancelled) return;
        setItems(itemsRes.items);
        setAudit(auditRes.items);
        setLoading(false);
      } catch (e) {
        if (cancelled) return;
        if (e instanceof ApiError && e.status === 401) setUnauth(true);
        else if (e instanceof ApiError && e.status === 404) setNotFound(true);
        else setLoadError(e instanceof Error ? e.message : "Could not load this migration.");
        setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [id, reloadKey]);

  const [statusOverride, setStatusOverride] = useState<MigrationStatus | null>(null);
  const { detail, refresh } = useMigrationDetail(id);
  // Polled detail is authoritative while loading/refreshing; the override only
  // bridges the brief gap right after a control POST, before the next poll.
  const status = (detail?.status ?? statusOverride ?? "QUEUED") as MigrationStatus;

  // Items/audit otherwise load once and freeze at their mount-time snapshot
  // (e.g. PENDING while the worker copies). Poll silently until terminal so
  // progress, verification pills, and audit events stay current.
  const statusRef = useRef(status);
  useEffect(() => {
    statusRef.current = status;
  }, [status]);
  useEffect(() => {
    const t = window.setInterval(async () => {
      if (["COMPLETED", "PARTIALLY_COMPLETED", "FAILED", "CANCELLED"].includes(statusRef.current)) {
        return;
      }
      try {
        const [itemsRes, auditRes] = await Promise.all([
          apiFetch<ApiEnvelope<ApiItem>>(`/api/v1/migrations/${id}/items?pageSize=50`),
          apiFetch<ApiEnvelope<ApiAudit>>(`/api/v1/migrations/${id}/audit?pageSize=50`),
        ]);
        setItems(itemsRes.items);
        setAudit(auditRes.items);
      } catch {
        // Keep last good data; next tick retries.
      }
    }, 4000);
    return () => window.clearInterval(t);
  }, [id]);

  async function control(path: string, payload?: unknown, label?: string) {
    setBusy(label ?? path);
    setActionError(null);
    try {
      await apiPost(path, payload ?? {});
      const d = await refresh();
      if (d?.status) setStatusOverride(d.status as MigrationStatus);
      setReloadKey((k) => k + 1);
    } catch (e) {
      setActionError(e instanceof Error ? e.message : "That action failed.");
    } finally {
      setBusy(null);
    }
  }

  if (loading) {
    return (
      <>
        <Skeleton className="h-8 w-40" />
        <Skeleton className="h-10 w-72" />
        <Skeleton className="h-44 rounded-xl" />
        <Skeleton className="h-64 rounded-xl" />
        <Skeleton className="h-48 rounded-xl" />
      </>
    );
  }

  if (unauth) {
    return (
      <Empty className="glass border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <HistoryIcon />
          </EmptyMedia>
          <EmptyTitle>Sign in to view this migration</EmptyTitle>
        </EmptyHeader>
        <EmptyContent>
          <Button render={<a href={loginUrl(`/history/${id}`)} />}>Sign in with Google</Button>
        </EmptyContent>
      </Empty>
    );
  }

  if (notFound) {
    return (
      <Empty className="glass border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <HistoryIcon />
          </EmptyMedia>
          <EmptyTitle>Migration not found</EmptyTitle>
          <EmptyDescription>This migration may have been removed, or the link is stale.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button onClick={() => router.push("/history")}>Back to History</Button>
        </EmptyContent>
      </Empty>
    );
  }

  if (loadError) {
    return (
      <Alert variant="destructive">
        <AlertTitle>Couldn’t load this migration</AlertTitle>
        <AlertDescription className="flex flex-col gap-3">
          <span>{loadError}</span>
          <span>
            <Button variant="outline" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
              Retry
            </Button>
          </span>
        </AlertDescription>
      </Alert>
    );
  }

  const p = detail?.progress;
  const total = p ? p.totalFiles + p.totalFolders : 0;
  const done = p ? p.verifiedFiles + p.verifiedFolders : 0;
  const pct = total > 0 ? Math.round((done / total) * 100) : status === "COMPLETED" ? 100 : 0;
  const canControl = !["COMPLETED", "PARTIALLY_COMPLETED", "FAILED", "CANCELLED"].includes(status);
  const cleanupAction = detail?.cleanup?.action ?? null;
  const cleanupIntent = detail?.cleanup?.intent ?? "KEEP_SOURCE";
  const warnings = detail?.warnings ?? [];

  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="outline" size="sm" onClick={() => router.back()}>
          <ArrowLeftIcon data-icon="inline-start" />
          Back to History
        </Button>
        <span className="font-mono text-xs text-muted-foreground">{id}</span>
      </div>

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <h1 className="flex items-center gap-2 text-2xl font-semibold tracking-[-0.02em]">
            <ArrowLeftRightIcon data-icon="inline-start" />
            {detail?.sourceEmail ?? "Source"} → {detail?.destinationEmail ?? "Destination"}
          </h1>
          <p className="font-mono text-xs break-all text-muted-foreground">
            {detail?.folderStructure ?? ""} · {detail?.currentPhase ?? ""}
            {detail?.createdAt ? ` · Created ${fmtDateTime(detail.createdAt)}` : ""}
          </p>
        </div>
        <StatusBadge status={status} />
      </div>

      {status === "ACTION_REQUIRED" && (
        <Alert>
          <AlertDescription>
            Action needed: reconnect the account from Accounts, then resume this
            migration.
          </AlertDescription>
        </Alert>
      )}
      {actionError && (
        <Alert variant="destructive">
          <AlertDescription>{actionError}</AlertDescription>
        </Alert>
      )}
      {warnings.length > 0 && (
        <Alert>
          <AlertTitle>Preflight warnings</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {warnings.map((w: { code: string; message: string }, i: number) => (
                <li key={i}>
                  <span className="font-mono text-xs">{w.code}</span> — {w.message}
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle>Progress</CardTitle>
          <CardDescription>
            {done} of {total} items verified
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <div className="flex items-center gap-3">
            {p?.scanComplete === false ? (
              <div className="h-2 flex-1 overflow-hidden rounded-full bg-muted" role="progressbar" aria-label="Scanning">
                <div className="progress-slide-bar h-full w-1/3 rounded-full" />
              </div>
            ) : (
              <Progress value={pct} className="progress-brand flex-1" />
            )}
            <span className="font-mono text-lg font-medium tabular-nums">
              {p?.scanComplete === false ? "—" : `${pct}%`}
            </span>
          </div>
          <div className="grid grid-cols-3 gap-3 text-center">
            {[
              { label: "Files verified", value: `${p?.verifiedFiles ?? 0}/${p?.totalFiles ?? 0}` },
              { label: "Folders verified", value: `${p?.verifiedFolders ?? 0}/${p?.totalFolders ?? 0}` },
              { label: "Failed", value: String(p?.failedItems ?? 0) },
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
          <CardDescription>First page of manifest items.</CardDescription>
        </CardHeader>
        <CardContent className="px-0">
          {items.length === 0 ? (
            <p className="px-6 py-8 text-center text-sm text-muted-foreground">
              No items recorded yet — the scan may still be running.
            </p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead className="hidden md:table-cell">Copy</TableHead>
                  <TableHead className="text-right">Verification</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((item) => (
                  <TableRow key={item.id}>
                    <TableCell className="max-w-0">
                      <div className="flex min-w-0 items-center gap-2.5">
                        <FileIconTile name={item.name} className="size-7" />
                        <span className="truncate">{item.name}</span>
                      </div>
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground md:table-cell">
                      {item.copyStatus ?? "—"}
                      {item.lastError?.message ? (
                        <span className="block text-xs text-destructive">{item.lastError.message}</span>
                      ) : null}
                    </TableCell>
                    <TableCell className="text-right">{verificationPill(item)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle>Audit log</CardTitle>
          <CardDescription>Every recorded event for this migration.</CardDescription>
        </CardHeader>
        <CardContent className="px-0">
          {audit.length === 0 ? (
            <p className="px-6 py-8 text-center text-sm text-muted-foreground">No audit events yet.</p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Event</TableHead>
                  <TableHead className="text-right">Date &amp; time</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {audit.map((a) => (
                  <TableRow key={String(a.id)}>
                    <TableCell>
                      {a.action}
                      {a.actor ? <span className="block text-xs text-muted-foreground">{a.actor}</span> : null}
                    </TableCell>
                    <TableCell className="text-right font-mono text-xs whitespace-nowrap text-muted-foreground">
                      {fmtDateTime(a.createdAt)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {(status === "COMPLETED" || status === "PARTIALLY_COMPLETED" || cleanupIntent === "TRASH_SOURCE") && (
        <Card className="glass lift-card">
          <CardHeader>
            <CardTitle>Source cleanup</CardTitle>
            <CardDescription>
              Copies are verified. Trash only touches verified source items.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            {cleanupAction ? (
              <p className="text-sm text-muted-foreground">
                Decision recorded:{" "}
                <span className="font-medium text-foreground">
                  {cleanupAction === "TRASH_SOURCE" ? "trash verified source items" : "keep source files"}
                </span>
                .
              </p>
            ) : (
              <div className="flex flex-wrap gap-2">
                <Button
                  variant="outline"
                  disabled={busy !== null}
                  onClick={() =>
                    void control(`/api/v1/migrations/${id}/approval`, { action: "KEEP_SOURCE", confirm: true }, "keep")
                  }
                >
                  Keep source
                </Button>
                <Button
                  disabled={busy !== null}
                  onClick={() =>
                    void control(
                      `/api/v1/migrations/${id}/approval`,
                      { action: "TRASH_SOURCE", scope: { verifiedOnly: true }, confirm: true },
                      "trash",
                    )
                  }
                >
                  Trash source
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      <Separator />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap gap-2">
          {status === "IN_PROGRESS" && (
            <Button variant="outline" disabled={busy !== null} onClick={() => void control(`/api/v1/migrations/${id}/pause`, {}, "pause")}>
              Pause
            </Button>
          )}
          {status === "PAUSED" && (
            <Button variant="outline" disabled={busy !== null} onClick={() => void control(`/api/v1/migrations/${id}/resume`, {}, "resume")}>
              Resume
            </Button>
          )}
          {status === "ACTION_REQUIRED" && (
            <Button variant="outline" disabled={busy !== null} onClick={() => void control(`/api/v1/migrations/${id}/resume`, {}, "resume")}>
              Resume
            </Button>
          )}
          {(status === "PARTIALLY_COMPLETED" || status === "FAILED") && (
            <Button
              variant="outline"
              disabled={busy !== null}
              onClick={() => void control(`/api/v1/migrations/${id}/retry`, { retryAllEligible: true, includeBlockedDependents: true }, "retry")}
            >
              Retry failed items
            </Button>
          )}
        </div>
        {canControl && (
          <Button
            className="border-transparent bg-red-600 text-white hover:bg-red-600/90"
            disabled={busy !== null}
            onClick={() => void control(`/api/v1/migrations/${id}/cancel`, {}, "cancel")}
          >
            Cancel migration
          </Button>
        )}
      </div>
    </>
  );
}
