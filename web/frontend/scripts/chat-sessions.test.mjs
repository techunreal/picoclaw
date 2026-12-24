import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { FakeWebSocket, sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let chat

// Answers of the fake API by path. A function can return a promise.
let api
const requests = []

before(async () => {
  ;({ vite, chat, controller } = await startChat())
  globalThis.fetch = async (url, init = {}) => {
    const path = String(url).replace("http://localhost", "")
    const body = init.body ? JSON.parse(init.body) : undefined
    requests.push({ path, body })
    const answer = await api(path, body)
    if (answer === undefined)
      return { ok: false, status: 404, json: () => ({}) }
    return { ok: true, status: 200, json: async () => answer }
  }
  api = () => undefined
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const state = () => chat.getChatState()
const contents = () => state().messages.map((m) => m.content)
const socketOf = (id) => sockets.findLast((s) => s.sessionId === id)
const history = (...messages) => ({
  messages: messages.map(([role, content, created_at]) => ({
    role,
    content,
    created_at,
  })),
})
const closeRequests = () =>
  requests.filter((r) => r.path.startsWith("/api/incognito/"))

beforeEach(async () => {
  api = () => undefined
  controller.disconnectChat()
  await controller.newChatSession()
  chat.updateChatStore({ messages: [], isTyping: false, isTurnActive: false })
  socketOf(state().activeSessionId)?.open(false)
  requests.length = 0
})

async function openIncognito() {
  await controller.newIncognitoChatSession()
  const id = state().activeSessionId
  const socket = socketOf(id)
  socket.open(false)
  controller.sendChatMessage({ content: "secret" })
  socket.turnState(true)
  socket.receive("message.create", { message_id: "s1", content: "answer" })
  return { id, socket }
}

test("leaving an idle incognito chat closes it without a question", async () => {
  const { id, socket } = await openIncognito()
  socket.turnState(false)
  api = (path) => path.includes("/incognito/") && { closed: true }
  await controller.newChatSession("main")
  assert.notEqual(state().activeSessionId, id)
  assert.deepEqual(contents(), [])
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
  assert.deepEqual(closeRequests(), [
    { path: `/api/incognito/${id}/close`, body: { stop_work: false } },
  ])
  assert.equal(state().incognitoLeave, undefined)
})

test("an unused incognito chat needs no request", async () => {
  await controller.newIncognitoChatSession()
  const socket = sockets.at(-1)
  socket.open(false)
  await controller.newChatSession("main")
  assert.equal(closeRequests().length, 0)
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
})

test("leaving asks while work runs, and staying stops nothing", async () => {
  const { id, socket } = await openIncognito()
  socket.turnState(false)
  // Only the gateway knows about a sub-agent of a turn that is over.
  api = (path, body) =>
    path.includes("/incognito/") && { closed: body.stop_work }
  const leaving = controller.switchChatSession("stored")
  while (!state().incognitoLeave) await new Promise((r) => setTimeout(r, 1))
  state().incognitoLeave.answer(false)
  assert.equal(await leaving, false)
  assert.equal(state().incognitoLeave, undefined)
  assert.equal(state().activeSessionId, id)
  assert.deepEqual(contents(), ["secret", "answer"])
  assert.equal(socket.readyState, FakeWebSocket.OPEN)
  assert.deepEqual(
    closeRequests().map((r) => r.body.stop_work),
    [false],
  )
})

test("a confirmed leave stops the work", async () => {
  const { id, socket } = await openIncognito()
  api = (path) => path.includes("/incognito/") && { closed: true }
  const leaving = controller.newIncognitoChatSession()
  // The page itself knows that the turn runs.
  while (!state().incognitoLeave) await new Promise((r) => setTimeout(r, 1))
  assert.equal(closeRequests().length, 0)
  state().incognitoLeave.answer(true)
  await leaving
  assert.notEqual(state().activeSessionId, id)
  assert.equal(socket.readyState, FakeWebSocket.CLOSED)
  assert.deepEqual(
    closeRequests().map((r) => r.body.stop_work),
    [true],
  )
  // Nothing of it is left in the page.
  api = () => history()
  await controller.switchChatSession(id)
  assert.deepEqual(contents(), [])
})

test("a chat that could not be closed stays open", async () => {
  const { id, socket } = await openIncognito()
  socket.turnState(false)
  await controller.newChatSession("main")
  assert.equal(state().activeSessionId, id)
  assert.equal(socket.readyState, FakeWebSocket.OPEN)
  assert.deepEqual(contents(), ["secret", "answer"])
})
