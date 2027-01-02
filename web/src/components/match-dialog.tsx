import { useState, type FormEvent } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { SearchIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { FieldError } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
  identifyError,
  matchPending,
  pendingQuery,
  searchWorks,
  type Candidate,
  type Kind,
  type Pending,
} from "@/lib/identify"
import { cn } from "@/lib/utils"

/** 先选作品，剧集再核对每个视频是第几季第几集。 */
export function MatchDialog({
  item,
  onClose,
}: {
  item: Pending
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const [kind, setKind] = useState<Kind>(
    item.candidates[0]?.kind ??
      (item.files.some(({ episode }) => episode !== null) ? "series" : "movie")
  )
  const [text, setText] = useState(item.label.replace(/ \(\d{4}\)$/, ""))
  // 有候选时先显示候选，用户搜索后才换成搜索结果。
  const [query, setQuery] = useState(item.candidates.length > 0 ? "" : text)
  const [picked, setPicked] = useState<Candidate>()
  // 没写季的多半是第一季。
  const [files, setFiles] = useState(() =>
    item.files.map((file) => ({ ...file, season: file.season ?? 1 }))
  )

  const search = useQuery({
    queryKey: ["tmdb-search", kind, query],
    queryFn: () => searchWorks(kind, query),
    enabled: query !== "",
    staleTime: 60_000,
    retry: false,
  })
  const works = query ? search.data : item.candidates
  const match = useMutation({
    mutationFn: () =>
      matchPending({ kind: picked!.kind, tmdbId: picked!.tmdbId, files }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: pendingQuery.queryKey })
      onClose()
    },
  })
  const numbering = picked?.kind === "series"

  function submit(event: FormEvent) {
    event.preventDefault()
    setPicked(undefined)
    setQuery(text.trim())
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] grid-cols-[minmax(0,1fr)] grid-rows-[auto_auto_minmax(0,1fr)_auto] sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="truncate pr-8" title={item.name}>
            {item.name}
          </DialogTitle>
        </DialogHeader>
        {numbering ? (
          <div className="flex items-center gap-3">
            <Work work={picked} />
            <Button
              variant="outline"
              className="max-xl:h-11"
              onClick={() => setPicked(undefined)}
            >
              更换
            </Button>
          </div>
        ) : (
          <form className="flex flex-wrap gap-2" onSubmit={submit}>
            <Tabs
              value={kind}
              onValueChange={(next: Kind) => {
                setKind(next)
                setPicked(undefined)
                setQuery(text.trim())
              }}
            >
              <TabsList className="max-xl:h-11!">
                <TabsTrigger value="movie">电影</TabsTrigger>
                <TabsTrigger value="series">剧集</TabsTrigger>
              </TabsList>
            </Tabs>
            <div className="flex min-w-48 flex-1 gap-2">
              <Input
                aria-label="片名"
                className="max-xl:h-11"
                value={text}
                onChange={(event) => setText(event.target.value)}
              />
              <Button
                type="submit"
                variant="outline"
                size="icon"
                className="max-xl:size-11"
                aria-label="搜索"
                disabled={!text.trim()}
              >
                <SearchIcon />
              </Button>
            </div>
          </form>
        )}
        <div className="-mx-4 min-h-48 overflow-y-auto px-4">
          {numbering ? (
            <Episodes files={files} onChange={setFiles} />
          ) : search.isError && query ? (
            <FieldError>{identifyError(search.error)}</FieldError>
          ) : !works ? (
            <Skeleton className="h-40" />
          ) : works.length === 0 ? (
            <p className="py-8 text-center text-muted-foreground">没有找到</p>
          ) : (
            <ul className="-mx-2 flex flex-col">
              {works.map((work) => (
                <li key={`${work.kind}-${work.tmdbId}`}>
                  <button
                    type="button"
                    aria-pressed={picked === work}
                    className={cn(
                      "flex w-full items-center gap-3 rounded-lg p-2 text-left outline-none hover:bg-accent focus-visible:ring-3 focus-visible:ring-ring/50",
                      picked === work && "bg-accent"
                    )}
                    onClick={() => setPicked(work)}
                  >
                    <Work work={work} />
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <DialogFooter className="items-center">
          {match.error && (
            <FieldError className="sm:mr-auto">
              {identifyError(match.error)}
            </FieldError>
          )}
          <SubmitButton
            className="max-xl:h-11 max-sm:w-full"
            mutation={match}
            disabled={
              !picked ||
              (numbering && files.some(({ episode }) => episode === null))
            }
            onClick={() => match.mutate()}
          >
            匹配
          </SubmitButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function Work({ work }: { work: Candidate }) {
  return (
    <span className="flex min-w-0 flex-1 items-center gap-3">
      <span className="h-16 w-11 shrink-0 overflow-hidden rounded-md bg-muted">
        {work.poster && (
          <img
            alt=""
            loading="lazy"
            className="size-full object-cover"
            src={`/api/tmdb/posters/${work.poster}`}
            onError={(event) => event.currentTarget.remove()}
          />
        )}
      </span>
      <span className="min-w-0">
        <span className="block truncate">{work.title}</span>
        <span className="block truncate text-muted-foreground">
          {[
            work.originalTitle !== work.title && work.originalTitle,
            work.year || undefined,
          ]
            .filter(Boolean)
            .join(" · ")}
        </span>
      </span>
    </span>
  )
}

type Numbered = Pending["files"][number] & { season: number }

function Episodes({
  files,
  onChange,
}: {
  files: Numbered[]
  onChange: (files: Numbered[]) => void
}) {
  function edit(id: number, part: Partial<Numbered>) {
    onChange(files.map((f) => (f.id === id ? { ...f, ...part } : f)))
  }
  const number = (value: string) =>
    /^\d{1,4}$/.test(value) ? Number(value) : null

  return (
    <div className="grid grid-cols-[minmax(0,1fr)_4rem_4rem] items-center gap-2 pb-1">
      <span />
      <span className="text-center text-muted-foreground">季</span>
      <span className="text-center text-muted-foreground">集</span>
      {files.map((file) => (
        <div key={file.id} className="contents">
          <span className="truncate" title={file.name}>
            {file.name}
          </span>
          <Input
            aria-label={`${file.name} 的季`}
            inputMode="numeric"
            className="text-center max-xl:h-11"
            value={file.season}
            onChange={({ target }) =>
              edit(file.id, { season: number(target.value) ?? 0 })
            }
          />
          <Input
            aria-label={`${file.name} 的集`}
            inputMode="numeric"
            className="text-center max-xl:h-11"
            value={file.episode ?? ""}
            onChange={({ target }) =>
              // 改了集数，原来认出的“到第几集”就不对了。
              edit(file.id, {
                episode: number(target.value),
                episodeEnd: null,
              })
            }
          />
        </div>
      ))}
    </div>
  )
}
