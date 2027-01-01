import { createFileRoute } from "@tanstack/react-router"
import { ClapperboardIcon } from "lucide-react"

import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"

export const Route = createFileRoute("/")({ component: Library })

function Library() {
  return (
    <Empty>
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <ClapperboardIcon />
        </EmptyMedia>
        <EmptyTitle>还没有影片</EmptyTitle>
      </EmptyHeader>
    </Empty>
  )
}
