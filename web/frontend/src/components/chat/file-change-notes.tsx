import {
  IconArrowBackUp,
  IconChevronRight,
  IconFilePencil,
} from "@tabler/icons-react"
import { Link } from "@tanstack/react-router"
import { useState } from "react"
import { useTranslation } from "react-i18next"

import {
  type FileChange,
  type FileChangeLine,
  UndoError,
  undoFileChange,
} from "@/api/file-changes"
import { Button } from "@/components/ui/button"
import { applyChangesToSession } from "@/features/chat/controller"
import {
  fileChangeName,
  noUndoReason,
  undoProblem,
} from "@/features/chat/file-changes"
import { cn } from "@/lib/utils"

function HistoryLink({ change }: { change: FileChange }) {
  const { t } = useTranslation()
  return (
    <Link
      to="/agent/files"
      search={{ agent: change.owner, file: change.file }}
      className="text-foreground touch:inline-flex touch:min-h-10 touch:items-center underline underline-offset-2"
    >
      {t("chat.fileChanges.openHistory")}
    </Link>
  )
}

function ChangedLine({ line }: { line: FileChangeLine }) {
  if (line.op === "@") {
    return <div className="text-muted-foreground px-3 select-none">⋯</div>
  }
  const added = line.op === "+"
  return (
    <div
      className={cn(
        "flex gap-2 px-3",
        added
          ? "bg-green-500/10 text-green-800 dark:text-green-300"
          : "bg-red-500/10 text-red-800 dark:text-red-300",
      )}
    >
      <span className="select-none">{added ? "+" : "−"}</span>
      <span className="min-w-0 break-words whitespace-pre-wrap">
        {line.text}
      </span>
    </div>
  )
}

interface FileChangeNoteProps {
  change: FileChange
  initiallyOpen?: boolean
  onUndo: (change: FileChange) => Promise<void>
}

export function FileChangeNote({
  change,
  initiallyOpen = false,
  onUndo,
}: FileChangeNoteProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(initiallyOpen)
  const [isUndoing, setIsUndoing] = useState(false)
  const [problem, setProblem] = useState("")

  const name = fileChangeName(change, t)
  const reason = noUndoReason(change)
  const message = change.undone ? "" : problem || reason
  const title = change.undone
    ? t("chat.fileChanges.undone", { name })
    : t(
        change.created
          ? "chat.fileChanges.created"
          : "chat.fileChanges.changed",
        { name },
      )

  const undo = async () => {
    setIsUndoing(true)
    setProblem("")
    try {
      await onUndo(change)
    } catch (error) {
      setProblem(undoProblem(error instanceof UndoError ? error.code : ""))
    } finally {
      setIsUndoing(false)
    }
  }

  return (
    <div className="border-border/60 bg-muted/30 w-full max-w-full min-w-0 rounded-lg border text-xs">
      <div className="flex min-w-0 items-center gap-1 pr-1">
        <button
          type="button"
          onClick={() => setOpen(!open)}
          aria-expanded={open}
          className="text-muted-foreground hover:text-foreground touch:min-h-10 flex min-h-8 min-w-0 flex-1 items-center gap-1.5 px-2 text-left"
        >
          <IconChevronRight
            className={cn("size-3.5 shrink-0", open && "rotate-90")}
          />
          <IconFilePencil className="size-3.5 shrink-0" />
          <span className="min-w-0 break-words">{title}</span>
        </button>
        {!change.undone && !reason && (
          <Button
            variant="ghost"
            size="sm"
            className="touch:h-10 h-7 shrink-0 gap-1 px-2 text-xs"
            disabled={isUndoing}
            onClick={() => void undo()}
          >
            <IconArrowBackUp className="size-3.5" />
            {t("chat.fileChanges.undo")}
          </Button>
        )}
      </div>
      {message && (
        <p role="status" className="text-muted-foreground px-3 pb-2">
          {t(message)} <HistoryLink change={change} />
        </p>
      )}
      {open && (
        <div className="border-border/60 max-h-80 overflow-y-auto border-t py-1 font-mono">
          {change.lines?.map((line, index) => (
            <ChangedLine key={index} line={line} />
          ))}
          {!change.lines?.length && (
            <p className="text-muted-foreground px-3 font-sans">
              {t(
                change.not_kept
                  ? "chat.fileChanges.linesNotShown"
                  : "chat.fileChanges.noLines",
              )}
            </p>
          )}
          {change.truncated && (
            <p className="text-muted-foreground px-3 font-sans">
              {t("chat.fileChanges.truncated")}
            </p>
          )}
        </div>
      )}
    </div>
  )
}

/** What an answer changed in memory, agent files and skills. */
export function FileChangeNotes({
  sessionId,
  changes,
}: {
  sessionId: string
  changes: FileChange[]
}) {
  const undo = async (change: FileChange) => {
    const undone = await undoFileChange(sessionId, change.id)
    applyChangesToSession(sessionId, { changes: [undone] })
  }
  return (
    <div className="-mt-6 flex w-full min-w-0 flex-col gap-1.5">
      {changes.map((change) => (
        <FileChangeNote key={change.id} change={change} onUndo={undo} />
      ))}
    </div>
  )
}
