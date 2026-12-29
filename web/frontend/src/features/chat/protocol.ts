import { toast } from "sonner"

import {
  parseAssistantMessageCreateState,
  parseAssistantMessageUpdateState,
} from "@/features/chat/assistant-message-state"
import {
  type CompactionState,
  addCompaction,
  addNotice,
  parseCompaction,
  parseCompactionState,
  removeMessage,
} from "@/features/chat/compaction"
import {
  applyFileChanges,
  parseFileChangesUpdate,
} from "@/features/chat/file-changes"
import { isStoredForm } from "@/features/chat/history"
import { normalizeUnixTimestamp } from "@/features/chat/state"
import type {
  ChatAttachment,
  ChatMessage,
  ContextUsage,
  PendingRewind,
  ServerWait,
} from "@/store/chat"

export interface PicoMessage {
  type: string
  id?: string
  session_id?: string
  timestamp?: number | string
  payload?: Record<string, unknown>
}

/** Per-session chat state used by the active store and background caches. */
export interface ChatSessionSnapshot {
  messages: ChatMessage[]
  isTyping: boolean
  isTurnActive: boolean
  pendingRewind?: PendingRewind
  contextUsage?: ContextUsage
  compaction?: CompactionState
  serverWait?: ServerWait
  /** Only for background caches: messages arrived, but the history was never loaded. */
  incomplete?: boolean
}

export type ChatSessionPatch = Partial<ChatSessionSnapshot>

export type ApplyChatSessionPatch = (
  patch: ChatSessionPatch | ((prev: ChatSessionSnapshot) => ChatSessionPatch),
) => void

/** Regenerate and edit are only possible after the whole turn has ended. */
export function canRewindLastTurn(
  state: Pick<ChatSessionSnapshot, "isTyping" | "isTurnActive">,
): boolean {
  return !state.isTyping && !state.isTurnActive
}

// Puts back what a refused regenerate or edit removed and keeps messages that
// arrived since then.
function restoreRewind(
  rewind: PendingRewind,
  current: ChatMessage[],
): ChatMessage[] {
  const restored = new Set(rewind.messages.map((message) => message.id))
  return [
    ...rewind.messages,
    ...current.filter((message) => !restored.has(message.id)),
  ]
}

// The page can know a replayed message: from this stream before the connection was lost, or
// from the stored history.
function addReplayedMessage(
  messages: ChatMessage[],
  replayed: ChatMessage,
): ChatMessage[] {
  const lastUser = messages.map((message) => message.role).lastIndexOf("user")
  let index = messages.findIndex((message) => message.id === replayed.id)
  if (index < 0) {
    index = messages.findIndex(
      (message, position) =>
        position > lastUser && isStoredForm(message, replayed),
    )
  }
  if (index < 0) return [...messages, replayed]
  return messages.map((message, position) =>
    position !== index
      ? message
      : message.id === replayed.id
        ? { ...message, content: replayed.content }
        : { ...message, id: replayed.id },
  )
}

function parseAttachments(
  payload: Record<string, unknown>,
): ChatAttachment[] | undefined {
  const raw = payload.attachments
  if (!Array.isArray(raw)) {
    return undefined
  }

  const attachments: ChatAttachment[] = []
  for (const item of raw) {
    if (!item || typeof item !== "object") {
      continue
    }

    const attachment = item as Record<string, unknown>
    const url = typeof attachment.url === "string" ? attachment.url : ""
    if (!url) {
      continue
    }

    const type =
      attachment.type === "audio" ||
      attachment.type === "video" ||
      attachment.type === "file" ||
      attachment.type === "image"
        ? attachment.type
        : "file"

    const filename =
      typeof attachment.filename === "string" ? attachment.filename : undefined
    const contentType =
      typeof attachment.content_type === "string"
        ? attachment.content_type
        : undefined

    attachments.push({
      type,
      url,
      ...(filename ? { filename } : {}),
      ...(contentType ? { contentType } : {}),
    })
  }

  return attachments.length > 0 ? attachments : undefined
}

function parseContextUsage(
  payload: Record<string, unknown>,
): ContextUsage | undefined {
  const raw = payload.context_usage
  if (!raw || typeof raw !== "object") return undefined
  const obj = raw as Record<string, unknown>
  const used = Number(obj.used_tokens)
  const total = Number(obj.total_tokens)
  if (!Number.isFinite(used) || !Number.isFinite(total) || total <= 0)
    return undefined
  return {
    used_tokens: used,
    total_tokens: total,
    history_tokens:
      obj.history_tokens != null ? Number(obj.history_tokens) : undefined,
    system_tokens:
      obj.system_tokens != null ? Number(obj.system_tokens) : undefined,
    skill_tokens:
      obj.skill_tokens != null ? Number(obj.skill_tokens) : undefined,
    compress_at_tokens: Number(obj.compress_at_tokens) || 0,
    summarize_at_tokens:
      obj.summarize_at_tokens != null
        ? Number(obj.summarize_at_tokens)
        : undefined,
    used_percent: Number(obj.used_percent) || 0,
  }
}

function parseModelName(payload: Record<string, unknown>): string | undefined {
  if (typeof payload.model_name !== "string") {
    return undefined
  }
  const modelName = payload.model_name.trim()
  return modelName || undefined
}

