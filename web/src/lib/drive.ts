import { queryOptions } from "@tanstack/react-query"

import { api } from "@/lib/api"

export type DriveAccount = {
  id: number
  name: string
  app: string
  status: "ok" | "login_required" | "blocked"
  spaceTotal: number
  spaceUsed: number
}

export const accountsQuery = queryOptions({
  queryKey: ["drive-accounts"],
  queryFn: () => api<DriveAccount[]>("GET", "/api/drive/accounts"),
  refetchInterval: 30_000,
})

// 顺序和后端的 p115.Apps 一致，第一个是默认值。
export const driveApps: { value: string; label: string }[] = [
  { value: "wechatmini", label: "微信小程序" },
  { value: "alipaymini", label: "支付宝小程序" },
  { value: "tv", label: "电视" },
  { value: "qandroid", label: "115 管理" },
  { value: "android", label: "安卓" },
  { value: "ios", label: "苹果" },
  { value: "web", label: "网页" },
]

export function appLabel(app: string) {
  return driveApps.find(({ value }) => value === app)?.label ?? app
}

/** 发起一次扫码。服务端同一时间只保留一次，新的会取代旧的。 */
export function startLogin(app: string) {
  return api<{ id: string; image: string }>("POST", "/api/drive/logins", {
    app,
  })
}

export type LoginStatus =
  "waiting" | "scanned" | "done" | "expired" | "canceled" | "failed"

export function loginStatus(id: string) {
  return api<{ status: LoginStatus }>("GET", `/api/drive/logins/${id}`)
}

export function cancelLogin(id: string) {
  return api<void>("DELETE", `/api/drive/logins/${id}`)
}
