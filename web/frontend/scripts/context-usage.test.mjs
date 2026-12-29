import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let chat
let socket

const usage = (used) => ({
  used_tokens: used,
  total_tokens: 32768,
  history_tokens: used,
  compress_at_tokens: 28672,
  summarize_at_tokens: 21504,
  used_percent: 10,
})
const shown = () => chat.getChatState().contextUsage?.used_tokens

before(async () => {
  ;({ vite, chat, controller } = await startChat())
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

beforeEach(async () => {
  controller.disconnectChat()
  chat.updateChatStore({
    messages: [],
    hasHydratedActiveSession: true,
    contextUsage: undefined,
  })
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(false)
})

test("the meter is there as soon as the chat is open, and nothing else changes", () => {
  assert.equal(shown(), undefined)
  socket.receive("context.usage", { context_usage: usage(100) })
  assert.equal(shown(), 100)
  assert.equal(chat.getChatState().messages.length, 0)
  socket.receive("context.usage", { context_usage: usage(200) })
  assert.equal(shown(), 200)
})

test("a value from before the running answer does not replace a newer one", () => {
  socket.receive("context.usage", {
    context_usage: usage(100),
    unless_known: true,
  })
  assert.equal(shown(), 100)
  socket.receive("message.create", {
    message_id: "a1",
    content: "Hi.",
    context_usage: usage(300),
  })
  socket.receive("context.usage", {
    context_usage: usage(100),
    unless_known: true,
  })
  assert.equal(shown(), 300)
})
