/// <reference types="node" />
import assert from "node:assert/strict"
import { test } from "node:test"

import { findTrail, type NavItem } from "./nav.ts"

const items: NavItem<string>[] = [
  { label: "首页", to: "/" },
  {
    label: "存储",
    children: [
      {
        label: "115 网盘",
        children: [
          { label: "账号", to: "/storage/accounts" },
          { label: "网盘文件", to: "/storage/files" },
        ],
      },
      { label: "本地", to: "/storage/local" },
    ],
  },
]

const cases: [pathname: string, labels: string[]][] = [
  ["/", ["首页"]],
  ["/storage/local", ["存储", "本地"]],
  ["/storage/files", ["存储", "115 网盘", "网盘文件"]],
  ["/storage/files/影视", ["存储", "115 网盘", "网盘文件"]],
  ["/storage/files-old", []],
  ["/missing", []],
]

for (const [pathname, labels] of cases) {
  test(`findTrail ${pathname}`, () => {
    assert.deepEqual(
      findTrail(items, pathname).map((item) => item.label),
      labels
    )
  })
}
