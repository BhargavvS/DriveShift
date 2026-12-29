"use client";

import { usePathname } from "next/navigation";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { ThemeToggle } from "@/components/theme-toggle";

const TITLES: Record<string, string> = {
  "/dashboard": "Dashboard",
  "/migrate": "Migrate",
  "/accounts": "Accounts",
  "/history": "History",
};

export function AppHeader() {
  const pathname = usePathname();
  const title =
    pathname.startsWith("/history/") ? "History" : (TITLES[pathname] ?? "DriveShift");

  return (
    <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-3 border-b border-white/40 bg-background/70 px-4 backdrop-blur-md sm:px-6 dark:border-white/10">
      <SidebarTrigger />
      <Separator orientation="vertical" className="h-4" />
      <span className="text-sm font-medium">{title}</span>
      <div className="ml-auto flex items-center gap-2">
        <ThemeToggle />
      </div>
    </header>
  );
}
