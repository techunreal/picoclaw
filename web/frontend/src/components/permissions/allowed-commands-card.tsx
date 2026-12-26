import { IconTrash } from "@tabler/icons-react"
import { useMutation } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { removeAllowedCommand } from "@/api/permissions"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { usePermissions } from "@/features/permissions/use-permissions"
import { visibleText } from "@/lib/visible-text"

/** The commands that always run without a question. A removal applies at once. */
export function AllowedCommandsCard() {
  const { t } = useTranslation()
  const { state, refresh } = usePermissions()
  const remove = useMutation({
    mutationFn: removeAllowedCommand,
    onError: (error) => toast.error(error.message),
    onSettled: () => refresh(),
  })

  return (
    <Card size="sm">
      <CardHeader className="border-border border-b">
        <CardTitle>{t("permissions.commands_title")}</CardTitle>
        <CardDescription>{t("permissions.commands_hint")}</CardDescription>
      </CardHeader>
      <CardContent className="pt-0">
        {!state.commands?.length ? (
          <p className="text-muted-foreground py-3 text-sm">
            {state.commands
              ? t("permissions.commands_empty")
              : t("permissions.commands_offline")}
          </p>
        ) : (
          <ul className="divide-border/70 divide-y">
            {state.commands.map((allowed) => (
              <li key={allowed.id} className="flex items-center gap-3 py-3">
                <div className="min-w-0 flex-1 space-y-1">
                  <p className="max-h-32 overflow-y-auto font-mono text-xs [overflow-wrap:anywhere] whitespace-pre-wrap">
                    {visibleText(allowed.command)}
                  </p>
                  <p className="text-muted-foreground text-xs [overflow-wrap:anywhere]">
                    {allowed.agent_id} · {visibleText(allowed.folder)}
                  </p>
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  className="touch:size-10 shrink-0"
                  disabled={remove.isPending}
                  onClick={() => remove.mutate(allowed.id)}
                  aria-label={t("permissions.commands_remove")}
                  title={t("permissions.commands_remove")}
                >
                  <IconTrash className="size-4" />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}
