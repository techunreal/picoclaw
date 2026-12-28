import {
  IconArrowUp,
  IconLoader2,
  IconPaperclip,
  IconPlayerStopFilled,
  IconX,
} from "@tabler/icons-react"
import {
  type ClipboardEvent as ReactClipboardEvent,
  type DragEvent as ReactDragEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  useEffect,
  useRef,
  useState,
} from "react"
import { useTranslation } from "react-i18next"
import TextareaAutosize from "react-textarea-autosize"

import { ContextUsageRing } from "@/components/chat/context-usage-ring"
import { Button } from "@/components/ui/button"
import type { CompactionState } from "@/features/chat/compaction"
import type { DraftItem } from "@/features/chat/draft"
import { cn } from "@/lib/utils"
import type { ContextUsage } from "@/store/chat"

export type ChatInputDisabledReason =
  | "gatewayUnknown"
  | "gatewayStarting"
  | "gatewayRestarting"
  | "gatewayStopping"
  | "gatewayStopped"
  | "gatewayError"
  | "websocketConnecting"
  | "websocketDisconnected"
  | "websocketError"
  | "noDefaultModel"

const STATUS_DELAY_MS = 800

/** Says above the message box why it cannot be sent. Short interruptions show nothing. */
function ComposerStatus({ text }: { text: string | null }) {
  const [shown, setShown] = useState<string | null>(null)

  useEffect(() => {
    const timer = window.setTimeout(
      () => setShown(text),
      text === null ? 0 : STATUS_DELAY_MS,
    )
    return () => window.clearTimeout(timer)
  }, [text])

  return (
    <div role="status">
      {text !== null && shown !== null && (
        <p className="text-muted-foreground px-2 pt-1 pb-1.5 text-xs">{text}</p>
      )}
    </div>
  )
}

interface ChatComposerProps {
  input: string
  items: DraftItem[]
  onInputChange: (value: string) => void
  onAddFiles: () => void
  onPaste: (event: ReactClipboardEvent<HTMLTextAreaElement>) => void
  onDragEnter: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragLeave: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragOver: (event: ReactDragEvent<HTMLDivElement>) => void
  onDrop: (event: ReactDragEvent<HTMLDivElement>) => void
  onRemoveItem: (id: string) => void
  onSend: () => void
  /** The message waits for the check of the connection. */
  isSending?: boolean
  onStop: () => void
  isTyping: boolean
  // The gateway is running a turn. isTyping drops as soon as some text arrives,
  // which can be long before the turn ends.
  isTurnActive: boolean
  // The session list reports a running turn. It is polled, so it can be late.
  turnRunning?: boolean
  onContextDetail?: () => void
  onCompact?: () => void
  compaction?: CompactionState
  inputDisabledReason: ChatInputDisabledReason | null
  canSend: boolean
  isDragActive: boolean
  contextUsage?: ContextUsage
}

