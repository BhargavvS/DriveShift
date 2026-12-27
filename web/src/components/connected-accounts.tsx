"use client";

import { useState } from "react";
import { Link2Icon, UnplugIcon } from "lucide-react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Progress } from "@/components/ui/progress";
import { Separator } from "@/components/ui/separator";
import { useDisconnectedAccountIds } from "@/hooks/use-disconnected-accounts";
import {
  accounts,
  disconnectAccountId,
  formatBytes,
  isStorageFull,
  reconnectAccountId,
  storageBarClass,
  storagePercent,
  type Account,
} from "@/lib/data";

function AccountDetailDialog({
  account,
  disconnected,
  onClose,
}: {
  account: Account | null;
  disconnected: boolean;
  onClose: () => void;
}) {
  if (!account) return null;
  const full = isStorageFull(account);
  const pct = storagePercent(account);
  const free =
    account.quotaTotalBytes !== null
      ? Math.max(0, account.quotaTotalBytes - account.quotaUsedBytes)
      : null;

  const rows: [string, string][] = [
    ["Email", account.email],
    ["Display name", account.displayName],
    ["Status", disconnected ? "Disconnected" : account.status],
    ["Provider subject", account.subject],
    ["Account ID", account.id],
    ["Connected since", account.connectedSince],
    ["Last validated", account.lastValidatedAt],
    [
      "Can be source",
      account.canSource ? "Yes" : "No — read-only connection",
    ],
    [
      "Can be destination",
      disconnected
        ? "No — disconnected"
        : full
          ? "No — storage full until space frees up"
          : account.canDestination
            ? "Yes"
            : "No — lacks destination scope",
    ],
  ];

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2.5">
            <Avatar className="size-8">
              <AvatarFallback className="bg-foreground text-xs text-background">
                {account.displayName.slice(0, 2).toUpperCase()}
              </AvatarFallback>
            </Avatar>
            <span className="min-w-0 truncate">{account.email}</span>
          </DialogTitle>
          <DialogDescription>Connected account details</DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-1.5">
            {disconnected ? (
              <Badge variant="outline">Disconnected</Badge>
            ) : (
              <>
                {account.canSource && <Badge variant="secondary">Source</Badge>}
                {account.canDestination &&
                  (full ? (
                    <Badge variant="outline">Destination blocked · Full</Badge>
                  ) : (
                    <Badge variant="outline">Destination</Badge>
                  ))}
              </>
            )}
          </div>

          <div className="flex flex-col gap-2.5">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>Storage</span>
              <span className="font-mono tabular-nums">{pct}% used</span>
            </div>
            <Progress value={pct} className={storageBarClass(pct)} />
            <div className="flex justify-between text-xs text-muted-foreground">
              <span>{formatBytes(account.quotaUsedBytes)} used</span>
              <span>{free !== null ? `${formatBytes(free)} free` : "—"}</span>
              <span>
                {account.quotaTotalBytes !== null
                  ? `${formatBytes(account.quotaTotalBytes)} total`
                  : "Google One / unlimited"}
              </span>
            </div>
          </div>

          <Separator />

          <dl className="flex flex-col divide-y text-sm">
            {rows.map(([k, v]) => (
              <div key={k} className="flex items-center justify-between gap-4 py-2">
                <dt className="shrink-0 text-muted-foreground">{k}</dt>
                <dd className="min-w-0 text-right font-medium break-all">{v}</dd>
              </div>
            ))}
          </dl>

          <Separator />

          <div className="flex flex-col gap-1.5">
            <span className="text-xs text-muted-foreground">Granted scopes</span>
            <div className="flex flex-wrap gap-1.5">
              {account.grantedScopes.map((s) => (
                <Badge key={s} variant="outline" className="font-mono text-[10px] font-normal">
                  {s}
                </Badge>
              ))}
            </div>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function ConnectedAccounts() {
  const disconnectedIds = useDisconnectedAccountIds();
  const [selected, setSelected] = useState<Account | null>(null);

  return (
    <div className="flex flex-col divide-y">
      {accounts.map((a) => {
        const disconnected = disconnectedIds.includes(a.id);
        const full = isStorageFull(a);
        return (
          <div
            key={a.id}
            className="lift-row flex flex-col gap-3 rounded-lg px-2 py-4 first:pt-2 hover:bg-muted/50"
          >
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
              <div className="flex min-w-0 items-center gap-3 sm:flex-1">
                <Avatar className="size-9 shrink-0">
                  <AvatarFallback className="bg-foreground text-xs text-background">
                    {a.displayName.slice(0, 2).toUpperCase()}
                  </AvatarFallback>
                </Avatar>
                <button
                  type="button"
                  onClick={() => setSelected(a)}
                  className="min-w-0 flex-1 text-left"
                  aria-label={`View details for ${a.email}`}
                >
                  <span className="block text-sm font-medium break-all hover:underline">
                    {a.email}
                  </span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-2 pl-12 sm:pl-0">
                {disconnected ? (
                  <Badge variant="outline">Disconnected</Badge>
                ) : (
                  <div className="flex gap-1.5">
                    {a.canSource && <Badge variant="secondary">Source</Badge>}
                    {a.canDestination &&
                      (full ? (
                        <Badge variant="outline">Destination blocked · Full</Badge>
                      ) : (
                        <Badge variant="outline">Destination</Badge>
                      ))}
                  </div>
                )}
                {disconnected ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => reconnectAccountId(a.id)}
                  >
                    <Link2Icon data-icon="inline-start" />
                    Reconnect
                  </Button>
                ) : (
                  <AlertDialog>
                    <AlertDialogTrigger
                      render={
                        <Button variant="ghost" size="sm" aria-label={`Disconnect ${a.email}`}>
                          <UnplugIcon data-icon="inline-start" />
                          <span className="hidden sm:inline">Disconnect</span>
                        </Button>
                      }
                    />
                    <AlertDialogContent>
                      <AlertDialogHeader>
                        <AlertDialogTitle>Disconnect {a.email}?</AlertDialogTitle>
                        <AlertDialogDescription>
                          DriveShift will revoke access and remove the stored
                          credentials for this account. It can no longer be used
                          for new migrations. Your migration history is kept, and
                          you can reconnect the account at any time.
                        </AlertDialogDescription>
                      </AlertDialogHeader>
                      <AlertDialogFooter>
                        <AlertDialogCancel>Cancel</AlertDialogCancel>
                        <AlertDialogAction onClick={() => disconnectAccountId(a.id)}>
                          Disconnect
                        </AlertDialogAction>
                      </AlertDialogFooter>
                    </AlertDialogContent>
                  </AlertDialog>
                )}
              </div>
            </div>
            <div className={`flex flex-col gap-1.5 pl-12 ${disconnected ? "opacity-40" : ""}`}>
              <Progress value={storagePercent(a)} className={storageBarClass(storagePercent(a))} />
              <div className="flex justify-between text-xs text-muted-foreground">
                <span>
                  {formatBytes(a.quotaUsedBytes)} used
                  {a.quotaTotalBytes ? ` of ${formatBytes(a.quotaTotalBytes)}` : ""}
                </span>
                <span className="font-mono">{storagePercent(a)}%</span>
              </div>
            </div>
          </div>
        );
      })}

      <AccountDetailDialog
        account={selected}
        disconnected={selected ? disconnectedIds.includes(selected.id) : false}
        onClose={() => setSelected(null)}
      />
    </div>
  );
}
