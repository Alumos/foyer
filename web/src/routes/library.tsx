import { createFileRoute } from "@tanstack/react-router"
import { LibraryIcon } from "lucide-react"

import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"

export const Route = createFileRoute("/library")({ component: Library })

function Library() {
  return (
    <Empty>
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <LibraryIcon />
        </EmptyMedia>
        <EmptyTitle>还没有影片</EmptyTitle>
      </EmptyHeader>
    </Empty>
  )
}
