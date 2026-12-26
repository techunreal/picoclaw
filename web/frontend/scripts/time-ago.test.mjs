import assert from "node:assert/strict"
import { readFileSync, readdirSync } from "node:fs"
import path from "node:path"
import { after, afterEach, before, beforeEach, test } from "node:test"
import { fileURLToPath } from "node:url"

import { startChat } from "./chat-harness.mjs"

const MINUTE = 60_000
// What the clock of PicoClaw's computer says when a test starts.
const SERVER = Date.parse("2026-12-26T12:00:00Z")
const RealDate = Date
const realFetch = globalThis.fetch
const realNow = performance.now.bind(performance)

let vite
let controller
let http
let time
let deviceIsAheadBy = 0
let passed = 0

/** The clock of the device, which can be wrong and can be changed at any time. */
class DeviceDate extends RealDate {
  constructor(...args) {
    if (args.length) super(...args)
    else super(DeviceDate.now())
  }
  static now() {
    return SERVER + passed + deviceIsAheadBy
  }
}

const answer = async (headers) => {
  globalThis.fetch = async () => Response.json({}, { headers })
  await http.launcherFetch("/api/anything")
}
const serverSays = (ms) => answer({ Date: new RealDate(ms).toUTCString() })
const ago = (ms) => time.timeAgo(new RealDate(SERVER - ms).toISOString())

before(async () => {
  ;({ vite, controller } = await startChat())
})
after(async () => {
  controller?.teardownChatStore()
  await vite?.close()
})
beforeEach(async () => {
  // Every test starts as a page that was just opened.
  vite.moduleGraph.invalidateAll()
  time = await vite.ssrLoadModule("/src/lib/time-ago.ts")
  http = await vite.ssrLoadModule("/src/api/http.ts")
  await vite.ssrLoadModule("/src/i18n/index.ts")
  passed = 0
  globalThis.Date = DeviceDate
  performance.now = () => 5000 + passed
})
afterEach(() => {
  globalThis.Date = RealDate
  globalThis.fetch = realFetch
  performance.now = realNow
  deviceIsAheadBy = 0
})

for (const minutes of [-10, 0, 10]) {
  test(`the clock of the device is ${minutes} minutes ahead`, async () => {
    deviceIsAheadBy = minutes * MINUTE
    await serverSays(SERVER)
    assert.equal(ago(0), "a few seconds ago")
    assert.equal(ago(5 * MINUTE), "5 minutes ago")
    assert.equal(ago(3 * 60 * MINUTE), "3 hours ago")
  })
}

test("a time that is a moment ahead is not shown as the future", async () => {
  // The Date header has no milliseconds, so what was just used seems to be later.
  await serverSays(SERVER)
  assert.equal(ago(-900), "a few seconds ago")
  assert.equal(ago(-20 * MINUTE), "a few seconds ago")
})

test("time goes on while the page is open, whatever the device's clock does", async () => {
  await serverSays(SERVER)
  passed = 7 * MINUTE
  assert.equal(ago(0), "7 minutes ago")
  deviceIsAheadBy = -60 * MINUTE
  assert.equal(ago(0), "7 minutes ago")
})

test("the next answer corrects the time after the device has slept", async () => {
  await serverSays(SERVER)
  // performance.now() can stand still while a phone sleeps.
  await serverSays(SERVER + 30 * MINUTE)
  assert.equal(ago(0), "30 minutes ago")
})

test("without a usable Date header nothing fails and nothing is in the future", async () => {
  deviceIsAheadBy = -10 * MINUTE
  for (const headers of [{}, { Date: "" }, { Date: "yesterday-ish" }]) {
    await answer(headers)
    assert.equal(ago(0), "a few seconds ago")
    assert.equal(ago(5 * MINUTE), "a few seconds ago")
    assert.equal(ago(15 * MINUTE), "5 minutes ago")
  }
  // A good answer counts, and a later bad one does not spoil it.
  await serverSays(SERVER)
  await answer({ Date: "yesterday-ish" })
  await answer({})
  assert.equal(ago(5 * MINUTE), "5 minutes ago")
})

test("an answer that may come from the browser's cache does not set the clock", async () => {
  await serverSays(SERVER)
  await answer({
    Date: new RealDate(SERVER - 60 * MINUTE).toUTCString(),
    "Last-Modified": new RealDate(SERVER - 90 * MINUTE).toUTCString(),
  })
  assert.equal(ago(5 * MINUTE), "5 minutes ago")
})

test("no page compares with the clock of the device", () => {
  const src = path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    "../src",
  )
  const users = readdirSync(src, { recursive: true })
    .filter((file) => /\.tsx?$/.test(file))
    .filter((file) =>
      /\.(fromNow|toNow)\(/.test(readFileSync(path.join(src, file), "utf8")),
    )
  assert.deepEqual(users, [])
})
