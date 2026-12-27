import type { ReactNode } from "react";
import { AppHeader } from "@/components/app-header";
import { AppSidebar } from "@/components/app-sidebar";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";

export default function AppLayout({ children }: { children: ReactNode }) {
  return (
    <SidebarProvider>
      <AppSidebar />
      <SidebarInset className="app-glass-bg overflow-x-hidden">
        <AppHeader />
        <main className="flex flex-1 flex-col gap-6 p-4 sm:p-6 [&>*]:animate-[page-in_200ms_ease_both]">
          {children}
        </main>
      </SidebarInset>
    </SidebarProvider>
  );
}
