import { infiniteQueryOptions } from "@tanstack/react-query"

import { api, ApiError } from "@/lib/api"

export type DriveFile = {
  id: string
  name: string
  dir: boolean
  size: number
  modified?: string
}

export type Folder = { id: string; name: string }

type FilePage = { files: DriveFile[]; total: number; path: Folder[] }

export const rootDir = "0"

/** 一个目录的内容，目录在前。每次打开都要请求 115，所以半分钟内不重复读。 */
export function filesQuery(account: number, dir: string) {
  return infiniteQueryOptions({
    queryKey: ["drive-files", account, dir],
    queryFn: ({ pageParam }) =>
      api<FilePage>(
        "GET",
        `/api/drive/accounts/${account}/files?dir=${dir}&offset=${pageParam}`
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((sum, page) => sum + page.files.length, 0)
      return last.files.length > 0 && loaded < last.total ? loaded : undefined
    },
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
  })
}

type Change = { ids?: string[]; parent?: string; name?: string }

export function changeFiles(
  account: number,
  action: "folder" | "rename" | "move" | "delete",
  change: Change
) {
  return api<void>(
    "POST",
    `/api/drive/accounts/${account}/files/${action}`,
    change
  )
}

const messages: Record<string, string> = {
  not_found: "目录不存在",
  drive_login_required: "115 账号需要重新登录",
  drive_blocked: "115 暂时限制了请求，请稍后再试",
  drive_busy: "115 正在处理上一个操作，请稍后再试",
  drive_exists: "已经有同名的文件夹",
  drive_unavailable: "115 没有响应，请重试",
  invalid_change: '名称不能为空，也不能含有 " < > /',
}

export function fileError(error: Error) {
  return (
    (error instanceof ApiError && messages[error.code]) || "连不上 Foyer 服务"
  )
}
