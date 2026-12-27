import { launcherFetch } from "@/api/http"

export type PermissionMode = "normal" | "restricted" | "unrestricted"

export type PermissionKind =
  | "commands"
  | "messages"
  | "tasks"
  | "files"
  | "tools"
  | "program_files"
  | "websites"

export type PermissionDecision = "once" | "answer" | "chat" | "always" | "deny"

export interface PermissionQuestion {
  id: string
  kind: PermissionKind
  /** What the agent wants to do, such as "command". */
  action: string
  reason: "outside" | "restricted" | "website"
  fields: { name: string; value: string }[]
  agent_id: string
  agent_name?: string
  channel: string
  chat_id: string
  sub_agent?: boolean
  /** The chat exists only on the page that opened it. */
  incognito?: boolean
  /** Asked by a task in the background, which does not hold up the chat. */
  background?: boolean
  created_at: number
  decisions: PermissionDecision[]
}

export interface AllowedCommand {
  id: string
  agent_id: string
  folder: string
  command: string
  created_at: number
}

/** Empty while the gateway is not running. */
export interface PermissionState {
  mode?: PermissionMode
  questions?: PermissionQuestion[]
  commands?: AllowedCommand[]
  chat?: { commands: boolean; next_answer: boolean }
}

const BASE = "/api/permissions"

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await launcherFetch(`${BASE}${path}`, {
    ...init,
    headers: { "Content-Type": "application/json" },
  })
  if (!res.ok) {
    const body = (await res.json().catch(() => ({}))) as { error?: unknown }
    throw new Error(
      typeof body.error === "string" && body.error
        ? body.error
        : `API error: ${res.status} ${res.statusText}`,
    )
  }
  return (await res.json()) as T
}

export const getPermissions = (chatId: string) =>
  request<PermissionState>(`?chat_id=${encodeURIComponent(chatId)}`)

export const setPermissionMode = (mode: PermissionMode) =>
  request("/mode", { method: "PUT", body: JSON.stringify({ mode }) })

export const setChatPermissions = (
  chatId: string,
  change: { commands?: false; next_answer?: boolean },
) =>
  request("/chat", {
    method: "PUT",
    body: JSON.stringify({ chat_id: chatId, ...change }),
  })

export const removeAllowedCommand = (id: string) =>
  request(`/commands/${encodeURIComponent(id)}`, { method: "DELETE" })

/** The first answer counts. A later one gets the decision that was made. */
export const answerPermissionQuestion = (
  id: string,
  decision: PermissionDecision,
  kinds: PermissionKind[] = [],
) =>
  request<{ decision: PermissionDecision; first: boolean }>(
    `/questions/${encodeURIComponent(id)}`,
    { method: "POST", body: JSON.stringify({ decision, kinds }) },
  )
