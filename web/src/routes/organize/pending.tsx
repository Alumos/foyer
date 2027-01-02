import { useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { ListChecksIcon } from "lucide-react"

import { MatchDialog } from "@/components/match-dialog"
import { ServiceDown } from "@/components/service-down"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Skeleton } from "@/components/ui/skeleton"
import {
  pendingQuery,
  pendingReason,
  type Pending as PendingItem,
} from "@/lib/identify"

export const Route = createFileRoute("/organize/pending")({
  component: Pending,
})

function Pending() {
  const { data: pending, isError } = useQuery(pendingQuery)
  const [matching, setMatching] = useState<PendingItem>()

  if (isError) return <ServiceDown />
  if (!pending) return <Skeleton className="h-64 rounded-xl" />
  if (pending.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <ListChecksIcon />
          </EmptyMedia>
          <EmptyTitle>没有待处理的文件</EmptyTitle>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <>
      <Card className="py-1">
        <CardContent>
          <ul className="flex flex-col divide-y">
            {pending.map((item) => (
              <li
                key={item.files[0].id}
                className="flex items-center gap-3 py-3"
              >
                <div className="min-w-0 flex-1">
                  <div className="truncate" title={item.name}>
                    {item.name}
                  </div>
                  <div className="truncate text-muted-foreground">
                    {[
                      // 一个文件夹里有几部作品时，靠片名区分。
                      pending.some(
                        (other) =>
                          other !== item &&
                          other.name === item.name &&
                          other.accountId === item.accountId
                      ) && item.label,
                      pendingReason(item),
                      item.files.length > 1 && `${item.files.length} 个视频`,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </div>
                </div>
                <Button
                  variant="outline"
                  className="max-xl:h-11"
                  onClick={() => setMatching(item)}
                >
                  匹配
                </Button>
              </li>
            ))}
          </ul>
        </CardContent>
      </Card>
      {matching && (
        <MatchDialog item={matching} onClose={() => setMatching(undefined)} />
      )}
    </>
  )
}
