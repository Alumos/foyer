import { useState, type FormEvent } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"

import { SubmitButton } from "@/components/file-dialogs"
import { ServiceDown } from "@/components/service-down"
import {
  Card,
  CardContent,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Switch } from "@/components/ui/switch"
import {
  identifyError,
  proxyQuery,
  saveProxy,
  type Proxy,
} from "@/lib/identify"

export const Route = createFileRoute("/system/network")({ component: Network })

function Network() {
  const { data, isError } = useQuery({
    ...proxyQuery,
    refetchOnWindowFocus: false,
  })
  if (isError) return <ServiceDown />
  if (!data) return <Skeleton className="h-64 max-w-2xl rounded-xl" />
  return <ProxyCard saved={data} />
}

function ProxyCard({ saved }: { saved: Proxy }) {
  const queryClient = useQueryClient()
  const [proxy, setProxy] = useState(saved)
  const save = useMutation({
    mutationFn: () => saveProxy({ ...proxy, url: proxy.url.trim() }),
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: proxyQuery.queryKey }),
  })

  function change(part: Partial<Proxy>) {
    setProxy({ ...proxy, ...part })
    if (!save.isIdle) save.reset()
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    if (!save.isPending) save.mutate()
  }

  return (
    <form className="max-w-2xl" onSubmit={submit}>
      <Card>
        <CardHeader>
          <CardTitle>代理</CardTitle>
        </CardHeader>
        <CardContent>
          <FieldGroup>
            <Field data-invalid={save.isError}>
              <FieldLabel htmlFor="proxy-url">地址</FieldLabel>
              <Input
                id="proxy-url"
                className="max-xl:h-11"
                value={proxy.url}
                placeholder="http:// 或 socks5://"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={save.isError}
                onChange={(event) => change({ url: event.target.value })}
              />
              <FieldError>{save.error && identifyError(save.error)}</FieldError>
            </Field>
            <Field orientation="horizontal">
              <FieldLabel htmlFor="proxy-tmdb">TMDb</FieldLabel>
              <Switch
                id="proxy-tmdb"
                checked={proxy.tmdb}
                onCheckedChange={(tmdb) => change({ tmdb })}
              />
            </Field>
            <Field orientation="horizontal">
              <FieldLabel htmlFor="proxy-ai">AI</FieldLabel>
              <Switch
                id="proxy-ai"
                checked={proxy.ai}
                onCheckedChange={(ai) => change({ ai })}
              />
            </Field>
          </FieldGroup>
        </CardContent>
        <CardFooter className="justify-end gap-3">
          <span role="status" className="text-sm text-muted-foreground">
            {save.isSuccess && "已保存"}
          </span>
          <SubmitButton type="submit" mutation={save}>
            保存
          </SubmitButton>
        </CardFooter>
      </Card>
    </form>
  )
}
