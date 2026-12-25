import assert from "node:assert/strict"
import { after, afterEach, before, beforeEach, mock, test } from "node:test"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"

import { FakeWebSocket, sockets, startChat } from "./chat-harness.mjs"

// A phone suspends the page while its camera or another app is open. The chat
// connection can then be closed, or look open although nothing arrives any more.

let vite
let controller
let chat
let UserMessage
let stored
let socket

before(async () => {
  ;({ vite, chat, controller } = await startChat())
  ;({ UserMessage } = await vite.ssrLoadModule(
    "/src/components/chat/user-message.tsx",
  ))
  globalThis.fetch = async () => ({
    ok: true,
    status: 200,
    json: async () => ({ messages: await stored, closed: true, allowed: true }),
  })
  // Only now, because libraries take a document for a whole browser.
  globalThis.document = Object.assign(new EventTarget(), {
    visibilityState: "visible",
  })
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const state = () => chat.getChatState()
const shown = () =>
  state().messages.map((m) => (m.unconfirmed ? `${m.content}?` : m.content))
const say = (role, content) => ({ role, content, created_at: "2026-01-01" })
const settle = async () => {
  for (let i = 0; i < 20; i += 1) await new Promise(setImmediate)
}

function wake(name = "visibilitychange") {
  const target = name === "visibilitychange" ? document : globalThis
  target.dispatchEvent(new Event(name))
}

beforeEach(async () => {
  stored = [say("user", "yes"), say("assistant", "first")]
  controller.disconnectChat()
  await controller.switchChatSession(`wake-${sockets.length}`)
  socket = sockets.at(-1)
  socket.open(false)
  await settle()
  mock.timers.enable({ apis: ["setTimeout"] })
})

afterEach(() => mock.timers.reset())

for (const name of ["visibilitychange", "online"]) {
  test(`a closed chat connects at once when the page is back: ${name}`, () => {
    // Several failures, so that the next try would be seconds away.
    for (let i = 0; i < 4; i += 1) {
      sockets.at(-1).drop()
      mock.timers.tick(5000)
    }
    sockets.at(-1).drop()
    const count = sockets.length
    wake(name)
    assert.equal(sockets.length, count + 1)
    sockets.at(-1).open(false)
    mock.timers.tick(60000)
    assert.equal(sockets.length, count + 1, "the waiting try is dropped")
  })
}

test("a hidden page does not connect", () => {
  socket.drop()
  const count = sockets.length
  document.visibilityState = "hidden"
  wake()
  document.visibilityState = "visible"
  assert.equal(sockets.length, count)
})

test("a connection that still works is kept", () => {
  const count = sockets.length
  wake()
  wake("online")
  assert.equal(socket.pings.length, 1)
  socket.pong()
  mock.timers.tick(60000)
  assert.equal(sockets.length, count)
  assert.equal(state().connectionState, "connected")
})

test("a dead connection that looks open is replaced", () => {
  const count = sockets.length
  wake()
  socket.bufferedAmount = 0 // the system took the ping, but it does not arrive
  mock.timers.tick(3000)
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
  assert.equal(sockets.length, count + 1)
})

test("a try that hangs since the page was hidden is replaced", () => {
  socket.drop()
  mock.timers.tick(1000)
  const hanging = sockets.at(-1)
  wake()
  mock.timers.tick(3000)
  assert.equal(hanging.readyState, FakeWebSocket.CLOSED)
  assert.notEqual(sockets.at(-1), hanging)
})

test("an upload that goes on is not cut off", () => {
  socket.bufferedAmount = 9_000_000
  controller.sendChatMessage({ content: "photo" })
  wake()
  for (let left = 8_000_000; left >= 0; left -= 1_000_000) {
    socket.bufferedAmount = left
    mock.timers.tick(3000)
  }
  assert.equal(socket.readyState, FakeWebSocket.OPEN)
  socket.pong()
  mock.timers.tick(60000)
  assert.equal(socket.readyState, FakeWebSocket.OPEN)
})

const sent = () =>
  sockets.flatMap((s) => s.sent.map((m) => [sockets.indexOf(s), m]))

test("a message waits for the check and is sent once", async () => {
  wake()
  const before = sent().length
  const result = controller.runWhenConnected(() =>
    controller.sendChatMessage({ content: "hello" }),
  )
  assert.equal(sent().length, before, "nothing is sent on an unchecked line")
  socket.pong()
  assert.equal(await result, true)
  assert.equal(sent().length, before + 1)
  assert.equal(socket.sent.at(-1).payload.content, "hello")
})

test("a message goes over the new connection when the old one is dead", async () => {
  wake()
  const before = sent().length
  const result = controller.runWhenConnected(() =>
    controller.sendChatMessage({ content: "hello" }),
  )
  mock.timers.tick(3000)
  const next = sockets.at(-1)
  assert.notEqual(next, socket)
  next.open(false)
  assert.equal(await result, true)
  assert.equal(sent().length, before + 1)
  assert.equal(next.sent.at(-1).payload.content, "hello")
})

test("a message is not sent later when no connection comes", async () => {
  wake()
  const before = sent().length
  const result = controller.runWhenConnected(() =>
    controller.sendChatMessage({ content: "hello" }),
  )
  mock.timers.tick(60000)
  assert.equal(await result, false)
  sockets.at(-1).open(false)
  await settle()
  assert.equal(sent().length, before)
})

test("a message does not go to another chat", async () => {
  wake()
  const before = sent().length
  const result = controller.runWhenConnected(() =>
    controller.sendChatMessage({ content: "hello" }),
  )
  void controller.newChatSession()
  await settle()
  sockets.at(-1).open(false)
  assert.equal(await result, false)
  assert.equal(sent().length, before)
})

test("a confirmed message has no note when the connection is lost", () => {
  controller.sendChatMessage({ content: "hello" })
  socket.pong()
  socket.drop()
  assert.deepEqual(shown(), ["yes", "first", "hello"])
})

async function loseUnconfirmed(content, answer) {
  controller.sendChatMessage({ content })
  socket.drop()
  assert.deepEqual(shown(), ["yes", "first", `${content}?`])
  stored = answer
  const before = sent().length
  wake()
  sockets.at(-1).open(false)
  await settle()
  mock.timers.tick(60000)
  await settle()
  assert.equal(sent().length, before, "nothing is sent again on its own")
}

test("a message that did not arrive stays, with a note", async () => {
  await loseUnconfirmed("hello", stored)
  assert.deepEqual(shown(), ["yes", "first", "hello?"])
})

test("a message that did arrive loses its note", async () => {
  await loseUnconfirmed("hello", [...stored, say("user", "hello")])
  assert.deepEqual(shown(), ["yes", "first", "hello"])
})

test("the same text further up is not taken for the message", async () => {
  await loseUnconfirmed("yes", stored)
  assert.deepEqual(shown(), ["yes", "first", "yes?"])
})

test("a dead connection is noticed after sending", () => {
  controller.sendChatMessage({ content: "hello" })
  socket.bufferedAmount = 0
  mock.timers.tick(30000)
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
  assert.deepEqual(shown(), ["yes", "first", "hello?"])
})

test("sending again replaces the message with the note", async () => {
  await loseUnconfirmed("hello", stored)
  const lost = state().messages.at(-1)
  assert.equal(await controller.sendAgain(lost.id), true)
  assert.deepEqual(shown(), ["yes", "first", "hello"])
  assert.equal(sockets.at(-1).sent.at(-1).payload.content, "hello")
})

test("an edit that may not have arrived keeps its text", async () => {
  controller.editLastUserMessage("no")
  socket.drop()
  wake()
  sockets.at(-1).open(false)
  await settle()
  assert.deepEqual(shown(), ["yes", "first", "no?"])
})

// The gateway would change the message before it, which is the last one it knows.
test("a message that may not have arrived is not edited or answered again", async () => {
  await loseUnconfirmed("hello", stored)
  const before = sent().length
  assert.equal(controller.editLastUserMessage("other"), false)
  assert.equal(controller.regenerateLastAnswer(), false)
  assert.equal(sent().length, before)
  const markup = renderToStaticMarkup(
    createElement(UserMessage, {
      content: "hello",
      unconfirmed: true,
      canEdit: true,
      onEdit: () => {},
    }),
  )
  assert.doesNotMatch(markup, /Edit last message/)
})

test("the note says what happened and offers to send again", () => {
  const markup = renderToStaticMarkup(
    createElement(UserMessage, {
      content: "hello",
      unconfirmed: true,
      onSendAgain: () => {},
    }),
  )
  assert.match(markup, /may not have arrived/)
  assert.match(markup, />Send again</)
})
