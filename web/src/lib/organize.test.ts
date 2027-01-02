import assert from "node:assert/strict"
import { test } from "node:test"

import {
  organizeFailure,
  planSummary,
  recordText,
  subtitleTail,
} from "./organize.ts"

const record = {
  kind: "organize" as const,
  undo: false,
  status: "done" as const,
  reason: "",
  undone: false,
  from: "",
  to: "欧美电影",
}

test("recordText", () => {
  for (const [change, want] of [
    [{}, "移到“欧美电影”"],
    [{ undone: true }, "移到“欧美电影” · 已撤回"],
    [{ status: "running" }, "移到“欧美电影” · 正在进行"],
    [{ status: "failed", reason: "drive" }, "移到“欧美电影” · 115 多次出错"],
    [{ kind: "undo", undo: true }, "撤回，放回待整理"],
    [{ kind: "category", from: "其他电影" }, "从“其他电影”移到“欧美电影”"],
    [{ kind: "match", from: "某片" }, "修正匹配，原来是《某片》"],
  ] as const) {
    assert.equal(recordText({ ...record, ...change }), want)
  }
})

test("planSummary", () => {
  const work = {
    id: 1,
    kind: "series" as const,
    tmdbId: 1,
    title: "某剧",
    year: 2010,
    poster: "",
  }
  const plan = { work, videos: 200, subtitles: 2, extras: 0, others: 1 }
  assert.equal(planSummary(plan), "200 个视频 · 2 条字幕 · 1 个其他文件")
  assert.equal(
    planSummary({ ...plan, work: { ...work, kind: "movie" }, videos: 1 }),
    "1 个视频 · 2 条字幕 · 1 个其他文件"
  )
})

test("organizeFailure", () => {
  assert.equal(organizeFailure("subtitle"), "有字幕对不上视频")
  assert.equal(organizeFailure("别的"), "整理失败")
})

test("subtitleTail", () => {
  const name = "某片 (2026) {tmdb-1} - 2160p.H.265.TrueHD.Atmos.7.1-XH"
  for (const tail of [
    ".zh-CN.srt",
    ".zh-CN.2.ass",
    ".en.forced.srt",
    ".ja.idx",
  ]) {
    assert.equal(subtitleTail(name + tail), tail)
  }
  assert.equal(subtitleTail(`${name}.srt`), ".srt")
})
