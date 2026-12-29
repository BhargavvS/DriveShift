import { Suspense, type ReactNode } from "react";
import { AppHeader } from "@/components/app-header";
import { AppSidebar } from "@/components/app-sidebar";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";

export default function AppLayout({ children }: { children: ReactNode }) {
  return (
    <SidebarProvider>
      <Suspense fallback={null}>
        <AppSidebar />
      </Suspense>
      <SidebarInset className="app-glass-bg overflow-x-hidden">
        <Suspense fallback={null}>
          <AppHeader />
        </Suspense>
        <main className="flex flex-1 flex-col gap-6 p-4 sm:p-6 [&>*]:animate-[page-in_200ms_ease_both]">
          {/* Pages use client hooks (useParams/useRouter/usePathname) that
              bail out of static prerendering in Next 16. */}
          <Suspense fallback={null}>{children}</Suspense>
        </main>
      </SidebarInset>
    </SidebarProvider>
  );
}
