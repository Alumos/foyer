import { useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { CircleAlertIcon } from "lucide-react"

import { Alert, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"

export const Route = createFileRoute("/system")({ component: System })

type SystemStatus = { version: string; database: boolean; queue: boolean }

async function fetchSystem(): Promise<SystemStatus> {
  const res = await fetch("/api/system")
  if (!res.ok) throw new Error(`/api/system ${res.status}`)
  return res.json()
}

function System() {
  const { data, isError } = useQuery({
    queryKey: ["system"],
    queryFn: fetchSystem,
    refetchInterval: 10_000,
  })

  // 断线时不继续展示上一次的“正常”。
  if (isError) {
    return (
      <Alert variant="destructive" className="max-w-xl">
        <CircleAlertIcon />
        <AlertTitle>连不上 Foyer 服务</AlertTitle>
      </Alert>
    )
  }
  if (!data) return <Skeleton className="h-28 max-w-xl" />

  return (
    <Table className="max-w-xl">
      <TableBody>
        <TableRow>
          <TableCell>版本</TableCell>
          <TableCell className="text-right">{data.version}</TableCell>
        </TableRow>
        <StatusRow label="数据库" ok={data.database} />
        <StatusRow label="任务队列" ok={data.queue} />
      </TableBody>
    </Table>
  )
}

function StatusRow({ label, ok }: { label: string; ok: boolean }) {
  return (
    <TableRow>
      <TableCell>{label}</TableCell>
      <TableCell className="text-right">
        <Badge variant={ok ? "secondary" : "destructive"}>
          {ok ? "正常" : "异常"}
        </Badge>
      </TableCell>
    </TableRow>
  )
}
