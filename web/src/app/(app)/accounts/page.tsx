"use client";

import { Link2Icon, PlusIcon } from "lucide-react";
import { ConnectedAccounts } from "@/components/connected-accounts";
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
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { loginUrl } from "@/lib/api";
import { startConnect } from "@/lib/connect";
import { useDashboardData } from "@/hooks/use-dashboard";
import { canReceiveMigrations } from "@/lib/data";

export default function AccountsPage() {
  const { state, accounts, error, retry } = useDashboardData();

  if (state === "loading") {
    return (
      <>
        <Skeleton className="h-9 w-40" />
        <div className="grid gap-2 sm:grid-cols-3">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-20 rounded-xl" />
          ))}
        </div>
        <Skeleton className="h-72 rounded-xl" />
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
          <EmptyTitle>Sign in to manage accounts</EmptyTitle>
          <EmptyDescription>
            Connect Google Drive accounts to use them as migration sources and
            destinations.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button render={<a href={loginUrl("/accounts")} />}>Sign in with Google</Button>
        </EmptyContent>
      </Empty>
    );
  }

  if (state === "error") {
    return (
      <Alert variant="destructive">
        <AlertTitle>Couldn’t load your accounts</AlertTitle>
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

  const sourceReady = accounts.filter((a) => a.canSource).length;
  const destinationReady = accounts.filter((a) => canReceiveMigrations(a)).length;

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-3xl font-semibold tracking-[-0.03em]">Accounts</h1>
          <p className="text-sm text-muted-foreground">
            Connect Google accounts, check their storage, and manage who can
            send and receive migrations.
          </p>
        </div>
        <Button onClick={() => void startConnect("destination")}>
          <PlusIcon data-icon="inline-start" />
          Connect account
        </Button>
      </div>

      <div className="grid gap-2 text-sm sm:grid-cols-3">
        <div className="glass rounded-lg px-4 py-3">
          <span className="font-mono text-[11px] tracking-wide text-muted-foreground uppercase">
            Connected
          </span>
          <p className="mt-1 text-lg font-semibold">{accounts.length} accounts</p>
        </div>
        <div className="glass rounded-lg px-4 py-3">
          <span className="font-mono text-[11px] tracking-wide text-muted-foreground uppercase">
            Can be source
          </span>
          <p className="mt-1 text-lg font-semibold">{sourceReady} accounts</p>
        </div>
        <div className="glass rounded-lg px-4 py-3">
          <span className="font-mono text-[11px] tracking-wide text-muted-foreground uppercase">
            Can be destination
          </span>
          <p className="mt-1 text-lg font-semibold">
            {destinationReady}{" "}
            <span className="text-sm font-normal text-muted-foreground">with free space</span>
          </p>
        </div>
      </div>

      <Card className="glass">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Link2Icon data-icon="inline-start" />
            Connected Google accounts
          </CardTitle>
          <CardDescription>
            Click an account for full details. Accounts with free space can be a
            source or a destination; a full account stays source-only until
            space frees up.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <ConnectedAccounts accounts={accounts} onChanged={retry} />
        </CardContent>
      </Card>

      <Separator />

      <p className="max-w-2xl text-sm leading-relaxed text-muted-foreground">
        Google tokens are encrypted server-side and never reach your browser.
        Disconnecting an account revokes its stored credentials — history is
        kept, and you can reconnect the account at any time. Clicking an account
        opens its full details card (scopes, storage, connection dates).
      </p>
    </>
  );
}
