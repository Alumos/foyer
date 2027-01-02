import { useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"

import { ServiceDown } from "@/components/service-down"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table"
import { systemQuery } from "@/lib/system"

export const Route = createFileRoute("/system/general")({
  component: System,
})

function System() {
  const { data, isError } = useQuery(systemQuery)

  // 断线时不继续展示上一次的“正常”。
  if (isError) return <ServiceDown />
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
