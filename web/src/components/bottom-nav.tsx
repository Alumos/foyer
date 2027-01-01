import { MenuIcon } from "lucide-react"

import { NavLink } from "@/components/nav-link"
import { Button } from "@/components/ui/button"
import { useSidebar } from "@/components/ui/sidebar"
import { tabs } from "@/lib/nav"

const tabClass =
  "h-12 flex-col gap-0.5 text-xs text-muted-foreground aria-[current=page]:text-foreground"

export function BottomNav() {
  const { toggleSidebar } = useSidebar()

  return (
    <nav
      aria-label="常用导航"
      className="sticky bottom-0 z-10 grid auto-cols-fr grid-flow-col border-t bg-sidebar px-1 pt-1 pb-2 md:hidden"
    >
      {tabs.map(({ to, label, icon: Icon }) => (
        <Button
          key={to}
          variant="ghost"
          className={tabClass}
          nativeButton={false}
          render={<NavLink to={to} />}
        >
          <Icon className="size-5" />
          {label}
        </Button>
      ))}
      <Button variant="ghost" className={tabClass} onClick={toggleSidebar}>
        <MenuIcon className="size-5" />
        菜单
      </Button>
    </nav>
  )
}
