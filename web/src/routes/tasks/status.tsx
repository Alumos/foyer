import { useState } from "react"
import {
  keepPreviousData,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { createFileRoute, Link } from "@tanstack/react-router"
import { FolderIcon, ListChecksIcon } from "lucide-react"

import { ServiceDown } from "@/components/service-down"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Empty,
  EmptyContent,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { FieldError } from "@/components/ui/field"
import { Progress } from "@/components/ui/progress"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { accountsQuery, type DriveAccount } from "@/lib/drive"
import { formatBytes, formatDate, formatTime } from "@/lib/format"
import {
  changeScan,
  countTasks,
  foldersQuery,
  mediaError,
  resumeAccount,
  scanReason,
  scansQuery,
  startScan,
  steps,
  stoppedAccountsQuery,
  tasksQuery,
  taskText,
  type FileTask,
  type Scan,
  type TaskFilter,
} from "@/lib/media"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/tasks/status")({ component: Status })

function Status() {
  const accounts = useQuery(accountsQuery)
  const folders = useQuery(foldersQuery)
  const scans = useQuery(scansQuery)
  const stopped = useQuery(stoppedAccountsQuery)

  if (accounts.isError || folders.isError || scans.isError) {
    return <ServiceDown />
  }
  if (!accounts.data || !folders.data || !scans.data) {
    return <Skeleton className="h-64" />
  }

  const enabled = accounts.data.filter(({ id }) =>
    folders.data.some(
      ({ accountId, role }) => accountId === id && role === "pending"
    )
  )
  if (enabled.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <FolderIcon />
          </EmptyMedia>
          <EmptyTitle>还没有设置媒体目录</EmptyTitle>
        </EmptyHeader>
        <EmptyContent>
          <Button
            className="max-xl:h-11"
            nativeButton={false}
            render={<Link to="/storage/folders" />}
          >
            去设置
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="grid items-start gap-4 md:grid-cols-2 xl:grid-cols-3 3xl:grid-cols-4">
        {enabled.map((account) => (
          <ScanCard
            key={account.id}
            account={account}
            // 新的在前，第一个就是最近一次。
            scan={scans.data.find(({ accountId }) => accountId === account.id)}
            stopped={
              stopped.data?.find(({ accountId }) => accountId === account.id)
                ?.reason
            }
          />
        ))}
      </div>
      <FileTasks />
    </div>
  )
}

function scanText(scan?: Scan) {
  if (!scan) return "还没有扫描过"
  switch (scan.status) {
    case "queued":
      return "准备开始"
    case "running":
      return scan.left > 0
        ? `已看 ${scan.folders} 个目录，还有 ${scan.left} 个`
        : "正在核对目录"
    case "waiting":
      return scan.nextAt
        ? `等待传完，${formatTime(scan.nextAt)} 再看`
        : "等待传完"
    case "stopped":
      return scanReason(scan.reason)
    case "done":
      return `${scan.videos} 个视频，${scan.subtitles} 条字幕`
  }
}

function ScanCard({
  account,
  scan,
  stopped,
}: {
  account: DriveAccount
  scan?: Scan
  /** 账号停下的原因。 */
  stopped?: string
}) {
  const queryClient = useQueryClient()
  const act = useMutation({
    mutationFn: async (action: "start" | "stop" | "resume") => {
      if (action === "start") return startScan(account.id)
      if (action === "resume" && stopped) await resumeAccount(account.id)
      if (scan && (action === "stop" || scan.resumable)) {
        await changeScan(scan.id, action)
      }
    },
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: scansQuery.queryKey }),
        queryClient.invalidateQueries({
          queryKey: stoppedAccountsQuery.queryKey,
        }),
        queryClient.invalidateQueries({ queryKey: ["file-tasks"] }),
      ]),
  })

  const busy = scan?.status === "queued" || scan?.status === "running"
  // 扫描正在进行或自己停下时，先说扫描的情况。
  const accountStopped = !busy && scan?.status !== "stopped" && stopped
  const failed =
    accountStopped || (scan?.status === "stopped" && scan.reason !== "user")
  const button = (
    label: string,
    action: "start" | "stop" | "resume",
    variant: "default" | "outline" = "outline"
  ) => (
    <Button
      variant={variant}
      className="max-xl:h-11"
      disabled={act.isPending}
      onClick={() => act.mutate(action)}
    >
      {act.isPending && act.variables === action && (
        <Spinner data-icon="inline-start" />
      )}
      {label}
    </Button>
  )

  return (
    <Card>
      <CardHeader>
        <CardTitle className="truncate">{account.name}</CardTitle>
        <CardDescription
          className={cn("tabular-nums", failed && "text-destructive")}
        >
          {accountStopped ? scanReason(accountStopped) : scanText(scan)}
        </CardDescription>
        <CardAction className="flex gap-2">
          {(busy || scan?.status === "waiting") && button("停止", "stop")}
          {(scan?.resumable || accountStopped) &&
            button("继续", "resume", "default")}
          {!busy && button("扫描", "start")}
        </CardAction>
      </CardHeader>
      {(busy || act.error) && (
        <CardContent className="flex flex-col gap-2">
          {busy && (
            <Progress
              aria-label="扫描进度"
              value={
                scan.left > 0
                  ? (scan.folders / (scan.folders + scan.left)) * 100
                  : null
              }
            />
          )}
          {act.error && <FieldError>{mediaError(act.error)}</FieldError>}
        </CardContent>
      )}
    </Card>
  )
}

