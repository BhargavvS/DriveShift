"use client";

import { usePathname } from "next/navigation";
import { CloudUploadIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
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
        <Badge variant="outline" className="hidden bg-card/60 font-mono text-[10px] uppercase backdrop-blur sm:inline-flex">
          <CloudUploadIcon data-icon="inline-start" />
          Demo data
        </Badge>
      </div>
    </header>
  );
}
