import { useInfiniteQuery } from "@tanstack/react-query"
import { FolderIcon } from "lucide-react"

import { FolderPath } from "@/components/folder-path"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { filesQuery } from "@/lib/files"

/** 在对话框里逐层选网盘目录。读取失败由使用它的对话框显示。 */
export function FolderBrowser({
  account,
  dir,
  hidden,
  onOpen,
}: {
  account: number
  dir: string
  hidden?: ReadonlySet<string>
  onOpen: (dir: string) => void
}) {
  const list = useInfiniteQuery(filesQuery(account, dir))
  const folders = list.data?.pages
    .flatMap((page) => page.files)
    .filter((file) => file.dir && !hidden?.has(file.id))

  return (
    <>
      <FolderPath path={list.data?.pages[0].path ?? []} onOpen={onOpen} />
      <div className="flex h-72 flex-col overflow-y-auto rounded-lg border p-1">
        {!folders
          ? !list.isError && <Skeleton className="h-9 w-full" />
          : folders.map(({ id, name }) => (
              <Button
                key={id}
                variant="ghost"
                className="h-9 shrink-0 justify-start max-xl:h-11"
                onClick={() => onOpen(id)}
              >
                <FolderIcon data-icon="inline-start" />
                <span className="truncate">{name}</span>
              </Button>
            ))}
        {/* 目录排在文件前面，最后一项还是目录时后面可能还有。 */}
        {list.hasNextPage && list.data?.pages.at(-1)?.files.at(-1)?.dir && (
          <Button
            variant="ghost"
            className="h-9 shrink-0 max-xl:h-11"
            disabled={list.isFetchingNextPage}
            onClick={() => void list.fetchNextPage()}
          >
            更多
          </Button>
        )}
      </div>
    </>
  )
}
