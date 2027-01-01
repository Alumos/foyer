import { queryOptions } from "@tanstack/react-query"

type SystemStatus = { version: string; database: boolean; queue: boolean }

async function fetchSystem(): Promise<SystemStatus> {
  const res = await fetch("/api/system")
  if (!res.ok) throw new Error(`/api/system ${res.status}`)
  return res.json()
}

export const systemQuery = queryOptions({
  queryKey: ["system"],
  queryFn: fetchSystem,
  refetchInterval: 10_000,
})
