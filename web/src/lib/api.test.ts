/// <reference types="node" />
import assert from "node:assert/strict"
import { test } from "node:test"

import { api, ApiError } from "./api.ts"

function respond(t: test.TestContext, res: Response) {
  t.mock.method(globalThis, "fetch", async () => res)
}

test("错误带上代码和等待时间", async (t) => {
  respond(
    t,
    Response.json(
      { error: "too_many_attempts" },
      { status: 429, headers: { "Retry-After": "28" } }
    )
  )
  await assert.rejects(api("POST", "/api/session", {}), (error) => {
    assert(error instanceof ApiError)
    assert.deepEqual(
      [error.status, error.code, error.retryAfter],
      [429, "too_many_attempts", 28]
    )
    return true
  })
})

test("错误页不是 JSON 时仍给出状态码", async (t) => {
  respond(t, new Response("<html>", { status: 502 }))
  await assert.rejects(api("GET", "/api/system"), { status: 502, code: "" })
})

test("204 没有内容", async (t) => {
  respond(t, new Response(null, { status: 204 }))
  assert.equal(await api("DELETE", "/api/session"), undefined)
})
