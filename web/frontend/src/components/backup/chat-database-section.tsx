import { IconAlertTriangle, IconDatabase, IconTrash } from "@tabler/icons-react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  BackupApiError,
  cleanChatDatabase,
  getChatDatabase,
} from "@/api/backup"
import { formatBytes } from "@/components/backup/format-bytes"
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

const queryKey = ["chat-database"]
// Less unused space than this is normal and not worth rewriting the file.
const minFreeBytes = 1024 * 1024

export function ChatDatabaseSection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const query = useQuery({
    queryKey,
    queryFn: getChatDatabase,
    refetchOnMount: "always",
    retry: false,
  })
  const found = query.data
  const problems = found?.problems ?? []

  const cleanMutation = useMutation({
    mutationFn: cleanChatDatabase,
    onSuccess: (result) => {
      toast.success(
        t("backup.database.done", {
          chats: result.chats,
          messages: result.messages,
          size: formatBytes(result.bytes),
        }),
      )
    },
    onError: (error) =>
      toast.error(
        error instanceof BackupApiError
          ? error.message
          : t("backup.database.failed"),
      ),
    onSettled: () => {
      setConfirmOpen(false)
      void queryClient.invalidateQueries({ queryKey })
    },
  })

  const canClean =
    found !== undefined &&
    problems.length === 0 &&
    (found.chats > 0 || found.free_bytes > minFreeBytes)

  return (
    <section className="bg-card rounded-2xl border p-5 shadow-xs">
      <div className="flex items-start gap-3">
        <IconDatabase className="text-muted-foreground mt-0.5 size-5" />
        <div className="min-w-0 flex-1">
          <h2 className="text-[15px] font-medium">
            {t("backup.database.title")}
          </h2>
          <p className="text-muted-foreground mt-1 text-sm">
            {t("backup.database.description")}
          </p>

          <div className="mt-3 text-sm" role="status">
            {query.isError ? (
              t("backup.database.readFailed")
            ) : !found ? (
              t("backup.database.counting")
            ) : (
              <>
                <p className="font-medium">
                  {found.chats > 0
                    ? t("backup.database.found", {
                        chats: found.chats,
                        messages: found.messages,
                      })
                    : t("backup.database.nothing")}
                </p>
                <p className="text-muted-foreground mt-0.5 text-xs">
                  {t("backup.database.size", {
                    size: formatBytes(found.bytes),
                    free: formatBytes(found.free_bytes),
                    kept: found.kept,
                  })}
                </p>
              </>
            )}
          </div>

          {problems.length > 0 && (
            <div className="mt-3 flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs">
              <IconAlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-600" />
              <div className="min-w-0">
                <p>{t("backup.database.uncertain")}</p>
                <ul className="text-muted-foreground mt-1 list-inside list-disc font-mono break-all">
                  {problems.slice(0, 5).map((path) => (
                    <li key={path}>{path}</li>
                  ))}
                </ul>
              </div>
            </div>
          )}

          <Button
            type="button"
            variant="secondary"
            className="mt-4 gap-1.5"
            onClick={() => setConfirmOpen(true)}
            disabled={!canClean || cleanMutation.isPending}
          >
            <IconTrash className="size-4" />
            {cleanMutation.isPending
              ? t("backup.database.cleaning")
              : t("backup.database.clean")}
          </Button>
        </div>
      </div>

      <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("backup.database.confirmTitle")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("backup.database.confirmDescription", {
                chats: found?.chats ?? 0,
                messages: found?.messages ?? 0,
                kept: found?.kept ?? 0,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={cleanMutation.isPending}>
              {t("backup.cancel")}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={!canClean || cleanMutation.isPending}
              onClick={(event) => {
                event.preventDefault()
                if (found) {
                  cleanMutation.mutate(found.chats)
                }
              }}
            >
              {cleanMutation.isPending
                ? t("backup.database.cleaning")
                : t("backup.database.confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}
