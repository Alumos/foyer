import { useState } from "react"
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { ChevronDownIcon, FolderCheckIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { MatchDialog } from "@/components/match-dialog"
import { Pager } from "@/components/pager"
import { Poster } from "@/components/poster"
import { ServiceDown } from "@/components/service-down"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { FieldError } from "@/components/ui/field"
import { Label } from "@/components/ui/label"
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
import { identifyError, type PendingFile } from "@/lib/identify"
import { librariesQuery } from "@/lib/media"
import {
  actOnRuns,
  changesQuery,
  correctMatch,
  organizeKey,
  planSummary,
  plansQuery,
  runVideos,
  setWorkLibrary,
  workTitle,
  worksPerPage,
  type Change,
  type Planned,
} from "@/lib/organize"

/** 等用户确认的整理。默认全部勾上，只记下不要的，翻页后也算数。 */
export function OrganizePlans() {
  const queryClient = useQueryClient()
  const [page, setPage] = useState(0)
  const [skipped, setSkipped] = useState<ReadonlySet<number>>(new Set())
  const { data, isError } = useQuery(plansQuery(page))
  const confirm = useMutation({
    mutationFn: (ids: number[]) => actOnRuns("confirm", ids),
    onSettled: () => queryClient.invalidateQueries({ queryKey: organizeKey }),
  })

  if (isError) return <ServiceDown />
  if (!data) return <Skeleton className="h-64 rounded-xl" />
  // 整理完一批后，这一页可能已经没有了。
  const last = Math.max(Math.ceil(data.total / worksPerPage) - 1, 0)
  if (page > last) setPage(last)
  if (data.total === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <FolderCheckIcon />
          </EmptyMedia>
          <EmptyTitle>没有等待整理的影片</EmptyTitle>
        </EmptyHeader>
      </Empty>
    )
  }

  // 一部作品里有一次没勾，就算没勾。
  const picked = data.ready.filter(
    (runs) => !runs.some((id) => skipped.has(id))
  )
  function toggle(groups: number[][], on: boolean) {
    const next = new Set(skipped)
    for (const id of groups.flat()) {
      if (on) next.delete(id)
      else next.add(id)
    }
    setSkipped(next)
  }

  return (
    <div className="flex flex-col gap-4">
      {data.ready.length > 0 && (
        <div className="flex flex-wrap items-center gap-3 pl-4">
          <Label className="max-xl:min-h-11">
            <Checkbox
              checked={picked.length === data.ready.length}
              indeterminate={
                picked.length > 0 && picked.length < data.ready.length
              }
              onCheckedChange={(on) => toggle(data.ready, on)}
            />
            全选
          </Label>
          {confirm.error && (
            <FieldError>{identifyError(confirm.error)}</FieldError>
          )}
          <SubmitButton
            className="ml-auto max-xl:h-11"
            mutation={confirm}
            disabled={picked.length === 0}
            onClick={() => confirm.mutate(picked.flat())}
          >
            整理所选（{picked.length}）
          </SubmitButton>
        </div>
      )}
      <ul className="flex flex-col gap-4">
        {data.items.map((plan) => (
          <li key={`${plan.accountId}-${plan.work.id}`}>
            <PlanCard
              plan={plan}
              picked={!plan.runs.some((id) => skipped.has(id))}
              onPick={(on) => toggle([plan.runs], on)}
            />
          </li>
        ))}
      </ul>
      <Pager
        page={page}
        total={data.total}
        size={worksPerPage}
        onChange={setPage}
      />
    </div>
  )
}

