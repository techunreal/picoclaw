import assert from "node:assert/strict"
import { after, before, beforeEach, test } from "node:test"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"
import { toast } from "sonner"

import { startChat } from "./chat-harness.mjs"

const MB = 1024 * 1024
const t = (key, values = {}) =>
  [key, values.name, values.count].filter((part) => part != null).join(" ")

let vite
let draft
let ChatComposer
let notices
let upload

before(async () => {
  ;({ vite } = await startChat())
  globalThis.FileReader = class {
    readAsDataURL(file) {
      file.arrayBuffer().then(
        (data) => {
          const base64 = Buffer.from(data).toString("base64")
          this.result = `data:${file.type};base64,${base64}`
          this.onload()
        },
        (error) => {
          this.error = error
          this.onerror()
        },
      )
    }
  }
  for (const kind of ["error", "warning", "info"]) {
    toast[kind] = (text) => notices.push(`${kind}: ${text}`)
  }
  draft = await vite.ssrLoadModule("/src/features/chat/draft.ts")
  ;({ ChatComposer } = await vite.ssrLoadModule(
    "/src/components/chat/chat-composer.tsx",
  ))
})

after(() => vite?.close())

beforeEach(() => {
  notices = []
  upload = async (form) => ({
    ok: true,
    json: async () => ({ filename: form.get("file").name, text: "text" }),
  })
  globalThis.fetch = (_url, init) => upload(init.body)
  draft.clearDraft()
})

const file = (name, type = "", size = 8) =>
  new File([new Uint8Array(size)], name, { type })
const photo = (name) => file(name, "image/jpeg")
const names = () =>
  draft.getDraft().items.map((item) => item.attachment?.filename ?? "preparing")

const compose = (props) =>
  renderToStaticMarkup(
    createElement(ChatComposer, {
      input: "",
      items: [],
      inputDisabledReason: null,
      canSend: false,
      ...props,
    }),
  )
const tagOf = (markup, tag, label = "") =>
  markup.match(new RegExp(`<${tag}[^>]*${label}[^>]*>`))?.[0] ?? ""

for (const reason of [
  "websocketDisconnected",
  "websocketConnecting",
  "gatewayUnknown",
  "gatewayStopped",
  "noDefaultModel",
]) {
  test(`only sending waits for the connection: ${reason}`, () => {
    const markup = compose({ inputDisabledReason: reason, input: "kept" })
    assert.doesNotMatch(tagOf(markup, "textarea"), / disabled=""/)
    const attach = tagOf(markup, "button", 'aria-label="Add files"')
    assert.ok(attach)
    assert.doesNotMatch(attach, / disabled=""/)
    const send = tagOf(markup, "button", 'aria-label="Send message"')
    assert.match(send, / disabled=""/)
    assert.match(send, / title="[^"]+"/)
  })
}

test("a chosen photo is added, whatever the connection does", async () => {
  await draft.addFilesToDraft([photo("a.jpg")], t)
  assert.deepEqual(names(), ["a.jpg"])
  assert.match(draft.getDraft().items[0].attachment.url, /^data:image\/jpeg/)
  assert.deepEqual(notices, [])
})

test("a photo is shown as soon as it was chosen", async () => {
  const added = draft.addFilesToDraft([photo("a.jpg")], t)
  assert.deepEqual(names(), ["preparing"])
  await added
  assert.deepEqual(names(), ["a.jpg"])
})

test("every file that is not added is named", async () => {
  await draft.addFilesToDraft(
    [
      file("setup.exe"),
      file("empty.jpg", "image/jpeg", 0),
      file("big.pdf", "application/pdf", 11 * MB),
    ],
    t,
  )
  assert.deepEqual(names(), [])
  assert.deepEqual(notices, [
    "error: chat.unsupportedFile setup.exe",
    "error: chat.emptyFile empty.jpg",
    "error: chat.fileTooLarge big.pdf",
  ])
})

test("two selections at the same time lose nothing without a word", async () => {
  await Promise.all([
    draft.addFilesToDraft(["1", "2", "3"].map(photo), t),
    draft.addFilesToDraft(["4", "5", "6", "7"].map(photo), t),
  ])
  assert.deepEqual(names(), ["1", "2", "3", "4", "5"])
  assert.deepEqual(notices, ["error: chat.attachmentsNotAdded 6, 7 5"])
})

test("a photo that cannot be read is named", async () => {
  const broken = photo("cloud.jpg")
  broken.arrayBuffer = () => Promise.reject(new Error("gone"))
  await draft.addFilesToDraft([broken, photo("ok.jpg")], t)
  assert.deepEqual(names(), ["ok.jpg"])
  assert.deepEqual(notices, ["error: chat.imageReadFailed cloud.jpg"])
})

test("a document waits until PicoClaw can be reached again", async () => {
  let attempts = 0
  const answer = upload
  upload = async (form) => {
    attempts += 1
    if (attempts < 3) throw new TypeError("Failed to fetch")
    return answer(form)
  }
  await draft.addFilesToDraft([file("a.pdf")], t, { retryDelay: 1 })
  assert.equal(attempts, 3)
  assert.deepEqual(names(), ["a.pdf"])
  assert.deepEqual(notices, [])
})

test("a document that cannot be read in time is named", async () => {
  upload = async () => {
    throw new TypeError("Failed to fetch")
  }
  await draft.addFilesToDraft([file("a.pdf")], t, {
    retryDelay: 1,
    retries: 2,
  })
  assert.deepEqual(names(), [])
  assert.deepEqual(notices, ["error: chat.fileNeedsConnection a.pdf"])
})

test("a file that is removed while it is prepared does not come back", async () => {
  let finish
  upload = (form) =>
    new Promise((resolve) => {
      finish = () =>
        resolve({
          ok: true,
          json: async () => ({ filename: form.get("file").name, text: "x" }),
        })
    })
  const added = draft.addFilesToDraft([file("a.pdf")], t)
  while (!finish) await new Promise((resolve) => setImmediate(resolve))
  draft.removeDraftItem(draft.getDraft().items[0].id)
  finish()
  await added
  assert.deepEqual(names(), [])
  assert.deepEqual(notices, [])
})

test("sending waits for files that are still prepared", async () => {
  const added = draft.addFilesToDraft([photo("a.jpg")], t)
  assert.equal(draft.isDraftReady(draft.getDraft()), false)
  await added
  assert.equal(draft.isDraftReady(draft.getDraft()), true)
  draft.clearDraft()
  assert.equal(draft.isDraftReady(draft.getDraft()), false)
  draft.setDraftInput("  ")
  assert.equal(draft.isDraftReady(draft.getDraft()), false)
  draft.setDraftInput("hi")
  assert.equal(draft.isDraftReady(draft.getDraft()), true)
})
