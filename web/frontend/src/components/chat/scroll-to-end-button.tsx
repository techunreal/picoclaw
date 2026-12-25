import { IconArrowDown } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"

/** Sits just above the message box and moves with it. */
export function ScrollToEndButton({ onClick }: { onClick: () => void }) {
  const { t } = useTranslation()
  const label = t("chat.scrollToEnd")

  return (
    <div className="pointer-events-none relative z-10 h-0 shrink-0">
      <div className="absolute inset-x-0 bottom-2 flex justify-center">
        <Button
          type="button"
          size="icon"
          variant="outline"
          className="bg-card hover:bg-muted dark:bg-card dark:hover:bg-muted motion-safe:animate-in motion-safe:fade-in pointer-events-auto rounded-full shadow-md"
          onClick={onClick}
          aria-label={label}
          title={label}
        >
          <IconArrowDown className="size-4" />
        </Button>
      </div>
    </div>
  )
}
