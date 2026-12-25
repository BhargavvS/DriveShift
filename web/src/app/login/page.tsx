import Link from "next/link";
import { ArrowLeftRightIcon, CheckIcon, FolderSyncIcon, ShieldCheckIcon } from "lucide-react";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";

const POINTS = [
  { icon: FolderSyncIcon, text: "Server-side copies — close the tab, it keeps running" },
  { icon: ShieldCheckIcon, text: "Verified before you ever touch the source" },
  { icon: CheckIcon, text: "Resumes after crashes, no duplicate files" },
];

export default function LoginPage() {
  return (
    <div className="grid min-h-svh lg:grid-cols-2">
      <div className="relative hidden flex-col justify-between gap-10 overflow-hidden bg-foreground p-10 text-background lg:flex">
        <div className="pointer-events-none absolute -top-24 -left-24 size-72 rounded-full bg-background/10 blur-3xl" />
        <div className="pointer-events-none absolute -right-16 -bottom-16 size-80 rounded-full bg-background/10 blur-3xl" />
        <div className="relative flex items-center gap-2.5">
          <span className="flex size-8 items-center justify-center rounded-md bg-background text-foreground">
            <ArrowLeftRightIcon data-icon="inline-start" />
          </span>
          <span className="text-sm font-semibold tracking-tight">DriveShift</span>
        </div>
        <div className="relative flex max-w-md flex-col gap-8">
          <div className="flex flex-col gap-3">
            <p className="font-mono text-[11px] tracking-widest uppercase opacity-60">
              Drive → Drive
            </p>
            <h1 className="text-4xl leading-tight font-semibold tracking-tight">
              Move your Drive.
              <br />
              Between Drives.
            </h1>
            <p className="text-sm leading-relaxed opacity-70">
              When one account fills up, copy files and whole folders into
              another Google account — structure intact, verified, resumable.
            </p>
          </div>
          <ul className="flex flex-col gap-3">
            {POINTS.map((p) => (
              <li key={p.text} className="flex items-center gap-3 text-sm">
                <span className="flex size-8 items-center justify-center rounded-md border border-background/20">
                  <p.icon data-icon="inline-start" />
                </span>
                {p.text}
              </li>
            ))}
          </ul>
        </div>
        <p className="relative font-mono text-[11px] tracking-wide uppercase opacity-40">
          Black &amp; white. Nothing else.
        </p>
      </div>

      <div className="app-glass-bg relative flex items-center justify-center p-6 sm:p-10">
        <div className="absolute top-4 right-4">
          <ThemeToggle />
        </div>
        <Card className="glass w-full max-w-sm">
          <CardHeader className="items-center text-center">
            <span className="mb-2 flex size-11 items-center justify-center rounded-lg bg-foreground text-background lg:hidden">
              <ArrowLeftRightIcon data-icon="inline-start" />
            </span>
            <CardTitle className="text-xl">Welcome to DriveShift</CardTitle>
            <CardDescription>
              Sign in to connect your Google Drive accounts and start a migration.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <Button size="lg" className="w-full" render={<Link href="/dashboard" />}>
              <ArrowLeftRightIcon data-icon="inline-start" />
              Sign in with Google
            </Button>
            <Separator />
            <p className="text-center text-xs leading-relaxed text-muted-foreground">
              Signing in only identifies you. Connecting a Drive account is a
              separate step, and Google tokens never reach your browser.
            </p>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
