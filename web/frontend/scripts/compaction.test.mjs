import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let chat
let history
let compaction
let CompactionNote
let ContextUsageRing
let i18n
let socket

const NOW = 1_800_000_000_000
const message = (id, role, content = id, extra = {}) => ({
  id,
  role,
  content,
  timestamp: NOW,
  ...extra,
})
const summary = (id, extra = {}) => ({
  id,
  created_at: "2026-12-29T10:00:00Z",
  summary: `## Next step\n\n**${id}**`,
  tokens_before: 43210,
  tokens_after: 16900,
  ...extra,
})
/** The chat as "id", with "+summary" for every line below a message. */
const shown = (messages = chat.getChatState().messages) =>
  messages
    .map((m) =>
      [m.id, ...(m.compactions ?? []).map((c) => `+${c.id}`)].join(""),
    )
    .join(" ")

before(async () => {
  ;({ vite, chat, controller } = await startChat())
  history = await vite.ssrLoadModule("/src/features/chat/history.ts")
  compaction = await vite.ssrLoadModule("/src/features/chat/compaction.ts")
  ;({ CompactionNote } = await vite.ssrLoadModule(
    "/src/components/chat/compaction-note.tsx",
  ))
  ;({ ContextUsageRing } = await vite.ssrLoadModule(
    "/src/components/chat/context-usage-ring.tsx",
  ))
  i18n = (await vite.ssrLoadModule("/src/i18n/index.ts")).default
  await i18n.changeLanguage("en")
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

beforeEach(async () => {
  controller.disconnectChat()
  chat.updateChatStore({
    messages: [message("u1", "user"), message("a1", "assistant")],
    hasHydratedActiveSession: true,
    contextUsage: undefined,
  })
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(false)
})

test("the line takes the place of the command, and the meter goes down", () => {
  chat.updateChatStore((prev) => ({
    messages: [...prev.messages, message("c", "user", "/compact the plan")],
  }))
  socket.receive("compaction.state", { state: "running" })
  assert.equal(chat.getChatState().compaction, "running")
  socket.receive("compaction.done", {
    compaction: summary("s1"),
    context_usage: { used_tokens: 16900, total_tokens: 65536 },
  })
  socket.receive("compaction.state", { state: "" })
  assert.equal(shown(), "u1 a1+s1")
  assert.equal(chat.getChatState().compaction, undefined)
  assert.equal(chat.getChatState().contextUsage.used_tokens, 16900)

  // A page that was connected again gets the summaries of an incognito chat once more.
  socket.receive("compaction.done", { compaction: summary("s1") })
  assert.equal(shown(), "u1 a1+s1")
  socket.receive("compaction.done", { compaction: { nonsense: true } })
  socket.receive("compaction.done", { compaction: summary("s2") })
  assert.equal(shown(), "u1 a1+s1+s2")
})

test("a summary during an answer comes before its next message", () => {
  chat.updateChatStore((prev) => ({
    messages: [...prev.messages, message("u2", "user")],
  }))
  socket.receive("compaction.done", { compaction: summary("s1") })
  socket.receive("message.create", { message_id: "a2", content: "Done." })
  assert.equal(shown(), "u1 a1 u2+s1 a2")
})

test("a new connection forgets a state that has ended in the meantime", () => {
  socket.receive("compaction.state", { state: "waiting" })
  assert.equal(chat.getChatState().compaction, "waiting")
  socket.turnState(true)
  assert.equal(chat.getChatState().compaction, undefined)
})

test("the line stays when the message above it is removed", () => {
  socket.receive("message.create", { message_id: "note", content: "Reading" })
  socket.receive("compaction.done", { compaction: summary("s1") })
  socket.receive("message.delete", { message_id: "note" })
  assert.equal(shown(), "u1 a1+s1")
})

test("the note about a missing summary stays below the answer", () => {
  socket.receive("compaction.notice", { content: "no summary" })
  socket.receive("message.create", { message_id: "a2", content: "Done." })
  const at = () =>
    chat
      .getChatState()
      .messages.filter((m) => m.notices?.length)
      .map((m) => `${m.id}: ${m.notices}`)
  assert.deepEqual(at(), ["a1: no summary"])
  const merged = history.mergeHistoryMessages(
    [message("hist-0-", "user", "u1"), message("hist-1-", "assistant", "a1")],
    chat.getChatState().messages,
  )
  assert.deepEqual(merged[1].notices, ["no summary"])
  socket.receive("message.delete", { message_id: "a1" })
  assert.deepEqual(at(), ["u1: no summary"])
})

test("the stored history shows each summary once, at its place", () => {
  const stored = [
    message("hist-0-", "user", "u1"),
    message("hist-1-", "assistant", "a1", { compactions: [summary("s1")] }),
    message("hist-2-", "user", "u2"),
  ]
  const live = [
    message("u1", "user"),
    message("a1", "assistant", "a1", { compactions: [summary("s0")] }),
    message("u2", "user", "u2", { compactions: [summary("s1")] }),
    message("c", "user", "/context", { compactions: [summary("s1")] }),
  ]
  assert.equal(
    shown(history.mergeHistoryMessages(stored, live)),
    "u1 a1+s1+s0 u2 c",
  )
})

test("only the command counts as the command", () => {
  const is = (text, role = "user") =>
    compaction.isCompactCommand(message("x", role, text))
  assert.ok(is("/compact") && is(" /Compact the plan") && is("!compact"))
  assert.ok(
    !is("/compactor") && !is("use /compact") && !is("/compact", "assistant"),
  )
  assert.equal(compaction.isCompactCommand(undefined), false)
})

test("a short chat shows a small difference as well", () => {
  assert.deepEqual(
    [999, 1000, 6420, 5960, 9960, 43210].map(compaction.shortTokens),
    ["999", "1k", "6.4k", "6k", "10k", "43k"],
  )
})

test("the line says how much shorter the chat is and opens the summary", () => {
  const render = (extra, initiallyOpen) =>
    renderToStaticMarkup(
      createElement(CompactionNote, {
        compaction: summary("s1", extra),
        initiallyOpen,
      }),
    )
  const closed = render()
  assert.match(closed, /Older messages were summarized · 43k → 17k/)
  assert.doesNotMatch(closed, /Next step/)
  const open = render(
    { summary: "## Next step\n\n<img src=x onerror=y>" },
    true,
  )
  assert.match(open, /<h2>Next step<\/h2>/)
  assert.doesNotMatch(open, /<img/)
  assert.match(render({ left_out: 12 }), /12 older messages were left out/)
})

test("the meter is drawn without the budget that starts nothing", () => {
  const usage = {
    used_tokens: 10,
    total_tokens: 100,
    compress_at_tokens: 80,
    summarize_at_tokens: 60,
    used_percent: 12,
  }
  assert.match(
    renderToStaticMarkup(createElement(ContextUsageRing, { usage })),
    /12/,
  )
  assert.equal(i18n.t("chat.compaction.now"), "Compact now")
  assert.equal(
    i18n.t("chat.compaction.waiting"),
    "Will compact after this answer",
  )
})
