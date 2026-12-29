"use client";

import Image from "next/image";
import Link from "next/link";
import { useEffect, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import {
  ArrowLeftRightIcon,
  HistoryIcon,
  LayoutGridIcon,
  LogOutIcon,
  PlusIcon,
  UsersRoundIcon,
} from "lucide-react";
import { AccountAvatar } from "@/components/account-avatar";
import { Button } from "@/components/ui/button";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import { Separator } from "@/components/ui/separator";
import { apiFetch } from "@/lib/api";
import { cn } from "@/lib/utils";

const NAV = [
  { title: "Dashboard", href: "/dashboard", icon: LayoutGridIcon },
  { title: "Migrate", href: "/migrate", icon: ArrowLeftRightIcon },
  { title: "Accounts", href: "/accounts", icon: UsersRoundIcon },
  { title: "History", href: "/history", icon: HistoryIcon },
];

export function AppSidebar() {
  const pathname = usePathname();
  const router = useRouter();
  const [me, setMe] = useState<{ email: string; displayName: string } | null>(null);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const res = await apiFetch<{ email: string; displayName?: string }>("/api/v1/me");
        if (!cancelled) setMe({ email: res.email, displayName: res.displayName || res.email.split("@")[0] });
      } catch {
        // unauthenticated: keep placeholder until sign-in completes
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [pathname]);

  return (
    <Sidebar variant="inset" collapsible="icon" className="backdrop-blur-xl">
      <SidebarHeader className="gap-3 px-3 pt-4 pb-2 group-data-[collapsible=icon]:items-center group-data-[collapsible=icon]:px-0">
        <Link
          href="/dashboard"
          className="flex items-center gap-2.5 px-1 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0"
        >
          <Image
            src="/logo-mark.png"
            alt="DriveShift"
            width={96}
            height={64}
            priority
            className="h-8 w-auto shrink-0 rounded-md bg-white object-contain"
          />
          <span className="flex flex-col gap-0.5 group-data-[collapsible=icon]:hidden">
            <span className="text-[15px] leading-none font-semibold tracking-[-0.02em]">
              DriveShift
            </span>
            <span className="font-mono text-[10px] tracking-wide text-muted-foreground uppercase">
              Drive → Drive
            </span>
          </span>
        </Link>
        <Button
          data-new-migration="true"
          className="w-full justify-start group-data-[collapsible=icon]:size-8 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:p-0 group-data-[collapsible=icon]:pr-0 group-data-[collapsible=icon]:pl-0"
          render={<Link href="/migrate" />}
        >
          <PlusIcon data-icon="inline-start" />
          <span className="group-data-[collapsible=icon]:hidden">New migration</span>
        </Button>
      </SidebarHeader>

      <SidebarContent className="px-2">
        <SidebarGroup>
          <SidebarGroupLabel className="font-mono text-[10px] tracking-wide uppercase">
            Workspace
          </SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {NAV.map((item) => {
                const active =
                  item.href === "/history"
                    ? pathname.startsWith("/history")
                    : pathname === item.href;
                return (
                  <SidebarMenuItem key={item.href}>
                    <SidebarMenuButton
                      render={<Link href={item.href} />}
                      isActive={active}
                      className={cn(
                        "text-[13.5px] font-medium tracking-[-0.005em]",
                        active &&
                          "bg-primary text-primary-foreground hover:bg-primary hover:text-primary-foreground",
                      )}
                    >
                      <item.icon data-icon="inline-start" />
                      <span>{item.title}</span>
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                );
              })}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>

      <SidebarFooter className="px-3 pb-4">
        <Separator className="mb-3" />
        <div className="flex items-center gap-2.5 px-1">
          <AccountAvatar
            email={me?.email ?? ""}
            displayName={me?.displayName ?? ""}
            className="size-8"
          />
          <span className="flex min-w-0 flex-1 flex-col group-data-[collapsible=icon]:hidden">
            <span className="truncate text-sm font-medium">
              {me?.displayName ?? "Signed out"}
            </span>
            <span className="truncate text-xs text-muted-foreground">
              {me?.email ?? "Sign in to continue"}
            </span>
          </span>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Sign out"
            className="group-data-[collapsible=icon]:hidden"
            onClick={async () => {
              try {
                await apiFetch("/api/v1/auth/logout", { method: "POST" });
              } catch {
                // API unreachable — still return to the login screen.
              }
              router.push("/login");
              router.refresh();
            }}
          >
            <LogOutIcon data-icon="inline-start" />
          </Button>
        </div>
      </SidebarFooter>
    </Sidebar>
  );
}
