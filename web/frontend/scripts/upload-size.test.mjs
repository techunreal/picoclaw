import assert from "node:assert/strict"
import { test } from "node:test"

import { uploadSizeError } from "../src/lib/upload-size.ts"

const MB = 1024 * 1024

test("an upload over the limit gets a reason before it is sent", () => {
  assert.equal(uploadSizeError([{ size: 20 * MB }], 20), null)
  assert.equal(uploadSizeError([], 20), null)
  assert.match(uploadSizeError([{ size: 60 * MB }], 20), /60 MB.*20 MB/)
  assert.match(
    uploadSizeError([{ size: 15 * MB }, { size: 6 * MB }], 20),
    /21 MB/,
  )
})
