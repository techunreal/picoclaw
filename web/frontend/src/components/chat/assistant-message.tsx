import {
  IconBrain,
  IconCheck,
  IconChevronDown,
  IconCopy,
  IconDownload,
  IconFileText,
  IconPlayerStop,
  IconRefresh,
  IconTool,
  IconVolume,
} from "@tabler/icons-react"
import { useTranslation } from "react-i18next"
import ReactMarkdown from "react-markdown"
import rehypeHighlight from "rehype-highlight"
import rehypeRaw from "rehype-raw"
import rehypeSanitize from "rehype-sanitize"
import remarkGfm from "remark-gfm"
import { toast } from "sonner"

import {
  MarkdownCodeBlock,
  MessageCodeBlock,
} from "@/components/chat/message-code-block"
import { Button } from "@/components/ui/button"
import { useCopyToClipboard } from "@/hooks/use-copy-to-clipboard"
import { formatMessageTime } from "@/hooks/use-pico-chat"
import { useSpeech } from "@/hooks/use-speech"
import { cn } from "@/lib/utils"
import {
  type AssistantMessageKind,
  type ChatAttachment,
  type ChatToolCall,
} from "@/store/chat"

interface AssistantMessageProps {
  content: string
  attachments?: ChatAttachment[]
  kind?: AssistantMessageKind
  modelName?: string
  toolCalls?: ChatToolCall[]
  stopped?: boolean
  /** Only for reasoning and tool calls. */
  expanded?: boolean
  onToggleExpanded?: () => void
  timestamp?: string | number
  canRegenerate?: boolean
  onRegenerate?: () => void
}

