import assert from "node:assert/strict"
import path from "node:path"
import { after, before, beforeEach, test } from "node:test"
import { fileURLToPath } from "node:url"

import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"
import { createServer } from "vite"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")

let vite
let useSpeech
let speaking // what the browser's own voice is reading
let playable
let serverWorks
let errors

before(async () => {
  globalThis.window = globalThis
  globalThis.localStorage = { getItem: () => null, setItem() {} }
  globalThis.location = new URL("http://localhost/")
  globalThis.document = { documentElement: { lang: "en" } }
  globalThis.SpeechSynthesisUtterance = class {
    constructor(text) {
      this.text = text
    }
  }
  globalThis.speechSynthesis = {
    getVoices: () => [],
    cancel: () => (speaking = null),
    speak: (utterance) => (speaking = utterance.text),
  }
  globalThis.Audio = class {
    pause() {}
    async play() {
      if (!playable) throw new Error("not allowed")
      queueMicrotask(() => this.onended())
    }
  }
  globalThis.fetch = async () =>
    serverWorks
      ? new Response(new Blob(["RIFF"]))
      : new Response("{}", { status: 500 })

  vite = await createServer({
    root,
    configFile: false,
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: { alias: { "@": path.join(root, "src") } },
  })
  ;({ useSpeech } = await vite.ssrLoadModule("/src/hooks/use-speech.ts"))
})

after(() => vite?.close())

beforeEach(() => {
  speaking = null
  playable = true
  serverWorks = true
  errors = []
})

function speech() {
  let hook
  renderToStaticMarkup(
    createElement(() => {
      hook = useSpeech({ onError: (message) => errors.push(message) })
      return null
    }),
  )
  return hook
}

test("the browser reads the text when the audio cannot be played", async () => {
  playable = false
  await speech().speak("Hello there")
  assert.equal(speaking, "Hello there")
  assert.deepEqual(errors, [])
})

test("the browser reads the text when there is no audio", async () => {
  serverWorks = false
  await speech().speak("Hello there")
  assert.equal(speaking, "Hello there")
})

test("the browser stays silent when the audio plays", async () => {
  await speech().speak("Hello there")
  assert.equal(speaking, null)
  assert.deepEqual(errors, [])
})