function PlanCard({
  plan,
  picked,
  onPick,
}: {
  plan: Planned
  picked: boolean
  onPick: (on: boolean) => void
}) {
  const queryClient = useQueryClient()
  const libraries = useQuery(librariesQuery)
  const [matching, setMatching] = useState<PendingFile[]>()
  const refresh = () => queryClient.invalidateQueries({ queryKey: organizeKey })
  const move = useMutation({
    mutationFn: (library: number) => setWorkLibrary(plan.work.id, library),
    onSettled: refresh,
  })
  const videos = useMutation({
    mutationFn: () => runVideos(plan.runs),
    onSuccess: setMatching,
  })
  const title = workTitle(plan.work)
  const waiting = plan.status === "planned"
  const choices = (libraries.data ?? []).filter(
    ({ id, kind, enabled }) =>
      kind === plan.work.kind && (enabled || id === plan.libraryId)
  )
  const error = move.error ?? videos.error

  return (
    <Card>
      <CardContent className="flex gap-3 md:gap-4">
        <Checkbox
          aria-label={title}
          className="mt-1"
          checked={waiting && picked}
          disabled={!waiting}
          onCheckedChange={onPick}
        />
        <Poster
          name={plan.work.poster}
          className="w-20 self-start max-md:w-12"
        />
        <div className="flex min-w-0 flex-1 flex-col gap-3">
          <div className="flex flex-wrap items-start gap-2">
            <div className="min-w-0 flex-1 basis-48">
              <h2 className="font-medium wrap-break-word">{title}</h2>
              <p className="text-muted-foreground">{planSummary(plan)}</p>
            </div>
            {waiting ? (
              <>
                <Select
                  items={choices.map(({ id, name }) => ({
                    value: id,
                    label: name,
                  }))}
                  value={move.isPending ? move.variables : plan.libraryId}
                  onValueChange={(id) => id && move.mutate(id)}
                >
                  <SelectTrigger
                    aria-label="媒体库"
                    className="max-xl:h-11!"
                    disabled={move.isPending}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {choices.map(({ id, name }) => (
                        <SelectItem
                          key={id}
                          value={id}
                          className="max-xl:min-h-11"
                        >
                          {name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <SubmitButton
                  variant="outline"
                  mutation={videos}
                  onClick={() => videos.mutate()}
                >
                  修正匹配
                </SubmitButton>
              </>
            ) : (
              <span className="flex items-center gap-2 text-muted-foreground">
                {plan.status === "running" && <Spinner />}
                {plan.status === "running" ? "正在整理" : "等待整理"}
              </span>
            )}
          </div>
          {error && <FieldError>{identifyError(error)}</FieldError>}
          <PlanChanges plan={plan} />
          {plan.trash && (
            <p className="text-muted-foreground">原文件夹移到 115 回收站</p>
          )}
        </div>
      </CardContent>
      {matching && (
        <MatchDialog
          item={{
            name: title,
            label: plan.work.title,
            candidates: [],
            files: matching,
          }}
          kind={plan.work.kind}
          save={correctMatch}
          onSaved={refresh}
          onClose={() => setMatching(undefined)}
        />
      )}
    </Card>
  )
}

function ChangeList({ changes }: { changes: Change[] }) {
  return (
    <ul className="flex flex-col divide-y border-t">
      {changes.map((change, index) => (
        <li
          key={`${change.fileId}-${index}`}
          className="flex flex-col gap-0.5 py-2 wrap-anywhere"
        >
          <span className="text-muted-foreground">{change.from}</span>
          <span>
            {change.folder && `${change.folder} / `}
            {change.to}
          </span>
        </li>
      ))}
    </ul>
  )
}

/** 一部剧可能有几百集，先看一个样子，展开后再分页读。 */
function PlanChanges({ plan }: { plan: Planned }) {
  const [open, setOpen] = useState(false)
  const count = plan.videos + plan.subtitles + plan.extras + plan.others
  const list = useInfiniteQuery({ ...changesQuery(plan.runs), enabled: open })
  const changes = list.data?.pages.flatMap((page) => page.changes)

  if (count <= plan.changes.length) return <ChangeList changes={plan.changes} />
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      {!open && <ChangeList changes={plan.changes.slice(0, 1)} />}
      <CollapsibleTrigger
        render={
          <Button variant="ghost" className="-ml-2.5 max-xl:h-11">
            全部 {count} 个文件
            <ChevronDownIcon
              data-icon="inline-end"
              className="transition-transform in-aria-expanded:rotate-180"
            />
          </Button>
        }
      />
      <CollapsibleContent className="flex flex-col gap-3">
        {list.isError ? (
          <FieldError>{identifyError(list.error)}</FieldError>
        ) : !changes ? (
          <Skeleton className="h-24" />
        ) : (
          <ChangeList changes={changes} />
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
      </CollapsibleContent>
    </Collapsible>
  )
}
