import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { toast } from "sonner"

import { startChat } from "./chat-harness.mjs"

const MB = 1024 * 1024
const t = (key, values = {}) =>
  [key, values.name, values.width, values.height]
    .filter((part) => part != null)
    .join(" ")

let vite
let shrink
let input
let notices

before(async () => {
  ;({ vite } = await startChat())
  for (const kind of ["error", "warning", "info"]) {
    toast[kind] = (text) => notices.push(`${kind}: ${text}`)
  }
  shrink = await vite.ssrLoadModule("/src/features/chat/shrink-image.ts")
  input = await vite.ssrLoadModule("/src/features/chat/attachment-input.ts")
  globalThis.FileReader = class {
    readAsDataURL(file) {
      this.result = `data:${file.type};size=${file.size}`
      setImmediate(() => this.onload())
    }
  }
})

after(() => vite?.close())

beforeEach(() => {
  notices = []
})

const file = (name, type, size, head = "") =>
  new File([head, new Uint8Array(size - head.length)], name, { type })

// Stands in for the picture functions of a browser. bytes is the size per pixel.
function codec({ width = 8000, height = 6000, alpha = false, bytes = {} }) {
  const calls = []
  return {
    calls,
    open: async () => ({
      width,
      height,
      close: () => calls.push("close"),
      draw: (w, h) => ({
        hasTransparency: () => alpha,
        encode: async (type) => {
          calls.push(`${type} ${w}x${h}`)
          return new Blob([new Uint8Array(w * h * (bytes[type] ?? 0.2))], {
            type,
          })
        },
      }),
    }),
  }
}

test("a large photo becomes a smaller JPEG with the same shape", async () => {
  const browser = codec({})
  const result = await shrink.shrinkImage(
    file("IMG_1.JPG", "image/jpeg", 9 * MB),
    7 * MB,
    browser,
  )
  assert.equal(result.file.type, "image/jpeg")
  assert.equal(result.file.name, "IMG_1.jpg")
  assert.deepEqual([result.width, result.height], [2560, 1920])
  assert.deepEqual(browser.calls, ["image/jpeg 2560x1920", "close"])
})

test("a portrait photo keeps its long side", async () => {
  const result = await shrink.shrinkImage(
    file("a.jpg", "image/jpeg", 9 * MB),
    7 * MB,
    codec({ width: 3000, height: 4000 }),
  )
  assert.deepEqual([result.width, result.height], [1920, 2560])
})

test("a photo is never made larger", async () => {
  const result = await shrink.shrinkImage(
    file("a.bmp", "image/bmp", 9 * MB),
    7 * MB,
    codec({ width: 2000, height: 1000 }),
  )
  assert.deepEqual([result.width, result.height], [2000, 1000])
})

test("a transparent picture stays a transparent PNG", async () => {
  const browser = codec({ alpha: true, bytes: { "image/png": 2.4 } })
  const result = await shrink.shrinkImage(
    file("logo.png", "image/png", 9 * MB),
    7 * MB,
    browser,
  )
  assert.equal(result.file.type, "image/png")
  assert.equal(result.file.name, "logo.png")
  assert.ok(result.file.size <= 7 * MB)
  assert.ok(browser.calls.every((call) => !call.includes("jpeg")))
})

test("a picture that stays too large is given back as too large", async () => {
  const result = await shrink.shrinkImage(
    file("noise.png", "image/png", 9 * MB),
    7 * MB,
    codec({ alpha: true, bytes: { "image/png": 9 } }),
  )
  assert.equal(result, null)
})

for (const [name, type, head] of [
  ["a.gif", "image/gif", "GIF89a"],
  ["a.webp", "image/webp", "RIFF    WEBPVP8X    ANIM"],
  ["a.png", "image/png", "\x89PNG    IHDR    acTL"],
]) {
  test(`a moving picture is not turned into a still one: ${name}`, async () => {
    const attachment = await input.buildChatAttachment(
      file(name, type, 9 * MB, head),
      name,
      t,
      { codec: codec({}) },
    )
    assert.equal(attachment, null)
    assert.deepEqual(notices, [`error: chat.animationTooLarge ${name}`])
  })
}

test("only photos over the limit are changed", async () => {
  const browser = codec({})
  const attachment = await input.buildChatAttachment(
    file("a.jpg", "image/jpeg", 7 * MB),
    "a.jpg",
    t,
    { codec: browser },
  )
  assert.equal(attachment.url, `data:image/jpeg;size=${7 * MB}`)
  assert.deepEqual(browser.calls, [])
  assert.deepEqual(notices, [])
})

test("the user is told that a smaller copy was added", async () => {
  const attachment = await input.buildChatAttachment(
    file("a.png", "image/png", 9 * MB),
    "a.png",
    t,
    { codec: codec({}) },
  )
  assert.equal(attachment.contentType, "image/jpeg")
  assert.equal(attachment.filename, "a.jpg")
  assert.match(attachment.url, /^data:image\/jpeg/)
  assert.deepEqual(notices, ["info: chat.imageShrunk a.png 2560 1920"])
})

const broken = {
  open: async () => {
    throw new Error("cannot decode")
  },
}

test("a photo that the browser cannot open is named", async () => {
  const attachment = await input.buildChatAttachment(
    file("a.jpg", "image/jpeg", 9 * MB),
    "a.jpg",
    t,
    { codec: broken },
  )
  assert.equal(attachment, null)
  assert.deepEqual(notices, ["error: chat.imageShrinkFailed a.jpg"])
})

test("a HEIC photo becomes a JPEG where the browser can open it", async () => {
  for (const heic of [
    file("IMG_2.HEIC", "", 2 * MB),
    file("IMG_2.heic", "image/heic", 2 * MB),
  ]) {
    notices = []
    const attachment = await input.buildChatAttachment(heic, heic.name, t, {
      codec: codec({}),
    })
    assert.equal(attachment.contentType, "image/jpeg")
    assert.equal(attachment.filename, "IMG_2.jpg")
    assert.deepEqual(notices, [`info: chat.imageConverted ${heic.name}`])
  }
})

test("elsewhere the user learns what to do with a HEIC photo", async () => {
  const attachment = await input.buildChatAttachment(
    file("IMG_2.HEIC", "", 2 * MB),
    "IMG_2.HEIC",
    t,
    { codec: broken },
  )
  assert.equal(attachment, null)
  assert.deepEqual(notices, ["error: chat.heicUnsupported IMG_2.HEIC"])
})
