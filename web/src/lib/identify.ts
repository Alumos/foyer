import { queryOptions } from "@tanstack/react-query"

import { api, ApiError } from "./api.ts"

export type Kind = "movie" | "series"

export const tmdbQuery = queryOptions({
  queryKey: ["settings", "tmdb"],
  queryFn: () => api<{ saved: boolean }>("GET", "/api/settings/tmdb"),
})

export function saveTmdbKey(key: string) {
  return api<void>("PUT", "/api/settings/tmdb", { key })
}

export function checkTmdb() {
  return api<void>("POST", "/api/settings/tmdb/check")
}

export type Proxy = { url: string; tmdb: boolean; ai: boolean }

export const proxyQuery = queryOptions({
  queryKey: ["settings", "proxy"],
  queryFn: () => api<Proxy>("GET", "/api/settings/proxy"),
})

export function saveProxy(proxy: Proxy) {
  return api<void>("PUT", "/api/settings/proxy", proxy)
}

export type Provider = {
  id: number
  name: string
  baseUrl: string
  model: string
  enabled: boolean
}

export const providersQuery = queryOptions({
  queryKey: ["ai-providers"],
  queryFn: () => api<Provider[]>("GET", "/api/ai/providers"),
})

/** id 为 0 时新增；key 为空时沿用原来的。 */
export function saveProvider({ id, ...provider }: Provider & { key: string }) {
  return id === 0
    ? api<void>("POST", "/api/ai/providers", provider)
    : api<void>("PUT", `/api/ai/providers/${id}`, provider)
}

export function removeProvider(id: number) {
  return api<void>("DELETE", `/api/ai/providers/${id}`)
}

export function sortProviders(ids: number[]) {
  return api<void>("PUT", "/api/ai/order", { ids })
}

export function fetchModels(access: {
  id: number
  baseUrl: string
  key: string
}) {
  return api<string[]>("POST", "/api/ai/models", access)
}

export type Candidate = {
  kind: Kind
  tmdbId: number
  title: string
  originalTitle: string
  year: number
  poster: string
}

export type PendingFile = {
  id: number
  name: string
  season: number | null
  episode: number | null
  episodeEnd: number | null
}

export type Pending = {
  accountId: number
  name: string
  label: string
  reason: string
  score: number
  candidates: Candidate[]
  files: PendingFile[]
}

export const pendingQuery = queryOptions({
  queryKey: ["pending"],
  queryFn: () => api<Pending[]>("GET", "/api/pending"),
  refetchInterval: 15_000,
})

export function searchWorks(kind: Kind, query: string) {
  return api<Candidate[]>(
    "GET",
    `/api/tmdb/search?${new URLSearchParams({ kind, query })}`
  )
}

export function matchPending(match: {
  kind: Kind
  tmdbId: number
  files: PendingFile[]
}) {
  return api<void>("POST", "/api/pending/match", match)
}

/** 为什么没有认出来，用一句话说。 */
export function pendingReason({
  reason,
  score,
}: Pick<Pending, "reason" | "score">) {
  switch (reason) {
    case "not_found":
      return "TMDb 里没有找到"
    case "ambiguous":
      return "有多部同名作品"
    case "episode":
      return "季集对不上"
    case "extra":
      return "只有花絮，没有正片"
  }
  return `可信度 ${score}`
}

const messages: Record<string, string> = {
  tmdb_no_key: "还没有填写 TMDb 密钥",
  tmdb_unauthorized: "TMDb 密钥无效",
  tmdb_unavailable: "连不上 TMDb，请检查网络或代理",
  ai_unauthorized: "密钥无效",
  ai_unreachable: "连不上这个地址，请检查地址或代理",
  ai_response: "这个地址没有返回模型列表",
  invalid_url: "地址格式不对",
  invalid_change: "填写的内容不对",
  need_key: "换了地址，要重新填写密钥",
  need_episode: "每个视频都要填季和集",
  pending_changed: "这些视频已经有变化，请刷新",
  not_found: "已经不存在，请刷新",
  files_moving: "正在整理，请稍后再试",
  read_only: "现在是只读模式，不会改动网盘",
  cannot_undo: "后面还有别的改动，要先撤回后面的",
  bad_library: "不能放进这个媒体库",
}

export function identifyError(error: Error) {
  return (
    (error instanceof ApiError && messages[error.code]) || "连不上 Foyer 服务"
  )
}
