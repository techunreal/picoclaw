// How the chat shows reasoning and tool calls. The choice is kept in this browser.
export type ChatDisplayMode = "hidden" | "collapsed" | "expanded"

export interface ChatDisplaySettings {
  reasoning: ChatDisplayMode
  toolCalls: ChatDisplayMode
}

type MessageKind = "normal" | "thought" | "tool_calls" | undefined

interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

export const CHAT_DISPLAY_MODES: ChatDisplayMode[] = [
  "hidden",
  "collapsed",
  "expanded",
]
export const CHAT_DISPLAY_STORAGE_KEY = "picoclaw:chat-display"
export const DEFAULT_CHAT_DISPLAY: ChatDisplaySettings = {
  reasoning: "expanded",
  toolCalls: "collapsed",
}

// Older versions could only hide the two kinds: first both together, then each.
const OLD_VISIBILITY_KEY = "picoclaw:chat-assistant-detail-visibility"
const OLDEST_VISIBILITY_KEY = "picoclaw:chat-show-thoughts"

function getSafeLocalStorage(): StorageLike | undefined {
  try {
    return globalThis.localStorage
  } catch {
    return undefined
  }
}

function parseJSON(raw: string | null): unknown {
  if (raw === null) return undefined
  try {
    return JSON.parse(raw)
  } catch {
    return raw.trim()
  }
}

function parseMode(value: unknown, fallback: ChatDisplayMode): ChatDisplayMode {
  return CHAT_DISPLAY_MODES.find((mode) => mode === value) ?? fallback
}

function readSaved(storage: StorageLike): ChatDisplaySettings | undefined {
  const saved = parseJSON(storage.getItem(CHAT_DISPLAY_STORAGE_KEY))
  if (typeof saved !== "object" || saved === null) return undefined
  const { reasoning, toolCalls } = saved as Record<string, unknown>
  return {
    reasoning: parseMode(reasoning, DEFAULT_CHAT_DISPLAY.reasoning),
    toolCalls: parseMode(toolCalls, DEFAULT_CHAT_DISPLAY.toolCalls),
  }
}

// What was hidden stays hidden; the rest gets the new default.
function readOldVisibility(storage: StorageLike): ChatDisplaySettings {
  const old = parseJSON(storage.getItem(OLD_VISIBILITY_KEY))
  const known = ["none", "thought", "tool_calls", "all"].includes(String(old))
  const visible = known
    ? old
    : String(parseJSON(storage.getItem(OLDEST_VISIBILITY_KEY))) === "false"
      ? "none"
      : "all"
  return {
    reasoning:
      visible === "all" || visible === "thought"
        ? DEFAULT_CHAT_DISPLAY.reasoning
        : "hidden",
    toolCalls:
      visible === "all" || visible === "tool_calls"
        ? DEFAULT_CHAT_DISPLAY.toolCalls
        : "hidden",
  }
}

export function readChatDisplay(
  storage: StorageLike | undefined = getSafeLocalStorage(),
): ChatDisplaySettings {
  if (!storage) return DEFAULT_CHAT_DISPLAY
  try {
    const saved = readSaved(storage)
    const settings = saved ?? readOldVisibility(storage)
    const hasOld =
      storage.getItem(OLD_VISIBILITY_KEY) !== null ||
      storage.getItem(OLDEST_VISIBILITY_KEY) !== null
    if (hasOld) {
      if (!saved) {
        storage.setItem(CHAT_DISPLAY_STORAGE_KEY, JSON.stringify(settings))
      }
      storage.removeItem(OLD_VISIBILITY_KEY)
      storage.removeItem(OLDEST_VISIBILITY_KEY)
    }
    return settings
  } catch {
    return DEFAULT_CHAT_DISPLAY
  }
}

export const chatDisplayStorage = {
  getItem: () => readChatDisplay(),
  setItem(key: string, value: ChatDisplaySettings) {
    try {
      getSafeLocalStorage()?.setItem(key, JSON.stringify(value))
    } catch {
      // The choice still applies until the page is reloaded.
    }
  },
  removeItem(key: string) {
    try {
      getSafeLocalStorage()?.removeItem(key)
    } catch {
      // Nothing to clean up without storage.
    }
  },
  subscribe(key: string, callback: (value: ChatDisplaySettings) => void) {
    if (
      typeof window === "undefined" ||
      typeof window.addEventListener !== "function"
    ) {
      return undefined
    }
    const handleStorage = (event: StorageEvent) => {
      if (event.key === key) callback(readChatDisplay())
    }
    window.addEventListener("storage", handleStorage)
    return () => window.removeEventListener("storage", handleStorage)
  },
}

export function displayModeFor(
  settings: ChatDisplaySettings,
  kind: MessageKind,
): ChatDisplayMode {
  if (kind === "thought") return settings.reasoning
  if (kind === "tool_calls") return settings.toolCalls
  return "expanded"
}

/**
 * Names every reasoning and tool-call block by its place in the chat. Message
 * IDs are not stable: a tool call sends the streamed reasoning again with a new
 * ID, and a reload renames everything.
 */
export function detailBlockKeys(
  messages: readonly { id: string; role: string; kind?: MessageKind }[],
): Map<string, string> {
  const keys = new Map<string, string>()
  let turn = 0
  let counts = { thought: 0, tool_calls: 0 }
  for (const message of messages) {
    if (message.role === "user") {
      turn += 1
      counts = { thought: 0, tool_calls: 0 }
    } else if (message.kind === "thought" || message.kind === "tool_calls") {
      counts[message.kind] += 1
      keys.set(message.id, `${turn}:${message.kind}:${counts[message.kind]}`)
    }
  }
  return keys
}
