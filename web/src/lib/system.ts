import { queryOptions } from "@tanstack/react-query"

import { api } from "@/lib/api"

type SystemStatus = { version: string; database: boolean; queue: boolean }

export const systemQuery = queryOptions({
  queryKey: ["system"],
  queryFn: () => api<SystemStatus>("GET", "/api/system"),
  refetchInterval: 10_000,
})
