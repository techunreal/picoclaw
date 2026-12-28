import { getSessionHistory } from "@/api/sessions"
import { parseAttachmentBlocks } from "@/features/chat/attachment-blocks"
import { withoutStoredCompactions } from "@/features/chat/compaction"
import { mergeFileChanges } from "@/features/chat/file-changes"
import { normalizeUnixTimestamp } from "@/features/chat/state"
import {
  parseToolCallsValue,
  toolCallsSignature,
} from "@/features/chat/tool-calls"
import type { ChatAttachment, ChatMessage } from "@/store/chat"

const HISTORY_ID_PREFIX = "hist-"

function toChatAttachments({
  media,
  attachments,
}: {
  media?: string[]
  attachments?: {
    type?: "image" | "audio" | "video" | "file"
    url: string
    filename?: string
    content_type?: string
  }[]
}): ChatAttachment[] | undefined {
  const normalizedAttachments = attachments
    ?.filter((attachment) => attachment.url)
    .map(
      (attachment) =>
        ({
          type: attachment.type ?? "file",
          url: attachment.url,
          filename: attachment.filename,
          contentType: attachment.content_type,
        }) satisfies ChatAttachment,
    )

  const legacyMediaAttachments = (media ?? [])
    .filter((item) => item.startsWith("data:image/"))
    .map((url) => ({ type: "image" as const, url }))

  const merged = [...(normalizedAttachments ?? []), ...legacyMediaAttachments]

  return merged.length > 0 ? merged : undefined
}

function mergeAttachments(
  base: ChatAttachment[] | undefined,
  extra: ChatAttachment[],
): ChatAttachment[] | undefined {
  const merged = [...(base ?? [])]
  for (const attachment of extra) {
    const duplicate = merged.some(
      (item) =>
        item.type === attachment.type &&
        item.filename === attachment.filename &&
        item.text === attachment.text,
    )
    if (!duplicate) {
      merged.push(attachment)
    }
  }
  return merged.length > 0 ? merged : undefined
}

export async function loadSessionMessages(
  sessionId: string,
): Promise<ChatMessage[]> {
  const detail = await getSessionHistory(sessionId)
  if (!detail) return []
  return detail.messages.map((message, index) => {
    const parsedBlocks =
      message.role === "user"
        ? parseAttachmentBlocks(message.content)
        : { text: message.content, attachments: [] as ChatAttachment[] }

    return {
      id: `${HISTORY_ID_PREFIX}${index}-${message.created_at ?? ""}`,
      role: message.role,
      content: parsedBlocks.text,
      kind:
        message.role === "assistant" ? (message.kind ?? "normal") : undefined,
      modelName: message.model_name,
      stopped: message.stopped,
      ...(message.file_changes ? { fileChanges: message.file_changes } : {}),
      ...(message.compactions ? { compactions: message.compactions } : {}),
      toolCalls:
        message.role === "assistant"
          ? parseToolCallsValue(message.tool_calls)
          : undefined,
      attachments: mergeAttachments(
        toChatAttachments({
          media: message.media,
          attachments: message.attachments,
        }),
        parsedBlocks.attachments,
      ),
      timestamp: message.created_at ?? detail.updated,
    }
  })
}

function timestampMs(timestamp: number | string): number {
  const numeric = Number(timestamp)
  if (Number.isFinite(numeric)) return normalizeUnixTimestamp(numeric)
  const parsed = Date.parse(timestamp as string)
  return Number.isNaN(parsed) ? 0 : parsed
}

function hasSameToolCalls(left: ChatMessage, right: ChatMessage): boolean {
  const ids = (message: ChatMessage) =>
    (message.toolCalls ?? []).map((toolCall) => toolCall.id ?? "").join("|")
  return (
    toolCallsSignature(left.toolCalls) ===
      toolCallsSignature(right.toolCalls) ||
    (/[^|]/.test(ids(left)) && ids(left) === ids(right))
  )
}

/**
 * Reports whether a stored message is the final form of one that arrived live. A live
 * answer can still be incomplete; the stored one was written after it had started.
 */
export function isStoredForm(stored: ChatMessage, live: ChatMessage): boolean {
  if (
    stored.role !== live.role ||
    (stored.kind ?? "normal") !== (live.kind ?? "normal")
  ) {
    return false
  }
  if (live.kind === "tool_calls") return hasSameToolCalls(stored, live)

  const text = live.content.trim()
  if (stored.content.trim() === text) return true
  return (
    live.role === "assistant" &&
    text !== "" &&
    stored.content.trimStart().startsWith(text) &&
    timestampMs(stored.timestamp) >= timestampMs(live.timestamp)
  )
}

// Reports how much of the history the page knew before this message was written. The same
// text further up is an older message, not this one.
function knownBefore(
  liveId: string,
  current: ChatMessage[],
  history: ChatMessage[],
): number {
  let known = 0
  for (const message of current) {
    if (message.id === liveId) break
    const index = /^hist-(\d+)-/.exec(message.id)?.[1]
    if (index === undefined) continue
    const stored = history[Number(index)]
    if (stored && isStoredForm(stored, message)) known = Number(index) + 1
  }
  return known
}

/**
 * Puts the stored history in the place of what is shown. A live message that is not stored,
 * such as an error or a question that was just sent, stays unless isLost says otherwise.
 */
export function mergeHistoryMessages(
  history: ChatMessage[],
  current: ChatMessage[],
  isLost: (message: ChatMessage) => boolean = () => false,
): ChatMessage[] {
  const merged: ChatMessage[] = []
  let next = 0
  let unstored: ChatMessage[] = []
  for (const live of withoutStoredCompactions(current, history)) {
    if (live.id.startsWith(HISTORY_ID_PREFIX)) continue
    const start = live.unconfirmed
      ? Math.max(next, knownBefore(live.id, current, history))
      : next
    const found = history.findIndex(
      (stored, index) => index >= start && isStoredForm(stored, live),
    )
    if (found < 0) {
      if (!isLost(live)) unstored.push(live)
      continue
    }
    const stored = history[found]
    const fileChanges = mergeFileChanges(stored.fileChanges, live.fileChanges)
    merged.push(...history.slice(next, found), ...unstored, {
      ...stored,
      ...(fileChanges ? { fileChanges } : {}),
      ...(live.compactions
        ? {
            compactions: [...(stored.compactions ?? []), ...live.compactions],
          }
        : {}),
      ...(live.notices ? { notices: live.notices } : {}),
      // Later updates of the gateway name the live message.
      id: live.id,
      attachments: stored.attachments ?? live.attachments,
    })
    unstored = []
    next = found + 1
  }
  return [...merged, ...history.slice(next), ...unstored]
}
