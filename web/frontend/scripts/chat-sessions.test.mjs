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
    if (answer === undefined) return Response.json({}, { status: 404 })
    return Response.json(answer)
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
  api = () => ({ closed: true })
  controller.disconnectChat()
  await controller.newChatSession()
  api = () => undefined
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

test("an incognito chat is one by its ID and is never stored", async () => {
  const key = "picoclaw:last-session-id"
  const { id, socket } = await openIncognito()
  assert.match(id, /^incognito-[0-9a-f-]{36}$/)
  const params = new URL(socket.url).searchParams
  assert.equal(params.get("incognito"), "1")
  assert.equal(params.get("memory"), "off")
  assert.equal(localStorage.getItem(key), null)

  // The gateway restarts: the same chat goes on, still incognito.
  socket.drop()
  await controller.connectChat()
  const again = socketOf(id)
  assert.notEqual(again, socket)
  assert.equal(new URL(again.url).searchParams.get("incognito"), "1")
  again.open(false)
  assert.ok(controller.sendChatMessage({ content: "more" }))
  again.turnState(true)
  again.receive("message.create", { message_id: "s2", content: "done" })
  again.turnState(false)
  assert.equal(localStorage.getItem(key), null)

  // Another page cannot open it.
  api = () => ({ closed: true })
  await controller.newChatSession("main")
  const here = state().activeSessionId
  const count = sockets.length
  assert.equal(await controller.switchChatSession(id), false)
  assert.equal(state().activeSessionId, here)
  assert.equal(sockets.length, count)
  assert.equal(localStorage.getItem(key), here)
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

const settle = () => new Promise((resolve) => setTimeout(resolve, 5))

// Answers history requests when the test says so.
function holdHistory() {
  const waiting = {}
  api = (path) =>
    new Promise((resolve) => {
      waiting[path.replace("/api/sessions/", "")] = resolve
    })
  return waiting
}

function show(...texts) {
  chat.updateChatStore({
    messages: texts.map((content, index) => ({
      id: `${content}-${index}`,
      role: "user",
      content,
      timestamp: index,
    })),
  })
}

test("a chat that is loading shows nothing of the last one", async () => {
  show("from A")
  chat.updateChatStore({ isTyping: true, isTurnActive: true })
  const waiting = holdHistory()
  const switching = controller.switchChatSession("load-b")
  await settle()
  assert.deepEqual(contents(), [])
  assert.equal(state().isTyping, false)
  assert.equal(state().historyState, "loading")
  waiting["load-b"](history(["user", "from B", 1]))
  await switching
  assert.deepEqual(contents(), ["from B"])
  assert.equal(state().historyState, "ready")
})

test("a chat that cannot be loaded is empty and can be tried again", async () => {
  show("from A")
  let broken = true
  api = () => {
    if (broken) throw new Error("no connection")
    return history(["user", "from B", 1])
  }
  await controller.switchChatSession("retry-b")
  assert.deepEqual(contents(), [])
  assert.equal(state().historyState, "failed")
  assert.equal(state().activeSessionId, "retry-b")
  broken = false
  await controller.retryChatHistory()
  assert.deepEqual(contents(), ["from B"])
  assert.equal(state().historyState, "ready")
})

test("switching twice mixes no chats", async () => {
  await controller.switchChatSession("fast-a")
  show("from A")
  const waiting = holdHistory()
  const toB = controller.switchChatSession("fast-b")
  await settle()
  const toC = controller.switchChatSession("fast-c")
  await settle()
  waiting["fast-c"](history(["user", "from C", 1]))
  await toC
  waiting["fast-b"](history(["user", "from B", 1]))
  await toB
  assert.deepEqual(contents(), ["from C"])
  api = () => history(["user", "from B", 1])
  await controller.switchChatSession("fast-b")
  assert.deepEqual(contents(), ["from B"])
})

test("a deleted chat is empty and not an error", async () => {
  show("from A")
  api = () => undefined
  await controller.switchChatSession("deleted-b")
  assert.deepEqual(contents(), [])
  assert.equal(state().historyState, "ready")
})

test("a reload that cannot load the chat does not forget it", async () => {
  const key = "picoclaw:last-session-id"
  controller.teardownChatStore()
  localStorage.setItem(key, "reload-a")
  chat.updateChatStore({
    activeSessionId: "reload-a",
    messages: [],
    hasHydratedActiveSession: false,
  })
  let broken = true
  api = () => {
    if (broken) throw new Error("no connection")
    return history(["user", "from A", 1])
  }
  controller.initializeChatStore()
  await settle()
  assert.equal(state().historyState, "failed")
  assert.equal(localStorage.getItem(key), "reload-a")
  assert.equal(socketOf("reload-a")?.sessionId, "reload-a")
  broken = false
  await controller.retryChatHistory()
  assert.deepEqual(contents(), ["from A"])
})

// Starts a turn in a stored chat. Its answer is half done.
async function startTurn(id) {
  api = () => history(["user", "old question", 1], ["assistant", "old", 2])
  await controller.switchChatSession(id)
  const socket = socketOf(id)
  socket.open(false)
  await settle()
  controller.sendChatMessage({ content: "question" })
  socket.turnState(true)
  socket.receive(
    "message.create",
    { message_id: "half", content: "The answer is" },
    1000_000_000_000,
  )
  return socket
}

const answered = (...more) =>
  history(
    ["user", "old question", 1],
    ["assistant", "old", 2],
    ["user", "question", "2026-01-01T00:00:00Z"],
    ...more,
  )

async function reconnect(id, active) {
  await controller.connectChat()
  socketOf(id).open(active)
  await settle()
  return socketOf(id)
}

test("an answer that ended while the connection was lost is complete", async () => {
  const socket = await startTurn("lost-a")
  socket.drop()
  assert.equal(state().isTyping, false)
  api = () =>
    answered(["assistant", "The answer is 42.", "2026-01-01T00:00:05Z"])
  await reconnect("lost-a", false)
  assert.deepEqual(contents(), [
    "old question",
    "old",
    "question",
    "The answer is 42.",
  ])
  assert.equal(state().isTyping, false)
  assert.equal(state().isTurnActive, false)
})

test("half an answer that was replaced does not stay", async () => {
  const socket = await startTurn("lost-b")
  socket.receive("message.create", {
    message_id: "call",
    content: "",
    kind: "tool_calls",
    tool_calls: [{ id: "1", function: { name: "exec", arguments: "{}" } }],
  })
  socket.drop()
  api = () => answered(["assistant", "Something else", "2026-01-01T00:00:05Z"])
  await reconnect("lost-b", false)
  assert.deepEqual(contents().slice(2), ["question", "Something else"])
})

test("a turn that still runs after a reconnect goes on", async () => {
  const socket = await startTurn("lost-c")
  socket.drop()
  api = () => answered()
  const next = await reconnect("lost-c", true)
  assert.equal(state().isTyping, true)
  next.receive("message.update", {
    message_id: "half",
    content: "The answer is 42.",
  })
  next.turnState(false)
  assert.deepEqual(contents().slice(2), ["question", "The answer is 42."])
  assert.equal(state().isTyping, false)
})

test("the final text can arrive before the history", async () => {
  const socket = await startTurn("lost-d")
  socket.drop()
  const waiting = holdHistory()
  const next = await reconnect("lost-d", true)
  next.receive("message.update", {
    message_id: "half",
    content: "The answer is 4",
  })
  waiting["lost-d"](
    answered(["assistant", "The answer is 42.", "2026-01-01T00:00:05Z"]),
  )
  await settle()
  next.receive("message.update", {
    message_id: "half",
    content: "The answer is 42.",
  })
  assert.deepEqual(contents().slice(2), ["question", "The answer is 42."])
})

test("messages that are not stored survive a reconnect", async () => {
  const socket = await startTurn("lost-e")
  socket.receive("message.update", {
    message_id: "half",
    content: "Provider error",
  })
  socket.turnState(false)
  socket.drop()
  api = () => answered()
  await reconnect("lost-e", false)
  assert.deepEqual(contents().slice(2), ["question", "Provider error"])
})

test("a failed refresh keeps the messages and can be tried again", async () => {
  const socket = await startTurn("lost-f")
  socket.drop()
  api = () => {
    throw new Error("no connection")
  }
  await reconnect("lost-f", false)
  assert.equal(state().historyState, "failed")
  assert.deepEqual(contents().slice(2), ["question", "The answer is"])
  api = () =>
    answered(["assistant", "The answer is 42.", "2026-01-01T00:00:05Z"])
  await controller.retryChatHistory()
  assert.deepEqual(contents().slice(2), ["question", "The answer is 42."])
})

test("a background chat whose connection was lost is refreshed", async () => {
  const socket = await startTurn("lost-g")
  await controller.newChatSession()
  socket.drop()
  api = () =>
    answered(["assistant", "The answer is 42.", "2026-01-01T00:00:05Z"])
  await controller.switchChatSession("lost-g")
  assert.deepEqual(contents().slice(2), ["question", "The answer is 42."])
})

test("an answer that ends while the page connects is not missed", async () => {
  // The history was read during the turn, and the connection came after it.
  api = () => history(["user", "question", 1])
  await controller.switchChatSession("late-a")
  api = () => history(["user", "question", 1], ["assistant", "done", 2])
  socketOf("late-a").open(false)
  await settle()
  assert.deepEqual(contents(), ["question", "done"])
})

test("a reload during a turn shows what has arrived so far, once", async () => {
  api = () => history(["user", "question", 1])
  await controller.switchChatSession("replay-a")
  const socket = socketOf("replay-a")
  socket.open(true)
  const thought = { message_id: "t", content: "Let me think", kind: "thought" }
  socket.receive("message.create", { ...thought, replay: true })
  assert.deepEqual(contents(), ["question", "Let me think"])
  assert.equal(state().messages[1].kind, "thought")
  assert.equal(state().isTyping, true)
  await settle()
  // The same connection can get both the running text and a replay of it.
  socket.receive("message.create", { ...thought, replay: true })
  socket.receive("message.update", { ...thought, content: "Let me think more" })
  assert.deepEqual(contents(), ["question", "Let me think more"])
})

test("a replay of an answer that is already stored is not shown twice", async () => {
  api = () =>
    history(
      ["user", "question", 1],
      ["assistant", "I will look it up.", "2026-01-01T00:00:05Z"],
    )
  await controller.switchChatSession("replay-b")
  const socket = socketOf("replay-b")
  socket.open(true)
  socket.receive(
    "message.create",
    { message_id: "a", content: "I will look it up.", replay: true },
    1000_000_000_000,
  )
  assert.deepEqual(contents(), ["question", "I will look it up."])
  await settle()
  assert.deepEqual(contents(), ["question", "I will look it up."])
})
