import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query"

import { api, ApiError } from "./api.ts"

export type FolderRole = "pending" | "library" | "unmatched"

export type MediaFolder = {
  accountId: number
  role: FolderRole
  dirId: string
  path: string
  custom: boolean
}

export const folderLabels: Record<FolderRole, string> = {
  pending: "待整理",
  library: "媒体库",
  unmatched: "未识别",
}

export const foldersQuery = queryOptions({
  queryKey: ["media-folders"],
  queryFn: () => api<MediaFolder[]>("GET", "/api/media/folders"),
})

export function enableAccount(account: number) {
  return api<void>("POST", `/api/drive/accounts/${account}/media`)
}

/** dir 为空时改回默认位置。 */
export function setFolder(account: number, role: FolderRole, dir: string) {
  return api<void>("PUT", `/api/drive/accounts/${account}/media/${role}`, {
    dir,
  })
}

export type Library = {
  id: number
  key: string
  kind: "movie" | "series"
  name: string
  enabled: boolean
  fallback: boolean
}

export const librariesQuery = queryOptions({
  queryKey: ["libraries"],
  queryFn: () => api<Library[]>("GET", "/api/libraries"),
})

export function updateLibrary(
  id: number,
  change: { name?: string; enabled?: boolean }
) {
  return api<void>("PATCH", `/api/libraries/${id}`, change)
}

export function sortLibraries(ids: number[]) {
  return api<void>("PUT", "/api/libraries/order", { ids })
}

export type Scan = {
  id: number
  accountId: number
  status: "queued" | "running" | "waiting" | "stopped" | "done"
  reason: string
  folders: number
  left: number
  videos: number
  subtitles: number
  resumable: boolean
  createdAt: string
  finishedAt?: string
  nextAt?: string
}

export const scansQuery = queryOptions({
  queryKey: ["scans"],
  queryFn: () => api<Scan[]>("GET", "/api/scans"),
  // 正在看目录时跟得紧一些。
  refetchInterval: ({ state }) =>
    state.data?.some(
      ({ status }) => status === "queued" || status === "running"
    )
      ? 2_000
      : 15_000,
})

export function startScan(account: number) {
  return api<void>("POST", `/api/drive/accounts/${account}/scan`)
}

export function changeScan(id: number, action: "stop" | "resume") {
  return api<void>("POST", `/api/scans/${id}/${action}`)
}

type StoppedAccount = {
  accountId: number
  reason: "blocked" | "login_required"
}

/** 探测、整理因风控或登录失效停下的账号。 */
export const stoppedAccountsQuery = queryOptions({
  queryKey: ["stopped-accounts"],
  queryFn: () => api<StoppedAccount[]>("GET", "/api/drive/stopped"),
  refetchInterval: 15_000,
})

export function resumeAccount(account: number) {
  return api<void>("POST", `/api/drive/accounts/${account}/resume`)
}

// 顺序和后端的步骤一致。
export const steps = [
  "scan",
  "identify",
  "probe",
  "organize",
  "scrape",
  "translate",
  "ingest",
] as const

const stepLabels: Record<(typeof steps)[number], string> = {
  scan: "扫描",
  identify: "识别",
  probe: "探测",
  organize: "整理",
  scrape: "刮削",
  translate: "翻译",
  ingest: "入库",
}

export type FileTask = {
  id: number
  accountId: number
  name: string
  group: string
  size: number
  step: (typeof steps)[number]
  status: "pending" | "running" | "done" | "failed" | "skipped"
  reason: string
  updatedAt: string
}

export type TaskFilter = "all" | "open" | "failed" | "done"

type TaskPage = {
  files: FileTask[]
  counts: Partial<Record<FileTask["status"], number>>
}

const pageSize = 50

export function tasksQuery(filter: TaskFilter) {
  return infiniteQueryOptions({
    queryKey: ["file-tasks", filter],
    queryFn: ({ pageParam }) =>
      api<TaskPage>(
        "GET",
        `/api/tasks/files?status=${filter === "all" ? "" : filter}&offset=${pageParam}`
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) =>
      last.files.length === pageSize ? pages.length * pageSize : undefined,
    refetchInterval: 10_000,
  })
}

export function countTasks(counts: TaskPage["counts"]) {
  const { pending = 0, running = 0, failed = 0, skipped = 0 } = counts
  const open = pending + running
  const done = (counts.done ?? 0) + skipped
  return { all: open + failed + done, open, failed, done }
}

const waitReasons: Record<string, string> = {
  tmdb_key: "等待填写 TMDb 密钥",
  tmdb_down: "连不上 TMDb，稍后重试",
  ai_down: "AI 没有响应，稍后重试",
  blocked: "触发风控，已停止",
  login_required: "115 账号需要重新登录",
  network: "读取出错，稍后重试",
}

const probeFailures: Record<string, string> = {
  missing: "文件不在了",
  unreadable: "读不出影片信息",
  playlists: "原盘播放列表过多",
}

/** 一个视频现在的情况，用一句话说。 */
export function taskText({
  step,
  status,
  reason,
}: Pick<FileTask, "step" | "status" | "reason">) {
  if (status === "done") return step === "ingest" ? "已入库" : "已完成"
  if (step === "scan") {
    return reason === "incomplete" ? "一直没有传完" : "等待传完"
  }
  if (status === "skipped") return "花絮，和正片一起整理"
  if (status === "pending" && waitReasons[reason]) {
    return waitReasons[reason]
  }
  if (step === "probe" && probeFailures[reason]) {
    return probeFailures[reason]
  }
  if (step === "organize") {
    if (reason === "undone") return "已撤回"
    if (status === "pending") return "等待整理"
  }
  const label = stepLabels[step]
  if (status === "failed") return `${label}失败`
  return status === "running" ? `正在${label}` : `等待${label}`
}

const scanReasons: Record<string, string> = {
  user: "已停止",
  blocked: "触发风控，已停止",
  login_required: "115 账号需要重新登录",
  folder_missing: "待整理、媒体库或未识别目录不在了",
  folder_conflict: "三个媒体目录互相包含了",
  failed: "多次出错，已停止",
}

export function scanReason(reason: string) {
  return scanReasons[reason] ?? "已停止"
}

const messages: Record<string, string> = {
  not_found: "已经不存在，请刷新",
  folder_conflict: "三个目录不能相同、互相包含，也不能是全部文件",
  scan_active: "这个账号正在扫描，请先停止",
  files_moving: "正在移动文件，请稍后再试",
  scan_stale: "这次扫描不能继续，请重新扫描",
  media_not_enabled: "这个账号还没有启用",
  name_taken: "已有同名的分类",
  invalid_change: '名称不能为空，不能超过 50 个字，也不能含有 " < > /',
  drive_login_required: "115 账号需要重新登录",
  drive_blocked: "115 暂时限制了请求，请稍后再试",
  drive_busy: "115 正在处理上一个操作，请稍后再试",
  drive_unavailable: "115 没有响应，请重试",
}

export function mediaError(error: Error) {
  return (
    (error instanceof ApiError && messages[error.code]) || "连不上 Foyer 服务"
  )
}
