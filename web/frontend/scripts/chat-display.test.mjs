import assert from "node:assert/strict"
import path from "node:path"
import { after, before, test } from "node:test"
import { fileURLToPath } from "node:url"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"
import { createServer } from "vite"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
const OLD_KEY = "picoclaw:chat-assistant-detail-visibility"
const OLDEST_KEY = "picoclaw:chat-show-thoughts"
const KEY = "picoclaw:chat-display"

let vite
let display
let renderMessage

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: { alias: { "@": path.join(root, "src") } },
  })
  const { AssistantMessage } = await vite.ssrLoadModule(
    "/src/components/chat/assistant-message.tsx",
  )
  renderMessage = (message) =>
    renderToStaticMarkup(createElement(AssistantMessage, message))
  display = await vite.ssrLoadModule("/src/features/chat/chat-display.ts")
})

after(() => vite?.close())

function fakeStorage(entries = {}) {
  const values = new Map(Object.entries(entries))
  return {
    values,
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    removeItem: (key) => values.delete(key),
  }
}

const DEFAULTS = { reasoning: "expanded", toolCalls: "collapsed" }

test("old choices keep hidden parts hidden and get the new defaults", () => {
  const cases = [
    [{}, DEFAULTS],
    [{ [OLD_KEY]: '"all"' }, DEFAULTS],
    [{ [OLD_KEY]: '"none"' }, { reasoning: "hidden", toolCalls: "hidden" }],
    [
      { [OLD_KEY]: '"thought"' },
      { reasoning: "expanded", toolCalls: "hidden" },
    ],
    [
      { [OLD_KEY]: '"tool_calls"' },
      { reasoning: "hidden", toolCalls: "collapsed" },
    ],
    [{ [OLDEST_KEY]: "false" }, { reasoning: "hidden", toolCalls: "hidden" }],
    [{ [OLDEST_KEY]: "true" }, DEFAULTS],
    // The newer of the two old settings wins.
    [{ [OLD_KEY]: '"all"', [OLDEST_KEY]: "false" }, DEFAULTS],
    [{ [OLD_KEY]: "broken", [KEY]: "{broken" }, DEFAULTS],
  ]
  for (const [entries, want] of cases) {
    const storage = fakeStorage(entries)
    assert.deepEqual(display.readChatDisplay(storage), want)
    assert.equal(storage.values.has(OLD_KEY), false)
    assert.equal(storage.values.has(OLDEST_KEY), false)
    // The result is stable after the old settings are gone.
    assert.deepEqual(display.readChatDisplay(storage), want)
  }
})

test("a saved choice wins and unknown values fall back to the default", () => {
  const saved = { reasoning: "collapsed", toolCalls: "expanded" }
  assert.deepEqual(
    display.readChatDisplay(
      fakeStorage({ [KEY]: JSON.stringify(saved), [OLD_KEY]: '"none"' }),
    ),
    saved,
  )
  assert.deepEqual(
    display.readChatDisplay(
      fakeStorage({ [KEY]: '{"reasoning":"hidden","toolCalls":"x"}' }),
    ),
    { reasoning: "hidden", toolCalls: "collapsed" },
  )
})

test("each kind follows its own setting", () => {
  const settings = { reasoning: "hidden", toolCalls: "expanded" }
  assert.equal(display.displayModeFor(settings, "thought"), "hidden")
  assert.equal(display.displayModeFor(settings, "tool_calls"), "expanded")
  assert.equal(display.displayModeFor(settings, "normal"), "expanded")
  assert.equal(display.displayModeFor(settings, undefined), "expanded")
})

test("a block keeps its key when the stream replaces its message", () => {
  const user = { id: "u1", role: "user", content: "q" }
  const thought = (id) => ({ id, role: "assistant", kind: "thought" })
  const calls = (id) => ({ id, role: "assistant", kind: "tool_calls" })
  const before = display.detailBlockKeys([user, thought("stream-1")])
  // A tool call removes the streamed reasoning and sends it again with a new ID.
  const after = display.detailBlockKeys([
    user,
    thought("final-1"),
    calls("t1"),
    thought("stream-2"),
  ])
  assert.equal(before.get("stream-1"), after.get("final-1"))
  assert.equal(new Set(after.values()).size, 3)
  const nextTurn = display.detailBlockKeys([
    user,
    thought("a"),
    user,
    thought("b"),
  ])
  assert.notEqual(nextTurn.get("a"), nextTurn.get("b"))
  assert.equal(after.has("u1"), false)
})

test("the arrow is always visible and the text follows the state", () => {
  const thought = { kind: "thought", content: "deep thought" }
  const open = renderMessage({ ...thought, expanded: true })
  const closed = renderMessage({ ...thought, expanded: false })
  assert.ok(open.includes("deep thought") && !closed.includes("deep thought"))
  assert.ok(open.includes('aria-expanded="true"'))
  assert.ok(closed.includes('aria-expanded="false"'))
  for (const html of [open, closed]) {
    const arrow = /<svg[^>]*icon-chevron-down[^>]*>/.exec(html)[0]
    assert.doesNotMatch(arrow, /opacity-0|group-hover/)
  }
})

test("a closed tool block still shows what the model said", () => {
  const message = {
    kind: "tool_calls",
    content: "",
    toolCalls: [
      {
        function: { name: "exec", arguments: "{}" },
        extraContent: { toolFeedbackExplanation: "Let me look." },
      },
    ],
  }
  const count = (html) => html.split(">Let me look.<").length - 1
  assert.equal(count(renderMessage({ ...message, expanded: false })), 1)
  assert.equal(count(renderMessage({ ...message, expanded: true })), 1)
})
