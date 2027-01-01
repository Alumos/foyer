import { useEffect, useEffectEvent, useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { RefreshCwIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { ApiError } from "@/lib/api"
import {
  cancelLogin,
  driveApps,
  loginStatus,
  startLogin,
  type LoginStatus,
} from "@/lib/drive"

const hints: Record<LoginStatus, string> = {
  waiting: "用 115 App 扫码",
  scanned: "请在手机上确认",
  done: "登录成功",
  expired: "二维码已过期",
  canceled: "已在手机上取消",
  failed: "登录失败",
}

// 每次打开都重新挂载，二维码不会沿用上一次的。
export function DriveLogin({
  title,
  app: initialApp,
  onClose,
  onDone,
}: {
  title: string
  app?: string
  onClose: () => void
  onDone: () => void
}) {
  const [app, setApp] = useState(initialApp ?? driveApps[0].value)
  const [attempt, setAttempt] = useState(0)

  const login = useQuery({
    queryKey: ["drive-login", app, attempt],
    queryFn: () => startLogin(app),
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const id = login.data?.id
  const poll = useQuery({
    queryKey: ["drive-login-status", id],
    queryFn: () => loginStatus(id!),
    enabled: id !== undefined,
    gcTime: 0,
    refetchInterval: ({ state }) =>
      !state.data || ["waiting", "scanned"].includes(state.data.status)
        ? 1500
        : false,
  })

  // 服务重启后这次扫码就不在了。
  const lost = poll.error instanceof ApiError && poll.error.status === 404
  const status = lost ? "expired" : (poll.data?.status ?? "waiting")
  const ended = ["expired", "canceled", "failed"].includes(status)

  const finish = useEffectEvent(onDone)
  useEffect(() => {
    if (status === "done") finish()
  }, [status])

  function close() {
    if (id && !ended) void cancelLogin(id).catch(() => {})
    onClose()
  }

  let hint = hints[status]
  if (login.isError) {
    const blocked =
      login.error instanceof ApiError && login.error.code === "drive_blocked"
    hint = blocked ? "115 暂时限制了请求，请稍后再试" : "取不到二维码"
  }

  return (
    <Dialog open onOpenChange={(open) => !open && close()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <Select
          items={driveApps}
          value={app}
          onValueChange={(value) => value && setApp(value)}
        >
          <SelectTrigger aria-label="登录为" className="w-full max-xl:h-11!">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {driveApps.map(({ value, label }) => (
                <SelectItem key={value} value={value} className="max-xl:h-11">
                  {label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        <div className="relative mx-auto size-52">
          {login.data ? (
            // 扫码需要白底，深色主题也一样。
            <img
              src={`data:image/png;base64,${login.data.image}`}
              alt="115 登录二维码"
              className="size-full rounded-lg bg-white p-3 [image-rendering:pixelated]"
            />
          ) : (
            !login.isError && <Skeleton className="size-full" />
          )}
          {(ended || login.isError) && (
            <div className="absolute inset-0 flex items-center justify-center rounded-lg bg-background/85">
              <Button
                variant="outline"
                className="max-xl:h-11"
                onClick={() => setAttempt(attempt + 1)}
              >
                <RefreshCwIcon data-icon="inline-start" />
                重新获取
              </Button>
            </div>
          )}
        </div>
        <div className="flex flex-col gap-1 text-center">
          <p role="status">{hint}</p>
          <DialogDescription>会退出该账号已登录的同类客户端</DialogDescription>
        </div>
      </DialogContent>
    </Dialog>
  )
}
