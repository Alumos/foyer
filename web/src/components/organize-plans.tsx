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
    <div className="flex flex-col">
      {data.ready.length > 0 && (
        // 紧贴页头固定住，翻到哪里都能整理。
        <div className="sticky top-14 z-10 flex flex-wrap items-center gap-3 border-b bg-background py-2.5">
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
      <ul className="flex flex-col divide-y">
        {data.items.map((plan) => (
          <li key={`${plan.accountId}-${plan.work.id}`}>
            <PlanRow
              plan={plan}
              picked={!plan.runs.some((id) => skipped.has(id))}
              onPick={(on) => toggle([plan.runs], on)}
            />
          </li>
        ))}
      </ul>
      <div className="h-4" />
      <Pager
        page={page}
        total={data.total}
        size={worksPerPage}
        onChange={setPage}
      />
    </div>
  )
}

function PlanRow({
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
    <>
      <Collapsible
        open={open}
        onOpenChange={setOpen}
        className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3.5 py-3.5 md:grid-rows-[auto_1fr] md:gap-x-5 md:py-5"
      >
        {/* 点海报就能选，没选的变淡。宽屏上海报和右侧等高，展开后恢复原来的比例。 */}
        <label
          className={cn(
            "relative self-start md:row-span-2 md:min-h-48 md:w-32",
            !open && "md:self-stretch",
            waiting && "cursor-pointer"
          )}
        >
          <Poster
            name={plan.work.poster}
            className={cn(
              "w-16 rounded-lg transition-opacity md:absolute md:inset-0 md:aspect-auto md:size-full",
              waiting && !picked && "opacity-40"
            )}
          />
          {waiting && (
            <Checkbox
              aria-label={title}
              className="absolute top-1.5 left-1.5 size-4.5 border-foreground/30 bg-background shadow-sm md:top-2 md:left-2 dark:bg-background"
              checked={picked}
              onCheckedChange={onPick}
            />
          )}
        </label>
        <div className="flex min-w-0 flex-col justify-between gap-2.5 md:justify-start md:gap-3">
          {/* 抵消行高，让字的上沿对齐海报。 */}
          <div className="-mt-1">
            <WorkTitle
              work={plan.work}
              className="max-md:line-clamp-2 max-md:text-base"
            />
            <p className="mt-0.5 text-xs text-muted-foreground">
              {planSummary(plan)}
            </p>
          </div>
          <div className="flex min-w-0 items-center gap-1.5">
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
                  className={cn("text-xs font-normal", touchArea)}
                  mutation={videos}
                  onClick={() => videos.mutate()}
                >
                  修正匹配
                </SubmitButton>
              </>
            ) : (
              <span className="mr-1.5 flex h-7 items-center gap-1.5 text-xs text-muted-foreground">
                {plan.status === "running" && <Spinner />}
                {plan.status === "running" ? "正在整理" : "等待整理"}
              </span>
            )}
            <CollapsibleTrigger
              render={
                <Button
                  variant="outline"
                  size="sm"
                  aria-label={`${title}，${count} 个文件`}
                  className={cn("text-xs font-normal max-md:px-1.5", touchArea)}
                />
              }
            >
              <span className="max-md:hidden">{count} 个文件</span>
              <ChevronDownIcon
                data-icon="inline-end"
                className={cn(
                  "text-muted-foreground transition-transform",
                  open && "rotate-180"
                )}
              />
            </CollapsibleTrigger>
          </div>
          {error && <FieldError>{identifyError(error)}</FieldError>}
        </div>
        {/* 手机上展开才显示，宽屏先露出第一个文件。 */}
        <div
          className={cn(
            "mt-3 flex min-w-0 flex-col justify-center rounded-lg bg-muted/60 px-3 max-md:col-span-full md:col-start-2",
            !open && "max-md:hidden"
          )}
        >
          <ChangeList changes={plan.changes.slice(0, 1)} brief={!open} />
          <CollapsibleContent>
            <PlanChanges plan={plan} count={count} />
          </CollapsibleContent>
        </div>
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
    </>
  )
}

/** 一个文件的原名和新名。新名是主要内容；字幕和视频同名，只写不同的结尾。 */
function ChangeList({
  changes,
  brief = false,
}: {
  changes: Change[]
  /** 原名只显示一行，各部影片的高度才一致。 */
  brief?: boolean
}) {
  return changes.map((change, index) => {
    const subtitle = change.kind === "subtitle" || change.kind === "inner"
    return (
      <div
        key={`${change.fileId}-${index}`}
        className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2.5 gap-y-1.5 py-2.5 wrap-anywhere"
      >
        <Badge variant="outline" className={cn(tag, "text-muted-foreground")}>
          原名
        </Badge>
        <span
          className={cn(
            "text-xs leading-5 text-muted-foreground",
            brief && "truncate"
          )}
          title={brief ? change.from : undefined}
        >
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
      </div>
    )
  })
}

const tag = "rounded-md px-1.5 text-[0.7rem]"

/** 第一个以外的改动。一部剧可能有几百集，超出随列表带来的几个时再分页读。 */
function PlanChanges({ plan, count }: { plan: Planned; count: number }) {
  const complete = count <= plan.changes.length
  const list = useInfiniteQuery({
    ...changesQuery(plan.runs),
    enabled: !complete,
  })
  const changes = complete
    ? plan.changes
    : list.data?.pages.flatMap((page) => page.changes)

  if (list.isError) {
    return <FieldError className="pb-3">{identifyError(list.error)}</FieldError>
  }
  if (!changes) return <Skeleton className="mb-3 h-24" />
  return (
    <div className="flex flex-col divide-y *:first:border-t">
      <ChangeList changes={changes.slice(1)} />
      {list.hasNextPage && (
        <div className="flex justify-center py-2.5">
          <Button
            variant="outline"
            className="max-xl:h-11"
            disabled={list.isFetchingNextPage}
            onClick={() => void list.fetchNextPage()}
          >
            {list.isFetchingNextPage && <Spinner data-icon="inline-start" />}
            加载更多
          </Button>
        </div>
      )}
      {plan.trash && (
        <p className="flex items-center gap-1.5 py-2.5 text-xs text-muted-foreground">
          <Trash2Icon className="size-3.5" />
          原文件夹移到 115 回收站
        </p>
      )}
    </div>
  )
}
