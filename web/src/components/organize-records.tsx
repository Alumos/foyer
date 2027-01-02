import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { HistoryIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { MatchDialog } from "@/components/match-dialog"
import { Pager } from "@/components/pager"
import { Poster } from "@/components/poster"
import { ServiceDown } from "@/components/service-down"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { FieldError } from "@/components/ui/field"
import { Skeleton } from "@/components/ui/skeleton"
import { WorkTitle } from "@/components/work-title"
import { formatDate } from "@/lib/format"
import { identifyError, type PendingFile } from "@/lib/identify"
import { librariesQuery } from "@/lib/media"
import {
  actOnRuns,
  correctMatch,
  organizeKey,
  recordsQuery,
  recordText,
  runVideos,
  setWorkLibrary,
  workTitle,
  worksPerPage,
  type OrganizeRecord,
} from "@/lib/organize"
import { cn, touchArea } from "@/lib/utils"

export function OrganizeRecords() {
  const [page, setPage] = useState(0)
  const { data, isError } = useQuery(recordsQuery(page))

  if (isError) return <ServiceDown />
  if (!data) return <Skeleton className="h-64 rounded-xl" />
  if (data.total === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <HistoryIcon />
          </EmptyMedia>
          <EmptyTitle>还没有整理过影片</EmptyTitle>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <Card className="py-1">
        <CardContent>
          <ul className="flex flex-col divide-y">
            {data.items.map((record) => (
              <RecordRow key={record.runs[0]} record={record} />
            ))}
          </ul>
        </CardContent>
      </Card>
      <Pager
        page={page}
        total={data.total}
        size={worksPerPage}
        onChange={setPage}
      />
    </div>
  )
}

function RecordRow({ record }: { record: OrganizeRecord }) {
  const queryClient = useQueryClient()
  const libraries = useQuery(librariesQuery)
  const [matching, setMatching] = useState<PendingFile[]>()
  const refresh = () => queryClient.invalidateQueries({ queryKey: organizeKey })
  const act = useMutation({
    mutationFn: (run: () => Promise<unknown>) => run(),
    onSettled: refresh,
  })
  const title = workTitle(record.work)
  const failed = record.status === "failed"
  const choices = (libraries.data ?? []).filter(
    ({ id, kind, enabled }) =>
      kind === record.work.kind && enabled && id !== record.libraryId
  )

  return (
    <li className="flex items-center gap-3 py-3">
      <Poster name={record.work.poster} className="w-14 shadow-sm" />
      <div className="min-w-0 flex-1">
        <WorkTitle work={record.work} className="text-base md:text-base" />
        <p className={cn("mt-0.5", failed && "text-destructive")}>
          {recordText(record)}
        </p>
        <p className="mt-1 text-xs text-muted-foreground tabular-nums">
          {[
            formatDate(record.at),
            record.videos > 1 && `${record.videos} 个视频`,
          ]
            .filter(Boolean)
            .join(" · ")}
        </p>
        {act.error && <FieldError>{identifyError(act.error)}</FieldError>}
      </div>
      <div className="flex shrink-0 items-center gap-2 max-sm:flex-col-reverse max-sm:gap-4">
        {record.undoable && (
          <>
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="outline"
                    size="sm"
                    className={cn("text-xs font-normal", touchArea)}
                    disabled={act.isPending}
                  >
                    更正
                  </Button>
                }
              />
              <DropdownMenuContent align="end" className="w-auto min-w-40">
                <DropdownMenuGroup>
                  <DropdownMenuItem
                    className="max-xl:min-h-11"
                    onClick={() =>
                      act.mutate(async () =>
                        setMatching(await runVideos(record.runs))
                      )
                    }
                  >
                    修正匹配
                  </DropdownMenuItem>
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger className="max-xl:min-h-11">
                      换媒体库
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent>
                      {choices.map(({ id, name }) => (
                        <DropdownMenuItem
                          key={id}
                          className="max-xl:min-h-11"
                          onClick={() =>
                            act.mutate(() => setWorkLibrary(record.work.id, id))
                          }
                        >
                          {name}
                        </DropdownMenuItem>
                      ))}
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <SubmitButton
              variant="outline"
              size="sm"
              className={cn("text-xs font-normal", touchArea)}
              mutation={act}
              onClick={() => act.mutate(() => actOnRuns("undo", record.runs))}
            >
              撤回
            </SubmitButton>
          </>
        )}
        {(record.again || failed) && (
          <SubmitButton
            variant="outline"
            size="sm"
            className={cn("text-xs font-normal", touchArea)}
            mutation={act}
            onClick={() =>
              act.mutate(() =>
                failed && record.kind !== "organize"
                  ? actOnRuns("retry", record.runs)
                  : actOnRuns("again", record.files)
              )
            }
          >
            {failed && record.kind !== "organize" ? "重试" : "重新整理"}
          </SubmitButton>
        )}
      </div>
      {matching && (
        <MatchDialog
          item={{
            name: title,
            label: record.work.title,
            candidates: [],
            files: matching,
          }}
          kind={record.work.kind}
          save={correctMatch}
          onSaved={refresh}
          onClose={() => setMatching(undefined)}
        />
      )}
    </li>
  )
}