export function handlePicoMessage(
  message: PicoMessage,
  expectedSessionId: string,
  apply: ApplyChatSessionPatch,
) {
  if (message.session_id && message.session_id !== expectedSessionId) {
    return
  }

  const payload = message.payload || {}

  switch (message.type) {
    case "message.create":
    case "media.create": {
      const messageId = (payload.message_id as string) || `pico-${Date.now()}`
      const { content, kind, toolCalls } =
        parseAssistantMessageCreateState(payload)
      const attachments = parseAttachments(payload)
      const contextUsage = parseContextUsage(payload)
      const isPlaceholder = payload.placeholder === true
      const modelName = parseModelName(payload)
      const timestamp =
        message.timestamp !== undefined &&
        Number.isFinite(Number(message.timestamp))
          ? normalizeUnixTimestamp(Number(message.timestamp))
          : Date.now()

      const created: ChatMessage = {
        id: messageId,
        role: "assistant",
        content,
        kind,
        ...(modelName ? { modelName } : {}),
        ...(toolCalls ? { toolCalls } : {}),
        ...(payload.stopped === true ? { stopped: true } : {}),
        attachments,
        timestamp,
      }
      const replay = payload.replay === true
      apply((prev) => ({
        messages: replay
          ? addReplayedMessage(prev.messages, created)
          : [...prev.messages, created],
        isTyping:
          !isPlaceholder &&
          (kind === "normal" || message.type === "media.create")
            ? false
            : prev.isTyping,
        ...(contextUsage ? { contextUsage } : {}),
      }))
      break
    }

    case "message.update": {
      const messageId = payload.message_id as string
      const attachments = parseAttachments(payload)
      const contextUsage = parseContextUsage(payload)
      const modelName = parseModelName(payload)
      const timestamp =
        message.timestamp !== undefined &&
        Number.isFinite(Number(message.timestamp))
          ? normalizeUnixTimestamp(Number(message.timestamp))
          : Date.now()
      if (!messageId) {
        break
      }

      apply((prev) => ({
        messages: (() => {
          let found = false
          const messages = prev.messages.map((msg) => {
            if (msg.id !== messageId) {
              return msg
            }
            found = true
            const { content, kind, toolCalls } =
              parseAssistantMessageUpdateState(payload, msg)
            return {
              ...msg,
              id: messageId,
              content,
              kind,
              toolCalls,
              ...(modelName ? { modelName } : {}),
              ...(attachments ? { attachments } : {}),
              ...(payload.stopped === true ? { stopped: true } : {}),
            }
          })
          if (found) {
            return messages
          }

          const { content, kind, toolCalls } =
            parseAssistantMessageUpdateState(payload)

          return [
            ...messages,
            {
              id: messageId,
              role: "assistant" as const,
              content,
              kind,
              toolCalls,
              ...(modelName ? { modelName } : {}),
              ...(attachments ? { attachments } : {}),
              ...(payload.stopped === true ? { stopped: true } : {}),
              timestamp,
            },
          ]
        })(),
        ...(contextUsage ? { contextUsage } : {}),
      }))
      break
    }

    case "message.delete": {
      const messageId = payload.message_id as string
      if (!messageId) {
        break
      }

      apply((prev) => ({
        messages: removeMessage(prev.messages, messageId),
      }))
      break
    }

    case "typing.start":
      apply({ isTyping: true })
      break

    case "typing.stop":
      apply({ isTyping: false })
      break

    case "turn.state": {
      // Sent on connect and on every change, also when a turn fails or is stopped.
      const active = payload.active === true
      apply({
        isTurnActive: active,
        isTyping: active,
        // When there is something to say about it, that comes next.
        compaction: undefined,
        serverWait: undefined,
        ...(active ? {} : { pendingRewind: undefined }),
      })
      break
    }

    case "files.changed": {
      const update = parseFileChangesUpdate(payload)
      apply((prev) => ({ messages: applyFileChanges(prev.messages, update) }))
      break
    }

    case "compaction.state":
      apply({ compaction: parseCompactionState(payload) })
      break

    case "server.wait":
      apply({
        serverWait:
          payload.reason === "busy" || payload.reason === "graphics_card"
            ? payload.reason
            : undefined,
      })
      break

    case "context.usage": {
      // Sent on connect. During an answer it can be older than what the answer sent.
      const contextUsage = parseContextUsage(payload)
      if (!contextUsage) break
      apply((prev) =>
        payload.unless_known === true && prev.contextUsage
          ? {}
          : { contextUsage },
      )
      break
    }

    case "compaction.done": {
      const compaction = parseCompaction(payload)
      const contextUsage = parseContextUsage(payload)
      if (!compaction) break
      apply((prev) => ({
        messages: addCompaction(prev.messages, compaction),
        ...(contextUsage ? { contextUsage } : {}),
      }))
      break
    }

    case "compaction.notice": {
      const text = typeof payload.content === "string" ? payload.content : ""
      apply((prev) => ({ messages: addNotice(prev.messages, text) }))
      break
    }

    case "error": {
      const requestId =
        typeof payload.request_id === "string" ? payload.request_id : ""
      const errorMessage =
        typeof payload.message === "string" ? payload.message : ""

      console.error("Pico error:", payload)
      if (errorMessage) {
        toast.error(errorMessage)
      }
      apply((prev) => {
        const rewind = prev.pendingRewind
        if (requestId && rewind?.requestId === requestId) {
          return {
            messages: restoreRewind(
              rewind,
              // An edited message has the ID of its request.
              prev.messages.filter((msg) => msg.id !== requestId),
            ),
            pendingRewind: undefined,
            isTyping: prev.isTurnActive,
          }
        }
        return {
          messages: requestId
            ? prev.messages.filter((msg) => msg.id !== requestId)
            : prev.messages,
          isTyping: false,
        }
      })
      break
    }

    case "pong":
      break

    default:
      console.log("Unknown pico message type:", message.type)
  }
}
