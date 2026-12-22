import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"

import { stripLeakedText } from "../src/features/chat/leaked-text.ts"

// Shared with pkg/providers/common/leaked_text_cases_test.go.
const cases = JSON.parse(
  readFileSync(
    new URL(
      "../../../pkg/providers/common/testdata/leaked_text_cases.json",
      import.meta.url,
    ),
    "utf8",
  ),
)

assert.ok(cases.length > 0)
for (const { name, input, content } of cases) {
  test(name, () => {
    assert.equal(stripLeakedText(input), content)
    // The UI also cleans text the gateway has already cleaned.
    assert.equal(stripLeakedText(content), content)
  })
}
