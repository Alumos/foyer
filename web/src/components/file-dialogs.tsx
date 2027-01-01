import {
  useState,
  type ComponentProps,
  type FormEvent,
  type ReactNode,
} from "react"
import {
  useInfiniteQuery,
  useMutation,
  type UseMutationResult,
} from "@tanstack/react-query"
import { FolderIcon } from "lucide-react"

import { FolderPath } from "@/components/folder-path"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Field, FieldError } from "@/components/ui/field"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  InputGroupText,
} from "@/components/ui/input-group"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { changeFiles, fileError, filesQuery, type DriveFile } from "@/lib/files"
import { splitName } from "@/lib/format"

type DialogProps = { account: number; onClose: () => void; onDone: () => void }

function SubmitButton({
  mutation,
  children,
  ...props
}: {
  mutation: UseMutationResult<void, Error, string>
  children: ReactNode
} & ComponentProps<typeof Button>) {
  return (
    <Button
      className="max-xl:h-11"
      {...props}
      disabled={props.disabled || mutation.isPending}
    >
      {mutation.isPending && <Spinner data-icon="inline-start" />}
      {children}
    </Button>
  )
}

/** 没有 file 时是新建文件夹。 */
export function NameDialog({
  account,
  dir,
  file,
  onClose,
  onDone,
}: DialogProps & { dir: string; file?: DriveFile }) {
  const [base, extension] = file ? splitName(file) : ["", ""]
  const save = useMutation({
    mutationFn: (name: string) =>
      file
        ? changeFiles(account, "rename", { ids: [file.id], name })
        : changeFiles(account, "folder", { parent: dir, name }),
    onSuccess: onDone,
  })
  const title = file ? "重命名" : "新建文件夹"

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const name = String(new FormData(event.currentTarget).get("name")).trim()
    if (name === base) onClose()
    else if (name && !save.isPending) save.mutate(name + extension)
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
          </DialogHeader>
          <Field data-invalid={save.isError}>
            <InputGroup className="max-xl:h-11">
              <InputGroupInput
                name="name"
                aria-label="名称"
                aria-invalid={save.isError}
                defaultValue={base}
                maxLength={255 - extension.length}
                autoComplete="off"
                spellCheck={false}
                autoFocus
                required
                onFocus={(event) => event.currentTarget.select()}
                onChange={() => save.isError && save.reset()}
              />
              {extension && (
                <InputGroupAddon align="inline-end">
                  <InputGroupText>{extension}</InputGroupText>
                </InputGroupAddon>
              )}
            </InputGroup>
            <FieldError>{save.error && fileError(save.error)}</FieldError>
          </Field>
          <DialogFooter>
            <SubmitButton type="submit" mutation={save}>
              {file ? "保存" : "新建"}
            </SubmitButton>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export function MoveDialog({
  account,
  dir,
  files,
  onClose,
  onDone,
}: DialogProps & { dir: string; files: DriveFile[] }) {
  const [target, setTarget] = useState(dir)
  const list = useInfiniteQuery(filesQuery(account, target))
  const move = useMutation({
    mutationFn: (parent: string) =>
      changeFiles(account, "move", { ids: files.map(({ id }) => id), parent }),
    onSuccess: onDone,
  })
  const moving = new Set(files.map(({ id }) => id))
  // 不能移进正在移动的文件夹。
  const folders = list.data?.pages
    .flatMap((page) => page.files)
    .filter((file) => file.dir && !moving.has(file.id))
  const error = move.error ?? list.error

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>移动 {files.length} 项到</DialogTitle>
        </DialogHeader>
        <FolderPath
          path={list.data?.pages[0].path ?? []}
          onOpen={(id) => setTarget(id)}
        />
        <div className="flex h-72 flex-col overflow-y-auto rounded-lg border p-1">
          {!folders
            ? !list.isError && <Skeleton className="h-9 w-full" />
            : folders.map(({ id, name }) => (
                <Button
                  key={id}
                  variant="ghost"
                  className="h-9 shrink-0 justify-start max-xl:h-11"
                  onClick={() => setTarget(id)}
                >
                  <FolderIcon data-icon="inline-start" />
                  <span className="truncate">{name}</span>
                </Button>
              ))}
          {/* 目录排在文件前面，最后一项还是目录时后面可能还有。 */}
          {list.hasNextPage && list.data?.pages.at(-1)?.files.at(-1)?.dir && (
            <Button
              variant="ghost"
              className="h-9 shrink-0 max-xl:h-11"
              disabled={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              更多
            </Button>
          )}
        </div>
        {error && <FieldError>{fileError(error)}</FieldError>}
        <DialogFooter>
          <SubmitButton
            mutation={move}
            disabled={target === dir || !list.data}
            onClick={() => move.mutate(target)}
          >
            移到这里
          </SubmitButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function DeleteDialog({
  account,
  files,
  onClose,
  onDone,
}: DialogProps & { files: DriveFile[] }) {
  const remove = useMutation({
    mutationFn: () =>
      changeFiles(account, "delete", { ids: files.map(({ id }) => id) }),
    onSuccess: onDone,
  })

  return (
    <AlertDialog open onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="break-all">
            删除
            {files.length === 1 ? ` ${files[0].name}` : ` ${files.length} 项`}？
          </AlertDialogTitle>
          <AlertDialogDescription>
            {remove.error
              ? fileError(remove.error)
              : "会移到 115 回收站，可以在 115 里恢复。"}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel className="max-xl:h-11">取消</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            className="max-xl:h-11"
            disabled={remove.isPending}
            onClick={() => remove.mutate()}
          >
            {remove.isPending && <Spinner data-icon="inline-start" />}
            删除
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
