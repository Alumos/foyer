import { useState, type FormEvent } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { PencilIcon, PlusIcon } from "lucide-react"

import { SubmitButton } from "@/components/file-dialogs"
import { ServiceDown } from "@/components/service-down"
import { SortableList } from "@/components/sortable-list"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Combobox } from "@/components/ui/combobox"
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
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import {
  checkTmdb,
  fetchModels,
  identifyError,
  providersQuery,
  removeProvider,
  saveProvider,
  saveTmdbKey,
  sortProviders,
  tmdbQuery,
  type Provider,
} from "@/lib/identify"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/system/identify")({
  component: Identify,
})

function Identify() {
  const tmdb = useQuery(tmdbQuery)
  const providers = useQuery(providersQuery)

  if (tmdb.isError || providers.isError) return <ServiceDown />
  if (!tmdb.data || !providers.data) {
    return <Skeleton className="h-96 max-w-2xl rounded-xl" />
  }
  return (
    <div className="flex max-w-2xl flex-col gap-4">
      <TmdbCard saved={tmdb.data.saved} />
      <AiCard providers={providers.data} />
    </div>
  )
}

function TmdbCard({ saved }: { saved: boolean }) {
  const queryClient = useQueryClient()
  const [key, setKey] = useState("")
  // 保存后顺便核对，填错了当场就能看到。
  const save = useMutation({
    mutationFn: async () => {
      if (key.trim()) {
        await saveTmdbKey(key.trim())
        setKey("")
        await queryClient.invalidateQueries({ queryKey: tmdbQuery.queryKey })
      }
      await checkTmdb()
    },
  })

  function submit(event: FormEvent) {
    event.preventDefault()
    if (!save.isPending) save.mutate()
  }

  return (
    <form onSubmit={submit}>
      <Card>
        <CardHeader>
          <CardTitle>TMDb</CardTitle>
        </CardHeader>
        <CardContent>
          <Field data-invalid={save.isError}>
            <FieldLabel htmlFor="tmdb-key">密钥</FieldLabel>
            <Input
              id="tmdb-key"
              type="password"
              className="max-xl:h-11"
              value={key}
              placeholder={saved ? "已保存" : undefined}
              autoComplete="off"
              aria-invalid={save.isError}
              onChange={(event) => {
                setKey(event.target.value)
                if (!save.isIdle) save.reset()
              }}
            />
            <FieldError>{save.error && identifyError(save.error)}</FieldError>
          </Field>
        </CardContent>
        <CardFooter className="justify-end gap-3">
          <span role="status" className="text-sm text-muted-foreground">
            {save.isSuccess && "连接正常"}
          </span>
          <SubmitButton
            type="submit"
            variant={key.trim() ? "default" : "outline"}
            mutation={save}
            disabled={!saved && !key.trim()}
          >
            {key.trim() || !saved ? "保存" : "测试"}
          </SubmitButton>
        </CardFooter>
      </Card>
    </form>
  )
}

const blank: Provider = {
  id: 0,
  name: "",
  baseUrl: "",
  model: "",
  enabled: true,
}

function AiCard({ providers }: { providers: Provider[] }) {
  const queryClient = useQueryClient()
  const [editing, setEditing] = useState<Provider>()
  const { queryKey } = providersQuery

  // 先改界面再保存，失败时以服务端为准。
  const save = useMutation({
    mutationFn: ({ run }: { next: Provider[]; run: () => Promise<void> }) =>
      run(),
    onMutate: async ({ next }) => {
      await queryClient.cancelQueries({ queryKey })
      queryClient.setQueryData(queryKey, next)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey }),
  })
  const primary = providers.find(({ enabled }) => enabled)?.id

  return (
    <Card>
      <CardHeader>
        <CardTitle>AI</CardTitle>
        <CardAction>
          <Button
            variant="outline"
            className="max-xl:h-11"
            onClick={() => setEditing(blank)}
          >
            <PlusIcon data-icon="inline-start" />
            添加服务商
          </Button>
        </CardAction>
      </CardHeader>
      {providers.length > 0 && (
        <CardContent className="px-2">
          <SortableList
            items={providers}
            onSort={(next) =>
              save.mutate({
                next,
                run: () => sortProviders(next.map(({ id }) => id)),
              })
            }
          >
            {(provider) => (
              <>
                <div
                  className={cn(
                    "min-w-0 flex-1",
                    !provider.enabled && "text-muted-foreground"
                  )}
                >
                  <div className="truncate">{provider.name}</div>
                  <div className="truncate text-muted-foreground">
                    {provider.model}
                  </div>
                </div>
                {provider.enabled && (
                  <Badge variant="secondary">
                    {provider.id === primary ? "主用" : "备用"}
                  </Badge>
                )}
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="max-xl:size-11"
                  aria-label={`编辑${provider.name}`}
                  onClick={() => setEditing(provider)}
                >
                  <PencilIcon />
                </Button>
                <Switch
                  className="mr-2"
                  aria-label={`使用${provider.name}`}
                  checked={provider.enabled}
                  onCheckedChange={(enabled) =>
                    save.mutate({
                      next: providers.map((p) =>
                        p.id === provider.id ? { ...p, enabled } : p
                      ),
                      run: () =>
                        saveProvider({ ...provider, enabled, key: "" }),
                    })
                  }
                />
              </>
            )}
          </SortableList>
          {save.error && (
            <FieldError className="px-2 pt-2">
              {identifyError(save.error)}
            </FieldError>
          )}
        </CardContent>
      )}
      {editing && (
        <ProviderDialog
          provider={editing}
          onClose={() => setEditing(undefined)}
        />
      )}
    </Card>
  )
}

