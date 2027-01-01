/// <reference types="node" />
import assert from "node:assert/strict"
import { test } from "node:test"

import { formatBytes, splitName } from "./format.ts"

for (const [bytes, text] of [
  [0, "0 B"],
  [1536, "1.5 KB"],
  [40 * 1024 ** 4, "40 TB"],
  [1.234 * 1024 ** 4, "1.23 TB"],
  [3000 * 1024 ** 5, "3000 PB"],
] as const) {
  test(`formatBytes ${text}`, () => assert.equal(formatBytes(bytes), text))
}

for (const [name, dir, want] of [
  ["a.b.mkv", false, ["a.b", ".mkv"]],
  ["第 1 季.完结", true, ["第 1 季.完结", ""]],
  [".nomedia", false, [".nomedia", ""]],
  ["无扩展名", false, ["无扩展名", ""]],
] as const) {
  test(`splitName ${name}`, () =>
    assert.deepEqual(splitName({ name, dir }), want))
}
