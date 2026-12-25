import path from "node:path"
import { fileURLToPath } from "node:url"

import { createServer } from "vite"

// Runs the real chat controller against a fake WebSocket and a fake API.
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")

export const sockets = []

export class FakeWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSED = 3
  readyState = FakeWebSocket.CONNECTING
  bufferedAmount = 0
  sent = []
  /** Pings that wait for an answer. The gateway answers after what was sent before. */
  pings = []

  constructor(url) {
    this.url = url
    this.sessionId = new URL(url).searchParams.get("session_id")
    sockets.push(this)
  }
  open(active) {
    this.readyState = FakeWebSocket.OPEN
    this.onopen?.()
    this.turnState(active)
  }
  send(data) {
    // Like a browser, which hands the bytes over a moment later.
    this.bufferedAmount += data.length
    const message = JSON.parse(data)
    if (message.type === "ping") this.pings.push(message.id)
    else this.sent.push(message)
  }
  pong() {
    for (const id of this.pings.splice(0)) {
      this.onmessage?.({ data: JSON.stringify({ type: "pong", id }) })
    }
  }
  close() {
    this.readyState = FakeWebSocket.CLOSED
  }
  drop() {
    this.close()
    this.onclose?.()
  }
  receive(type, payload = {}, timestamp = undefined) {
    this.onmessage?.({
      data: JSON.stringify({
        type,
        session_id: this.sessionId,
        payload,
        timestamp,
      }),
    })
  }
  turnState(active) {
    this.receive("turn.state", { active })
  }
}

export async function startChat() {
  const storage = new Map()
  globalThis.window = globalThis
  const page = new EventTarget()
  for (const name of [
    "addEventListener",
    "removeEventListener",
    "dispatchEvent",
  ]) {
    globalThis[name] = page[name].bind(page)
  }
  globalThis.WebSocket = FakeWebSocket
  globalThis.location = new URL("http://localhost/")
  const localStorage = {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, String(value)),
    removeItem: (key) => storage.delete(key),
  }
  Object.defineProperty(globalThis, "localStorage", {
    value: localStorage,
    configurable: true,
  })
  globalThis.fetch = async () => ({ ok: true, json: async () => ({}) })
  console.error = () => {}

  const vite = await createServer({
    root,
    configFile: false,
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: { alias: { "@": path.join(root, "src") } },
  })
  const { getDefaultStore } = await vite.ssrLoadModule("jotai")
  const { gatewayAtom } = await vite.ssrLoadModule("/src/store/gateway.ts")
  const chat = await vite.ssrLoadModule("/src/store/chat.ts")
  const controller = await vite.ssrLoadModule(
    "/src/features/chat/controller.ts",
  )
  const store = getDefaultStore()
  store.set(gatewayAtom, { ...store.get(gatewayAtom), status: "running" })
  return { vite, chat, controller }
}
