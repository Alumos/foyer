import { useState } from "react"
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { ChevronDownIcon, FolderCheckIcon, Trash2Icon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { MatchDialog } from "@/components/match-dialog"
import { Pager } from "@/components/pager"
import { Poster } from "@/components/poster"
import { ServiceDown } from "@/components/service-down"
import { Badge } from "@/components/ui/badge"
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
import { WorkTitle } from "@/components/work-title"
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
  subtitleTail,
  workTitle,
  worksPerPage,
  type Change,
  type Planned,
} from "@/lib/organize"
import { cn, touchArea } from "@/lib/utils"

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
        <div className="flex flex-wrap items-center gap-3 pl-3 md:pl-4">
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
  const [open, setOpen] = useState(false)
  const title = workTitle(plan.work)
  const count = plan.videos + plan.subtitles + plan.extras + plan.others
  const waiting = plan.status === "planned"
  const choices = (libraries.data ?? []).filter(
    ({ id, kind, enabled }) =>
      kind === plan.work.kind && (enabled || id === plan.libraryId)
  )
  const error = move.error ?? videos.error

  return (
    <Card className="max-md:[--card-spacing:--spacing(3)]">
      <Collapsible
        open={open}
        onOpenChange={setOpen}
        render={<CardContent />}
        className="grid grid-cols-[auto_auto_minmax(0,1fr)] gap-x-3 md:gap-x-4"
      >
        <Checkbox
          aria-label={title}
          className="mt-1"
          checked={waiting && picked}
          disabled={!waiting}
          onCheckedChange={onPick}
        />
        <Poster
          name={plan.work.poster}
          className="w-16 self-start rounded-lg shadow-sm md:w-28"
        />
        {/* 片名对齐海报顶边，操作对齐海报底边。 */}
        <div className="flex min-w-0 flex-col gap-2 md:gap-3">
          <div>
            <WorkTitle
              work={plan.work}
              className="max-md:line-clamp-2 max-md:text-base"
            />
            <p className="mt-0.5 text-xs text-muted-foreground">
              {planSummary(plan)}
            </p>
          </div>
          <ChangeList
            changes={plan.changes.slice(0, 1)}
            className="max-md:hidden"
          />
          {error && <FieldError>{identifyError(error)}</FieldError>}
          <div className="mt-auto flex min-w-0 items-center gap-1.5 md:gap-2">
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
                    size="sm"
                    aria-label="媒体库"
                    className={cn("min-w-0 text-xs", touchArea)}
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
                  size="sm"
                  className={cn("text-xs font-normal max-md:px-2", touchArea)}
                  mutation={videos}
                  onClick={() => videos.mutate()}
                >
                  修正匹配
                </SubmitButton>
              </>
            ) : (
              <span className="flex h-7 items-center gap-1.5 text-xs text-muted-foreground">
                {plan.status === "running" && <Spinner />}
                {plan.status === "running" ? "正在整理" : "等待整理"}
              </span>
            )}
            <CollapsibleTrigger
              render={
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`${title}，全部 ${count} 个文件`}
                  className={cn(
                    "-mr-1.5 ml-auto text-xs font-normal text-muted-foreground max-md:px-1.5",
                    // 宽屏上唯一的文件已经露出来了，不用展开。
                    count === 1 && !plan.trash && "md:hidden",
                    touchArea
                  )}
                />
              }
            >
              <span className="max-md:hidden">全部 {count} 个文件</span>
              <ChevronDownIcon
                data-icon="inline-end"
                className={cn("transition-transform", open && "rotate-180")}
              />
            </CollapsibleTrigger>
          </div>
        </div>
        <CollapsibleContent className="pt-3 max-md:col-span-full md:col-start-3">
          <PlanChanges plan={plan} count={count} />
        </CollapsibleContent>
      </Collapsible>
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

/** 一个文件的原名和新名。新名是主要内容；字幕和视频同名，只写不同的结尾。 */
function ChangeList({
  changes,
  className,
}: {
  changes: Change[]
  className?: string
}) {
  return (
    <ul className={cn("flex flex-col divide-y", className)}>
      {changes.map((change, index) => {
        const subtitle = change.kind === "subtitle" || change.kind === "inner"
        return (
          <li
            key={`${change.fileId}-${index}`}
            className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 gap-y-1.5 py-2.5 wrap-anywhere first:pt-0 last:pb-0"
          >
            <Badge
              variant="outline"
              className={cn(tag, "text-muted-foreground")}
            >
              原名
            </Badge>
            <span className="text-xs leading-5 text-muted-foreground">
              {change.from}
            </span>
            <Badge className={tag}>新名</Badge>
            <span
              className={cn(
                "leading-5 font-medium",
                subtitle && "text-xs leading-5"
              )}
            >
              {(subtitle || change.folder) && (
                <span className="font-normal text-muted-foreground">
                  {subtitle ? "与视频同名" : `${change.folder} / `}
                </span>
              )}
              {subtitle ? subtitleTail(change.to) : change.to}
            </span>
          </li>
        )
      })}
    </ul>
  )
}

const tag = "rounded-md px-1.5 text-[0.7rem]"

/** 展开后的全部改动。一部剧可能有几百集，超出随卡片带来的几个时再分页读。 */
function PlanChanges({ plan, count }: { plan: Planned; count: number }) {
  const complete = count <= plan.changes.length
  const list = useInfiniteQuery({
    ...changesQuery(plan.runs),
    enabled: !complete,
  })
  const changes = complete
    ? plan.changes
    : list.data?.pages.flatMap((page) => page.changes)

  if (list.isError) return <FieldError>{identifyError(list.error)}</FieldError>
  if (!changes) return <Skeleton className="h-24" />
  return (
    <div className="flex flex-col gap-3">
      {/* 宽屏上第一个文件一直露在上面，这里不重复。 */}
      <ChangeList
        changes={changes}
        className="border-t max-md:pt-2.5 md:*:first:hidden"
      />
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
      {plan.trash && (
        <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Trash2Icon className="size-3.5" />
          原文件夹移到 115 回收站
        </p>
      )}
    </div>
  )
}
