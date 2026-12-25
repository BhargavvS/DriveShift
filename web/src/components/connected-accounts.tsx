"use client";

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
import { Progress } from "@/components/ui/progress";
import { useDisconnectedAccountIds } from "@/hooks/use-disconnected-accounts";
import {
  accounts,
  disconnectAccountId,
  formatBytes,
  isStorageFull,
  reconnectAccountId,
  storagePercent,
} from "@/lib/data";
import { Link2Icon, UnplugIcon } from "lucide-react";

export function ConnectedAccounts() {
  const disconnectedIds = useDisconnectedAccountIds();

  return (
    <div className="flex flex-col divide-y">
      {accounts.map((a) => {
        const disconnected = disconnectedIds.includes(a.id);
        const full = isStorageFull(a);
        return (
          <div
            key={a.id}
            className="flex flex-col gap-3 rounded-lg px-2 py-4 transition-colors first:pt-2 hover:bg-muted/50"
          >
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
              <div className="flex min-w-0 items-center gap-3 sm:flex-1">
                <Avatar className="size-9 shrink-0">
                  <AvatarFallback className="bg-foreground text-xs text-background">
                    {a.displayName.slice(0, 2).toUpperCase()}
                  </AvatarFallback>
                </Avatar>
                <span className="min-w-0 text-sm font-medium break-all">{a.email}</span>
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
              <Progress value={storagePercent(a)} />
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
    </div>
  );
}
