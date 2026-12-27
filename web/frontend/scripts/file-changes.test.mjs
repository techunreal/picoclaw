import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let chat
let changes
let history
let socket
let render

before(async () => {
  ;({ vite, chat, controller } = await startChat())
  changes = await vite.ssrLoadModule("/src/features/chat/file-changes.ts")
  history = await vite.ssrLoadModule("/src/features/chat/history.ts")
  const { FileChangeNote } = await vite.ssrLoadModule(
    "/src/components/chat/file-change-notes.tsx",
  )
  const router = await import("@tanstack/react-router")
  render = async (change, initiallyOpen = false) => {
    const root = router.createRootRoute({
      component: () =>
        createElement(FileChangeNote, {
          change,
          initiallyOpen,
          onUndo: async () => {},
        }),
    })
    const instance = router.createRouter({
      routeTree: root,
      history: router.createMemoryHistory({ initialEntries: ["/"] }),
    })
    await instance.load()
    return renderToStaticMarkup(
      createElement(router.RouterProvider, { router: instance }),
    )
  }
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const memory = (id, extra = {}) => ({
  id,
  file: "memory",
  path: "memory/MEMORY.md",
  lines: [{ op: "+", text: "tea" }],
  ...extra,
})
const user = (id, timestamp, extra = {}) => ({
  id,
  role: "user",
  content: id,
  timestamp,
  ...extra,
})
const answer = (id, timestamp) => ({
  id,
  role: "assistant",
  content: id,
  timestamp,
})
/** Where the page shows changes: "message: ids". */
const shown = (messages = chat.getChatState().messages) =>
  [...changes.fileChangesByMessage(messages)].map(
    ([id, list]) =>
      `${id}: ${list.map((c) => c.id + (c.undone ? " undone" : "")).join(",")}`,
  )

const NOW = 1_800_000_000_000

beforeEach(async () => {
  controller.disconnectChat()
  chat.updateChatStore({
    messages: [
      user("u1", NOW),
      answer("a1", NOW + 1000),
      user("u2", NOW + 2000),
    ],
    hasHydratedActiveSession: true,
  })
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(false)
})

test("changes are below their answer, also when its text comes later", () => {
  socket.receive("files.changed", {
    question_id: "u2",
    answered_at: NOW + 3000,
    changes: [memory("c1")],
  })
  assert.deepEqual(shown(), ["u2: c1"])
  socket.receive("message.create", { message_id: "a2", content: "Saved." })
  assert.deepEqual(shown(), ["a2: c1"])
  assert.equal(
    chat.getChatState().messages.some((m) => m.content.includes("MEMORY")),
    false,
  )
})

test("a late change of a sub-agent goes to the answer that started it", () => {
  socket.receive("files.changed", {
    question_id: "u1",
    answered_at: NOW + 1500,
    changes: [memory("c1")],
  })
  // Another device does not know the ID of the question.
  socket.receive("files.changed", {
    question_id: "elsewhere",
    answered_at: NOW + 1500,
    changes: [memory("c2")],
  })
  assert.deepEqual(shown(), ["a1: c1,c2"])
})

test("a message during the answer does not split it", () => {
  chat.updateChatStore((prev) => ({
    messages: [
      ...prev.messages,
      answer("a2", NOW + 2500),
      user("more", NOW + 2600),
      answer("a3", NOW + 2700),
    ],
  }))
  socket.receive("files.changed", {
    question_id: "u2",
    answered_at: NOW + 2800,
    changes: [memory("c1")],
  })
  assert.deepEqual(shown(), ["a3: c1"])
})

test("undoing shows on every page and does not add a second note", () => {
  const update = { question_id: "u1", answered_at: NOW + 1500 }
  socket.receive("files.changed", { ...update, changes: [memory("c1")] })
  socket.receive("files.changed", {
    changes: [memory("c1", { undone: true })],
  })
  assert.deepEqual(shown(), ["a1: c1 undone"])
  socket.receive("files.changed", { ...update, changes: [], gone: ["c1"] })
  assert.deepEqual(shown(), [])
})

test("regenerating keeps the changes, and a refusal puts them back", () => {
  socket.receive("files.changed", {
    question_id: "u2",
    answered_at: NOW + 3000,
    changes: [memory("c1")],
  })
  socket.receive("message.create", { message_id: "a2", content: "Saved." })
  controller.regenerateLastAnswer()
  assert.deepEqual(shown(), ["u2: c1"])
  socket.receive("files.changed", {
    question_id: socket.sent.at(-1).id,
    answered_at: NOW + 9000,
    changes: [memory("c1", { replaced: true }), memory("c2")],
  })
  assert.deepEqual(shown(), ["u2: c1,c2"])

  controller.editLastUserMessage("edited")
  const id = socket.sent.at(-1).id
  assert.deepEqual(shown(), [`${id}: c1,c2`])
  socket.receive("error", { request_id: id, code: "rewind_failed" })
  assert.deepEqual(shown(), ["u2: c1,c2"])
})

test("the stored chat and the open page are joined", () => {
  const stored = [
    user("hist-0-", new Date(NOW).toISOString(), {
      content: "u1",
      fileChanges: [memory("c1"), memory("c2")],
    }),
  ]
  const live = [
    user("u1", NOW, {
      fileChanges: [memory("c1", { undone: true }), memory("c3")],
    }),
  ]
  assert.deepEqual(shown(history.mergeHistoryMessages(stored, live)), [
    "u1: c1 undone,c2,c3",
  ])
})

test("names", () => {
  const t = (key, values = {}) =>
    `${key.split(".").at(-1)}(${Object.values(values).join(",")})`
  const name = (change) => changes.fileChangeName(change, t)
  assert.equal(name(memory("c")), "memory()")
  assert.equal(name({ file: "soul", path: "SOUL.md" }), "SOUL.md")
  assert.equal(
    name({ file: "soul", path: "SOUL.md", owner: "research" }),
    "ofAgent(SOUL.md,research)",
  )
  assert.equal(
    name({ file: "daily:20261228", path: "memory/202612/20261228.md" }),
    "dailyNote(2026-12-28)",
  )
  assert.equal(
    name({ file: "skill:workspace:tea", path: "skills/tea/SKILL.md" }),
    "skill(tea)",
  )
  assert.equal(
    name({ file: "skill-file:workspace:x", path: "skills/tea/docs/a.md" }),
    "tea/docs/a.md",
  )
})

test("a note has its lines, one undo, and a reason when there is none", async () => {
  const buttons = (html) => html.match(/<button/g).length
  let html = await render(memory("c1"))
  assert.ok(html.includes("Memory changed") && html.includes("Undo<"))
  assert.ok(!html.includes(">tea<"))
  html = await render(memory("c1"), true)
  assert.ok(html.includes(">tea<"))
  html = await render(memory("c1", { created: true }))
  assert.ok(html.includes("Memory created"))
  html = await render(memory("c1", { undone: true, mixed: true }))
  assert.ok(html.includes("Memory: Undone") && !html.includes("<a"))
  assert.equal(buttons(html), 1)
  for (const [extra, reason] of [
    [{ mixed: true }, "Someone else changed the file"],
    [{ not_kept: "too_large", lines: undefined }, "larger than 2 MB"],
    [{ not_kept: "not_text", lines: undefined }, "not plain text"],
  ]) {
    html = await render(memory("c1", extra), true)
    assert.ok(html.includes(reason) && html.includes("file=memory"), reason)
    assert.equal(buttons(html), 1, reason)
  }
  assert.equal(
    changes.undoProblem("changed_since"),
    "chat.fileChanges.changedSince",
  )
  assert.equal(changes.undoProblem("?"), "chat.fileChanges.failed")
})
