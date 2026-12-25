import { IconLoader2, IconPaperclip, IconX } from "@tabler/icons-react"
import { useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"
import TextareaAutosize from "react-textarea-autosize"

import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { CHAT_ATTACHMENT_ACCEPT } from "@/features/chat/attachment-input"
import {
  type DraftItem,
  type DraftItemList,
  addFiles,
  isDraftReady,
  readyAttachments,
  toDraftItems,
} from "@/features/chat/draft"
import type { ChatAttachment } from "@/store/chat"

interface EditUserMessageDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  initialContent: string
  initialAttachments: ChatAttachment[]
  onSave: (content: string, attachments: ChatAttachment[]) => Promise<boolean>
}

export function EditUserMessageDialog({
  open,
  onOpenChange,
  initialContent,
  initialAttachments,
  onSave,
}: EditUserMessageDialogProps) {
  const { t } = useTranslation()
  const [content, setContent] = useState(initialContent)
  const [items, setItems] = useState<DraftItem[]>([])
  const fileInputRef = useRef<HTMLInputElement>(null)
  // Files are read in the background, so the list is needed between two renders.
  const itemsRef = useRef<DraftItem[]>([])
  const itemList: DraftItemList = {
    get: () => itemsRef.current,
    update: (change) => {
      itemsRef.current = change(itemsRef.current)
      setItems(itemsRef.current)
    },
  }

  useEffect(() => {
    if (!open) return
    setContent(initialContent)
    itemsRef.current = toDraftItems(initialAttachments)
    setItems(itemsRef.current)
  }, [open, initialContent, initialAttachments])

  const [isSaving, setIsSaving] = useState(false)
  const canSave = isDraftReady({ input: content, items }) && !isSaving

  const save = async () => {
    if (!canSave) return
    setIsSaving(true)
    const saved = await onSave(content.trim(), readyAttachments(items))
    setIsSaving(false)
    if (saved) onOpenChange(false)
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {t("chat.editLastMessage", "Edit last message")}
          </DialogTitle>
          <DialogDescription>
            {t(
              "chat.editLastMessageHint",
              "Saving replaces this message and regenerates the answer. The previous answer is removed from memory.",
            )}
          </DialogDescription>
        </DialogHeader>

        <TextareaAutosize
          value={content}
          onChange={(event) => setContent(event.target.value)}
          minRows={3}
          maxRows={10}
          className="border-input bg-background focus-visible:ring-ring w-full resize-none rounded-xl border px-3 py-2 text-[15px] outline-none focus-visible:ring-2"
          placeholder={t("chat.placeholder")}
        />

        {items.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {items.map(({ id, filename, attachment }) => (
              <div
                key={id}
                className="bg-muted/50 flex max-w-full items-center gap-2 rounded-lg border px-2 py-1 text-xs"
              >
                {attachment ? (
                  <IconPaperclip className="text-muted-foreground size-3.5 shrink-0" />
                ) : (
                  <IconLoader2 className="text-muted-foreground size-3.5 shrink-0 animate-spin" />
                )}
                <span className="max-w-52 truncate">
                  {attachment
                    ? attachment.filename || t("chat.attachedFile")
                    : t("chat.preparingFile", { name: filename })}
                </span>
                <button
                  type="button"
                  className="text-muted-foreground hover:text-foreground touch:after:absolute touch:after:-inset-3 relative"
                  onClick={() =>
                    itemList.update((current) =>
                      current.filter((item) => item.id !== id),
                    )
                  }
                  aria-label={t("chat.removeAttachment", "Remove attachment")}
                >
                  <IconX className="size-3.5" />
                </button>
              </div>
            ))}
          </div>
        )}

        <input
          ref={fileInputRef}
          type="file"
          multiple
          accept={CHAT_ATTACHMENT_ACCEPT}
          className="hidden"
          onChange={(event) => {
            const files = Array.from(event.target.files ?? [])
            event.target.value = ""
            void addFiles(itemList, files, t)
          }}
        />

        <DialogFooter className="gap-2">
          <Button
            type="button"
            variant="outline"
            onClick={() => fileInputRef.current?.click()}
          >
            <IconPaperclip className="size-4" />
            {t("chat.attachFiles", "Add files")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel", "Cancel")}
          </Button>
          <Button type="button" onClick={() => void save()} disabled={!canSave}>
            {t("chat.saveEdit", "Save and regenerate")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
