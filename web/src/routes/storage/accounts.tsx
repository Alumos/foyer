import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { EllipsisIcon, HardDriveIcon, PlusIcon } from "lucide-react"

import { DriveLogin } from "@/components/drive-login"
import { ServiceDown } from "@/components/service-down"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyContent,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Progress } from "@/components/ui/progress"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { api } from "@/lib/api"
import { accountsQuery, appLabel, type DriveAccount } from "@/lib/drive"
import { formatBytes } from "@/lib/format"

export const Route = createFileRoute("/storage/accounts")({
  component: Accounts,
})

const grid = "grid gap-4 md:grid-cols-2 xl:grid-cols-3 3xl:grid-cols-4"

const statuses = {
  ok: { label: "正常", variant: "secondary" },
  login_required: { label: "需要登录", variant: "destructive" },
  blocked: { label: "风控暂停", variant: "destructive" },
} as const

function Accounts() {
  const queryClient = useQueryClient()
  const { data: accounts, isError } = useQuery(accountsQuery)
  // null 是添加新账号，undefined 是没有打开。
  const [scanning, setScanning] = useState<DriveAccount | null>()
  const [removing, setRemoving] = useState<DriveAccount>()

  const refresh = () => queryClient.invalidateQueries(accountsQuery)

  if (isError) return <ServiceDown />

  const add = (
    <Button className="max-xl:h-11" onClick={() => setScanning(null)}>
      <PlusIcon data-icon="inline-start" />
      添加账号
    </Button>
  )

  return (
    <>
      {!accounts ? (
        <div className={grid}>
          <Skeleton className="h-32 rounded-xl" />
        </div>
      ) : accounts.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <HardDriveIcon />
            </EmptyMedia>
            <EmptyTitle>还没有 115 账号</EmptyTitle>
          </EmptyHeader>
          <EmptyContent>{add}</EmptyContent>
        </Empty>
      ) : (
        <div className="flex flex-col gap-4">
          <div className="flex justify-end">{add}</div>
          <div className={grid}>
            {accounts.map((account) => (
              <AccountCard
                key={account.id}
                account={account}
                onScan={() => setScanning(account)}
                onRemove={() => setRemoving(account)}
                onChanged={refresh}
              />
            ))}
          </div>
        </div>
      )}
      {scanning !== undefined && (
        <DriveLogin
          title={scanning ? `重新登录 ${scanning.name}` : "添加 115 账号"}
          app={scanning?.app}
          onClose={() => setScanning(undefined)}
          onDone={() => {
            setScanning(undefined)
            void refresh()
          }}
        />
      )}
      {removing && (
        <RemoveAccount
          account={removing}
          onClose={() => setRemoving(undefined)}
          onDone={() => {
            setRemoving(undefined)
            void refresh()
          }}
        />
      )}
    </>
  )
}

function AccountCard({
  account,
  onScan,
  onRemove,
  onChanged,
}: {
  account: DriveAccount
  onScan: () => void
  onRemove: () => void
  onChanged: () => void
}) {
  const check = useMutation({
    mutationFn: () =>
      api<void>("POST", `/api/drive/accounts/${account.id}/check`),
    onSettled: onChanged,
  })
  const { label, variant } = statuses[account.status]
  const { spaceUsed, spaceTotal } = account

  return (
    <Card>
      <CardHeader>
        <CardTitle className="row-span-2 self-center truncate">
          {account.name}
        </CardTitle>
        <CardAction className="flex items-center gap-2">
          {check.isPending ? (
            <Spinner />
          ) : (
            <Badge variant={check.isError ? "destructive" : variant}>
              {check.isError ? "检查失败" : label}
            </Badge>
          )}
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`${account.name} 的操作`}
                  className="max-xl:-my-2 max-xl:size-11"
                />
              }
            >
              <EllipsisIcon />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuGroup className="*:max-xl:h-11">
                <DropdownMenuItem onClick={() => check.mutate()}>
                  检查状态
                </DropdownMenuItem>
                <DropdownMenuItem onClick={onScan}>重新扫码</DropdownMenuItem>
                <DropdownMenuItem variant="destructive" onClick={onRemove}>
                  移除
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <Progress
          aria-label="已用空间"
          value={spaceTotal > 0 ? (spaceUsed / spaceTotal) * 100 : 0}
        />
        <div className="flex min-h-7 items-center justify-between gap-2 text-muted-foreground">
          <span>
            {spaceTotal > 0 &&
              `${formatBytes(spaceUsed)} / ${formatBytes(spaceTotal)}`}
          </span>
          {account.status === "login_required" ? (
            <Button
              variant="outline"
              size="sm"
              className="text-foreground max-xl:h-11"
              onClick={onScan}
            >
              重新扫码
            </Button>
          ) : (
            <span>{appLabel(account.app)}</span>
          )}
        </div>
      </CardContent>
    </Card>
  )
}

function RemoveAccount({
  account,
  onClose,
  onDone,
}: {
  account: DriveAccount
  onClose: () => void
  onDone: () => void
}) {
  const remove = useMutation({
    mutationFn: () => api<void>("DELETE", `/api/drive/accounts/${account.id}`),
    onSuccess: onDone,
  })

  return (
    <AlertDialog open onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>移除 {account.name}？</AlertDialogTitle>
          <AlertDialogDescription>
            {remove.isError
              ? "移除失败，请重试"
              : "它的影片和观看记录会从 Foyer 删除，网盘里的文件不受影响。"}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel className="max-xl:h-11">取消</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            className="max-xl:h-11"
            disabled={remove.isPending}
            onClick={() => remove.mutate()}
          >
            {remove.isPending && <Spinner data-icon="inline-start" />}
            移除
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
