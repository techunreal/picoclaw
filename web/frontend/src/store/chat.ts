import { atom, getDefaultStore } from "jotai"
import { atomWithStorage } from "jotai/utils"

import type { FileChange } from "@/api/file-changes"
import {
  CHAT_DISPLAY_STORAGE_KEY,
  type ChatDisplaySettings,
  DEFAULT_CHAT_DISPLAY,
  chatDisplayStorage,
} from "@/features/chat/chat-display"
import type { Compaction, CompactionState } from "@/features/chat/compaction"
import {
  clearStoredSessionId,
  getInitialActiveSessionId,
  isIncognitoSession,
  writeStoredSessionId,
} from "@/features/chat/state"

export interface ChatAttachment {
  type: "image" | "audio" | "video" | "file"
  url: string
  filename?: string
  contentType?: string
  /** Extracted text for PDF/text/audio attachments; empty for inline images. */
  text?: string
}

export interface ChatToolCallFunction {
  name?: string
  arguments?: string
}

export interface ChatToolCallExtraContent {
  toolFeedbackExplanation?: string
}

export interface ChatToolCall {
  id?: string
  type?: string
  function?: ChatToolCallFunction
  extraContent?: ChatToolCallExtraContent
}

export type AssistantMessageKind = "normal" | "thought" | "tool_calls"

export interface ChatMessage {
  id: string
  role: "user" | "assistant"
  content: string
  timestamp: number | string
  kind?: AssistantMessageKind
  modelName?: string
  attachments?: ChatAttachment[]
  toolCalls?: ChatToolCall[]
  /** The user stopped the turn, so the text can be incomplete or empty. */
  stopped?: boolean
  /** The connection was lost before the gateway confirmed this message of the user. */
  unconfirmed?: boolean
  /** At a question: what its answer changed in memory, agent files and skills. */
  fileChanges?: FileChange[]
  /** Summaries of the messages up to this one, made after it. */
  compactions?: Compaction[]
  /** Why no summary could be made after this message. Only on the open pages. */
  notices?: string[]
}

export type ServerWait = "busy" | "graphics_card"

export interface ContextUsage {
  used_tokens: number
  total_tokens: number
  history_tokens?: number
  system_tokens?: number
  skill_tokens?: number
  compress_at_tokens: number
  summarize_at_tokens?: number
  used_percent: number
}

/** Messages to restore when the gateway refuses a regenerate or edit. */
export interface PendingRewind {
  requestId: string
  messages: ChatMessage[]
}

export type ConnectionState =
  | "disconnected"
  | "connecting"
  | "connected"
  | "error"

/** Whether the stored messages of the open chat are shown. */
export type HistoryState = "loading" | "ready" | "failed"

export interface ChatStoreState {
  historyState: HistoryState
  messages: ChatMessage[]
  connectionState: ConnectionState
  isTyping: boolean
  /** The gateway is running a turn; isTyping can drop long before it ends. */
  isTurnActive: boolean
  pendingRewind?: PendingRewind
  activeSessionId: string
  hasHydratedActiveSession: boolean
  contextUsage?: ContextUsage
  /** The chat is being summarized, or will be after the answer. */
  compaction?: CompactionState
  /** Why the request waits before it is sent again. */
  serverWait?: ServerWait
  /** Set while the user is asked whether to stop the work of an incognito chat. */
  incognitoLeave?: { answer: (leave: boolean) => void }
}

type ChatStorePatch = Partial<ChatStoreState>

const DEFAULT_CHAT_STATE: ChatStoreState = {
  historyState: "ready",
  messages: [],
  connectionState: "disconnected",
  isTyping: false,
  isTurnActive: false,
  activeSessionId: getInitialActiveSessionId(),
  hasHydratedActiveSession: false,
}

export const chatAtom = atom<ChatStoreState>(DEFAULT_CHAT_STATE)

// pendingSessionAtom carries a session id from the sidebar into the chat page.
export const pendingSessionAtom = atom<string | null>(null)

// pendingAgentChatAtom asks the chat page to start a new chat for an agent.
export const pendingAgentChatAtom = atom<string | null>(null)
export const chatDisplayAtom = atomWithStorage<ChatDisplaySettings>(
  CHAT_DISPLAY_STORAGE_KEY,
  DEFAULT_CHAT_DISPLAY,
  chatDisplayStorage,
  { getOnInit: true },
)

const store = getDefaultStore()

export function getChatState() {
  return store.get(chatAtom)
}

export function updateChatStore(
  patch:
    | ChatStorePatch
    | ((prev: ChatStoreState) => ChatStorePatch | ChatStoreState),
) {
  store.set(chatAtom, (prev) => {
    const nextPatch = typeof patch === "function" ? patch(prev) : patch
    const next = { ...prev, ...nextPatch }

    if (next.activeSessionId !== prev.activeSessionId) {
      // Incognito sessions must not survive a reload, so drop the stored ID.
      if (isIncognitoSession(next.activeSessionId)) {
        clearStoredSessionId()
      } else {
        writeStoredSessionId(next.activeSessionId)
      }
    }

    return next
  })
}
