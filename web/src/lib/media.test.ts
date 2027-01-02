/// <reference types="node" />
import assert from "node:assert/strict"
import { test } from "node:test"

import { countTasks, taskText, type FileTask } from "./media.ts"

const cases: [Pick<FileTask, "step" | "status" | "reason">, string][] = [
  [{ step: "scan", status: "pending", reason: "" }, "等待传完"],
  [{ step: "scan", status: "failed", reason: "incomplete" }, "一直没有传完"],
  [{ step: "identify", status: "pending", reason: "" }, "等待识别"],
  [
    { step: "identify", status: "pending", reason: "tmdb_down" },
    "连不上 TMDb，稍后重试",
  ],
  [{ step: "identify", status: "skipped", reason: "" }, "花絮，和正片一起整理"],
  [{ step: "probe", status: "running", reason: "" }, "正在探测"],
  [{ step: "probe", status: "pending", reason: "blocked" }, "触发风控，已停止"],
  [
    { step: "probe", status: "failed", reason: "unreadable" },
    "读不出影片信息",
  ],
  [{ step: "organize", status: "failed", reason: "x" }, "整理失败"],
  [{ step: "ingest", status: "done", reason: "" }, "已入库"],
]

for (const [task, text] of cases) {
  test(`taskText ${text}`, () => assert.equal(taskText(task), text))
}

test("countTasks 把等待和运行算作进行中", () => {
  assert.deepEqual(
    countTasks({ pending: 2, running: 1, failed: 4, skipped: 1 }),
    {
      all: 8,
      open: 3,
      failed: 4,
      done: 1,
    }
  )
})
