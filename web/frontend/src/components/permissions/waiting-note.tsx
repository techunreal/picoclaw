import { IconShieldQuestion } from "@tabler/icons-react"
import { useSetAtom } from "jotai"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"
import { putOffAtom } from "@/features/permissions/use-permissions"

/** Stands in the chat while its agent waits for the user. */
export function WaitingNote() {
  const { t } = useTranslation()
  const setPutOff = useSetAtom(putOffAtom)
  return (
    <div
      role="status"
      className="bg-card border-border/50 flex w-fit max-w-full flex-wrap items-center gap-3 rounded-xl border px-4 py-3 text-sm"
    >
      <IconShieldQuestion className="size-5 shrink-0 text-violet-500" />
      <span className="min-w-0 flex-1">{t("permissions.chat_waits")}</span>
      <Button
        type="button"
        size="sm"
        variant="outline"
        className="touch:h-11"
        onClick={() => setPutOff(new Set())}
      >
        {t("permissions.show")}
      </Button>
    </div>
  )
}
