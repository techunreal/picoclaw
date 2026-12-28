import type { FileChange } from "@/api/file-changes"
import { launcherFetch } from "@/api/http"
import type { Compaction } from "@/features/chat/compaction"

export interface SessionSummary {
  id: string
  agent_id?: string
  title: string
  preview: string
  pinned?: boolean
  running?: boolean
  message_count: number
  created: string
  updated: string
}

export interface SessionDetail {
  id: string
  messages: {
    role: "user" | "assistant"
    content: string
    created_at?: string
    kind?: "normal" | "thought" | "tool_calls"
    model_name?: string
    stopped?: boolean
    file_changes?: FileChange[]
    compactions?: Compaction[]
    media?: string[]
    attachments?: {
      type?: "image" | "audio" | "video" | "file"
      url: string
      filename?: string
      content_type?: string
    }[]
    tool_calls?: {
      id?: string
      type?: string
      function?: {
        name?: string
        arguments?: string
      }
      extra_content?: {
        tool_feedback_explanation?: string
      }
    }[]
  }[]
  summary: string
  created: string
  updated: string
}

export async function getSessions(
  offset: number = 0,
  limit: number = 20,
): Promise<SessionSummary[]> {
  const params = new URLSearchParams({
    offset: offset.toString(),
    limit: limit.toString(),
  })

  const res = await launcherFetch(`/api/sessions?${params.toString()}`)
  if (!res.ok) {
    throw new Error(`Failed to fetch sessions: ${res.status}`)
  }
  return res.json()
}

/** The result is null when the chat is not stored: it is new or was deleted. */
export async function getSessionHistory(
  id: string,
): Promise<SessionDetail | null> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`)
  if (res.status === 404) return null
  if (!res.ok) {
    throw new Error(`Failed to fetch session ${id}: ${res.status}`)
  }
  return res.json()
}

// The message is meant for the user; it is empty when the server gave no reason.
export class SessionDeleteError extends Error {}

async function errorText(res: Response): Promise<string> {
  try {
    const body = (await res.json()) as { error?: unknown }
    return typeof body.error === "string" ? body.error : ""
  } catch {
    return ""
  }
}

export async function deleteSession(id: string): Promise<void> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "DELETE",
  })
  if (!res.ok) {
    throw new SessionDeleteError(await errorText(res))
  }
}

/**
 * Stops an incognito chat and drops its messages. Without stopWork, a chat that is still
 * working stays as it is and the result is false.
 */
export async function closeIncognitoChat(
  id: string,
  stopWork: boolean,
): Promise<boolean> {
  const res = await launcherFetch(
    `/api/incognito/${encodeURIComponent(id)}/close`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ stop_work: stopWork }),
    },
  )
  if (!res.ok) {
    throw new Error(`Failed to close incognito chat: ${res.status}`)
  }
  return ((await res.json()) as { closed: boolean }).closed
}

export async function updateSession(
  id: string,
  values: { title?: string; pinned?: boolean },
): Promise<{ status: string }> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(values),
  })
  if (!res.ok) {
    throw new Error(`Failed to update session ${id}: ${res.status}`)
  }
  return (await res.json()) as { status: string }
}
