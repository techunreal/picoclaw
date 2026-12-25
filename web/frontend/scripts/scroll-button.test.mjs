import assert from "node:assert/strict"
import { readFileSync, readdirSync } from "node:fs"
import { test } from "node:test"

const folder = new URL("../src/i18n/locales/", import.meta.url)

test("the button to the end has a name in every language", () => {
  const names = readdirSync(folder).map((file) => {
    const { chat } = JSON.parse(readFileSync(new URL(file, folder), "utf8"))
    assert.ok(chat.scrollToEnd?.trim(), file)
    return chat.scrollToEnd
  })
  assert.equal(new Set(names).size, names.length)
})
