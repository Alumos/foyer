import { cn } from "@/lib/utils"

/** TMDb 海报，没有或读不到时留一块底色。 */
export function Poster({
  name,
  className,
}: {
  name: string
  className?: string
}) {
  return (
    <span
      className={cn(
        "block aspect-2/3 shrink-0 overflow-hidden rounded-md bg-muted",
        className
      )}
    >
      {name && (
        <img
          alt=""
          loading="lazy"
          className="size-full object-cover"
          src={`/api/tmdb/posters/${name}`}
          onError={(event) => event.currentTarget.remove()}
        />
      )}
    </span>
  )
}
