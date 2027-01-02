import { useState } from "react"
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { createFileRoute, Link } from "@tanstack/react-router"
import { HardDriveIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { FolderBrowser } from "@/components/folder-browser"
import { ServiceDown } from "@/components/service-down"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Empty,
  EmptyContent,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { FieldError } from "@/components/ui/field"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { accountsQuery, type DriveAccount } from "@/lib/drive"
import { fileError, filesQuery, rootDir } from "@/lib/files"
import {
  enableAccount,
  folderLabels,
  foldersQuery,
  mediaError,
  setFolder,
  type MediaFolder,
} from "@/lib/media"

export const Route = createFileRoute("/storage/folders")({
  component: MediaFolders,
})

const grid = "grid gap-4 md:grid-cols-2 xl:grid-cols-3 3xl:grid-cols-4"

function MediaFolders() {
  const accounts = useQuery(accountsQuery)
  const folders = useQuery(foldersQuery)
  const [editing, setEditing] = useState<MediaFolder>()

  if (accounts.isError || folders.isError) return <ServiceDown />
  if (!accounts.data || !folders.data) {
    return (
      <div className={grid}>
        <Skeleton className="h-56 rounded-xl" />
      </div>
    )
  }
  if (accounts.data.length === 0) {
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

  return (
    <>
      <div className={`${grid} items-start`}>
        {accounts.data.map((account) => (
          <AccountFolders
            key={account.id}
            account={account}
            folders={folders.data.filter(
              ({ accountId }) => accountId === account.id
            )}
            onEdit={setEditing}
          />
        ))}
      </div>
      {editing && (
        <FolderDialog folder={editing} onClose={() => setEditing(undefined)} />
      )}
    </>
  )
}

function AccountFolders({
  account,
  folders,
  onEdit,
}: {
  account: DriveAccount
  folders: MediaFolder[]
  onEdit: (folder: MediaFolder) => void
}) {
  const queryClient = useQueryClient()
  const enable = useMutation({
    mutationFn: () => enableAccount(account.id),
    // 中途失败时，已经设好的也要显示出来。
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: foldersQuery.queryKey }),
        queryClient.invalidateQueries({
          queryKey: ["drive-files", account.id],
        }),
      ]),
  })
  // 三个目录都有才算启用。
  const ready = folders.length === Object.keys(folderLabels).length

  return (
    <Card>
      <CardHeader>
        <CardTitle className="row-span-2 self-center truncate">
          {account.name}
        </CardTitle>
        {!ready && (
          <CardAction>
            <Button
              variant="outline"
              className="max-xl:h-11"
              disabled={enable.isPending}
              onClick={() => enable.mutate()}
            >
              {enable.isPending && <Spinner data-icon="inline-start" />}
              启用
            </Button>
          </CardAction>
        )}
      </CardHeader>
      {(folders.length > 0 || enable.error) && (
        <CardContent className="flex flex-col divide-y">
          {folders.map((folder) => (
            <div
              key={folder.role}
              className="flex items-center gap-3 py-2 first:pt-0 last:pb-0"
            >
              <div className="min-w-0 flex-1">
                <div>{folderLabels[folder.role]}</div>
                <div
                  className="truncate text-muted-foreground"
                  title={folder.path}
                >
                  {folder.path}
                </div>
              </div>
              <Button
                variant="ghost"
                className="max-xl:h-11"
                aria-label={`更换${folderLabels[folder.role]}目录`}
                onClick={() => onEdit(folder)}
              >
                更换
              </Button>
            </div>
          ))}
          {enable.error && <FieldError>{mediaError(enable.error)}</FieldError>}
        </CardContent>
      )}
    </Card>
  )
}

function FolderDialog({
  folder,
  onClose,
}: {
  folder: MediaFolder
  onClose: () => void
}) {
  const { accountId, role } = folder
  const queryClient = useQueryClient()
  const [target, setTarget] = useState(rootDir)
  const list = useInfiniteQuery(filesQuery(accountId, target))
  const save = useMutation({
    mutationFn: (dir: string) => setFolder(accountId, role, dir),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: foldersQuery.queryKey })
      onClose()
    },
  })

  function open(dir: string) {
    save.reset()
    setTarget(dir)
  }

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>更换{folderLabels[role]}目录</DialogTitle>
        </DialogHeader>
        <FolderBrowser account={accountId} dir={target} onOpen={open} />
        {save.error ? (
          <FieldError>{mediaError(save.error)}</FieldError>
        ) : (
          list.error && <FieldError>{fileError(list.error)}</FieldError>
        )}
        <DialogFooter>
          {folder.custom && (
            <Button
              variant="outline"
              className="max-xl:h-11"
              disabled={save.isPending}
              onClick={() => save.mutate("")}
            >
              恢复默认位置
            </Button>
          )}
          <SubmitButton
            mutation={save}
            disabled={
              target === rootDir || target === folder.dirId || !list.data
            }
            onClick={() => save.mutate(target)}
          >
            用这个目录
          </SubmitButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
