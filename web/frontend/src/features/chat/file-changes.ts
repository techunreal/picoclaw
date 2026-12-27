import type { TFunction } from "i18next"

import type { FileChange } from "@/api/file-changes"
import { normalizeUnixTimestamp } from "@/features/chat/state"
import type { ChatMessage } from "@/store/chat"

/** What the gateway sends when an answer ends and when a change is undone. */
export interface FileChangesUpdate {
  question_id?: string
  answered_at?: number
  changes: FileChange[]
  gone?: string[]
}

export function parseFileChangesUpdate(
  payload: Record<string, unknown>,
): FileChangesUpdate {
  const isChange = (value: unknown): value is FileChange =>
    typeof value === "object" &&
    value !== null &&
    typeof (value as FileChange).id === "string"
  return {
    question_id:
      typeof payload.question_id === "string" ? payload.question_id : undefined,
    answered_at: Number(payload.answered_at) || undefined,
    changes: Array.isArray(payload.changes)
      ? payload.changes.filter(isChange)
      : [],
    gone: Array.isArray(payload.gone) ? payload.gone.map(String) : [],
  }
}

function timeOf(message: ChatMessage): number {
  const numeric = Number(message.timestamp)
  return Number.isFinite(numeric)
    ? normalizeUnixTimestamp(numeric)
    : Date.parse(String(message.timestamp))
}

// The question whose answer made the changes. A message that was sent while the agent was
// working belongs to the same answer.
function questionIndex(
  messages: ChatMessage[],
  update: FileChangesUpdate,
): number {
  const asked = messages.findIndex(
    (message) => message.role === "user" && message.id === update.question_id,
  )
  let last = asked
  messages.forEach((message, index) => {
    if (
      index > asked &&
      message.role === "user" &&
      update.answered_at !== undefined &&
      timeOf(message) <= update.answered_at
    ) {
      last = index
    }
  })
  if (last >= 0) return last
  const lastUser = messages.map((message) => message.role).lastIndexOf("user")
  return lastUser >= 0 ? lastUser : messages.length - 1
}

/**
 * Keeps the changes at the question that the answer belongs to. Texts of the answer can
 * still arrive after its changes.
 */
export function applyFileChanges(
  messages: ChatMessage[],
  update: FileChangesUpdate,
): ChatMessage[] {
  const fresh = new Map(update.changes.map((change) => [change.id, change]))
  const gone = new Set(update.gone)
  const known = new Set<string>()
  const next = messages.map((message) => {
    if (!message.fileChanges) return message
    const fileChanges = message.fileChanges
      .filter((change) => !gone.has(change.id) && !known.has(change.id))
      .map((change) => {
        known.add(change.id)
        return fresh.get(change.id) ?? change
      })
    return { ...message, fileChanges }
  })
  const added = update.changes.filter((change) => !known.has(change.id))
  const at = questionIndex(next, update)
  if (added.length > 0 && at >= 0) {
    next[at] = {
      ...next[at],
      fileChanges: [...(next[at].fileChanges ?? []), ...added],
    }
  }
  return next
}

/** Joins what is stored with what a page was told, which can be newer. */
export function mergeFileChanges(
  stored: FileChange[] | undefined,
  live: FileChange[] | undefined,
): FileChange[] | undefined {
  if (!stored || !live) return stored ?? live
  const told = new Map(live.map((change) => [change.id, change]))
  return [
    ...stored.map((change) =>
      told.get(change.id)?.undone ? { ...change, undone: true } : change,
    ),
    ...live.filter((change) => !stored.some((other) => other.id === change.id)),
  ]
}

/** The changes to show below a message: the last one before the next question. */
export function fileChangesByMessage(
  messages: ChatMessage[],
): Map<string, FileChange[]> {
  const places = new Map<string, FileChange[]>()
  let waiting: FileChange[] = []
  messages.forEach((message, index) => {
    waiting = [...waiting, ...(message.fileChanges ?? [])]
    const next = messages[index + 1]
    if ((!next || next.role === "user") && waiting.length > 0) {
      places.set(message.id, waiting)
      waiting = []
    }
  })
  return places
}

/** The name of a changed file, as the user knows it. */
export function fileChangeName(change: FileChange, t: TFunction): string {
  const skill = /^skills\/([^/]+)\/SKILL\.md$/.exec(change.path)
  let name = change.path.replace(/^skills\//, "")
  if (change.file === "memory") {
    name = t("chat.fileChanges.memory")
  } else if (change.file.startsWith("daily:")) {
    const day = change.file.slice("daily:".length)
    name = t("chat.fileChanges.dailyNote", {
      date: `${day.slice(0, 4)}-${day.slice(4, 6)}-${day.slice(6)}`,
    })
  } else if (skill) {
    name = t("chat.fileChanges.skill", { name: skill[1] })
  }
  return change.owner
    ? t("chat.fileChanges.ofAgent", { name, agent: change.owner })
    : name
}

const REASONS: Record<string, string> = {
  changed_since: "changedSince",
  not_kept: "notKept",
  version_gone: "versionGone",
  not_found: "notFound",
  gateway_unavailable: "noGateway",
  busy: "busy",
}

/** The translation key for why a change could not be undone. */
export function undoProblem(code: string): string {
  return `chat.fileChanges.${REASONS[code] ?? "failed"}`
}

/** Why the change has no undo from the start, or undefined. */
export function noUndoReason(change: FileChange): string | undefined {
  if (change.undone) return undefined
  if (change.not_kept === "too_large") return "chat.fileChanges.tooLarge"
  if (change.not_kept) return "chat.fileChanges.notText"
  if (change.mixed) return "chat.fileChanges.mixed"
  return undefined
}
