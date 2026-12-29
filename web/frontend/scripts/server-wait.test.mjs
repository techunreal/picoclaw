import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let chat
let i18n
let socket

before(async () => {
  ;({ vite, chat, controller } = await startChat())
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
  chat.updateChatStore({ messages: [], hasHydratedActiveSession: true })
  await controller.connectChat()
  socket = sockets.at(-1)
  socket.open(false)
  socket.turnState(true)
})

const line = () => {
  const reason = chat.getChatState().serverWait
  return reason && i18n.t(`chat.serverWait.${reason}`)
}

test("the chat says why it waits, until it no longer does", () => {
  assert.equal(line(), undefined)
  socket.receive("server.wait", { reason: "busy" })
  assert.equal(line(), "The server is busy. Trying again…")
  socket.receive("server.wait", { reason: "graphics_card" })
  assert.equal(line(), "The graphics card is full. Trying again…")
  socket.receive("server.wait", { reason: "" })
  assert.equal(line(), undefined)
})

test("the line goes away with the turn, and a reason that is not known shows nothing", () => {
  socket.receive("server.wait", { reason: "busy" })
  socket.turnState(false)
  assert.equal(line(), undefined)
  socket.receive("server.wait", { reason: "something new" })
  assert.equal(line(), undefined)
})
