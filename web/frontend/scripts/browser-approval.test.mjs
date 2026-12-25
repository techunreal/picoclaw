import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"

const { browserApproval: text } = JSON.parse(
  readFileSync(
    new URL("../src/i18n/locales/en.json", import.meta.url),
    "utf-8",
  ),
)
const watcher = readFileSync(
  new URL(
    "../src/components/browser/browser-approval-watcher.tsx",
    import.meta.url,
  ),
  "utf-8",
)

test("the dialog names a device at home and this computer", () => {
  assert.match(text.title_network, /home network/)
  assert.match(text.description_network, /{{domain}}.*device in your home/)
  assert.match(text.description_computer, /{{domain}}.*PicoClaw runs/)
  // The scope of the gateway chooses the text.
  assert.ok(watcher.includes("browserApproval.title_${active.scope}"))
  assert.ok(watcher.includes("browserApproval.description_${active.scope}"))
})
