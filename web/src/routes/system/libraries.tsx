import { useState, type FormEvent } from "react"
import {
  closestCenter,
  DndContext,
  KeyboardSensor,
  PointerSensor,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core"
import {
  restrictToParentElement,
  restrictToVerticalAxis,
} from "@dnd-kit/modifiers"
import {
  arrayMove,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable"
import { CSS } from "@dnd-kit/utilities"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { GripVerticalIcon, PencilIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { ServiceDown } from "@/components/service-down"
import { Alert, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Field, FieldError } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Switch } from "@/components/ui/switch"
import {
  librariesQuery,
  mediaError,
  sortLibraries,
  updateLibrary,
  type Library,
} from "@/lib/media"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/system/libraries")({
  component: Libraries,
})

function Libraries() {
  const queryClient = useQueryClient()
  const { data: libraries, isError } = useQuery(librariesQuery)
  const [renaming, setRenaming] = useState<Library>()
  const { queryKey } = librariesQuery

  // 先改界面再保存，失败时以服务端为准。
  const save = useMutation({
    mutationFn: ({ run }: { next: Library[]; run: () => Promise<void> }) =>
      run(),
    onMutate: async ({ next }) => {
      await queryClient.cancelQueries({ queryKey })
      queryClient.setQueryData(queryKey, next)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey }),
  })

  const sensors = useSensors(
    useSensor(PointerSensor),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    })
  )

  if (isError) return <ServiceDown />
  if (!libraries) return <Skeleton className="h-96 max-w-2xl rounded-xl" />

  function drop({ active, over }: DragEndEvent) {
    if (!libraries || !over || active.id === over.id) return
    const index = (id: unknown) => libraries.findIndex((l) => l.id === id)
    const next = arrayMove(libraries, index(active.id), index(over.id))
    save.mutate({ next, run: () => sortLibraries(next.map(({ id }) => id)) })
  }

  function toggle(library: Library, enabled: boolean) {
    save.mutate({
      next: libraries!.map((l) =>
        l.id === library.id ? { ...l, enabled } : l
      ),
      run: () => updateLibrary(library.id, { enabled }),
    })
  }

  return (
    <div className="flex max-w-2xl flex-col gap-4">
      {save.error && (
        <Alert variant="destructive">
          <AlertTitle>{mediaError(save.error)}</AlertTitle>
        </Alert>
      )}
      <Card className="py-1">
        <CardContent className="px-2">
          <DndContext
            sensors={sensors}
            collisionDetection={closestCenter}
            modifiers={[restrictToVerticalAxis, restrictToParentElement]}
            accessibility={{ announcements, screenReaderInstructions }}
            onDragEnd={drop}
          >
            <SortableContext
              items={libraries}
              strategy={verticalListSortingStrategy}
            >
              <ul className="flex flex-col divide-y">
                {libraries.map((library) => (
                  <LibraryRow
                    key={library.id}
                    library={library}
                    onRename={() => setRenaming(library)}
                    onToggle={(enabled) => toggle(library, enabled)}
                  />
                ))}
              </ul>
            </SortableContext>
          </DndContext>
        </CardContent>
      </Card>
      {renaming && (
        <RenameDialog
          library={renaming}
          onClose={() => setRenaming(undefined)}
        />
      )}
    </div>
  )
}

// dnd-kit 默认用英文播报。
const screenReaderInstructions = {
  draggable: "按空格键拿起，用上下方向键移动，再按空格键放下，按 Esc 取消。",
}
const announcements = {
  onDragStart: () => "已拿起",
  onDragOver: () => undefined,
  onDragEnd: () => "已放下",
  onDragCancel: () => "已取消",
}

function LibraryRow({
  library,
  onRename,
  onToggle,
}: {
  library: Library
  onRename: () => void
  onToggle: (enabled: boolean) => void
}) {
  const { id, name, kind, enabled, fallback } = library
  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id })

  return (
    <li
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        "flex items-center gap-2 bg-card py-1.5",
        isDragging && "relative z-10 shadow-md"
      )}
    >
      <Button
        ref={setActivatorNodeRef}
        variant="ghost"
        size="icon-sm"
        className="cursor-grab touch-none text-muted-foreground max-xl:size-11"
        {...attributes}
        {...listeners}
        aria-label={`移动${name}`}
      >
        <GripVerticalIcon />
      </Button>
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          !enabled && "text-muted-foreground"
        )}
      >
        {name}
      </span>
      <Badge variant="secondary">{kind === "movie" ? "电影" : "剧集"}</Badge>
      <Button
        variant="ghost"
        size="icon-sm"
        className="max-xl:size-11"
        aria-label={`给${name}改名`}
        onClick={onRename}
      >
        <PencilIcon />
      </Button>
      <Switch
        className="mr-2"
        aria-label={`使用${name}`}
        checked={enabled}
        disabled={fallback}
        onCheckedChange={onToggle}
      />
    </li>
  )
}

function RenameDialog({
  library,
  onClose,
}: {
  library: Library
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const save = useMutation({
    mutationFn: (name: string) => updateLibrary(library.id, { name }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: librariesQuery.queryKey })
      onClose()
    },
  })

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const name = String(new FormData(event.currentTarget).get("name")).trim()
    if (name === library.name) onClose()
    else if (name && !save.isPending) save.mutate(name)
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>重命名</DialogTitle>
          </DialogHeader>
          <Field data-invalid={save.isError}>
            <Input
              name="name"
              aria-label="名称"
              aria-invalid={save.isError}
              className="max-xl:h-11"
              defaultValue={library.name}
              maxLength={50}
              autoComplete="off"
              autoFocus
              required
              onFocus={(event) => event.currentTarget.select()}
              onChange={() => save.isError && save.reset()}
            />
            <FieldError>{save.error && mediaError(save.error)}</FieldError>
          </Field>
          <DialogFooter>
            <SubmitButton type="submit" mutation={save}>
              保存
            </SubmitButton>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
