import { useState } from "react"
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { createFileRoute, Link } from "@tanstack/react-router"
import {
  EllipsisIcon,
  FileIcon,
  FilmIcon,
  FolderIcon,
  FolderOpenIcon,
  FolderPlusIcon,
  HardDriveIcon,
  RefreshCwIcon,
} from "lucide-react"

import { DeleteDialog, MoveDialog, NameDialog } from "@/components/file-dialogs"
import { FolderPath } from "@/components/folder-path"
import { ServiceDown } from "@/components/service-down"
import { Alert, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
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
import { accountsQuery } from "@/lib/drive"
import { fileError, filesQuery, rootDir, type DriveFile } from "@/lib/files"
import { formatBytes, formatDate } from "@/lib/format"

export const Route = createFileRoute("/storage/files")({
  component: Files,
  validateSearch: (search): { account?: number; dir?: string } => ({
    account: Number(search.account) || undefined,
    dir: /^\d+$/.test(String(search.dir)) ? String(search.dir) : undefined,
  }),
})

function Files() {
  const { account: wanted, dir = rootDir } = Route.useSearch()
  const navigate = Route.useNavigate()
  const { data: accounts, isError } = useQuery(accountsQuery)

  if (isError) return <ServiceDown />
  if (!accounts) return <Skeleton className="h-64" />

  const account = accounts.find(({ id }) => id === wanted) ?? accounts[0]
  if (!account) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <HardDriveIcon />
          </EmptyMedia>
          <EmptyTitle>还没有 115 账号</EmptyTitle>
        </EmptyHeader>
        <EmptyContent>
          <Button
            className="max-xl:h-11"
            nativeButton={false}
            render={<Link to="/storage/accounts" />}
          >
            去添加
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  const items = accounts.map(({ id, name }) => ({ value: id, label: name }))

  return (
    <div className="flex flex-col gap-4">
      {accounts.length > 1 && (
        <Select
          items={items}
          value={account.id}
          onValueChange={(id) =>
            id && void navigate({ search: { account: id } })
          }
        >
          <SelectTrigger aria-label="115 账号" className="max-xl:h-11!">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {items.map(({ value, label }) => (
                <SelectItem key={value} value={value} className="max-xl:h-11">
                  {label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      )}
      {/* 换目录时重新挂载，勾选随之清空。 */}
      <FileList
        key={`${account.id}:${dir}`}
        account={account.id}
        dir={dir}
        onOpen={(id) =>
          void navigate({
            search: {
              account: account.id,
              dir: id === rootDir ? undefined : id,
            },
          })
        }
      />
    </div>
  )
}

type Action =
  | { kind: "folder" }
  | { kind: "rename"; file: DriveFile }
  | { kind: "move" | "delete"; files: DriveFile[] }

function FileList({
  account,
  dir,
  onOpen,
}: {
  account: number
  dir: string
  onOpen: (dir: string) => void
}) {
  const queryClient = useQueryClient()
  const list = useInfiniteQuery(filesQuery(account, dir))
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const [action, setAction] = useState<Action>()

  const files = list.data?.pages.flatMap((page) => page.files)
  const chosen = files?.filter(({ id }) => selected.has(id)) ?? []

  function toggle(id: string, on: boolean) {
    const next = new Set(selected)
    if (on) next.add(id)
    else next.delete(id)
    setSelected(next)
  }

  function done() {
    setAction(undefined)
    setSelected(new Set())
    // 移动会影响别的目录，整个账号都重新读。
    void queryClient.invalidateQueries({ queryKey: ["drive-files", account] })
  }

  const dialog = { account, onClose: () => setAction(undefined), onDone: done }

  return (
    <>
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-2">
        {chosen.length > 0 ? (
          <span>已选 {chosen.length} 项</span>
        ) : (
          <FolderPath path={list.data?.pages[0].path ?? []} onOpen={onOpen} />
        )}
        <div className="ml-auto flex gap-2">
          {chosen.length > 0 ? (
            <>
              <Button
                variant="outline"
                className="max-xl:h-11"
                onClick={() => setAction({ kind: "move", files: chosen })}
              >
                移动
              </Button>
              <Button
                variant="destructive"
                className="max-xl:h-11"
                onClick={() => setAction({ kind: "delete", files: chosen })}
              >
                删除
              </Button>
            </>
          ) : (
            <>
              <Button
                variant="ghost"
                size="icon"
                aria-label="刷新"
                className="max-xl:size-11"
                disabled={list.isFetching}
                onClick={() => void list.refetch()}
              >
                {list.isRefetching ? <Spinner /> : <RefreshCwIcon />}
              </Button>
              <Button
                variant="outline"
                className="max-xl:h-11"
                disabled={!list.data}
                onClick={() => setAction({ kind: "folder" })}
              >
                <FolderPlusIcon data-icon="inline-start" />
                新建文件夹
              </Button>
            </>
          )}
        </div>
      </div>

      {list.isError && (
        <Alert variant="destructive">
          <AlertTitle>{fileError(list.error)}</AlertTitle>
        </Alert>
      )}
      {!files ? (
        list.isPending && <Skeleton className="h-64" />
      ) : files.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <FolderOpenIcon />
            </EmptyMedia>
            <EmptyTitle>空文件夹</EmptyTitle>
          </EmptyHeader>
        </Empty>
      ) : (
        <Table className="table-fixed">
          <TableHeader>
            <TableRow>
              <TableHead className="w-10">
                <Checkbox
                  aria-label="全选"
                  checked={chosen.length === files.length}
                  indeterminate={
                    chosen.length > 0 && chosen.length < files.length
                  }
                  onCheckedChange={(on) =>
                    setSelected(new Set(on ? files.map(({ id }) => id) : []))
                  }
                />
              </TableHead>
              <TableHead>名称</TableHead>
              <TableHead className="hidden w-28 text-right md:table-cell">
                大小
              </TableHead>
              <TableHead className="hidden w-44 text-right xl:table-cell">
                修改时间
              </TableHead>
              <TableHead className="w-12" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {files.map((file) => (
              <FileRow
                key={file.id}
                file={file}
                selected={selected.has(file.id)}
                onSelect={(on) => toggle(file.id, on)}
                onOpen={() => onOpen(file.id)}
                onAction={setAction}
              />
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

      {action?.kind === "folder" && <NameDialog {...dialog} dir={dir} />}
      {action?.kind === "rename" && (
        <NameDialog {...dialog} dir={dir} file={action.file} />
      )}
      {action?.kind === "move" && (
        <MoveDialog {...dialog} dir={dir} files={action.files} />
      )}
      {action?.kind === "delete" && (
        <DeleteDialog {...dialog} files={action.files} />
      )}
    </>
  )
}

const videoName =
  /\.(mkv|mp4|m4v|ts|m2ts|mov|avi|wmv|flv|webm|mpe?g|rmvb|iso)$/i

function FileRow({
  file,
  selected,
  onSelect,
  onOpen,
  onAction,
}: {
  file: DriveFile
  selected: boolean
  onSelect: (on: boolean) => void
  onOpen: () => void
  onAction: (action: Action) => void
}) {
  const Icon = file.dir
    ? FolderIcon
    : videoName.test(file.name)
      ? FilmIcon
      : FileIcon
  const label = (
    <>
      <Icon className="size-4 shrink-0 text-muted-foreground" />
      <span className="truncate" title={file.name}>
        {file.name}
      </span>
    </>
  )
  const nameClass =
    "flex w-full min-w-0 items-center gap-2 py-1 max-xl:min-h-11"

  return (
    <TableRow data-state={selected ? "selected" : undefined}>
      <TableCell>
        <Checkbox
          aria-label={`选择 ${file.name}`}
          checked={selected}
          onCheckedChange={onSelect}
        />
      </TableCell>
      <TableCell>
        {file.dir ? (
          <button
            type="button"
            className={`${nameClass} cursor-pointer rounded-sm text-left outline-none focus-visible:ring-3 focus-visible:ring-ring/50`}
            onClick={onOpen}
          >
            {label}
          </button>
        ) : (
          <span className={nameClass}>{label}</span>
        )}
      </TableCell>
      <TableCell className="hidden text-right text-muted-foreground tabular-nums md:table-cell">
        {!file.dir && formatBytes(file.size)}
      </TableCell>
      <TableCell className="hidden text-right text-muted-foreground tabular-nums xl:table-cell">
        {file.modified && formatDate(file.modified)}
      </TableCell>
      <TableCell className="text-right">
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={`${file.name} 的操作`}
                className="max-xl:size-11"
              />
            }
          >
            <EllipsisIcon />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuGroup className="*:max-xl:h-11">
              <DropdownMenuItem
                onClick={() => onAction({ kind: "rename", file })}
              >
                重命名
              </DropdownMenuItem>
              <DropdownMenuItem
                onClick={() => onAction({ kind: "move", files: [file] })}
              >
                移动
              </DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                onClick={() => onAction({ kind: "delete", files: [file] })}
              >
                删除
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </TableCell>
    </TableRow>
  )
}
