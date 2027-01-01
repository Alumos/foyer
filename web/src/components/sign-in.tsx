import { useEffect, useState, type FormEvent } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { EyeIcon, EyeOffIcon } from "lucide-react"

import { FoyerMark } from "@/components/foyer-mark"
import { Button } from "@/components/ui/button"
import { Field, FieldError, FieldGroup } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group"
import { Spinner } from "@/components/ui/spinner"
import { api, ApiError } from "@/lib/api"
import { sessionQuery, type User } from "@/lib/session"

const modes = {
  setup: { path: "/api/setup", action: "创建管理员" },
  login: { path: "/api/session", action: "登录" },
}

const messages: Record<string, string> = {
  bad_credentials: "账号或密码不正确",
  invalid_name: "账号不能为空，最多 64 个字",
  invalid_password: "密码至少 8 位",
}

export function SignIn({ mode }: { mode: keyof typeof modes }) {
  const { path, action } = modes[mode]
  const queryClient = useQueryClient()
  const [visible, setVisible] = useState(false)
  const [wait, setWait] = useState(0)

  useEffect(() => {
    if (wait <= 0) return
    const timer = setTimeout(() => setWait(wait - 1), 1000)
    return () => clearTimeout(timer)
  }, [wait])

  const signIn = useMutation({
    mutationFn: (body: object) => api<User>("POST", path, body),
    onSuccess(user) {
      // 换人登录时不能看到上一个人的数据。
      queryClient.removeQueries({
        predicate: ({ queryKey }) => queryKey[0] !== sessionQuery.queryKey[0],
      })
      queryClient.setQueryData(sessionQuery.queryKey, { status: "in", user })
    },
    onError(error) {
      if (!(error instanceof ApiError)) return
      if (error.code === "too_many_attempts") setWait(error.retryAfter)
      // 管理员已在别处创建，重新查询后会换成登录。
      if (error.code === "setup_done") {
        void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey })
      }
    },
  })

  const code = signIn.error instanceof ApiError ? signIn.error.code : ""
  const limited = code === "too_many_attempts"
  const badName = code === "bad_credentials" || code === "invalid_name"
  const badPassword = code === "bad_credentials" || code === "invalid_password"

  let message = ""
  if (wait > 0) message = `尝试过多，${wait} 秒后再试`
  else if (signIn.isError && !limited && code !== "setup_done")
    message = messages[code] ?? "连不上 Foyer 服务"

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (signIn.isPending || wait > 0) return
    signIn.mutate(Object.fromEntries(new FormData(event.currentTarget)))
  }

  return (
    <main className="flex min-h-svh items-center justify-center p-6">
      <form
        className="flex w-full max-w-72 flex-col items-center gap-8"
        onSubmit={submit}
        onChange={() => signIn.isError && signIn.reset()}
      >
        <h1 className="sr-only">{action}</h1>
        <div className="*:h-10">
          <FoyerMark />
        </div>
        <FieldGroup className="gap-3">
          <Field data-invalid={badName}>
            <Input
              name="name"
              aria-label="账号"
              placeholder="账号"
              autoComplete="username"
              autoCapitalize="none"
              spellCheck={false}
              autoFocus
              required
              aria-invalid={badName}
              className="h-10 px-3 text-foreground max-xl:h-11"
            />
          </Field>
          <Field data-invalid={badPassword}>
            <InputGroup className="h-10 max-xl:h-11">
              <InputGroupInput
                name="password"
                type={visible ? "text" : "password"}
                aria-label="密码"
                placeholder="密码"
                autoComplete={
                  mode === "setup" ? "new-password" : "current-password"
                }
                maxLength={mode === "setup" ? 256 : undefined}
                required
                aria-invalid={badPassword}
                className="px-3 text-foreground"
              />
              <InputGroupAddon align="inline-end">
                <InputGroupButton
                  size="icon-sm"
                  aria-label={visible ? "隐藏密码" : "显示密码"}
                  className="max-xl:size-11"
                  onClick={() => setVisible(!visible)}
                >
                  {visible ? <EyeOffIcon /> : <EyeIcon />}
                </InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
          </Field>
          {/* 倒计时每秒变化，用 timer 避免读屏反复播报。 */}
          <FieldError role={wait > 0 ? "timer" : "alert"}>{message}</FieldError>
          <Button
            type="submit"
            className="mt-1 h-10 max-xl:h-11"
            disabled={signIn.isPending || wait > 0}
          >
            {signIn.isPending && <Spinner data-icon="inline-start" />}
            {action}
          </Button>
        </FieldGroup>
      </form>
    </main>
  )
}
