import { createRootRoute, Outlet, useLocation } from "@tanstack/react-router"

import { AppSidebar } from "@/components/app-sidebar"
import { BottomNav } from "@/components/bottom-nav"
import { PageTrail } from "@/components/page-trail"
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar"
import { findTrail, nav } from "@/lib/nav"

export const Route = createRootRoute({ component: Root })

function Root() {
  const pathname = useLocation({ select: (location) => location.pathname })
  const trail = findTrail(nav, pathname)

  return (
    <SidebarProvider>
      <AppSidebar trail={trail} />
      <SidebarInset className="min-w-0">
        <header className="sticky top-0 z-10 flex h-14 shrink-0 items-center bg-background px-4 md:px-5 xl:px-6 3xl:px-8">
          <PageTrail trail={trail} />
        </header>
        <div className="flex flex-1 flex-col px-4 pt-1 pb-6 md:px-5 xl:px-6 3xl:px-8">
          <Outlet />
        </div>
        <BottomNav />
      </SidebarInset>
    </SidebarProvider>
  )
}
