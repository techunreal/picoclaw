import assert from "node:assert/strict"
import { readFileSync, readdirSync } from "node:fs"
import { test } from "node:test"

const src = new URL("../src/", import.meta.url)
const sources = readdirSync(src, { recursive: true })
  .map((name) => name.replaceAll("\\", "/"))
  .filter((name) => name.endsWith(".tsx"))
  .map((name) => [name, readFileSync(new URL(name, src), "utf8")])

// A line of light on a card; there is nothing to press.
const decoration = ["components/agent/skills/skill-card.tsx"]

test("nothing that appears under the mouse stays hidden on a touch screen", () => {
  const hidden = []
  for (const [name, text] of sources) {
    if (decoration.includes(name)) continue
    for (const classes of text.match(/"[^"\n]*"/g) ?? []) {
      if (
        /group-hover[^\s"]*:opacity-100/.test(classes) &&
        !/touch:(opacity-100|hidden)/.test(classes)
      ) {
        hidden.push(`${name}: ${classes.slice(0, 60)}`)
      }
    }
  }
  assert.deepEqual(hidden, [])
})

test("the button over the user's text has a twin below it", () => {
  const [, text] = sources.find(([name]) => name.endsWith("/user-message.tsx"))
  assert.equal(text.match(/void copy\(displayContent\)/g).length, 2)
  assert.match(
    text,
    /touch:inline-flex[^"]*hidden|hidden[^"]*touch:inline-flex/,
  )
})

test("touch means no mouse, also where a phone claims to have one", () => {
  const css = readFileSync(new URL("index.css", src), "utf8")
  assert.match(
    css,
    /@custom-variant touch \{\s*@media \(hover: none\), \(pointer: coarse\)/,
  )
})
