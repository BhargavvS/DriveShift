import { Suspense } from "react";
import Image from "next/image";
import { ArrowLeftRightIcon, CheckIcon, FolderSyncIcon, ShieldCheckIcon } from "lucide-react";
import { AccountAvatar } from "@/components/account-avatar";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { loginUrl } from "@/lib/api";
import { ThemeToggle } from "@/components/theme-toggle";
import { Progress } from "@/components/ui/progress";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";

const POINTS = [
  { icon: FolderSyncIcon, text: "Server-side copies — close the tab, it keeps running" },
  { icon: ShieldCheckIcon, text: "Verified before you ever touch the source" },
  { icon: CheckIcon, text: "Resumes after crashes, no duplicate files" },
];

const ERROR_MESSAGES: Record<string, string> = {
  auth_failed: "Sign-in failed. Please try again.",
  auth_state_invalid: "That sign-in link was invalid or expired. Please try again.",
  account_disabled: "This account is disabled. Contact an administrator.",
  oauth_denied: "Google sign-in was declined.",
  oauth_state_invalid: "That connection link was invalid or expired. Please try again.",
  oauth_failed: "Connecting your account failed. Please try again.",
};

async function LoginErrorAlert({
  searchParams,
}: {
  searchParams: Promise<{ error?: string }>;
}) {
  const { error } = await searchParams;
  if (!error) return null;
  const errorMessage =
    ERROR_MESSAGES[error] ?? "Something went wrong signing in. Please try again.";
  return (
    <Alert variant="destructive">
      <AlertDescription>{errorMessage}</AlertDescription>
    </Alert>
  );
}

export default function LoginPage({
  searchParams,
}: {
  searchParams: Promise<{ error?: string }>;
}) {
  return (
    <div className="grid min-h-svh lg:grid-cols-2">
      <div className="relative hidden flex-col justify-between gap-10 overflow-hidden bg-foreground p-10 text-background lg:flex">
        <div className="pointer-events-none absolute -top-24 -left-24 size-72 rounded-full bg-background/10 blur-3xl" />
        <div className="pointer-events-none absolute -right-16 -bottom-16 size-80 rounded-full bg-background/10 blur-3xl" />
        <div className="relative flex items-center gap-2.5">
          <Image
            src="/logo-lockup.png"
            alt="DriveShift — Account-to-account file migration"
            width={340}
            height={260}
            priority
            className="h-20 w-auto rounded-lg bg-white p-1.5"
          />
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

          {/* Product visual: a migration, mid-flight */}
          <div className="relative flex flex-col gap-3 rounded-2xl border border-black/10 bg-black/5 p-4 backdrop-blur dark:border-white/15 dark:bg-white/5">
            <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <AccountAvatar email="source-account" displayName="College" />
                <div className="flex min-w-0 flex-col">
                  <span className="text-xs font-medium tracking-wide uppercase opacity-60">
                    Source
                  </span>
                  <span className="text-sm font-medium">Google Drive</span>
                </div>
              </div>
              <ArrowLeftRightIcon className="size-4 shrink-0 rotate-90 animate-pulse self-center sm:rotate-0" />
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <AccountAvatar email="destination-account" displayName="Personal" />
                <div className="flex min-w-0 flex-col">
                  <span className="text-xs font-medium tracking-wide uppercase opacity-60">
                    Destination
                  </span>
                  <span className="text-sm font-medium">Google Drive</span>
                </div>
              </div>
            </div>
            <Progress value={68} className="progress-brand" />
            <div className="flex items-center justify-between text-xs opacity-70">
              <span>Copying · 127 of 186 files</span>
              <span className="font-mono tabular-nums">68%</span>
            </div>
          </div>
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
            <Image
              src="/logo-mark.png"
              alt="DriveShift"
              width={96}
              height={64}
              priority
              className="mb-2 size-11 rounded-lg bg-white object-contain lg:hidden"
            />
            <CardTitle className="text-xl">Welcome to DriveShift</CardTitle>
            <CardDescription>
              Sign in to connect your Google Drive accounts and start a migration.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <Suspense fallback={null}>
              <LoginErrorAlert searchParams={searchParams} />
            </Suspense>
            <Button size="lg" className="w-full" render={<a href={loginUrl("/dashboard")} />}>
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
