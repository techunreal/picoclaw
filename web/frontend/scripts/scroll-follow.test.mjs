import assert from "node:assert/strict"
import path from "node:path"
import { after, before, beforeEach, mock, test } from "node:test"
import { fileURLToPath } from "node:url"

import { createServer } from "vite"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")

let vite
let ScrollFollower

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: { alias: { "@": path.join(root, "src") } },
  })
  ;({ ScrollFollower } = await vite.ssrLoadModule(
    "/src/features/chat/scroll-follow.ts",
  ))
})

after(() => vite?.close())

beforeEach(() => {
  mock.timers.reset()
  mock.timers.enable({ apis: ["setTimeout", "Date"] })
})

// Behaves like a scrolling element: the position is limited by the sizes, and
// the scroll event comes later than the movement, when flush() is called.
class FakeScroller {
  top = 0
  scrollHeight = 500
  clientHeight = 500
  pending = false

  constructor() {
    this.follower = new ScrollFollower()
    this.follower.attach(this)
    this.follower.handleResize()
  }
  get max() {
    return Math.max(0, this.scrollHeight - this.clientHeight)
  }
  get scrollTop() {
    return this.top
  }
  set scrollTop(value) {
    const next = Math.min(this.max, Math.max(0, value))
    if (next !== this.top) this.pending = true
    this.top = next
  }
  get distance() {
    return this.max - this.top
  }
  // Content changed, but the page has not drawn a frame yet.
  grow(pixels) {
    this.scrollHeight += pixels
    this.scrollTop = this.top
  }
  // One frame of a browser: scroll events first, then size observers.
  frame() {
    if (this.pending) {
      this.pending = false
      this.follower.handleScroll()
    }
    this.follower.handleResize()
  }
  wheelUp(pixels) {
    this.follower.userGesture()
    this.scrollTop = this.top - pixels
    this.frame()
  }
}

function longChat() {
  const page = new FakeScroller()
  page.grow(2000)
  page.frame()
  page.frame()
  assert.equal(page.distance, 0)
  return page
}

test("content that comes before the scroll event does not stop following", () => {
  const page = longChat()
  for (let i = 0; i < 20; i += 1) {
    page.grow(24) // the page moves down, its scroll event is still on the way
    page.follower.handleResize()
    page.grow(38) // the row with the message buttons
    page.frame()
    assert.equal(page.follower.isFollowing(), true)
    assert.equal(page.distance, 0)
  }
})

test("an image that loads late does not leave the page above the end", () => {
  const page = new FakeScroller()
  page.grow(182)
  page.follower.handleResize()
  page.grow(320)
  page.frame()
  page.frame()
  assert.equal(page.distance, 0)
})

test("a smaller page that grows again at once is not a user movement", () => {
  const page = longChat()
  page.grow(-60) // the typing indicator goes, the browser moves the page up
  page.grow(200) // and the answer comes
  page.frame()
  assert.equal(page.follower.isFollowing(), true)
  assert.equal(page.distance, 0)
})

test("a taller message box keeps the end visible", () => {
  const page = longChat()
  page.clientHeight -= 120
  page.frame()
  assert.equal(page.distance, 0)
})

test("the user stops following by scrolling up, even a little", () => {
  const page = longChat()
  page.wheelUp(4)
  const top = page.scrollTop
  for (let i = 0; i < 5; i += 1) {
    page.grow(100)
    page.frame()
    mock.timers.tick(1000)
  }
  assert.equal(page.follower.isFollowing(), false)
  assert.equal(page.scrollTop, top)
})

test("scrolling up while text arrives in the same frame stops following", () => {
  const page = longChat()
  page.follower.userGesture()
  page.scrollTop -= 80
  page.grow(24)
  page.frame()
  assert.equal(page.follower.isFollowing(), false)
})

test("a movement up without a known gesture also counts", () => {
  // For example the browser's own search in the page.
  const page = longChat()
  page.scrollTop -= 400
  page.frame()
  assert.equal(page.follower.isFollowing(), false)
})

test("dragging the scroll bar stops following while text arrives", () => {
  const page = longChat()
  page.follower.holdStart(true)
  mock.timers.tick(5000) // held for long before it moves
  page.scrollTop -= 300
  page.grow(24)
  page.frame()
  page.follower.holdEnd()
  assert.equal(page.follower.isFollowing(), false)
})

test("a gesture that does not move the page only pauses following", () => {
  // The wheel over a code block or the arrow keys in the message box.
  const page = longChat()
  page.follower.userGesture()
  page.grow(50)
  page.frame()
  mock.timers.tick(1000)
  assert.equal(page.follower.isFollowing(), true)
  assert.equal(page.distance, 0)
})

test("reaching the end again continues following", () => {
  const page = longChat()
  page.wheelUp(500)
  page.scrollTop += 300
  page.frame()
  assert.equal(page.follower.isFollowing(), false)
  page.scrollTop += 195
  page.frame()
  assert.equal(page.follower.isFollowing(), true)
  page.grow(100)
  page.frame()
  assert.equal(page.distance, 0)
})

test("sending a message goes to the end from anywhere", () => {
  const page = longChat()
  page.wheelUp(900)
  page.follower.follow()
  assert.equal(page.distance, 0)
  page.grow(100)
  page.frame()
  assert.equal(page.distance, 0)
})
