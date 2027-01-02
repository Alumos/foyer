import {
  infiniteQueryOptions,
  keepPreviousData,
  queryOptions,
} from "@tanstack/react-query"

import { api } from "./api.ts"
import type { Kind, PendingFile } from "./identify.ts"

export const worksPerPage = 20
const changesPerPage = 50

export type Work = {
  id: number
  kind: Kind
  tmdbId: number
  title: string
  year: number
  poster: string
}

export type Change = {
  fileId: number
  kind: "video" | "disc" | "subtitle" | "inner" | "extra" | "other" | "folder"
  from: string
  to: string
  folder: string
}

export type Planned = {
  accountId: number
  work: Work
  libraryId: number
  folder: string
  runs: number[]
  status: "planned" | "queued" | "running"
  videos: number
  subtitles: number
  extras: number
  others: number
  trash: boolean
  changes: Change[]
}

type PlanPage = { total: number; ready: number[][]; items: Planned[] }

export type OrganizeRecord = {
  runs: number[]
  accountId: number
  work: Work
  libraryId: number
  kind: "organize" | "undo" | "category" | "match"
  undo: boolean
  status: "queued" | "running" | "done" | "failed"
  reason: string
  undone: boolean
  undoable: boolean
  again: boolean
  from: string
  to: string
  videos: number
  files: number[]
  at: string
}

type RecordPage = { total: number; items: OrganizeRecord[] }

const root = ["organize"]

/** 所有和整理有关的查询，改动后一起刷新。 */
export const organizeKey = root

export const organizeSettingsQuery = queryOptions({
  queryKey: [...root, "settings"],
  queryFn: () =>
    api<{ auto: boolean; readOnly: boolean }>("GET", "/api/organize/settings"),
})

export function setAutoOrganize(auto: boolean) {
  return api<void>("PUT", "/api/organize/settings", { auto })
}

export function plansQuery(page: number) {
  return queryOptions({
    queryKey: [...root, "plans", page],
    queryFn: () =>
      api<PlanPage>("GET", `/api/organize/plans?offset=${page * worksPerPage}`),
    placeholderData: keepPreviousData,
    // 正在整理时跟得紧一些。
    refetchInterval: ({ state }) =>
      state.data?.items.some(({ status }) => status !== "planned")
        ? 3_000
        : 15_000,
  })
}

export function recordsQuery(page: number) {
  return queryOptions({
    queryKey: [...root, "records", page],
    queryFn: () =>
      api<RecordPage>(
        "GET",
        `/api/organize/records?offset=${page * worksPerPage}`
      ),
    placeholderData: keepPreviousData,
    refetchInterval: ({ state }) =>
      state.data?.items.some(
        ({ status }) => status === "queued" || status === "running"
      )
        ? 3_000
        : 15_000,
  })
}

export function changesQuery(runs: number[]) {
  return infiniteQueryOptions({
    queryKey: [...root, "changes", runs],
    queryFn: ({ pageParam }) =>
      api<{ total: number; changes: Change[] }>(
        "POST",
        `/api/organize/changes?offset=${pageParam}`,
        { ids: runs }
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) =>
      pages.length * changesPerPage < last.total
        ? pages.length * changesPerPage
        : undefined,
  })
}

export function runVideos(runs: number[]) {
  return api<PendingFile[]>("POST", "/api/organize/videos", { ids: runs })
}

/** again 用视频的编号，其余用整理的编号。 */
export function actOnRuns(
  action: "confirm" | "undo" | "retry" | "again",
  ids: number[]
) {
  return api<void>("POST", `/api/organize/${action}`, { ids })
}

export function setWorkLibrary(work: number, libraryId: number) {
  return api<void>("PUT", `/api/works/${work}/library`, { libraryId })
}

export function correctMatch(match: {
  kind: Kind
  tmdbId: number
  files: PendingFile[]
}) {
  return api<void>("POST", "/api/organize/match", match)
}

export type Problem = {
  accountId: number
  group: number
  name: string
  reason: string
  files: { id: number; name: string }[]
  subtitles: { id: number; name: string }[] | null
}

export const problemsQuery = queryOptions({
  queryKey: [...root, "problems"],
  queryFn: () => api<Problem[]>("GET", "/api/organize/problems"),
  refetchInterval: 15_000,
})

/** videoId 为 0 表示不属于任何视频。 */
export function assignSubtitles(owners: { id: number; videoId: number }[]) {
  return api<void>("POST", "/api/organize/subtitles", owners)
}

export function workTitle({ title, year }: Pick<Work, "title" | "year">) {
  return year ? `${title} (${year})` : title
}

/** 字幕和视频同名，只留下语言、序号和扩展名，例如 .zh-CN.2.srt。 */
export function subtitleTail(name: string) {
  const tail = name.match(
    /(?:\.[a-z]{2}(?:-[A-Z]{2})?)?(?:\.(?:forced|sdh))?(?:\.\d+)?\.[a-z]+$/
  )
  return tail ? tail[0] : ` ${name}`
}

/** 除了视频，还有什么一起移走。 */
export function planSummary(
  plan: Pick<Planned, "work" | "videos" | "subtitles" | "extras" | "others">
) {
  return [
    plan.videos > 1 &&
      (plan.work.kind === "series"
        ? `${plan.videos} 个视频`
        : `${plan.videos} 个版本`),
    plan.subtitles > 0 && `${plan.subtitles} 条字幕`,
    plan.extras > 0 && `${plan.extras} 个花絮`,
    plan.others > 0 && `${plan.others} 个其他文件`,
  ]
    .filter(Boolean)
    .join(" · ")
}

const failures: Record<string, string> = {
  subtitle: "有字幕对不上视频",
  missing: "文件不在原处了",
  drive: "115 多次出错",
}

export function organizeFailure(reason: string) {
  return failures[reason] ?? "整理失败"
}

/** 一条记录做了什么，用一句话说。 */
export function recordText(
  record: Pick<
    OrganizeRecord,
    "kind" | "undo" | "status" | "reason" | "undone" | "from" | "to"
  >
) {
  const { kind, undo, status, reason, undone, from, to } = record
  let text = `移到“${to}”`
  if (kind === "undo") text = "撤回，放回待整理"
  if (kind === "category")
    text = `${undo ? "撤回，" : ""}从“${from}”移到“${to}”`
  if (kind === "match") {
    text = undo ? `撤回，不再是《${from}》` : `修正匹配，原来是《${from}》`
  }
  if (status === "queued") return `${text} · 等待开始`
  if (status === "running") return `${text} · 正在进行`
  if (status === "failed") return `${text} · ${organizeFailure(reason)}`
  return undone ? `${text} · 已撤回` : text
}
