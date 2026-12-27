import type {
  PermissionKind,
  PermissionQuestion,
  PermissionState,
} from "@/api/permissions"

/** The page title says how many questions wait, for a user who is in another tab. */
export const pageTitle = (waiting: number) =>
  waiting > 0 ? `(${waiting}) PicoClaw` : "PicoClaw"

/** Whether a question belongs to a chat of the Web UI. */
export const isQuestionOf = (question: PermissionQuestion, chatId: string) =>
  question.channel === "pico" && question.chat_id === `pico:${chatId}`

/** Whether the open chat gets no answer until the question is answered. */
export const holdsUpChat = (question: PermissionQuestion, chatId: string) =>
  isQuestionOf(question, chatId) && !question.background

/** The chat that a question belongs to, if any page of the Web UI can open it. */
export const webChatOf = (question: PermissionQuestion) =>
  question.channel === "pico" &&
  question.chat_id.startsWith("pico:") &&
  !question.incognito
    ? question.chat_id.slice("pico:".length)
    : null

/**
 * The question that the window shows: the oldest one that this device has neither
 * answered nor put off.
 */
export const questionToShow = (
  questions: PermissionQuestion[],
  putOff: ReadonlySet<string>,
) => questions.find(({ id }) => !putOff.has(id))

const EXTRA_KINDS: PermissionKind[] = [
  "commands",
  "messages",
  "tasks",
  "files",
  "tools",
  "program_files",
]

/** The other kinds that "until this answer is finished" can cover. */
export const extraKinds = (
  question: PermissionQuestion,
  mode: PermissionState["mode"],
) =>
  EXTRA_KINDS.filter(
    (kind) =>
      kind !== question.kind &&
      // Ordinary files are only asked for in Restricted.
      (kind !== "files" || mode === "restricted"),
  )
