import type { Work } from "@/lib/organize"
import { cn } from "@/lib/utils"

/** 片名突出，年份淡一些。 */
export function WorkTitle({
  work,
  className,
}: {
  work: Pick<Work, "title" | "year">
  className?: string
}) {
  return (
    <h2
      className={cn(
        "text-lg leading-snug font-semibold wrap-break-word md:text-xl",
        className
      )}
    >
      {work.title}{" "}
      {work.year > 0 && (
        <span className="text-sm font-normal text-muted-foreground tabular-nums">
          {work.year}
        </span>
      )}
    </h2>
  )
}
