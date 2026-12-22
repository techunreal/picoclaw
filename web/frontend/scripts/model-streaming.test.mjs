import assert from "node:assert/strict"
import test from "node:test"

import {
  isModelStreamingEnabled,
  modelStreamingPayload,
} from "../src/components/models/model-streaming.ts"

test("streaming is on unless it is explicitly false", () => {
  assert.equal(isModelStreamingEnabled(undefined), true)
  assert.equal(isModelStreamingEnabled({}), true)
  assert.equal(isModelStreamingEnabled({ enabled: true }), true)
  assert.equal(isModelStreamingEnabled({ enabled: false }), false)
})

test("switching streaming off survives JSON", () => {
  const sent = JSON.parse(
    JSON.stringify({ streaming: modelStreamingPayload(false) }),
  )
  assert.deepEqual(sent, { streaming: { enabled: false } })
  assert.equal(isModelStreamingEnabled(sent.streaming), false)
})
