import type { ReactNode } from "react"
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
import { GripVerticalIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

type Entry = { id: number; name: string }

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

/** 可以拖动排序的列表。 */
export function SortableList<T extends Entry>({
  items,
  onSort,
  children,
}: {
  items: T[]
  onSort: (next: T[]) => void
  children: (item: T) => ReactNode
}) {
  const sensors = useSensors(
    useSensor(PointerSensor),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    })
  )

  function drop({ active, over }: DragEndEvent) {
    if (!over || active.id === over.id) return
    const index = (id: unknown) => items.findIndex((item) => item.id === id)
    onSort(arrayMove(items, index(active.id), index(over.id)))
  }

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={closestCenter}
      modifiers={[restrictToVerticalAxis, restrictToParentElement]}
      accessibility={{ announcements, screenReaderInstructions }}
      onDragEnd={drop}
    >
      <SortableContext items={items} strategy={verticalListSortingStrategy}>
        <ul className="flex flex-col divide-y">
          {items.map((item) => (
            <SortableRow key={item.id} {...item}>
              {children(item)}
            </SortableRow>
          ))}
        </ul>
      </SortableContext>
    </DndContext>
  )
}

function SortableRow({ id, name, children }: Entry & { children: ReactNode }) {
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
      {children}
    </li>
  )
}
