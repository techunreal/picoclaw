import {
  IconShieldCheck,
  IconShieldLock,
  IconShieldOff,
  IconX,
} from "@tabler/icons-react"
import { useMutation } from "@tanstack/react-query"
import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type PermissionMode,
  setChatPermissions,
  setPermissionMode,
} from "@/api/permissions"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { usePermissions } from "@/features/permissions/use-permissions"

const ICONS = {
  normal: IconShieldCheck,
  restricted: IconShieldLock,
  unrestricted: IconShieldOff,
}
const MODES = Object.keys(ICONS) as PermissionMode[]

/** The mode, which counts for all chats, and what is allowed in the open chat. */
export function PermissionMenu() {
  const { t } = useTranslation()
  const { state, chatId, refresh } = usePermissions()
  const [isWarning, setIsWarning] = useState(false)
  const options = {
    onError: (error: Error) => toast.error(error.message),
    onSettled: () => refresh(),
  }
  const changeMode = useMutation({ mutationFn: setPermissionMode, ...options })
  const changeChat = useMutation({
    mutationFn: (change: Parameters<typeof setChatPermissions>[1]) =>
      setChatPermissions(chatId, change),
    ...options,
  })
  const { mode, chat } = state
  if (!mode) return null // the gateway is not running
  const Icon = ICONS[mode]
  const label = t("permissions.mode_label", {
    mode: t(`permissions.mode.${mode}`),
  })

  return (
    <>
      {chat?.commands && mode === "normal" && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-9 gap-1.5 px-2 text-xs"
          disabled={changeChat.isPending}
          onClick={() => changeChat.mutate({ commands: false })}
          title={t("permissions.chat_commands_hint")}
          aria-label={t("permissions.chat_commands_hint")}
        >
          <span className="hidden @3xl:inline">
            {t("permissions.chat_commands")}
          </span>
          <span aria-hidden className="font-mono @3xl:hidden">
            &gt;_
          </span>
          <IconX className="size-3.5" />
        </Button>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className={`h-9 gap-1.5 px-2 text-xs ${
              mode === "unrestricted"
                ? "border-amber-500/60 text-amber-700 dark:text-amber-400"
                : ""
            }`}
            title={label}
            aria-label={label}
          >
            <Icon className="size-4" />
            <span className="hidden @3xl:inline">
              {t(`permissions.mode.${mode}`)}
            </span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="end"
          className="w-80 max-w-[calc(100vw-1rem)]"
        >
          <DropdownMenuLabel>{t("permissions.mode_title")}</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={mode}
            onValueChange={(value) => {
              if (value === "unrestricted") setIsWarning(true)
              else changeMode.mutate(value as PermissionMode)
            }}
          >
            {MODES.map((value) => (
              <DropdownMenuRadioItem
                key={value}
                value={value}
                className="items-start py-2"
              >
                <span>
                  <span className="font-medium">
                    {t(`permissions.mode.${value}`)}
                  </span>
                  <span className="text-muted-foreground block text-xs">
                    {t(`permissions.mode_hint.${value}`)}
                  </span>
                </span>
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
          {mode !== "unrestricted" && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuCheckboxItem
                className="items-start py-2"
                checked={chat?.next_answer ?? false}
                onCheckedChange={(on) => changeChat.mutate({ next_answer: on })}
              >
                <span>
                  {t("permissions.next_answer")}
                  <span className="text-muted-foreground block text-xs">
                    {t("permissions.next_answer_hint")}
                  </span>
                </span>
              </DropdownMenuCheckboxItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>

      <AlertDialog open={isWarning} onOpenChange={setIsWarning}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("permissions.unrestricted_title")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("permissions.unrestricted_warning")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => changeMode.mutate("unrestricted")}
            >
              {t("permissions.unrestricted_confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