export function ChatComposer({
  input,
  items,
  onInputChange,
  onAddFiles,
  onPaste,
  onDragEnter,
  onDragLeave,
  onDragOver,
  onDrop,
  onRemoveItem,
  onSend,
  isSending = false,
  onStop,
  isTyping,
  isTurnActive,
  turnRunning,
  onContextDetail,
  onCompact,
  compaction,
  inputDisabledReason,
  canSend,
  isDragActive,
  contextUsage,
}: ChatComposerProps) {
  const { t } = useTranslation()
  const composingRef = useRef(false)
  const hasInput = input.trim().length > 0
  const status = isSending
    ? t("chat.checkingConnection")
    : inputDisabledReason === "websocketDisconnected" ||
        inputDisabledReason === "websocketError"
      ? t("chat.reconnecting")
      : inputDisabledReason !== null
        ? t(`chat.disabledPlaceholder.${inputDisabledReason}`)
        : items.some((item) => !item.attachment)
          ? t("chat.preparingFiles")
          : null

  const handleKeyDown = (e: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    const nativeEvent = e.nativeEvent as Event & {
      isComposing?: boolean
      keyCode?: number
    }
    if (
      composingRef.current ||
      nativeEvent.isComposing ||
      nativeEvent.keyCode === 229
    ) {
      return
    }
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault()
      onSend()
    }
  }

  return (
    <div className="pointer-events-none relative z-10 shrink-0 px-4 pb-[calc(0.75rem+env(safe-area-inset-bottom))] md:px-8 lg:px-24 xl:px-48">
      <div className="pointer-events-auto mx-auto flex max-w-[1000px] flex-col items-end">
        <div
          data-tour="composer"
          className={cn(
            "bg-card border-border/60 relative flex w-full flex-col rounded-2xl border p-2 shadow-sm transition-colors",
            isDragActive && "border-violet-400/70 bg-violet-500/5",
          )}
          onDragEnter={onDragEnter}
          onDragLeave={onDragLeave}
          onDragOver={onDragOver}
          onDrop={onDrop}
        >
          {isDragActive && (
            <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-2xl border-2 border-dashed border-violet-400/70 bg-violet-500/10">
              <div className="bg-background/95 text-foreground rounded-full px-4 py-2 text-sm font-medium shadow-sm">
                {t("chat.dropFilesActive")}
              </div>
            </div>
          )}

          <ComposerStatus text={status} />

          {items.length > 0 && (
            <div className="mb-3 flex flex-wrap gap-2 px-2">
              {items.map(({ id, filename, attachment }) => (
                <div
                  key={id}
                  className={
                    attachment?.type === "image"
                      ? "bg-background relative h-20 w-20 overflow-hidden rounded-xl border"
                      : "bg-background relative flex max-w-[220px] items-center gap-2 rounded-xl border py-2 pr-8 pl-3 text-[13px]"
                  }
                >
                  {!attachment ? (
                    <>
                      <IconLoader2 className="text-muted-foreground h-4 w-4 shrink-0 animate-spin" />
                      <div className="truncate" title={filename}>
                        {t("chat.preparingFile", { name: filename })}
                      </div>
                    </>
                  ) : attachment.type === "image" ? (
                    <img
                      src={attachment.url}
                      alt={attachment.filename || t("chat.uploadedImage")}
                      className="h-full w-full object-cover"
                    />
                  ) : (
                    <>
                      <IconPaperclip className="text-muted-foreground h-4 w-4 shrink-0" />
                      <div className="min-w-0">
                        <div className="truncate" title={attachment.filename}>
                          {attachment.filename || t("chat.attachedFile")}
                        </div>
                        <div className="text-muted-foreground text-[11px]">
                          {attachment.contentType?.startsWith("audio/")
                            ? t("chat.audioTranscript")
                            : t("chat.extractedText")}
                        </div>
                      </div>
                    </>
                  )}
                  <button
                    type="button"
                    onClick={() => onRemoveItem(id)}
                    disabled={isSending}
                    className="bg-background/85 text-foreground touch:after:absolute touch:after:-inset-2 absolute top-1 right-1 inline-flex h-6 w-6 items-center justify-center rounded-full border shadow-sm transition hover:bg-white"
                    aria-label={t("chat.removeAttachment")}
                    title={t("chat.removeAttachment")}
                  >
                    <IconX className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          )}

          <TextareaAutosize
            value={input}
            onChange={(e) => onInputChange(e.target.value)}
            onCompositionStart={() => {
              composingRef.current = true
            }}
            onCompositionEnd={() => {
              composingRef.current = false
            }}
            readOnly={isSending}
            onPaste={onPaste}
            onKeyDown={handleKeyDown}
            placeholder={t("chat.placeholder")}
            className="placeholder:text-muted-foreground/50 max-h-[200px] resize-none border-0 bg-transparent px-2 py-1.5 text-[15px] leading-6 shadow-none transition-colors focus-visible:ring-0 focus-visible:outline-none dark:bg-transparent"
            minRows={1}
            maxRows={8}
          />

          <div className="mt-1 flex items-center justify-between px-1">
            <div className="flex items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="text-muted-foreground hover:text-foreground touch:size-10 h-8 w-8 rounded-full"
                onClick={onAddFiles}
                disabled={isSending}
                aria-label={t("chat.attachFiles")}
                title={t("chat.attachFiles")}
              >
                <IconPaperclip className="size-4" />
              </Button>
            </div>

            <div className="flex items-center gap-1.5">
              {contextUsage && (
                <ContextUsageRing
                  usage={contextUsage}
                  onDetailClick={onContextDetail}
                  onCompact={onCompact}
                  compaction={compaction}
                  canCompact={inputDisabledReason === null}
                />
              )}
              {(isTyping || isTurnActive || turnRunning) && !hasInput ? (
                <Button
                  type="button"
                  size="icon"
                  variant="secondary"
                  className="touch:size-10 size-8 rounded-full"
                  onClick={onStop}
                  aria-label={t("chat.stopGenerating", "Stop generating")}
                  title={t("chat.stopGenerating", "Stop generating")}
                >
                  <IconPlayerStopFilled className="size-3.5" />
                </Button>
              ) : (
                <span tabIndex={!canSend ? 0 : undefined}>
                  <Button
                    type="button"
                    size="icon"
                    className="touch:size-10 size-8 rounded-full bg-violet-500 text-white transition-transform hover:bg-violet-600 active:scale-95"
                    onClick={onSend}
                    disabled={!canSend}
                    aria-label={t("chat.sendMessage")}
                    title={status ?? undefined}
                  >
                    {isSending ? (
                      <IconLoader2 className="size-4 animate-spin" />
                    ) : (
                      <IconArrowUp className="size-4" />
                    )}
                  </Button>
                </span>
              )}
            </div>
          </div>
        </div>

        {hasInput && (
          <div
            className={cn(
              "border-border/50 bg-muted/55 text-muted-foreground dark:bg-muted/45 mt-1.5 inline-flex items-center rounded-md border px-3 py-1 text-[11px] shadow-sm transition-all duration-200",
            )}
          >
            {t("chat.composeHint")}
          </div>
        )}
      </div>
    </div>
  )
}
