import assert from "node:assert/strict"
import { after, before, test } from "node:test"

import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"

import { sockets, startChat } from "./chat-harness.mjs"

let vite
let controller
let http
let card
let api
const visited = []

before(async () => {
  ;({ vite, controller } = await startChat())
  globalThis.location = {
    protocol: "http:",
    host: "localhost",
    pathname: "/",
    href: "http://localhost/",
    assign: (url) => visited.push(url),
  }
  http = await vite.ssrLoadModule("/src/api/http.ts")
  card = await vite.ssrLoadModule(
    "/src/components/config/signed-in-browsers-card.tsx",
  )
  api = await vite.ssrLoadModule("/src/api/browser-sessions.ts")
})

after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})

const now = new Date().toISOString()
const phone = {
  id: "p",
  name: "My <b>phone</b>",
  browser: "Chrome",
  system: "Android",
  device: "phone",
  ip: "192.168.1.20",
  this_computer: false,
  created_at: now,
  last_used_at: now,
  current: true,
}
const computer = {
  ...phone,
  id: "c",
  name: "",
  browser: "Edge",
  system: "Windows",
  device: "computer",
  ip: "127.0.0.1",
  this_computer: true,
  current: false,
}

const render = (list) => {
  const client = new QueryClient()
  client.setQueryData(["browser-sessions"], {
    sessions: [phone, computer],
    older_sign_ins_until: null,
    auto_sign_in: true,
    max_name_length: 40,
    open_on_this_computer: false,
    others_include_this_computer: true,
    ...list,
  })
  return renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(card.SignedInBrowsersCard),
    ),
  )
}

test("the list shows names as plain text and marks this browser", () => {
  const markup = render({})
  assert.match(markup, /My &lt;b&gt;phone&lt;\/b&gt;/)
  assert.match(markup, /Edge, Windows/)
  assert.match(markup, /192\.168\.1\.20/)
  assert.equal(markup.match(/This browser/g).length, 1)
  assert.equal(markup.match(/aria-label="Sign out /g).length, 2)
  assert.match(markup, />Sign out all others</)
  assert.match(markup, />Sign out all</)
  assert.doesNotMatch(markup, /before the update/)
})

test("the label fits the place where the list is looked at", () => {
  const onPhone = render({ open_on_this_computer: false })
  assert.equal(onPhone.match(/PicoClaw&#x27;s computer</g)?.length, 1)
  assert.doesNotMatch(onPhone, /This computer/)
  // The entry of this page still says that it was used here before.
  const here = render({
    open_on_this_computer: true,
    sessions: [{ ...computer, current: true }, phone],
  })
  assert.equal(here.match(/>This computer</g)?.length, 1)
  assert.doesNotMatch(here, /PicoClaw&#x27;s computer</)
  const moved = render({
    open_on_this_computer: false,
    sessions: [{ ...computer, current: true }],
  })
  assert.match(moved, />This browser</)
  assert.match(moved, /PicoClaw&#x27;s computer</)
})

test("the question warns when the computer will ask for the password", () => {
  const list = (others) => ({
    sessions: [phone, computer],
    others_include_this_computer: others,
  })
  const warns = api.includesPicoClawsComputer
  assert.equal(warns("all", list(false)), true)
  assert.equal(warns("others", list(true)), true)
  assert.equal(warns("others", list(false)), false)
  assert.equal(warns({ id: computer.id }, list(false)), true)
  assert.equal(warns({ id: phone.id }, list(true)), false)
})

test("sign-ins from before the update are explained while they can exist", () => {
  const markup = render({ older_sign_ins_until: "2027-01-25T00:00:00Z" })
  assert.match(markup, /Browsers signed in before the update/)
  // Nobody else is in the list, but there may be one.
  const alone = render({
    sessions: [phone],
    older_sign_ins_until: "2027-01-25T00:00:00Z",
  })
  assert.match(alone, />Sign out all others</)
  assert.doesNotMatch(render({ sessions: [phone] }), />Sign out all others</)
})

test("the card says whether this computer needs the password", () => {
  assert.match(render({}), /signs in its browser without the password/)
  assert.match(render({ auto_sign_in: false }), /asks for the password/)
})

test("a page that was signed out goes to the login and shows no errors", async () => {
  globalThis.fetch = async () =>
    Response.json({ error: "unauthorized" }, { status: 401 })
  let answered = 0
  for (let i = 0; i < 5; i += 1) {
    http.launcherFetch("/api/config").then(
      () => (answered += 1),
      () => (answered += 1),
    )
  }
  for (let i = 0; i < 20; i += 1) await new Promise(setImmediate)
  assert.deepEqual(visited, ["/launcher-login"])
  assert.equal(answered, 0, "nobody gets an error to show")
})

test("a chat that is cut off asks at once whether it is still signed in", async () => {
  const asked = []
  globalThis.fetch = async (url) => {
    asked.push(String(url))
    return Response.json({})
  }
  controller.initializeChatStore()
  await controller.connectChat()
  sockets.at(-1).open(false)
  asked.length = 0
  sockets.at(-1).drop()
  assert.ok(
    asked.some((url) => url.includes("/api/gateway/status")),
    asked.join(),
  )
})
