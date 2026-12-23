import assert from "node:assert/strict"
import path from "node:path"
import { after, before, beforeEach, test } from "node:test"
import { fileURLToPath } from "node:url"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"
import { createServer } from "vite"

// Runs the real chat controller against a fake WebSocket.
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
const sockets = []

class FakeWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSED = 3
  readyState = FakeWebSocket.CONNECTING
  sent = []

  constructor(url) {
    this.url = url
    this.sessionId = new URL(url).searchParams.get("session_id")
    sockets.push(this)
  }
  open(active) {
    this.readyState = FakeWebSocket.OPEN
    this.onopen?.()
    this.turnState(active)
  }
  send(data) {
    this.sent.push(JSON.parse(data))
  }
  close() {
    this.readyState = FakeWebSocket.CLOSED
  }
  drop() {
    this.close()
    this.onclose?.()
  }
  receive(type, payload = {}) {
    this.onmessage?.({
      data: JSON.stringify({ type, session_id: this.sessionId, payload }),
    })
  }
  turnState(active) {
    this.receive("turn.state", { active })
  }
}

let vite
let controller
let chat
let canRewind
let renderComposer
let renderMessage
let socket

before(async () => {
  const storage = new Map()
  globalThis.window = globalThis
  const page = new EventTarget()
  for (const name of [
    "addEventListener",
    "removeEventListener",
    "dispatchEvent",
  ]) {
    globalThis[name] = page[name].bind(page)
  }
  globalThis.WebSocket = FakeWebSocket
  globalThis.location = new URL("http://localhost/")
  const localStorage = {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, String(value)),
    removeItem: (key) => storage.delete(key),
  }
  Object.defineProperty(globalThis, "localStorage", {
    value: localStorage,
    configurable: true,
  })
  globalThis.fetch = async () => ({ ok: true, json: async () => ({}) })
  console.error = () => {}

  vite = await createServer({
    root,
    configFile: false,
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: { alias: { "@": path.join(root, "src") } },
  })
  const { getDefaultStore } = await vite.ssrLoadModule("jotai")
  const { gatewayAtom } = await vite.ssrLoadModule("/src/store/gateway.ts")
  chat = await vite.ssrLoadModule("/src/store/chat.ts")
  controller = await vite.ssrLoadModule("/src/features/chat/controller.ts")
  ;({ canRewindLastTurn: canRewind } = await vite.ssrLoadModule(
    "/src/features/chat/protocol.ts",
  ))
  const { ChatComposer } = await vite.ssrLoadModule(
    "/src/components/chat/chat-composer.tsx",
  )
  renderComposer = (input) =>
    renderToStaticMarkup(
      createElement(ChatComposer, {
        input,
        attachments: [],
        isTyping: chat.getChatState().isTyping,
        isTurnActive: chat.getChatState().isTurnActive,
        inputDisabledReason: null,
        canSend: input !== "",
      }),
    )
  const { AssistantMessage } = await vite.ssrLoadModule(
    "/src/components/chat/assistant-message.tsx",
  )
  renderMessage = (message) =>
    renderToStaticMarkup(createElement(AssistantMessage, message))
  const store = getDefaultStore()
  store.set(gatewayAtom, { ...store.get(gatewayAtom), status: "running" })
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const buttonsVisible = () => canRewind(chat.getChatState())
const contents = () => chat.getChatState().messages.map((m) => m.content)

beforeEach(async () => {
  controller.disconnectChat()
  chat.updateChatStore({
    messages: [
      { id: "u1", role: "user", content: "question", timestamp: 1 },
      { id: "a1", role: "assistant", content: "answer", timestamp: 2 },
    ],
    hasHydratedActiveSession: true,
  })
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(false)
})

test("buttons stay hidden until the turn really ends", () => {
  assert.equal(buttonsVisible(), true)
  controller.sendChatMessage({ content: "next" })
  assert.equal(buttonsVisible(), false)
  socket.turnState(true)
  socket.receive("message.create", { message_id: "a2", content: "interim" })
  assert.equal(chat.getChatState().isTyping, false)
  assert.equal(buttonsVisible(), false)
  socket.receive("typing.stop")
  assert.equal(buttonsVisible(), false)
  socket.turnState(false)
  assert.equal(buttonsVisible(), true)
})

test("the stop button stays until the turn really ends", () => {
  const stopVisible = (input = "") => {
    const html = renderComposer(input)
    const stop = html.includes("icon-player-stop-filled")
    assert.equal(html.includes("icon-arrow-up"), !stop)
    return stop
  }
  assert.equal(stopVisible(), false)
  controller.sendChatMessage({ content: "next" })
  assert.equal(stopVisible(), true)
  socket.turnState(true)
  // Text before a tool call ends isTyping while the tool still runs.
  socket.receive("message.create", { message_id: "a2", content: "interim" })
  socket.receive("typing.stop")
  assert.equal(chat.getChatState().isTyping, false)
  assert.equal(stopVisible(), true)
  assert.equal(stopVisible("a follow-up"), false)
  socket.turnState(false)
  assert.equal(stopVisible(), false)
})

test("a stopped answer keeps its text and gets a note", () => {
  controller.sendChatMessage({ content: "next" })
  socket.turnState(true)
  socket.receive("message.create", { message_id: "a2", content: "Half" })
  socket.receive("message.update", {
    message_id: "a2",
    content: "Half an answer",
    stopped: true,
  })
  socket.turnState(false)
  let last = chat.getChatState().messages.at(-1)
  assert.deepEqual([last.content, last.stopped], ["Half an answer", true])
  const html = renderMessage(last)
  assert.ok(html.includes("Half an answer") && html.includes("Stopped"), html)

  // Stopped before any text: only the note.
  socket.receive("message.create", {
    message_id: "a3",
    content: "",
    stopped: true,
  })
  last = chat.getChatState().messages.at(-1)
  assert.equal(last.stopped, true)
  assert.ok(renderMessage(last).includes("Stopped"))
  assert.ok(!renderMessage({ content: "done" }).includes("Stopped"))
})

test("a turn that ends without any answer brings the buttons back", () => {
  // The gateway reports errors, /stop and panics with the same signal.
  controller.regenerateLastAnswer()
  socket.turnState(true)
  assert.equal(buttonsVisible(), false)
  socket.turnState(false)
  assert.equal(buttonsVisible(), true)
  assert.equal(chat.getChatState().isTyping, false)
})

test("a lost connection brings the buttons back", () => {
  controller.regenerateLastAnswer()
  socket.turnState(true)
  socket.drop()
  assert.equal(buttonsVisible(), true)
})

test("a new connection learns that the turn is still running", async () => {
  controller.regenerateLastAnswer()
  socket.turnState(true)
  socket.drop()
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(true)
  assert.equal(buttonsVisible(), false)
  socket.turnState(false)
  assert.equal(buttonsVisible(), true)
})

test("the first chat of a page is found again after a reload", async () => {
  const key = "picoclaw:last-session-id"
  localStorage.removeItem(key)
  controller.sendChatMessage({ content: "first" })
  assert.equal(localStorage.getItem(key), chat.getChatState().activeSessionId)

  await controller.newIncognitoChatSession()
  sockets.at(-1).open(false)
  assert.equal(controller.sendChatMessage({ content: "secret" }), true)
  assert.equal(localStorage.getItem(key), null)
  await controller.newChatSession("main")
})

test("a rejected regenerate restores the removed answer", () => {
  controller.regenerateLastAnswer()
  assert.deepEqual(contents(), ["question"])
  const request = socket.sent.at(-1)
  assert.equal(request.payload.regenerate, true)
  // Another turn was already running when the request arrived.
  socket.turnState(true)
  socket.receive("message.create", { message_id: "a2", content: "late" })
  socket.receive("error", {
    code: "turn_in_progress",
    message: "still running",
    request_id: request.id,
  })
  assert.deepEqual(contents(), ["question", "answer", "late"])
  assert.equal(buttonsVisible(), false)
  socket.turnState(false)
  assert.equal(buttonsVisible(), true)
})

test("a rejected edit restores the original message", () => {
  controller.editLastUserMessage("edited")
  assert.deepEqual(contents(), ["edited"])
  socket.receive("error", {
    code: "turn_in_progress",
    message: "still running",
    request_id: socket.sent.at(-1).id,
  })
  assert.deepEqual(contents(), ["question", "answer"])
})

test("an accepted regenerate is not undone by a later error", () => {
  controller.regenerateLastAnswer()
  const request = socket.sent.at(-1)
  socket.turnState(true)
  socket.receive("message.create", { message_id: "a2", content: "new" })
  socket.turnState(false)
  socket.receive("error", { message: "late", request_id: request.id })
  assert.deepEqual(contents(), ["question", "new"])
})

test("a page that was left holds no chat open", async () => {
  socket.open(false)
  const count = sockets.length
  dispatchEvent(new Event("pagehide"))
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
  socket.onclose?.()
  await new Promise((resolve) => setTimeout(resolve, 20))
  assert.equal(sockets.length, count, "a hidden page must not reconnect")
  assert.deepEqual(contents(), ["question", "answer"])

  dispatchEvent(Object.assign(new Event("pageshow"), { persisted: true }))
  assert.equal(sockets.length, count + 1, "the page connects when it is back")
  assert.equal(sockets.at(-1).sessionId, socket.sessionId)
})
