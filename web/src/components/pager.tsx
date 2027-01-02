import { ChevronLeftIcon, ChevronRightIcon } from "lucide-react"

import { Button } from "@/components/ui/button"

/** 翻页，page 从 0 开始。只有一页时不显示。 */
export function Pager({
  page,
  total,
  size,
  onChange,
}: {
  page: number
  total: number
  size: number
  onChange: (page: number) => void
}) {
  const pages = Math.ceil(total / size)
  if (pages <= 1 && page === 0) return null

  return (
    <nav
      aria-label="翻页"
      className="flex items-center justify-center gap-2 tabular-nums"
    >
      <Button
        variant="outline"
        size="icon"
        className="max-xl:size-11"
        aria-label="上一页"
        disabled={page === 0}
        onClick={() => onChange(page - 1)}
      >
        <ChevronLeftIcon />
      </Button>
      <span className="min-w-16 text-center">
        {page + 1} / {Math.max(pages, 1)}
      </span>
      <Button
        variant="outline"
        size="icon"
        className="max-xl:size-11"
        aria-label="下一页"
        disabled={page + 1 >= pages}
        onClick={() => onChange(page + 1)}
      >
        <ChevronRightIcon />
      </Button>
    </nav>
  )
}
