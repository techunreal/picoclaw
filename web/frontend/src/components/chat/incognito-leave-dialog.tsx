import { useAtomValue } from "jotai"
import { useTranslation } from "react-i18next"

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
import { chatAtom } from "@/store/chat"

export function IncognitoLeaveDialog() {
  const { t } = useTranslation()
  const { incognitoLeave } = useAtomValue(chatAtom)

  return (
    <AlertDialog
      open={incognitoLeave !== undefined}
      onOpenChange={(open) => {
        if (!open) incognitoLeave?.answer(false)
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("chat.incognitoLeave.title")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("chat.incognitoLeave.description")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("chat.incognitoLeave.stay")}</AlertDialogCancel>
          <AlertDialogAction
            className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            onClick={() => incognitoLeave?.answer(true)}
          >
            {t("chat.incognitoLeave.leave")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