export function AssistantMessage({
  content,
  attachments = [],
  kind = "normal",
  modelName,
  toolCalls = [],
  stopped = false,
  expanded: isExpanded = true,
  onToggleExpanded,
  timestamp = "",
  canRegenerate = false,
  onRegenerate,
}: AssistantMessageProps) {
  const { t } = useTranslation()
  const { copy, isCopied } = useCopyToClipboard()
  const {
    isSupported: speechSupported,
    isSpeaking,
    isPreparing,
    progress: speechProgress,
    toggle: toggleSpeech,
  } = useSpeech({
    onError: (message) => toast.error(message),
  })
  const isThought = kind === "thought"
  const isToolCalls = kind === "tool_calls"
  const isCollapsedBlock = isThought || isToolCalls
  const hasText = content.trim().length > 0
  const hasToolCalls = toolCalls.length > 0
  const imageAttachments = attachments.filter(
    (attachment) => attachment.type === "image",
  )
  const audioAttachments = attachments.filter(
    (attachment) =>
      attachment.type === "audio" ||
      attachment.contentType?.startsWith("audio/"),
  )
  const fileAttachments = attachments.filter(
    (attachment) =>
      attachment.type !== "image" && !audioAttachments.includes(attachment),
  )
  const formattedTimestamp =
    timestamp !== "" ? formatMessageTime(timestamp) : ""
  const collapsedLabel = isThought
    ? t("chat.reasoningLabel")
    : t("chat.toolCallsLabel")
  // What the model said before it used the tools is only shown inside the block,
  // so a closed block repeats it in one line.
  const closedSummary = isExpanded
    ? ""
    : toolCalls
        .map((call) => call.extraContent?.toolFeedbackExplanation?.trim())
        .find(Boolean)
  const copyMessageLabel = isCopied
    ? t("chat.copiedLabel")
    : t("chat.copyMessage")
  const regenerateLabel = t("chat.regenerate", "Regenerate last answer")
  const speakLabel =
    isSpeaking || isPreparing
      ? speechProgress && speechProgress.total > 1
        ? `${t("chat.stopSpeaking", "Stop reading")} (${speechProgress.index}/${speechProgress.total})`
        : t("chat.stopSpeaking", "Stop reading")
      : t("chat.readAloud", "Read aloud")
  const trimmedModelName = modelName?.trim() ?? ""

  return (
    <div className="group flex w-full flex-col gap-1.5">
      {!isCollapsedBlock && (
        <div className="text-muted-foreground/60 flex items-center justify-between gap-2 px-1 text-xs opacity-70">
          <div className="flex items-center gap-2">
            <span>PicoClaw</span>
            {trimmedModelName && (
              <>
                <span className="opacity-50">•</span>
                <span>{trimmedModelName}</span>
              </>
            )}
            {formattedTimestamp && (
              <>
                <span className="opacity-50">•</span>
                <span>{formattedTimestamp}</span>
              </>
            )}
          </div>
        </div>
      )}

      {(hasText ||
        isCollapsedBlock ||
        hasToolCalls ||
        stopped ||
        canRegenerate) && (
        <div
          className={cn(
            "relative overflow-hidden rounded-xl border",
            isCollapsedBlock
              ? "border-border/30 bg-muted/20 text-muted-foreground dark:border-border/20 dark:bg-muted/10"
              : "bg-card text-card-foreground border-border/60",
          )}
        >
          {isCollapsedBlock && (
            <button
              type="button"
              aria-expanded={isExpanded}
              className="text-muted-foreground/60 hover:text-muted-foreground/80 flex w-full cursor-pointer items-center justify-between px-3 py-2 text-[12px] font-medium transition-colors select-none"
              onClick={onToggleExpanded}
            >
              <div className="flex min-w-0 items-center gap-1.5">
                {isThought ? (
                  <IconBrain className="size-3.5 shrink-0" />
                ) : (
                  <IconTool className="size-3.5 shrink-0" />
                )}
                <span className="shrink-0">{collapsedLabel}</span>
                {trimmedModelName && (
                  <span className="text-muted-foreground/45 truncate">
                    {trimmedModelName}
                  </span>
                )}
                {closedSummary && (
                  <span
                    className="text-foreground/80 min-w-0 truncate font-normal"
                    title={closedSummary}
                  >
                    {closedSummary}
                  </span>
                )}
              </div>
              <div className="flex shrink-0 items-center gap-2 pl-2">
                {formattedTimestamp && (
                  <span className="opacity-50">{formattedTimestamp}</span>
                )}
                <IconChevronDown
                  className={cn(
                    "size-3.5 transition-transform duration-200",
                    isExpanded ? "rotate-180" : "",
                  )}
                />
              </div>
            </button>
          )}
          {(!isCollapsedBlock || isExpanded) && isToolCalls && hasToolCalls && (
            <div className="space-y-3 px-3 pt-0 pb-3">
              {toolCalls.map((toolCall, index) => {
                const explanation =
                  toolCall.extraContent?.toolFeedbackExplanation?.trim() ?? ""
                const toolName = toolCall.function?.name?.trim() ?? ""
                const toolArguments = toolCall.function?.arguments?.trim() ?? ""
                const hasFunctionSummary = toolName || toolArguments

                if (!explanation && !hasFunctionSummary) {
                  return null
                }

                return (
                  <div
                    key={toolCall.id ?? `${toolName}-${index}`}
                    className={cn(
                      "space-y-3",
                      index > 0 && "border-border/20 border-t pt-3",
                    )}
                  >
                    {explanation && (
                      <div className="space-y-1.5">
                        <div className="text-muted-foreground/55 text-[11px] font-medium tracking-wide uppercase">
                          {t("chat.toolCallExplanationLabel")}
                        </div>
                        <div className="prose dark:prose-invert prose-p:my-1.5 prose-p:whitespace-pre-wrap max-w-none text-[13px] leading-relaxed [overflow-wrap:anywhere] break-words opacity-75">
                          <ReactMarkdown
                            remarkPlugins={[remarkGfm]}
                            rehypePlugins={[
                              rehypeRaw,
                              rehypeSanitize,
                              rehypeHighlight,
                            ]}
                            components={{
                              pre: MarkdownCodeBlock,
                            }}
                          >
                            {explanation}
                          </ReactMarkdown>
                        </div>
                      </div>
                    )}

                    {hasFunctionSummary && (
                      <div
                        className={cn(
                          "space-y-1.5",
                          explanation && "border-border/20 border-t pt-3",
                        )}
                      >
                        <div className="text-muted-foreground/55 text-[11px] font-medium tracking-wide uppercase">
                          {t("chat.toolCallFunctionLabel")}
                        </div>
                        <div className="bg-background/55 border-border/25 space-y-2 rounded-lg border px-3 py-2.5">
                          {toolName && !toolArguments && (
                            <div className="text-foreground/75 font-mono text-[12px] font-semibold">
                              {toolName}
                            </div>
                          )}
                          {toolArguments && (
                            <MessageCodeBlock
                              code={toolArguments}
                              language="json"
                              label={
                                toolName || t("chat.toolCallArgumentsLabel")
                              }
                              className="my-0 shadow-none"
                              bodyClassName="px-3 py-2 text-[12px] leading-relaxed"
                            />
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          )}
          {(!isCollapsedBlock || isExpanded) && !isToolCalls && hasText && (
            <div
              className={cn(
                "prose dark:prose-invert prose-pre:my-2 prose-pre:overflow-x-auto prose-pre:rounded-lg prose-pre:border prose-pre:bg-zinc-100 prose-pre:p-0 prose-pre:text-zinc-900 dark:prose-pre:bg-zinc-950 dark:prose-pre:text-zinc-100 max-w-none [overflow-wrap:anywhere] break-words",
                isThought
                  ? "prose-p:my-1.5 prose-p:whitespace-pre-wrap px-3 pt-0 pb-3 text-[13px] leading-relaxed opacity-70"
                  : "prose-p:my-2 prose-p:whitespace-pre-wrap p-4 text-[15px] leading-relaxed",
                !isCollapsedBlock && canRegenerate && !stopped && "pb-12",
                !isCollapsedBlock && "touch:pb-0",
              )}
            >
              <ReactMarkdown
                remarkPlugins={[remarkGfm]}
                rehypePlugins={[rehypeRaw, rehypeSanitize, rehypeHighlight]}
                components={{
                  pre: MarkdownCodeBlock,
                }}
              >
                {content}
              </ReactMarkdown>
            </div>
          )}

          {stopped && (
            <div
              className={cn(
                "text-muted-foreground flex items-center gap-1.5 px-4 text-xs",
                !hasText && "pt-3",
                canRegenerate ? "touch:pb-1 pb-12" : "pb-3",
              )}
            >
              <IconPlayerStop className="size-3.5" />
              {t("chat.stopped")}
            </div>
          )}

          {/* Over the corners with a mouse, in a row below the text without one. */}
          <div className="touch:flex touch:px-2 touch:pb-1 touch:empty:hidden">
            {!isCollapsedBlock && hasText && speechSupported && (
              <Button
                variant="ghost"
                size="icon"
                className={cn(
                  "bg-background/50 hover:bg-background/80 touch:static touch:size-10 touch:bg-transparent absolute top-2 right-10 h-7 w-7 transition-opacity",
                  isSpeaking || isPreparing
                    ? "opacity-100"
                    : "touch:opacity-100 opacity-0 group-hover:opacity-100",
                )}
                onClick={() => toggleSpeech(content)}
                aria-label={speakLabel}
                aria-busy={isPreparing}
                title={speakLabel}
              >
                {isSpeaking || isPreparing ? (
                  <IconPlayerStop className="text-muted-foreground h-4 w-4" />
                ) : (
                  <IconVolume className="text-muted-foreground h-4 w-4" />
                )}
              </Button>
            )}

            {!isCollapsedBlock && hasText && (
              <Button
                variant="ghost"
                size="icon"
                className={cn(
                  "bg-background/50 hover:bg-background/80 touch:static touch:size-10 touch:bg-transparent touch:opacity-100 absolute top-2 right-2 h-7 w-7 opacity-0 transition-opacity group-hover:opacity-100",
                )}
                onClick={() => void copy(content)}
                aria-label={copyMessageLabel}
                title={copyMessageLabel}
              >
                {isCopied ? (
                  <IconCheck className="h-4 w-4 text-green-500" />
                ) : (
                  <IconCopy className="text-muted-foreground h-4 w-4" />
                )}
              </Button>
            )}

            {!isCollapsedBlock && canRegenerate && onRegenerate && (
              <Button
                variant="ghost"
                size="icon"
                className="text-muted-foreground hover:text-foreground touch:static touch:size-10 touch:opacity-100 absolute bottom-2 left-2 h-7 w-7 opacity-60 transition-opacity hover:opacity-100 focus-visible:opacity-100"
                onClick={onRegenerate}
                aria-label={regenerateLabel}
                title={regenerateLabel}
              >
                <IconRefresh className="h-4 w-4" />
              </Button>
            )}
          </div>
        </div>
      )}

      {imageAttachments.length > 0 && (
        <div className="mt-1 flex flex-wrap gap-2">
          {imageAttachments.map((attachment, index) => (
            <a
              key={`${attachment.url}-${index}`}
              href={attachment.url}
              target="_blank"
              rel="noreferrer"
              className="group/img border-border/50 bg-muted/30 hover:border-border/80 relative overflow-hidden rounded-xl border shadow-sm transition-colors"
            >
              <img
                src={attachment.url}
                alt={attachment.filename || "Attached image"}
                className="max-h-80 max-w-[280px] object-contain transition-transform duration-300 group-hover/img:scale-[1.02]"
              />
              <div className="absolute inset-0 bg-black/0 transition-colors group-hover/img:bg-black/10 dark:group-hover/img:bg-black/20" />
            </a>
          ))}
        </div>
      )}

      {audioAttachments.length > 0 && (
        <div className="mt-1 space-y-2">
          {audioAttachments.map((attachment, index) => (
            <div
              key={`${attachment.url}-${index}`}
              className="border-border/60 bg-card w-fit max-w-md rounded-xl border px-3 py-2"
            >
              <audio
                controls
                preload="metadata"
                src={attachment.url}
                className="w-full max-w-sm"
              />
              {attachment.filename && (
                <p className="text-muted-foreground/70 mt-1 truncate text-[12px]">
                  {attachment.filename}
                </p>
              )}
            </div>
          ))}
        </div>
      )}

      {fileAttachments.length > 0 && (
        <div className="mt-1 flex flex-wrap gap-3">
          {fileAttachments.map((attachment, index) => (
            <a
              key={`${attachment.url}-${index}`}
              href={attachment.url}
              download={attachment.filename}
              className="group/file border-border/60 bg-card flex w-fit max-w-sm min-w-[220px] items-center gap-3.5 rounded-xl border px-4 py-3 transition-all duration-300 hover:-translate-y-0.5 hover:border-violet-500/30 hover:shadow-sm dark:hover:border-violet-500/40"
            >
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg text-violet-400 ring-1 ring-violet-500/10 dark:bg-violet-500/10 dark:text-violet-400 dark:ring-violet-500/30">
                <IconFileText className="h-5 w-5" />
              </div>
              <div className="flex min-w-0 flex-1 flex-col pr-1">
                <span className="text-foreground/90 truncate text-[14px] leading-tight font-medium transition-colors group-hover/file:text-violet-600 dark:group-hover/file:text-violet-400">
                  {attachment.filename || "Download file"}
                </span>
                <span className="text-muted-foreground/70 mt-1 text-[12px] font-medium">
                  {attachment.filename?.split(".").pop()?.toUpperCase() ||
                    "FILE"}
                </span>
              </div>
              <div className="bg-muted/60 text-muted-foreground/50 dark:bg-muted/20 flex h-8 w-8 shrink-0 items-center justify-center rounded-full transition-all duration-300 group-hover/file:bg-violet-400 group-hover/file:text-white group-hover/file:shadow-sm dark:group-hover/file:bg-violet-400">
                <IconDownload className="h-4 w-4 transition-transform duration-300 group-hover/file:-translate-y-[1px]" />
              </div>
            </a>
          ))}
        </div>
      )}
    </div>
  )
}
