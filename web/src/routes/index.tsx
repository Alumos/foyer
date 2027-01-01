import { useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"

import { ServiceDown } from "@/components/service-down"
import {
  Card,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import { systemQuery } from "@/lib/system"

export const Route = createFileRoute("/")({ component: Home })

function Home() {
  const { data, isError } = useQuery(systemQuery)

  // 断线时不继续展示上一次的“正常”。
  if (isError) return <ServiceDown />

  return (
    <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 3xl:grid-cols-4">
      <StatusCard label="数据库" ok={data?.database} />
      <StatusCard label="任务队列" ok={data?.queue} />
      <StatCard label="版本" value={data?.version} />
    </div>
  )
}

function StatusCard({ label, ok }: { label: string; ok?: boolean }) {
  return (
    <StatCard
      label={label}
      value={ok === undefined ? undefined : ok ? "正常" : "异常"}
      bad={ok === false}
    />
  )
}

function StatCard({
  label,
  value,
  bad = false,
}: {
  label: string
  value?: string
  bad?: boolean
}) {
  return (
    <Card>
      <CardHeader>
        <CardDescription>{label}</CardDescription>
        {value === undefined ? (
          <Skeleton className="h-8 w-20" />
        ) : (
          <CardTitle
            className={
              bad ? "truncate text-2xl text-destructive" : "truncate text-2xl"
            }
          >
            {value}
          </CardTitle>
        )}
      </CardHeader>
    </Card>
  )
}
