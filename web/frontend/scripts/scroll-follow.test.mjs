import assert from "node:assert/strict"
import path from "node:path"
import { after, before, beforeEach, mock, test } from "node:test"
import { fileURLToPath } from "node:url"

import { createServer } from "vite"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")

let vite
let ScrollFollower
let animations = []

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
  animations = []
  globalThis.requestAnimationFrame = (step) => animations.push(step)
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
    for (const step of animations.splice(0)) step()
    this.follower.handleResize()
  }
  wheelUp(pixels) {
    this.follower.userGesture("up")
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
  page.follower.userGesture("up")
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
  page.follower.userGesture("up")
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

test("the button shows only well above the end, and not while following", () => {
  const page = longChat()
  assert.equal(page.follower.isButtonVisible(), false)
  page.wheelUp(60)
  assert.equal(page.follower.isButtonVisible(), false)
  page.wheelUp(60)
  assert.equal(page.follower.isButtonVisible(), true)
  page.scrollTop += 120
  page.frame()
  assert.equal(page.follower.isButtonVisible(), false)
  page.grow(400) // following: the page is far from the end until the frame ends
  assert.equal(page.follower.isButtonVisible(), false)
})

test("the button comes when the answer grows below a page that stays", () => {
  const page = longChat()
  page.wheelUp(20)
  assert.equal(page.follower.isButtonVisible(), false)
  page.grow(100)
  page.frame()
  assert.equal(page.follower.isButtonVisible(), true)
})

test("the button moves smoothly to an end that keeps moving away", () => {
  const page = longChat()
  page.wheelUp(900)
  let top = page.scrollTop
  page.follower.follow(true)
  assert.equal(page.scrollTop, top)
  assert.equal(page.follower.isButtonVisible(), false)
  let steps = 0
  for (; steps < 60 && (steps === 0 || page.distance > 0); steps += 1) {
    mock.timers.tick(16)
    page.grow(24) // a fast answer
    page.frame()
    assert.ok(page.scrollTop >= top)
    assert.ok(page.scrollTop - top < 400, "no jump")
    top = page.scrollTop
  }
  assert.ok(steps > 5 && steps < 30, `${steps} frames`)
  page.grow(50)
  page.frame()
  assert.equal(page.distance, 0)
  assert.equal(page.follower.isFollowing(), true)
})

test("the user can stop the smooth movement", () => {
  const page = longChat()
  page.wheelUp(900)
  page.follower.follow(true)
  for (let i = 0; i < 4; i += 1) {
    mock.timers.tick(16)
    page.frame()
  }
  page.wheelUp(100)
  const top = page.scrollTop
  for (let i = 0; i < 60; i += 1) {
    mock.timers.tick(16)
    page.frame()
  }
  assert.equal(page.scrollTop, top)
  assert.equal(page.follower.isButtonVisible(), true)
})

test("the end that the user went to counts, though the answer grew", () => {
  const page = longChat()
  page.wheelUp(900)
  page.follower.userGesture("down") // the End key
  const end = page.max
  for (let i = 0; i < 6; i += 1) {
    mock.timers.tick(16)
    page.grow(40)
    page.scrollTop = Math.min(end, page.scrollTop + 150)
    page.frame()
  }
  assert.equal(page.follower.isFollowing(), true)
  assert.equal(page.distance, 0)
})

test("passing an old end much later does not start following", () => {
  const page = longChat()
  page.wheelUp(900)
  page.follower.userGesture("down")
  page.scrollTop += 100
  page.frame()
  mock.timers.tick(5000)
  page.grow(3000)
  page.scrollTop += 900
  page.frame()
  assert.equal(page.follower.isFollowing(), false)
})

// The user opens or closes a box; the page draws it before the next frame. The
// browser may keep the text below the box in place and move its header instead.
function toggleBox(page, growth, headerMoves = false) {
  page.follower.holdStart(false) // a click with the mouse
  page.follower.holdEnd()
  const top = page.scrollTop
  page.follower.userToggle(() => ({ growth, shift: top - page.scrollTop }))
  page.grow(growth)
  if (headerMoves) page.scrollTop += growth
}

test("a box that the user opens keeps the page where it is", () => {
  const page = longChat()
  const top = page.scrollTop
  toggleBox(page, 300)
  page.frame()
  assert.equal(page.scrollTop, top)
  assert.equal(page.follower.isFollowing(), false)
  assert.equal(page.follower.isButtonVisible(), true)
  mock.timers.tick(5000)
  page.frame()
  assert.equal(page.scrollTop, top)
})

test("also while an answer arrives, in the same frame and later", () => {
  const page = longChat()
  const top = page.scrollTop
  page.grow(24)
  page.follower.handleResize()
  toggleBox(page, 300)
  page.grow(24)
  page.frame()
  for (let i = 0; i < 5; i += 1) {
    page.grow(24)
    page.frame()
  }
  assert.equal(page.scrollTop, top + 24)
  assert.equal(page.follower.isButtonVisible(), true)
})

test("the button also shows after a small box", () => {
  const page = longChat()
  toggleBox(page, 40)
  page.frame()
  assert.equal(page.follower.isFollowing(), false)
  assert.equal(page.follower.isButtonVisible(), true)
  page.follower.follow()
  assert.equal(page.distance, 0)
  page.wheelUp(40) // for the user's own scrolling the 100 pixels still count
  assert.equal(page.follower.isButtonVisible(), false)
})

test("closing a box does not stop following", () => {
  const page = longChat()
  toggleBox(page, -300)
  page.grow(24) // the answer goes on before the scroll event comes
  page.frame()
  assert.equal(page.follower.isFollowing(), true)
  assert.equal(page.distance, 0)
})

test("closing the box again continues at the end", () => {
  const page = longChat()
  toggleBox(page, 300)
  page.frame()
  toggleBox(page, -300)
  page.frame()
  assert.equal(page.follower.isFollowing(), true)
  assert.equal(page.follower.isButtonVisible(), false)
  page.grow(100)
  page.frame()
  assert.equal(page.distance, 0)
})

test("a box above the end does not change where a reader is", () => {
  const page = longChat()
  page.wheelUp(700)
  const top = page.scrollTop
  toggleBox(page, 300)
  page.frame()
  toggleBox(page, -300)
  page.frame()
  assert.equal(page.scrollTop, top)
  assert.equal(page.follower.isFollowing(), false)
})

test("a box that adds nothing keeps following", () => {
  const page = longChat()
  page.follower.userToggle(() => ({ growth: 0, shift: 0 }))
  page.grow(24)
  page.frame()
  assert.equal(page.distance, 0)
})

test("a box opened during the smooth movement ends it", () => {
  const page = longChat()
  page.wheelUp(900)
  page.follower.follow(true)
  mock.timers.tick(100)
  page.frame()
  const top = page.scrollTop
  toggleBox(page, 300)
  for (let i = 0; i < 30; i += 1) {
    page.frame()
    mock.timers.tick(16)
  }
  assert.equal(page.scrollTop, top)
})

test("the header stays even if the browser keeps the text below in place", () => {
  const page = longChat()
  const top = page.scrollTop
  toggleBox(page, 45, true)
  page.frame()
  page.frame()
  assert.equal(page.scrollTop, top)
  assert.equal(page.follower.isFollowing(), false)
  assert.equal(page.follower.isButtonVisible(), true)
  toggleBox(page, -45)
  page.frame()
  assert.equal(page.follower.isFollowing(), true)

  page.wheelUp(700)
  const reading = page.scrollTop
  toggleBox(page, 300, true)
  page.frame()
  page.frame()
  assert.equal(page.scrollTop, reading)
  toggleBox(page, -300, true)
  page.frame()
  assert.equal(page.scrollTop, reading)
})

// A row that appears above the chat moves it down and makes it smaller.
test("something new above the chat does not move the text that is read", () => {
  const page = new FakeScroller()
  page.grow(2000)
  page.frame()
  page.follower.userGesture("up")
  page.scrollTop = 700
  page.frame()
  const bar = (height) => {
    page.clientHeight -= height
    page.scrollTop = page.top
    page.follower.handleResize(height)
    page.frame()
  }
  bar(44)
  assert.equal(page.top, 744)
  assert.equal(page.follower.isFollowing(), false)
  bar(-44)
  assert.equal(page.top, 700)

  // At the end, the chat stays at its end.
  page.follower.follow()
  bar(44)
  assert.equal(page.distance, 0)
  bar(-44)
  assert.equal(page.distance, 0)
})
