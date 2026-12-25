import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { startChat } from "./chat-harness.mjs"

// A phone can close the page while its camera is open and load it again afterwards.

let vite
let draft
let controller
const storage = new Map()

before(async () => {
  Object.defineProperty(globalThis, "sessionStorage", {
    value: {
      getItem: (key) => storage.get(key) ?? null,
      setItem: (key, value) => storage.set(key, String(value)),
      removeItem: (key) => storage.delete(key),
    },
    configurable: true,
  })
  ;({ vite, controller } = await startChat())
  draft = await vite.ssrLoadModule("/src/features/chat/draft.ts")
})

after(() => vite?.close())

const nothingLost = { files: [], wasChoosing: false }

beforeEach(async () => {
  await controller.newChatSession()
  draft.clearDraft()
  storage.clear()
})

// The memory of the page is gone, the storage of the tab stays.
function reload() {
  const kept = new Map(storage)
  draft.clearDraft()
  storage.clear()
  for (const [key, value] of kept) storage.set(key, value)
  return draft.restoreDraft()
}

test("the text is there again after the phone closed the page", () => {
  draft.setDraftInput("half a question")
  assert.deepEqual(reload(), nothingLost)
  assert.equal(draft.getDraft().input, "half a question")
})

test("a sent text does not come back", () => {
  draft.setDraftInput("sent")
  draft.clearDraft()
  assert.deepEqual(reload(), nothingLost)
  assert.equal(draft.getDraft().input, "")
})

test("files are not stored, but the user learns which ones are gone", () => {
  draft.setDraftInput("look")
  const url = "data:image/jpeg;base64,c2VjcmV0"
  draft.updateDraftItems(() =>
    draft.toDraftItems([{ type: "image", url, filename: "a.jpg" }]),
  )
  assert.ok(![...storage.values()].some((value) => value.includes("c2VjcmV0")))
  assert.deepEqual(reload(), { files: ["a.jpg"], wasChoosing: false })
  assert.deepEqual(draft.restoreDraft(), nothingLost, "told only once")
  assert.equal(draft.getDraft().input, "look")
})

test("going to another page of PicoClaw loses nothing", () => {
  draft.updateDraftItems(() =>
    draft.toDraftItems([{ type: "image", url: "data:,", filename: "a.jpg" }]),
  )
  assert.deepEqual(draft.restoreDraft(), nothingLost)
  assert.equal(draft.getDraft().items.length, 1)
})

test("a photo that was being taken is reported", () => {
  draft.setChoosingFile(true)
  assert.deepEqual(reload(), { files: [], wasChoosing: true })
  assert.deepEqual(reload(), nothingLost)
})

test("a choice that ended normally is not reported", () => {
  draft.setChoosingFile(true)
  draft.setChoosingFile(false)
  assert.deepEqual(reload(), nothingLost)
})

test("an incognito chat stores nothing, also not what was there before", async () => {
  draft.setDraftInput("before")
  await controller.newIncognitoChatSession()
  draft.setDraftInput("secret")
  assert.equal(storage.size, 0)
  draft.setChoosingFile(true)
  draft.updateDraftItems(() =>
    draft.toDraftItems([{ type: "file", url: "", filename: "secret.pdf" }]),
  )
  assert.ok(![...storage.values()].some((value) => value.includes("secret")))
})

test("signing out forgets the text", () => {
  draft.setDraftInput("private")
  draft.forgetStoredDraft()
  assert.equal(storage.size, 0)
})

test("a browser without storage still works", () => {
  const { sessionStorage } = globalThis
  Object.defineProperty(globalThis, "sessionStorage", {
    get: () => {
      throw new Error("blocked")
    },
    configurable: true,
  })
  try {
    draft.setDraftInput("typed")
    assert.equal(draft.getDraft().input, "typed")
    assert.deepEqual(draft.restoreDraft(), nothingLost)
  } finally {
    Object.defineProperty(globalThis, "sessionStorage", {
      value: sessionStorage,
      configurable: true,
    })
  }
})
