import assert from "node:assert/strict"
import { after, before, test } from "node:test"

import { startChat } from "./chat-harness.mjs"

let vite
let follow

before(async () => {
  ;({ vite } = await startChat())
  ;({ followLauncherRestart: follow } = await vite.ssrLoadModule(
    "/src/lib/launcher-restart.ts",
  ))
})

after(() => vite?.close())

const started = (values) => ({
  status: "restarting",
  instance: "old",
  current_port: 18800,
  port: 18800,
  this_computer_only: false,
  ...values,
})

const down = () => {
  throw new TypeError("Failed to fetch")
}
const status = (body) => () => Response.json(body)
const code = (value) => () => new Response("{}", { status: value })

// A page with its own clock. `answers` are used one by one, the last one stays.
function page(url, answers, elsewhere = [down]) {
  let clock = 0
  const next = (list) => (list.length > 1 ? list.shift() : list[0])()
  const requests = []
  return {
    requests,
    elapsed: () => clock,
    location: new URL(url),
    now: () => clock,
    sleep: async (ms) => void (clock += ms),
    fetch: async (target) => {
      requests.push(target)
      return target.startsWith("/") ? next(answers) : next(elsewhere)
    },
  }
}

const phone = "http://192.168.1.20:18800/config?tab=system"

test("the page waits for the new launcher and stays where it is", async () => {
  const p = page(phone, [
    status({ instance: "old", restarting: true }),
    down,
    code(502),
    status({ instance: "new", restarting: false }),
  ])
  assert.deepEqual(await follow(started(), p), { type: "done", url: phone })
  assert.equal(p.elapsed(), 4000)
})

test("the page follows to another port on the same address", async () => {
  const p = page(phone, [down], [down, () => new Response("")])
  assert.deepEqual(await follow(started({ port: 18900 }), p), {
    type: "done",
    url: "http://192.168.1.20:18900/config?tab=system",
  })
  assert.ok(p.requests.includes("http://192.168.1.20:18900/api/auth/status"))
})

test("behind a reverse proxy the address does not change", async () => {
  const p = page("https://claw.example/", [
    down,
    status({ instance: "new", restarting: false }),
  ])
  const outcome = await follow(
    started({ port: 18900, this_computer_only: true }),
    p,
  )
  assert.deepEqual(outcome, { type: "done", url: "https://claw.example/" })
  assert.ok(p.requests.every((target) => target.startsWith("/")))
})

test("the old launcher that comes back says why", async () => {
  const p = page(phone, [
    down,
    status({ instance: "old", restarting: true }),
    status({ instance: "old", restarting: false, error: "bad key" }),
  ])
  assert.deepEqual(await follow(started({ port: 18900 }), p), {
    type: "failed",
    error: "bad key",
  })
})

test("a phone learns that network access was turned off", async () => {
  const p = page(phone, [down])
  assert.deepEqual(await follow(started({ this_computer_only: true }), p), {
    type: "unreachable",
    reason: "network-off",
    localUrl: "http://localhost:18800",
  })
  assert.ok(p.elapsed() <= 60_000)
})

test("turning network access off does not matter on the computer itself", async () => {
  for (const host of ["localhost", "127.0.0.1", "[::1]"]) {
    const p = page(`http://${host}:18800/`, [
      down,
      status({ instance: "new", restarting: false }),
    ])
    const outcome = await follow(started({ this_computer_only: true }), p)
    assert.equal(outcome.type, "done", host)
  }
})

test("a device outside the allowed networks and a launcher that stays away", async () => {
  const blocked = await follow(started(), page(phone, [down, code(403)]))
  assert.equal(blocked.reason, "blocked")
  const p = page(phone, [down])
  assert.equal((await follow(started(), p)).reason, "timeout")
  assert.ok(p.elapsed() <= 150_000)
})

test("a launcher that asks for the password again is a new one", async () => {
  const outcome = await follow(started(), page(phone, [down, code(401)]))
  assert.equal(outcome.type, "done")
})
