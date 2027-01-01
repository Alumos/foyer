import { useQuery } from "@tanstack/react-query"
import { createRootRoute, Outlet, useLocation } from "@tanstack/react-router"

import { AppSidebar } from "@/components/app-sidebar"
import { BottomNav } from "@/components/bottom-nav"
import { PageTrail } from "@/components/page-trail"
import { ServiceDown } from "@/components/service-down"
import { SignIn } from "@/components/sign-in"
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar"
import { findTrail, nav } from "@/lib/nav"
import { sessionQuery } from "@/lib/session"

export const Route = createRootRoute({ component: Root })

// 登录页不占单独的地址，登录后仍停在原来要看的页面。
function Root() {
  const { data: session, isError } = useQuery(sessionQuery)

  if (session?.status === "in") return <Shell />
  if (session) return <SignIn key={session.status} mode={session.status} />
  if (!isError) return null
  return (
    <main className="flex min-h-svh items-center justify-center p-6">
      <ServiceDown />
    </main>
  )
}

function Shell() {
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
