import type { TFunction } from "i18next"
import { atom, getDefaultStore } from "jotai"
import { toast } from "sonner"

import {
  type AttachmentRetry,
  MAX_CHAT_ATTACHMENTS,
  buildChatAttachment,
  getAttachmentFilename,
} from "@/features/chat/attachment-input"
import { isIncognitoSession } from "@/features/chat/state"
import {
  readStoredDraft,
  setChoosingFile,
  wasChoosingFile,
  writeStoredDraft,
} from "@/features/chat/stored-draft"
import { type ChatAttachment, getChatState } from "@/store/chat"

export {
  forgetStoredDraft,
  setChoosingFile,
} from "@/features/chat/stored-draft"

/** A file of a message that is being written. */
export interface DraftItem {
  id: string
  filename: string
  /** Missing while the file is still being read. */
  attachment?: ChatAttachment
}

/** What was written but not sent yet. It does not depend on the connection. */
export interface ChatDraft {
  input: string
  items: DraftItem[]
}

/** Where chosen files go: the message box or the dialog that edits a message. */
export interface DraftItemList {
  get: () => DraftItem[]
  update: (change: (items: DraftItem[]) => DraftItem[]) => void
}

const EMPTY_DRAFT: ChatDraft = { input: "", items: [] }

export const chatDraftAtom = atom<ChatDraft>(EMPTY_DRAFT)

const store = getDefaultStore()

export function getDraft(): ChatDraft {
  return store.get(chatDraftAtom)
}

function updateDraft(change: (draft: ChatDraft) => ChatDraft) {
  store.set(chatDraftAtom, change)
  const { input, items } = getDraft()
  writeStoredDraft(
    isIncognitoSession(getChatState().activeSessionId)
      ? { input: "", files: [] }
      : { input, files: items.map((item) => item.filename) },
  )
}

/**
 * Brings back the text after the page was loaded again. Returns what could not be
 * brought back, once, so that the user can be told.
 */
export function restoreDraft(): { files: string[]; wasChoosing: boolean } {
  const wasChoosing = wasChoosingFile()
  setChoosingFile(false)
  const { input, items } = getDraft()
  if (input !== "" || items.length > 0) return { files: [], wasChoosing }
  const stored = readStoredDraft()
  updateDraft(() => ({ input: stored.input, items: [] }))
  return { files: stored.files, wasChoosing }
}

export function setDraftInput(input: string) {
  updateDraft((draft) => ({ ...draft, input }))
}

export function clearDraft() {
  updateDraft(() => EMPTY_DRAFT)
}

export function updateDraftItems(change: (items: DraftItem[]) => DraftItem[]) {
  updateDraft((draft) => ({ ...draft, items: change(draft.items) }))
}

export function removeDraftItem(id: string) {
  updateDraftItems((items) => items.filter((item) => item.id !== id))
}

/** Reports whether there is something to send and every file of it is ready. */
export function isDraftReady({ input, items }: ChatDraft): boolean {
  return (
    (input.trim() !== "" || items.length > 0) &&
    items.every((item) => item.attachment)
  )
}

export function readyAttachments(items: DraftItem[]): ChatAttachment[] {
  return items.flatMap((item) => (item.attachment ? [item.attachment] : []))
}

let itemCounter = 0

export function toDraftItems(attachments: ChatAttachment[]): DraftItem[] {
  return attachments.map((attachment) => ({
    id: `file-${++itemCounter}`,
    filename: attachment.filename ?? "",
    attachment,
  }))
}

/**
 * Adds chosen files at once and reads them one after another. The user is told about
 * every file that is not added.
 */
export async function addFiles(
  list: DraftItemList,
  files: readonly File[],
  t: TFunction,
  retry?: AttachmentRetry,
) {
  const free = Math.max(0, MAX_CHAT_ATTACHMENTS - list.get().length)
  const accepted = files.slice(0, free).map((file, index) => ({
    file,
    item: {
      id: `file-${++itemCounter}`,
      filename: getAttachmentFilename(file, index),
    } satisfies DraftItem,
  }))
  const refused = files.slice(free)
  if (refused.length > 0) {
    toast.error(
      t("chat.attachmentsNotAdded", {
        count: MAX_CHAT_ATTACHMENTS,
        name: refused
          .map((file, index) => getAttachmentFilename(file, free + index))
          .join(", "),
      }),
      { duration: 8000 },
    )
  }
  if (accepted.length === 0) return
  list.update((items) => [...items, ...accepted.map(({ item }) => item)])

  for (const { file, item } of accepted) {
    const isWanted = () => list.get().some(({ id }) => id === item.id)
    if (!isWanted()) continue
    const attachment = await buildChatAttachment(file, item.filename, t, {
      ...retry,
      isWanted,
    })
    list.update((items) =>
      attachment
        ? items.map((current) =>
            current.id === item.id ? { ...current, attachment } : current,
          )
        : items.filter((current) => current.id !== item.id),
    )
  }
}

const draftItems: DraftItemList = {
  get: () => getDraft().items,
  update: updateDraftItems,
}

export function addFilesToDraft(
  files: readonly File[],
  t: TFunction,
  retry?: AttachmentRetry,
) {
  return addFiles(draftItems, files, t, retry)
}
