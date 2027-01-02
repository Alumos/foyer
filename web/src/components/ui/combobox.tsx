import { Combobox as ComboboxPrimitive } from "@base-ui/react/combobox"
import { CheckIcon, ChevronsUpDownIcon } from "lucide-react"

import { Input } from "@/components/ui/input"
import { cn } from "@/lib/utils"

/** 可以输入文字筛选的单选列表。 */
function Combobox({
  items,
  value,
  onValueChange,
  empty,
  className,
  ...props
}: {
  items: string[]
  value: string
  onValueChange: (value: string) => void
  empty: string
} & Omit<React.ComponentProps<typeof Input>, "value" | "onChange">) {
  return (
    <ComboboxPrimitive.Root
      items={items}
      value={value || null}
      onValueChange={(next: string | null) => onValueChange(next ?? "")}
    >
      <div className="relative flex-1">
        <ComboboxPrimitive.Input
          render={<Input className={cn("pr-9", className)} {...props} />}
        />
        <ComboboxPrimitive.Trigger
          aria-label="展开列表"
          className="absolute inset-y-0 right-0 flex w-9 items-center justify-center text-muted-foreground max-xl:w-11"
        >
          <ChevronsUpDownIcon className="size-4" />
        </ComboboxPrimitive.Trigger>
      </div>
      <ComboboxPrimitive.Portal>
        <ComboboxPrimitive.Positioner sideOffset={4} className="isolate z-50">
          <ComboboxPrimitive.Popup className="max-h-[min(20rem,var(--available-height))] w-(--anchor-width) overflow-y-auto rounded-lg bg-popover p-1 text-sm text-popover-foreground shadow-md ring-1 ring-foreground/10">
            <ComboboxPrimitive.Empty className="px-2 py-1.5 text-muted-foreground empty:hidden">
              {empty}
            </ComboboxPrimitive.Empty>
            <ComboboxPrimitive.List>
              {(item: string) => (
                <ComboboxPrimitive.Item
                  key={item}
                  value={item}
                  className="flex cursor-default items-center gap-2 rounded-md px-2 py-1.5 outline-none select-none data-highlighted:bg-accent data-highlighted:text-accent-foreground max-xl:min-h-11"
                >
                  <span className="min-w-0 flex-1 break-all">{item}</span>
                  <ComboboxPrimitive.ItemIndicator>
                    <CheckIcon className="size-4" />
                  </ComboboxPrimitive.ItemIndicator>
                </ComboboxPrimitive.Item>
              )}
            </ComboboxPrimitive.List>
          </ComboboxPrimitive.Popup>
        </ComboboxPrimitive.Positioner>
      </ComboboxPrimitive.Portal>
    </ComboboxPrimitive.Root>
  )
}

export { Combobox }
