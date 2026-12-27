import { Link2Icon, PlusIcon } from "lucide-react";
import { ConnectedAccounts } from "@/components/connected-accounts";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";
import { accounts, canReceiveMigrations } from "@/lib/data";

export default function AccountsPage() {
  const sourceReady = accounts.filter((a) => a.canSource).length;
  const destinationReady = accounts.filter((a) => canReceiveMigrations(a)).length;

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-2xl font-semibold tracking-[-0.02em]">Accounts</h1>
          <p className="text-sm text-muted-foreground">
            Connect Google accounts, check their storage, and manage who can
            send and receive migrations.
          </p>
        </div>
        <Button>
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
            {destinationReady} <span className="text-sm font-normal text-muted-foreground">with free space</span>
          </p>
        </div>
      </div>

      <Card className="glass lift-card">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Link2Icon data-icon="inline-start" />
            Connected Google accounts
          </CardTitle>
          <CardDescription>
            Click an account for full details. Accounts with free space can be
            a source or a destination; a full account stays source-only until
            space frees up.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <ConnectedAccounts />
        </CardContent>
      </Card>

      <Separator />

      <p className="max-w-2xl text-sm leading-relaxed text-muted-foreground">
        Google tokens are encrypted server-side and never reach your browser.
        Disconnecting an account revokes its stored credentials — history is
        kept, and you can reconnect it at any time. Clicking an account opens
        its full details card (scopes, storage, connection dates).
      </p>
    </>
  );
}
