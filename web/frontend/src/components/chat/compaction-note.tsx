import {
  IconAlertTriangle,
  IconArrowsMinimize,
  IconChevronRight,
} from "@tabler/icons-react"
import { useState } from "react"
import { useTranslation } from "react-i18next"
import ReactMarkdown from "react-markdown"
import rehypeSanitize from "rehype-sanitize"
import remarkGfm from "remark-gfm"

import { type Compaction, shortTokens } from "@/features/chat/compaction"
import { cn } from "@/lib/utils"

/** Why no summary could be made. */
export function CompactionNotice({ text }: { text: string }) {
  return (
    <p
      role="status"
      className="border-border/60 bg-muted/30 text-muted-foreground -my-2 flex w-full min-w-0 items-start gap-1.5 rounded-lg border px-2 py-2 text-xs"
    >
      <IconAlertTriangle className="mt-px size-3.5 shrink-0" />
      <span className="min-w-0 break-words">{text}</span>
    </p>
  )
}

/** The place where older messages were summarized. A click shows the summary. */
export function CompactionNote({
  compaction,
  initiallyOpen = false,
}: {
  compaction: Compaction
  initiallyOpen?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(initiallyOpen)
  const sizes = {
    before: shortTokens(compaction.tokens_before),
    after: shortTokens(compaction.tokens_after),
  }
  return (
    <div className="border-border/60 bg-muted/30 -my-2 w-full max-w-full min-w-0 rounded-lg border text-xs">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        className="text-muted-foreground hover:text-foreground touch:min-h-10 flex min-h-8 w-full min-w-0 items-center gap-1.5 px-2 text-left"
      >
        <IconChevronRight
          className={cn("size-3.5 shrink-0", open && "rotate-90")}
        />
        <IconArrowsMinimize className="size-3.5 shrink-0" />
        <span className="min-w-0 break-words">
          {compaction.left_out
            ? t("chat.compaction.leftOut", {
                messages: compaction.left_out,
                ...sizes,
              })
            : t("chat.compaction.done", sizes)}
        </span>
      </button>
      {open && (
        <div className="border-border/60 max-h-96 overflow-y-auto border-t px-3 py-2">
          <p className="text-muted-foreground mb-2">
            {t("chat.compaction.hint")}
          </p>
          <div className="prose dark:prose-invert prose-headings:my-2 prose-headings:text-sm prose-p:my-1.5 prose-ul:my-1.5 max-w-none text-[13px] leading-relaxed [overflow-wrap:anywhere] break-words">
            <ReactMarkdown
              remarkPlugins={[remarkGfm]}
              rehypePlugins={[rehypeSanitize]}
            >
              {compaction.summary}
            </ReactMarkdown>
          </div>
        </div>
      )}
    </div>
  )
}
