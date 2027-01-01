import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { LogOutIcon, UserIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { api } from "@/lib/api"
import { sessionQuery } from "@/lib/session"

export function AccountRow() {
  const { isMobile, open } = useSidebar()
  const { data: session } = useQuery(sessionQuery)
  const queryClient = useQueryClient()
  const logout = useMutation({
    mutationFn: () => api<void>("DELETE", "/api/session"),
    onSuccess: () =>
      queryClient.setQueryData(sessionQuery.queryKey, { status: "login" }),
    // 会话可能已经失效，以服务端为准。
    onError: () =>
      queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey }),
  })

  const action = {
    "aria-label": "退出登录",
    disabled: logout.isPending,
    onClick: () => logout.mutate(),
  }

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        {isMobile || open ? (
          <div className="flex h-9 items-center gap-2 pl-2 text-sm max-xl:h-11">
            <UserIcon className="size-4 shrink-0" />
            <span className="min-w-0 flex-1 truncate">
              {session?.status === "in" && session.user.name}
            </span>
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    className="mr-1 text-muted-foreground max-xl:mr-0 max-xl:size-11"
                    {...action}
                  />
                }
              >
                <LogOutIcon />
              </TooltipTrigger>
              <TooltipContent>退出登录</TooltipContent>
            </Tooltip>
          </div>
        ) : (
          <SidebarMenuButton tooltip="退出登录" {...action}>
            <LogOutIcon />
          </SidebarMenuButton>
        )}
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