const filters: { value: TaskFilter; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "open", label: "进行中" },
  { value: "failed", label: "失败" },
  { value: "done", label: "完成" },
]

function FileTasks() {
  const [filter, setFilter] = useState<TaskFilter>("all")
  const list = useInfiniteQuery({
    ...tasksQuery(filter),
    placeholderData: keepPreviousData,
  })
  const files = list.data?.pages.flatMap((page) => page.files)
  const counts = list.data && countTasks(list.data.pages[0].counts)

  return (
    <Tabs
      value={filter}
      onValueChange={(value: TaskFilter) => setFilter(value)}
    >
      <TabsList className="max-xl:h-11! max-md:w-full">
        {filters.map(({ value, label }) => (
          <TabsTrigger key={value} value={value}>
            {label}
            <span className="text-muted-foreground tabular-nums">
              {counts?.[value]}
            </span>
          </TabsTrigger>
        ))}
      </TabsList>
      <TabsContent value={filter} className="flex flex-col gap-4">
        {!files ? (
          list.isError ? (
            <ServiceDown />
          ) : (
            <Skeleton className="h-64" />
          )
        ) : files.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ListChecksIcon />
              </EmptyMedia>
              <EmptyTitle>没有文件</EmptyTitle>
            </EmptyHeader>
          </Empty>
        ) : (
          <Table className="table-fixed">
            <TableHeader className="max-md:sr-only">
              <TableRow>
                <TableHead>名称</TableHead>
                <TableHead className="w-60 max-md:hidden">进度</TableHead>
                <TableHead className="w-28 text-right max-md:hidden">
                  大小
                </TableHead>
                <TableHead className="w-44 text-right max-xl:hidden">
                  更新时间
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {files.map((file) => (
                <TaskRow key={file.id} file={file} />
              ))}
            </TableBody>
          </Table>
        )}
        {list.hasNextPage && (
          <Button
            variant="outline"
            className="self-center max-xl:h-11"
            disabled={list.isFetchingNextPage}
            onClick={() => void list.fetchNextPage()}
          >
            {list.isFetchingNextPage && <Spinner data-icon="inline-start" />}
            加载更多
          </Button>
        )}
      </TabsContent>
    </Tabs>
  )
}

function TaskRow({ file }: { file: FileTask }) {
  return (
    <TableRow>
      <TableCell className="py-2.5">
        <div className="truncate" title={file.name}>
          {file.name}
        </div>
        {file.group && (
          <div
            className="truncate text-muted-foreground max-md:hidden"
            title={file.group}
          >
            {file.group}
          </div>
        )}
        {/* 手机上进度放在名称下面。 */}
        <div className="mt-2 md:hidden">
          <TaskProgress file={file} />
        </div>
      </TableCell>
      <TableCell className="max-md:hidden">
        <TaskProgress file={file} />
      </TableCell>
      <TableCell className="text-right text-muted-foreground tabular-nums max-md:hidden">
        {formatBytes(file.size)}
      </TableCell>
      <TableCell className="text-right text-muted-foreground tabular-nums max-xl:hidden">
        {formatDate(file.updatedAt)}
      </TableCell>
    </TableRow>
  )
}

/** 七步各一格：走完的实心，当前的半深，失败的用警示色。 */
function TaskProgress({ file }: { file: FileTask }) {
  const current = steps.indexOf(file.step)
  const failed = file.status === "failed"

  return (
    <div className="flex items-center gap-3">
      <div aria-hidden className="flex w-28 shrink-0 gap-0.5 max-md:flex-1">
        {steps.map((step, index) => (
          <span
            key={step}
            className={cn(
              "h-1 flex-1 rounded-full bg-muted",
              index === current &&
                (failed ? "bg-destructive" : "bg-muted-foreground"),
              (index < current || file.status === "done") && "bg-primary"
            )}
          />
        ))}
      </div>
      <span className={failed ? "text-destructive" : "text-muted-foreground"}>
        {taskText(file)}
      </span>
    </div>
  )
}
