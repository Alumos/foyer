import { queryOptions } from "@tanstack/react-query"

import { api, ApiError } from "@/lib/api"

export type User = { name: string; role: string }

type Session = { status: "in"; user: User } | { status: "login" | "setup" }

async function fetchSession(): Promise<Session> {
  try {
    return { status: "in", user: await api<User>("GET", "/api/session") }
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      return { status: error.code === "setup_required" ? "setup" : "login" }
    }
    throw error
  }
}

export const sessionQuery = queryOptions({
  queryKey: ["session"],
  queryFn: fetchSession,
  retry: false,
  // 连不上时持续重试，服务恢复后页面自己回来。
  refetchInterval: (query) => (query.state.status === "error" ? 5_000 : false),
})
