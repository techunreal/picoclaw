import type { ChatMessage } from "@/store/chat"

/** A summary that the model reads in place of the messages before it. */
export interface Compaction {
  id: string
  created_at: string
  summary: string
  tokens_before: number
  tokens_after: number
  /** So many messages were left out because no summary could be written. */
  left_out?: number
}

/** "waiting" is a summary that the user asked for while an answer is being written. */
export type CompactionState = "waiting" | "running"

export function parseCompactionState(
  payload: Record<string, unknown>,
): CompactionState | undefined {
  return payload.state === "waiting" || payload.state === "running"
    ? payload.state
    : undefined
}

export function parseCompaction(
  payload: Record<string, unknown>,
): Compaction | undefined {
  const raw = payload.compaction as Partial<Compaction> | null | undefined
  if (typeof raw !== "object" || raw === null || typeof raw.id !== "string") {
    return undefined
  }
  return {
    id: raw.id,
    created_at: String(raw.created_at ?? ""),
    summary: String(raw.summary ?? ""),
    tokens_before: Number(raw.tokens_before) || 0,
    tokens_after: Number(raw.tokens_after) || 0,
    left_out: Number(raw.left_out) || undefined,
  }
}

/** The command is not part of the stored chat, so it cannot be edited or answered again. */
export function isCompactCommand(message: ChatMessage | undefined): boolean {
  return (
    message?.role === "user" && /^\s*[/!]compact(\s|$)/i.test(message.content)
  )
}

/** Puts a new summary at the end of the chat, in the place of the command for it. */
export function addCompaction(
  messages: ChatMessage[],
  compaction: Compaction,
): ChatMessage[] {
  const isKnown = messages.some((message) =>
    message.compactions?.some((known) => known.id === compaction.id),
  )
  if (isKnown) return messages
  const rest = messages.filter((message) => !isCompactCommand(message))
  const next = rest.length > 0 ? rest : [...messages]
  const last = next.at(-1)
  if (!last) return messages
  next[next.length - 1] = {
    ...last,
    compactions: [...(last.compactions ?? []), compaction],
  }
  return next
}

/** Puts a note of the gateway at the end of the chat. */
export function addNotice(
  messages: ChatMessage[],
  text: string,
): ChatMessage[] {
  const last = messages.at(-1)
  if (!last || text === "") return messages
  return [
    ...messages.slice(0, -1),
    { ...last, notices: [...(last.notices ?? []), text] },
  ]
}

/** Removes a message without losing what is shown below it. */
export function removeMessage(
  messages: ChatMessage[],
  id: string,
): ChatMessage[] {
  const at = messages.findIndex((message) => message.id === id)
  if (at < 0) return messages
  const next = messages.filter((_, index) => index !== at)
  const { compactions, notices } = messages[at]
  const before = next[at - 1]
  if ((compactions || notices) && before) {
    next[at - 1] = {
      ...before,
      compactions: [...(before.compactions ?? []), ...(compactions ?? [])],
      notices: [...(before.notices ?? []), ...(notices ?? [])],
    }
  }
  return next
}

/** Leaves the summaries out that the stored history shows at their place. */
export function withoutStoredCompactions(
  messages: ChatMessage[],
  history: ChatMessage[],
): ChatMessage[] {
  const stored = new Set(
    history.flatMap((message) =>
      (message.compactions ?? []).map((compaction) => compaction.id),
    ),
  )
  return messages.map((message) => {
    if (!message.compactions) return message
    const compactions = message.compactions.filter(({ id }) => !stored.has(id))
    return {
      ...message,
      compactions: compactions.length > 0 ? compactions : undefined,
    }
  })
}

/** 43210 as 43k, 6420 as 6.4k. */
export function shortTokens(tokens: number): string {
  if (tokens < 1000) return String(tokens)
  if (tokens < 9950) return `${Math.round(tokens / 100) / 10}k`
  return `${Math.round(tokens / 1000)}k`
}
