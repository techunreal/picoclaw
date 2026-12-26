import assert from "node:assert/strict"
import { test } from "node:test"

import { buildFormFromConfig } from "../src/components/config/form-model.ts"

test("outside content is marked unless it was switched off", () => {
  const value = (tools) => buildFormFromConfig({ tools }).markOutsideContent
  assert.equal(buildFormFromConfig({}).markOutsideContent, true)
  assert.equal(value({}), true)
  assert.equal(value({ mark_outside_content: null }), true)
  assert.equal(value({ mark_outside_content: true }), true)
  assert.equal(value({ mark_outside_content: false }), false)
})
