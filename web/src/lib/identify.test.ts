/// <reference types="node" />
import assert from "node:assert/strict"
import { test } from "node:test"

import { pendingReason } from "./identify.ts"

test("pendingReason", () => {
  assert.equal(
    pendingReason({ reason: "ambiguous", score: 70 }),
    "有多部同名作品"
  )
  assert.equal(pendingReason({ reason: "low_score", score: 80 }), "可信度 80")
})
