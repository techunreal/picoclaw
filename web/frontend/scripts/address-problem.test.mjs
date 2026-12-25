import assert from "node:assert/strict"
import { after, before, test } from "node:test"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
const shown = []
let http

before(async () => {
  ;({ vite, controller } = await startChat())
  http = await vite.ssrLoadModule("/src/api/http.ts")
  http.onAddressProblem((message) => shown.push(message))
  controller.initializeChatStore()
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const until = async (done) => {
  const end = Date.now() + 30_000
  while (!done()) {
    if (Date.now() > end) throw new Error("did not happen")
    await new Promise((resolve) => setTimeout(resolve, 5))
  }
}

test("a chat that the launcher refuses says why, once", async () => {
  const asked = []
  globalThis.fetch = async (url) => {
    if (String(url).includes("connection-check")) {
      asked.push(url)
      return Response.json({
        allowed: false,
        message: "add it to Allow Origins",
      })
    }
    return Response.json({})
  }
  controller.disconnectChat()
  controller.initializeChatStore()
  await controller.connectChat()
  await until(() => sockets.length > 0)
  sockets.at(-1).drop()
  await until(() => shown.includes("add it to Allow Origins"))
  sockets.at(-1).drop()
  assert.equal(asked.length, 1)
})

test("a refused request shows the text of the launcher", async () => {
  globalThis.fetch = async () =>
    Response.json(
      { error: "came from another page" },
      { status: 403, headers: { "X-Picoclaw-Refused": "origin" } },
    )
  const res = await http.launcherFetch("/api/config", { method: "PUT" })
  assert.equal(res.status, 403)
  await until(() => shown.includes("came from another page"))
  assert.deepEqual(await res.json(), { error: "came from another page" })
})
