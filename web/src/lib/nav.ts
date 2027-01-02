import {
  FolderSearchIcon,
  HardDriveIcon,
  HouseIcon,
  LibraryIcon,
  ListChecksIcon,
  SettingsIcon,
  type LucideIcon,
} from "lucide-react"

import type { FileRouteTypes } from "../routeTree.gen"

// 有 to 的是页面，有 children 的是分组，最多三级。
export type NavItem<To extends string = FileRouteTypes["to"]> = {
  label: string
  icon?: LucideIcon
} & (
  { to: To; children?: undefined } | { to?: undefined; children: NavItem<To>[] }
)

const home = { label: "首页", icon: HouseIcon, to: "/" } satisfies NavItem
const library = {
  label: "媒体库",
  icon: LibraryIcon,
  to: "/library",
} satisfies NavItem

export const nav: NavItem[] = [
  home,
  library,
  {
    label: "整理",
    icon: FolderSearchIcon,
    children: [
      { label: "整理影片", to: "/organize/films" },
      { label: "待处理", to: "/organize/pending" },
    ],
  },
  {
    label: "存储",
    icon: HardDriveIcon,
    children: [
      {
        label: "115 网盘",
        children: [
          { label: "账号", to: "/storage/accounts" },
          { label: "网盘文件", to: "/storage/files" },
          { label: "媒体目录", to: "/storage/folders" },
        ],
      },
    ],
  },
  {
    label: "任务",
    icon: ListChecksIcon,
    children: [{ label: "执行情况", to: "/tasks/status" }],
  },
  {
    label: "系统",
    icon: SettingsIcon,
    children: [
      { label: "常规", to: "/system/general" },
      { label: "识别", to: "/system/identify" },
      { label: "网络", to: "/system/network" },
      {
        label: "规则",
        children: [{ label: "分类", to: "/system/libraries" }],
      },
    ],
  },
]

// 手机底部常用导航。
export const tabs = [home, library]

// 从一级菜单到当前页面的路径；子页面归到所属菜单，找不到时为空。
export function findTrail<To extends string>(
  items: NavItem<To>[],
  pathname: string
): NavItem<To>[] {
  for (const item of items) {
    if (item.children) {
      const rest = findTrail(item.children, pathname)
      if (rest.length > 0) return [item, ...rest]
    } else if (
      pathname === item.to ||
      (item.to !== "/" && pathname.startsWith(`${item.to}/`))
    ) {
      return [item]
    }
  }
  return []
}
