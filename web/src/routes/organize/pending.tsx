import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { ListChecksIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { MatchDialog } from "@/components/match-dialog"
import { Pager } from "@/components/pager"
import { ServiceDown } from "@/components/service-down"
import { SubtitleDialog } from "@/components/subtitle-dialog"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { FieldError } from "@/components/ui/field"
import { Skeleton } from "@/components/ui/skeleton"
import {
  identifyError,
  pendingQuery,
  pendingReason,
  type Pending as PendingItem,
} from "@/lib/identify"
import {
  actOnRuns,
  organizeFailure,
  organizeKey,
  problemsQuery,
  type Problem,
} from "@/lib/organize"

const pageSize = 20

export const Route = createFileRoute("/organize/pending")({
  component: Pending,
})

function Pending() {
  const { data: pending, isError } = useQuery(pendingQuery)
  const problems = useQuery(problemsQuery)
  const [matching, setMatching] = useState<PendingItem>()
  const [page, setPage] = useState(0)

  if (isError || problems.isError) return <ServiceDown />
  if (!pending || !problems.data) {
    return <Skeleton className="h-64 rounded-xl" />
  }
  // 整理失败的排在前面，两种合在一起分页。
  const total = problems.data.length + pending.length
  const start = Math.min(page, Math.ceil(total / pageSize) - 1) * pageSize
  const failed = problems.data.slice(start, start + pageSize)
  const from = Math.max(start - problems.data.length, 0)
  const unmatched = pending.slice(
    from,
    Math.max(start + pageSize - problems.data.length, 0)
  )
  if (total === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <ListChecksIcon />
          </EmptyMedia>
          <EmptyTitle>没有待处理的文件</EmptyTitle>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <Card className="py-1">
        <CardContent>
          <ul className="flex flex-col divide-y">
            {failed.map((problem) => (
              <ProblemRow key={problem.group} problem={problem} />
            ))}
            {unmatched.map((item) => (
              <li
                key={item.files[0].id}
                className="flex items-center gap-3 py-3"
              >
                <div className="min-w-0 flex-1">
                  <div className="truncate" title={item.name}>
                    {item.name}
                  </div>
                  <div className="truncate text-muted-foreground">
                    {[
                      // 一个文件夹里有几部作品时，靠片名区分。
                      pending.some(
                        (other) =>
                          other !== item &&
                          other.name === item.name &&
                          other.accountId === item.accountId
                      ) && item.label,
                      pendingReason(item),
                      item.files.length > 1 && `${item.files.length} 个视频`,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </div>
                </div>
                <Button
                  variant="outline"
                  className="max-xl:h-11"
                  onClick={() => setMatching(item)}
                >
                  匹配
                </Button>
              </li>
            ))}
          </ul>
        </CardContent>
      </Card>
      <Pager
        page={start / pageSize}
        total={total}
        size={pageSize}
        onChange={setPage}
      />
      {matching && (
        <MatchDialog item={matching} onClose={() => setMatching(undefined)} />
      )}
    </div>
  )
}

/** 整理失败的一组：字幕对不上的要指定视频，其余的可以直接重新整理。 */
function ProblemRow({ problem }: { problem: Problem }) {
  const queryClient = useQueryClient()
  const [assigning, setAssigning] = useState(false)
  const again = useMutation({
    mutationFn: () =>
      actOnRuns(
        "again",
        problem.files.map(({ id }) => id)
      ),
    onSettled: () => queryClient.invalidateQueries({ queryKey: organizeKey }),
  })
  const needsOwner = (problem.subtitles?.length ?? 0) > 0

  return (
    <li className="flex items-center gap-3 py-3">
      <div className="min-w-0 flex-1">
        <div className="truncate" title={problem.name}>
          {problem.name}
        </div>
        <div className="truncate text-muted-foreground">
          {organizeFailure(problem.reason)}
        </div>
        {again.error && <FieldError>{identifyError(again.error)}</FieldError>}
      </div>
      <SubmitButton
        variant="outline"
        mutation={again}
        onClick={() => (needsOwner ? setAssigning(true) : again.mutate())}
      >
        {needsOwner ? "指定视频" : "重新整理"}
      </SubmitButton>
      {assigning && (
        <SubtitleDialog problem={problem} onClose={() => setAssigning(false)} />
      )}
    </li>
  )
}
