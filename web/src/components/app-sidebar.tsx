import { useState } from "react"
import { ChevronRightIcon } from "lucide-react"

import { AccountRow } from "@/components/account-row"
import { FoyerMark } from "@/components/foyer-mark"
import { NavLink } from "@/components/nav-link"
import { ThemeMenu } from "@/components/theme-menu"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarRail,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar"
import { nav, type NavItem } from "@/lib/nav"

type NavState = {
  trail: NavItem[]
  openGroups: ReadonlySet<NavItem>
  setGroupOpen: (group: NavItem, open: boolean) => void
}

// 宽屏是完整侧栏，平板是图标栏，平板和手机展开时是抽屉。
export function AppSidebar({ trail }: { trail: NavItem[] }) {
  const { setOpenMobile } = useSidebar()
  const [openGroups, setOpenGroups] = useState<ReadonlySet<NavItem>>(new Set())

  // 换页后展开当前页所在的分组，用户手动展开的保持不变。
  const current = trail.at(-1)
  const [lastPage, setLastPage] = useState<NavItem>()
  if (current !== lastPage) {
    setLastPage(current)
    setOpenGroups(new Set([...openGroups, ...trail.slice(0, -1)]))
  }

  const state: NavState = {
    trail,
    openGroups,
    setGroupOpen(group, open) {
      const next = new Set(openGroups)
      if (open) next.add(group)
      else next.delete(group)
      setOpenGroups(next)
    },
  }

  return (
    <>
      <IconRail {...state} />
      <Sidebar collapsible="icon">
        <SidebarHeader>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton
                className="h-10 max-xl:h-11"
                render={<NavLink to="/" onClick={() => setOpenMobile(false)} />}
              >
                <FoyerMark />
                <span className="font-medium">Foyer</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarHeader>
        <SidebarContent>
          <SidebarGroup>
            <nav aria-label="主导航">
              <SidebarMenu className="gap-0.5">
                {nav.map((item) => (
                  <NavEntry key={item.label} item={item} {...state} />
                ))}
              </SidebarMenu>
            </nav>
          </SidebarGroup>
        </SidebarContent>
        <SidebarFooter>
          <ThemeMenu />
          <AccountRow />
        </SidebarFooter>
        <SidebarRail className="sm:hidden xl:flex" />
      </Sidebar>
    </>
  )
}

function NavEntry({
  item,
  nested = false,
  ...state
}: NavState & { item: NavItem; nested?: boolean }) {
  const { isMobile, open: expanded, setOpen, setOpenMobile } = useSidebar()
  const { trail, openGroups, setGroupOpen } = state

  const Item = nested ? SidebarMenuSubItem : SidebarMenuItem
  const Button = nested ? SidebarMenuSubButton : SidebarMenuButton
  const Icon = item.icon
  const className = "h-9 w-full max-xl:h-11"
  const tooltip = nested ? {} : { tooltip: item.label }

  if (!item.children) {
    return (
      <Item>
        <Button
          {...tooltip}
          className={className}
          isActive={trail.includes(item)}
          render={<NavLink to={item.to} onClick={() => setOpenMobile(false)} />}
        >
          {Icon && <Icon />}
          <span>{item.label}</span>
        </Button>
      </Item>
    )
  }

  // 收成图标时看不到下级，点分组先展开侧栏。
  const iconOnly = !isMobile && !expanded
  const open = !iconOnly && openGroups.has(item)

  return (
    <Collapsible
      open={open}
      onOpenChange={(next) => {
        setGroupOpen(item, next)
        if (iconOnly) setOpen(true)
      }}
      render={<Item />}
    >
      <CollapsibleTrigger
        render={
          <Button
            {...tooltip}
            className={className}
            isActive={!open && trail.includes(item)}
            render={<button type="button" />}
          />
        }
      >
        {Icon && <Icon />}
        <span className="flex-1 truncate text-left">{item.label}</span>
        <ChevronRightIcon
          className={
            open ? "rotate-90 transition-transform" : "transition-transform"
          }
        />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <SidebarMenuSub className="mr-0 pr-0">
          {item.children.map((child) => (
            <NavEntry key={child.label} item={child} nested {...state} />
          ))}
        </SidebarMenuSub>
      </CollapsibleContent>
    </Collapsible>
  )
}

function IconRail({ trail, setGroupOpen }: NavState) {
  const { setOpenMobile } = useSidebar()

  return (
    <Sidebar
      collapsible="none"
      className="sticky top-0 hidden h-svh w-15 shrink-0 border-r md:flex xl:hidden"
    >
      <SidebarHeader>
        <SidebarTrigger className="size-11" />
      </SidebarHeader>
      <SidebarContent>
        <nav aria-label="主导航" className="px-2">
          <SidebarMenu className="gap-1">
            {nav.map((item) => {
              const Icon = item.icon
              return (
                <SidebarMenuItem key={item.label}>
                  <SidebarMenuButton
                    aria-label={item.label}
                    tooltip={{ children: item.label, hidden: false }}
                    className="size-11 justify-center"
                    isActive={trail.includes(item)}
                    {...(item.children
                      ? {
                          onClick: () => {
                            setGroupOpen(item, true)
                            setOpenMobile(true)
                          },
                        }
                      : { render: <NavLink to={item.to} /> })}
                  >
                    {Icon && <Icon />}
                  </SidebarMenuButton>
                </SidebarMenuItem>
              )
            })}
          </SidebarMenu>
        </nav>
      </SidebarContent>
    </Sidebar>
  )
}
