import { useState } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"

import { SubmitButton } from "@/components/file-dialogs"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { identifyError } from "@/lib/identify"
import { assignSubtitles, organizeKey, type Problem } from "@/lib/organize"

/** 给对不上的字幕指定视频。 */
export function SubtitleDialog({
  problem,
  onClose,
}: {
  problem: Problem
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const subtitles = problem.subtitles ?? []
  const [owners, setOwners] = useState<Record<number, number>>({})
  const choices = [
    ...problem.files.map(({ id, name }) => ({ value: id, label: name })),
    { value: 0, label: "不属于这些视频" },
  ]
  const save = useMutation({
    mutationFn: () =>
      assignSubtitles(subtitles.map(({ id }) => ({ id, videoId: owners[id] }))),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: organizeKey })
      onClose()
    },
  })

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100svh-2rem)] grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="truncate pr-8" title={problem.name}>
            {problem.name}
          </DialogTitle>
        </DialogHeader>
        <FieldGroup className="-mx-4 w-auto overflow-y-auto px-4 pb-1">
          {subtitles.map(({ id, name }) => (
            <Field key={id}>
              <FieldLabel htmlFor={`subtitle-${id}`} className="wrap-anywhere">
                {name}
              </FieldLabel>
              <Select
                items={choices}
                value={owners[id] ?? null}
                onValueChange={(video) =>
                  video !== null && setOwners({ ...owners, [id]: video })
                }
              >
                <SelectTrigger
                  id={`subtitle-${id}`}
                  className="w-full max-xl:h-11!"
                >
                  <SelectValue placeholder="选择视频" />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {choices.map(({ value, label }) => (
                      <SelectItem
                        key={value}
                        value={value}
                        className="wrap-anywhere max-xl:min-h-11"
                      >
                        {label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
          ))}
        </FieldGroup>
        <DialogFooter className="items-center">
          {save.error && (
            <FieldError className="sm:mr-auto">
              {identifyError(save.error)}
            </FieldError>
          )}
          <SubmitButton
            className="max-xl:h-11 max-sm:w-full"
            mutation={save}
            disabled={subtitles.some(({ id }) => owners[id] === undefined)}
            onClick={() => save.mutate()}
          >
            保存
          </SubmitButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