function ProviderDialog({
  provider,
  onClose,
}: {
  provider: Provider
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState({ ...provider, key: "" })
  const [removing, setRemoving] = useState(false)
  const done = async () => {
    await queryClient.invalidateQueries({ queryKey: providersQuery.queryKey })
    onClose()
  }
  const save = useMutation({
    mutationFn: () => saveProvider(draft),
    onSuccess: done,
  })
  const remove = useMutation({
    mutationFn: () => removeProvider(provider.id),
    onSuccess: done,
  })
  const models = useMutation({ mutationFn: () => fetchModels(draft) })
  const failed = models.error ?? save.error ?? remove.error

  function change(part: Partial<typeof draft>) {
    setDraft({ ...draft, ...part })
    if (save.isError) save.reset()
    // 换了地址或密钥，原来的模型列表就不作数了。
    if ("baseUrl" in part || "key" in part) models.reset()
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    if (!save.isPending) save.mutate()
  }

  const text = (name: "name" | "baseUrl" | "key") => ({
    id: `provider-${name}`,
    className: "max-xl:h-11",
    value: draft[name],
    autoComplete: "off",
    spellCheck: false,
    onChange: (event: React.ChangeEvent<HTMLInputElement>) =>
      change({ [name]: event.target.value }),
  })

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] sm:max-w-md">
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle className="truncate pr-8">
              {provider.id === 0 ? "添加服务商" : provider.name}
            </DialogTitle>
          </DialogHeader>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="provider-name">名称</FieldLabel>
              <Input {...text("name")} maxLength={100} required autoFocus />
            </Field>
            <Field>
              <FieldLabel htmlFor="provider-baseUrl">接口地址</FieldLabel>
              <Input
                {...text("baseUrl")}
                type="url"
                placeholder="https://…/v1"
                required
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="provider-key">密钥</FieldLabel>
              <Input
                {...text("key")}
                type="password"
                placeholder={provider.id === 0 ? undefined : "已保存"}
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="provider-model">模型</FieldLabel>
              <div className="flex gap-2">
                <Combobox
                  id="provider-model"
                  className="max-xl:h-11"
                  items={models.data ?? (draft.model ? [draft.model] : [])}
                  value={draft.model}
                  empty={models.data ? "没有这个模型" : "先获取模型"}
                  onValueChange={(model) => change({ model })}
                />
                <Button
                  variant="outline"
                  className="max-xl:h-11"
                  disabled={!draft.baseUrl.trim() || models.isPending}
                  onClick={() => models.mutate()}
                >
                  {models.isPending && <Spinner data-icon="inline-start" />}
                  获取模型
                </Button>
              </div>
              <FieldError>{failed && identifyError(failed)}</FieldError>
            </Field>
          </FieldGroup>
          <DialogFooter>
            {provider.id !== 0 && (
              <Button
                variant="destructive"
                className="max-xl:h-11 sm:mr-auto"
                onClick={() => setRemoving(true)}
              >
                删除
              </Button>
            )}
            <SubmitButton type="submit" mutation={save} disabled={!draft.model}>
              保存
            </SubmitButton>
          </DialogFooter>
        </form>
      </DialogContent>
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除 {provider.name}？</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="max-xl:h-11">取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              className="max-xl:h-11"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Dialog>
  )
}
