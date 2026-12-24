import { IconLoader2, IconRefresh } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"
import { retryChatHistory } from "@/features/chat/controller"
import type { HistoryState } from "@/store/chat"

export function ChatHistoryState({
  historyState,
}: {
  historyState: HistoryState
}) {
  const { t } = useTranslation()

  if (historyState === "ready") return null
  if (historyState === "loading") {
    return (
      <div
        role="status"
        aria-label={t("chat.historyLoading")}
        className="text-muted-foreground flex justify-center py-20"
      >
        <IconLoader2 className="size-6 animate-spin" />
      </div>
    )
  }
  return (
    <div role="alert" className="flex flex-col items-center gap-4 py-20">
      <p className="text-muted-foreground text-center text-sm">
        {t("chat.historyOpenFailed")}
      </p>
      <Button
        variant="outline"
        size="sm"
        onClick={() => void retryChatHistory()}
        className="gap-2"
      >
        <IconRefresh className="size-4" />
        {t("chat.historyRetry")}
      </Button>
    </div>
  )
}
