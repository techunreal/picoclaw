import { launcherFetch } from "@/api/http"

/** An added or removed line. "@" stands for lines in between that stayed the same. */
export interface FileChangeLine {
  op: "+" | "-" | "@"
  text?: string
}

/** What an answer did to a file of the memory, an agent or a skill. */
export interface FileChange {
  id: string
  /** The agent that the file belongs to; missing for the default workspace. */
  owner?: string
  file: string
  path: string
  created?: boolean
  lines?: FileChangeLine[]
  truncated?: boolean
  /** Why the earlier content was not kept. */
  not_kept?: "too_large" | "not_text"
  /** Someone else changed the file between two changes of the answer. */
  mixed?: boolean
  /** The answer that did it was regenerated or edited. */
  replaced?: boolean
  undone?: boolean
}

export class UndoError extends Error {
  code: string

  constructor(code: string) {
    super(code)
    this.name = "UndoError"
    this.code = code
  }
}

export async function undoFileChange(
  sessionId: string,
  changeId: string,
): Promise<FileChange> {
  const res = await launcherFetch(
    `/api/sessions/${encodeURIComponent(sessionId)}/changes/${encodeURIComponent(changeId)}/undo`,
    { method: "POST" },
  )
  if (!res.ok) {
    let code = ""
    try {
      code = String(((await res.json()) as { code?: unknown }).code ?? "")
    } catch {
      // The code stays empty.
    }
    throw new UndoError(code)
  }
  return (await res.json()) as FileChange
}
