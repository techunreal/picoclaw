import { IconPaperclip, IconX } from "@tabler/icons-react"
import { useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"
import TextareaAutosize from "react-textarea-autosize"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  MAX_CHAT_ATTACHMENTS,
  buildChatAttachments,
} from "@/features/chat/attachment-input"
import type { ChatAttachment } from "@/store/chat"

interface EditUserMessageDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  initialContent: string
  initialAttachments: ChatAttachment[]
  onSave: (content: string, attachments: ChatAttachment[]) => boolean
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
  const [attachments, setAttachments] =
    useState<ChatAttachment[]>(initialAttachments)
  const fileInputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (!open) return
    setContent(initialContent)
    setAttachments(initialAttachments)
  }, [open, initialContent, initialAttachments])

  const canSave = content.trim() !== "" || attachments.length > 0

  const handleFiles = async (files: FileList | null) => {
    const selected = Array.from(files ?? [])
    if (selected.length === 0) return
    const remaining = MAX_CHAT_ATTACHMENTS - attachments.length
    if (remaining <= 0) {
      toast.error(t("chat.attachmentLimit", { count: MAX_CHAT_ATTACHMENTS }))
      return
    }
    if (selected.length > remaining) {
      toast.error(t("chat.attachmentLimit", { count: MAX_CHAT_ATTACHMENTS }))
    }
    const added = await buildChatAttachments(selected.slice(0, remaining), t)
    setAttachments((current) =>
      [...current, ...added].slice(0, MAX_CHAT_ATTACHMENTS),
    )
  }

  const save = () => {
    if (!canSave) return
    if (onSave(content.trim(), attachments)) {
      onOpenChange(false)
    }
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

        {attachments.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {attachments.map((attachment, index) => (
              <div
                key={`${attachment.filename}-${index}`}
                className="bg-muted/50 flex max-w-full items-center gap-2 rounded-lg border px-2 py-1 text-xs"
              >
                <IconPaperclip className="text-muted-foreground size-3.5 shrink-0" />
                <span className="max-w-52 truncate">
                  {attachment.filename || t("chat.attachedFile")}
                </span>
                <button
                  type="button"
                  className="text-muted-foreground hover:text-foreground"
                  onClick={() =>
                    setAttachments((current) =>
                      current.filter((_, itemIndex) => itemIndex !== index),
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
          accept="image/*,.pdf,.txt,.md,.json,.csv,.docx,.xlsx,.pptx,audio/*"
          className="hidden"
          onChange={(event) => {
            void handleFiles(event.target.files)
            event.target.value = ""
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
          <Button type="button" onClick={save} disabled={!canSave}>
            {t("chat.saveEdit", "Save and regenerate")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
